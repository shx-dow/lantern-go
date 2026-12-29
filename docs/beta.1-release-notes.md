# Lantern v0.1.0-beta.1

Lantern’s first beta improves how paired devices reconnect and how interrupted
transfers recover. Start with a disposable shared folder, keep a separate
backup, and grant write access only to the folders a peer needs.

## Choose a build

Beta support covers the foreground daemon, CLI, HTTP v1 API and MCP server
on **Windows amd64** and **Linux amd64**. We tested Windows 11 build 26300
and Ubuntu 24.04 under WSL2. Choose the Windows amd64 ZIP or Linux amd64
tarball and compare its SHA-256 digest with the matching entry in
`SHA256SUMS` before extracting it. Run `lantern version` to check the build.

macOS, Windows arm64, Linux arm64 and background services are experimental.
Network tests used Windows and WSL2 on one computer and isolated Linux
networks. Tests on separate physical devices, sleep and resume, and
connections across independent networks are deferred. The write path has
not had an independent security audit.

## What changed since alpha.8

- LAN discovery refreshes after idle periods and IP changes. Listing a
  paired device’s files can reconnect it on demand.
- The receiver checks write permission again before committing a pending
  push. Downloads assembled from multiple ranges verify the whole file.
- After an interrupted directory replacement, the daemon uses a recovery
  journal to restore or finish the operation when it can verify the files.
  If recovery is ambiguous, it preserves the candidates and stops startup.
- A push can finish on the receiver even if the sender loses the receipt.
  If Lantern reports an unconfirmed push, check the destination and compare
  its contents before retrying, especially when overwriting files.
- The built-in browser sharing page has been removed. Use the CLI, HTTP v1
  API or MCP server. The former Python SDK is outside beta support.

## Upgrade from v0.1.0-alpha.8

1. Finish transfers. Run `lantern identity export -o lantern-identity.lantern`
   and store the encrypted archive privately. Stop the daemon and save a
   private copy of its state directory, configuration and startup flags.
   The identity export omits the daemon token and machine settings. Back up
   shared files separately.
2. Upgrade one device at a time, starting with senders. Start the verified
   binary with the existing profile. Check the peer ID, pairings, access
   tiers and writable folders before allowing writes.
3. Run `lantern doctor --probe-peers` and try a small read. For a new pairing
   during a rolling upgrade, **create the invitation on alpha.8 and redeem
   it on beta.1**. The reverse direction timed out in fresh LAN tests.
4. Finish upgrading peers, CLI, MCP server and daemon to matching versions.
   Earlier alphas have no direct upgrade guarantee.

### Roll back safely

Resolve any pending directory recovery with beta.1 first.
Alpha.8 cannot read the recovery journal. If recovery remains unresolved,
preserve the state and all candidate directories for review. Otherwise,
stop the daemon, save its current state and restore the matching alpha.8
binary, configuration and snapshot. Reapply any access restrictions added
since the snapshot before reconnecting. Rollback does not undo transfers.

## Known discovery limitation

[GO-2024-3218](https://pkg.go.dev/vuln/GO-2024-3218) affects the distributed
hash table used for discovery. Pairing by invitation or fetching by share
code may fail even when both devices are online. LAN mode still uses this
dependency. The maintainer accepted the remaining availability risk for
beta.1 only.

For a paired device, verify the peer ID and reachable address through a
trusted channel. Pin the remote daemon’s P2P port, then add a static peer
to the local daemon’s startup options and retry by peer ID. For example,
replace the sample IP, port and peer ID in
`--peer /ip4/192.168.1.20/tcp/41002/p2p/PEER_ID`. Update the address if the
device moves. This fallback requires a direct route to the peer.

Report bugs with the output of `lantern version`, the operating systems
involved and steps to reproduce. Omit tokens, invitation strings, share
codes and private files. Follow the
[security policy](https://github.com/shx-dow/lantern-go/security/policy)
for private reports.
