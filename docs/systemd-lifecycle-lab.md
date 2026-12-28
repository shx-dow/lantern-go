# Linux service lifecycle rehearsal

On 27 December 2026, an isolated systemd 255 user manager under Ubuntu
24.04 in WSL 2 ran the real Lantern CLI and daemon. We installed the
`32423fc` build, changed the executable and configuration paths, then
installed the Phase 2.5 build. The running process used the new executable
and received the literal configuration path, including spaces, `%` and
`${HOME}`. An identical reinstall kept the same PID.

After a forced crash, the manager started a replacement once. Restarting
the whole private manager also started the enabled unit. Two uninstalls
left the daemon stopped, the startup link and unit absent, and the identity
and token unchanged. These checks exercise service registration and process
lifetime. They do not establish API readiness or simulate a physical boot.

## Repeat the service check

Use a Bash shell in a Linux development environment with a working user
manager, cgroup delegation and private network namespaces. Run as a normal
user. Set `BEFORE` and `AFTER` to the paths of two Linux Lantern binaries.
Build each from the relevant checkout with `go build -o /path/to/output
./cmd/lantern`. Allow about a minute.

The outer manager runs a uniquely named transient job for at most 150
seconds. Its nested manager has a temporary home, a dedicated runtime
socket, only the test unit directory and a private network. The script
checks the unit search path before each service operation. Only the
nested manager receives the command to kill its test daemon. Successful
runs remove the test directory. If a run fails, inspect the temporary
directory before removing it. It contains a disposable identity and token.

```bash
set -euo pipefail
umask 077
test "$(id -u)" != 0
root=$(mktemp -d "$HOME/.lantern-lab-XXXXXXXX")
outer=lantern-lab-${root##*-}.service
units=$root/config/systemd/user
mkdir -p "$units" "$root/run" "$root/old" "$root/new build 100%"
old=$root/old/lantern
new="$root/new build 100%/lantern"
cp "$BEFORE" "$old"
cp "$AFTER" "$new"
envs=(/usr/bin/env -i PATH=/usr/bin:/bin HOME="$root" XDG_RUNTIME_DIR="$root/run"
      XDG_CONFIG_HOME="$root/config" XDG_DATA_HOME="$root/data"
      SYSTEMD_UNIT_PATH="$units" SYSTEMD_GENERATOR_PATH=
      SYSTEMD_ENVIRONMENT_GENERATOR_PATH= LANG=C.UTF-8)
for target in basic default sockets paths timers shutdown exit; do
  printf '[Unit]\nDescription=Lab %s\nDefaultDependencies=no\n' "$target" > "$units/$target.target"
done
lab_run() {
  local lookup
  lookup=$("${envs[@]}" systemctl --user show -p UnitPath --value) || return 1
  [[ "$lookup" == "$units" ]] || return 1
  "${envs[@]}" "$@"
}
lab_start() {
  systemd-run --user --collect --unit="$outer" -p Delegate=yes -p PrivateNetwork=yes \
    -p RuntimeMaxSec=150 -p TimeoutStopSec=3 -p ProtectSystem=strict \
    -p "ReadWritePaths=$root" "${envs[@]}" /usr/lib/systemd/systemd \
    --user --unit=default.target
  for i in {1..50}; do
    if [[ -S "$root/run/systemd/private" ]] && lab_run true 2>/dev/null; then return 0; fi
    sleep .1
  done
  return 1
}
lab_stop() { systemctl --user stop "$outer"; }
lab_pid() {
  local p
  for i in {1..120}; do
    p=$(lab_run systemctl --user show lanternd.service -p MainPID --value)
    if [[ "$p" =~ ^[1-9][0-9]*$ && "$p" != "${2:-}" && "$(readlink "/proc/$p/exe")" == "$1" && -s "$root/state/.lanternd-token" ]]; then
      echo "$p"
      return 0
    fi
    sleep .1
  done
  return 1
}
cfg="$root/"'config 100% ${HOME}.json'
printf '{}\n' > "$cfg"
lab_start
trap 'lab_stop || true' EXIT
lab_run "$old" service install --data-dir "$root/state"
a=$(lab_pid "$old")
cp "$root/state/lantern-identity.key" "$root/identity.before"
cp "$root/state/.lanternd-token" "$root/token.before"
args=(service install --data-dir "$root/state" --config "$cfg")
lab_run "$new" "${args[@]}"
b=$(lab_pid "$new" "$a")
grep -Fzxq -- "--config=$cfg" "/proc/$b/cmdline"
lab_run "$new" "${args[@]}"
[[ "$(lab_pid "$new")" == "$b" ]]
lab_run "$new" service status
lab_run systemctl --user kill --kill-whom=main --signal=SIGKILL lanternd.service
c=$(lab_pid "$new" "$b")
[[ "$(lab_run systemctl --user show lanternd.service -p NRestarts --value)" == 1 ]]
lab_stop
lab_start
d=$(lab_pid "$new" "$c")
lab_run "$new" service uninstall
[[ ! -e "/proc/$d" && ! -e "$units/lanternd.service" && ! -L "$units/default.target.wants/lanternd.service" ]]
lab_run "$new" service uninstall
cmp "$root/identity.before" "$root/state/lantern-identity.key"
cmp "$root/token.before" "$root/state/.lanternd-token"
lab_stop
trap - EXIT
[[ "$root" == "$HOME"/.lantern-lab-???????? ]]
rm -rf -- "$root"
echo "Private service lifecycle passed"
```

## Separate idle and recovery check

We also ran the baseline daemon (`32423fc`) as a transient user service
with a private loopback network, `Restart=on-failure` and `RestartSec=5`.
A second, disposable daemon reused its own saved profile and a static
address for the first daemon. Both sides paired once. At each checkpoint
we verified both identities and read-only grants, compared the downloaded
bytes in each direction, checked that writes failed with no destination
created and tried to start another daemon against the locked profile.

All five checkpoints passed — initial start, forced crash and supervised
restart, three seconds of process suspension and resumption, six minutes
idle, and an explicit service restart. The token survived the crash.
During the 360.01-second idle interval the provider kept the same PID.
Systemd CPU accounting measured 0.089% of one core, and resident memory
went from 31,502,336 to 32,346,112 bytes using Linux process page counts.
These two samples cannot establish long-term memory behavior. The short
pause tests process scheduling only. Hardware sleep, hibernation and a
24-hour soak require separate evidence.
