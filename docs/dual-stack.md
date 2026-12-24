# Dual-stack connectivity

Phase 2.4.2 revisits the [IPv6 baseline](cross-network.md). The old
binary at `7b7f447` reproduced the failure in the new lab. IPv6 ping
worked, but no P2P socket was listening on port 48271. One fresh TCP
pairing attempt reached the CLI deadline and was killed after 14,008 ms.

## Method

Use the [restart matrix](cross-network-lab.md#repeat-with-both-daemons-restarted)
with the old and current Linux amd64 binaries cross-built on Windows
with Go 1.27.0 and CGO disabled. The peers are separate network namespaces
under Ubuntu 24.04 on WSL 2. Only one family has a routed path per trial.
Both namespaces retain loopback. A sends an invitation and B has A's
static address. The router drops the other transport. Each run starts
with fresh identities and compares a different 31-byte file in each
direction before and after restarting both daemons with the same IDs.
Each read includes CLI startup and byte comparison. Pairing time starts
after a two-second wait for the static connection, so it excludes initial
discovery and may exclude dialing.

These trials measure direct connectivity with a known address. They do
not establish automatic discovery across subnets, NAT traversal, relay
support or physical WAN reliability. Home Wi-Fi to hotspot and independent
physical networks remain untested.

## Results

All six invitations succeeded and all 24 reads matched, including 12
after restart without re-pairing. Each row is one run on 24 December
2026. Read times in ms list B reading A first, then A reading B.
Packet counts are forwarded packets to the selected port before and
after restart. They include connection setup and control traffic.

| Route | Old peer | Pair ms | Reads ms | Restarted reads ms | Packets |
| --- | --- | ---: | --- | --- | --- |
| IPv6 TCP | Neither | 84 | 22 / 30 | 13 / 12 | 138 / 117 |
| IPv6 QUIC | Neither | 89 | 14 / 20 | 12 / 12 | 85 / 65 |
| IPv4 TCP | Neither | 66 | 9 / 16 | 15 / 17 | 142 / 121 |
| IPv4 QUIC | Neither | 85 | 10 / 13 | 13 / 16 | 92 / 78 |
| IPv4 TCP | A | 68 | 11 / 20 | 12 / 13 | 136 / 122 |
| IPv4 QUIC | B | 74 | 13 / 20 | 18 / 9 | 93 / 72 |

The current binary had SHA-256
`0c6c3cfd04845a467798de70a830ec8047016335f3096a7900367c8b4ae9c699`.
Other tests ran concurrently. Treat timings as observations, not a
performance comparison. Loopback tests also checked negotiated transports,
advertisements, fixed and ephemeral ports and real TCP conflicts.
Unavailable-family errors were simulated. No host IP stack was disabled.
