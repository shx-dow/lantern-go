# Interrupted transfer and crash recovery

**P0 implemented in the working tree; packaged evidence remains open.** A
process exit during directory overwrite used to leave the destination missing,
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

## Remaining evidence and limitations

- Native macOS/APFS behavior, packaged or installed daemon restarts after an
  interrupted replacement, real volume exhaustion during writes, network loss
  between separate devices and power-loss durability remain to verify.
- The journal file is atomically written and flushed before rename, but the
  containing directory is not explicitly fsynced; sudden power loss can still
  lose a recently published journal rename or file system metadata.
- Abrupt process exit can still bypass temporary-file cleanup for an orphaned
  `.lantern-push-*` archive file. Recovery acts only on paths named in the
  private journal after identity validation; it never deletes files merely by
  matching `.lantern-*`.
- Directory publication and recovery are serialized within one process and
  anchored by the daemon's exclusive state-directory lock. A local process
  sharing a writable root without that lock can still race the two renames;
  mismatched identities are then preserved and reported as unresolved rather
  than guessed.
- Confirming a lost-receipt outcome through the CLI, HTTP API and MCP on a
  packaged build remains to be checked.
