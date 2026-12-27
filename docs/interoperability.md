# Phase 2.2 interoperability

**Physical coverage on 23 December 2026 — 0 of 6 pairs.** No second
physical machine was identified. A Windows host and its WSL 2 guest
passed the local transfer and upgrade checks below. They share hardware
and cannot establish behavior across a real LAN. See the
[same-host baseline](reliability-baseline.md) for performance measurements.

| Physical hosts A and B | A → B | B → A |
| --- | --- | --- |
| Windows and Windows | Pending | Pending |
| Windows and Linux | Pending | Pending |
| Windows and macOS | Pending | Pending |
| Linux and Linux | Pending | Pending |
| Linux and macOS | Pending | Pending |
| macOS and macOS | Pending | Pending |

A direction means content originating on the first device and checked on
the second, through both a pull and a push. Repeat with the invitation
issuer reversed on fresh profiles. Keep failures, skipped probes and
static-peer trials separate. Never fill a physical cell from a build,
unit test, VM or same-machine result.

## Local evidence

One pair, each direction once, Windows 11 build 26300 amd64 on NTFS
and Ubuntu 24.04.5 amd64 on WSL 2 ext4, kernel 6.18.58.1.
Go 1.27.0, CGO disabled, product sources unchanged from `7134596`.
The Windows binary came from Phase 2.1. The Linux binary was cross-built
on Windows and executed inside Ubuntu. Both reported the expected
platform with `version`. Product SHA-256 values for this run follow.

| Target | Digest |
| --- | --- |
| Windows | `a9cf64d58109efb2e9cad201998496fa4eae3d58d37a45c01ea22aba87b87a7c` |
| Linux | `d5b84cb696e822f4caa792d7ec47db85eeb3675b169598c280da6419fbc5567e` |

- Both used configuration-only setup and foreground daemons with private
  data directories. Ubuntu redeemed a Windows invitation through stdin
  without static addresses. Both listed roots and populated directories.
  Reverse invitation issuance and specifically attributing discovery to
  mDNS were untested.
- Both pulled and pushed a nine-byte text file with spaces and Japanese
  characters in its name. Each destination SHA-256 matched its source.
  Both pushed a five-file tree and a six-file tree including a relative
  path over 260 characters. All four received trees passed independent
  verification. Directory transfer here means upload. The CLI downloads
  one file at a time.
- Both receivers denied initial writes, accepted writes after promotion,
  rejected an absolute destination outside Inbox and denied writes after
  demotion. Neither inbox contained a denied target. Browsing still worked.
- Two attempts using `Share/filename` failed as the folder name was
  redundant. The root-relative filename worked on both. An initial listing
  of the empty Windows share returned EOF before its fixture existed.
  Listing populated shares passed. Empty-directory behavior remains open.
  A Windows destination passed through the WSL launcher lost backslashes.
  Repeating with forward slashes reached the intended root denial.
- In a second experiment, fresh profiles created by source builds from
  `v0.1.0-beta.1` (`9bbccd3`) paired in the same direction. Windows granted
  Ubuntu read-write while Ubuntu kept Windows read-only. The old CLI
  treated both `ls alias:Tree` attempts as local paths. After replacing
  both binaries and reusing those profiles, IDs, aliases, tiers and
  bidirectional reads survived. Both 31-byte role files matched SHA-256.
  Ubuntu pushed a verified tree into Windows. The reverse write failed
  as required. No re-pairing was needed.
- macOS amd64 and arm64 builds are compile evidence only. There was no
  macOS runtime, packaged installer, OS service, mixed-version session,
  rollback or physical network trial. Source builds exercise a portable
  installation and profile reuse. Do not infer package upgrade safety.

## Two-machine procedure

Use two designated test machines on a trusted LAN. Use the same checkout
on each. Record the revision, OS build, CPU architecture, filesystem,
Go version and binary hash. Use disposable shell sessions without existing
Lantern environment overrides. Keep the API on loopback, use an unused
port and stop if the daemon fails to bind. Never start or stop a system
service. No firewall or network configuration change is part of this test.

