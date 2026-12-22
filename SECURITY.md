# Security policy

## Status

Lantern is pre-alpha. Alpha builds are experimental and have no support
window or compatibility guarantee. The [beta policy](#beta-support)
takes effect when the first beta is published. A dry run does not start support.

## Reporting a vulnerability

Use **GitHub's private vulnerability reporting**: go to
[Security → Report a vulnerability](https://github.com/shx-dow/lantern-go/security/advisories/new)
on this repository. That opens a private advisory only the maintainer can read.

Do not open a public issue for a suspected vulnerability. A public issue is
visible to everyone before a fix exists, and a proof of concept is often the
part that helps someone else.

### What to include

- What an attacker can do, and what they need in order to do it
- The version or commit you tested, and the platform
- Steps to reproduce, or a proof of concept
- Whether a paired device is needed, and at which access tier

The pairing model matters when writing a report. A paired device holding
`read-write` can already write inside the writable roots, so that is not a
vulnerability. A paired device that can write **outside** them, or that can read
outside the shared roots, is.

### What to expect

A maintainer reads the advisory and replies. There is no guaranteed response
time and no coordinated disclosure deadline, because this is a single-maintainer
project. If a report is accepted, a fix and an advisory come first, and the
reporter is credited unless they ask not to be.

If you need a deadline enforced, say so in the advisory and treat silence as a
reason to publish.

## What counts as a vulnerability

These are bugs in Lantern. Each one lets a peer do something the operator did
not grant:

- reading a file outside a shared root, including through a symbolic link or a
  path that resolves after traversal
- writing a file outside a writable root
- replacing an existing file or directory without an explicit overwrite request
- placing content whose digest was never verified, or whose digest did not match
- widening a pairing's writable roots past what the operator granted
- accepting content through an operation that needs a pairing, from a peer that
  holds none, or none at the tier the operation needs. A valid **share code**
  authorises a transfer on its own, so a share-code transfer from an unpaired
  device is the design working, not this
- placing partial content after a failure, so a reader sees a half-written file
- making the permissions of placed content wider than the destination directory

## What does not count

- A **paired** device reading inside the shared roots. That is the read path
  working as designed, and it lasts until the pairing is removed.
- A **paired** device writing inside the writable roots while the daemon runs
  with `--allow-writes` and the pairing is at tier `read-write`. Both gates
  passing is the grant.
- A share code being a bearer secret. Whoever holds a share code can consume that
  share. That is what a share code is.
- DoS against your own daemon, or a peer you chose to pair.

## Known limitations

The write path has had no independent audit. Paired operations use libp2p's
encrypted, authenticated transport.

**Pairings outlive their purpose.** A pairing is long-lived and grants nothing
beyond `read` by default, but it has no natural end point. Revoke one you no
longer want with `lantern trust remove <peer-id>`.

## Dependency advisory review

[GO-2024-3218](https://pkg.go.dev/vuln/GO-2024-3218) affects the Kademlia
distributed hash table (DHT) used for discovery. On 21 December 2026,
`govulncheck` reported the dependency at v0.43.1 as reachable. The Go
database lists no fixed version. Discovery may fail even when the other
device is online. Use `lantern doctor --probe-peers` and, if needed,
configure a [static peer](README.md#static-peers) with a verified peer ID
and reachable address. This provides another way to connect. It does not
fix the DHT dependency. For a known device, use a peer-ID operation such
as a paired read once the static address is configured. Pin the receiving
daemon's P2P port and update the address if the device moves. Verify its
peer ID through a trusted channel before configuring the address.

`--lan` skips public bootstrap peers but still starts the DHT. Static
addresses do not guarantee discovery by invitation or share code. The
[beta review](https://github.com/shx-dow/lantern-go/blob/main/docs/beta-readiness.md#discovery-advisory) records which
operations were tested and the remaining release decision.

CI warns on this ID and fails on other reachable advisories or scanner
errors. The release maintainer must reassess the exception before each
release and whenever the DHT dependency changes. Record the decision in
the release review. If a fix becomes available, update the dependency,
rerun discovery and transfer tests, and remove the exception. Until then,
publishing requires explicit maintainer acceptance of the availability risk
or a verified mitigation.

## Beta support

Only the latest published beta receives fixes during the beta period.
Support begins at publication and ends when a newer beta or stable release
supersedes it. Fixes ship in a new release. We do not backport to older
betas or alphas. Reports from any version are welcome through the private
channel above. There is no guaranteed response time.

| Target | Initial beta scope |
| --- | --- |
| Windows amd64 and Linux amd64 | Foreground daemon, CLI, HTTP v1 and MCP on the OS versions verified and listed in the release notes |
| macOS amd64 and arm64, Windows arm64, Linux arm64 | Experimental until native package tests pass and release notes explicitly add support |
| Background services | Experimental on each platform until install, restart, upgrade and removal are verified there |

Each beta's release notes must identify tested OS versions, supported
architectures, known limitations and migration steps. A downloadable
archive alone does not qualify a platform for support. The write path
remains independently unaudited.

## Version compatibility

Use matching versions of the CLI, MCP server, daemon and peers. For rolling
upgrades, test adjacent betas together and upgrade one device at a time.
Mixed versions are a migration path only. For the first beta, the tested
starting point is `v0.1.0-alpha.8`. Earlier alphas have no direct upgrade
guarantee.

| Interface | Policy within the beta series |
| --- | --- |
| Peer transfers | Keep authentication, permissions and digest checks in force. Reject unsupported operations clearly. Never relax access to accommodate an older peer. |
| Configuration and identity | Preserve documented settings, peer IDs, pairings, tiers and writable roots. Document migrations and recovery steps before changing stored formats. A migration must never broaden a grant. |
| HTTP v1 | Keep documented routes, required inputs and response field types compatible. New routes and optional fields may be added. Clients should tolerate unknown response fields. |
| CLI and MCP | Preserve documented commands, flags, JSON field meanings and MCP tool names and required arguments. Human-readable text, logs and internal Go packages may change. |

For an incompatible change, document the affected versions, replacement
and migration steps in advance and retain the previous interface for at
least one beta where safe. An urgent security fix may require an immediate
break. Release notes must explain the minimum compatible version and upgrade
order. The first beta establishes this baseline. The former Python SDK and
built-in browser sharing page are outside it.

### Upgrade and rollback

Finish active transfers, export the encrypted identity and stop the daemon.
Keep a private snapshot of its state directory, configuration and service
flags. An identity export alone omits the token and machine settings. Keep
separate backups of shared files. Verify the new archive's checksum before
starting it. Confirm peer IDs, grants and writable roots before resuming writes.

To roll back, first resolve any pending directory replacement with the
journal-aware version. Alpha.8 cannot process the recovery journal. If
recovery is unresolved, stop and preserve the state and candidate trees for
review. Otherwise stop the daemon, preserve its current state and restore the
matching snapshot, configuration and old binary. Check for grants revoked
since the snapshot and reapply those restrictions before reconnecting peers.
Restoring a profile does not undo transfers.

For pushes between older builds, upgrade sending devices first. A sender
that predates mandatory digests cannot push to a receiver that enforces them.
The receiver's error identifies the required filesystem protocol revision.
