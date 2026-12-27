# Two independent NATs

Run only in a disposable Linux lab with the prerequisites from the
[two-subnet lab](cross-network-lab.md). Build the test executable in
a fresh directory on a Linux filesystem. Keep the three roles together
inside the outer namespace. The 11.x addresses model public IPs for
libp2p classification. There is no uplink, bridge or default route on
the outer router. Never run the inner commands on a host network.

```bash
lab=$(mktemp -d "$HOME/lan-nat.XXXXXXXX")
go test -c -o "$lab/peer" ./internal/p2p
cd "$lab"
```

Save this block as `nat.sh` beside `peer`. Run `bash nat.sh` and
`BLOCK=1 bash nat.sh` separately. Check all logs and counters before
deleting only the verified lab directory.

```bash
set -eu
trial=$(mktemp -d "$PWD/nat.XXXXXXXX")
echo "$trial"
cd "$trial"
unshare -Urn bash -eu <<'END'
export HOME=$PWD
trap 'kill $(jobs -pr) 2>/dev/null || true; wait || true' EXIT
ip link set lo up
ip addr add 11.0.0.1/32 dev lo
echo 1 >/proc/sys/net/ipv4/ip_forward
for n in 1 2; do
  unshare -n sleep 150 & gw=$!
  unshare -n sleep 150 & host=$!
  sleep .2
  g() { nsenter -t "$gw" -n "$@"; }
  h() { nsenter -t "$host" -n "$@"; }
  ip link add "r$n" type veth peer name wan netns "$gw"
  ip addr add "11.0.$n.1/24" dev "r$n"
  ip link set "r$n" up
  g ip link add lan type veth peer name eth0 netns "$host"
  g ip addr add "11.0.$n.2/24" dev wan
  g ip addr add "10.23.$n.1/24" dev lan
  for i in lo wan lan; do g ip link set "$i" up; done
  g ip route add default via "11.0.$n.1"
  g sh -c 'echo 1 >/proc/sys/net/ipv4/ip_forward'
  g iptables -t nat -A POSTROUTING -o wan -j MASQUERADE
  g iptables -A FORWARD -i wan -m conntrack --ctstate NEW -j DROP
  h ip link set lo up
  h ip link set eth0 up
  h ip addr add "10.23.$n.2/24" dev eth0
  h ip route add default via "10.23.$n.1"
  hosts[$n]=$host
  gates[$n]=$gw
done
# No route between the private networks, even via the relay router.
iptables -A FORWARD -d 10.0.0.0/8 -j DROP
if [ "${BLOCK:-0}" = 1 ]; then iptables -A FORWARD -j DROP; fi
iptables -A FORWARD -p tcp -j ACCEPT
iptables -A FORWARD -p udp -j ACCEPT
test -z "$(ip route show default)"
run() {
  local role=$1
  shift
  "$@" env LANTERN_NAT_LAB="$role" timeout -k 2 100 ../peer -test.run '^TestNATLab$' -test.v >"$role.log" 2>&1 &
  pid=$!
}
run relay; relay=$pid
run a nsenter -t "${hosts[1]}" -n; a=$pid
run b nsenter -t "${hosts[2]}" -n; b=$pid
rc=0
wait "$a" || rc=1
wait "$b" || rc=1
kill "$relay" 2>/dev/null || true
wait "$relay" || true
for gw in "${gates[@]}"; do
  g iptables -t nat -nvxL POSTROUTING
  g iptables -nvxL FORWARD
done
iptables -nvxL FORWARD
cat relay.log a.log b.log
exit "$rc"
END
```
