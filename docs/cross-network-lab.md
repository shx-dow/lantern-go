# Two-subnet Linux lab

This is the command sequence for the [cross-network results](cross-network.md).
Use a disposable Linux shell with Bash, Python 3, GNU timeout, util-linux,
iproute2, iptables, ping and permission to create unprivileged user and
network namespaces. Start from the checkout with no Lantern environment
overrides. Do not use sudo, enable forwarding on the host or attach a
bridge to a real interface. If namespace creation is unavailable, skip
the lab. The router and both peers exist only inside the outer namespace
and its two child namespaces. No physical devices are involved.

```bash
lab=$(mktemp -d "$HOME/lan-cross.XXXXXXXX") || exit 1
go build -buildvcs=false -o "$lab/lantern" ./cmd/lantern || exit 1
go build -o "$lab/fixture" ./cmd/lantern-interop || exit 1
cd "$lab" || exit 1
pwd
```

For WSL cross-builds use a disposable Windows PowerShell session with
`$env:GOOS='linux'`, `$env:GOARCH='amd64'` and `$env:CGO_ENABLED='0'`.
Build the same two commands into a fresh directory without filename
extensions, then use `install -m700` to copy them into the ext4 lab.

Run the **entire** next block from that lab directory. Never extract
the commands inside the here-document to run on the host. Set the exported variable `LAB_MODE`
to one of `none`, `dht`, `discover`, `static`, `nat` or `v6` and repeat in
new trial directories. The two address families run separately.
Only the router process namespace permits forwarding. The bootstrap
daemon, when used, shares that router namespace.

