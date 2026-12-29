# Phase 2.10 alpha readiness

This is the historical Phase 2.10 decision. See the
[alpha.9 rehearsal](alpha9-rehearsal.md) for the updated packaging results
and remaining publication requirements.

**Hold public alpha publication. Continue pre-alpha testing with disposable
profiles.** The release workflow's own archive smoke test failed on the
merged commit. The transfer results below do not waive a packaging failure
or establish physical network compatibility.

## Decision record

On 28 December 2026, remote main was `3296fceb0744f54df0e0f8f7eaeb282c068e0fa7`.
The rehearsal used the synthetic label `v0.1.0-alpha.9`. No tag or release
was created. PRs #202 and #203 were open at inspection. Neither contributed
code to the tested builds. No product or release workflow change is part
of this review.

### Checks before publication

1. Resolve the missing `docs/systemd-lifecycle-lab.md` referenced by
   `docs/configuration.md`. The fix is in #203. Rerun the complete workflow
   on the resulting main commit, including link and checksum checks for the
   final artifacts. Verify any newly introduced install formats separately.
2. Resolve the pending credential handling review in #202, then repeat
   token, upgrade and restart tests on the selected commit. Recheck the
   [discovery advisory and required release decision](../SECURITY.md#dependency-advisory-review)
   with current dependency data. This trial does not grant risk acceptance.
3. Rehearse clean install, pairing in both directions, transfer, service
   restart, upgrade, rollback and uninstall on the native systems proposed
   for an alpha. Record the actual build hashes, operating systems and
   physical connections. Restrict claims to tested targets. Leave
   unverified architectures and background services experimental.

## Packaged compatibility matrix

Built with Go 1.26.12 on Ubuntu 24.04.5 under WSL2, kernel
6.18.58.1-microsoft-standard-WSL2. Used the release workflow's CGO-free
build and package steps. Extracted each archive afresh. All six locally
generated checksums matched. These are consistency checks on unsigned
files. They cannot authenticate a publisher.

| Target | Archive and digest | Packaged execution | Documentation |
| --- | --- | --- | --- |
| Linux amd64 | Pass | CLI, MCP, foreground daemon and transfers | Missing guide |
| Windows amd64 | Pass | CLI and MCP on Windows build 26300 | Missing guide |
| Linux arm64 | Pass | Untested | Missing guide |
| Windows arm64 | Pass | Untested | Missing guide |
| macOS amd64 | Pass | Untested | Missing guide |
| macOS arm64 | Pass | Untested | Missing guide |

The Linux amd64 smoke step stopped at the missing guide. An independent
scan of the 20 Markdown files in each extracted tree found the same
missing target. Separate checks on both amd64 executables reported
`0.1.0-alpha.9` and the expected commit, returned success for `help`
and answered MCP `initialize` and `tools/list` over stdin with protocol
`2024-11-05` and 18 tools. This checks enumeration only. No MCP tool
invocation or Windows daemon was tested.

| Executable | SHA-256 |
| --- | --- |
| Linux amd64 | `b55f83842072e5995b98b118eea995ff1053446268ea995f4efbd401ec9536c8` |
| Windows amd64 | `cd1b7fd73dc92d890815f1e97c54dfe6578e8f4765ee749e7c0c1af14e81b359` |
| Linux alpha.8 source build | `b49add35e95bf67dd2b4e62ae4a7b1643fd8ed8518027872ff9d9547edd7a2bd` |

## Repeated Linux trials

Twenty fresh runs of all 11 scenarios passed **220/220**, with no reported
timeouts, hash mismatches or cleanup failures. Each included startup,
discovery without a static address, a separate static-peer read, direct
invitation redemption, first retrieval, warm 256 KiB and 32 MiB reads,
a 16-file directory push, idle sampling, four simultaneous 4 MiB reads
and cancellation with explicit retry of a 64 MiB fetch. Static addresses
do not disable discovery. These counts describe local trials and are
not an estimate of success on a physical network.

| Operation, 20 observations each | Median ms | Min–max ms |
| --- | ---: | ---: |
| Launch to readiness | 40.79 | 28.71–61.19 |
| Remaining discovery wait | 5.33 | 4.13–7.44 |
| Direct invitation redemption | 18.66 | 14.63–26.00 |
| First retrieval | 15.60 | 12.73–23.74 |
| Explicit retry to completion | 415.56 | 385.38–741.40 |

Used the scenario `timings_ms` fields (monotonic elapsed time). Two outer
`duration_ms` values were negative, consistent with wall-clock adjustment
during UTC timestamp subtraction. Excluded all outer totals. The issue
does not affect these operation timers. Discovery can start before the
first poll. Polling was every 5 ms.

### Recovery and compatibility

| Exercise | Result | Evidence |
| --- | --- | --- |
| Fresh discovery, pairing and changed P2P port | 10/10 | No static peer. Verified downloads before and after restart with the same identity. |
| Receiver SIGTERM during fetch and path download | 10/10 | Verified explicit retries. Every interrupted fetch showed 4 MiB progress and a saved offset of zero. Budget for retransmission. |
| Receiver SIGTERM during overwrite | 10/10 files and 10/10 trees | Paused the sender mid-body, checked the original survived and retried after restart. This test uses an in-process sender. |
| Current pair, 5-minute idle lifecycle | 1/1 with transient failure | After an abrupt provider restart the first read returned HTTP 502 with a stateless reset. The next explicit verified download passed. No transparent recovery claim. |
| Alpha.8 provider, current client, provider replaced on restart | 3/3 on retest | The older provider issued the invitation. The client supplied its ID and addresses. This does not cover the opposite pairing direction. |

The long trial lasted 316.52 s and sampled the server 1,442 times during
300 s of idle. Both the single-process 1 s pause and joint 15 s pause
were followed by verified reads. The provider reached readiness 58 ms
after the crash. The trial checked duplicate identity refusal, unchanged
read-only access, a clean restart and denial of the old root after a
configuration change. Process pauses cannot simulate hardware suspend.

The original upgrade test timed out **3/3** at 30 s each before pairing.
The harness treated alpha.8's `/ui` suffix as part of the API base. The
test helper now strips that suffix from the logged address and retains
the same readiness check. Only the upgrade group was repeated with
the corrected helper and unchanged product binaries. All three first
reads after replacement succeeded, followed by verified downloads.
The older executable came from `ff4bd72` with Go 1.26.11 and reports
`dev`. No packaged alpha.8 archive, downgrade or restoration of real
profiles was exercised.

Windows tests and vet passed for the benchmark packages. Linux race
tests, vet and Staticcheck passed for the same packages. The runner
refused a missing argument list and an existing report directory.

All daemon trials ran with synthetic files, fresh private profiles and
loopback plus a dummy multicast interface inside isolated Linux network
namespaces. Windows and WSL share one machine. **No physical pairs tested**
out of Windows–Windows, Windows–Linux, Windows–macOS, Linux–Linux,
Linux–macOS and macOS–macOS. See the [prior interoperability work](interoperability.md)
for older local results. No inference about sleep, power loss, network
partitions, long-term operation or cross-network discovery follows from
these trials.

## Reproduction

Use a disposable Linux checkout with Go modules and toolchains already
cached, Bash, iproute2, util-linux, GNU coreutils and unprivileged namespaces.
Use a trusted archive and checksum file for the same build. To reproduce
the local packaging run, execute the [release workflow](../.github/workflows/release.yml)
build and package steps for all six targets at the recorded main revision,
using the synthetic tag and version without the leading v for the linker.
Generate checksums and run the archive smoke step separately. Build dates
change hashes between runs. Keep the trial script and corrected benchmark helper from this review.

```bash
set -euo pipefail
export CGO_ENABLED=0 GOPROXY=off
lab=$(mktemp -d)
mkdir "$lab/old"
git archive v0.1.0-alpha.8 | tar -x -C "$lab/old"
(cd "$lab/old" && go build -buildvcs=false -o "$lab/alpha8" ./cmd/lantern)
(cd dist && sha256sum -c SHA256SUMS)
tar -xzf dist/lantern_v0.1.0-alpha.9_linux-amd64.tar.gz -C "$lab"
export LANTERN_LIFECYCLE_BINARY="$lab/linux-amd64/lantern"
bash scripts/alpha-trials.sh "$LANTERN_LIFECYCLE_BINARY" "$lab/alpha8" "$lab/reports"
```

Run the longer lifecycle check independently. In this rehearsal it overlapped
the repeated trials in a separate namespace. Do not use its resource
measurements as an isolated performance baseline.

```bash
unshare -Urnmpf --kill-child --mount-proc bash -e <<'END'
ip link set lo up
ip link add lab type dummy
ip addr add 10.25.0.1/24 dev lab
ip link set lab multicast on up
LANTERN_LIFECYCLE_IDLE=5m go test -v -count=1 -timeout 9m \
  -run '^TestDeviceLifecycle$' ./internal/bench
END
```

Inspect all 20 JSON summaries and any errors, then the individual test
results in `recovery.log` and `upgrade.log`. Keep reports private. They
can contain local paths and identifiers. Delete the disposable directory
after review.
