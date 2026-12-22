#!/bin/sh
set -eux
cd /tmp
tarball="./$(npm pack --silent /package)"
native="$(npm root --global)/@stubbedev/ds-mcp/bin/ds-mcp-native"

npm install --global "$tarball"
test -x "$native"
test "$(ds-mcp --version)" = "ds-mcp $VERSION"

npm uninstall --global @stubbedev/ds-mcp
export XDG_CACHE_HOME=/tmp/empty-cache
npm install --global --ignore-scripts "$tarball"
test ! -e "$native"
test "$(ds-mcp --version)" = "ds-mcp $VERSION"
