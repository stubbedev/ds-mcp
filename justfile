set shell := ["bash", "-euo", "pipefail", "-c"]

export CGO_ENABLED := "0"

# List the recipes.
default:
    @just --list --unsorted

# Build the release binary into ./bin/.
build:
    go build -trimpath -ldflags='-s -w' -o bin/ds-mcp .

# Install into $GOBIN.
install:
    go install -trimpath -ldflags='-s -w' .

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
test-parity pattern=".": build
    DS_MCP_PARITY_BINARY="$PWD/bin/ds-mcp" go test -tags parity -count=1 -run '{{pattern}}' ./test/parity

# Run the merge gate that CI runs.
check: vet lint test build

# Enable the pre-commit gate.
install-hooks:
    git config core.hooksPath .githooks

nix-build:
    nix build .#default --print-build-logs

nix-check:
    nix flake check --print-build-logs
