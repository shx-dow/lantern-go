# The daemon API

Use the [OpenAPI contract](../api/openapi.yaml) for routes, request fields,
response schemas, and limits.

The [version compatibility policy](../SECURITY.md#version-compatibility) covers
HTTP v1 and MCP. Ignore unfamiliar response fields and send only documented
request fields. Use matching client and daemon versions during normal operation.

Set the bearer token for these loopback examples using the token file in your
daemon's data directory:

```sh
export LANTERN_DAEMON_TOKEN="$(cat ~/.local/share/lantern/.lanternd-token)"
```

Use the daemon's actual data directory if you configured `--data-dir`.
Lantern's CLI and MCP client discover the token file for loopback URLs.

## List paired devices

```sh
curl -s -H "Authorization: Bearer $LANTERN_DAEMON_TOKEN" \
  http://127.0.0.1:43782/v1/devices
```

`online` reports a live connection. Use `?probe=1` to test whether the
device is reachable now.

## Redeem an invitation from a known device

Use `POST /v1/pairing/redeem-from/{peer_id}` when you learned the inviter's
peer ID through a trusted channel, as `lantern onboard` does over SSH.

## Read a file

```sh
curl -sG -H "Authorization: Bearer $LANTERN_DAEMON_TOKEN" \
  --data-urlencode 'path=notes.md' \
  http://127.0.0.1:43782/v1/peers/laptop/read
```

Use a path from the serving device's listing. Supply a fuller path if the
same name exists in more than one shared root. For a ranged read, verify the
returned digest against the decoded bytes of that response before placing
them on disk.

## Fetch by share code

```sh
curl -s -X POST -H "Authorization: Bearer $LANTERN_DAEMON_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"code":"6c41ebc5ced9c01d4a42e7a8674779e0","out_dir":"/home/you/inbox"}' \
  http://127.0.0.1:43782/v1/fetches
```

## Push a file

Enable writes on the receiving device, choose its writable roots, and grant
the sender tier `read-write`. See [the paired-device walkthrough](../README.md#pair-two-devices-then-read-a-file).

```sh
curl -s -X POST -H "Authorization: Bearer $LANTERN_DAEMON_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"to":"<receiver-peer-id>","path":"./report.txt"}' \
  http://127.0.0.1:43782/v1/pushes
```

If a push reports `push unconfirmed`, the receiver may already have saved
the file or directory. Check the remote contents against the source before
retrying. For a directory, compare the full listing and individual file
digests. Avoid enabling overwrite just to bypass an existing destination.
The CLI exits with an error, HTTP returns 502 and MCP sets `isError` when
the receipt cannot be read in full.

## MCP

Run `lantern mcp --print-config` to get the client entry. See
[the MCP setup walkthrough](../README.md#use-it-from-an-agent).
