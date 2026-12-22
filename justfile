set shell := ["bash", "-euo", "pipefail", "-c"]

export CGO_ENABLED := "0"

build_flags := "-trimpath -ldflags='-s -w'"
schema := "config.schema.json"
version := `jq -er .version package.json`

# List the recipes.
default:
    @just --list --unsorted

# Build the release binary into ./bin/.
build:
    go build {{build_flags}} -o bin/ds-mcp .

# Install into $GOBIN.
install:
    go install {{build_flags}} .

# Format every Go source in place.
fmt:
    golangci-lint fmt

vet:
    go vet ./...

lint:
    golangci-lint run

test:
    go test ./...

# Run the engine tests that start containers.
test-integration:
    go test -tags integration ./internal/...

# Run the black-box suite on a build of this tree; needs docker. PATTERN selects engines, as in ^TestMySQL$.
test-blackbox pattern=".": build
    DS_MCP_BLACKBOX_BINARY="$PWD/bin/ds-mcp" go test -tags blackbox -count=1 -run '{{pattern}}' ./test/blackbox

# Hold a build of this tree to its memory, start time and syscall budget; linux/amd64 only.
test-perf: build
    DS_MCP_PERF_BINARY="$PWD/bin/ds-mcp" go test -tags perf -count=1 -v ./test/perf

# Report what each direct dependency adds to the binary and its memory.
dependency-report:
    go run ./test/perf/dependencies

# Test the npm and Composer launchers.
test-launchers:
    node --test scripts/download.test.mjs
    php packaging/composer/tests/BinaryTest.php

# Install the npm and Composer packages on Alpine from ./dist/; needs docker and `just dist`.
test-install:
    packaging/test/install.sh dist

# Lint the workflows and the packaging scripts.
lint-packaging:
    actionlint
    shellcheck packaging/*.sh packaging/*/*.sh .githooks/pre-commit

# Run the merge gate that CI runs.
check: vet lint lint-packaging test test-launchers check-schema check-versions

# Regenerate config.schema.json from the config types.
sync-schema: build
    bin/ds-mcp gen-schema -o {{schema}}

# Fail when config.schema.json does not match the config types.
check-schema: build
    #!/usr/bin/env bash
    set -euo pipefail
    fresh="$(mktemp)"
    trap 'rm -f "$fresh"' EXIT
    bin/ds-mcp gen-schema -o "$fresh"
    diff -u {{schema}} "$fresh" || { echo "{{schema}} is stale: run just sync-schema" >&2; exit 1; }

# Copy the version in package.json, the only source, into server.json.
sync-versions:
    #!/usr/bin/env bash
    set -euo pipefail
    stamped="$(jq --slurpfile package package.json '$package[0].version as $v | .version = $v | .packages[].version = $v' server.json)"
    printf '%s\n' "$stamped" > server.json

# Fail when server.json or the binary reports another version than package.json.
check-versions: build
    #!/usr/bin/env bash
    set -euo pipefail
    jq -e --arg v '{{version}}' 'all(.version, .packages[].version; . == $v)' server.json > /dev/null \
        || { echo "server.json is not at {{version}}: run just sync-versions" >&2; exit 1; }
    reported="$(bin/ds-mcp --version)"
    [ "$reported" = "ds-mcp {{version}}" ] || { echo "the binary reports '$reported', not {{version}}" >&2; exit 1; }

# Fail when TAG is not the tag of the version in package.json.
check-tag tag:
    @[ '{{tag}}' = 'v{{version}}' ] || { echo "tag {{tag}} does not match package.json version {{version}}" >&2; exit 1; }

# Enable the pre-commit gate.
install-hooks:
    git config core.hooksPath .githooks