### Prepare both hosts

Use A values on the first host. On B exchange `a` and `b` in the role
assignments, including the peer variable. The same loopback port works on
separate hosts. For the WSL trial the ports were 48171 and 48172.
Run the build commands from the repository root.

Windows PowerShell 7

```powershell
$role = 'a'
$other = 'b'
$root = (New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([guid]::NewGuid()))).FullName
$root
go build -buildvcs=false -o "$root/lantern.exe" ./cmd/lantern
go build -o "$root/fixture.exe" ./cmd/lantern-interop
Set-Location -LiteralPath $root
Get-FileHash ./lantern.exe
New-Item -ItemType Directory Share,Inbox,downloads
$env:LANTERND_URL = 'http://127.0.0.1:48171'
$env:LANTERN_DAEMON_TOKEN_FILE = "$root/data/.lanternd-token"
```

Linux or macOS with a POSIX shell

```sh
role=a
other=b
root=$(mktemp -d "$HOME/lantern-interop.XXXXXXXX") || exit 1
echo "$root"
go build -buildvcs=false -o "$root/lantern" ./cmd/lantern
go build -o "$root/fixture" ./cmd/lantern-interop
cd "$root" || exit 1
shasum -a 256 ./lantern  # or sha256sum on Linux
mkdir Share Inbox downloads
export LANTERND_URL=http://127.0.0.1:48171
export LANTERN_DAEMON_TOKEN_FILE="$root/data/.lanternd-token"
```

The remaining commands work in both shells. In a second terminal on
each machine set the same role, other, root and two environment values
and change to the printed directory. Do not repeat directory creation.
Use a root without commas. Abort on unexpected errors.

```sh
./lantern version
./fixture create -role "$role" Share/Tree
./fixture create -role "$role" -long Share/Long
./lantern setup --config-only --config "$root/config.json" --device-name "interop${role}" --shared-dirs "$root/Share,$root/Inbox"
./lantern daemon --config "$root/config.json" --data-dir "$root/data" --addr 127.0.0.1:48171 --bootstrap none --allow-writes --writable-dirs "$root/Inbox"
```

