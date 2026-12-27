# Phase 2.4 cross-network connectivity

These historical results predate [dual-stack support](dual-stack.md) and
[opt-in relay assistance](connectivity-validation.md). Current file handlers
reject limited circuits even when the requester explicitly allows them.

**Routed IPv4 worked when the peers had a way to find one another.**
A controlled bootstrap peer and a verified static address each enabled
pairing and bidirectional reads. Manual trust alone did not. A one-sided
outbound NAT test succeeded. An IPv6-only destination could be reached
by ping but had no Lantern P2P listener.

These are Linux virtual networks on one Windows machine. No physical WAN
trial has run. Neither a home Wi-Fi to hotspot connection nor independent
physical networks have been verified. The earlier [physical OS matrix](interoperability.md)
remains 0/6. Do not extrapolate these results to carrier-grade NAT, public
DHT availability or a reliability percentage.

## Measured matrix

24 December 2026, product `1baf9d0`, Go 1.27.0 windows/amd64 cross-build
for linux/amd64 with CGO off and VCS stamping disabled. SHA-256
`02d17d826cf2c8a51c3df0905dbf4d0f024dc232bd39d7ba6d49db6ca669288c`.
Ubuntu 24.04 under WSL 2, kernel 6.18.58.1-microsoft-standard-WSL2.
The [reproduction commands](cross-network-lab.md) create two peers and
a router in separate network namespaces, with no route to the host LAN
or internet. A third Lantern daemon on the router supplies a local DHT
bootstrap only in the two indicated cases. No multicast forwarding,
public bootstrap or external relay was configured.

Each row has three fresh trials. B redeems A's invitation. B reading
A means data flowed from A to B. Successful timings are median ms
(min–max). The CLI clock includes process launch and JSON handling
for pairing, and a byte comparison for each successful read. Both trust stores
contained the opposite peer ID. The two
31-byte role files differ. This checks reachability, identity and
integrity, not transfer throughput.

| Lab mode | Invitation success and ms | B reads A | A reads B | Path evidence |
| --- | --- | --- | --- | --- |
| `dht` | 3/3, 47 (45–49) | 3/3, 11 (10–12) | 3/3, 12 (12–14) | Shared bootstrap, forwarded UDP only |
| `discover` | Manual ID trust | 3/3, 19 (16–45) | 3/3, 23 (15–44) | Shared bootstrap, forwarded UDP only |
| `static` | 3/3, 54 (46–56) | 3/3, 11 (10–15) | 3/3, 14 (14–19) | B given A's TCP address and ID |
| `nat` | 3/3, 63 (52–91) | 3/3, 14 (10–16) | 3/3, 16 (15–28) | Outbound TCP from B, source translation counted |
| `none` | 0/3, timed out | 0/3 | 0/3 | IPv4 route only, no discovery seed |
| `v6` | 0/3, timed out | 0/3 | 0/3 | Routed IPv6, B given A's IPv6 TCP address and ID |

The router counted packets to port 48271 in the forwarding chain. The
bootstrap's own packets use local input/output. In the successful DHT
trials the observed direct UDP traffic is consistent with QUIC. In the
static and NAT trials only direct TCP was counted. The counters cover
the trial through both reads and cannot assign packets to individual
requests. The static trials supplied addresses *before* pairing and do
not count as unaided discovery. In the NAT trials B initiated the TCP
connection and the router blocked new inbound flows to B. Both peers
used the established route. This does not demonstrate hole punching.

### Discovery and failures

- After two seconds of startup settling, the `discover` trial timed
  mutual ID registration through B observing a positive address count
  for A in `discover --json`. All three succeeded on the first poll in
  43, 120 and 46 ms (median 46). The address may already have been
  learned during startup. This is neither a cold DHT lookup timer nor
  proof of a particular provider response. No static endpoint was given.
