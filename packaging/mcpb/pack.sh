#!/usr/bin/env bash
# Pack one .mcpb bundle (MCP Bundle — https://github.com/modelcontextprotocol/mcpb):
# a zip holding manifest.json plus the prebuilt binary for one platform.
#
# Usage: packaging/mcpb/pack.sh <binary> <os_arch, as in linux_amd64> <out.mcpb>
set -euo pipefail

bin="${1:?binary path}"
platform="${2:?platform: os_arch}"
out="${3:?output .mcpb path}"
root="$(cd "$(dirname "$0")/../.." && pwd)"

version="$(jq -er .version "$root/package.json")"
name="${bin##*/}"
node_platform="${platform%_*}"
[ "$node_platform" = windows ] && node_platform=win32

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

sed -e "s/__VERSION__/${version}/" \
  -e "s/__BIN__/${name}/g" \
  -e "s/__PLATFORM__/${node_platform}/" \
  "$root/packaging/mcpb/manifest.template.json" > "$tmp/manifest.json"
cp "$bin" "$tmp/$name"
chmod +x "$tmp/$name"
cp "$root/packaging/mcpb/icon.png" "$tmp/icon.png"

(cd "$tmp" && zip -q -X bundle.mcpb manifest.json icon.png "$name")
mkdir -p "$(dirname "$out")"
mv "$tmp/bundle.mcpb" "$out"