Leave the daemon in the foreground. In the second terminal check
`./lantern status` for the correct name, roots and private state path.
On A run `./lantern pair` privately. On B run `./lantern pair -` and
paste the invitation at the prompt. Never retain the invitation, token,
identity key, unredacted logs or screenshots. If pairing fails, record
the stage and elapsed time. A separate [static address trial](networking.md#static-peers)
can test reachability. Keep it out of the invitation pass count.

### Exercise both directions

Run each block on both hosts before moving on. Check exit status and
receiver contents at every step. A denial must leave no destination.

```sh
./lantern devices
./lantern ls "interop${other}:"
./lantern ls "interop${other}:Tree"
./lantern get "interop${other}:Tree/入れ子/日本語のメモ.txt" downloads
./lantern get "interop${other}:Tree/folder with spaces/hello world.txt" downloads
./lantern put "Share/Tree/role-${role}.txt" "interop${other}:denied"
```

Confirm the expected read-tier denial on the last command. Compare each
download to its source on the other host using `Get-FileHash -LiteralPath`
or `shasum -a 256`. Compare byte digests, even when text looks identical.
After both denials, grant the other host write access on both receivers.

```sh
./lantern trust tier "interop${other}" read-write
```

Once both grants are visible in `./lantern devices`, send the payloads.

```sh
./lantern put "Share/Tree/role-${role}.txt" "interop${other}:single file.txt"
./lantern put Share/Tree "interop${other}:received tree"
./lantern put Share/Long "interop${other}:received long"
```

On both receivers compare the single file's digest against the sender's
role file and run both checks. The verifier regenerates expected bytes
locally and checks every path and SHA-256. Record long-path failures
separately. Avoid opening the trees in Finder before verification because
extra files also fail the check.

```sh
./fixture verify -role "$other" "Inbox/received tree"
./fixture verify -role "$other" -long "Inbox/received long"
```

While still authorized, attempt one upload to the **other host's** absolute
`Share/outside` path under its disposable root. For example, substitute the
receiver's actual test path in `./lantern put Share/Tree "interopb:/tmp/EXAMPLE/Share/outside"`.
Use forward slashes for Windows paths such as `C:/Test/Share/outside`.
Require a writable-root denial and an absent destination. A path parsing
error does not establish permission enforcement.

On each receiver run `./lantern trust tier "interop${other}" read`.
After both demotions repeat the upload to a fresh relative name
`revoked`. Require rejection, an absent destination and continued read
access. Record path separators, case sensitivity, normalization and
long-path policy separately when they affect a result. The fixtures do
not exhaust case collisions, Unicode normalization or reserved names.

### Rehearse an upgrade independently

Follow [host preparation](#prepare-both-hosts) with new disposable
roots. Return to the repository root in the same shell, keeping `root`
set to the new profile directory. Stop on any failure. Keep the source
archive and older binary inside a fresh subdirectory of that profile.

Linux or macOS

```sh
(
  set -eu
  build=$(mktemp -d "${root:?}/upgrade.XXXXXXXX")
  git archive -o "$build/beta.tar" v0.1.0-beta.1
  mkdir "$build/src"
  tar -xf "$build/beta.tar" -C "$build/src"
  cd "$build/src"
  go build -buildvcs=false -o "$build/lantern-old" ./cmd/lantern
  ln "$build/lantern-old" "$root/lantern-old"
)
if [ "$?" -ne 0 ]; then exit 1; fi
cd "$root" || exit 1
```

Windows PowerShell 7

```powershell
$ErrorActionPreference = 'Stop'
$build = (New-Item -ItemType Directory -Path (Join-Path $root ([guid]::NewGuid()))).FullName
git archive -o "$build/beta.tar" v0.1.0-beta.1
if ($LASTEXITCODE) { throw 'Archive failed' }
New-Item -ItemType Directory -Path "$build/src"
tar -xf "$build/beta.tar" -C "$build/src"
if ($LASTEXITCODE) { throw 'Extraction failed' }
go -C "$build/src" build -buildvcs=false -o "$build/lantern-old.exe" ./cmd/lantern
if ($LASTEXITCODE) { throw 'Build failed' }
[IO.File]::Copy("$build/lantern-old.exe", "$root/lantern-old.exe", $false)
Set-Location -LiteralPath $root
```

Repeat setup, launch, pairing
and the A-side grant using `./lantern-old`. Leave the grant on B at read. Record IDs privately
for equality checks. Stop both foreground daemons with Ctrl+C, wait
for exit, then run only the daemon command with the current build and
the same paths and flags. Check status and devices before any pairing.
Require unchanged IDs, aliases and tiers. On both hosts run
`./lantern get "interop${other}:Tree/role-${other}.txt" downloads` and
compare SHA-256. B's tree push to A must verify, A's push to B must fail.
For packaged testing also record artifact provenance, checksum, version
and executable startup on each OS. Leave service registration untouched.

### Evidence and cleanup

Record one row per direction and trial. Include the physical or virtual
topology, build IDs, invitation issuer, discovery or fallback route,
setup, browse, file hashes matched, directory verification, permission
outcomes, upgrade checks, timeouts and cleanup. Use pass, fail or untested
for each check. Retain sanitized error text only.

Stop just the foreground test daemons, confirm their processes exited,
close the test shells and remove only the verified disposable root and
build directory on each host. Include downloaded files, profiles, tokens,
invitations and logs in cleanup. Never remove a normal Lantern profile.

Local validation used `go test -count=1 -timeout 5m ./...` and
`go vet ./...` on Windows. The Linux fixture test binary also passed
inside Ubuntu. Unit tests cover fixture corruption, missing and extra
entries, wrong roles and existing-target refusal. They simulate fixture
errors without exercising network transfers.

The local run stopped only its test processes and verified removal of both
disposable roots. The final verifier checked all five received trees again
before cleanup.