- Without a bootstrap or peer address, all three invitation commands
  reached the 12 s limit plus the 2 s termination grace. After manual
  trust, all six reads failed in 8–15 ms with no advertised address.
  The daemon API was reachable. An ID identifies a device but cannot
  supply its current network route.
- The IPv6 control required a successful routed ICMPv6 probe. Only
  mDNS sockets appeared on IPv6. The P2P host (`internal/p2p/host.go`)
  configures IPv4 TCP and QUIC listeners. All three invitation commands
  hit the same external limit. B's explicit IPv6 TCP dials were refused
  and neither direction could read after manual trust. This does not
  rule out an outbound IPv6 dial to a different kind of listener.
- In each static trial, the router rejected forwarding after the
  initial reads. Two seconds later B's read hit its 12 s limit with
  no completed destination. All three `doctor --probe-peers --json`
  reports marked `paired-devices` as a warning and A as unreachable,
  despite a successful doctor process exit. After removing the rule and
  waiting 12 s, all six first reads passed without re-pairing. B took
  12 ms (10–17), A took 11 ms (10–13). The wait was fixed, so these
  times do not establish the earliest possible recovery.
- A setup pilot used too short an IPv6 ping timeout. A discovery pilot
  read the trust-list schema from `devices --json` instead of using
  `discover --json`. Neither provided a valid measurement. A separate
  replay of the documented DHT block passed pairing and both reads.
  These checks are outside the measured rows.

### Dependency boundary

