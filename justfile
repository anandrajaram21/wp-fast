# Single entry point for humans and agents. Run `just` to list recipes.

set shell := ["bash", "-euo", "pipefail", "-c"]

version := `git describe --tags --always --dirty 2>/dev/null || echo dev`

default:
    @just --list

# Build the wpf binary into ./bin
build:
    go build -trimpath -ldflags "-s -w -X github.com/anandrajaram21/wp-fast/internal/buildinfo.Version={{version}}" -o bin/wpf ./cmd/wpf

# Run wpf with arguments, e.g. `just run version`
run *args: build
    ./bin/wpf {{args}}

# Run unit tests
test *args:
    gotestsum --format pkgname -- ./... {{args}}

# Run unit tests with the Go race detector
test-race *args:
    CGO_ENABLED=1 go test -race ./... {{args}}

# End-to-end test with real PHP/MySQL/HTTPS (downloads runtimes on first run; uses ports 18080/18443)
test-integration:
    go test -tags integration -count=1 -timeout 20m -v ./internal/app/ -run TestSiteLifecycle

# Lint with golangci-lint
lint:
    golangci-lint run ./...

# Format Go and Nix sources
fmt:
    gofmt -w cmd internal
    goimports -w cmd internal
    nixfmt flake.nix

# Everything an agent should run before committing
check: fmt lint test build

# Copy the embedded agent skill into the Claude Code plugin
sync-skill:
    cp internal/app/assets/SKILL.md plugin/skills/wpf/SKILL.md
