# Advanced networking

Lantern uses LAN discovery by default. Both devices need to be online.
An invitation carries a secret and an expiry. The device accepting it
needs a route to the sender and an address from multicast DNS (mDNS),
the distributed hash table (DHT) or a configured static peer.

Lantern listens for peer connections over TCP and QUIC on IPv4 and
IPv6 where available. A fixed P2P port applies to all listeners. With
port zero, the OS can assign each listener a different port. A port
conflict stops startup even if another listener succeeded. The daemon
HTTP address is configured separately.

Use `lantern daemon --no-lan` to enable public DHT bootstrap peers.
The default `--lan` still starts the DHT. See the
[discovery advisory](../SECURITY.md#dependency-advisory-review).
For custom bootstrap addresses and static relays, see
[daemon settings](configuration.md#settings) and `lantern help daemon`.

See the [cross-network trials](cross-network.md) for routed IPv4,
outbound NAT and a two-device checklist. See the [dual-stack results](dual-stack.md)
for routed IPv6 and mixed-version trials.

A static `--relay` address tells Lantern to connect to that relay.
It does not reserve a circuit or guarantee that files can cross it.
For a device with a reachable IPv4 or IPv6 listener, use a verified
[static peer](#static-peers) when discovery alone is insufficient.

## Optional relay assistance

Use a relay you trust that supports libp2p circuit v2. Replace the
example address and ID with the operator's verified values.

```sh
lantern daemon --relay /ip4/192.0.2.1/tcp/4001/p2p/RELAY_ID --relay-assist
```

The flag opts this daemon into automatic reservations using the configured
relays. It needs at least one direct relay address. The relay must accept
reservations and its advertised address must be usable by the other peer.
Automatic reservations depend on reachability detection. Without an
AutoNAT observer, the daemon may never publish a circuit address.
The operator can observe connection metadata and traffic volume. A relay
can refuse a reservation or place limits on a circuit. Lantern does not
supply a public relay. This option does not change public DHT settings.

A circuit can help peers coordinate a direct connection. Paired file
operations wait for a direct connection and can fail if neither peer can
establish one. Keep a discovery path or a verified peer address available.
The daemon does not retry a file operation just because a new route opens.

Use `lantern discover --json` or `lantern doctor --probe-peers` to inspect
connections. The optional `observed_paths` array lists open connections
at sampling time. `direct-tcp` and `direct-quic` describe direct transports.
`circuit` and `limited-circuit` indicate relay connections. More than one
can be open. This snapshot cannot identify the stream used by a past
transfer. A saved address alone does not produce an observation.

## When pairing cannot find a device

A bootstrap peer introduces devices to the DHT. It does not forward
file traffic. Across subnets without multicast, configure a reachable
shared bootstrap on both devices or supply a verified static peer.
An IP route alone does not tell Lantern where to send the invitation.

- **No DHT route** means the routing table was empty at lookup timeout.
  Check the configured bootstrap addresses, peer IDs and listening ports.
  An empty table alone cannot tell you whether a seed is offline.
- **No invitation provider** means the lookup did not find the inviter.
  Check that the invitation is still valid and that the devices have a
  common discovery path. A static address can help if the peer is reachable.
- **Dial failed** means Lantern tried an address. Check the destination
  daemon, P2P port, routing and firewall. A working seed cannot fix a
  blocked connection between the devices.

`--bootstrap` accepts comma-separated full peer multiaddrs. A custom
list replaces the public defaults even under `--no-lan`. Invalid entries
are skipped. A nonempty flag containing only spaces or commas disables
bootstrap dialing. Use `--bootstrap none` to do that explicitly.

See the [discovery trials](discovery-trials.md) for delayed seeds and
reconnection with saved addresses.

## How paired devices reconnect

For paired operations, Lantern reuses an open connection or tries addresses
learned from local discovery and previous connections. If those addresses
are missing or fail, it looks up the peer through a distributed hash table
(DHT) rendezvous derived from both peer IDs and retries the connection.
When a device's advertised addresses change, its daemon republishes the
rendezvous. A read, list, or push starts only after it connects. A failed
transfer is never replayed automatically.

Before reusing an idle connection for a paired operation, Lantern checks
whether the peer still responds. It reuses a successful check for up to
ten seconds while addresses and connections stay the same. After a
restart or network change, each stale connection can add up to three
seconds of probe time before Lantern tries another route. If an operation
has already started and fails, check the destination before retrying.

Connection recovery requires a usable route between the devices. If a
firewall or network address translation blocks every route, the devices can
remain paired while reads and pushes are unavailable. Use
`lantern doctor --probe-peers` to check reachability.

## Static peers

If discovery cannot introduce two devices, for example a WSL2 NAT, a Docker
bridge, or Wi-Fi that blocks multicast, name the address directly.
Verify the remote peer ID over a trusted channel. Replace PEER_ID and the
example IP and port with that device's details. Stop any running local
daemon before starting a foreground one.

```sh
lantern daemon --peer /ip4/192.168.1.20/tcp/41002/p2p/PEER_ID
```

For IPv6, use the address without brackets. Choose one reachable transport.

```sh
lantern daemon --peer /ip6/2001:db8:1::2/tcp/41002/p2p/PEER_ID
lantern daemon --peer /ip6/2001:db8:1::2/udp/41002/quic-v1/p2p/PEER_ID
```

Each value is a full multiaddr ending in `/p2p/<peer-id>`. At startup, the
daemon tries each static peer in the background. It waits 20 seconds between
rounds and stops retrying a peer once it connects. A paired device's address
is also recorded in the trust store. Pin the P2P port with `--p2p-port` on
both sides so the addresses stay valid across restarts.

In WSL2, use the Windows host's vEthernet address on the WSL side and the WSL
address on the Windows side. Run `lantern doctor --probe-peers` on both after
starting them.

A static address helps when you already know the peer ID. It cannot
guarantee invitation or share-code discovery. See [manual pairing](quickstart.md#pair-manually-by-peer-id)
if the devices cannot redeem an invitation.

[Back to Lantern](../README.md)

See the [connectivity validation report](connectivity-validation.md) for NAT and relay trials.