# Cross-compile every release platform into ./dist/ as the assets, checksums and Homebrew formula.
dist:
    #!/usr/bin/env bash
    set -euo pipefail
    stage="$(mktemp -d)"
    trap 'rm -rf "$stage"' EXIT
    platforms="$(jq -er '.releasePlatforms[]' package.json)"
    for platform in $platforms; do
        mkdir "$stage/$platform"
        GOOS="${platform%_*}" GOARCH="${platform#*_}" go build {{build_flags}} -o "$stage/$platform/" .
        case "$platform" in linux_*)
            headers="$(readelf -lW "$stage/$platform/ds-mcp")"
            if grep -q INTERP <<< "$headers"; then
                echo "the $platform binary is dynamically linked" >&2
                exit 1
            fi
        esac
    done
    rm -rf dist
    mkdir dist
    packaging/pack.sh "$stage" dist
    cat dist/checksums.txt

# Build the .mcpb of this machine into ./dist/; install it in Claude Desktop from file.
bundle: build
    #!/usr/bin/env bash
    set -euo pipefail
    platform="$(go env GOOS)_$(go env GOARCH)"
    packaging/mcpb/pack.sh bin/ds-mcp "$platform" "dist/ds-mcp_v{{version}}_${platform}.mcpb"

clean:
    rm -rf bin/ds-mcp dist

nix-build:
    nix build .#default --print-build-logs

nix-check:
    nix flake check --print-build-logs

# Recompute vendorHash in nix/package.nix after a change to go.mod or go.sum.
sync-vendor-hash:
    #!/usr/bin/env bash
    set -euo pipefail
    log="$(mktemp)"
    trap 'rm -f "$log"' EXIT
    if nix build --impure --no-link --accept-flake-config --expr '
        (builtins.getFlake "git+file://{{justfile_directory()}}").packages.${builtins.currentSystem}.default.goModules.overrideAttrs {
          outputHash = "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=";
        }' 2> "$log"; then
        echo "nix accepted a placeholder vendorHash" >&2
        exit 1
    fi
    hash="$(sed -n 's/^ *got: *\(sha256-.*\)$/\1/p' "$log")"
    [ -n "$hash" ] || { cat "$log" >&2; exit 1; }
    sed -i "s|vendorHash = \".*\";|vendorHash = \"$hash\";|" nix/package.nix
    echo "vendorHash = $hash"

_next-version bump:
    @jq -er '.version | split(".") | map(tonumber) | {major: [.[0] + 1, 0, 0], minor: [.[0], .[1] + 1, 0], patch: [.[0], .[1], .[2] + 1]}["{{bump}}"] | join(".")' package.json

# Print the version each release recipe would tag.
release-preview:
    @echo "Current version: {{version}}"
    @echo "  release-major: v$(just _next-version major)"
    @echo "  release-minor: v$(just _next-version minor)"
    @echo "  release-patch: v$(just _next-version patch)"

_release-checks:
    #!/usr/bin/env bash
    set -euo pipefail
    branch="$(git rev-parse --abbrev-ref HEAD)"
    default="$(git symbolic-ref --quiet --short refs/remotes/origin/HEAD || echo origin/master)"
    default="${default#origin/}"
    if [ "$branch" != "$default" ]; then
        echo "not on default branch '$default' (currently '$branch')" >&2
        exit 1
    fi
    if [ -n "$(git status --porcelain)" ]; then
        echo "the working tree has uncommitted changes:" >&2
        git status --short >&2
        exit 1
    fi
    just check

_release bump: _release-checks
    #!/usr/bin/env bash
    set -euo pipefail
    new="$(just _next-version '{{bump}}')"
    sed -i "0,/\"version\": \"[^\"]*\"/s//\"version\": \"${new}\"/" package.json
    just sync-versions check-versions
    git add package.json server.json
    git commit -m "chore: bump to v${new}"
    git tag -a "v${new}" -m "v${new}"
    git push --atomic origin HEAD "v${new}"
    echo "Tagged v${new}. Watch the release build with: gh run watch"

release-patch: (_release "patch")
release-minor: (_release "minor")
release-major: (_release "major")
