#!/usr/bin/env bash
# Install the npm and Composer packages on Alpine from a local copy of a release.
# Usage: packaging/test/install.sh <dir made by packaging/pack.sh>
set -euo pipefail

dist="$(cd "${1:?dist dir}" && pwd)"
root="$(cd "$(dirname "$0")/../.." && pwd)"
version="$(jq -er .version "$root/package.json")"
composer_image=composer:2
origin=http://127.0.0.1:8080

tmp="$(mktemp -d)"
server=
cleanup() {
  [ -z "$server" ] || docker rm -f "$server" > /dev/null
  rm -rf "$tmp"
}
trap cleanup EXIT

package="$tmp/package"
mkdir -p "$package/bin"
cp -R "$root"/{composer.json,config.schema.json,README.md,packaging,scripts} "$package/"
cp "$root/bin/cli.mjs" "$package/bin/"
jq --arg url "$origin" '.repository.url = $url' "$root/package.json" > "$package/package.json"

server="$(docker run -d --memory 256m \
  -v "$dist:/srv/releases/download/v$version:ro" \
  "$composer_image" php -S "${origin#http://}" -t /srv)"
docker exec "$server" curl -fsS --retry 20 --retry-delay 1 --retry-connrefused -o /dev/null \
  "$origin/releases/download/v$version/checksums.txt"

in_client() {
  docker run --rm --memory 1g --network "container:$server" \
    -v "$package:/package:ro" -e "VERSION=$version" "$@"
}

in_client node:lts-alpine sh /package/packaging/test/npm.sh
in_client "$composer_image" sh /package/packaging/test/composer.sh
