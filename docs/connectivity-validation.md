# Connectivity validation, phases 2.4.4–2.4.8

**Two isolated peers behind separate NAT gateways upgraded from limited
circuits to direct QUIC in 3/3 automatic trials with an AutoNAT observer.**
Without an observer the peers published no circuit address within 75 s.
A relay alone does not guarantee a usable route. No real WAN, public
relay, public DHT, carrier NAT or physical device pair was exercised.

## NAT and relay evidence

Use the [two-NAT lab](two-nat-lab.md). Each peer has a separate network
namespace, private subnet and translating gateway. Both translation counters
advanced. There is no external interface. In automatic trials the helper
passes the configured relay to the production node option and dials it.
The lab shares IDs and circuit addresses out of band. It tests coordination
after introduction, not invitation discovery or a complete daemon workflow
across NATs. Each read requires the expected remote identity, EOF and the
other peer's nine synthetic bytes. The receiving handler also checks the
stream's actual connection. It refuses any circuit or limited connection.

| Condition | Result | Evidence |
| --- | --- | --- |
| Control, manual reservation | 3/3 direct upgrades | Both direct QUIC reads passed in each run. Slower peer finished in 0.39, 0.60 and 0.44 s |
| Manual reservation, forwarding blocked | 0/1 | Both saw a limited circuit and timed out after 35 s waiting for direct |
| Automatic, relay without dial-back | 0/3 | No circuit advertised in 75 s. Blocked and forwarded-TCP variants also stopped at publication |
| Automatic, relay with AutoNAT | 3/3 | Both peers reported private reachability at 17.064–17.073 s, published circuit addresses and observed a limited connection |
| Automatic with observer, forwarding blocked | 0/1 | Limited circuit established. Both hit the 35 s upgrade deadline at 52.18 s elapsed |
| Automatic with observer, explicit TCP route | 1/1 | After 12 s without upgrade, A dialed B's forwarded port. Both reads used direct TCP by 29.24 s |

For automatic successes, A observed the circuit at 17.134, 17.184 and
17.184 s and direct QUIC at 17.386, 17.436 and 17.234 s from startup.
Both handlers verified all six reads by 17.438, 17.491 and 17.337 s
respectively. Direct detection polls every 50 ms. The TCP control uses
a known address and outbound connection reuse. It does not count toward
the hole-punch results. An exploratory manual run leaving unmatched
gateway input to the kernel failed at 35 s, as did a port-pinned variant.
The successful setup silently dropped unsolicited gateway input. These
results depend on gateway behavior.

The lifecycle test separately uses a real loopback relay, a synthetic
advertised address, injected reachability and an accelerated clock. It
checks reservation, advertisement, renewal, address withdrawal on relay
loss and a fresh reservation after reconnect. It does not measure real
lease duration or relay failover across physical networks.

## Route choice and diagnostics

