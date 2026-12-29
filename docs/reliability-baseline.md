# Phase 2.1 reliability baseline

## Results

Five consecutive full runs took 24.19–25.41 s each. **53 of 55 scenarios
passed** with no timeouts or integrity failures. The two failures were
checkpoint observations in runs 1 and 2. All five recovery retests passed
after a benchmark-only change. One passing pilot with shorter limits and
a 2 s idle window is excluded. No measurements were discarded within
either series.

Each row shows the median and observed range across five fresh trials.
Five observations are too few for a useful tail percentile or a release
threshold. The comparable JSON fields are `timings_ms` and `metrics`,
excluding setup, cleanup and warm-up unless stated.

| Operation | Passed | Median ms (min–max) | Median MiB/s (min–max) |
| --- | ---: | ---: | ---: |
| Launch to readiness | 5/5 | 57.87 (53.69–77.74) | — |
| Discovery, 2–3 polls | 5/5 | 19.41 (9.19–24.05) | — |
| Static fallback read, 256 KiB | 5/5 | 52.23 (46.49–65.62) | 4.79 (3.81–5.38) |
| Invitation redemption | 5/5 | 24.25 (17.59–33.40) | — |
| First retrieval, 256 KiB | 5/5 | 25.83 (21.80–35.39) | 9.68 (7.06–11.47) |
| Warm read, 256 KiB | 5/5 | 18.67 (17.16–48.12) | 13.39 (5.20–14.57) |
| Warm read, 32 MiB | 5/5 | 506.90 (466.05–564.75) | 63.13 (56.66–68.66) |
| Nested directory push, 16 files totaling 4 MiB | 5/5 | 287.76 (251.37–536.41) | 13.90 (7.46–15.91) |
| Four simultaneous 4 MiB reads, aggregate | 5/5 | 208.19 (187.21–214.79) | 76.85 (74.49–85.47) |

All 20 concurrent downloads verified. Individual times ranged from
139.31 to 214.79 ms. Different payloads and warm-up conditions preclude
a scaling claim. Both the static check and first retrieval use static
peers in separate runs. Their timing difference cannot isolate discovery
cost.

All five idle trials passed with 102 samples per process per window.

| Process | CPU %, median (min–max) | Working set MiB, median (min–max) |
| --- | ---: | ---: |
| Server | 1.09 (0.78–1.56) | 28.93 (28.54–29.12) |
| Client | 1.09 (0.47–1.88) | 29.77 (29.02–30.96) |

### Recovery and failure accounting

The initial harness stopped on a Windows sharing violation opening the
checkpoint after cancellation in 2/5 trials. Neither reached retry.
The other three retried successfully in 492.03–541.12 ms (median
518.07 ms). The failure establishes a race in observing the checkpoint.
Whether those two transfers would have recovered is unknown.

The committed harness polls again on that sharing error within the
existing deadline. The product binary stayed identical. Five isolated
retests each saw a 4 MiB checkpoint and completed on the first explicit
retry. There were no timeouts or hash failures.

| Retest interval | Median ms | Min–max ms |
| --- | ---: | ---: |
| Fetch request through cancellation response | 590.59 | 553.37–799.13 |
| Cancellation response to readable checkpoint | 32.83 | 29.81–40.51 |
| Retry to completion | 504.55 | 478.92–854.82 |

The full-run command below uses the corrected observer, so it will not
recreate the original fail-fast read behavior. To repeat the isolated
retests after building, run the following command.

```powershell
1..5 | ForEach-Object {
  & "$b\bench.exe" -binary "$b\lantern.exe" -out "$b\retry$_.json" -scenario-timeout 45s -discovery-timeout 10s -poll-interval 5ms -scenarios recovery_interruption > $null
  "run $_ exit $LASTEXITCODE"
}
```

## Priorities for further measurement

1. Repeat interruption at multiple offsets and across actual link loss
   and process restarts. Record checkpoint availability and bytes resent
   separately. This is the only scenario with incomplete observations.
2. Repeat discovery, unassisted invitation redemption and first retrieval
   on two physical hosts. Include a separate multicast-blocked control
   before drawing conclusions about fallback.
3. Collect longer idle windows and more repetitions at fixed payloads
   across concurrency levels. Investigate directory and small-read
   variability before proposing performance changes.

## Test environment

Measured on 23 December 2026 on one Windows 11 Home Single Language host
(build 10.0.26300, amd64, NTFS). The Intel Core i5-12500H had 12 cores
and 16 logical processors. Windows reported 16,463,188 KiB of visible
RAM. The shell was PowerShell 7.6.11. Go 1.27.0 built the product with
CGO and VCS stamping disabled.

The product sources matched
`7dff132e734d91b9ce1393fc77f91e843c2629b7`. The measured
executable had SHA-256
`a9cf64d58109efb2e9cad201998496fa4eae3d58d37a45c01ea22aba87b87a7c`.
Build paths and toolchains can change that digest.

