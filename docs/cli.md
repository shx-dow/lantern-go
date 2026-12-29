# Lantern CLI reference

Use `find` for filenames, `grep` for text inside files, `read` for a preview
and `get` for a local copy. Start with the [pairing guide](quickstart.md)
if your devices haven’t connected yet.

Published builds may predate these commands. Check the help from your binary.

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
| `find DEVICE:[DIR] GLOB` | Search readable folders recursively by filename. |
| `grep DEVICE:[DIR] TEXT` | Search for literal text in readable files. |
| `read DEVICE:PATH` | Preview text with `--head N`, `--tail N` or `--lines START-END`. |
| `get DEVICE:PATH [DEST]` | Download one file to a new path. |
| `put LOCAL DEVICE:PATH` | Upload a file or directory with the local source first. |
| `push DEVICE:PATH LOCAL` | Upload with the destination first. |
| `send PATH` | Create a share code. Directories arrive as ZIP files. |
| `receive CODE [DIR]` | Download a share to a directory. |

Drive letters stay local. Use `lantern remote-files <alias> [dir]` for a
one-letter alias and `lantern files <dir>` for a local path containing a colon.

Use the full destination name for uploads. Read [transfer behavior](transfers.md)
before using `--overwrite`.

### Find a remote file

```sh
lantern find desktop: "*.pdf"
lantern find desktop:projects "*.log" --since 2026-01-01 --before 2026-02-01
lantern find laptop: "*" --min-bytes 1048576 --max-bytes 2097152 --limit 10 --json
```

Quote the case-sensitive filename pattern so your shell leaves it intact.
Dates use UTC, including the start date and excluding the end date. Both
size bounds are inclusive. Use a full path from `lantern ls desktop:` if
more than one share contains the same directory name.

Search returns up to 50 paths by default (maximum 200). It visits up to
128 listings and scans up to 10,000 entries. A timeout after 30 seconds
or a failed listing returns an error. JSON includes `files` and `truncated`.
If results may be incomplete, narrow the directory. A listing of 1,000
entries can hide more names, even with a larger result limit.

### Search remote text

```sh
lantern grep desktop:projects "TODO" --glob "*.go"
lantern grep desktop:logs "connection refused" --ignore-case --limit 10 --json
```

Search is recursive. Quote the single-line query (up to 1,024 bytes).
Punctuation matches literally. `--ignore-case` applies to the text only.
Each matching line appears once with its path and one-based line number.
Use `lantern read` with that path and `--lines` for context.

Lantern uses the [file search](#find-a-remote-file) listing limits and reads
verified file ranges onto the requesting device. It searches complete UTF-8
lines in the first 1 MiB of up to 100 nonempty files, up to 8 MiB total.
It returns up to 50 matches by default (maximum 200) and 256 KiB of paths
and line text. Lines that do not fit are skipped. A failed read or a
30-second timeout returns an error.

JSON includes `matches` (each with `path`, `line` and `text`), `binary_skipped`
and `truncated`. If truncated, an empty result cannot rule out a match.
Narrow the directory or filename glob, or use `lantern get` to search a
large file locally.

### Preview remote text

```sh
lantern read desktop:app.log --tail 100
lantern read desktop:main.go --lines 50-120 --json
lantern read desktop:data.csv --head 20
```

Choose one selector. Line numbers start at 1 and include both endpoints.
A final line without a newline counts. A range past the end returns only
available lines. JSON reports `content`, byte `offset`, byte `length`, total
file size in bytes (`total`) and whether the selection reaches the end (`eof`).

Lantern reads in 64 KiB blocks from the beginning for head and ranges,
or from the end for tail. It verifies each block and stops if the reported
size or modification time changes. A preview can scan up to 8 MiB and
return up to 256 KiB of UTF-8 text. Use `lantern get` for larger selections
or binary files.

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
