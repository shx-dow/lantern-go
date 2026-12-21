# Receiver write permissions · P0 review

17 December 2026 · Base `20e9a55` · **Open pending platform evidence**

The receiver checks write permission for each new push. In the tested
downgrade case, an already paired client lost permission to create files
and to replace an existing file even when it explicitly requested overwrite.
The original bytes remained intact. The subsequent implementation also
checks a pending transfer's grant at final placement.

This internal review covers peer pushes of files and directories. Local
downloads, identity imports and independent audit sign-off are outside this
result. Directory replacement crash recovery is covered separately in
[Interrupted transfer and crash recovery](crash-recovery.md).

## Who authorizes a push?

1. The [CLI](../cmd/lantern/push.go) calls the [daemon client](../pkg/lanternclient/client.go).
   The [MCP push tool](../internal/mcpserver/server.go) also submits
   `POST /v1/pushes`. Direct HTTP callers use the same endpoint.
   [Daemon startup](../internal/daemonapp/app.go) wraps the API with bearer
   authentication. This controls access to the sending daemon.
2. The [HTTP handler](../internal/daemon/fs.go) passes the request to
   [PushFile](../internal/daemon/daemon.go). Files and staged directory
   archives use the [streaming client](../pkg/lantern/fs.go). The sender
   requests a destination and whether replacement is allowed.
3. The [receiver](../internal/p2p/fs.go) identifies the connected peer from
   the stream. Its [grant callback](../internal/p2p/list.go) defaults to
   refusal. [WritePolicyFor](../internal/daemon/access.go) requires a known
   peer, device write opt-in, a write-capable tier and nonempty effective
   roots. It applies a size limit. A peer-specific scope narrows device
   roots. Without a narrower scope a write-capable peer uses the device roots.
4. The receiver resolves the destination and checks replacement consent,
   stages content and verifies the digest before publication. Files use
   create-if-absent or replacement. Trees expand in staging and replace the
   whole destination when approved. A digest confirms content integrity,
   while the trust policy determines permission.

## Evidence

Windows amd64, Go 1.27.0. Baseline `go test -json -count=1 -timeout 5m ./...`
reported 776 passing and 31 skipped top-level test entries, excluding subtests.
The following checks use temporary data and local test peers.

| Control | Evidence | Result |
| --- | --- | --- |
| Daemon authentication and input | [Auth](../internal/daemon/auth_test.go), [push handler](../internal/daemon/push_test.go), [MCP schema](../internal/mcpserver/schema_test.go) | Bearer handling, request validation and overwrite forwarding covered separately |
| Device and peer permission | [Access over libp2p](../internal/daemon/access_e2e_test.go), [trust scopes](../internal/daemon/trust_tiers_test.go) | Defaults, disabled writes, tier changes, limited roots and restart covered |
| Overwrite after downgrade | Extended `TestLoweringTierRevokesWrite` | Five consecutive passes. Checks refusal and reads the original file back on the receiver. |
| File and tree replacement | [File writes](../internal/p2p/fswrite_test.go), [directory writes](../internal/p2p/audit_push_dir_test.go), [concurrent publication](../internal/p2p/publish_race_test.go) | Consent, root restrictions, existing destinations and preservation on listing failure covered |
| Incomplete or incorrect content | [Digest checks](../internal/p2p/digest_test.go), [write tests](../internal/p2p/audit_write_test.go) | Rejection, cleanup and preservation of existing content covered for tested cases |
| Interrupted directory replacement | [Crash recovery](crash-recovery.md), [recovery tests](../internal/p2p/crash_recovery_test.go) | Private journal, automatic restore/keep, repeated recovery, conflict preservation and write refusal covered on Windows and ext4 |

## Decisions before sign-off

1. **Revocation during an active transfer — implemented.** The receiver
   captures a per-peer grant before accepting content and holds its read
   lock during final placement. A persisted tier or writable-root change
   or removal invalidates the old grant, waiting for placement already in
   progress. Receiving, verification and extraction may continue in staging.
   The sender receives a refusal at publication. A regrant authorizes only
   new pushes. `TestRevokeDuringPush` changes the tier between body chunks
   for both file and tree replacements, verifies preservation and retries
   with a fresh grant. `TestPendingWriteGrantLifetime` checks root changes,
   removal, re-pairing, alias updates and failed persistence.
