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
the commands inside the here-document to run on the host. Set `mode`
to one of `none`, `dht`, `discover`, `static`, `nat` or `v6` and repeat in
new trial directories. The two address families run separately.
Only the router process namespace permits forwarding. The bootstrap
daemon, when used, shares that router namespace.

```bash
(
set -eu
trial=$(mktemp -d "$PWD/trial.XXXXXXXX")
cd "$trial"
unshare -Urn bash -e <<'END'
mode=dht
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
  if [ "$mode" = v6 ]; then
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
now() { date +%s%3N; }
cli() {
  local p=$1
  shift
  local -a ns=()
  if [ "$p" != r ]; then ns=( "$p" ); fi
  "${ns[@]}" env LANTERND_URL=http://127.0.0.1:48171 LANTERN_DAEMON_TOKEN_FILE="$PWD/$p/data/.lanternd-token" timeout -k 2 12 ../lantern "$@"
}
start() {
  local p=$1
  shift
  local -a ns=()
  if [ "$p" != r ]; then ns=(nsenter -t "$A" -n); fi
  if [ "$p" = b ]; then ns=(nsenter -t "$B" -n); fi
  "${ns[@]}" ../lantern daemon --config "$PWD/$p/config" --data-dir "$PWD/$p/data" --device-name "node-$p" --addr 127.0.0.1:48171 --p2p-port 48271 "$@" >"$p/log" 2>&1 &
  for i in {1..50}; do
    if cli "$p" status --json >"$p/status" 2>/dev/null; then return; fi
    sleep .1
  done
  exit 2
}
id() { python3 -c 'import sys,json; print(json.load(sys.stdin)["peer_id"])'; }
optsA=(--bootstrap none)
optsB=(--bootstrap none)
if [ "$mode" = dht ] || [ "$mode" = discover ]; then
  start r --bootstrap none
  rid=$(id <r/status)
  optsA=(--bootstrap "/ip4/10.23.1.1/tcp/48271/p2p/$rid")
  optsB=(--bootstrap "/ip4/10.23.2.1/tcp/48271/p2p/$rid")
fi
start a "${optsA[@]}" --shared-dirs "$PWD/a/tree"
aid=$(id <a/status)
if [ "$mode" = static ] || [ "$mode" = nat ]; then
  optsB+=(--peer "/ip4/10.23.1.2/tcp/48271/p2p/$aid")
fi
if [ "$mode" = v6 ]; then
  b ping -6 -c2 -W3 2001:db8:1::2 >/dev/null
  optsB+=(--peer "/ip6/2001:db8:1::2/tcp/48271/p2p/$aid")
  a ss -lntu6
fi
start b "${optsB[@]}" --shared-dirs "$PWD/b/tree"
bid=$(id <b/status)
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
    echo pair_failed $? $(($(now)-t))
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
  fi
}
pull b a first
pull a b first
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

### Interpret the output

- Only an invitation that returns A's ID counts as paired. The failure
  branch adds manual trust so both peers can try reads independently.
  The discovery-only mode uses ID trust from the start. Look for
  `learned_ms` to distinguish success from poll exhaustion.
- Each CLI call gets 12 seconds and two seconds to stop. Status 124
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
