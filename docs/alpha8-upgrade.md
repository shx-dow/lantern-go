# Alpha.8 upgrade and rollback rehearsal

## Alpha.8 client compatibility

On 21 December 2026 we built the CLI and Go client from `v0.1.0-alpha.8`
(`ff4bd72`) and tested them against `d89ecd7` on Windows amd64 with Go
1.26.12. Each run used two foreground LAN-only daemons on one machine,
fresh private profiles, separate shared directories and no static peers.
These were source builds. Earlier packaged upgrade results follow below.

**For a new mixed-version pairing, create the invitation on alpha.8 and
redeem it on the upgraded daemon.** Existing paired profiles can follow
the rolling upgrade procedure below.

| Inviter | Redeemer | Fresh LAN pairing with the alpha.8 client |
| --- | --- | --- |
| Candidate | Candidate | Passed twice |
| Alpha.8 | Candidate | Passed twice |
| Candidate | Alpha.8 | Timed out three times with HTTP 400 |
| Alpha.8 | Alpha.8 | Same timeout in the control run |

The alpha.8 redeemer reported no peers found for the invitation. On the
third mixed-version failure we compared both trust lists and shared file
contents before and after the request. Neither changed. The older daemon
lacks the candidate's LAN lookup step for fresh invitations.

The old CLI returned the expected daemon ID for `status` and completed
`peers`, `devices`, `list history`, `list transfers` and `list shares`.
The old Go client exercised invalid-token rejection, pairing, device and
file listings, reads, trust updates, file and tree pushes, share creation,
fetch polling, history, cancellation and trust removal. Successful runs
compared received bytes and checked denial before granting writes, outside
the writable inbox and after removing trust.

Representative alpha.8 request bodies with fixture values substituted
are shown below. Send the two PATCH requests separately to exercise the
old client's partial updates. Use a valid invitation and paths from the
isolated profiles.

| Request | JSON body |
| --- | --- |
| POST /v1/pairing/redeem | `{"invitation":"<invitation>"}` |
| PATCH /v1/trust/{peer_id} | `{"tier":"read-write"}` |
| PATCH /v1/trust/{peer_id} | `{"writable_roots":["<inbox>"]}` |
| POST /v1/pushes | `{"to":"<peer_id>","path":"<file>","remote_path":"<inbox-file>"}` |
| POST /v1/pushes | `{"to":"<peer_id>","path":"<tree>","remote_path":"<inbox-tree>","overwrite":true}` |

## Fresh candidate rehearsal

