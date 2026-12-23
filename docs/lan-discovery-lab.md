# Isolated LAN change rehearsal

Companion to the [discovery results](lan-discovery.md). These commands
use Bash, GNU timeout, iproute2, util-linux, Python 3 and a Linux kernel
that permits unprivileged user and network namespaces. Run on a disposable
Linux test environment from the checkout. Skip this trial if namespaces
are unavailable. Never run the inner commands in the host namespace.
The lab creates two virtual links within the child namespaces, with no
bridge or route to the physical network.

```bash
lab=$(mktemp -d "$HOME/lan-discovery.XXXXXXXX") || exit 1
go build -buildvcs=false -o "$lab/lantern" ./cmd/lantern || exit 1
go build -o "$lab/fixture" ./cmd/lantern-interop || exit 1
cd "$lab" || exit 1
pwd
```

For the Windows cross-build use `$env:GOOS='linux'` and
`$env:GOARCH='amd64'` in a disposable PowerShell session, build both
commands to files without extensions and use `install -m700` to copy
them into the fresh ext4 lab directory. Run the following entire block
from that directory. Create a new trial directory for each repetition.
The quoted here-document is consumed by the child shell only.

```bash
(
set -eu
mkdir trial
cd trial
unshare -Urn bash -e <<'END'
set -eu
unshare -n sleep 480 &
other=$!
trap 'kill "$other" 2>/dev/null || true' EXIT
sleep .1
peer() { nsenter -t "$other" -n "$@"; }
ip link set lo up
peer ip link set lo up
ip link add left type veth peer name right
ip link set right netns "$other"
ip addr add 192.0.2.1/24 dev left
ip link set left up
peer ip addr add 192.0.2.2/24 dev right
peer ip link set right up
ip -br addr
peer ip -br addr
set -euo pipefail
export HOME=$PWD
mkdir a b
../fixture create -role a a/tree
../fixture create -role b b/tree
a() { env LANTERND_URL=http://127.0.0.1:48171 LANTERN_DAEMON_TOKEN_FILE="$PWD/a/data/.lanternd-token" timeout 12 ../lantern "$@"; }
b() { peer env LANTERND_URL=http://127.0.0.1:48172 LANTERN_DAEMON_TOKEN_FILE="$PWD/b/data/.lanternd-token" timeout 12 ../lantern "$@"; }
../lantern daemon --config "$PWD/a/config" --data-dir "$PWD/a/data" --shared-dirs "$PWD/a/tree" --device-name node-1 --addr 127.0.0.1:48171 --p2p-port 48271 --bootstrap none >a/log 2>&1 &
ap=$!
nsenter -t "$other" -n ../lantern daemon --config "$PWD/b/config" --data-dir "$PWD/b/data" --shared-dirs "$PWD/b/tree" --device-name node-10 --addr 127.0.0.1:48172 --p2p-port 48272 --bootstrap none >b/log 2>&1 &
bp=$!
trap 'kill "$ap" "$bp" "$other" 2>/dev/null || true; wait || true' EXIT
sleep .5
id() { python3 -c 'import sys,json; print(json.load(sys.stdin)["peer_id"])'; }
aid=$(a status --json | id)
bid=$(b status --json | id)
t=$(date +%s%3N)
got=$(a pair --json | python3 -c 'import sys,json; print(json.load(sys.stdin)["invitation"])' | b pair - --json 2>/dev/null | id)
test "$got" = "$aid"
echo pair_ms $(($(date +%s%3N)-t))
retry() {
 for attempt in 1 2 3 4; do
  if "$1" get "$2" "$3" >/dev/null; then echo "$3 attempt $attempt"; return 0; fi
  sleep 1
 done
 return 1
}
check() {
 t=$(date +%s%3N)
 retry a node-10:role-b.txt a/"$1"
 cmp b/tree/role-b.txt a/"$1"
 echo "$1 forward_ms" $(($(date +%s%3N)-t))
 retry b node-1:role-a.txt b/"$1"
 cmp a/tree/role-a.txt b/"$1"
 test "$(a status --json | id)" = "$aid"
 test "$(b status --json | id)" = "$bid"
}
check initial
ip link set left down
sleep 6
if a get node-10:role-b.txt a/offline >a/probe 2>&1; then echo unexpected; exit 1; else echo offline_exit $?; fi
test ! -e a/offline
peer ip addr del 192.0.2.2/24 dev right
peer ip addr add 192.0.2.9/24 dev right
ip link set left up
sleep 12
echo before-restored
a peers --json | grep -oE '/ip4/[^"]+' || true
b peers --json | grep -oE '/ip4/[^"]+' || true
check restored
ip link add second type veth peer name extra
ip link set extra netns "$other"
ip addr add 198.51.100.1/24 dev second
peer ip addr add 198.51.100.2/24 dev extra
ip link set second up
peer ip link set extra up
sleep 10
ip link set left down
sleep 12
echo before-alternate
a peers --json | grep -oE '/ip4/[^"]+' || true
b peers --json | grep -oE '/ip4/[^"]+' || true
check alternate
END
)
```

A and B share the disposable filesystem so `cmp` can check the transferred
bytes. The application still goes through separate daemons and network
stacks. The first peer listing is taken before reading over the changed IP.
The second precedes failover reads. Listings show address candidates
of connected peers only. Absence from that list does not prove an empty
address cache. The commands can print local identifiers. Keep output private.

The first pilot used one attempt, the second allowed three, and later
trials allowed four. Replace the attempt list to reproduce those bounds.
Only the final diagnostic trial printed both address lists. Retry
delays are one second. The forward clock includes any retries and
the file comparison. The 12 s client deadline can interrupt a request
before the underlying transport times out. Check the private negative
probe log and confirm no offline output file was created.

On normal exit the trap stops both foreground daemons and the namespace
holder. Check for surviving lab processes, leave the directory, and
remove only the exact disposable directory printed above. Remove logs,
profiles and binaries together. Do not change system namespace permissions
or run the commands with elevated privileges to bypass a failed check.