2. **Filesystem permissions.** Windows and Linux checks passed as detailed
   below. Native macOS results remain open.
3. **Crash recovery — implemented in the working tree.** [Process termination
   and recovery tests](crash-recovery.md) confirmed the gap between directory
   moves and now verify automatic journaled reconciliation without manual
   repair or test-assisted restoration. Windows and Ubuntu/WSL focused suites
   passed under the race detector, including repeated recovery, conflicts,
   completion preservation and daemon startup refusal on a corrupt or
   unresolved journal. Keep the recovery P0 open until packaged daemon
   restarts, native macOS and power-loss durability are verified.

### Filesystem verification after the revocation change

[TestPushPrivateRootPermissions](../internal/p2p/push_permissions_test.go)
pushes a file into a new parent and expands a nested directory, then replaces
both. On each pass it checks the contents and permissions of eight paths.
[TestPushOverwritePreservesOtherHardLink](../internal/p2p/audit_write_test.go)
now asserts that only the named destination gets the new bytes. It runs by
default and skips if the filesystem cannot create the link.

| Environment | Observed result |
| --- | --- |
| Windows amd64, NTFS | Both tests passed three times with race detection. The [Windows check](../internal/p2p/push_permissions_windows_test.go) sets a protected private test root and verifies each child has exactly one inherited allow entry for the test user. Package vet passed. |
| Ubuntu under WSL, amd64, ext4 | Both tests passed three times each with and without race detection. The [Unix check](../internal/p2p/push_permissions_unix_test.go) requires 0700 directories and 0600 files under a 0700 root. The P2P and daemon suites also passed before the hard-link assertion was added. |
| macOS arm64 and amd64 | Test binaries cross-compiled. Native execution and APFS behavior remain unverified. |

Reproduce on each native filesystem with
`go test -race -count=3 -v -run '^TestPush(PrivateRootPermissions|OverwritePreservesOtherHardLink)$' ./internal/p2p`.
The [CI matrix](../.github/workflows/ci.yml) includes these tests automatically.
On 20 December 2026 both passed three times without skips under the race
detector on the Windows NTFS host using the Go source from `24078e9`.

### Separate Windows account

In an offline Windows Recovery Environment guest (amd64, 10.0.26100.1),
we extended the private-root test temporarily to use an NTFS disk and
run an access probe after creation and again after explicit replacement.
The owner was the guest system account. At each stage the probe created
a fresh non-admin local user, logged it on and impersonated that user
for the file operations. The two users had distinct SIDs. Each could
open a separate control file explicitly granted to it for reading and
writing. Each was denied all nine opens requesting generic read, generic
write or delete access on the protected root, the pushed file and a nested
file in the expanded tree. The owner verified contents and inherited ACLs.
Both guest accounts were removed. No host accounts were changed.

This covers a system-owned private share in the recovery environment.
An ordinary desktop user's profile and custom ACLs need separate coverage.
These results cover inheritance under private roots. They do not establish
preservation of custom per-file permissions inside more permissive folders.

### Dependency exceptions

On 18 December 2026 the revised [CI check](../.github/workflows/vulncheck.yml)
ran locally on Ubuntu under WSL with Go 1.26.12, CGO disabled and
`govulncheck` v1.9.0. The database was updated on 16 December. One advisory
remained reachable. The [release review policy](../SECURITY.md#dependency-advisory-review)
assigns follow-up to the release maintainer before each release and on DHT
dependency changes.

| Go advisory | Disposition |
| --- | --- |
| [GO-2026-6278](https://pkg.go.dev/vuln/GO-2026-6278) | Withdrawn on 9 December 2026. Removed the exception. A simulated recurrence failed the check. |
| [GO-2024-3218](https://pkg.go.dev/vuln/GO-2024-3218) | Reachable in go-libp2p-kad-dht v0.43.1. No fixed version listed. CI warns. [Maintainer acceptance](beta-readiness.md#discovery-advisory) applies to beta.1 only. |

Keep any sensitive findings in the [private reporting process](../SECURITY.md).
