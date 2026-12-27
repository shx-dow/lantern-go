# Cross-network discovery trials

**Delayed-seed pairing improved from 0/3 to 3/3.** All 42 expected
reads matched the source bytes, including six after removing the static
address and restarting both daemons. The three negative controls failed
all nine pairing attempts and all 18 reads as expected.

## Updated build

Each row has three independent trials. Times are median ms with ranges
for pairing or lookup. Read times are medians in ms, B reading A first,
then A reading B. A dash means no successful read.

| Mode | Pairing or address lookup | Time (range) | Reads B / A |
| --- | --- | ---: | ---: |
| `dht` reachable IPv4 seed | 3/3 | 96 (56–120) | 20 / 18 |
| `dht6` reachable IPv6 seed | 3/3 | 97 (76–119) | 14 / 18 |
| `mixed` closed and open ports for one seed ID | 3/3 | 99 (59–117) | 16 / 17 |
| `late` seed unblocked about 3 s into pairing | 3/3 | 5,574 (5,563–5,583) | 10 / 12 |
| `down` seed port rejected throughout | 0/3, no DHT route | 31,123 (31,090–31,125) | — |
| `none` no seed or static peer | 0/3, provider lookup expired | 31,097 (31,082–31,107) | — |
| `blocked` seed reachable, peer forwarding rejected | 0/3, dial failed | 5,394 (5,381–5,399) | — |
| `cached` static IPv4 address supplied to B | 3/3 | 45 (43–62) | 11 / 12 |
| `discover` mutual manual trust by ID | 3/3 address lookups | 75 (62–95) | 27 / 21 |

The cached control reused the original profiles with no static address
or seed after restart. The first B read then took 13 ms (13–17) and the
reverse read 9 ms (8–13). This verifies the saved route at the same
address. The second read can reuse the connection. In `discover`, the
clock includes adding trust on both devices and checking B for A's ID
and a known address. No invitation was used. All nine negative trials
returned the expected error guidance in the existing JSON error field.

## What changed

At `00c7e0f` a seed that came online during pairing was too late in
three of three trials. Each CLI reported a lookup deadline at 31,107 ms. The inviter logged failed provider publication.
The old initial retry delay was 30 seconds, roughly the entire lookup
window. The DHT dependency also has a two-minute periodic bootstrap
interval. These timers left little opportunity to recover during pairing.

With a custom seed and an empty routing table, an active lookup or
failed advertisement can now request another DHT bootstrap. Concurrent
requests share a five-second cooldown per node. Custom-seed publication
retries start at five seconds and back off exponentially. This adds no
background polling loop. LAN-only and default public discovery keep
their previous timing. Successful publication, provider discovery and a
working peer connection are separate outcomes.

A separate configuration regression test covers comma-only bootstrap
flags. Previously these parsed to an empty list, which requested public
defaults. Nonempty flags with no addresses now disable bootstrap dialing.
This was verified through configuration and code inspection without
contacting public servers.

## Reproduction and limits

Run the [discovery matrix](cross-network-lab.md#repeat-the-discovery-trials)
on Ubuntu 24.04 under WSL 2. On 27 December 2026 the Linux amd64 binaries
were cross-built with Go 1.27.0 on Windows, CGO disabled and VCS stamping
off. For the baseline, build the daemon from `00c7e0f` in a separate
directory and run three copies of
`LAB_MODE=late LAB_ISOLATE=1 LAB_TIMEOUT=40 bash trial.sh` concurrently.
The SHA-256 hashes identify these builds and may vary with source paths.

- Baseline `be8e71c8194bebed70a54c48065c7bb1c326bd46a4c709e446707242ce07aeab`
- Updated `115cbfe4eea7d7205eb340d036a47c60e5388fc8b10699aaba18bac05e1837a0`

Each trial creates two fresh identities on separate routed subnets.
The optional third daemon runs on the isolated router. No multicast
crosses the router. Pairing starts two seconds after B becomes ready
and includes invitation creation and redemption through the CLI.
The shell allows 40 seconds per CLI call. Reads include a byte comparison
of a distinct 31-byte file in each direction. Failed pairing is followed
by manual trust by ID to test reads independently. Concurrent trials
and verification jobs can affect timing. The sample is too small to
estimate WAN reliability.

An exploratory run blocked only TCP to the seed. Pairing still succeeded
3/3 times. The seed shared a multicast domain with each peer and could
also accept QUIC. That setup could not isolate seed availability. The
reported seed trials suppress outbound UDP to port 5353 on all three
nodes for both IP families. The outage rejects both TCP and UDP to the
seed P2P port. All filtering occurs inside disposable namespaces.

There was no physical WAN, public DHT, relay, NAT traversal or external
seed test. The home Wi-Fi to hotspot and independent-network trials
remain open. The [dependency advisory](../SECURITY.md#dependency-advisory-review)
still applies.
