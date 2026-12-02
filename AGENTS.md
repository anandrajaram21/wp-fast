# AGENTS.md

Guidance for AI coding agents (and humans) working in this repo. `CLAUDE.md` is a symlink to this file.

## What this is

`wp-fast` (binary: `wpf`) is a CLI that does what LocalWP does, without a GUI: it creates, runs, clones, and manages local WordPress sites. It also ships an MCP server (`wpf mcp`) so agents can work with sites, databases, and WP admin functions directly.

Goals, in priority order:
1. **Agent-friendly.** Every command must be usable without a human present (see "CLI contract" below).
2. **Fast.** Cold start under 10ms, and site start under 1s once binaries are cached.
3. **Single static binary.** No runtime dependencies besides what `wpf` downloads and manages itself.

## Environment

- Toolchain comes from Nix: `nix develop`, or `direnv allow` once and let `.envrc` load it.
- Do not install tools globally. If a tool is missing, add it to `flake.nix`.
- `CGO_ENABLED=0`. Keep the build pure Go. Pick pure-Go libraries (for example `modernc.org/sqlite`, `github.com/go-sql-driver/mysql`).

## Commands

Use `just`; don't invent ad-hoc commands.

| Task | Command |
| --- | --- |
| List recipes | `just` |
| Build | `just build` (writes `bin/wpf`) |
| Run | `just run <args>` |
| Test | `just test` |
| Lint | `just lint` |
| Format | `just fmt` |
| Pre-commit gate | `just check` |

Run `just check` before every commit. Do not commit if it fails.

## Layout (target)

```
cmd/wpf/            entry point only; wires cobra commands
internal/cli/       cobra commands, flag parsing, output rendering
internal/site/      site model, registry, lifecycle (create/start/stop/delete/clone)
internal/runtime/   downloads + supervises PHP-FPM, MariaDB/MySQL, Caddy, Mailpit
internal/wp/        WordPress operations (core install, options, users, plugins, search-replace)
internal/db/        database access, dumps/imports, serialized-safe search-replace
internal/mcp/       MCP server: tools/resources that call the same services as the CLI
internal/output/    JSON / table / plain renderers, shared error codes
```

Rule: CLI commands and MCP tools are both thin adapters over the same service packages. Never put business logic in `internal/cli` or `internal/mcp`.

## CLI contract (non-negotiable)

- `--json` on every command produces stable, documented JSON on stdout. Logs and progress go to stderr only.
- Non-interactive by default when stdin is not a TTY. Prompts must have a flag equivalent (`--yes`, `--force`).
- Exit codes are meaningful and documented (0 ok, 1 generic, 2 usage, plus specific codes for not-found, conflict, and so on).
- Errors in JSON mode are `{"error": {"code": "...", "message": "...", "hint": "..."}}`.
- Commands are idempotent where possible (`start` on a running site is a no-op that returns success).
- Use `--dry-run` for anything destructive.

## Conventions

- Conventional Commits (`feat:`, `fix:`, `refactor:`, `docs:`, `test:`, `chore:`). One logical change per commit.
- Table-driven tests next to the code. Integration tests that start real services use the `integration` build tag.
- Wrap errors with context: `fmt.Errorf("start php-fpm for %s: %w", site, err)`.
- No global state; pass dependencies explicitly.
- Never print secrets (DB passwords, auth salts) unless the user explicitly asks for them (`--show-secrets`).