The module pins `go-libp2p-kad-dht` v0.43.1. The
[Go advisory GO-2024-3218](https://pkg.go.dev/vuln/GO-2024-3218)
listed all versions with no known fixed release when checked on
24 December. The [repository advisory review](../SECURITY.md#dependency-advisory-review)
records reachability. Discovery can fail despite an online destination.
LAN mode still runs a DHT. Disabling public bootstraps limits contacts.
A known address can help dial a verified peer without resolving the
dependency issue. The controlled failures above do not establish an
advisory-related cause.

## Relay and IPv6 controls

These are in-process loopback tests with real libp2p transports. They
use no DHT or mDNS. Each check passed three times on Windows and three
times in Ubuntu with race instrumentation. Passing a negative test
means the expected refusal occurred.

- Static relay dialing (`internal/p2p/relay_test.go`) established
  TCP to a local circuit-v2 relay. Dialing the target through it failed
  with `NO_RESERVATION`. The product helper (`internal/p2p/host.go`)
  calls Connect. It does not request or renew a reservation.
- A test-only reservation and an explicit circuit address yielded
  `p2p-circuit` in the remote address on both ends, the expected relay
  ID and TCP port, and a limited connection with 30 s and 32 KiB limits
  set by this test. The dialer reported circuit transport while the
  accepting side reported the underlying TCP transport. A TCP label
  alone is insufficient evidence of a direct path.
- With only that limited connection, the ordinary filesystem read
  could not open a usable stream within the 500 ms test budget.
  Explicit test-only permission to use limited connections allowed
  a 1 KiB read verified by SHA-256 and bytes. A 64 KiB read failed
  under the cap. The test then closed the relay and circuit, cleared
  destination addresses and supplied a direct static address. The
  ordinary filesystem read verified all 64 KiB over non-limited TCP.
  This is a controlled route replacement, not automatic failover.
  The entire Windows read test took 560–580 ms, including the negative
  check. No isolated relay throughput measurement was made.
- IPv6 loopback (`internal/p2p/ipv6_test.go`) with explicitly configured
  libp2p hosts established TCP on `::1`. Those hosts do not use the
  product listener configuration. This separates platform capability
  from the IPv6-only daemon failure.

The evidence identifies capability gaps. Adding IPv6 listeners changes
where the daemon accepts connections. Automatic relay reservations and
limited-stream use require decisions on reachability, renewal, resource
limits and interrupted transfers. No runtime features were enabled or
transport policies changed. Prioritize an agreed IPv6 listener policy
and an explicit relay policy before claiming coverage of those routes.

### Verification

```sh
go test -count=3 -timeout 2m -v ./internal/p2p -run 'Test(IPv6Loopback|ConnectStaticRelays|.*Circuit|.*Relay)'
go test -count=1 -timeout 5m ./...
go vet ./...
go test -race -count=1 -timeout 5m ./internal/p2p ./pkg/lantern ./internal/daemon
go test -race -count=3 -timeout 2m -v ./internal/p2p -run 'TestIPv6Loopback|TestConnectStaticRelays|Test.*Circuit'
```

The first three commands ran on Windows. The broad race run used
the original product tree in Ubuntu with Go 1.26.12. The focused race
run included the added tests. The lab profiles and temporary builds
were removed after verification.

## Physical two-network procedure (pending)

Run only with two identified, consenting devices and an authorized
network path. Use a trusted private channel for peer ID verification
and invitations. Never publish invitations, API tokens, peer IDs,
addresses, screenshots or raw logs. Do not enable public bootstraps
or change service, firewall, router, UPnP or forwarding settings for
this procedure. Use test networks where the existing configuration is
acceptable, including Lantern's normal P2P listener and port mapping
behavior.

1. First use A on home Wi-Fi and B on a phone hotspot with cellular
   backhaul, disconnected from that home Wi-Fi. Then repeat with
   independently administered networks and distinct uplinks. Record
   access type, OS, build hash, IP family, any known NAT and whether
   a pre-existing reachable endpoint or controlled bootstrap exists.
   Record unknowns explicitly. Never assume two SSIDs imply two WANs.
2. Follow the [two-machine preparation](interoperability.md#prepare-both-hosts)
   through fixture creation and configuration. Keep both HTTP APIs on
   loopback. Start the documented foreground daemons with writes off
   by omitting `--allow-writes` and `--writable-dirs`. Add
   `--p2p-port 48271`. Confirm the disposable state path, shared roots
   and IDs locally. Use fresh roots for each route and repetition.
3. Run the negative control with `--bootstrap none` and no static
   addresses. For the discovery trial replace `none` on both sides
   with the multiaddress of a reachable, explicitly designated Lantern
   bootstrap. Skip if unavailable. For a separate static trial restore
   `none` and add `--peer /ip4/ADDRESS/tcp/48271/p2p/VERIFIED_ID` on B
   only, using A's verified, already reachable endpoint. Skip rather
   than opening a port or provisioning a service.
4. On A run `./lantern pair` privately. On B use `./lantern pair -`
   and paste only the invitation. Time redemption from submission,
   excluding human transfer time. Allow 60 s for each WAN operation,
   then interrupt and record the timeout. Confirm mutual IDs and
   read-only access with `./lantern devices`. For a separate manual
   control, register the verified opposite ID on both devices with
   `./lantern trust add PEER_ID ALIAS` using aliases `interopa` and
   `interopb`. Time the first matching positive address count from
   `./lantern discover --json` without probing, polling each second.
   Keep these results separate from invitation success.
5. B runs `./lantern get interopa:Tree/role-a.txt downloads`. A runs
   `./lantern get interopb:Tree/role-b.txt downloads`. Compare SHA-256
   against each original using `Get-FileHash`, `sha256sum` or
   `shasum -a 256`. Record actual direct or circuit paths only when
   confirmed by transport evidence. A configured address or list of
   known addresses alone means the path is unknown.
6. Stop only A's test daemon. Attempt a new read from B to a fresh
   name and inspect `./lantern doctor --probe-peers --json`. Require
   failure without a completed file. Restart A with the same profile,
   ID and flags. Time the first verified reads in both directions to
   new destinations. Count first misses separately from explicit retries.
7. Run three fresh pairs per available route, then swap invitation
   issuer and repeat. Keep outcomes by route, network and direction.
   Stop only the test daemons, remove their verified disposable roots
   and retain sanitized results as in the [cleanup procedure](interoperability.md#evidence-and-cleanup).
