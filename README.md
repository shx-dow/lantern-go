# Lantern

Move a file between your own devices. Ask your agent for it by name. No account,
no cloud store, and the agent never handles a share code.

Bytes go peer to peer over libp2p. Agents drive it through the CLI, the daemon
HTTP API, or an MCP server.

> **Pre-alpha.** Alpha builds are experimental. The [beta support policy](SECURITY.md#beta-support)
> starts with the first published beta. The write path has had no independent audit. Report a
> suspected vulnerability through [private advisory](SECURITY.md), not a public
> issue.

## The three ways bytes move

- **Read from a paired device.** The agent asks, the serving device answers
  within its shared roots. No share code and no transfer. This is the path an
  agent uses.
- **Share code.** The original path, and the only way to hand a file to an
  unpaired peer. A code from a paired device resolves onto the read path instead.
- **Push.** The sending device dials the receiver and writes, so an agent can
  place a file without the receiver asking. Takes a whole directory as one write.

Connections are made on demand and held only while something is in flight. A
device that only announces itself opens nothing.

## Build

```sh
go build ./cmd/lantern
```

```sh
lantern help         # common commands and examples
lantern help all     # all commands and flags
lantern version      # version, commit, build date, toolchain, platform
lantern doctor       # check the setup, and print a fix per problem
lantern help daemon  # every daemon flag
```

The daemon keeps its identity, pairings, and token in a per-user directory that
survives a reboot. It prints the path on startup.

## Install

Before updating, follow the [upgrade and rollback steps](SECURITY.md#upgrade-and-rollback).
There is no installer, package-manager entry, SDK, or
UI artifact. A release publishes six archives and one checksum file.

Download the archive for your platform from the
[releases page](https://github.com/shx-dow/lantern-go/releases). Each archive
name carries the release tag, shown here as `<version>`:

| platform | archive |
| --- | --- |
| Linux amd64 | `lantern_<version>_linux-amd64.tar.gz` |
| Linux arm64 | `lantern_<version>_linux-arm64.tar.gz` |
| macOS amd64 | `lantern_<version>_darwin-amd64.tar.gz` |
| macOS arm64 | `lantern_<version>_darwin-arm64.tar.gz` |
| Windows amd64 | `lantern_<version>_windows-amd64.zip` |
| Windows arm64 | `lantern_<version>_windows-arm64.zip` |

`SHA256SUMS` carries one line per archive. Download it beside the archive you
want, then check that one line and unpack. Set `VERSION` to the tag you
downloaded, for example `v0.1.0-alpha.1`.

Linux amd64:

```sh
VERSION=v0.1.0-alpha.1
grep 'linux-amd64\.tar\.gz' SHA256SUMS | sha256sum -c -
tar -xzf "lantern_${VERSION}_linux-amd64.tar.gz"
cd linux-amd64
./lantern version
```

macOS arm64:

```sh
VERSION=v0.1.0-alpha.1
grep 'darwin-arm64\.tar\.gz' SHA256SUMS | shasum -a 256 -c -
tar -xzf "lantern_${VERSION}_darwin-arm64.tar.gz"
cd darwin-arm64
./lantern version
```

Windows amd64, in PowerShell:

```powershell
$version = "v0.1.0-alpha.1"
Get-FileHash ".\lantern_${version}_windows-amd64.zip" -Algorithm SHA256
# Compare the hash with the matching line in SHA256SUMS.
Expand-Archive ".\lantern_${version}_windows-amd64.zip" .
.\windows-amd64\lantern.exe version
```

An archive contains the binary, this guide, the license, the security policy,
and the daemon API guide and OpenAPI contract.

## First run

The binaries are unsigned. macOS and Windows warn the first time one runs. The
warning is about the missing signature, not a damaged file. The checksum above
confirms the archive arrived intact.

macOS, after unpacking:

```sh
# from the directory containing the archive
cd darwin-arm64
xattr -dr com.apple.quarantine .
./lantern version
```

Use `darwin-amd64` on Intel. If macOS still refuses, open System Settings,
Privacy & Security, and allow `lantern` there.

Windows, in PowerShell:

```powershell
Unblock-File .\windows-amd64\lantern.exe
.\windows-amd64\lantern.exe version
```

If SmartScreen appears, choose More info, then Run anyway. Linux needs no extra
step.

Run setup in a terminal on each device.

```sh
lantern setup
```

On the first run, press Enter to use the hostname or type a device name.
Leave the folder prompt blank to share nothing. To share folders, enter
their paths separated by commas and review the list before confirming.
The guide cannot accept a folder with a comma in its full path.
Paired devices with read access can read files throughout those folders.
After you approve setup, Lantern starts the daemon and checks the local API.
If setup installs the service, it also registers Lantern to start at sign-in.

Run `lantern setup` again to review the saved name, shared folders and
startup registration. Press Enter to finish unchanged, or choose one action.
You can rename the device, replace or clear the folder list, change startup
at sign-in, or start a registered service and check its active settings.
Removing the registration can stop Lantern and removes custom service flags.

Restart the daemon after editing the name or folders. Until then, the
previous settings can remain active. Service flags override saved settings.
Setup never enables writes. If you already enabled writes without setting
`--writable-dirs`, changing shared folders also changes where paired devices
with write access can write.

Flags or redirected input or output skip the guide. For example,
`lantern setup --shared-dirs "$HOME/Share"` shares that folder on first
setup. Use `lantern setup --json` for a readiness result in scripts.
`lantern setup --config-only` prompts for missing values without starting
the service and defaults to `~/Share`. Add `--force` to update an existing
configuration.

The per-user registration runs as you and needs no administrator rights.
`lantern service status` reports its state, and `lantern service uninstall`
removes it.

The service runs `lantern daemon` with the flags you give `service install`.
Anything you leave out comes from `lanternd.json`, so a device that should
accept pushes needs its write permission chosen there, not added to the config
file:

```sh
lantern service install --allow-writes --writable-dirs ~/Inbox
```

Installing again replaces the registration, so that is also how a flag is
changed or removed. The registration never contains the daemon token: it is
readable by every local user, and the token stays in the data directory. If a
hand-written unit already runs `lantern daemon`, `service install` names it and
stops rather than leaving two services to fight after the next login.

On Linux, a systemd user service stops when you log out unless lingering is
enabled. `lantern doctor` warns when it is off, and the fix is:

```sh
loginctl enable-linger "$USER"
```

Give each device a different name. It is the label the other devices see. The
daemon serves only inside the directories it is given, and it stays read-only
unless started with `--allow-writes`.

Use `lantern doctor` to diagnose setup or connectivity problems. The CLI and
the MCP server talk to the daemon over
the local API. With the service installed, it keeps running after you close the
terminal and comes back after a reboot; `lantern daemon` in the foreground is
still available for debugging.

## Settings

`lanternd.json` holds the daemon's settings. `lantern setup` writes it with the
device name and shared directories; edit it directly for everything else, or
point the daemon at another file with `--config PATH`. It is read at startup, so
a change takes effect on the next start.

| Platform | Path |
| --- | --- |
| Linux | `$XDG_CONFIG_HOME/lantern/lanternd.json`, else `~/.config/lantern/lanternd.json` |
| macOS | `~/Library/Application Support/lantern/lanternd.json` |
| Windows | `%AppData%\lantern\lanternd.json` |

Every field is optional, and a flag beats the file:

| Field | Flag | Meaning |
| --- | --- | --- |
| `addr` | `--addr` | HTTP API address, default `127.0.0.1:43782` |
| `p2p_port` | `--p2p-port` | libp2p listen port; `0` or absent picks one |
| `data_dir` | `--data-dir` | identity, pairings, and token |
| `device_name` | `--device-name` | name other devices see |
| `shared_dirs` | `--shared-dirs` | directories paired devices may read |
| `bootstrap_peers` | `--bootstrap` | bootstrap multiaddrs; `["none"]` disables them |
| `relay_addrs` | `--relay` | static relays for NAT traversal |
| `peer_addrs` | `--peer` | full multiaddrs for devices discovery cannot introduce |
| `lan_only` | `--lan` / `--no-lan` | `false` uses the public DHT instead of the LAN |
| `default_ttl_seconds` | `--default-ttl` | share lifetime; `0` never expires |

```json
{
  "device_name": "laptop",
  "shared_dirs": ["/home/you/Share"]
}
```

Two things are deliberately not in the file:

- **The bearer token.** It lives next to the identity in the data directory, at
  `<data-dir>/.lanternd-token`.
- **Write access.** `--allow-writes` and `--writable-dirs` are start-time
  decisions, because a pairing is not permission to write. The daemon is
  read-only unless it is started with them.

### Noninteractive setup for agents

When the agent has noninteractive SSH access to the serving device, run
`onboard` on the reading device. Both devices need Lantern on `PATH`, and the
serving device needs a POSIX login shell and an SSH host key already trusted
by the reading device.

```sh
lantern onboard --source laptop --shared-dirs '~/Projects/demo' --verify-read notes.md --json
```

The command starts or reuses both daemons, checks whether each device has
paired with the other, and verifies a read from the chosen file. It passes
the invitation in memory and uses the peer ID returned over SSH to identify
the inviter before sending the secret. It tries the serving device's
addresses returned over SSH before falling back to discovery. This can pair
a Windows reader with a serving device in WSL2 NAT when the Windows reader
can reach its Lantern port. Omit `--shared-dirs` if the serving device
already shares the folder. The single quotes in the example leave `~` for
Lantern to expand on the serving device.

The JSON result includes `source_paired`, `reader_paired`, and
`read_verified`. On failure, `failed_step` identifies where it stopped.
Rerun after fixing the failure. If both pairings already exist, the command
checks the read without minting another invitation.

If the agent reaches the devices through separate command channels, run the
individual commands below.

Run this on each device where the agent can execute commands:

```sh
lantern setup --json
lantern setup --shared-dirs "$HOME/Projects/demo" --json
```

Use the second form on a fresh device when the user has chosen a directory
to share. A fresh setup without shared directories exposes none. Both forms
reuse existing configuration and service arguments. The command reports
`daemon_ready: true` with the device's peer ID and effective shared roots
once the local API responds. If the requested settings differ from an existing
configuration, setup reports the conflict so the agent can surface it.

Mint an invitation with `lantern pair --json` on the device sharing the file.
Pass only its `invitation` field and a newline over an authorized channel to
stdin on the other device:

```sh
lantern pair - --verify-read notes.md --json
```

This checks the sender digest for a one-byte read from the named file. The
result distinguishes a successful pairing from a successful read. If the
pairing already exists, use `lantern pair --check-peer PEER_ID --verify-read
notes.md --json` on the reading device to check it again without a new
invitation. If the agent has access to only one device, the user can still
paste the invitation on the other device.

## Pair two devices, then read a file

On one device, print an invitation:

```sh
lantern pair
```

In a terminal, Lantern prints a command and the invitation's expiry time.
**Keep the invitation private.** Transfer the command privately to the
other device and run it there before it expires. To keep the invitation
out of shell history, run this on the other device instead:

```sh
lantern pair -
```

Paste only the invitation (the part starting with `lantern-pair1.`) on the
next line and press Enter. It works once and expires after ten minutes by
default. Restarting the inviting daemon cancels it.

A new pairing lets each device read the other's shared folders. Pairing
never grants write access or changes existing permissions.

After redemption, the interactive command names the paired device and
checks which folders it shares. An empty list means the device responded
with no shared folders. If the check fails, the pairing still stands.
Check sharing on the other device and retry the `lantern ls` command shown
in the terminal. You do not need another invitation.

The invitation carries only a secret and an expiry. The redeeming device finds
the inviter over the DHT, or over mDNS on a LAN, so both devices must be online
and able to reach each other. If discovery prevents invitation redemption, you can record the pairing on
each device by peer ID. File operations still require a reachable route.
A pairing is one direction at a time: the device that runs `trust add` lets the
named device read from it.

```sh
lantern status      # on the laptop:   peer: 12D3KooW...
lantern status      # on the desktop:  peer: 12D3KooW...

# on the desktop: know the laptop as "laptop"
lantern trust add <laptop-peer-id> laptop

# on the laptop: know the desktop as "desktop" and allow it to read here
lantern trust add <desktop-peer-id> desktop
```

The second command is what allows the desktop to read the laptop. The first
gives the laptop the same access to the desktop, and gives the desktop the name
and address it needs to dial.

Run `lantern devices` to confirm the pairing. **Access on this device** shows
what each paired device can do here. To check what you can do on the laptop,
run the command on the laptop and look for the desktop. Writes also require
the receiving daemon to allow them at the destination.

`connected` means a connection is open now. An idle device can show
`not connected` and still accept a transfer. If the daemon cannot report
the connection state, Lantern shows `unknown`. Listing devices does not
contact them.

Use `lantern trust list` for peer IDs and writable roots or `lantern discover`
for connection details. For scripts, `lantern devices --json` keeps the same
output as `lantern trust list --json`.

For paired operations, Lantern reuses an open connection or tries addresses
learned from local discovery and previous connections. If those addresses
are missing or fail, it looks up the peer through a distributed hash table
(DHT) rendezvous derived from both peer IDs and retries the connection.
When a device's advertised addresses change, its daemon republishes the
rendezvous. A read, list, or push starts only after it connects; a failed
transfer is never replayed automatically.

Connection recovery requires a usable route between the devices. If a
firewall or network address translation blocks every route, the devices can
remain paired while reads and pushes are unavailable. Use
`lantern doctor --probe-peers` to check reachability.

Put a file in the laptop's shared directory, then ask for it from the desktop:

```sh
# on the laptop
echo hello > ~/Share/notes.md

# on the desktop
lantern ls laptop:              # the laptop's shared roots
lantern get laptop:notes.md     # writes ./notes.md
```

Use `lantern ls` to see your own shared roots. To browse a paired device,
put its alias or peer ID before the colon. For example, `lantern ls desktop:projects`
lists the same directory as `lantern remote-files desktop projects`.
For a local name containing a colon, use `lantern files <dir>`.

`lantern get <device>:<path>` takes the alias from pairing or a peer ID. The
path is resolved by the serving device inside its shared dirs, so a name a
listing printed works as typed. `[dest]` may name a file or an existing
directory, and is the current directory when omitted. An existing file is
never replaced, and the destination directory must already exist.

The reverse direction needs two deliberate grants on the receiving device: the
daemon running with `--allow-writes` (and `--writable-dirs`, if the default is
too broad) and this device paired at `read-write`:

```sh
# on the laptop, if it runs as a service:
lantern service install --allow-writes --writable-dirs ~/Inbox

# or, for a foreground daemon:
lantern daemon --allow-writes --writable-dirs ~/Inbox

# in either case, on the laptop:
lantern trust tier desktop read-write
lantern trust roots desktop ~/Inbox

# on the desktop
lantern put ./notes.md laptop:Inbox/notes.md
```

`lantern put` takes the local source first. The equivalent command with the
destination first is `lantern push laptop:Inbox/notes.md ./notes.md`.
Both commands copy a file or a whole directory. Give the full destination
name. If it already exists, the transfer fails unless you pass `--overwrite`.
Overwriting a directory replaces its entire tree.

If Lantern cannot confirm a `put` or `push`, the receiving device may
already have saved the data. **Check the destination before retrying.**
Compare the file or directory on the receiving device with the source.
A missing receipt alone is no reason to use `--overwrite`.

To revoke a peer's write access on the receiving device, run
`lantern trust tier desktop read` (replace `desktop` with the peer's name).
Unpairing or changing that peer's writable roots also invalidates pending
pushes. The receiver may finish receiving the bytes, but refuses to publish
them and reports the refusal to the sender. Restoring access requires a
fresh push. If final placement has already begun, it finishes before the
permission change returns. Revocation does not undo a completed write.

With a loopback daemon (for example, `localhost` or `127.0.0.1`), relative
sources for `push` and daemon-backed `send` start in the directory where you
run `lantern`. The same applies to the output directory for daemon-backed
`receive`, which defaults to that directory. With a non-loopback daemon URL
set via `--daemon-url`, `--daemon=URL`, or `LANTERND_URL`, these paths pass
through unchanged and resolve on the daemon host. The `device:path` destination
for `push` always belongs to the paired device.

`lantern files` lists this device's shared roots the same way, and
`lantern trust list` shows what this device is paired with. A pairing opens no
connection: nothing is dialed until a transfer needs it, so an idle device is
normal.

See [the daemon API](docs/daemon-api.md) for reading a file by path and for
pushing.

## Use it from an agent

Run `lantern setup` on the machine where the MCP client runs. For remote
files, pair the devices and check the name with `lantern devices`. Then
print the setup guide from the Lantern executable you intend to keep.

```sh
lantern mcp setup
```

The guide prints JSON and TOML without editing client files. Copy the block
for your client. In an existing JSON file, merge just the `lantern` entry
under `mcpServers` so you keep your other servers. Keep machine-specific
paths out of version control.

| Client | Where to put the generated settings |
| --- | --- |
| [Claude Code](https://code.claude.com/docs/en/mcp) | Put the JSON in `.mcp.json` at the project root. Review the approval prompt and check with `claude mcp get lantern`. |
| [Claude Desktop](https://modelcontextprotocol.io/docs/develop/connect-local-servers) | Open **Settings → Developer → Edit Config**, save the JSON, then fully quit and reopen the app. |
| [Codex](https://developers.openai.com/codex/mcp/) | Add or update the TOML section in `~/.codex/config.toml`. Check with `codex mcp list`. |
| [Cursor](https://cursor.com/guides/coding-agent-mcp) | Use the JSON in `~/.cursor/mcp.json` for all projects or `.cursor/mcp.json` in one project. Enable Lantern in MCP settings. |
| Other stdio clients | Use the executable path as the command, `mcp` as the single argument, and the generated environment settings. |

The client launches `lantern mcp` itself. Use `lantern mcp --print-config`
for JSON alone. On Windows, keep the escaped backslashes in the generated
blocks. If the client has separate input fields, enter the path normally,
including any spaces.

For a custom local daemon, use `lantern mcp setup --daemon-url URL --token-file FILE`.
The guide also reads `LANTERND_URL` and `LANTERN_DAEMON_TOKEN_FILE`.
Loopback configurations reference the token file by path. For a remote
daemon, use HTTPS and supply `LANTERN_DAEMON_TOKEN` through the client's
secure environment. Keep token values out of URLs, configuration and chat.

To verify, start a new session and substitute a paired name for `laptop`.

> Use Lantern's devices tool to find laptop. Call remote_files with its peer
> ID and list the shared folders.

An empty list means the device returned no shared folders. If the tools are
missing, check the executable path and reload the client. If a tool fails,
run `lantern doctor` and try `lantern ls laptop:` with the same daemon settings.

Unpaired peers and whole directories use the share code:

```sh
lantern send ./path/to/file-or-dir
lantern receive <share-code> [output-directory]
```

## Back up the identity

The identity is the private key behind this device's peer ID. Other devices pair
with that peer ID, so losing the key means pairing every one of them again.
`lantern identity export` writes the key and the pairings to one archive,
encrypted with a passphrase you choose:

```sh
lantern identity export -o lantern-identity.lantern
```

Keep the archive somewhere this machine is not. It holds a private key, so treat
it as one: without the passphrase it is useless, and a forgotten passphrase
cannot be recovered. Export is safe while the daemon runs.

Restoring replaces the identity the daemon loaded, so stop the daemon first
(`systemctl --user stop lanternd` on Linux, or the platform's service manager):

```sh
lantern identity import lantern-identity.lantern
```

If an identity already exists, import refuses until you add `--force`; the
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

## When something is not working

If Lantern cannot find a device, run `lantern devices` to check its name.
For a missing file, list the other device's shared folders with
`lantern ls desktop:`, replacing `desktop` with its name. If the other
device denies access, run `lantern devices` there to see what it allows
this device to do.

For daemon or connection problems, start with `lantern doctor`. Its checks
are read-only.

```sh
lantern doctor                   # or: lantern --daemon-url http://127.0.0.1:43792 doctor
lantern doctor --probe-peers     # also dial each paired device
lantern doctor --json            # for agents
```

It reports on the daemon and its token, whether an advertised address is
actually dialable from another machine, whether the p2p port is pinned, whether
multicast leaves the host, and whether each paired device has a known address.
Add `--probe-peers` to dial each paired device and report reachability. It exits
non-zero when a check fails, so it works as a CI gate.

Two results are warnings rather than failures: an mDNS check that hears
nothing, and an idle paired device. Neither means the setup is broken.

### Static peers

If discovery cannot introduce two devices, for example a WSL2 NAT, a Docker
bridge, or Wi-Fi that blocks multicast, name the address directly:

```sh
lantern daemon --peer /ip4/192.168.1.20/tcp/41002/p2p/<peer-id>
```

Each value is a full multiaddr ending in `/p2p/<peer-id>`. The address is kept
for the running process and dialed on demand. A paired device's address is also
recorded in the trust store, so it survives a restart. Pin the p2p port with
`--p2p-port` on both sides, or the address goes stale on every restart.

In WSL2, use the Windows host's vEthernet address on the WSL side and the WSL
address on the Windows side. Run `lantern doctor --probe-peers` on both after
starting them.

## Development

See the [contributor guide](https://github.com/shx-dow/lantern-go/blob/main/CONTRIBUTING.md)
for submitting a change. See the [security policy](SECURITY.md) for access
boundaries, vulnerability reporting, and upgrade order.

## Licence

MIT. See [`LICENSE`](LICENSE).
