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
There is no installer, package-manager entry, SDK, or
UI artifact. A release publishes six archives and one checksum file.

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

`SHA256SUMS` carries one line per archive. Download it beside the archive you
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

## First run

The binaries are unsigned. Verify the source and checksum before running
one. If the checksum differs, stop. Only proceed past an operating system
warning if you trust the download.

On macOS, run these commands after unpacking if the app is blocked.

```sh
# from the directory containing the archive
cd darwin-arm64
xattr -d com.apple.quarantine ./lantern
./lantern version
```

Use `darwin-amd64` on Intel. If macOS still refuses, open System Settings,
Privacy & Security, and allow `lantern` there.

On Windows, you can unblock a verified binary in PowerShell.

```powershell
Unblock-File .\windows-amd64\lantern.exe
.\windows-amd64\lantern.exe version
```

If Windows displays SmartScreen, review the publisher warning before
deciding whether to proceed. Linux needs no unblocking step.

Add the extracted directory to PATH on each device, then follow the
[quickstart](quickstart.md).

## Upgrade or remove Lantern

Before upgrading, finish transfers and record the existing service flags,
configuration path and data directory. Keep a private backup of the state
directory while the daemon is stopped. Anyone with its key can act as this
device. Never run two copies of the same identity.

Verify the new archive and unpack it in a fresh directory. Run the new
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
unpacked program and its PATH entry. Configuration, identity, pairings,
logs and shared files are separate. Keep the state for a later reinstall.

[Back to Lantern](../README.md)
