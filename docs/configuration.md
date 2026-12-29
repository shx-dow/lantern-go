# Configure the daemon

The daemon keeps its identity, pairings, and token in a per-user directory that
survives a reboot. It prints the path on startup.

## Setup without the interactive guide

Flags or redirected input or output skip the guide. For example,
`lantern setup --shared-dirs "$HOME/Share"` shares that folder on first
setup. Use `lantern setup --json` for a readiness result in scripts.
`lantern setup --config-only` prompts for missing values without starting
the service and defaults to `~/Share`. To update the name and shared folders
in a valid configuration, run `lantern setup --config-only --force`.
This preserves other supported settings. Restart the daemon to apply changes.
If the file contains invalid JSON, [repair it first](troubleshooting.md#repair-a-configuration-file).

## Run at sign-in

The per-user registration runs as you and needs no administrator rights.
`lantern service status` reports its state, and `lantern service uninstall`
removes it.

Uninstall removes the startup registration and its flags. It stops the managed
daemon on Linux and macOS. On Windows the current process keeps running.
Your identity, token, pairings, configuration and files remain on disk.

Setup never enables writes. If you already enabled writes without setting
`--writable-dirs`, changing shared folders also changes where paired devices
with write access can write.

The service runs `lantern daemon` with the flags you give `service install`.
For example, to allow writes only to an existing Inbox directory, use
`lantern service install --allow-writes --writable-dirs ~/Inbox`.
You must also grant write access to individual devices.

Let transfers finish before reinstalling. Supply **all** desired flags each
time. Installation resolves relative config, data and writable directory flags
from your current directory. Use absolute paths inside the config file.
Keep the token in the data directory. Service registrations must not contain
secrets.

On Linux, changing the unit (including its executable path or flags) triggers
a restart. Reinstalling an unchanged unit leaves an active process alone.
On macOS, reinstalling reloads the LaunchAgent. On Windows, changes apply
at the next sign-in. If you previously started Lantern another way, remove
that startup entry first. Lantern checks for common duplicate registrations,
but cannot detect every wrapper, scheduled task or custom supervisor.

For the isolated Linux systemd upgrade and removal trial, see the
[systemd lifecycle lab](systemd-lifecycle-lab.md). It records behavior for a
changed executable path, changed flags and an unchanged reinstall.

On Linux, a systemd user service stops when you log out unless lingering is
enabled. If `lantern doctor` warns about this, you can enable lingering.

```sh
loginctl enable-linger "$USER"
```

The Linux and macOS registrations request a restart after a crash. The
Windows startup entry runs once at sign-in. If the daemon exits, use
`lantern setup` with the existing config to start it again, or sign out and
back in. A second daemon cannot use the same identity directory.
See [permissions](permissions.md) before enabling writes.

## Apply name and folder changes

Saving edits in `lantern setup` leaves the running daemon unchanged.
**Removed folders may still be shared until you restart the daemon.**
Let active transfers finish first. Use `lantern service status` to check
whether Lantern is registered to start at sign-in.

For a repeatable isolated service upgrade, crash-restart, idle and removal
check, see the [Linux systemd lifecycle rehearsal](systemd-lifecycle-lab.md).

| How you run Lantern | How to apply your changes |
| --- | --- |
| Linux user service | Run `systemctl --user restart lanternd.service`. |
| Loaded macOS LaunchAgent | Run `launchctl kickstart -k gui/$(id -u)/com.lantern.lanternd` in Terminal, or log out and back in. |
| Windows startup entry | Save your work, sign out and sign back in. |
| Foreground daemon | Press Ctrl+C in its terminal and rerun the same command with the same flags. |
| Custom service | Restart the service with its service manager. |

Run `lantern status` to verify the active device name and `lantern ls` to
check the shared folders. If anything differs, check that the daemon uses
the file you edited. Service flags can override saved settings. A healthy
service manager status alone does not confirm API readiness or active shares.

After a network change or a peer crash, a cached connection can fail on the
first request. Check the destination before retrying a transfer. See
[how paired devices reconnect](networking.md#how-paired-devices-reconnect).

## Settings

`lanternd.json` holds the daemon's settings. `lantern setup` writes it with the
device name and shared directories. Edit it directly for everything else, or
point the daemon at another file with `--config PATH`. It is read at startup, so
a change takes effect on the next start.

| Platform | Path |
| --- | --- |
| Linux | `$XDG_CONFIG_HOME/lantern/lanternd.json`, else `~/.config/lantern/lanternd.json` |
| macOS | `~/Library/Application Support/lantern/lanternd.json` |
| Windows | `%AppData%\lantern\lanternd.json` |

All fields are optional. Command-line flags take precedence.

| Field | Flag | Meaning |
| --- | --- | --- |
| `addr` | `--addr` | HTTP API address, default `127.0.0.1:43782` |
| `p2p_port` | `--p2p-port` | libp2p listen port; `0` or absent picks one |
| `data_dir` | `--data-dir` | identity, pairings, and token |
| `device_name` | `--device-name` | name other devices see |
| `shared_dirs` | `--shared-dirs` | directories paired devices may read |
| `bootstrap_peers` | `--bootstrap` | bootstrap multiaddrs; `["none"]` disables them |
| `relay_addrs` | `--relay` | relay addresses to dial, with automatic reservations only when `--relay-assist` is set |
| `peer_addrs` | `--peer` | full multiaddrs for devices discovery cannot introduce |
| `lan_only` | `--lan` / `--no-lan` | `false` uses the public DHT instead of the LAN |
| `default_ttl_seconds` | `--default-ttl` | share lifetime; `0` never expires |

```json
{
  "device_name": "laptop",
  "shared_dirs": ["/home/you/Share"]
}
```

Two settings stay outside the file.

- **The bearer token.** It lives next to the identity in the data directory, at
  `<data-dir>/.lanternd-token`.
- **Write access.** `--allow-writes` and `--writable-dirs` are start-time
  decisions, because a pairing is not permission to write. The daemon is
  read-only unless started with `--allow-writes`.

## Back up the identity

The identity is the private key behind this device's peer ID. Other devices pair
with that peer ID, so losing the key means pairing every one of them again.
`lantern identity export` writes the key and the pairings to one archive,
encrypted with a passphrase you choose.

```sh
lantern identity export -o lantern-identity.lantern
```

Store the archive securely on another device. You need the passphrase to
recover the private key. Lantern cannot recover a forgotten passphrase. Export is safe while the daemon runs.

Restoring replaces the identity the daemon loaded, so stop the daemon first
(`systemctl --user stop lanternd` on Linux, or the platform's service manager).

```sh
lantern identity import lantern-identity.lantern
```

If an identity already exists, import refuses until you add `--force`. The
previous files are kept beside them as `*.pre-restore-*`. Shared directories,
`--writable-dirs`, and the bearer token belong to the machine, not the identity,
and are not restored.

If import is interrupted or reports an incomplete rollback, keep the daemon
stopped. Save a private copy of the state directory before making changes.
Retry the import from the known-good archive with `--force`, or restore the
previous files by moving each backup from that attempt back to its original
name (`lantern-identity.key` or `trusted_peers.json`). Leave already restored
files in place. If the previous identity had no pairings file, move any new
`trusted_peers.json` aside. Avoid mixing files from different attempts.
Remove leftover `.lantern-restore-*` directories once recovery is complete.
They can contain an unencrypted private key.

[Back to Lantern](../README.md)