Both peers shared the host, scheduler and filesystem cache. There was
no cache flush, CPU pinning or network shaping. These observations
describe same-host behavior. They cannot establish physical LAN bandwidth,
cross-device multicast reliability, WAN performance or behavior after a
power loss. No service installation or firewall change is required.

## Reproduce on Windows

Run in PowerShell at the baseline commit. Use a trusted LAN where mDNS
announcements are appropriate. Each scenario launches fresh foreground
processes with temporary identities, config, tokens, home and data paths.
The HTTP API binds to loopback on an ephemeral port. The P2P listener
uses normal LAN interfaces with random ports and no bootstrap peers.
The harness stops its children and removes profiles after each scenario.
Keep JSON private because failures can contain paths, logs or share codes.

```powershell
git diff --exit-code 7dff132 -- . ':(exclude)docs' ':(exclude)cmd/lantern-bench' ':(exclude)internal/bench'
go version
go env GOOS GOARCH CGO_ENABLED
go test -count=1 -timeout 5m ./...
go vet ./...
$b = (New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([guid]::NewGuid()))).FullName
go build -buildvcs=false -o "$b\lantern.exe" ./cmd/lantern
go build -o "$b\bench.exe" ./cmd/lantern-bench
Get-FileHash "$b\lantern.exe"
1..5 | ForEach-Object {
  & "$b\bench.exe" -binary "$b\lantern.exe" -out "$b\run$_.json" -scenario-timeout 45s -discovery-timeout 10s -poll-interval 5ms -idle-window 10s > $null
  "run $_ exit $LASTEXITCODE"
}
Get-Process lantern -ErrorAction SilentlyContinue | Where-Object Path -eq "$b\lantern.exe"
Get-ChildItem $env:TEMP -Directory -Filter 'lantern-bench-*'
```

Exit 1 warrants checking the JSON failures and cleanup fields. Exit 2
indicates a setup or argument error. The output directory retains the two
executables and reports. A scenario has a 45 s context deadline, including
setup. Startup has a 30 s limit and discovery a 10 s limit. Pairing's
60 s default is capped by the scenario deadline. Local file creation,
verification and cleanup can extend wall time beyond a context deadline.

## Measurement boundaries

- **Readiness** starts before process launch and ends at the first
  authenticated status response with a peer ID. Readiness and discovery
  poll every 5 ms plus scheduling and request time.
- **Discovery** starts after the fresh observer is ready, just before
  trusting the already running server by ID alone. It ends when a
  non-probing devices query returns a positive address count for that ID.
  No static address or transfer primes this measurement. Discovery can
  begin during startup, so an immediate result means addresses were
  available by the first poll. This measures remaining wait including
  trust registration, without identifying the exact multicast packet.
- **Static fallback** supplies a TCP address via `--peer`, preferring
  loopback. It checks for a known address immediately after mutual trust
  and times a verified download separately. LAN discovery remains enabled,
  so this cannot prove which route won or simulate blocked multicast.
- **Pairing** times direct invitation redemption with the expected peer
  ID and addresses. Invitation creation and subsequent mutual read-trust
  checks are outside the timer. Discovery-only redemption is untested.
- **Files** use the product download client and a fresh static pair per
  scenario. First retrieval has no warm-up. Each throughput test first
  downloads a separate 256 KiB file. Concurrent reads start together
  against one pair. Aggregate rate uses total bytes divided by wall time.
  Directory push includes packing and the receipt. Rates count payload
  bytes. Independent SHA-256, file size, tree contents and scratch-file
  checks run outside the operation timers.
- **Idle** follows a 256 KiB read and 200 ms pause. The server and then
  client are sampled for 10 s each at roughly 100 ms intervals. CPU is
  kernel plus user time divided by elapsed time (100% is one logical
  processor). Memory is the mean sampled working set per window.
- **Interruption** uses a 64 MiB share-code fetch after discovery. On
  partial progress the harness cancels via the API, checks cancellation,
  absence of a final file and a nonzero persisted offset, waits 50 ms,
  then explicitly retries into the same directory. Retry timing includes
  terminal polling. A matching final hash and cleared state verify the
  outcome. The offset alone cannot prove how many bytes crossed the wire.
  Process death, link loss and automatic retry were untested.

## Validation

A separate final run of all 11 scenarios with the corrected harness
passed in 25.09 s using the full-run flags above. It is excluded from
the original five-run distribution. A deliberate startup failure with
`-scenarios startup -startup-timeout 1ms` reported a timeout as expected.
No benchmark daemon or temporary profile remained after the runs.
The uncached Windows test suite and `go vet ./...` passed. Race testing
was unavailable with CGO disabled. Other operating systems were not
measured.
