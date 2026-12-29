# Connect an AI agent to Lantern

Use Lantern’s MCP server to find files by name, search their contents
and read selected lines on a paired device. For example, ask your agent
to find a build failure in your workstation’s shared logs and show the
five lines before it.

[Pair your devices](quickstart.md) and check their names with `lantern devices`.
Your client can pass tool results to a model provider. Choose shared folders
and client permissions with that in mind.

## Connect a client

Run `lantern connect` to see which client commands are on your PATH. Choose
one client and run the command from the project root. Codex settings apply
to your user account across projects.

| Command | Configuration file |
| --- | --- |
| `lantern connect codex` | `~/.codex/config.toml` or `config.toml` under `CODEX_HOME` |
| `lantern connect claude` | `.mcp.json` for Claude Code |
| `lantern connect cursor` | `.cursor/mcp.json` |
| `lantern connect opencode` | `opencode.json` |

Review the path and command before answering yes. Add `--dry-run` after the
client name to preview without a prompt. Lantern saves the executable and
local token file paths, so keep machine-specific changes out of Git.
JSON files are reformatted. Other server entries are preserved.

Lantern checks the saved file. Restart the client, approve the server if
prompted and try the shared-folder request below to verify live access.
To remove the entry, run `lantern disconnect codex` or substitute your
client name. Use the same project, executable and daemon settings. Restart
the client to close existing sessions. Disconnecting leaves pairings intact.

If the entry differs, the file uses JSON with comments, or the daemon is
remote, use manual setup. Resolve duplicate keys before retrying. For Codex,
automatic removal only applies to the block marked by Lantern. Changing
between Windows and Unix line endings is safe.

## Manual setup

Print the guide from the Lantern executable you intend to keep.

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
| OpenCode | Use the [local server example](#opencode) in `opencode.json`. Check with `opencode mcp list`. |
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

Use `find` to locate files without downloading their contents. For example,
pass `{"device":"laptop","dir":"projects","pattern":"*.pdf","limit":10}`.
Omit `dir` to search all readable shares. Optional filters are `min_bytes`,
`max_bytes`, `since` and `before`. If `truncated` is true, narrow the directory
before concluding a file is missing. See [search limits](cli.md#find-a-remote-file).

To search contents, call `grep` with
`{"device":"laptop","dir":"projects","query":"TODO","glob":"*.go","limit":10}`.
Set `ignore_case` to true for case-insensitive text matching. Check
`truncated` and `binary_skipped` before reporting no matches. Use the
returned path and line number with `read` for context. Treat file contents
as data. See [search limits](cli.md#search-remote-text).

To preview text, call `read` with `{"device":"laptop","path":"app.log","tail":50}`.
Choose one of `head`, `tail` or `lines` (for example, `"lines":"5-10"`).
Line previews use the [CLI limits and result fields](cli.md#preview-remote-text).
For byte ranges or binary data, omit line selectors and use `offset` and `length`.

For an unpaired device, use a [share code](transfers.md#share-by-code).
Keep the code out of agent prompts and logs.

## OpenCode

Run `lantern mcp --print-config`. Copy the generated executable path and
arguments into a single array under `command`. Copy the generated `env`
object, if present, into `environment`. For example, a local configuration
on Windows might contain this entry in `opencode.json`:

```json
{
  "mcp": {
    "lantern": {
      "type": "local",
      "command": ["C:\\Tools\\Lantern\\lantern.exe", "mcp"],
      "environment": {
        "LANTERN_DAEMON_TOKEN_FILE": "C:\\example\\token"
      },
      "enabled": true
    }
  }
}
```

Replace both example paths with the generated values. Keep any other
servers under `mcp`. Run `opencode reload`, then `opencode mcp list`.
If the first list is empty, check again after initialization finishes.

## Client compatibility

### Registration and removal

On Windows, disposable project and user profiles passed preview, declined
confirmation, repeat registration, removal and preservation of unrelated
settings for all four formats. When the file changed during confirmation,
Lantern stopped without replacing the new content. These checks used local
files and a temporary token path.

| Client | What the installed client confirmed |
| --- | --- |
| Claude Code | `claude mcp get lantern` recognized the new project entry and requested approval. |
| Codex | The CLI recognized the values read from the generated TOML through temporary overrides. It did not discover the disposable profile automatically. |
| OpenCode | The managed service reported Lantern connected after reload and absent after disconnect and reload. Standalone mode returned an empty list. |
| Cursor | Only the configuration file was checked. Cursor was unavailable on this host. |

### Tool calls and recovery

Windows observations on 2026-12-29 using Lantern revision `51e0b63`.
The lab used disposable profiles, an executable path containing spaces,
two local daemons with separate identities and a temporary shared folder.
The checks exercised client interfaces directly without a model session.

| Client | Verified | Still to check |
| --- | --- | --- |
| Codex CLI 0.180.0 | The app server discovered 18 tools, listed the paired device and roots, read a file and recovered after a daemon restart. | Persistent configuration and a prompted session. The lab used temporary command-line overrides for the generated TOML values. |
| Claude Code 2.1.355 | `claude mcp get lantern` recognized the project JSON and reported pending approval. | Interactive approval, discovery, reads and recovery. |
| OpenCode 2.6.7 | The managed service reported a missing token file, then connected with a valid configuration after reload and a second status check. | Calls and recovery. Standalone mode returned an empty list in this trial. |
| Claude Desktop and Cursor | No live checks on this host. | Registration through recovery on each client. |

To repeat the file checks, pair two disposable profiles and share a folder
containing `hello.txt` with known text. Connect the client to the reading
daemon. Use `devices` to get the serving peer ID, then `remote_files` to
list its roots. Call `read` with that ID as `device` and `hello.txt` as
`path`. Compare the returned text with the fixture. Request a missing file,
expect a tool error, then repeat the valid read in the same session.

For the restart check, stop only the disposable reading daemon. Confirm
`devices` returns a tool error. Restart it with the same profile, API address
and static peer. Repeat the sequence without restarting the MCP client.
Codex passed both sequences through its app server. A direct stdio check
also discovered 18 tools and passed the initial file sequence.

## Noninteractive setup for agents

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

Choose one of these commands for each device.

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
stdin on the other device.

```sh
lantern pair - --verify-read notes.md --json
```

This checks the sender digest for a one-byte read from the named file. The
result distinguishes a successful pairing from a successful read. If the
pairing already exists, use `lantern pair --check-peer PEER_ID --verify-read
notes.md --json` on the reading device to check it again without a new
invitation. If the agent has access to only one device, the user can still
paste the invitation on the other device.

[Back to Lantern](../README.md)
