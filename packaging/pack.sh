#!/usr/bin/env bash
# Turn <binaries>/<platform>/ds-mcp[.exe] into the release assets.
# Usage: packaging/pack.sh <binaries dir> <empty output dir>
set -euo pipefail

binaries="$(cd "${1:?binaries dir}" && pwd)"
out="$(cd "${2:?output dir}" && pwd)"
root="$(cd "$(dirname "$0")/.." && pwd)"
manifest="$root/package.json"

version="$(jq -er .version "$manifest")"
platforms="$(jq -er '.releasePlatforms[]' "$manifest")"
substitutions=(-e "s/__VERSION__/${version}/g")

for platform in $platforms; do
  asset="ds-mcp_v${version}_${platform}"
  case "$platform" in
    windows_*)
      binary=ds-mcp.exe
      archive="$asset.zip"
      (cd "$binaries/$platform" && zip -q -X "$out/$archive" "$binary")
      ;;
    *)
      binary=ds-mcp
      archive="$asset.tar.gz"
      tar -czf "$out/$archive" --owner=0 --group=0 --numeric-owner -C "$binaries/$platform" "$binary"
      ;;
  esac
  "$root/packaging/mcpb/pack.sh" "$binaries/$platform/$binary" "$platform" "$out/$asset.mcpb"
  sum="$(sha256sum "$out/$archive")"
  substitutions+=(-e "s/__SHA256_${platform}__/${sum%% *}/g")
done

(cd "$out" && sha256sum -- * > checksums.txt)

for template in homebrew/ds-mcp.rb aur/PKGBUILD; do
  rendered="$out/${template##*/}"
  sed "${substitutions[@]}" "$root/packaging/$template" > "$rendered"
  if grep -n '__[A-Za-z0-9_]*__' "$rendered" >&2; then
    echo "packaging/$template has placeholders that no release platform fills" >&2
    exit 1
  fi
done