```bash
(
set -eu
trial=$(mktemp -d "$PWD/trial.XXXXXXXX")
echo "$trial"
cd "$trial"
unshare -Urn bash -e <<'END'
mode=${LAB_MODE:-dht}
transport=${LAB_TRANSPORT:-tcp}
old=${LAB_OLD:-none}
set -euo pipefail
export HOME=$PWD
mkdir a b r
../fixture create -role a a/tree >/dev/null
../fixture create -role b b/tree >/dev/null
unshare -n sleep 300 & A=$!
unshare -n sleep 300 & B=$!
trap 'kill $(jobs -pr) 2>/dev/null || true; wait || true' EXIT
sleep .2
a() { nsenter -t "$A" -n "$@"; }
b() { nsenter -t "$B" -n "$@"; }
ip link set lo up
for p in a b; do
  if [ "$p" = a ]; then pid=$A; n=1; else pid=$B; n=2; fi
  ip link add "r$p" type veth peer name eth0 netns "$pid"
  ip link set "r$p" up
  "$p" ip link set lo up
  "$p" ip link set eth0 up
  if [ "$mode" = v6 ] || [ "$mode" = dht6 ]; then
    ip -6 addr add "2001:db8:$n::1/64" dev "r$p" nodad
    "$p" ip -6 addr add "2001:db8:$n::2/64" dev eth0 nodad
    "$p" ip -6 route add default via "2001:db8:$n::1"
  else
    ip addr add "10.23.$n.1/24" dev "r$p"
    "$p" ip addr add "10.23.$n.2/24" dev eth0
    "$p" ip route add default via "10.23.$n.1"
  fi
done
echo 1 >/proc/sys/net/ipv4/ip_forward
echo 1 >/proc/sys/net/ipv6/conf/all/forwarding
iptables -A FORWARD -p udp --dport 48271 -j ACCEPT
iptables -A FORWARD -p tcp --dport 48271 -j ACCEPT
if [ "$mode" = nat ]; then
  iptables -t nat -A POSTROUTING -s 10.23.2.0/24 -o ra -j MASQUERADE
  iptables -I FORWARD -i ra -o rb -m conntrack --ctstate NEW -j DROP
fi
if [ "${LAB_RESTART:-0}" = 1 ]; then
  fw=iptables
  if [ "$mode" = v6 ]; then fw=ip6tables; fi
  "$fw" -I FORWARD -p "$transport" --dport 48271 -j ACCEPT
  other=udp
  if [ "$transport" = udp ]; then other=tcp; fi
  "$fw" -I FORWARD -p "$other" -j DROP
fi
binary() { if [ "$1" = "$old" ]; then echo ../old; else echo ../lantern; fi; }
now() { date +%s%3N; }
cli() {
  local p=$1
  shift
  local -a ns=()
  if [ "$p" != r ]; then ns=( "$p" ); fi
  "${ns[@]}" env LANTERND_URL=http://127.0.0.1:48171 LANTERN_DAEMON_TOKEN_FILE="$PWD/$p/data/.lanternd-token" timeout -k 2 "${LAB_TIMEOUT:-12}" "$(binary "$p")" "$@"
}
start() {
  local p=$1
  shift
  local -a ns=()
  if [ "$p" != r ]; then ns=(nsenter -t "$A" -n); fi
  if [ "$p" = b ]; then ns=(nsenter -t "$B" -n); fi
  "${ns[@]}" "$(binary "$p")" daemon --config "$PWD/$p/config" --data-dir "$PWD/$p/data" --device-name "node-$p" --addr 127.0.0.1:48171 --p2p-port 48271 "$@" >"$p/log" 2>&1 &
  echo $! >"$p/pid"
  for i in {1..50}; do
    if cli "$p" status --json >"$p/status" 2>/dev/null; then return; fi
    sleep .1
  done
  exit 2
}
id() { python3 -c 'import sys,json; print(json.load(sys.stdin)["peer_id"])'; }
optsA=(--bootstrap none)
optsB=(--bootstrap none)
case "$mode" in
dht|dht6|discover|down|late|mixed|blocked)
  if [ "${LAB_ISOLATE:-0}" = 1 ]; then
    for fw in iptables ip6tables; do
      "$fw" -I OUTPUT -p udp --dport 5353 -j DROP
      a "$fw" -I OUTPUT -p udp --dport 5353 -j DROP
      b "$fw" -I OUTPUT -p udp --dport 5353 -j DROP
    done
  fi
  start r --bootstrap none
  rid=$(id <r/status)
  optsA=(--bootstrap "/ip4/10.23.1.1/tcp/48271/p2p/$rid")
  optsB=(--bootstrap "/ip4/10.23.2.1/tcp/48271/p2p/$rid")
  if [ "$mode" = dht6 ]; then
    optsA=(--bootstrap "/ip6/2001:db8:1::1/tcp/48271/p2p/$rid")
    optsB=(--bootstrap "/ip6/2001:db8:2::1/tcp/48271/p2p/$rid")
  fi
  if [ "$mode" = mixed ]; then
    for n in 1 2; do
      list="/ip4/10.23.$n.1/tcp/48272/p2p/$rid,/ip4/10.23.$n.1/tcp/48271/p2p/$rid"
      if [ "$n" = 1 ]; then optsA=(--bootstrap "$list"); else optsB=(--bootstrap "$list"); fi
    done
  fi
  if [ "$mode" = down ] || [ "$mode" = late ]; then
    iptables -I INPUT -p tcp --dport 48271 -j REJECT
    iptables -I INPUT -p udp --dport 48271 -j REJECT
  fi
  if [ "$mode" = blocked ]; then iptables -I FORWARD -j REJECT; fi
  ;;
esac
start a "${optsA[@]}" --shared-dirs "$PWD/a/tree"
aid=$(id <a/status)
path=tcp/48271
if [ "$transport" = udp ]; then path=udp/48271/quic-v1; fi
if [ "$mode" = static ] || [ "$mode" = nat ] || [ "$mode" = cached ]; then
  optsB+=(--peer "/ip4/10.23.1.2/$path/p2p/$aid")
fi
if [ "$mode" = v6 ]; then
  b ping -6 -c2 -W3 2001:db8:1::2 >/dev/null
  optsB+=(--peer "/ip6/2001:db8:1::2/$path/p2p/$aid")
  a ss -lntu6
fi
start b "${optsB[@]}" --shared-dirs "$PWD/b/tree"
bid=$(id <b/status)
if [ "$mode" = late ]; then
  (sleep 5
   iptables -D INPUT -p udp --dport 48271 -j REJECT
   iptables -D INPUT -p tcp --dport 48271 -j REJECT
   echo seed_unblocked) &
fi
sleep 2
if [ "$mode" = discover ]; then
  t=$(now)
  cli a trust add "$bid" node-b >/dev/null
  cli b trust add "$aid" node-a >/dev/null
  for i in {1..40}; do
    if cli b discover --json | python3 -c 'import json,sys; d=json.load(sys.stdin)["devices"][0]; sys.exit(0 if d["peer_id"]==sys.argv[1] and d["known_addresses"] else 1)' "$aid"; then echo learned_ms $(($(now)-t)) poll "$i"; break; fi
    sleep .1
  done
  echo polls "$i" elapsed_ms $(($(now)-t))
else
  t=$(now)
  if cli a pair --json | python3 -c 'import sys,json;print(json.load(sys.stdin)["invitation"])' | cli b pair - --json >b/result 2>b/pairerr; then
    test "$(id <b/result)" = "$aid"
    echo pair_ms $(($(now)-t))
  else
    rc=$?
    echo pair_failed "$rc" $(($(now)-t))
    if [ "${LAB_RESTART:-0}" = 1 ]; then exit 3; fi
    cli a trust add "$bid" node-b >/dev/null
    cli b trust add "$aid" node-a >/dev/null
  fi
fi
pull() {
  local t=$(now)
  if cli "$1" get "node-$2:role-$2.txt" "$1/$3" >/dev/null 2>"$1/$3.err"; then
    cmp "$2/tree/role-$2.txt" "$1/$3"
    echo "$1/$3" ok $(($(now)-t))
  else
    echo "$1/$3" failed $? $(($(now)-t))
    test ! -e "$1/$3"
    if [ "${LAB_RESTART:-0}" = 1 ]; then exit 4; fi
  fi
}
pull b a first
pull a b first
if [ "$mode" = cached ]; then
  python3 -c 'import json,sys; p,=json.load(open("b/data/trusted_peers.json")); assert p["peer_id"]==sys.argv[1] and p["addrs"]' "$aid"
  optsB=(--bootstrap none)
  LAB_RESTART=1
  fw=iptables
fi
if [ "${LAB_RESTART:-0}" = 1 ]; then
  "$fw" -nvxL FORWARD | grep 48271
  for p in b a; do
    pid=$(cat "$p/pid")
    kill "$pid"
    wait "$pid" || true
  done
  "$fw" -Z FORWARD
  start a "${optsA[@]}" --shared-dirs "$PWD/a/tree"
  start b "${optsB[@]}" --shared-dirs "$PWD/b/tree"
  test "$(id <a/status)" = "$aid"
  test "$(id <b/status)" = "$bid"
  sleep 2
  pull b a restarted
  pull a b restarted
  "$fw" -nvxL FORWARD | grep 48271
  exit 0
fi
iptables -nvxL FORWARD | grep 48271 || true
if [ "$mode" = nat ]; then iptables -t nat -nvxL POSTROUTING | grep MASQUERADE; fi
if [ "$mode" = static ]; then
  iptables -I FORWARD -j REJECT
  sleep 2
  pull b a blocked
  cli b doctor --probe-peers --json >b/diagnostic 2>&1 || echo doctor_exit $?
  iptables -D FORWARD -j REJECT
  sleep 12
  pull b a restored
  pull a b restored
fi
END
)
```

