# Alpha.9 readiness and release rehearsal

**29 December 2026 · Proceed to installation trials. Hold publication.**

Phases 4.4.1 and 4.4.2 evaluated [merged main at 7e530fd](https://github.com/shx-dow/lantern-go/commit/7e530fd0033615c19588e3eeaac66a6ec0fad81f).
The [release rehearsal](https://github.com/shx-dow/lantern-go/actions/runs/52540666963)
used `version=v0.1.0-alpha.9` with `dry_run=true`. Verification passed and
GitHub skipped the publish job. No tag or release was created.

## What changed since the previous hold

- **Packaging passed.** The [previous rehearsal](alpha-readiness.md) found
  a missing guide. All six archives now include `docs/systemd-lifecycle-lab.md`.
  The packaged Markdown and OpenAPI files matched the candidate source
  ignoring line endings. Local Markdown file links resolved in each archive.
- **Credential fixes landed.** [PR #202](https://github.com/shx-dow/lantern-go/pull/202)
  is in the candidate. All 13 selected token, permission persistence and
  restart tests passed on Ubuntu under WSL with Go 1.26.12, including
  private regeneration, link refusal and preservation of unreadable files.
  The selection was `go test -count=1 -run 'Token|TierSurvivesRestart|RestartNodeReusesProfile' ./internal/daemon ./internal/bench`.
  Module verification passed on Windows and Linux.
- **Main CI passed.** The [merged-commit run](https://github.com/shx-dow/lantern-go/actions/runs/52540434281)
  passed Linux, macOS and Windows tests, Windows race tests, lint and the
  web build. The quick feedback job runs only on pull requests.

## Package evidence

The local download matched all 11 entries in `SHA256SUMS`. The SHA-256
of the checksum file itself was
`8c5e187ae5db451b6c75974cf9c32d9afd6e550ff2427a45ae6aabf52d06f05c`.

| Target | amd64 and arm64 checks | Execution |
| --- | --- | --- |
| Linux | Each Debian executable matched its archive byte for byte | GitHub ran the amd64 archive and installed, ran and removed the amd64 package in a temporary root |
| Windows | Both WinGet files referenced the matching ZIP name, digest and nested executable | Local amd64 ZIP reported the expected version and full commit. Help listed connect, find, grep and read |
| macOS | Homebrew formula referenced both archive names and digests. Ruby syntax passed | Neither binary ran in this rehearsal |

The archives are unsigned. Checksums verify consistency with the downloaded
manifest. The package metadata points to future release URLs. No package
registry was updated. The workflow retains archive artifacts for seven days.
Recheck the exact final bytes if the workflow rebuilds them.

## Remaining decisions and trials

1. **Discovery risk remains open.** The [candidate scan](https://github.com/shx-dow/lantern-go/actions/runs/52540434337)
   reported [GO-2024-3218](https://pkg.go.dev/vuln/GO-2024-3218) reachable
   in `go-libp2p-kad-dht v0.43.1`. The advisory lists no known fixed
   version. CI allows this warning. Discovery can fail for an online
   device. Under the [release policy](../SECURITY.md#dependency-advisory-review),
   the maintainer must explicitly accept the availability risk or verify
   a mitigation before publication. This rehearsal grants no acceptance.
2. **Phase 4.4.3** recorded [packaged installation trials](alpha9-install-trials.md)
   on Windows and Ubuntu WSL amd64. For remaining targets, use disposable
   profiles on each claimed platform. Record OS, architecture, hashes
   and network. Test clean install, first read, pairing in both directions,
   verified transfer, restart, upgrade from alpha.8, rollback and uninstall.
   Include [mixed-version invitation direction](alpha8-upgrade.md) and
   native package-manager checks. Keep untested targets experimental.
3. The [release notes](alpha9-release-notes.md), [upgrade guide](alpha9-upgrade.md)
   and [tester walkthrough](alpha-testing.md) were added after this run.
   Repeat the dry run on the final candidate. Check that the archived
   notes match the reviewed text and retain the unsigned-build warning
   and tested scope. Recheck checksums and advisory status before seeking
   publication approval.
