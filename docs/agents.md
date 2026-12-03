[← README](../README.md)

# For AI Agents

`wpf` is designed from the ground up so coding agents (Claude Code, Codex, Cursor, OpenCode, custom harnesses) can create, inspect, test, and debug local WordPress sites autonomously without ever hanging on a prompt or parsing human text.

**Contents:** [CLI contract](#cli-contract) · [Exit codes](#exit-codes) · [Self-discovery (`wpf schema`)](#self-discovery-wpf-schema) · [Per-site agent files](#per-site-agent-files) · [Claude Code plugin & MCP setup](#claude-code-plugin--mcp-setup) · [MCP tools & resources](#mcp-tools--resources)

---

## CLI contract

- **Strict JSON everywhere:** Pass `--json` or set `WPF_JSON=1`. Stdout always contains **exactly one JSON document** — either the result payload or a structured error. Progress and logs always go to stderr.
- **Structured errors:** Every failure serializes as:
  ```json
  {
    "error": {
      "code": "not_found",
      "message": "site \"shop\" not found",
      "hint": "run `wpf list` to see available sites"
    }
  }
  ```
- **Never blocks on prompts:** When stdin is not a TTY (or `WPF_NONINTERACTIVE=1` / `CI=1`), confirmation prompts fail immediately with `usage` and a hint to pass `--yes`, and sudo never prompts interactively.
- **No ANSI noise:** Color styling is automatically disabled whenever stdout/stderr is not a TTY or `NO_COLOR` is set (unless `FORCE_COLOR`/`CLICOLOR_FORCE` is set). `--json` output is never colored.
- **Idempotent & auto-starting:** `wpf start` on a running site succeeds; `wpf stop` on a stopped site succeeds; commands that need a running site (`wp`, `eval`, `db *`, `login`) start it automatically.
- **Read-only SQL by default:** `wpf db query` runs inside a `READ ONLY` transaction unless `--write` is explicitly passed.
- **Browser-ready auth & mail testing:** `wpf login --json` mints a single-use wp-admin URL (valid 5 minutes), and `wpf mail list --json` / `wpf mail read latest --json` inspect captured password resets, WooCommerce receipts, and form emails.

### Environment variables

| Variable | Effect |
| --- | --- |
| `WPF_JSON=1` | Force `--json` output on all commands (including unknown-command/flag errors) |
| `WPF_NONINTERACTIVE=1` | Disable all interactive prompts and sudo password prompts |
| `WPF_HOME=<dir>` | Isolate all `wpf` state (CA, registry, sockets, runtimes) from `~/.wpf` |
| `WPF_HOSTS_FILE=<file>` | Manage this hosts file instead of `/etc/hosts`, never using the privileged helper (use it together with `WPF_HOME` for sandboxes) |
| `NO_COLOR=1` | Disable ANSI terminal colors |

## Exit codes

Error codes and exit codes are a stable public contract:

| Exit code | Error code | Meaning |
| --- | --- | --- |
| `0` | — | Success |
| `1` | `internal` | Unexpected internal error |
| `2` | `usage` / `invalid_input` | Bad flags, missing arguments, or invalid input |
| `3` | `not_found` | Site, blueprint, message, file, or runtime not found |
| `4` | `conflict` | Name, domain, alias, or directory already in use |
| `5` | `setup_required` | Machine setup incomplete (run `wpf setup` or `wpf doctor`) |
| `6` | `not_running` / `unavailable` | Site or daemon is not running / unreachable |
| `7` | `port_in_use` | Configured HTTP/HTTPS/DB port is bound by another process |
| `8` | `download_failed` | Runtime or WordPress core download failed |
| `9` | `process_failed` | PHP, MySQL/MariaDB, Mailpit, or WP-CLI process failed (hint includes log tail) |
| `10` | `unsupported` | Operation or runtime not supported on this OS/arch |
| `130` | `cancelled` | Operation cancelled (`SIGINT`/`SIGTERM` or user declined prompt) |

## Self-discovery (`wpf schema`)

Agents can introspect the exact installed CLI surface at runtime:

```sh
wpf schema
```

Returns JSON containing `version`, `global_flags`, `env_vars`, `exit_codes`, `error_format`, and every runnable `command` (including flags, aliases, examples, and whether it is interactive or passthrough).

## Per-site agent files

Every new site automatically receives:

- `AGENTS.md` — site-specific overview, URL, PHP/DB versions, and everyday `wpf` commands
- `CLAUDE.md` — imports `AGENTS.md` for Claude Code
- `.mcp.json` — registers `wpf mcp` for MCP-aware tools
- `.agents/skills/wpf/SKILL.md` (symlinked into `.claude/skills/wpf/SKILL.md`) — the embedded `wpf` skill

Refresh or overwrite them on an existing site:

```sh
wpf agent install            # writes missing files (keeps customized ones)
wpf agent install --force    # overwrites existing AGENTS.md, CLAUDE.md, and .mcp.json
wpf agent skill              # prints the embedded SKILL.md (supports --json)
```

Pass `--no-agent-files` to `wpf create` or `wpf init` to skip generating these files.

## Claude Code plugin & MCP setup

**Claude Code plugin** (installs both the `wpf` skill and the MCP server across all projects):

```sh
claude plugin marketplace add anandrajaram21/wp-fast
claude plugin install wpf@wpf
```

**MCP server only:**

```sh
wpf mcp install       # registers `wpf mcp` in Claude Code user scope
wpf mcp config        # prints config snippets for Claude Code, Codex, Cursor, Claude Desktop
```

## MCP tools & resources

`wpf mcp` exposes **34 typed tools** and **2 resources** over stdio. Every tool sets MCP annotations (`readOnlyHint`, `idempotentHint`, `destructiveHint`, `openWorldHint`) accurately, and returns structured JSON errors (`{"code","message","hint"}`) on failure.

### Sites (12 tools)

| Tool | Behavior | Description |
| --- | --- | --- |
| `site_list` | read-only | List all sites with status, URL, PHP, and database |
| `site_info` | read-only | Full details: URLs, paths, versions, DB credentials, log paths |
| `site_create` | mutating · open-world | Create, install, and start a new WordPress site (or from blueprint/SQL; `vip`, `vip_repo`, `vip_mu_plugins` for WordPress VIP) |
| `site_init` | mutating · open-world | Adopt an existing directory as a `wpf` site (accepts the same VIP options) |
| `site_start` | idempotent | Start a site (no-op if running) |
| `site_stop` | idempotent | Stop a site (no-op if stopped) |
| `site_restart` | mutating | Restart PHP-FPM and database |
| `site_set` | mutating · open-world | Change PHP, domain, HTTPS, aliases, database engine, or WordPress VIP mode (`vip`, `vip_repo`, `vip_mu_plugins`) |
| `site_clone` | mutating | Clone files + database under a new name, rewriting URLs |
| `site_export` | mutating | Export files + fresh DB dump + `wpf.json` to `.zip` |
| `site_import` | mutating · open-world | Create a site from a `.zip` or directory (rewrites URLs) |
| `site_delete` | destructive | Stop and delete a site (requires `confirm: true`) |

### WordPress & PHP (3 tools)

| Tool | Behavior | Description |
| --- | --- | --- |
| `wp_cli` | destructive · open-world | Run any WP-CLI command; captures stdout, stderr, and exit code |
| `php_eval` | destructive · open-world | Execute PHP inside the loaded WordPress environment |
| `login_url` | mutating | Mint a one-time wp-admin login URL (valid 5 minutes) |

### Database (7 tools)

| Tool | Behavior | Description |
| --- | --- | --- |
| `db_query` | read-only | Run SQL in a `READ ONLY` transaction (default limit 200 rows) |
| `db_execute` | destructive | Run SQL that may modify data (INSERT/UPDATE/DELETE/DDL) |
| `db_tables` | read-only | List tables with approximate row counts and sizes |
| `db_schema` | read-only | Describe columns of a table |
| `db_export` | mutating | Dump database to `.sql` or `.sql.gz` |
| `db_import` | destructive | Import `.sql` / `.sql.gz` dump and rewrite URLs |
| `search_replace` | destructive | Serialization-safe search/replace across WP tables (`dry_run` supported) |

### Mail, Logs, Blueprints & System (12 tools)

| Tool | Behavior | Description |
| --- | --- | --- |
| `mail_list` | read-only | List captured emails, optionally filtered by site |
| `mail_read` | read-only | Read one email (text + HTML bodies), supports `latest` + `site` |
| `mail_clear` | destructive | Delete mail for a site, or all sites with `confirm: true` |
| `logs` | read-only | Tail `php`, `fpm`, `mysql`, `access`, or `web` logs |
| `doctor` | read-only | Diagnose CA trust, hosts helper, daemon, and all sites |
| `blueprint_list` | read-only | List saved site blueprints |
| `blueprint_save` | mutating | Save a site as a blueprint |
| `blueprint_delete` | destructive | Delete a saved blueprint (requires `confirm: true`) |
| `runtime_list` | read-only | List installed and downloadable runtime versions |
| `config_get` | read-only | Read global `~/.wpf/config.json` settings |
| `config_set` | mutating | Update a global setting (restarts daemon on port changes) |
| `daemon_status` | read-only | Inspect background daemon status, ports, and active sites |

### Resources

| URI | Description |
| --- | --- |
| `wpf://sites` | JSON list of all sites with status and URL |
| `wpf://sites/{site}` | Full `site_info` JSON for one site |
