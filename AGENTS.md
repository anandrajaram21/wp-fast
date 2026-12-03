# AGENTS.md

Guidance for AI coding agents (and humans) working in this repo. `CLAUDE.md` is a symlink to this file. User-facing documentation lives in [README.md](README.md) and [`docs/`](docs/).

## What this is

`wpf` is a CLI that creates, runs, clones, imports/exports and manages local WordPress sites using native binaries (static PHP builds, official MySQL/MariaDB builds, Mailpit, WP-CLI). There are no containers and no PHP-in-WASM. It ships an MCP server (`wpf mcp`) that exposes the same operations to agents.

Goals, in priority order:
1. **Agent-friendly.** Every command must be usable without a human present (see "CLI contract").
2. **Fast.** CLI cold start under 10ms, site start under 1s, site create around 1s once runtimes are cached.
3. **Single static binary.** `CGO_ENABLED=0`; no runtime dependencies besides what wpf downloads itself.

## Environment

- Toolchain comes from Nix: `nix develop`, or `direnv allow` once.
- Do not install tools globally. If a tool is missing, add it to `flake.nix`.
- Keep the build pure Go. Pick pure-Go libraries.
- After changing `go.mod`, update `vendorHash` in `flake.nix`: set it to `pkgs.lib.fakeHash`, run `nix build`, and copy the `got:` hash.

## Commands

| Task | Command |
| --- | --- |
| List recipes | `just` |
| Build | `just build` (writes `bin/wpf`) |
| Run | `just run <args>` |
| Unit tests | `just test` |
| Race-detector tests | `just test-race` |
| End-to-end test (real PHP/MySQL/HTTPS on ports 18080/18443) | `just test-integration` |
| Lint | `just lint` |
| Format | `just fmt` |
| Pre-commit gate | `just check` |

Run `just check` before every commit; do not commit if it fails. Run `just test-integration` when touching `app`, `daemon`, `services`, `router`, `fcgi`, `runtime` or `wp`.

To try the CLI without touching your real setup, use an isolated home and hosts file: `WPF_HOME=/tmp/wpfh WPF_HOSTS_FILE=/tmp/wpfh/hosts ./bin/wpf create demo` (create the hosts file first, and move the ports off 80/443 with `wpf config set`). Without `WPF_HOSTS_FILE`, a machine where `wpf setup` ran lets the privileged helper replace the real `/etc/hosts` block. The `app`, `cli` and `mcp` tests set it in `TestMain`; do the same in any new test package that creates or deletes sites. Reach it with `curl --resolve demo.local:443:127.0.0.1 --cacert /tmp/wpfh/ca/rootCA.pem https://demo.local/`. Never run `wpf setup` in automated contexts: it modifies the system keychain, `/etc/hosts` and sudoers.

## Architecture

```
cmd/wpf/              entry point; dispatches to internal/helper when invoked as wpf-helper
internal/cli/         cobra commands: parse flags → call app → render (human or JSON)
internal/mcp/         MCP server: tools/resources → call app → structured results
internal/app/         service layer: every user-facing operation (create, clone, set, db, mail, setup, …)
internal/daemon/      wpfd: router + process supervisor + JSON API on ~/.wpf/run/wpfd.sock; Client
internal/router/      HTTP/HTTPS front door, static files, WordPress rewrites, FastCGI to PHP-FPM
internal/fcgi/        FastCGI client
internal/supervisor/  child process lifecycle: readiness, restart with backoff, stale cleanup
internal/services/    generated php.ini / php-fpm.conf / my.cnf, process specs, DB templates
internal/runtime/     download/extract/locate PHP, MySQL, MariaDB, Mailpit, WP-CLI, WordPress core
internal/wp/          wp-config.php, the wpf mu-plugin, WP-CLI runner, login tokens
internal/db/          SQL over the site's unix socket
internal/certs/       local CA, on-the-fly leaf certs, OS trust store commands
internal/hosts/       managed block in /etc/hosts
internal/helper/      root-owned helper (only rewrites the hosts block); install commands
internal/privileged/  sudo policy (non-interactive by default)
internal/site/        wpf.json manifest, ~/.wpf/sites.json registry, site lookup
internal/config/      ~/.wpf/config.json
internal/paths/       every location under ~/.wpf
internal/errs/        structured errors with stable codes → exit codes
internal/output/      goroutine-safe Printer, JSON output, ANSI-aware tables and TTY styling
```

Rules:
- `cli` and `mcp` are thin adapters over `app`. Never put business logic in them.
- The daemon never downloads anything (`runtime.Manager.Offline`). `app` installs runtimes before asking the daemon to start a site.
- Unix socket paths must stay short (macOS limit is 104 bytes), which is why sockets live in `~/.wpf/run/<8-char id>/`.
- Generated config files are rewritten on every start. User overrides go in the site's `conf/` directory.

## CLI contract (non-negotiable)

- `--json` on every command produces one JSON document on stdout. Logs and progress go to stderr only.
- Errors are `{"error": {"code", "message", "hint"}}` built with `internal/errs`. Codes and exit codes are a public contract: do not rename them, only add.
- Never prompt when stdin is not a TTY. Every prompt needs a flag equivalent (`--yes`).
- Commands are idempotent where possible (`start` on a running site succeeds).
- Commands that need a running site start it (`ensureRunning`).
- Never print secrets other than the documented local DB credentials (root/root).
- When adding a command, add the matching MCP tool if it is useful to agents, update the skill in `internal/app/assets/SKILL.md` (then `just sync-skill` to copy it into the Claude Code plugin under `plugin/`), and update [`docs/commands.md`](docs/commands.md) / [`docs/agents.md`](docs/agents.md).

## Conventions

- Conventional Commits (`feat:`, `fix:`, `refactor:`, `docs:`, `test:`, `chore:`). One logical change per commit.
- Table-driven tests next to the code. Tests that start real services use the `integration` build tag.
- Wrap errors with context, and prefer `errs.Wrap(err, code, ...)` plus a `WithHint` that tells the user what to do next.
- No global mutable state; pass dependencies explicitly.
- Unix sockets in tests: use `os.MkdirTemp("/tmp", ...)`, because `t.TempDir()` paths are too long on macOS.
