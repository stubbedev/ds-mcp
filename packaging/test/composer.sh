#!/bin/sh
set -eux
mkdir /tmp/app
cd /tmp/app
composer init --quiet --no-interaction --name=test/app
composer config repositories.packagist.org false
composer config repositories.package "{\"type\":\"path\",\"url\":\"/package\",\"options\":{\"symlink\":false,\"versions\":{\"stubbedev/ds-mcp\":\"$VERSION\"}}}"
composer require --no-interaction "stubbedev/ds-mcp:$VERSION"
chmod -R a-w vendor
test "$(vendor/bin/ds-mcp --version)" = "ds-mcp $VERSION"
