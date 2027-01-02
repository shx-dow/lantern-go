# The daemon API

Use the [OpenAPI contract](../api/openapi.yaml) for routes, request fields,
response schemas, and limits.

The [beta compatibility policy](../SECURITY.md#version-compatibility) covers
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

### Binary downloads

The CLI requests a full file on the same route with the Accept header
`application/vnd.lantern.download.v1`, offset zero, length 8388608 and
`want_file_sha256=true`. This combination opts into streaming. The length
limits the initial JSON range when either daemon lacks streaming support.
Other read requests retain their range behavior.

For a binary response, `Lantern-Size` counts file bytes and
`Lantern-SHA256` commits to the complete file. Each 256 KiB block has a
32-byte raw SHA-256 prefix. The final block can be shorter. An empty file
has no blocks. The HTTP Content-Length includes the prefixes. The client
checks framing, block hashes and the complete file before publishing.
An interrupted binary response fails the download. A JSON response uses
the original verified range loop, starting with the returned bytes.

### Adaptive peer compression

Paired whole-file downloads, single-file pushes and streamed directory
pushes can negotiate Snappy on the peer connection. Both devices must
agree through the `snappy_v1` request and response fields. To disable it,
set `LANTERN_COMPRESSION=off` on either daemon. Older peers, legacy ZIP
uploads and payloads under 64 KiB retain their previous format. No local
HTTP fields or response lengths change.

A download checks two 4 KiB samples before selecting a single compressed
stream. Downloads that fail the probe keep the adaptive stream policy.
Each block of a negotiated stream begins with a big-endian uint32 encoded
length. Bit 31 indicates raw bytes. Blocks decode to at most 256 KiB plus
32 bytes. Tree blocks stay within one manifest, batch, retry or digest.
The sender uses raw bytes unless compression saves at least 12.5% of the
block. Receivers enforce length bounds and verify the original content.

With `LANTERN_DOWNLOAD_TRACE=1`, the receiving daemon logs the logical
framed length and encoded peer payload length for compressed downloads.
These counters exclude control frames and transport overhead.

### Adaptive peer streams

Adaptive streaming leaves the HTTP body and digest rules unchanged. Two revision 6
peers can distribute a paired download of at least 32 MiB across two
libp2p streams. These can share the same underlying connection. The
receiving daemon times the first 4 MiB of framed payload, including local
backpressure. It offers a second stream when that takes over 40 ms and at
most 250 ms. This is a one-time choice for the remaining file. Small files,
older peers and pinned shares retain the single-stream path.

For diagnostics, set `LANTERN_DOWNLOAD_STREAMS=1` on the receiving daemon
to opt out, or `2` to request two streams for eligible transfers even on
a fast path. A single Go execution slot disables parallelism. Set
`LANTERN_DOWNLOAD_TRACE=1` to log the chosen count and probe duration
in microseconds for negotiated transfers. No filenames or tokens are logged
by this diagnostic.

The second stream requests the same rooted file and checks its size. It
must pass the same direct-connection and read-access checks. If setup
fails, the primary continues alone. Once both streams commit, the primary
carries alternating 256 KiB blocks starting at 4 MiB and the secondary
carries the intervening blocks. A failure at that point aborts the download.
Verification and publication still use the original whole-file commitment.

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

## Streaming directory uploads

A directory sent with `lantern put` uses `/lantern/tree/1.0.0` when the peer supports it. The daemon enumerates regular files and directories and skips links and special files. Streaming supports up to 100,000 entries, a 4 MiB manifest, and the existing sender push budget for manifest plus payload. Older receivers, unsupported paths and trees outside those budgets use the existing ZIP transport. A failed or refused streamed write never triggers a second upload.

The receiver checks write access, the target path, overwrite rules, the receiver byte limit and the manifest before accepting file frames. The manifest contains a version byte followed by records with a two-byte big-endian name length, eight-byte signed big-endian size (−1 denotes a directory) and a slash-separated UTF-8 path. Parents precede children. Batches carry at most 256 pieces and 4 MiB of file content. Each piece has a 32-byte SHA-256 prefix, including empty files. Each batch acknowledgement can request one retransmission of specific pieces. A second mismatch aborts the transfer.

The final digest is SHA-256 over the raw manifest digest followed by the ordered raw piece digests. The receiver verifies it before publication and the sender compares the receipt. For streamed trees, `bytes` counts manifest and file content, excluding framing and retries. ZIP transfers retain the archive digest and size. Both paths use the same staged replacement and recovery rules. The source remains live while read, so callers requiring a snapshot should supply one.

### Incremental peer uploads

For regular files and streamed directories of at least 64 KiB, the sender
may offer `delta_v1` in its write request. Only an acknowledgement with
the same flag enables block reuse. Older devices, ZIP fallback, disabled
caching and unavailable receiver storage retain the complete upload path.
Set `LANTERN_DELTA=off` on either daemon to opt out. Downloads and
share-code transfers are unchanged.

With an empty cache the receiver accepts the ordinary full stream and
indexes it locally, avoiding the initial chunk negotiation. Repeated
blocks within that first upload therefore travel in full before compression.
A retry can reuse complete file windows or verified directory batches.

For a populated cache the sender offers chunks in bounded windows, with a SHA-256
digest and length for each. The receiver asks for missing chunks, verifies
every cache hit against the offered hash, and checks the full file or tree
before publication. For an unchanged file, a sender with read and overwrite
access can receive a verified no-op receipt. For a flat directory up to
20 MiB including the manifest, with at most 256 files of at most 4 MiB
each, the receiver can buffer the verified pieces and compare them directly
against the readable destination. A match skips staging file writes.
If the entire name and permission set matches and exactly one regular file
differs, the receiver can sync and replace just that file. Other files
keep their identities. For 2–16 changed files with at least one unchanged sibling, Windows
can stage the edits and move them in a single filesystem transaction.
Unavailable transaction support, additions, deletions, mode changes and
larger batches use the journaled directory replacement. An uncertain
commit returns an error instead of attempting a second publication. Supported filesystems can clone existing files into the
private stage. Each clone is verified against the incoming digest before
use. An unsupported operation or mismatch falls back to writing the
verified bytes. Larger or nested trees retain the staged comparison. Existing entries still require
explicit overwrite. Repeating a failed upload with the same peer identity
and destination reuses verified cached chunks while available. This is
retry-based resumption. No background retry is scheduled.

The receiver retains **uncompressed copies of uploaded blocks**, including
partial and superseded content, under `delta-v1` in its private state
directory. Keep the state directory outside shared and writable roots.
The cache holds up to four peer/destination logs of 132 MiB each.
Each log can have a disposable .idx file of at most 720,936 bytes.
These files contain offsets, lengths and content hashes. A missing or
damaged index can be rebuilt from its log. Cached bytes are rehashed
on every hit. Treat both file types as private. Logs
older than 24 hours since modification are evicted on a later cache open,
not by a timer. To clear retained data, stop the daemon and remove only
its `delta-v1` cache directory. Disabling reuse leaves existing logs in
place. Cached data is disposable and a miss only requires retransmission.

Windows daemons can cache SHA-256 results for regular file uploads of at
least 64 KiB. An open handle excluding writers, a file ID, timestamps,
size and a filesystem USN change record are required for reuse. If the
version cannot be established, the daemon hashes the content. A changed
file is checked on its next use. No idle scanner is required.

Repeat flat folder uploads may offer an optional `tree_sum_v1` with
the existing wire digest. Only a receiver with read and overwrite
authorization can skip the body, after rebuilding and checking the
manifest, permissions and content digests. Unknown options fall back to
the ordinary stream. The in-memory member index holds 4,096 entries.
Up to two optional file digest checkpoint writes run in the background.
Windows energy saver suppresses new checkpoint writes and automatic
secondary download streams. This does not disable the upload block cache.

The private state directory on either endpoint can contain up to 256
96-byte files named `change-v1-XX` with two hexadecimal digits in place of
XX. These hold a hashed version key, a content digest and a checksum.
They persist until overwritten or manually removed. To purge them, stop
the daemon and remove only those slots. Set `LANTERN_DELTA=off` on each
daemon to disable its local digest cache.

The API byte count and digests continue to refer to logical content.
`LANTERN_DELTA_TRACE=1` on the sending daemon reports offered, sent and
reused block bytes before compression. These counts include tree piece
digests and exclude manifests, offers, acknowledgements and framing.
