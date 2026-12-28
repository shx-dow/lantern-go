# Phase 2.9 distribution rehearsal

On 28 December 2026, merged main `3296fce` had six unsigned archives and
a checksum file. The audit found no package definitions or signing jobs.
The release smoke test also failed on a missing link from configuration to
the systemd lifecycle guide. The workflow now includes that guide.

## Release path

Preserve the archive filenames and release permissions. Generate Debian
packages and package-manager metadata from those exact archives in the
read-only verification job. Verify the same checksums again before upload.
No registry submission, service registration or profile migration runs
as part of packaging. See [installation](installation.md) for user commands.

For an offline packaging rehearsal, put the six archives from one build
in an otherwise empty `dist` directory. At the repository root on Ubuntu
with Bash, GNU coreutils, tar, dpkg and Ruby, substitute the actual tag.

```sh
TAG=v0.1.0-beta.1
bash scripts/package-release.sh "$TAG"
cd dist
ruby -c lantern-go.rb
sha256sum ./*.tar.gz ./*.zip ./*.deb ./lantern-go.rb ./shx-dow.Lantern-*.yaml > SHA256SUMS
sha256sum -c SHA256SUMS
```

For a complete rehearsal use the release workflow's dry run on a commit
on main. Keep the six archive artifacts and the distribution artifact
together. Never mix package metadata from one run with a rebuilt archive.
After a release retry, refresh any downstream manifests and taps if the
archive hashes changed.

## Local evidence

Used synthetic tags with the same product source. No tags, releases or
package feeds were created. Ran the workflow shell steps locally with
Go 1.26.12 on Ubuntu 24.04.5 under WSL2. GitHub-hosted execution and
artifact upload/download remain untested.

| Check | Result and remaining work |
| --- | --- |
| Archives | Cross-built all six targets. Verified Linux amd64 version, commit, date and packaged Markdown links. |
| Debian | Compared both packaged executables byte for byte with the tarballs. In a disposable amd64 dpkg root installed 0.1.0~beta.1, upgraded to 0.1.0, downgraded and removed. The CLI reported each expected version. The binary and license disappeared and a profile sentinel remained. No daemon ran. This tests package replacement, not state rollback. ARM64 needs native testing. |
| WinGet | WinGet 1.30.320 rejected a two-installer singleton. Both separate manifests passed `winget validate --manifest FILE`. Checked each ZIP path and hash. Test install, upgrade, alias resolution and uninstall in clean Windows environments before submitting to a catalog. |
| Homebrew | Ruby 3.2.3 syntax check and both macOS archive hashes and executable paths checked. A maintainer must choose a [tap](https://docs.brew.sh/How-to-Create-and-Maintain-a-Tap). Run install, `brew test`, upgrade and uninstall on Intel and Apple silicon before advertising support. |

## Signing decision before publication

The workflow has no publisher credentials. No signing, notarization or
signature verification was performed. A checksum file served beside the
assets is insufficient to authenticate a publisher. Keep the unsigned
notice until the following work is agreed and verified.

1. Choose the publisher identity, credential custody and protected
   release environment. Keep signing authority away from pull requests
   and rehearsal builds. Decide how Linux users will verify a signed
   checksum list or authenticated package repository.
2. For Windows, sign and timestamp each executable before creating the ZIP.
   Verify the expected publisher and use
   [SignTool](https://learn.microsoft.com/en-us/windows/win32/seccrypto/signtool)
   with `signtool verify /pa /v lantern.exe` on the extracted executable.
3. For macOS, use a Developer ID signing identity on a Mac and follow
   [Apple's notarization process](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution).
   Require acceptance and test Gatekeeper on a clean Mac with the actual
   downloaded artifact. Do not remove quarantine to make a test pass.
4. Regenerate all manifests and checksums from the final distributed
   bytes. Verify the signed build through installation and rollback
   before publishing any package-manager entry.