The daemon defaults and `--relay` alone retain their prior behavior.
[Relay assistance](networking.md#optional-relay-assistance) requires an
explicit flag and configured relay addresses. The SDK exposes `RelayAssist`.
No public bootstrap or relay was added. The paired filesystem resolver
has a 30 s overall ceiling, subject to caller cancellation. It validates
direct connections, tries known routes, refreshes via discovery and can
wait up to 10 s within that budget for direct upgrade. It does not enable
limited payload streams or replay a started operation. Resolver tests
simulate cancellation, limited-only and upgraded connections. The NAT
helper independently checks real streams below that resolver.

A first candidate forced direct dialing even on ordinary routes, bypassing
libp2p backoff. With forwarding rejected, reads took 8,078 and 12,017 ms
to fail after unsuccessful pairing. Restricting forced direct dialing to
mixed or limited paths restored 17 and 16 ms failures (control 11 and
14 ms). Negative reads follow manual ID trust and produced no files.

## Routed daemon matrix

One trial per row per build, 27 December 2026. Control `0a45ac8` and
candidate `6c983b0` were cross-built on Windows with Go 1.27.0,
`GOOS=linux GOARCH=amd64 CGO_ENABLED=0` and `-buildvcs=false`.
The lab ran on Ubuntu 24.04 in WSL 2. Both builds passed all 38 expected
byte comparisons per build in this matrix, including 14 after restarting
both daemons with saved identities. All three expected failures per build
returned the correct error category. Each successful invitation returned
the intended inviter ID. Both saved trust entries were checked in every
trial. Negative controls used manual trust only after pairing failed.

| Mode | Control ms | Candidate ms | Candidate reads in ms, B then A |
| --- | ---: | ---: | --- |
| IPv6 TCP | 59 | 1396 | 26 / 31, restarted 14 / 13 |
| IPv6 QUIC | 53 | 102 | 22 / 27, restarted 17 / 17 |
| IPv4 TCP | 69 | 73 | 17 / 16, restarted 14 / 15 |
| IPv4 QUIC | 64 | 62 | 13 / 22, restarted 12 / 12 |
| IPv4 TCP, A on control | 43 | 57 | 12 / 25, restarted 14 / 11 |
| IPv4 QUIC, B on control | 46 | 91 | 15 / 18, restarted 10 / 10 |
| IPv4 seed | 124 | 487 | 39 / 44 |
| IPv6 seed | 109 | 487 | 39 / 46 |
| Mixed seed ports | 99 | 177 | 19 / 226 |
| Delayed seed | 6586 | 6906 | 17 / 22 |
| Static then cached | 63 | 146 | 33 / 37, restarted 20 / 16 |
| Manual trust to first address | 93 | 453 | 51 / 43 |
| Forwarding blocked | 6384 | 6657 | Dial failed |
| Seed unavailable | 31042 | 31631 | Empty routing table |
| No initial path | 31026 | 31331 | Lookup deadline |

Times include CLI overhead for pairing or failure, except the manual
trust row which measures address visibility. Concurrent test jobs and
isolated trials shared a machine. Three extra sequential IPv6 TCP trials
paired in 41/42/57 ms on control and 54/49/61 ms on candidate, with all
24 reads passing before and after restart. The 1,396 ms outlier did not
repeat. One-sided source NAT paired in 41 and 43 ms respectively, with
a translation recorded and both reads passing per build. A separate
candidate IPv6 QUIC trial confirmed `direct-quic` in both discover JSON
and doctor after the first reads. All four comparisons passed.

## Reproduction

Build each daemon in a separate checkout. Use the [two-subnet lab](cross-network-lab.md)
with its main block saved as `trial.sh`. In each lab install the control
as `old` and the build under test as `lantern`. Use `0a45ac8` for the old
binary in this comparison. Run the restart block once alongside the
discovery block with `for run in 1`. Run the additional controls separately.

```bash
for i in 1 2 3; do LAB_MODE=v6 LAB_RESTART=1 bash trial.sh; done
LAB_MODE=nat bash trial.sh
```

For the diagnostic check insert `cli b discover --json` and
`cli b doctor --probe-peers --json` immediately after `pull a b first`
inside the lab block. Run with `LAB_MODE=v6 LAB_TRANSPORT=udp LAB_RESTART=1`.
Keep raw output private. Repeat the manual and automatic two-NAT success
cases three times, using the [NAT controls](two-nat-lab.md#controls-and-interpretation).

```bash
go test -count=1 -timeout 5m ./...
go vet ./...
go test -race -count=1 -timeout 5m ./internal/p2p ./internal/daemon ./internal/daemonapp ./internal/doctor ./pkg/lantern ./pkg/lanternclient
go test -race -count=3 ./internal/p2p -run 'TestRelayAssistanceLifecycle|TestLostPushReceipt|TestInterruptedPushRecovery'
staticcheck ./...
```

Full tests and vet ran on Windows. Linux checks used Go 1.26.12.
Permission gates, stale connections, interrupted pushes and lost receipts
remain covered by regression tests. Staticcheck reported the same two
benchmark findings on both builds, SA4000 in `fixtures_test.go` and U1000
in `scenarios_test.go`. Physical home Wi-Fi to hotspot and independent
networks still require separate validation before claiming WAN support.
