# Phase 2.7 performance

**Keep the 8 MiB read default.** Smaller requests consistently lowered peak
memory here, but took longer in seven of ten paired transfers. The tradeoff
needs a target memory budget and tests on higher-latency links before a
default change. This phase changes only measurement code and documentation.

## Local baseline

On 28 December 2026 the daemon and benchmark came from merged main
`3296fceb0744f54df0e0f8f7eaeb282c068e0fa7` (#200). Ubuntu 24.04.5 under
WSL2 (6.18.58.1-microsoft-standard-WSL2, amd64) reported 16 logical CPUs
(i5-12500H), 5925 MiB RAM, 100 clock ticks/s and ext4 for /tmp. Go 1.26.12,
CGO off, default scheduler and GC, no cache flushing or CPU pinning.
The daemon SHA-256 here was
`0521f1fb8722a535b31cba5e7738a992fa8f717b1e59dd56ade17c21fe063a9b`.

Each row gives the median and observed range over five fresh trials.
All 45 scenarios passed. The two real daemons shared one kernel, filesystem
cache and private network namespace with loopback and a dummy multicast
interface. These results cannot establish physical LAN performance or a
trend against the [Windows baseline](reliability-baseline.md).

| Operation | ms | Payload MiB/s |
| --- | ---: | ---: |
| Launch to ready | 43.16 (33.59–57.52) | — |
| Discovery after readiness | 5.72 (3.34–6.24) | — |
| Direct invitation redemption | 23.94 (14.44–38.11) | — |
| First 256 KiB read | 19.95 (14.05–23.49) | 12.53 (10.64–17.79) |
| Warm 256 KiB read | 8.86 (7.70–16.56) | 28.23 (15.10–32.46) |
| Warm 32 MiB read | 1083.90 (783.50–1334.51) | 29.52 (23.98–40.84) |
| Push 16 files totaling 4 MiB | 271.30 (159.70–299.16) | 14.74 (13.37–25.05) |
| One 8 MiB read | 243.69 (225.16–333.19) | 32.83 (24.01–35.53) |
| Four simultaneous 8 MiB reads | 416.49 (291.02–685.20) | 76.83 (46.70–109.96) |

Discovery uses a fresh observer, peer ID trust and 5 ms polling without a
static address. Discovery can begin before the timer. File reads supply
a static peer and verify size and SHA-256. Warm trials first read a separate
256 KiB fixture. The last two rows alternate order and use wall time from
a common start without warm-up. Four readers delivered more total bytes
per second but also moved four times as much data. These observations
do not justify parallelizing individual downloads.

## Process resources

After a verified 256 KiB read and 200 ms settling, the server then client
each had one 60 s idle window with 602 samples. CPU includes user and kernel
time with one logical CPU equal to 100%. RSS is resident memory.

| Daemon | CPU time | CPU | Mean / max sampled RSS, MiB |
| --- | ---: | ---: | ---: |
| Server | 150 ms | 0.25% | 28.51 / 28.56 |
| Client | 70 ms | 0.12% | 30.43 / 30.43 |

The original idle scenario reported 118.54 s by UTC subtraction despite
120.01 s of measured sampling alone. This is consistent with a wall-clock
adjustment in the VM. The harness now keeps monotonic elapsed time for
scenario and suite totals alongside UTC timestamps. The operation and
sampling intervals above already used monotonic time.

After the timing fix, a separate smoke run passed all 11 scenarios in
8.54 s. Its two 2 s idle windows totaled 4.004 s within a 4.337 s
scenario. The smoke run is excluded from the distributions.

### Five minutes on one pair

One run completed 300 of 300 verified 1 MiB downloads in 300.035 s of
sampling. The test schedules one read per second of the same synthetic
file, checks the digest and residuals, then removes the destination. Read
latency was 41.78 ms median, 61.91 ms p95 (285th sorted value) and
23.41–201.65 ms overall. Median latency in the first and last 60 reads
was 44.24 and 41.10 ms respectively.

| Daemon | CPU over full interval | RSS start / highest sample / end, MiB | Open descriptors start / range / end |
| --- | ---: | ---: | ---: |
| Server | 0.90% | 27.12 / 33.99 / 21.24 | 20 / 18–20 / 18 |
| Client | 2.06% | 28.06 / 44.72 / 29.57 | 20 / 18–20 / 18 |

Each daemon had 31 observations from /proc, before the first read and
after every tenth read. CPU includes the gaps between requests. RSS rose
during warm-up and declined in the final two minutes. No sustained growth
was evident in these samples. They miss in-flight peaks and cannot exclude
slow leaks. Multi-day operation, saturation, distinct files and peer churn
remain untested.

## Controlled request size experiment

Ten additional pairs used the same warm 32 MiB workload. The control
requested 8 MiB per range. A temporary Go build overlay changed only the
benchmark download client to request 2 MiB. Both ran against the same
unchanged daemon binary. Order alternated to reduce bias. All 20 trials
passed integrity checks without timeouts. Medians and ranges follow.

| Request | Transfer ms | MiB/s | Peak RSS MiB | CPU seconds |
| --- | ---: | ---: | ---: | ---: |
| 8 MiB | 878.53 (795.63–1171.96) | 36.44 (27.30–40.22) | 116.86 (100.27–124.69) | 1.52 (1.20–1.86) |
| 2 MiB | 954.32 (795.83–1211.88) | 33.59 (26.41–40.21) | 52.46 (48.62–59.50) | 1.56 (1.30–2.16) |

GNU time covers the whole invocation including setup, verification and
daemon shutdown. Linux reports the largest single-process high-water mark
among the benchmark and waited-for children. It cannot identify which
process peaked or give their combined footprint. CPU sums user and system
seconds. Transfer times exclude setup and independent verification.
Peak RSS fell in every pair. The control itself varied between series,
so use only paired observations to evaluate the candidate. A useful next
experiment would profile allocations separately in the caller and each
daemon before considering a change to buffering.

## Reproduce

Use a disposable Linux source copy of this revision with modules cached,
GNU time and unprivileged user namespaces. Run in Bash at the repository
root. The commands create local binaries and reports. Network changes
are confined to the new namespaces. The only harness timing change since
the measurements affects the outer totals described above.

```bash
set -eo pipefail
export GOPROXY=off CGO_ENABLED=0
go build -buildvcs=false -o lantern ./cmd/lantern
go build -buildvcs=false -o bench ./cmd/lantern-bench
unshare -Urnmpf --kill-child --mount-proc bash -e <<'END'
ip link set lo up
ip link add lab type dummy
ip addr add 10.25.0.1/24 dev lab
ip link set lab multicast on up
for i in 1 2 3 4 5; do
  ./bench -binary "$PWD/lantern" -scenarios startup,discovery,pairing,first_retrieval,throughput_small,throughput_large,directory_transfer -poll-interval 5ms -scenario-timeout 45s -out run$i.json >/dev/null
  for n in $(if (( i%2 )); then echo 1 4; else echo 4 1; fi); do
    ./bench -binary "$PWD/lantern" -scenarios concurrent_transfers -concurrent-files $n -concurrent-bytes 8388608 -scenario-timeout 45s -out c$n-$i.json >/dev/null
  done
done
./bench -binary "$PWD/lantern" -scenarios idle_resources -idle-window 60s -scenario-timeout 150s -out idle.json >/dev/null
END

sed 's/^const ChunkSize = 8 << 20$/const ChunkSize = 2 << 20/' internal/download/download.go > range2.txt
printf '{"Replace":{"internal/download/download.go":"%s/range2.txt"}}\n' "$PWD" > overlay.json
go build -buildvcs=false -overlay overlay.json -o bench2 ./cmd/lantern-bench
sha256sum bench bench2
unshare -Urnmpf --kill-child --mount-proc bash -e <<'END'
ip link set lo up
ip link add lab type dummy
ip addr add 10.25.0.1/24 dev lab
ip link set lab multicast on up
for i in {1..10}; do
  for b in $(if (( i%2 )); then echo bench bench2; else echo bench2 bench; fi); do
    /usr/bin/time -f '%M %U %S' -o "$b-$i.time" ./"$b" -binary "$PWD/lantern" -scenarios throughput_large -scenario-timeout 45s -out "$b-$i.json" >/dev/null
  done
done
LANTERN_PERF_BINARY="$PWD/lantern" go test -v -count=1 -timeout 7m \
  -run '^TestSustainedReads$' ./internal/bench > sustained.log
END
```

Use each JSON scenario's `timings_ms` and `metrics` fields. Select
`transfer` for warm reads, `payload_mib_per_second` for the directory and
`wall` and `wall_mib_per_second` for concurrency. Pair `bench-N` with
`bench2-N` by trial number. The time files contain KiB, user seconds and
system seconds in that order.
