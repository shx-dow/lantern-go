# Phase 4.4.3 packaged installation trials

**29 December 2026. Hold public distribution.** Windows and Ubuntu WSL
amd64 passed the local upgrade and rollback matrix. This covers two
processes per system on one host. Physical networks, macOS, ARM64 and
native Windows sign-in service behavior remain unverified.

## Candidate and controls

The [alpha.9 rehearsal](alpha9-rehearsal.md) built commit `7e530fd`.
The control was the [published alpha.8 release](https://github.com/shx-dow/lantern-go/releases/tag/v0.1.0-alpha.8)
at `ff4bd72`. All inputs matched their respective checksum manifests.

| Input | SHA-256 |
| --- | --- |
| Windows amd64 ZIP, alpha.9 | `4e0ca24ed86499ab86c38167e14d55c8a8253381e5e4d43139e248bf56c3cc90` |
| Linux amd64 archive, alpha.9 | `622f5f95a3727305fdc9ecc076496798002f03bc1b3369a6bac43c3e5e8672f2` |
| Linux amd64 Debian package, alpha.9 | `089e54f504d6dac44fc67977e2a4451f3768a5a48c19c61c062ff8a925e45cbb` |
| Windows amd64 ZIP, alpha.8 | `e2cbc2883ae13ded1a472a9d41588663e567d481574d807a066922ea9a13b146` |
| Linux amd64 archive, alpha.8 | `ed667b5b4029119f79609ebda43f8d6b43f7c57b7af4db019dc81cb0ce673870` |

## Fresh pairing

Use two disposable profiles with separate data directories, shared folders,
loopback HTTP ports and LAN-only daemons. For each fresh direction, use
a new pair of profiles. On Windows 11 Home build 26300, check that the
chosen peer ports are available for both TCP and UDP. The original
TCP-only fixture picked reserved UDP ports and failed to start some peers.
The corrected matrix passed with dual-protocol port checks. Ubuntu 24.04.5
under WSL2 used a private network namespace with loopback and a multicast
dummy interface for two-peer tests.

| Inviter → redeemer | Windows amd64 | Ubuntu WSL amd64 |
| --- | --- | --- |
| alpha.9 → alpha.9, both directions without static peers | Pass | Pass |
| alpha.8 → alpha.9 without static peers | Pass | Pass |
| alpha.9 → alpha.8 without static peers | HTTP 400, no peers | HTTP 400, no peers |
| Mixed versions with a static peer, both directions | Pass | Pass |

**For mixed versions, create the invitation on alpha.8 and redeem it on
alpha.9.** The reverse direction without static peers exceeded the initial
25-second client deadline. With a 90-second deadline, both older daemons
reported no peers and both sides’ trust lists remained unchanged.

Use `pair --json` on the inviter and pipe just the invitation into
`pair -` on alpha.9. The older CLI does not advertise stdin redemption.
For the older redeemer, use its authenticated daemon pairing endpoint.
Keep invitations and bearer tokens out of logs.

## Upgrade, restart and rollback

On each OS, start two alpha.8 daemons, supply the first peer's loopback
multiaddress to the second and establish reciprocal read-only trust
through the daemon API. Stop both peers and snapshot both state directories.
Repeat the checks below after each change, stopping the daemons between
stages. No recovery record was pending during rollback.

| Stage | Windows amd64 | Ubuntu WSL amd64 |
| --- | --- | --- |
| Baseline on alpha.8 | Pass | Pass |
| Upgrade one peer to alpha.9 | Pass | Pass |
| Upgrade both to alpha.9 | Pass | Pass |
| Restart both on alpha.9 | Pass | Pass |
| Return to alpha.8 with upgraded profiles | Pass | Pass |
| Restore the saved alpha.8 profiles | Pass | Pass |

At each stage, compare peer IDs and token hashes with the baseline.
Use the saved aliases to download an 8,193-byte random file in each
direction and compare SHA-256 with the source. On each alpha.9 client,
also find `test.log`, match the expected error on line two with `grep`
and check the final line with `read --tail 1`. The archive trials used
foreground daemons. Windows stopped them with process termination.

## Service and removal checks

- Ubuntu WSL passed three runs of `TestDeviceLifecycle` with the packaged
  alpha.8 provider and alpha.9 replacement, one-second idle interval and
  isolated network. Checks included crash recovery, trust persistence,
  read-only write refusal and removal of a shared root after restart.
- Installed the amd64 Debian package with `dpkg --root` into a disposable
  directory. Its executable matched the archive. A transient systemd
  user unit restarted with a new PID and preserved its peer ID, token,
  name and shared folders. Stopped the unit and purged the package.
  The executable was gone and the separate user token remained.
- Removed the temporary Windows portable installations and profiles.
  WinGet 1.30.320 validated both architecture manifests. Installation
  from their release URLs requires published assets. Homebrew and WinGet
  installs were not exercised.

## Before publishing

Carry the mixed-version pairing guidance into the release notes. Retain
the unsigned-build warning, scope platform claims to actual coverage,
and resolve the [discovery risk decision](../SECURITY.md#dependency-advisory-review).
The local trials cannot establish physical network reliability.
