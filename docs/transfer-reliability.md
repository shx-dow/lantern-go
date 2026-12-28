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
| Shutdown | The isolated SIGTERM trials below cover paired share-code fetch, path download, file push and directory push with bytes already staged. |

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

### Scale and concurrent disk exhaustion

One same-host run in a WSL 2 Linux amd64 network namespace verified a
128 MiB download in 1.90 s, a 4,096-file directory push with 4 MiB of
payload in 9.43 s, and 12 concurrent 4 MiB downloads in 252 ms wall time.
These figures describe the fixture and host used in the lab.

On the 16 MiB tmpfs, two file overwrites started together through the
same receiver both returned ENOSPC and preserved their original files.
After truncating the filler, both explicit retries matched the source.
The concurrent case and the three original exhaustion cases passed
in the full Linux race run.

### Graceful shutdown

All four cases passed five repetitions with the Go 1.26.12 race detector
on the test harness in a WSL 2 network namespace. The daemon binaries were
standard builds. In each trial, the fetch receiver exited cleanly after
SIGTERM. It had reported 4 MiB of progress on a 64 MiB fixture and left
no final file. The saved offset was zero, so the verified retry after
restart downloaded the file from the beginning. Background fetch workers
can lose progress on shutdown even when the daemon exits cleanly.

For the path download, the local API daemon stopped after the caller
staged bytes. The failed download removed its staging file. Retrying
against the restarted daemon produced a file with the expected digest.

For file and directory pushes, the sender withheld the rest of the body
after the receiver wrote staging bytes. The receiver exited on SIGTERM.
The push returned an error and the original destination survived. An
explicit retry after restart placed the new content with the expected
digest. No push staging files remained after retry. These trials interrupt
body transfer. Power loss, native Windows
sign-out and SIGTERM at the commit point remain unverified. The separate
subprocess tests cover abrupt interruption during publication.

## Repeat the checks

```sh
go test -count=1 ./internal/download ./internal/storage ./internal/p2p ./internal/daemon ./internal/daemonapp
go vet ./...
```

Use the benchmark commands in the [baseline report](reliability-baseline.md)
with `-scenarios throughput_large,directory_transfer,concurrent_transfers,recovery_interruption -dir-files 256`.
For the larger run, pass
`-scenarios throughput_large,directory_transfer,concurrent_transfers -large-bytes 134217728 -dir-files 4096 -concurrent-files 12`.
Run the live shutdown trials on a disposable Linux development host that
supports user and network namespaces.

```bash
(
  set -eu
  lab=$(mktemp -d)
  trap 'rm -f -- "$lab/lantern"; rmdir -- "$lab"' EXIT
  go build -o "$lab/lantern" ./cmd/lantern
  export LANTERN_LIFECYCLE_BINARY="$lab/lantern"
  unshare -Urnpf --kill-child --mount-proc bash -e <<'END'
ip link set lo up
ip link add lab type dummy
ip addr add 10.25.0.1/24 dev lab
ip link set lab multicast on up
go test -race -count=5 -timeout 4m ./internal/bench -run '^Test(Fetch|Push)Shutdown$' -v
END
)
```

The disk exhaustion test requires an empty, dedicated filesystem of at most
64 MiB. Run it only in an isolated lab with
`LANTERN_TEST_DISPOSABLE_VOLUME` set to that mount.
