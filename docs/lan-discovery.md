# Phase 2.3 LAN discovery reliability

## What the measurements support

On 23 December 2026 the fresh Windows observer found its intended peer
in **100/100** trials. All were under five seconds. The median wait was
**25.67 ms**. This clears both proposed targets on this one host in this
sample. It is insufficient evidence for a 99% population guarantee.
Even assuming independent trials, the one-sided 95% exact lower bound
with zero misses is only 0.05^(1/100), or 97.05%. Repetition on a shared
host also correlates observations. With zero misses it would take at
least 299 independent trials for that bound to reach 99%.

**Do not count address discovery as successful transfer recovery.**
Real daemons in isolated Linux network namespaces could learn the
replacement interface addresses while reads still failed. The physical
[interoperability matrix](interoperability.md) remains 0/6. Wi-Fi,
Ethernet, access point isolation, router reboot, roaming, multicast
filtering on physical switches and macOS were untested. No host adapter,
router, firewall or service settings were changed.

## Fresh process measurements

Windows 11 build 26300 amd64, NTFS, Go 1.27.0, CGO disabled, same
[host and product](reliability-baseline.md) as Phase 2.1. The starting
revision was `32157f3`. The Windows and Linux product SHA-256 values
matched the [Phase 2.2 table](interoperability.md#local-evidence).
These were sequential trials with a separate Windows–WSL pair idle
in the background. Each scenario uses new identities. Times below
are milliseconds. Percentiles use nearest rank and median averages
the middle pair.

| Operation | Success | Min | Median | p95 | p99 | Max | Timeouts |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Passive discovery | 100/100 | 15.36 | 25.67 | 32.75 | 36.14 | 41.67 | 0 |
| Direct invitation redemption | 100/100 | 13.37 | 23.91 | 34.74 | 41.87 | 55.07 | 0 |

The observer starts after the advertiser. Timing begins at ID-only
trust registration after observer readiness. The first positive
`known_addresses` for the expected ID ends the wait. No probes, static
routes, previous pairings or public bootstrap peers are supplied. All
observations took 3–5 polls. This measures remaining wait for learned
addresses, including trust and polling overhead. Discovery can already
run during startup. It does not measure the first multicast packet or
process-launch latency. Pairing uses different profiles and supplies
the expected peer ID and addresses. It checks mutual trust and isolates
redemption from discovery. Do not combine those timings.

### Repeat the Windows measurements

Run in PowerShell 7 from the checkout on a test LAN. Use a new directory.
Reports may contain private logs or paths on failure. Share only sanitized
aggregates. Inspect failures before summarizing successful timings.

```powershell
$d = (New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([guid]::NewGuid()))).FullName
go build -buildvcs=false -o "$d\lantern.exe" ./cmd/lantern
go build -o "$d\bench.exe" ./cmd/lantern-bench
1..100 | ForEach-Object {
  & "$d\bench.exe" -binary "$d\lantern.exe" -scenarios discovery,pairing -poll-interval 5ms -discovery-timeout 10s -scenario-timeout 20s -out "$d\sample$_.json" > $null
  if ($LASTEXITCODE) { "trial $_ exit $LASTEXITCODE" }
}
$reports = Get-ChildItem "$d\sample*.json" | ForEach-Object { Get-Content $_ -Raw | ConvertFrom-Json }
$reports | Group-Object status
foreach ($name in 'discovery','pairing') {
  $times = @($reports.scenarios | Where-Object { $_.name -eq $name -and $_.status -eq 'pass' } |
    ForEach-Object { $_.timings_ms.$name } | Sort-Object)
  if ($times.Count -eq 100) {
    $name
    $times[0], (($times[49]+$times[50])/2), $times[94], $times[98], $times[99]
  }
}
```

## Controlled IP and interface changes

The [Linux procedure](lan-discovery-lab.md) uses Ubuntu 24.04.5 on
WSL 2 with two independent network namespaces. Only test peers can
see each other on these links. Both run the Linux build with different
identities, role-specific fixtures, similar names `node-1` and `node-10`,
no public bootstrap peers and no static peer. A issues an invitation
and B redeems over stdin. The returned ID must match A. Each successful
download is compared byte for byte to the source. Both IDs are checked
again after each completed round.

The first virtual link goes down for six seconds before a negative
read. B then changes from 192.0.2.2 to 192.0.2.9. After restoration
the test waits 12 seconds before A pulls from B, then B from A.
Both nodes subsequently acquire a second interface on 198.51.100.0/24.
After ten seconds the original link goes down again. Reads repeat
12 seconds later. These waits are fixed observation points, not
discovery measurements.

| Stage | First attempt | Eventual success | Evidence |
| --- | ---: | ---: | --- |
| Unassisted invitation | 5/5 | 5/5 | 532, 536, 536, 574 and 541 ms, median 536 ms including issuance, JSON pipelines and process startup |
| Initial pulls | 10/10 | 10/10 | Both directions passed in all five labs |
| While link down | 0/5 | No retry during outage | Expected network-unreachable error, no completed file |
| After IP move, A reads B | 5/5 | 5/5 | 268–280 ms including byte comparison, median 273 ms |
| After IP move, B reads A | 0/5 | 4/5 | All saw a stateless reset. First pilot stopped there. All four retried reads passed on attempt two |
| Alternate interface, A reads B | 2/4 | 4/4 | Two reads hit the old unreachable IP and passed on attempt two |
| Alternate interface, B reads A | 0/4 | 3/4 | All four hit two 12 s client deadlines then a transport inactivity timeout. Three passed on attempt four. One stopped after three attempts |

The diagnostic trial showed both new 198.51.100.x addresses in the
connected peer lists before alternate reads, alongside old addresses.
A then reported a failed UDP send to the old 192.0.2.9 address. This
is direct evidence of stale route use despite new address knowledge.
The source of each cached address cannot be inferred from the list.
The IP-move resets occurred while reading response metadata.
They are consistent with stale connections, but packet-level causation
was not established. No incorrect file or identity passed verification.

One separate sensitivity check replaced both 12-second settling waits
with 75 seconds and allowed just one attempt. Pairing took 547 ms.
The expected offline read failed. All six online pulls passed, including
both directions after the IP change and after interface failover.
This single comparison does not establish a minimum safe wait.

### Isolating the first-read failure

On 24 December 2026, 12 additional isolated trials used the same Linux
binary digest, six-second outage and 12-second settling interval. Each
started in new namespaces with new identities. The offline operation
was an attempted file read by A from B. All six attempts failed with
network unreachable and left no destination. Pairing passed 12/12
(median 583 ms, range 560–628 ms). All 24 initial pulls verified.

| B address | A read while offline | First reader after restore | A first read passed | B first read passed |
| --- | --- | --- | ---: | ---: |
| Unchanged | Yes | A | 3/3 | 0/3 |
| Changed | Yes | B | 3/3 | 0/3 |
| Unchanged | No | A | 3/3 | 3/3 |
| Changed | No | A | 3/3 | 3/3 |

Every failed first read reported a stateless reset while reading response
metadata. Each succeeded on the first explicit retry after one second.
Both identities and all delivered bytes matched. No attempt timed out.
The unchanged-address comparisons reproduce the reset without an IP move.
The changed-address trials show it can also occur when B reads first.
For the next regression check, retain the failed offline operation.
A link toggle alone missed this failure in all six trials without it.
These observations do not establish which connection libp2p selected or
explain the separate alternate-interface timeouts.

To repeat, use the [namespace procedure](lan-discovery-lab.md) three
times per row. Stop after the restored reads, before adding the second
link. For unchanged addresses omit both `peer ip addr` changes after
the outage. For no offline read omit the `if a get` line but retain
the six-second wait. To let B read first, replace `check restored`
with the following commands inside the namespace block. Keep the
initial check in its original order.

```bash
retry b node-1:role-a.txt b/restored
cmp a/tree/role-a.txt b/restored
retry a node-10:role-b.txt a/restored
cmp b/tree/role-b.txt a/restored
test "$(a status --json | id)" = "$aid"
test "$(b status --json | id)" = "$bid"
```

### Decision and priorities

1. Treat first-read recovery as **failing** in the controlled failover
   case. Keep it separate from the passive discovery target. Extend the
   lab with transport diagnostics before choosing a fix. In particular,
   [peer resolution](../pkg/lantern/fs.go) accepts an already connected
   peer and libp2p selects the stream connection. Choosing when to retire
   a live connection affects other streams. Replaying a sent request
   would change the [existing recovery contract](networking.md). Agree
   on the connection lifecycle and handling of in-flight operations
   first. No runtime policy was changed.
2. Repeat direct observations on physical hosts with identified peers,
   one link at a time and then both links. Collect fresh, late-join,
   changed-port and post-outage samples separately. Report successful
   reads by peer ID alongside learned addresses, retaining first misses.
3. Before asserting 99%, sample across independent networks and OS
   pairs. Track the fraction under five seconds as well as median and
   tail latency. Do not pool static, direct, cached and fresh trials.

## Windows and WSL changed-port idle trial

One trial used Windows 11 and Ubuntu 24.04.5 on WSL 2, as in Phase 2.2.
Windows redeemed the invitation in 552 ms and verified a 31-byte file.
Ubuntu departed for approximately eight seconds and returned with the
same ID on the new port. The Windows observer initially reported 12
known addresses and no connection. After 630 seconds it reported six
addresses and an open connection. Windows read the expected file in
44 ms including CLI startup. The reverse read also passed. Both hashes
matched. There were no timeouts. The connection was already present at
the second observation, so the time to rediscovery remains unknown.

Use the [two-machine preparation](interoperability.md#prepare-both-hosts)
in two dedicated terminals per OS. Use `studio-1` on Windows and
`studio-01` on Ubuntu. Share only the fixture directory created with
`./fixture create -role a Tree` or `./fixture create -role b Tree` inside
the respective disposable roots. Set the CLI URLs to the loopback
listeners below and token files to each local data directory as in that
procedure. Start Windows first, then Ubuntu. Run only on a test network
with designated peers. Use a fresh configuration path in each profile.

Windows PowerShell

```powershell
./lantern daemon --device-name studio-1 --shared-dirs "$root/Tree" --config "$root/config.json" --data-dir "$root/data" --addr 127.0.0.1:48371 --bootstrap none --p2p-port 48381
```

Ubuntu

```sh
./lantern daemon --device-name studio-01 --shared-dirs "$root/Tree" --config "$root/config.json" --data-dir "$root/data" --addr 127.0.0.1:48372 --bootstrap none --p2p-port 48382
```

1. Compare `./lantern status --json` IDs privately. Create an invitation
   on Ubuntu. On Windows redeem through `./lantern pair - --json` using
   stdin. Check the result ID against Ubuntu. The recorded timing uses
   an in-memory invitation and starts just before invoking the Windows
   CLI. Human paste time is excluded.
2. On Windows run `./lantern get studio-01:role-b.txt before` and check
   SHA-256 against Ubuntu's source. Stop only the test Ubuntu daemon.
   Restart with identical config and data but P2P port 48383. Verify
   its ID and port before starting the idle clock.
3. Query `GET /v1/devices` on the Windows loopback API with local bearer
   authentication, without probing. Wait 630 seconds, then query again.
   Keep the two peers otherwise idle. Background LAN activity including
   other test announcements is possible. The ten-minute address TTL
   can be renewed by mDNS during the wait.
4. Time `./lantern get studio-01:role-b.txt after` on Windows. Then run
   `./lantern get studio-1:role-a.txt after` on Ubuntu. Compare both
   hashes against the original sources and clean up as in Phase 2.2.
   Neither the new port nor an idle interval alone excludes other
   routes. These are reconnection checks, not pure discovery latency.

## Verification

Run the focused test selection in PowerShell or Bash. Existing tests
inject mDNS address events, synthetic refresh times and failed starts,
stale loopback addresses, a paired lookup and a static route. These
controls exercise fallback logic separately from real advertisements.

```sh
go test -count=3 -timeout 3m ./internal/p2p ./pkg/lantern -run 'Test(MDNS|FreshLANDiscovery|LANDiscovery|RemoteFilesRefreshesStaleAddress|StaticPeerRestoresReadWithoutPairedDiscovery|ResolvePeer)'
go test -count=1 -timeout 5m ./...
go vet ./...
go test -race -count=1 -timeout 4m ./internal/p2p ./pkg/lantern -run 'Test(MDNS|FreshLANDiscovery|LANDiscovery|RemoteFilesRefreshesStaleAddress|StaticPeerRestoresReadWithoutPairedDiscovery|ResolvePeer)'
```

The first three checks passed on Windows. The focused race run passed
in Ubuntu on a clean export of `32157f3` with Go 1.26.12 and GCC.
Windows CGO was disabled. All test daemons exited and both disposable
trial roots were removed.

## Opt-in changed-port regression

The [real-daemon test](../internal/bench/lan_regression_test.go) starts
`node-10` first, then `node-1`. The client registers the server ID with
no address and waits for a positive address count before redeeming an
invitation without addresses. This exercises a late join with one-sided
trust already present. It checks the pairing result, both aliases, read
permissions and a 256 KiB SHA-256 verified download. It kills the server,
reuses its profile on a different TCP and UDP port, checks the identity,
waits for address count growth and repeats the read. An optional idle
period comes **after** the count increase. The HTTP APIs bind to loopback.
P2P uses available LAN interfaces.

A count increase is a proxy. It cannot establish which addresses were
retained, their origin, or which connection a read used. Conversely,
address replacement without count growth could time out in this test.
[Separate loopback tests](../internal/p2p/address_change_test.go) inject
mDNS records, check the exact peerstore contents, and verify a new dial
uses the changed port when there is no pre-existing connection.

### Reproduce inside WSL 2

On Windows, build from the repository root in a disposable PowerShell
session. Copy both binaries to a new private directory on Ubuntu ext4
and make them executable. Use a local scratch directory for build outputs.

```powershell
$env:GOOS = 'linux'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
go build -buildvcs=false -o "$d/lantern" ./cmd/lantern
go test -c -o "$d/bench.test" ./internal/bench
```

Here `$d` is the fresh output directory from the Windows measurements.
Run the entire block in Bash from the private Linux directory with the
two executables. The dummy interface exists only inside a new user and
network namespace. Skip when unprivileged namespaces are unavailable.
No external LAN or unrelated peers are needed. The default Go suite
skips this test unless `LANTERN_BENCH_BINARY` is set. Keep that variable
local to the isolated environment. Include any idle wait in the outer
test timeout.

```bash
unshare -Urn bash -eu <<'END'
ip link set lo up
ip link add lan0 type dummy
ip addr add 192.0.2.1/24 dev lan0
ip link set lan0 multicast on up
export LANTERN_BENCH_BINARY="$PWD/lantern"
./bench.test -test.run '^TestLANRegressionRealDaemon$' -test.v -test.count=5 -test.timeout=4m
END
```

For the separate idle control, insert `export LANTERN_BENCH_IDLE=75s`
before the test invocation and use `-test.count=1`. Remove only the two
disposable build directories after checking that the test daemons exited.

### Before the runtime fix

On 24 December the Ubuntu WSL 2 namespace ran the unchanged Linux
product identified above. An initial harness pilot stopped after its
first verified read because the OS assigned different random TCP and
UDP ports. The test now chooses a common free port for both transports
before launch and a different one on restart. The pilot is excluded.

| Five consecutive trials | Passed | Median ms | Range ms |
| --- | ---: | ---: | ---: |
| Address observation after ID-only trust | 5/5 | 1 | 0–3 |
| Invitation issuance and redemption | 5/5 | 528 | 521–570 |
| Initial verified download | 5/5 | 13 | 12–25 |
| Stop and restart on a changed port | 5/5 | 57 | 40–68 |
| Address count increase after readiness | 5/5 | 1 | 0–1 |
| Immediate download after restart | 0/5 | — | All failed near 30 s |

Stage logs round to milliseconds. A zero indicates less than 0.5 ms.
Four reads exceeded the client deadline. One reported a transport
inactivity timeout while reading response metadata. A separate 75 s
idle control passed with a 22 ms verified download after the wait.
Neither a changed IP nor a failed offline request was needed to expose
this changed-port failure. The test forcibly stops the old process,
unlike the graceful Ubuntu departure in the Windows–WSL trial.
