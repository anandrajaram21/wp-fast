# Single entry point for humans and agents. Run `just` to list recipes.

set shell := ["bash", "-euo", "pipefail", "-c"]

version := `git describe --tags --always --dirty 2>/dev/null || echo dev`

default:
    @just --list

# Build the wpf binary into ./bin
build:
    go build -trimpath -ldflags "-s -w -X main.version={{version}}" -o bin/wpf ./cmd/wpf

# Run wpf with arguments, e.g. `just run version`
run *args: build
    ./bin/wpf {{args}}

# Run unit tests
test *args:
    gotestsum --format pkgname -- -race=false ./... {{args}}

# Lint with golangci-lint
lint:
    golangci-lint run ./...

# Format Go and Nix sources
fmt:
    gofmt -w .
    goimports -w .
    nixfmt flake.nix

# Everything an agent should run before committing
check: fmt lint test build