On 20 December 2026 we verified the alpha.8 archive hashes below and used
[dry run 50613498520](https://github.com/shx-dow/lantern-go/actions/runs/50613498520)
from `f1ce982`. The beta.1 archive SHA-256 values were

| Target | SHA-256 |
| --- | --- |
| Windows amd64 | `fe82f35263484631f909bc3bffbffb130bf0805f8a49c9190babaa53eb60a6a3` |
| Linux amd64 | `458efc16c98dfcea2f4474450e3b1149894d766de88f66b0d1d782062ee4bd39` |

Both Windows and Ubuntu WSL passed all seven stages in the table below
using two local foreground daemons per OS. A separate Windows ↔ WSL trial
passed the first five stages over the virtual network, upgrading Windows
first. Windows dialed the WSL virtual IP as a static peer. The two rollback
methods using saved profiles and encrypted identity archives ran within
each OS. All profiles were disposable. No recovery record was pending
during rollback. Follow the [rollback precautions](../SECURITY.md#version-compatibility)
before using an older binary.

Each stage preserved peer IDs, aliases, read-write tiers and inbox limits.
Both directions passed authenticated HTTP reads with SHA-256 verification,
file pushes, denial outside the inbox, directory replacement with removal
of the old entry, and share-code fetches with terminal success and byte
comparison. We established trust through the API. These runs do not cover
invitation pairing, automatic discovery, installed services or separate
physical devices.

## Earlier rehearsal

18 December 2026 · Passed on Windows amd64 and Ubuntu under WSL amd64.
Each run used two foreground daemons on one host. The Windows and Linux pairs
ran separately. The candidate was a local build of [merged main](https://github.com/shx-dow/lantern-go/commit/1e7d0ff478db76f97dc7b773e4769e392a16de33).

## Results

| Stage | Peer A | Peer B | Windows | Linux |
| --- | --- | --- | --- | --- |
| Establish trust and save both profiles | alpha.8 | alpha.8 | Pass | Pass |
| Upgrade one peer | main | alpha.8 | Pass | Pass |
| Upgrade both | main | main | Pass | Pass |
| Restart with existing state | main | main | Pass | Pass |
| Run old binaries against upgraded state | alpha.8 | alpha.8 | Pass | Pass |
| Restore saved alpha.8 state directories | alpha.8 | alpha.8 | Pass | Pass |
| Import encrypted alpha.8 identity archives into empty state directories | main | main | Pass | Pass |

Each stage checked both directions. Peer IDs, aliases, read-write tiers,
per-peer writable roots, device names and shared directories stayed consistent.
The configuration files remained unchanged. Existing bearer tokens survived
the in-place changes and snapshot rollback. Identity import used fresh tokens.

## Procedure

1. Verify the [alpha.8 release](https://github.com/shx-dow/lantern-go/releases/tag/v0.1.0-alpha.8)
   archives against SHA256SUMS. Build main with CGO disabled and
   `go build -trimpath -o <candidate> ./cmd/lantern`.
2. Give each daemon a disposable state directory, JSON config, separate
   loopback HTTP port and fixed P2P port. Use LAN mode and supply the first
   peer's loopback multiaddress to the second. Enable writes to the share
   and narrow each peer's grant to its inbox using reciprocal `POST /v1/trust`
   requests. Keep these grants throughout the rehearsal.
3. For each row inspect status and trust over the authenticated HTTP API.
   Read an 8 KiB fixture, push a file and compare bytes and SHA-256, verify
   a push outside the inbox is refused without creating a file, overwrite
   a directory and check that the old entry disappears, then fetch a share
   code and require a successful terminal state and matching contents.
4. Stop both processes between rows. After the first row copy each complete
   state directory and use alpha.8 identity export with a temporary passphrase.
   For the last two rows restore the snapshot and import the archive separately.
   Keep machine configuration and startup flags constant. Discard the profiles
   and backups after testing.

## SHA-256 evidence

| Artifact | SHA-256 |
| --- | --- |
| Windows alpha.8 ZIP | `e2cbc2883ae13ded1a472a9d41588663e567d481574d807a066922ea9a13b146` |
| Windows main binary, Go 1.27.0 | `53da51ef8d2ebe6c5d3dc966fd85edd3f7ff6683d5d5e03df651570e4dbfce47` |
| Linux alpha.8 tar.gz | `ed667b5b4029119f79609ebda43f8d6b43f7c57b7af4db019dc81cb0ce673870` |
| Linux main binary, Go 1.26.12 | `e7a14ed720651dbec3ade60e8539e8cbdd36774ae165c0a17d17bf262b303d64` |

## Packaged beta.1 dry run

The [18 December release rehearsal](https://github.com/shx-dow/lantern-go/actions/runs/50356147159)
used the same commit with `version=v0.1.0-beta.1` and `dry_run=true`.
All six builds and archive verification passed. The publish job was skipped.
No beta tag or release was created.

All downloaded archives matched the workflow SHA-256 output. Each contained
the expected binary, licence, README, security policy, API examples and
OpenAPI contract. Binary headers matched the target architecture and each
binary contained the expected version and commit.

| Archive target | SHA-256 | Execution |
| --- | --- | --- |
| Windows amd64 | `75ce51362c38575793fe070bcddf019190e2d6913097d143f2fdd95f125caa43` | All seven stages passed |
| Windows arm64 | `3d68ac234c4b6e5272a5564820859e2f1ea406f98c0811ed36aa1adbf3009344` | Archive checks only |
| Linux amd64 | `7a10f4b91d1b3d183d1f703a5a991da89f06f6c35f35c1b7bf4744765f416676` | All seven stages passed under WSL |
| Linux arm64 | `3372d0859198a46e753a64be80d6ec2625331da462f47ec9e28c5a2330771baf` | Archive checks only |
| macOS amd64 | `7a9c2f3232b055e52b9440086a2555e319d4de56d14ee45151c44013a2d9a302` | Archive checks only |
| macOS arm64 | `1a9a73d6398d0e66247190e3de45cc6e2d25c0caccbb88950763409dbd3a9463` | Archive checks only |

Both executed packages reported Go 1.26.12 and the expected commit. These
hashes identify this run only. Verify checksums again for a published build.

## Windows and WSL service rehearsal

On 18 December 2026 the Windows amd64 host (build 26300, NTFS) exchanged
files with Ubuntu 24.04.5 LTS amd64 (WSL, ext4) over the virtual network.
This run used the alpha.8 and beta.1 packages identified above. The beta
artifacts were built at `1e7d0ff`. The merge of PR #189 at `f4b392f` left
the application source and Go dependencies unchanged.

Both daemons used disposable data directories, a fixed peer port, LAN mode
and local HTTP endpoints. Windows used Ubuntu's virtual IP and peer ID as
a static peer. We added reciprocal trust via the HTTP API once and narrowed
each peer's write scope to an inbox under its share.

| Stage | Windows | Ubuntu | Both transfer directions |
| --- | --- | --- | --- |
| Initial service installation | alpha.8 | alpha.8 | Pass |
| Windows upgraded first | beta.1 | alpha.8 | Pass |
| Ubuntu upgraded next | beta.1 | beta.1 | Pass |
| Restart both | beta.1 | beta.1 | Pass |
| Terminate the Ubuntu test process and restart the Windows command | beta.1 | beta.1, automatically restarted by systemd | Pass |

At each stage the service status, peer IDs, API tokens, device names,
shared directories, aliases, trust tiers and writable roots matched the
expected values. Each peer read the other peer's file, pushed a file with
matching SHA-256 and contents, received a refusal outside the inbox, pushed
a directory and fetched a share code. The directory was replaced in later
stages and its contents checked. The last row exercises fresh transfers
after a crash between operations. It does not test an in-flight transfer.

### Service isolation and cleanup

- Windows used the packaged CLI to install and remove the per-user startup
  entry. The harness launched its exact registered command and checked
  running status without signing the user out. The entry was absent afterward.
- Ubuntu already had an active Lantern service. A test-only wrapper mapped
  the CLI's systemctl calls to a uniquely named runtime unit with the
  generated unit contents. The real user manager enabled, started, restarted
  and removed that unit. After a forced exit, systemd started a new PID
  automatically. The original daemon kept its PID throughout the run.
  Final checks found no test unit and confirmed the original service was active.

## Remaining beta evidence

All replacements finished before downgrade. Clear any unresolved recovery
using the journal-aware version before considering rollback. Alpha.8 predates
that journal. Verify Windows sign-in, default-name Linux service installation
and login persistence in a clean account, native macOS, ARM64 hardware and
separate physical devices. Invitation pairing, automatic discovery, network
changes and interrupted upgrade recovery remain outside this rehearsal.
