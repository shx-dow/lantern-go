#!/usr/bin/env bash
# Run at the repository root after building the six release archives.
set -euo pipefail
tag=${1:?supply a release tag}
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$ ]] || exit 2
version=${tag#v}
base="https://github.com/shx-dow/lantern-go/releases/download/$tag"
cd dist

# Debian sorts ~ before the final version. Package only the executable
# and license, with no scripts or service registration.
deb_version=${version/-/\~}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for arch in amd64 arm64; do
  root="$tmp/$arch"
  mkdir -p "$root/DEBIAN" "$root/usr/bin" "$root/usr/share/doc/lantern-go"
  tar -xzf "lantern_${tag}_linux-$arch.tar.gz" -C "$tmp" "linux-$arch/lantern" "linux-$arch/LICENSE"
  install -m755 "$tmp/linux-$arch/lantern" "$root/usr/bin/lantern"
  install -m644 "$tmp/linux-$arch/LICENSE" "$root/usr/share/doc/lantern-go/copyright"
  cat > "$root/DEBIAN/control" <<EOF
Package: lantern-go
Version: $deb_version
Architecture: $arch
Maintainer: Lantern maintainers <shx-dow@users.noreply.github.com>
Homepage: https://github.com/shx-dow/lantern-go
Description: Peer-to-peer file transfer CLI and daemon
EOF
  deb="lantern_${tag}_linux-$arch.deb"
  dpkg-deb --root-owner-group -Zgzip --build "$root" "$deb"
  dpkg-deb -x "$deb" "$tmp/check-$arch"
  cmp "$tmp/linux-$arch/lantern" "$tmp/check-$arch/usr/bin/lantern"
done

digest() {
  sha256sum "lantern_${tag}_$1" | cut -d' ' -f1
}

arm_hash=$(digest darwin-arm64.tar.gz)
intel_hash=$(digest darwin-amd64.tar.gz)
cat > lantern-go.rb <<EOF
class LanternGo < Formula
  desc "Peer-to-peer file transfer CLI and daemon"
  homepage "https://github.com/shx-dow/lantern-go"
  version "$version"
  license "MIT"

  on_arm do
    url "$base/lantern_${tag}_darwin-arm64.tar.gz"
    sha256 "$arm_hash"
  end
  on_intel do
    url "$base/lantern_${tag}_darwin-amd64.tar.gz"
    sha256 "$intel_hash"
  end

  depends_on :macos

  def install
    bin.install "lantern"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/lantern version")
  end
end
EOF

for arch in amd64 arm64; do
  hash=$(digest "windows-$arch.zip")
  cat > "shx-dow.Lantern-$arch.yaml" <<EOF
# yaml-language-server: \$schema=https://aka.ms/winget-manifest.singleton.1.9.0.schema.json
PackageIdentifier: shx-dow.Lantern
PackageVersion: "$version"
PackageLocale: en-US
Publisher: shx-dow
PackageName: Lantern
License: MIT
ShortDescription: Peer-to-peer file transfer CLI and daemon
InstallerType: zip
NestedInstallerType: portable
Installers:
  - Architecture: ${arch/amd64/x64}
    InstallerUrl: $base/lantern_${tag}_windows-$arch.zip
    InstallerSha256: ${hash^^}
    NestedInstallerFiles:
      - RelativeFilePath: windows-$arch\lantern.exe
        PortableCommandAlias: lantern
ManifestType: singleton
ManifestVersion: 1.9.0
EOF
done
