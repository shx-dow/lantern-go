# Transfer reliability baseline

The audit starts at `4e203bc`. Tests use synthetic files and disposable
profiles. The five transfer-related Go packages passed on Windows before
the fixes.

| Case | Existing coverage and limits |
| --- | --- |
| Cancellation and disconnection | Share stream cancellation and resumed prefixes are covered by `TestReceiveFileStopsPromptlyOnCancellation` and `TestTransferResumesAndVerifiesExistingPrefix`. A paired fetch also reads back and hashes the saved prefix. Path downloads stage a new copy on each attempt. |
| Process interruption | `TestInterruptedDownloadRecovery` and `TestInterruptedPushRecovery` use subprocesses. Recovery from power loss is outside this evidence. |
| Changes to the source | `TestFileRejectsMixedRanges` and `TestFetchOverReadPathVerifiesSenderHash` check that matching range digests alone cannot publish mixed content. |
| Exhaustion and publication | `TestDiskFullPush` exercises writes, archive expansion and journal creation on a bounded disposable Linux filesystem. Publication tests cover competing destinations, failed links and interrupted replacement. |
| Large files, directory trees and concurrency | The benchmark exercises large downloads, directory transfers and concurrent downloads against real daemons. `TestAuditConcurrentPushesNeverBlend` verifies competing pushes cannot combine bytes. |
| Shutdown | Cancellation and abrupt exit are covered separately. Recovery of every kind of active transfer during a graceful service shutdown remains unverified. |

The paired fetch now discards both the stale checkpoint and its partial when
the share reports a different name or size. It still compares the completed
file against the share digest. Path downloads refuse ranges that exceed the
declared total before writing them. Path downloads and share-code receives
also check cancellation before handing the verified file to publication.
A cancel can still race with the final filesystem operation.

## Lab results

On Windows amd64 with Go 1.27.0 and 16 logical CPUs, one run on the patched
build passed all four real-daemon scenarios. The 32 MiB download took
948 ms. The 256-file, 4 MiB directory push took 3.51 s. Four concurrent
4 MiB downloads took 205 ms wall time. In the 64 MiB cancellation trial,
the 4 MiB checkpoint was observed 59 ms after cancellation. The first
retry completed in 834 ms with a matching digest and length. These are
same-host observations with one sample per scenario.

With Go 1.26.12 in WSL 2, all three disk exhaustion cases on a private
16 MiB tmpfs produced ENOSPC at the intended step, preserved the original
destination and succeeded after space was freed.

## Repeat the checks

```sh
go test -count=1 ./internal/download ./internal/storage ./internal/p2p ./internal/daemon ./internal/daemonapp
go vet ./...
```

Use the benchmark commands in the [baseline report](reliability-baseline.md)
with `-scenarios throughput_large,directory_transfer,concurrent_transfers,recovery_interruption -dir-files 256`.
The disk exhaustion test requires an empty, dedicated filesystem of at most
64 MiB. Run it only in an isolated lab with
`LANTERN_TEST_DISPOSABLE_VOLUME` set to that mount.
