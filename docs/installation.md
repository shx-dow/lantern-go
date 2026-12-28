# Install Lantern

Use matching builds on the two devices. The commands in this checkout
can differ from a published release. Check the help bundled with your
binary before following a guide from a different version.

## Build from source

Run these commands at the repository root with Go 1.26 installed.

```sh
go build ./cmd/lantern
./lantern version
```

On Windows, use `.\lantern.exe version`. To install into your Go binary
directory, run `go install ./cmd/lantern`. Add `GOBIN` (by default the
`bin` directory under your Go workspace) to PATH. Choose a stable location
before registering a service or generating MCP settings.

## Release archives

Before updating, follow the [upgrade and rollback steps](../SECURITY.md#upgrade-and-rollback).
Releases built from this checkout include six archives, two Debian packages,
two WinGet manifests, a Homebrew formula and `SHA256SUMS`. Older releases may
only provide archives. Use the files from the same tag throughout.

Download the archive for your platform from the
[releases page](https://github.com/shx-dow/lantern-go/releases). Each archive
name includes the release tag, shown here as `<version>`.

| platform | archive |
| --- | --- |
| Linux amd64 | `lantern_<version>_linux-amd64.tar.gz` |
| Linux arm64 | `lantern_<version>_linux-arm64.tar.gz` |
| macOS amd64 | `lantern_<version>_darwin-amd64.tar.gz` |
| macOS arm64 | `lantern_<version>_darwin-arm64.tar.gz` |
| Windows amd64 | `lantern_<version>_windows-amd64.zip` |
| Windows arm64 | `lantern_<version>_windows-arm64.zip` |

`SHA256SUMS` carries one line per asset. Download it beside the archive you
want, then check that one line and unpack. Set `VERSION` to the tag you
downloaded, for example `v0.1.0-alpha.8`.

For Linux amd64, run the following commands.

```sh
VERSION=v0.1.0-alpha.8
grep 'linux-amd64\.tar\.gz' SHA256SUMS | sha256sum -c -
tar -xzf "lantern_${VERSION}_linux-amd64.tar.gz"
cd linux-amd64
./lantern version
```

For macOS arm64, use the following commands.

```sh
VERSION=v0.1.0-alpha.8
grep 'darwin-arm64\.tar\.gz' SHA256SUMS | shasum -a 256 -c -
tar -xzf "lantern_${VERSION}_darwin-arm64.tar.gz"
cd darwin-arm64
./lantern version
```

On Windows amd64, open PowerShell.

```powershell
$version = "v0.1.0-alpha.8"
Get-FileHash ".\lantern_${version}_windows-amd64.zip" -Algorithm SHA256
# Compare the hash with the matching line in SHA256SUMS.
Expand-Archive ".\lantern_${version}_windows-amd64.zip" .
.\windows-amd64\lantern.exe version
```

Archives built from this checkout include the executable, README, user
guides, license, security policy, daemon API guide and OpenAPI contract.

## Package installs

These are local release files. There is no published WinGet catalog entry,
Homebrew tap or apt repository. Choose one method. Verify the downloaded
package, manifest or formula against its exact line in `SHA256SUMS` before
using it. The files are unsigned and macOS builds are not notarized.
Checksums from the same release detect mismatches but cannot prove who
published it. Stop on mismatch or if local security policy blocks the file.

**Debian or Ubuntu.** Set `VERSION` to the downloaded tag. From the
directory containing the matching package, run

```sh
sudo apt install "./lantern_${VERSION}_linux-$(dpkg --print-architecture).deb"
```

The package owns `/usr/bin/lantern` and a license file. It installs no
service. Keep a verified copy of the previous package before updating.

**Windows.** Where local manifests are permitted, download
`shx-dow.Lantern-amd64.yaml` for x64 or `shx-dow.Lantern-arm64.yaml` for
ARM64. Use the matching filename in the following PowerShell commands.

```powershell
winget install --manifest .\shx-dow.Lantern-amd64.yaml
```

If local manifests are disabled,
use a verified archive if your policy allows it.

**macOS.** Download and review `lantern-go.rb`. If you maintain a
[Homebrew tap](https://docs.brew.sh/How-to-Create-and-Maintain-a-Tap),
place it in that tap's `Formula` directory. With the tap available,
replace `owner/tools` with its name and run

```sh
brew install owner/tools/lantern-go
```

The formula targets Apple silicon and Intel. Until a tap is available,
the archive is the direct download option.

## First run

For an archive install, add the extracted directory to PATH. Check that
`lantern version` reports the expected build on each device, then follow the
[quickstart](quickstart.md).

## Upgrade or remove Lantern

Before upgrading, finish transfers and record the existing service flags,
configuration path and data directory. Keep a private backup of the state
directory while the daemon is stopped. Anyone with its key can act as this
device. Never run two copies of the same identity.

For a package upgrade repeat the apt command with the new file, use
`winget upgrade --manifest .\shx-dow.Lantern-amd64.yaml` with the new manifest,
or update your tap and run `brew upgrade owner/tools/lantern-go`.
For an archive, verify it and unpack in a fresh directory. Run the new
binary's `version` command. If its path changed, run `service install` from
the new executable with all the previous flags, including custom paths.
Changing PATH or repointing a symlink alone does not update a registration.
On Windows keep the executable named `lantern.exe` and sign out and back
in before removing the old copy.

If you replaced the executable at the same path or only edited the config,
[restart the daemon](configuration.md#apply-name-and-folder-changes) even if
you already ran `service install`. Check `lantern service status`, then
`lantern status`, `lantern ls` and a small read from an existing paired device.
Check the peer ID matches the original before retiring the previous binary.

To remove Lantern, run `lantern service uninstall` before deleting the
executable. Stop any foreground process you started. On Windows, sign out
and back in to end the current startup process. Confirm `lantern service
status` reports no registration (a nonzero exit is expected). Remove the
unpacked program and its PATH entry, or use the matching package command.

| Method | Remove |
| --- | --- |
| Debian package | `sudo apt remove lantern-go` |
| WinGet | `winget uninstall --id shx-dow.Lantern --exact` |
| Homebrew | `brew uninstall owner/tools/lantern-go` |

For rollback follow the [state recovery steps](../SECURITY.md#upgrade-and-rollback)
before starting the old build. On Debian install the verified older file
with `sudo apt install --allow-downgrades ./OLD.deb`. Otherwise remove the
new package and use the verified old archive, then recheck service paths.

Configuration, identity, pairings,
logs and shared files are separate. Keep the state for a later reinstall.

[Back to Lantern](../README.md)
