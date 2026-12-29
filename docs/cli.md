# Lantern CLI reference

Use the help from the binary you run. A published build may predate
`help all`, remote `ls`, `put`, guided setup and pairing, or `mcp setup`.

```sh
lantern version
lantern help
lantern help all
lantern help get
lantern daemon --help
```

`lantern help all` lists commands and common flags. Use `lantern help setup`
or `lantern setup --help` for setup options such as `--config-only`.

In the usage below, brackets mark optional arguments. Replace uppercase
placeholders with your values. Quote paths containing spaces.

## Devices and access

| Command | Purpose |
| --- | --- |
| `setup` | Choose a name, shared folders and startup settings. |
| `pair [INVITATION]` | Create or redeem an invitation. Use `pair -` for stdin. |
| `devices` | Show local access and connections in a terminal. Piped or redirected text matches `trust list`. |
| `trust list` | Inspect IDs, tiers and writable roots. |
| `trust add ID [ALIAS]` | Record one side of a pairing. The default tier is read. |
| `trust tier DEVICE TIER` | Change a grant to `read` or `read-write`. |
| `trust roots DEVICE [DIRS...]` | Restrict writes. Omitting directories clears the restriction. |
| `trust remove ID` | Revoke a pairing on this machine. |
| `onboard --source HOST --verify-read FILE` | [Pair over SSH and check a read](agents.md#noninteractive-setup-for-agents). |

## Files

| Command | Purpose |
| --- | --- |
| `ls [DIR]` or `files [DIR]` | List local shares or a directory. |
| `ls DEVICE:[DIR]` or `remote-files DEVICE [DIR]` | List a peer's shares or a directory. |
| `get DEVICE:PATH [DEST]` | Download one file to a new path. |
| `put LOCAL DEVICE:PATH` | Upload a file or directory with the local source first. |
| `push DEVICE:PATH LOCAL` | Upload with the destination first. |
| `send PATH` | Create a share code. Directories arrive as ZIP files. |
| `receive CODE [DIR]` | Download a share to a directory. |

Drive letters stay local. Use `lantern remote-files <alias> [dir]` for a
one-letter alias and `lantern files <dir>` for a local path containing a colon.

Use the full destination name for uploads. Read [transfer behavior](transfers.md)
before using `--overwrite`.

## Services and diagnostics

| Command | Purpose |
| --- | --- |
| `status` | Show daemon state and this device's peer ID. |
| `list [transfers\|history]` | Inspect daemon transfers. |
| `peers` | List connected peers. |
| `discover` | Show this device, paired devices and connections. |
| `doctor [--probe-peers]` | Diagnose setup and optionally dial paired peers. |
| `service install`, `service status`, `service uninstall` | Manage startup at sign-in. |
| `daemon` | Run the daemon in the foreground. |
| `identity export`, `identity import` | [Back up or restore identity and pairings](configuration.md#back-up-the-identity). |
| `connect`, `connect <client>`, `disconnect <client>` | Detect client commands or preview and confirm [MCP registration changes](agents.md#connect-a-client). Append `--dry-run` to preview only. |
| `mcp setup`, `mcp --print-config`, `mcp` | Print [client instructions](agents.md), emit JSON or serve stdio. |

## Scripts and daemon selection

Use `--json` where command help lists it. Check the exit status before
using the result. For example, `lantern devices --json` produces the same
data as `lantern trust list --json`. Keep invitation output private.

By default, `send` and `receive` start an in-process node. Use
`lantern --daemon send ./photo.jpg` to use the running daemon.
Daemon commands use `http://127.0.0.1:43782` by default. Override it with
`LANTERND_URL` or `--daemon-url URL`. Automatic token file lookup applies
only to loopback URLs. See [configuration](configuration.md) for persistent
settings and [the API guide](daemon-api.md) for authentication.

[Back to Lantern](../README.md)
