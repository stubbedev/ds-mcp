#!/bin/sh
set -eux
mkdir /tmp/app
cd /tmp/app
composer init --quiet --no-interaction --name=test/app
composer config repositories.packagist.org false
composer config repositories.package "{\"type\":\"path\",\"url\":\"/package\",\"options\":{\"symlink\":false,\"versions\":{\"stubbedev/ds-mcp\":\"$VERSION\"}}}"
composer config allow-plugins.stubbedev/ds-mcp true
composer require --no-interaction "stubbedev/ds-mcp:$VERSION"
test -x vendor/stubbedev/ds-mcp/bin/ds-mcp-native
test "$(vendor/bin/ds-mcp --version)" = "ds-mcp $VERSION"
