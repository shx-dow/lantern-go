# Lantern

Move a file between your own devices. Ask your agent for it by name. No account,
no cloud store, and the agent never handles a share code.

Bytes go peer to peer over libp2p. Agents drive it through the CLI, the daemon
HTTP API, or an MCP server.

> **Pre-alpha.** Alpha builds only, with no supported versions and no
> compatibility promise. The write path has had no independent audit. Report a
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
lantern version      # version, commit, build date, toolchain, platform
lantern doctor       # check the setup, and print a fix per problem
lantern help daemon  # every daemon flag
```

The daemon keeps its identity, pairings, and token in a per-user directory that
survives a reboot. It prints the path on startup.

## Install

Releases are alpha builds. There is no installer, package-manager entry, SDK, or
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

An archive contains the binary and the documentation it links to: `README.md`,
`LICENSE`, `SECURITY.md`, `CONTEXT.md`, and `docs/`. `lantern version` prints the
release version, commit, and build date.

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

Run setup on each device to configure and start its per-user daemon:

```sh
lantern setup
```

On a fresh device, setup uses the hostname and shares no directories unless
you choose them. To share a folder during first setup, use
`lantern setup --shared-dirs "$HOME/Share"`. Setup reuses an existing
configuration and daemon registration, then checks that the local API is
ready. On Windows it also starts the daemon for this sign-in.

To change the name or directories later, edit `lanternd.json` or use
`lantern setup --config-only --force`, then restart the daemon with your
platform's service manager. The command preserves other settings such as
a fixed peer-to-peer port or static peers. Use `lantern setup --config-only`
for interactive configuration without starting a service.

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

Send the string it prints to the other device, however you like, and run this
there:

```sh
lantern pair <invitation>
```

One paste pairs both directions: each device knows the other's name and may read
inside the other's shared directories. The invitation is single use, expires in
ten minutes, and lives only in the daemon's memory, so restarting the daemon
cancels it. It cannot grant writes, because that stays a start-time decision on
the serving device.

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

`lantern discover` lists the devices already paired with this one, connected or
not, so running it again after pairing is how you confirm it took.
`not connected, no known address` means this device has never seen the other one
on the network.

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
lantern remote-files laptop     # the laptop's shared roots
lantern get laptop:notes.md     # writes ./notes.md
```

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
lantern push laptop:Inbox/notes.md ./notes.md
```

`lantern push <device>:<path> <local>` sends one file or a whole directory,
which arrives as a tree. An existing destination is refused unless
`--overwrite` is given; overwriting a directory replaces the whole tree rather
than merging into it.

`lantern files` lists this device's shared roots the same way, and
`lantern trust list` shows what this device is paired with. A pairing opens no
connection: nothing is dialed until a transfer needs it, so an idle device is
normal.

See [the daemon API](docs/daemon-api.md) for reading a file by path and for
pushing.

## Use it from an agent

The MCP server is a stdio shim over the daemon API. It holds no transfer logic,
so it needs the daemon running and the devices already paired. Print a client
entry:

```sh
lantern mcp --print-config
```

Paste the JSON into your MCP client's server configuration (the file and key
differ per client) and restart the client. The entry names this executable and
the daemon URL; the bearer token stays in the daemon's data directory and is not
copied into the config.

Then ask the agent for a file by device and name:

> Read notes.md from laptop.

The agent calls `devices` to resolve the alias, then `read`. The same path from
a terminal, for checking without an agent:

```sh
lantern trust list          # paired devices and their tiers
lantern get laptop:notes.md # writes ./notes.md
```

If the agent says no device matches, run `lantern discover` and `lantern doctor`
on both devices. The pairing or the daemon is usually what needs attention, not
the MCP client.

The browser page (`lantern ui`) is a share-code utility: it sends and receives
codes, and has no pairing or named-device controls. Use the CLI or an agent for
paired reads.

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

## What holds, on every route

- The receiving device resolves the destination, inside its own roots
- Nothing is placed until the sender's digest matches the bytes that arrived
- An existing file or directory is never replaced without an explicit request
- Content is staged and renamed, so a failure leaves the destination as it was
- Permissions come from the directory the content lands in, never widened and
  never taken from the sender

A pairing grants `read` by default. `read-write` is a separate, deliberate
grant, and writes are off entirely unless the daemon runs with `--allow-writes`.
Both gates must pass.

Full model, and what counts as a defect:
[`CONTEXT.md`](CONTEXT.md) and [the README's security notes](#security-notes).

## When something is not working

Run `lantern doctor` first. Every check is read-only, and the failures it exists
for are silent ones that look identical from the outside.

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

```sh
gofmt -w .
go mod tidy
go vet ./...
go test ./...
go test -race ./...
```

CI runs `staticcheck` on Linux. The test suite runs on Linux, Windows, and
macOS, each with `go test -race`.

What a pull request needs, and how to report a problem:
[`CONTRIBUTING.md`](CONTRIBUTING.md).

The framing and the AEAD have fuzz targets, because both trust a length or a
nonce that arrived over a connection. They run their seed corpus as part of
`go test`, and search nightly:

```sh
go test -run XXX -fuzz FuzzReadMetadata -fuzztime 30s ./internal/protocol
```

A nightly run is a workflow you can start by hand from the Actions tab. It
discovers targets with `go test -list`, so a new one is covered the day it is
written rather than the day someone remembers to add it.

Design decisions that the code does not explain, and why they went that way, are
in [`docs/adr/`](docs/adr/). Two to read first:

- [0002](docs/adr/0002-new-pairings-default-to-read.md) if a paired device
  stopped being able to push after an upgrade
- [0003](docs/adr/0003-content-without-a-digest-is-refused.md) if a push **to**
  this device stopped working after an upgrade

## Security notes

To report a suspected vulnerability, use
[private advisory](SECURITY.md). What follows is the model, not a report
channel.

A paired device can read inside that device's shared roots. That is the read
path working as designed, and it lasts until the pairing is removed. Shared roots
are a hard boundary: paths outside them, including through a symbolic link, are
refused.

Pairing is not capability. What a paired device may do is chosen per device and
survives a reboot:

```sh
lantern trust add <peer-id> [alias]                # paired, reads only
lantern trust add <peer-id> nas --tier read-write  # and it may write here
lantern trust tier <alias> read                    # revoke its writes
lantern trust tier <alias> none                    # paired, nothing works
lantern trust roots <alias> ~/inbox                # it may write only there
lantern trust list                                 # each device's tier
lantern trust remove <peer-id>                     # revoke entirely
```

`trust roots` may only narrow a device's writable set. A root outside
`--writable-dirs` is rejected, so an edited pairing record cannot name its way
past the operator's bound. The policy is enforced in the libp2p stream handler,
not only at the HTTP layer, so a peer cannot bypass it by dialing directly.

A share code is a bearer secret, not a short human PIN. Whoever holds one can
consume that share. Requests prove possession with a challenge response before
a share is consumed, chunks use AES-GCM with fresh nonces, and a completed
transfer is checked against a full-file SHA-256.

Reads are encrypted and authenticated by the libp2p transport. A push has no
application-layer key exchange of its own, because there is no share code to
derive a key from. A per-pairing key is planned and does not exist yet.

**Upgrade senders before receivers.** A new sender can still push to an
un-upgraded receiver, because the old build ignores the added field. The reverse
order breaks pushes at once.

## Licence

MIT. See [`LICENSE`](LICENSE).