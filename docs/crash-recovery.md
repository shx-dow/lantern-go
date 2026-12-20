# Interrupted transfer and crash recovery

**Fixed in source and verified on Linux ext4.** The original dry-run package
failed the [virtual power cut](#virtual-power-cut) on separate disks. The
[fresh beta.1 package](#packaged-recovery-rehearsal) passed the same scenario
three times. A process exit during directory overwrite used to leave the destination missing,
with the old tree only under a sibling `.lantern-replaced-*` name. Lantern now
records each intended directory replacement in a private journal and reconciles
unfinished replacements automatically on restart before serving writes.

## Recovery contract implemented

Before moving the existing destination aside, the receiver persists a record at
`<state-dir>/recovery/journal.json` through the owner-only atomic file helper
(directory `0700`, file `0600`). A record contains:

- the intended destination, sibling backup path and sibling staging path;
- the writable roots in force when the replacement started;
- the identity of the original tree and of the fully staged replacement tree.

A tree identity combines the persistent filesystem object ID (Windows volume
serial and file index; Unix device and inode) with a SHA-256 digest of every
entry's relative name, type, permissions, file content and symlink target, plus
entry and byte counts. Original and staged identities must differ.

Final directory publication is serialized in-process with recovery, and stays
inside the existing permission `Publish` guard. The journal record is written
before the old tree is moved and removed only after the outcome is complete and
verified.

`Recover` validates each record before touching anything: clean absolute paths,
one sibling parent directory, the `.lantern-replaced-*` and `.lantern-unpack-*`
name prefixes, recorded roots, currently configured writable roots when
supplied, a real non-symlink parent directory, valid identity digests and
counts, and no duplicate or overlapping unfinished record for the same paths.
It then reconciles each record:

| Verified state | Action |
| --- | --- |
| Destination is the staged tree | Keep the completed replacement; remove the verified old backup if it remains. |
| Destination is the original tree | Keep the original; remove a verified leftover staging tree. |
| Destination absent and backup is the verified original | Restore the backup with create-if-absent, verify it at the destination, then remove a verified leftover staging tree. |
| Anything else, including an unrelated destination or a mismatched backup/stage | Leave every existing candidate where it is, keep the journal record, and report an `unresolved` action naming the destination and preserved paths. |

Recovery is idempotent. Repeating it after completion has no actions, and a
restart during recovery after the restore or backup-cleanup steps is safe.

The daemon runs recovery after acquiring the exclusive state-directory lock and
before binding the listener, starting the node, or serving HTTP or writes. It
logs successful actions and returns an error naming the journal and unresolved
actions without starting. The p2p write path also runs recovery before
accepting content, so a non-daemon node or test node recovers lazily; an
unresolved record refuses new writes.

## Results on the working tree based on 20e9a55

The [subprocess tests](../internal/p2p/crash_recovery_test.go) run both peers
over loopback and exit without deferred cleanup at defined steps. The journal
lives in a separate persistent test state directory, so a fresh process opens
the same journal. No test restores a backup with `PublishDirIfAbsent` or edits
a journal by hand.

| Interruption or conflict | Observed result |
| --- | --- |
| Sender ends an accepted file push early | Receiver reports a body error, removes temporary data, and leaves a new destination absent or the original file unchanged. Overwrite retry succeeds. |
| Process exits before publishing a verified file | Original content survives. The journal has no unfinished record and a new push succeeds. |
| Final directory move returns simulated ENOSPC | Receiver reports a placement error, restores the original tree, verifies it, forgets the journal record and removes staging before replying. Restart recovery finds nothing to do; retry succeeds. |
| Process exits between moving the old tree aside and publishing its replacement | The journal record survives. Restart recovery restores the verified original automatically, reports one `restored-original` action, removes the verified staging tree and clears the record. A second recovery reports no actions. Retry succeeds with no replacement or staging debris. |
| Process exits after placement but before a receipt | The complete new file or tree is present. The tree test finds the journal already complete and repeat recovery reports no actions. A missing receipt alone still cannot establish whether a write landed. |
| Write arrives without an explicit startup recovery after the two-move interruption | The write path recovers the original before accepting the new write; the original is back and the new write succeeds. |
| Destination is an unrelated tree, backup identity mismatches, recorded root is outside current writable roots, or a duplicate record is attempted | Recovery reports `unresolved`, preserves all existing candidates and the record, and refuses new writes. Repeating recovery leaves the same state. |
| Recovery is interrupted after restoring the backup or after cleaning the old backup | With the test checkpoint hook panicking between durable steps, the next recovery completes safely as `kept-original` or `kept-replacement` and clears the journal. |
| Process exits during encrypted share download or multi-range read | A nonempty partial exists without a final file. Retrying with the same code and source yields the expected SHA-256 and clears the partial and resume state. This does not measure how much data was retransmitted. |

The [truncation helper](../internal/p2p/fswrite_test.go) connects to the peer,
supplies a digest, verifies acceptance and waits for the failure reply and
stream closure instead of ignoring setup errors.

### Commands and environments

Windows amd64, Go 1.27.0:

```sh
go test -count=1 -timeout 5m ./...
go test -race -count=2 -timeout 5m -run 'Test(InterruptedPushRecovery|DirectoryRecoveryRunsBeforeWrite|UnresolvedRecoveryBlocksWrites|Recovery|InterruptedDownloadRecovery|AuditTruncatedBodyNeverReportedDelivered|FSWriteLeavesNoDebrisOnTruncation)' ./internal/p2p
go test -race -count=1 -timeout 5m -run 'TestDaemonRefuses(Corrupt|Unresolved)Recovery|TestSecondDaemon' ./internal/daemonapp
go vet ./...
```

All passed: 18 packages with tests plus one without tests, the focused race
suite twice, and package vet. The daemon startup tests also prove a corrupt or
unresolved journal stops startup before an identity key is created.

Ubuntu under WSL, amd64, ext4, Go 1.26.12, in an isolated copy:

```sh
go test -race -count=2 -timeout 5m -run 'Test(InterruptedPushRecovery|DirectoryRecoveryRunsBeforeWrite|UnresolvedRecoveryBlocksWrites|Recovery|InterruptedDownloadRecovery|AuditTruncatedBodyNeverReportedDelivered|FSWriteLeavesNoDebrisOnTruncation)' ./internal/p2p
go test -race -count=1 -timeout 5m -run 'TestDaemonRefuses(Corrupt|Unresolved)Recovery' ./internal/daemonapp
go test -count=1 -timeout 5m ./internal/p2p ./internal/daemonapp ./internal/daemon
go vet ./...
```

All passed.

## Storage failure rehearsal, 19 December 2026

The test binary used the Go source at `1babb87` plus the disk-full test.
Recovery used the [Linux amd64 beta.1 dry-run package](alpha8-upgrade.md#packaged-beta1-dry-run).
The production Go source matched the package revision.

### Real disk exhaustion

[TestDiskFullPush](../internal/p2p/disk_full_linux_test.go) exhausted real
filesystem blocks during file reception, archive expansion and journal
writing. All three operations reported ENOSPC, preserved the original bytes,
and succeeded on retry after freeing space. The retry verified SHA-256 and
an empty journal. This passed on an 8 MiB tmpfs in a private mount namespace
and a 48 MiB ext4 guest disk. Two race-enabled runs passed on tmpfs.

To repeat on Linux with user namespaces enabled, build outside the constrained
volume and mount a fresh tmpfs only inside the test namespace.

```sh
set -eu
work=$(mktemp -d)
mkdir "$work/volume"
go test -race -c -o "$work/p2p.test" ./internal/p2p
unshare -Urm sh -ec '
  mount -t tmpfs -o size=8M tmpfs "$1/volume"
  LANTERN_TEST_DISPOSABLE_VOLUME="$1/volume" "$1/p2p.test" -test.run "^TestDiskFullPush$" -test.v
' sh "$work"
rm "$work/p2p.test"
rmdir "$work/volume" "$work"
```

### Virtual power cut

Use a disposable QEMU x86-64 guest with two fresh 48 MiB ext4 raw disks,
writeback caching, a RAM-backed root, loopback enabled and no external network.
Mount one disk at `/data` and the other at `/state` with `commit=120` to
control the interval before background commits. These timings deliberately
exercise different persistence orders. They do not measure failure frequency
or physical drive cache behavior.

1. Put a static Linux P2P test binary and the packaged daemon on the RAM disk.
   Create `/state/recovery` and `/data/share/target`. Write the bytes
   `original` without a newline to `target/old.txt`, then run `sync`.
2. Run `TestTransferCrashHelper` alone with
   `LANTERN_TEST_CRASH_PHASE=tree`, `LANTERN_TEST_CRASH_ROOT=/data/share`
   and `LANTERN_TEST_CRASH_STATE=/state`. Exit 77 marks the point between
   directory moves. Use `tree-placed` for the post-placement control.
3. Apply the flush below, signal the host over serial and immediately kill
   only the disposable VM process without guest shutdown. Boot from the
   same disks. Start the packaged daemon with that state directory, share
   and writes enabled. Wait for authenticated HTTP status before inspecting
   the destination, backup, stage and journal.

| Checkpoint | Guest flush before power cut | Result after startup |
| --- | --- | --- |
| Between moves | Neither volume explicitly flushed | Original present |
| Between moves | Both volumes, `sync` | Daemon logged `restored-original`. Original present |
| Between moves | Only state, `sync -f /state` | Daemon logged `kept-original`. Original present |
| Between moves | Only shared files, `sync -f /data` | **Failed on three fresh disk pairs.** Daemon served requests with no destination |
| After placement, before receipt | Neither explicitly flushed | Original present |
| After placement, before receipt | Both volumes | Replacement present |

In the failing case the state volume retained a temporary journal file
without the published `journal.json`. The data volume retained the backup
and staged tree. On the third run the original backup matched the expected
SHA-256 before and after a second restart. Do not infer ownership from a
temporary filename or delete these candidates automatically.

### Persistence ordering retest

On 19 December 2026 we rebuilt both the test binary and the daemon locally
for Linux amd64 and reran the two-disk VM procedure. The changes flush
extracted files, then staging directories from the leaves up. After writing
the journal, the receiver syncs its directory and the state directory before
moving the original. It syncs the shared parent after each move, before
discarding a verified backup and before clearing the journal. Rollback and
startup recovery also persist the restored name before retiring the record.

| Guest power cut | Updated result |
| --- | --- |
| Between moves, shared disk flushed alone | Restored original on three fresh disk pairs |
| Between moves, state alone, both or neither explicitly flushed | Restored original in each case |
| After placement, with and without an explicit guest flush | Replacement present in both cases |
| Second interruption during restoration | Original present after two more boots |

To repeat the second interruption, boot the interrupted disks and run the
same helper with phase `restore` before starting the daemon. On exit 77,
cut guest power again without flushing. After reboot the rebuilt daemon
logged `kept-original`, removed the verified stage and retained the original
contents. The next boot also returned the original contents.

All three disk exhaustion cases passed again on the ext4 guest. The
[regression tests](../internal/p2p/crash_recovery_test.go) inject failures
at journal publication, backup, replacement, cleanup and restoration. They
check the returned error, surviving content and repeat recovery.

### Packaged recovery rehearsal

On 20 December 2026 we tested the Linux amd64 archive from
[dry run 50613498520](https://github.com/shx-dow/lantern-go/actions/runs/50613498520)
at `f1ce982`. Its SHA-256 matched the workflow output
(`458efc16c98dfcea2f4474450e3b1149894d766de88f66b0d1d782062ee4bd39`).
The crash helper built from that commit created the interruption points
above. The unmodified packaged daemon handled startup recovery in QEMU.

| Cut point | Result on fresh pairs of 48 MiB ext4 disks |
| --- | --- |
| Between moves, shared disk flushed alone | Original restored in 3/3 runs |
| Between moves, state alone, both or neither flushed explicitly | Original restored in 3/3 runs |
| After placement, with and without explicit flush | Complete replacement retained in 2/2 runs |
| Second cut after restoration, before stage cleanup | Original retained and stage removed on reboot. Original still intact on the next boot |

After each of ten authenticated status checks, we verified the expected
paths and SHA-256 hashes on disk. Each journal had zero entries. No backup or staging
directory remained. An orphaned temporary push archive remained in each case.

We also ran `TestDiskFullPush` on ext4, then repeated it with a temporary
test adapter that replaced the in-process receiver with the packaged daemon.
The adapter granted the loopback test peer read-write access and sent the
same pushes to the daemon. File reception, archive expansion and journal
writes each reported ENOSPC, preserved the original and passed the digest
and journal checks after space was freed and the push retried.

## Lost push receipts

On 20 December 2026 the unmodified Windows and Linux amd64 senders from
[dry run 50613498520](https://github.com/shx-dow/lantern-go/actions/runs/50613498520)
ran against disposable loopback receivers built from `f1ce982`. Each sender
used its packaged daemon, CLI and MCP server. Only the receiver was
instrumented. The tests used separate profiles and temporary read-write
grants. Linux ran in a private WSL network namespace.

To reproduce, return from the receiver's write handler after successful
file publication or directory expansion, just before sending the response.
For the partial case, send the first 128 directory entries with the real
digest and `More=true`, then close the stream. Use a tree with 142 files.
Exercise create and explicit replacement through each interface. Compare
relative file paths and SHA-256 hashes against the source, change the source
bytes, retry without overwrite and compare again.

| Scenario | CLI | HTTP POST /v1/pushes | MCP push |
| --- | --- | --- | --- |
| Normal receipt, 15 controls | Exit 0 | 200 | Success |
| No receipt, 24 file and tree cases across both platforms | Exit 1 | 502 | isError=true |
| First page only, 6 Linux tree cases | Exit 1 | 502 | isError=true |

All 30 interrupted pushes landed with the expected contents. All 30
default retries refused the existing destination and preserved those
contents. An explicit overwrite authorizes another replacement, so a
client must check the destination before deciding whether to repeat it.

The error `read response: read metadata length: EOF` leaves the outcome
ambiguous. Report that placement is unconfirmed and may already have
completed. Keep a definite receiver refusal distinguishable from a
transport failure. These tests cover stream closure, not every timeout
or crash point.

Both packaged MCP servers exited 1 before initialization when either
`LANTERND_URL` or `LANTERN_DAEMON_TOKEN_FILE` was set independently.
The [startup check](../cmd/lantern/mcp.go) applies the print-only flag
restriction to inherited environment settings. The MCP trials used the
default loopback URL and a temporary bearer token instead.

### Lost receipt retest

On 20 December 2026 locally rebuilt Windows and Linux amd64 senders passed
all 15 controls and 30 interrupted cases above. The CLI, HTTP and MCP
responses reported `push unconfirmed`, advised checking the destination
before retrying and retained the underlying EOF. Explicit refusals remained
distinct. All 30 retries with changed content and overwrite disabled were
refused, and the destination hashes stayed unchanged.

The MCP runs used both a custom loopback URL and a token file with no
bearer token in the environment. Startup tests also covered each variable
separately. The earlier dry-run packages still contain both issues.

### Packaged receipt retest

On 20 December 2026 [dry run 50621529885](https://github.com/shx-dow/lantern-go/actions/runs/50621529885)
built `24078e9`. All six archive hashes matched the workflow log. Publication
was skipped. The two tested amd64 packages reported the expected commit.

| Sender | Archive SHA-256 |
| --- | --- |
| Windows | `b4e0021060080171b1a42edf8c4693e1ced4db004c1d19993f813b9c1f64a59e` |
| Ubuntu WSL | `004334baaee784c97a9558f518d432497105004ce6cccea27e8bcaf39730b547` |

Each packaged sender ran against a local receiver built from the same source
with the receipt interruptions described above. Each OS passed nine normal
controls, twelve missing receipts and six partial receipts across CLI, HTTP
and MCP. Every interrupted push reported an unconfirmed outcome with retry
guidance and the underlying EOF. In all 36 cases, the files matched the
source and a default retry with changed bytes was refused without changing
the destination hashes.

MCP initialization passed on each OS with the URL alone, token file alone
and both together. Live MCP pushes used both settings without a bearer
token in the environment.

## Windows NTFS guest rehearsal

On 20 December 2026 we booted a disposable Windows Recovery Environment
guest (10.0.26100.1 amd64) in VirtualBox 7.1.8 with no network adapter.
Two new 512 MiB virtual disks held the NTFS share and state separately.
The Windows test helper used the Go source from `24078e9`. The unmodified
Windows amd64 daemon from [dry run 50621529885](https://github.com/shx-dow/lantern-go/actions/runs/50621529885)
handled recovery. The host powered off the guest without shutdown upon
observing exit 77 from the helper. Each boot used the same share and
state volumes and required an authenticated status response.

- **Between moves.** Before startup the destination was absent. The journal,
  backup and stage were present. Startup reported `restored-original`,
  restored the exact eight bytes of `old.txt` and cleared the journal.
  The stage and backup were gone. A temporary push archive remained.
- **After placement, before the receipt.** The destination contained the
  three expected files with their expected bytes. The journal was empty,
  yet a sibling backup still contained the original eight bytes. A second
  daemon startup left that backup in place. We added a distinct marker to
  the current tree and repeated the post-placement cut on the same disks.
  A second untracked backup contained that marker. Both backups remained
  after authenticated startup, with no journal entries (2/2 reproductions).

### Windows directory flush

The affected build removed the backup recursively, then cleared the
journal on another volume. Windows write-through moves did not cover the
subsequent deletion. The Windows implementation now opens the parent
directory with write access and `FILE_FLAG_BACKUP_SEMANTICS` and calls
`FlushFileBuffers` before retiring the record. Normal publication and
startup recovery use the same ordering. An open, flush or close error at
this step leaves the recovery record in place for a later attempt.

Existing backups left by an earlier build with an empty journal have
no recorded identity. Preserve them for operator review. Never delete
files based on a name prefix.

In the same two-volume guest setup, a locally rebuilt Windows amd64 daemon
and helper passed both post-placement cuts on 20 December 2026. We added
a marker to the old tree for the second run. Neither boot showed a backup
or staging directory before startup. After authenticated startup the new
tree held all three expected files with the expected bytes, the marker was
absent and the journal was empty. A third cut between moves restored the
original tree including its new marker, removed the stage and cleared the
journal. Temporary push archives still remained.
The daemon SHA-256 was
`c14e615bc6f5881edf4ed6f42e2a8fa18fdb8316a55b1c4497eb95d1b057e531`.

### Packaged Windows NTFS retest

On 20 December 2026 [dry run 50654305832](https://github.com/shx-dow/lantern-go/actions/runs/50654305832)
built `aea058b`. The Windows amd64 ZIP matched the workflow SHA-256
`b5241f0f6894f5a5347a3f0958cc1f45a75b8c06a6a2ff03f0bfbaed0dfd090d`.
The guest reported beta.1 at the expected commit. The matching Go test
helper triggered each checkpoint and the unmodified packaged daemon
handled startup on the same two disposable NTFS volumes across boots.

Both cuts after placement passed. Before startup, neither run showed a
backup or staging directory. After authenticated startup the journal was
empty, the three replacement files contained the expected bytes and the
old marker added for the second run was absent.

The third cut interrupted the two moves. The backup and stage were present
and the destination was absent before startup. The daemon reported
`restored-original`, served authenticated status and retained the original
tree including its distinct marker. The journal was empty and the stage
and backup were gone. Each interruption left a temporary push archive.

## Remaining evidence and limitations

- Native macOS/APFS and full Windows installation power cuts, installed service recovery,
  physical drive behavior and network loss between separate devices remain
  unverified.
- The Windows checks require a writable directory handle and a filesystem
  that supports flushing it. Restricted ACLs or unsupported filesystems can
  cause a push or startup recovery to return an error. The guest results
  do not establish physical drive cache behavior.
- Abrupt process exit can still bypass temporary-file cleanup for an orphaned
  `.lantern-push-*` archive file. Recovery acts only on paths named in the
  private journal after identity validation; it never deletes files merely by
  matching `.lantern-*`.
- Directory publication and recovery are serialized within one process and
  anchored by the daemon's exclusive state-directory lock. A local process
  sharing a writable root without that lock can still race the two renames;
  mismatched identities are then preserved and reported as unresolved rather
  than guessed.
