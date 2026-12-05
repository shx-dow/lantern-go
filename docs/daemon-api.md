# The daemon API

Every request needs the daemon's bearer token. The CLI and MCP shim find it
themselves for a loopback daemon: `--daemon-token` wins over
`$LANTERN_DAEMON_TOKEN` (or `$LANTERND_TOKEN`), which wins over the token file
in the data directory. The file is read only when the daemon URL is loopback, so
a token from this machine is never sent to another host.

For `curl` and other clients, read the token yourself:

```sh
export LANTERN_DAEMON_TOKEN="$(cat ~/.local/share/lantern/.lanternd-token)"
export LANTERND_URL="http://127.0.0.1:43782"
```

A daemon started with `--data-dir` keeps its token in that directory; point
`$LANTERN_DAEMON_TOKEN_FILE` at the file, or pass `--token-file`.

The full contract is [`api/openapi.yaml`](../api/openapi.yaml). CI parses it
and fails on a duplicate key, an unresolved local `$ref`, an operation with no
`responses` map, or a method and path the daemon's mux does not serve (see
[`api/openapi_test.go`](../api/openapi_test.go)).

Every request body is a small document of paths and flags, capped at 64 KiB. The
cap exists to refuse a mistake, not to be generous.

## List paired devices

```sh
curl -s -H "Authorization: Bearer $LANTERN_DAEMON_TOKEN" \
  http://127.0.0.1:43782/v1/devices
```

Each device has an alias and an `online` flag. `online` is point-in-time: it
reports a live connection, so `false` means not currently connected rather than
down. Asking for something dials on demand, which is how a reachable but idle
device flips to `true`.

`?probe=1` dials every device and adds `reachable` plus a reason for any failure.
`lantern doctor --probe-peers` and the MCP `devices` tool's `probe` argument do
the same thing.
Probes use the same connection recovery as paired file operations. If known
addresses fail, the daemon looks up the paired device through its distributed
discovery rendezvous before dialing again.

## Redeem a pairing invitation from a known device

`POST /v1/pairing/redeem-from/{peer_id}` takes the same invitation body as
`POST /v1/pairing/redeem`. Use it when the caller knows the inviter's peer ID
from a trusted channel, as `lantern onboard` does over SSH. An optional
`addrs` array supplies the inviter's multiaddresses from that channel. The
daemon tries them before discovery and checks the peer ID before sending
the invitation secret.

## Read a file

```sh
curl -s -H "Authorization: Bearer $LANTERN_DAEMON_TOKEN" \
  "http://127.0.0.1:43782/v1/peers/laptop/read?path=$HOME/Share/notes.md"
```

`{id}` is an alias or a peer ID. An alias is resolved through the trust store,
so it only works for a paired device. Content comes back as text when it is
clean UTF-8 and base64 otherwise, with `encoding` saying which.

`path` may be absolute or relative. An absolute path must sit inside one of the
serving device's shared roots. A relative path is resolved inside those roots,
never against the daemon's working directory, so `notes.md` means the shared
`notes.md` and the names a listing returns work as printed. If two shared roots
both hold that name the read is refused as ambiguous rather than guessing; use
the fuller path. The same rules apply to `/stat` and to the listing endpoint.

Reads are capped at 8 MiB per call, with 256 KiB as the default. A partial read
returns a `warning` naming the offset to resume from. To get size and mtime
without the bytes, use `GET /v1/peers/{id}/stat`.

`sha256` is the serving device's digest of `content`, covering exactly the bytes
in that response. A client that writes them to disk verifies this before placing
anything, so the bytes it keeps are the bytes the serving device hashed. A
response with no digest cannot be verified and a download refuses it; that
happens when the serving device predates fs protocol revision 3.

## Fetch by share code

```sh
curl -s -X POST -H "Authorization: Bearer $LANTERN_DAEMON_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"code":"6c41ebc5ced9c01d4a42e7a8674779e0","out_dir":"/home/you/inbox"}' \
  http://127.0.0.1:43782/v1/fetches
```

`out_dir` is where the file lands. Leave it out and the daemon writes to
`~/Downloads`, creating it if needed; the response's `out_dir` is the resolved
directory. A completed fetch reports the file's full path in `out_path`.
Relative destinations are resolved against the daemon's working directory.

## Push a file

The receiving device must be started with `--allow-writes`, and it must have
paired the sender at tier `read-write`. The sender does not need a pairing of its
own: it can address the receiver by raw peer ID, and the receiver's trust decides
whether the write lands. An alias resolves against the sender's own pairings, so
it only works when this device has paired the receiver.

```sh
# on the receiving device
lantern daemon --shared-dirs ~/inbox --writable-dirs ~/inbox --allow-writes
```

```sh
# from the sending device
curl -s -X POST -H "Authorization: Bearer $LANTERN_DAEMON_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"to":"<receiver-peer-id>","path":"./report.txt"}' \
  http://127.0.0.1:43782/v1/pushes
```

A bare `remote_path` is resolved by the receiving device against its first
writable root, so the call above lands in `~/inbox/report.txt`.

An existing file is never replaced unless you pass `"overwrite": true`. The
response carries both the digest of what was sent and the digest the receiver
computed, so a corrupted copy is reported as a failure rather than a success.

Only paths and metadata cross this API. The bytes move peer-to-peer.

## MCP

`lantern mcp` is an MCP server over stdio. It proxies the daemon API and holds no
transfer logic of its own.

```sh
lantern mcp
```

Wire it into an MCP client as one command. Use the absolute binary path: a bare
`"lantern"` fails in clients that do not inherit your shell's `$PATH`.

```json
{
  "mcpServers": {
    "lantern": {
      "command": "/home/you/lantern-go/lantern",
      "args": ["mcp"],
      "env": {
        "LANTERND_URL": "http://127.0.0.1:43782",
        "LANTERN_DAEMON_TOKEN": "<the token in your data dir>"
      }
    }
  }
}
```

Codex uses TOML instead:

```toml
[mcp_servers.lantern]
command = "/home/you/lantern-go/lantern"
args = ["mcp"]

[mcp_servers.lantern.env]
LANTERND_URL = "http://127.0.0.1:43782"
LANTERN_DAEMON_TOKEN = "<the token in your data dir>"
```

Set `LANTERND_URL` to the daemon's real `--addr`. A daemon on `:43792`, as in
the README's static peers example, is not the default port.

Restart the client after editing, because MCP servers load at startup. Then ask
it for something real: `devices` first, then a `read`, then a `push`.

The version the agent sees in `serverInfo` is the one `lantern version` prints.