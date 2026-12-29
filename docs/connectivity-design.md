# Phase 2.4.1 — Connectivity design proposal

Status is proposed for maintainer review. This document changes no runtime behavior.
The starting point is commit 8b55040 and its [isolated trials](cross-network.md).

## Decision requested

Keep the default LAN experience independent of public infrastructure. Add
dual-stack connectivity first. For people who opt into remote access, use
existing discovery and explicit, self-hostable relays to help form direct
connections. Defer carrying file contents through relays until we can bound
cost, explain the path to users and verify transfers under circuit limits.

The first milestone is a verified direct read across two routed networks,
including IPv6-only peers. Two devices behind restrictive NATs may still
need a relay. Do not promise universal connectivity.

## What the evidence supports

| Observation | Interpretation | Next test |
| --- | --- | --- |
| Routed IPv4 with a shared bootstrap and static IPv4 each paired 3/3 | Both paths already work in the lab | Keep them as controls |
| No seed, static address or multicast between subnets, 0/3 | No initial contact path. The invitation contains no address | Compare a working seed, unavailable seed and known peer |
| IPv6-only pairing 0/3 despite a working IP route | The host builds IPv4 TCP and QUIC listeners only | Test both transports over routed IPv6 |
| Outbound NAT 3/3 | Reusing an outbound path works | Test two independent NATs with no open connection |
| Static relay returned NO_RESERVATION | The current relay helper connects but does not reserve | Verify reservation, renewal, advertisement and expiry |
| Test-only limited stream carried 1 KiB but failed at 64 KiB under the lab cap | A successful circuit does not guarantee a usable file transfer | Exercise actual byte and time limits separately |

The unseeded result is expected in an isolated network. It does not show that
public DHT discovery is broken. The trial did not measure public infrastructure,
physical WAN reliability or successful hole punching. Track the existing
[DHT advisory](../SECURITY.md#dependency-advisory-review) independently.

## Proposed sequence

### 2.4.2 — Dual-stack listeners

Extend [host creation](../internal/p2p/host.go) to offer IPv6 TCP and QUIC
alongside IPv4 where supported. Preserve configured ports, ephemeral port
behavior and loopback isolation. Keep the daemon HTTP listener unchanged.
Handle an unavailable address family without hiding real bind failures.
Check address filtering, advertisement and dialing as well as listening.
Test IPv4-only, IPv6-only, dual-stack and old IPv4 peers. Verify pairing
and both read directions with fresh identities and after a restart.

### 2.4.3 — Discovery

Keep the current invitation format, identity checks, static peers, LAN
default and explicit remote-mode selection. Preserve public bootstrap
opt-in through `--no-lan`. Do not silently switch a custom bootstrap list
to public peers. Distinguish a missing discovery path, unavailable seed,
no peer address and failed dial in diagnostics where evidence permits.
Never treat a bootstrap peer as proof that the other device is reachable.

### 2.4.4 — NAT traversal

[Lantern already enables hole punching and port mapping](../internal/p2p/host.go)
outside loopback mode. Measure those paths before changing them. Use a
controlled relay for initial coordination in the two-NAT lab. Record the
actual connection used by each stream. A successful outbound dial or
a relayed read alone does not count as a direct upgrade.

### 2.4.5 — Relay assistance

Prototype go-libp2p v0.52.0 AutoRelay with explicitly configured static
relays in the lab. Check automatic reachability detection, reservation
renewal, circuit address publication, loss of a relay and reconnection.
Do not force all production nodes to private reachability. Preserve
existing `--relay` behavior until the opt-in change is agreed.

Separate coordination traffic from file traffic. First prove two peers
can establish a direct route using the relay. If that fails, return a
clear result without replaying writes. Do not enable limited streams
globally. Review pairing, listing, reads, writes and one-time transfers
individually before allowing any of them over a limited circuit.

The pinned library's default relay resources allow 128 KiB per direction
and two minutes per circuit. Operators can choose other limits. Budget
for protocol overhead. Never assume a file equal to the cap will fit.
Before enabling relayed payloads, require explicit consent, operator
quotas, failure and cancellation tests, integrity checks and accurate
reporting of writes whose receipt was lost.

### 2.4.6–2.4.8 — Selection, diagnostics and release evidence

Reuse a healthy direct connection, then try known direct addresses and
permitted discovery sources. Bound the overall wait and respect cancellation.
Prefer a verified direct upgrade for new operations. Do not move or replay
an in-flight transfer just because a better route appeared. Preserve
[stale connection recovery](lan-discovery.md) and existing trust checks.

Report observed paths and failure stages without exposing invitation
secrets or tokens. Keep existing script output compatible. Repeat the
[network lab](cross-network-lab.md) with control and candidate binaries.
Record attempts, success counts, elapsed times, peer identities verified,
content verification and path evidence. Separate cold starts from warm
reconnects and simulated networks from two physical networks.

Require no regressions in IPv4, LAN-only, old-peer, permission and
interrupted-write tests. Verify no new default public contacts. Validate
home Wi-Fi to hotspot and two independent networks before claiming WAN
support. Leave untested combinations explicitly marked.

## Alternatives and operating cost

- Static addresses alone are cheap and useful for troubleshooting, but
  users would have to update them when devices move.
- A hosted directory and managed transfer relays could reduce setup work,
  but add availability, privacy, bandwidth and operating responsibilities.
- The proposed approach needs no new hosted service for the lab. Remote
  peers still need a mutually reachable discovery or coordination path.
  Relay operators can observe connection metadata and traffic volume.

No account system, hosted fleet, new wire protocol or automatic paid
routing is proposed. Revisit hosting only after measuring failed direct
connections and estimating relayed bytes per active user.
