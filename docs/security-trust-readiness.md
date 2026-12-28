# Phase 2.8 security and trust review

Reviewed merged main `3296fce` on 28 December 2026. This is an internal
review of the existing controls. Report suspected vulnerabilities privately
as described in [the security policy](../SECURITY.md).

## Findings and plan

1. **Daemon credentials.** The old loader checked permissions only after
   reading a nonempty token. A blank file could retain broad permissions
   when reused, and read errors fell through to generation. Check the
   directory entry before reading, stop on errors, and use the existing
   private-file publisher for missing or blank tokens. Test regeneration,
   link refusal and stability across restart. Preserve explicit overrides.
2. **Peer permissions.** Keep the current gates. Review and rerun tests
   for read-only defaults, root confinement, tier changes, removal and
   regrant during a push. No change to pairing or transfer semantics.
3. **Dependencies.** Keep the existing release gate for the discovery
   advisory. An explicit risk decision remains with the maintainer.

## Trust boundaries

The operator controls the daemon account, profile and host. Protect the
profile directory, identity backups, token and trust store as private
state. A local process with the bearer token can act as the operator
through the authenticated v1 API, including changing grants. Treat MCP
clients with token access the same way. Use a trusted host account and
keep the listener on loopback. POSIX mode checks do not establish Windows
ACL isolation. This review assumes no hostile concurrent changes inside
the profile by another process running as the operator.

Discovery supplies addresses. Verify the intended peer ID separately.
An invitation grants persistent access on redemption. Share codes grant
access to a specific share independently of pairing. Keep both out of
logs, tickets and shell history. Check diagnostic output for paths,
addresses and peer IDs before sharing. The regression suite covers
invitation echo suppression, token omission in MCP setup and refusal
without configuration disclosure. This is not a review of every log sink.

For paired operations, `ReadableRootsFor` checks the current read grant.
`WritePolicyFor` requires device permission and a read-write grant, with
effective roots confined to the device policy. The trust store invalidates
pending write grants after a persisted removal, downgrade or change to
writable roots. A later regrant cannot revive the old grant. Publication
already under way can finish before revocation returns. Revocation cannot
recall bytes already delivered. Remove access on both devices separately
and cancel outstanding shares independently. See [permissions](permissions.md).

## Dependency posture

Module verification passed on Linux amd64 (Go 1.26.12) and Windows amd64
(Go 1.27.0). On Linux with CGO disabled, `govulncheck` v1.9.0 reported
the same single reachable advisory before and after the change
(exit 3, database timestamp 2026-12-16 21:59:06 UTC).
[GO-2024-3218](https://pkg.go.dev/vuln/GO-2024-3218) affects discovery
through go-libp2p-kad-dht v0.43.1. The scan listed no fixed version.
The existing CI exception remains limited to that ID. A known static
address can help a peer-ID operation but does not repair DHT discovery.
Recheck with a fresh database before publishing and record maintainer
acceptance or verified mitigation per [the release gate](../SECURITY.md#dependency-advisory-review).
Module verification checks cached content. Neither check establishes that
all platforms or future database revisions are clear.

## Verification

The Linux pre-change run failed the blank-file permission and dangling-link
checks. The loader now checks the existing entry before reading and uses
`storage.WritePrivateFile` to publish newly generated credentials. Existing
nonempty tokens remain stable. Narrowing permissions cannot invalidate
previous copies of a token. Rotate any suspected exposed credential.

Windows tests and vet passed. Linux race tests, vet and Staticcheck 2026.2.1 passed. The
focused token tests also passed under the race detector, including
preservation of an unreadable file. The mode and unreadable-file tests
require POSIX permissions, and link coverage requires symlink support.

Run in a disposable Linux checkout with the Go dependencies cached.
The advisory check requires access to the Go vulnerability database.

```sh
go mod verify
go install golang.org/x/vuln/cmd/govulncheck@v1.9.0
CGO_ENABLED=0 "$(go env GOPATH)/bin/govulncheck" ./...
go vet ./...
unshare -Urnmpf --kill-child --mount-proc sh -e <<'END'
ip link set lo up
ip link add lab type dummy
ip addr add 10.25.0.1/24 dev lab
ip link set lab multicast on up
go test -race -count=1 -timeout 6m ./...
END
```
