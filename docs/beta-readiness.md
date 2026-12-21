# Lantern beta readiness

**21 December 2026 · Hold public beta.** Local amd64 packages at
`7031a55` passed the [LAN discovery retest](#packaged-lan-discovery).
The Windows amd64 package at
`aea058b` passed [all three NTFS guest power cuts](crash-recovery.md#packaged-windows-ntfs-retest).
All six archives matched the [dry-run checksums](https://github.com/shx-dow/lantern-go/actions/runs/50654305832).
Publication was skipped. The [previous packages](crash-recovery.md#packaged-receipt-retest)
at `24078e9` passed the receipt and MCP configuration retests on Windows
and Ubuntu WSL amd64. The earlier candidate `f1ce982` passed the
[packaged upgrade and rollback trials](alpha8-upgrade.md#fresh-candidate-rehearsal).
The [dry run](https://github.com/shx-dow/lantern-go/actions/runs/50613498520)
verified six archives and skipped publication. The proposed initial scope is
foreground Windows and Linux amd64 under the [beta policy](../SECURITY.md#beta-support).

## Candidate decision

For `aea058b`, [CI](https://github.com/shx-dow/lantern-go/actions/runs/50654288638)
and [fuzzing for 30 seconds per target](https://github.com/shx-dow/lantern-go/actions/runs/50654387240)
passed. [Vulncheck](https://github.com/shx-dow/lantern-go/actions/runs/50654288616)
still reported GO-2024-3218 under the existing exception.
[Separate-account checks](write-path-review.md#separate-windows-account)
previously passed before and after replacement.

For `24078e9`, [CI](https://github.com/shx-dow/lantern-go/actions/runs/50621515062)
and [fuzzing for 30 seconds per target](https://github.com/shx-dow/lantern-go/actions/runs/50621555260)
passed. [Vulncheck](https://github.com/shx-dow/lantern-go/actions/runs/50621515070)
passed under the existing exception for GO-2024-3218.

| Check on f1ce982 | Result |
| --- | --- |
| [CI](https://github.com/shx-dow/lantern-go/actions/runs/50613421644) | Passed |
| [Fuzz](https://github.com/shx-dow/lantern-go/actions/runs/50614415447) | Protocol, crypto and P2P passed a short run of 30 seconds per target |
| [Vulncheck](https://github.com/shx-dow/lantern-go/actions/runs/50613421578) | Passed with one reachable advisory, GO-2024-3218 |
| Upgrade and rollback | Seven stages each on Windows and WSL, plus five across their virtual network |

Before sign-off, close these gaps against the candidate.

1. Include the [discovery limitation and fallback](#discovery-advisory)
   in the beta.1 release notes.
2. Repeat the [LAN discovery trials](#packaged-lan-discovery) and the
   advertised device matrix on independent hosts. WSL shares a physical
   host with Windows.
3. Publish the [alpha.8 pairing guidance](alpha8-upgrade.md#alpha8-client-compatibility)
   and scope notes with the release. Keep other architectures, macOS and
   background services experimental pending native verification.

**Linux ext4 recovery verified.** The [fresh beta.1 package](crash-recovery.md#packaged-recovery-rehearsal)
at `f1ce982` passed all three repeats of the previously failing separate-disk
power cut. Interrupted restoration and disk exhaustion during file reception,
archive extraction and journal writes also passed.

[Crash tests](crash-recovery.md) reproduced a missing destination during
directory replacement on Windows and Linux, with the old tree under a backup
name. The working tree now records each replacement in a private journal,
restores the verified original or keeps the verified completed replacement
automatically on restart and before writes, and preserves ambiguous candidates
with an unresolved report. Windows and Ubuntu/WSL focused race suites passed.
The Windows recovery guest passed the between-moves cut. Full Windows
installation and APFS power cuts remain unverified.

## Historical baseline and scope

Reviewed [main at 20e9a55](https://github.com/shx-dow/lantern-go/commit/20e9a556c3f5eb972ec6ff9737735bcd0f0785b7),
55 commits beyond [v0.1.0-alpha.8](https://github.com/shx-dow/lantern-go/releases/tag/v0.1.0-alpha.8)
(`ff4bd72`). The [comparison](https://github.com/shx-dow/lantern-go/compare/v0.1.0-alpha.8...20e9a55)
includes changes to LAN discovery, idle-peer lookup, whole-file verification
for multi-range downloads, identity import rollback, Windows service detection
and MCP transfer confirmation. Published alpha.8 users do not have those changes.
The Python SDK and built-in browser sharing page were removed. Explain both
removals and the CLI or HTTP alternatives in upgrade notes.

The tracker returned no open issues. Open PRs covered the
[landing page](https://github.com/shx-dow/lantern-go/pull/175) and
[dependencies](https://github.com/shx-dow/lantern-go/pull/171).
Neither is included in this baseline. Recheck dependency changes on the
selected candidate. A clean issue queue cannot establish release quality.

### Checks observed

| Evidence | Result | Scope |
| --- | --- | --- |
| Windows amd64, Go 1.27.0, `go test -count=1 -timeout 5m ./...` | 18 packages passed, one without tests | Default environment, no live LAN opt-in or local race run. Package success can include skips. |
| `go vet ./...` and `go mod verify` | Both passed locally | Static checks and module cache integrity |
| [Main CI](https://github.com/shx-dow/lantern-go/actions/runs/49482875759) | Passed | [Workflow](../.github/workflows/ci.yml) runs vet, normal and race tests on Ubuntu, macOS and Windows with LAN tests enabled. Each job runs on one host. |
| [Fuzz](https://github.com/shx-dow/lantern-go/actions/runs/50023885282) | Passed | Protocol, crypto and P2P targets in the [fuzz workflow](../.github/workflows/fuzz.yml) |
| [Vulncheck](https://github.com/shx-dow/lantern-go/actions/runs/49482875649) | Passed under the original policy | [Follow-up scan](write-path-review.md#dependency-exceptions) found only GO-2024-3218. See the [beta.1 decision](#discovery-advisory). |

This was an internal review of code, tests, workflows and release history.
No independent audit, release dispatch, live cross-device trial, installed
service upgrade or power-loss test was performed. No production-readiness
claim follows from these results.

## Discovery advisory

**21 December 2026 · Maintainer accepted the residual availability risk for v0.1.0-beta.1 only.** On Windows
amd64 with Go 1.26.12 and CGO disabled, govulncheck v1.9.0 reported
[GO-2024-3218](https://pkg.go.dev/vuln/GO-2024-3218) as the sole reachable
advisory. The Go module proxy returned the pinned go-libp2p-kad-dht
v0.43.1 as latest. The advisory lists no fixed release.

The [static peer test](../pkg/lantern/remote_files_test.go) injects a
failed paired lookup on loopback. The same peer-ID read succeeds after
adding a static address, with no further lookup. A file outside the shared
root remains inaccessible. The [pairing tests](../internal/daemon/pairing_e2e_test.go)
also cover redemption with supplied addresses and an expected inviter ID.
These tests exercise fallback behavior under simulated discovery failure.
They do not establish availability on the public DHT.

The maintainer accepted this risk on 21 December 2026 because known
peers can use verified addresses when discovery fails. This decision
covers GO-2024-3218 with go-libp2p-kad-dht v0.43.1 only. Keep the CI
warning and reassess before any subsequent release or dependency change
under the [security policy](../SECURITY.md#dependency-advisory-review).

**Release note for beta.1.** Discovery may fail even when both devices
are online. This can interrupt address-free pairing and share-code
fetches. For a paired device, verify its peer ID and reachable address
through a trusted channel, configure a [static peer](../README.md#static-peers)
and retry by peer ID. Update the address if the device moves. LAN mode
still uses the DHT.

## Packaged LAN discovery

### Local beta.1 retest on 21 December 2026

Rebuilt and unpacked the Windows and Linux amd64 archives at `7031a55`
with Go 1.26.12. Both binaries matched the build outputs. The
[refresh loop](../internal/p2p/mdns_refresh.go) renews mDNS every five
minutes and checks current listener addresses every five seconds. The
ten-minute lifetime of learned addresses stays unchanged.

| Trial using the setup below | Result |
| --- | --- |
| Isolated Linux, restart on new ports, fixed IPs, idle for 570 or 630 seconds | Both trials showed zero connections on each side before the first read. Both passed without a restart after the wait. |
| Isolated Linux, restart on new ports and a new IP, idle for 615 seconds | First reads and transfers succeeded in both directions. |
| Isolated Linux, live IP change after 65 or 70 seconds offline | Both connected-peer lists were empty. The stationary peer's first read passed 15 seconds after link restoration in both trials, without a reverse read or restart. |
| Windows ↔ WSL, idle for 615 seconds on an established pair or after changing ports | Both passed. The restarted pair already had connections at read time. |

All trials passed bidirectional reads, file and tree pushes, denial outside
the inbox and share-code fetches without static addresses or re-pairing.
The full Windows test suite with LAN tests enabled and `go vet ./...` passed.
Linux race tests passed for the P2P and daemon packages. Independent
hardware, sleep/resume, macOS and separate networks remain unverified.

### Original results before the fix

On 20 December 2026 the `aea058b` beta.1 foreground daemons ran on Windows 11
build 26300 and Ubuntu 24.04 WSL2, both amd64. A second setup ran the Linux
package in two isolated network namespaces joined by a virtual Ethernet pair.
Each pair used fresh private profiles, `--lan`, loopback HTTP and no static
peers. Only the namespace tests changed IP addresses.

Both invitation directions worked without a supplied address. Each peer
started with read access. After granting writes to one inbox per side, we
checked both directions with fresh 8 KiB random files, SHA-256 comparisons,
file and directory pushes, writes denied outside the inbox and share-code
fetches. Reads failed while the other daemon was offline and succeeded after
it restarted. Both daemons also restarted on new ports, with a new IP on one
side in the namespace trial. Peer IDs, tiers and writable roots survived.
Reads and transfers worked without pairing again.

**Idle lookup.** Windows and WSL passed reads and transfers after 615 seconds
both on an established pair and after a restart on new ports. In the latter
run each daemon already listed three connections before the read. This
leaves open whether a disconnected pair can still discover each other.

In isolated Linux namespaces, restart both paired daemons on new ports and
change the second IP before startup. Leave them idle for 615 seconds.
The first read in each direction failed with HTTP 502 and a dial timeout.

Two independent repeats kept the IPs fixed and changed only the ports on
restart. Both showed zero connected peers immediately before the first read.

| Idle wait requested | Result |
| --- | --- |
| 570 seconds | Reads and transfers passed both ways. |
| 630 seconds | Both reads timed out with HTTP 502. Restarting the second daemon on the same port restored reads and transfers both ways within six seconds of startup. |

This brackets the [ten-minute address lifetime](../internal/p2p/host.go).
The zeroconf v2.2.0 client suppresses duplicate service entries until
expiry and its server defaults to a 3,200-second TTL.

**Live address change.** Keep both Linux daemons running, take the virtual
link down for 65 seconds and confirm both connected-peer lists are empty.
Change the second endpoint from `192.0.2.2` to `192.0.2.9` on the same /24
and restore the link. After 15 seconds the stationary peer's first read
failed with HTTP 502 (no route). A read initiated by the moved peer worked,
then both directions passed the transfer checks. A shorter 10-second outage
with an address change had passed on the first attempt.

Repeat with a 70-second outage and no traffic initiated by the moved peer.
The stationary peer's reads at approximately 15, 60, 125 and 210 seconds
after link restoration all failed with HTTP 502. Restarting just the moved
daemon restored the stationary peer's read at the next check six seconds
later. Both directions then passed the transfer checks. No new invitation
or explicit address was needed.

In this build mDNS started once and libp2p v0.52.0 captured its advertised
addresses at registration.

The focused Windows tests with `LANTERN_TEST_LAN=1` passed three runs on
retry. The first batch exposed a flaky [invitation test](../internal/p2p/pairing_test.go).
The random Base64URL secret contained the substring `tcp`, which the test
mistook for an embedded address. The updated test checks the invitation structure.

## What is already covered

| Area | Evidence in the repository | Remaining question |
| --- | --- | --- |
| Identity and pairing | [Mutual pairing](../internal/daemon/pairing_e2e_test.go), [restored pairing](../internal/daemon/identity_restore_e2e_test.go), [token handling](../internal/daemon/auth_test.go) | Does an installed upgrade preserve identity and grants, including after rollback? |
| Authorization | [On-wire access tests](../internal/daemon/access_e2e_test.go) cover default read access, tier changes, daemon write gate, per-peer roots and restart. | Active revocation now has file and tree regression tests. Confirm on packaged builds. |
| File placement | [Write tests](../internal/p2p/fswrite_test.go) and [internal review tests](../internal/p2p/audit_write_test.go) cover confinement, overwrite consent, truncation and concurrent writes. [Private-root permissions and hard-link preservation](write-path-review.md#filesystem-verification-after-the-revocation-change) passed on NTFS and ext4. [Journaled crash recovery](crash-recovery.md) passed focused race tests on NTFS and ext4. | Native macOS and second-account Windows checks remain open. Verify automatic recovery on packaged daemon restarts and real power loss. |
| Integrity and recovery | [Digest tests](../internal/p2p/digest_test.go), [whole-file reads](../internal/p2p/read_digest_test.go) and [resume state](../internal/storage/resume_test.go) | Does a retry after a real disconnect produce the expected bytes and an accurate final status? |
| Discovery | [Packaged LAN trials](#packaged-lan-discovery) and [paired lookup](../internal/p2p/rendezvous_paired_test.go) | Can the stationary peer reconnect after a live IP change on independent devices? |
| API and agents | [Contract checks](../api/openapi_test.go) check references, responses and route parity. [MCP tests](../internal/mcpserver/transfer_test.go) cover transfer handling. | Can older clients interpret candidate responses and handle unsupported operations clearly? Route parity alone cannot answer this. |
| Distribution | [Release workflow](../.github/workflows/release.yml) builds amd64 and arm64 for Linux, macOS and Windows, checks SHA256SUMS and runs the Linux amd64 binary. | Can users run each advertised archive, install a service, upgrade and uninstall it? |

## Proposed GitHub backlog

These are draft issues. P0 blocks candidate sign-off. P1 blocks public beta
unless the maintainer explicitly narrows the advertised scope. P2 is follow-up.
Record results against a commit and archive checksum so a later build cannot
silently inherit a pass.

### P0

1. **Rehearse alpha.8 upgrade and recovery.** [Local Windows and Linux results](alpha8-upgrade.md)
   passed on merged main. Release maintainer. Use the
   existing manual release workflow with dry run enabled on the chosen main
   commit. In disposable profiles, run alpha.8 setup, pair two devices, grant
   one limited writable directory and export the identity. Upgrade one device,
   then both. Compare peer IDs, tiers, roots, service flags and effective
   access after restart. Exercise rollback from a saved profile. Pass when
   state survives or a documented recovery restores it without expanding access.
   Record mixed-version outcomes for reads, pushes and share codes in both directions.
2. **Review receiver permissions and replacement safety.** [Internal review and open decisions](write-path-review.md). Daemon and P2P
   maintainers. Map CLI, HTTP and MCP requests to receiver-side checks. Review
   file and directory behavior with writes disabled, read-only access, narrowed
   roots, revoked grants, concurrent requests and existing destinations. Record
   the policy for in-flight transfers. Pass when refusals preserve existing
   content, new requests respect revocation, and only explicitly approved
   replacements succeed. Add regression tests for uncovered cases. Document
   filesystem assumptions. Record the release maintainer's decision on
   GO-2024-3218 before tagging. Report sensitive findings privately under
   the [security policy](../SECURITY.md).
3. **Verify recovery and truthful completion.** [Test results and limitations](crash-recovery.md). Transfer maintainers. On
   disposable data interrupt a multi-range read, share-code fetch, file push
   and directory overwrite during transfer and finalization. Include a full
   destination volume and daemon restart. Compare a precomputed SHA-256 file
   manifest before and after retry. Pass when failure never reports success,
   existing data stays recoverable, incomplete content is never presented as
   final, and retained resume data is either reusable or safely discarded.
   Check CLI exit status, HTTP result and MCP response against disk. The
   working tree now includes automatic journaled directory recovery with
   repeated-recovery and conflict tests on Windows and ext4. Repeat the
   separate-volume power-cut checks on NTFS and APFS.

### P1

4. **Run the packaged device matrix.** Platform maintainers. Use Windows ↔
   Linux, macOS ↔ Linux and Windows ↔ macOS with roles reversed. On each pair,
   test fresh pairing, idle lookup, read, share code, authorized file and tree
   push, denied push, restart and reconnect after a network change. Include a
   separate-network trial for any advertised remote connectivity. Record
   discovery method and manual intervention. Require all claimed paths to pass.
   For each of the six archives verify checksum, version and startup on the
   matching architecture. Exercise service install, status, restart and removal
   per supported OS. Mark untested targets experimental or omit them.
5. **Confirm the [beta support policy](../SECURITY.md#beta-support) in release notes.**
   Record tested OS versions, platform scope and migration steps. The
   [OpenAPI contract](../api/openapi.yaml) adds peer-specific invitation
   redemption and a dedicated trust patch schema since alpha.8.
   Capture representative old-client
   requests as fixtures. Unsupported combinations must fail clearly without
   changing stored grants or files. Update [README](../README.md),
   [API examples](daemon-api.md), security policy and release notes together.

### P2

6. **Arrange independent write-path review.** Agree on reviewer, scope,
   revision, remediation and retest evidence. Keep the unaudited disclosure
   until supported by that evidence. Proposed as a separate milestone unless
   the maintainer makes it a beta prerequisite.
7. **Automate repeatable release trials.** Turn the upgrade fixtures, native
   archive startup checks and recovery scenarios above into repeatable jobs.
   Track duration, skipped cases and intermittent failures across candidates.

## Release decision

1. **Candidate rehearsal.** Pick one SHA and run the dry build. Start with
   Windows and Linux using alpha.8 on one side. Run issues 1–3 first, then
   expand to issue 4. Use a further alpha if fixes need wider field testing.
2. **Review.** Attach a result for each case using the record below. Require
   passing CI, fuzz and vulnerability checks on the candidate, all P0 cases
   passed, P1 complete for the published scope and zero unresolved critical
   defects, unauthorized writes, data loss or false success reports. Rerun
   affected cases after fixes. Missing evidence stays open.
3. **Public beta.** With maintainer sign-off, publish `v0.1.0-beta.1` as a
   prerelease, verify downloaded checksums and version, and update the
   landing page status. Keep independent audit status distinct from the
   release label. If verification fails, pause rollout and publish recovery
   instructions based on the tested rollback.

| SHA / archive hash | OS, CPU, filesystem | Peer versions and roles | Case / expected result | Observed result / evidence | Owner / disposition |
| --- | --- | --- | --- | --- | --- |
| [1e7d0ff packages](alpha8-upgrade.md#packaged-beta1-dry-run) | Windows NTFS ↔ Ubuntu WSL ext4, amd64 | alpha.8 → beta.1, Windows first | Upgrade one peer, preserve ID and limited grant | [Passed both ways](alpha8-upgrade.md#windows-and-wsl-service-rehearsal) | Release maintainer, physical hosts and login persistence pending |

Use sanitized logs and fixture hashes. Exclude tokens, invitation codes,
identity archives and private user paths from public reports.