### Repeat with both daemons restarted

Save the preceding Bash block as `trial.sh` inside the lab. For mixed
versions, build `old` from commit `7b7f447` using the same build flags
as `lantern` in a separate source directory. Install it beside `lantern`.
The IPv6 runs also require ip6tables. Run from the lab root.

```bash
set -e
export LAB_RESTART=1
for spec in "v6 tcp none" "v6 udp none" "static tcp none" "static udp none" "static tcp a" "static udp b"; do
  read -r LAB_MODE LAB_TRANSPORT LAB_OLD <<<"$spec"
  export LAB_MODE LAB_TRANSPORT LAB_OLD
  echo "$spec"
  bash trial.sh
done
```

Here `udp` selects a QUIC v1 multiaddr. The router drops the other
transport. Check for nonzero packets to the selected port before and
after restart. This variant stops on failed pairing or reads. Both
daemons restart with their original profiles and static configuration.
The script checks both IDs and repeats the byte comparisons without
redeeming another invitation. Use a fresh shell for the original matrix.

### Repeat the discovery trials

Save the lab block as `trial.sh` as above. From a fresh lab shell run
the following commands. The 40-second CLI limit allows Lantern to return
its own lookup error. Each mode creates independent namespaces and profiles.

```bash
set -e
for run in 1 2 3; do
  pids=()
  for mode in dht dht6 mixed late down none blocked cached discover; do
    LAB_MODE=$mode LAB_ISOLATE=1 LAB_TIMEOUT=40 bash trial.sh >"$run.$mode" &
    pids+=("$!")
  done
  for pid in "${pids[@]}"; do wait "$pid"; done
done
```

Inspect each output and the private trial directory on its first line.
Check `b/result` for the pairing error category and the two `first.err`
files for read failures. Keep identities and invitations private.
See the [mode definitions and results](discovery-trials.md).
The IPv4 forwarding counters do not measure IPv6 traffic.

### Interpret the output

- Only an invitation that returns A's ID counts as paired. The failure
  branch adds manual trust so both peers can try reads independently.
  The discovery-only mode uses ID trust from the start. Look for
  `learned_ms` to distinguish success from poll exhaustion.
- By default each CLI call gets 12 seconds and two seconds to stop. Status 124
  means timeout and 137 can result from forced termination after grace.
  The trial is bounded by the namespace holders and CLI deadlines.
  Validate every result line, including failed operations. Successful
  shell completion alone does not mean all tests passed.
- Confirm both directions passed `cmp`. Inspect the router counters for
  forwarded P2P traffic. The source-NAT rule must count a translation.
  The router's own bootstrap traffic is local to it and bypasses the
  forwarding chain. Cached peer addresses alone cannot prove transport.
- In static mode inspect the `paired-devices` check in the private
  `b/diagnostic` JSON. A warning can coexist with a successful CLI exit.
  Check that `b/blocked` is absent and both restored reads passed.
- All profiles, trust data, status output, diagnostics and error logs
  stay private. Let the exit trap terminate the test processes and
  release the namespaces. Check for surviving test processes. Leave the
  directory and delete only the verified lab root and any disposable
  cross-build outputs. Retain sanitized timing and outcome summaries.
