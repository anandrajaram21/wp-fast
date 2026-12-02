# wpf

Fast local WordPress sites from the command line. Native PHP and MySQL/MariaDB with automatic, trusted HTTPS, and no containers or VMs. Built so both humans and AI agents can drive it: every command speaks JSON, and there's a built-in MCP server.

```console
$ wpf create shop
✓ shop is ready in 1.2s

Name:       shop
Status:     running
URL:        https://shop.local
Admin:      https://shop.local/wp-admin/
Path:       /Users/you/code/shop
WordPress:  7.1.5
PHP:        8.4.23
Database:   mysql 8.4.13 on 127.0.0.1:10000 (user root, password root, database local)
Mail:       https://mailpit.local
```

## Why it's fast

- **One static Go binary.** `wpf list` returns in under 10 ms.
- **No nginx, no Apache.** A single background daemon serves every site over HTTP/1.1 and HTTP/2 and talks FastCGI straight to each site's PHP-FPM. It also supervises the PHP and database processes.
- **Copy-on-write everything.** WordPress core and a pre-initialized database are cloned with APFS `clonefile`, so a new site needs no DB initialization.
- **Native static PHP builds** (8.1–8.5, with imagick, intl, redis, opcache, and the rest). Official MySQL (8.0, 8.4, 9.7) and MariaDB builds are downloaded once and shared between sites.

Typical timings on an M-series Mac, with runtimes already downloaded:

| | |
| --- | --- |
| `wpf create` (installed, running) | ~1.2 s |
| `wpf start` / `wpf stop` | ~0.4 s / ~0.5 s |
| `wpf clone` (files + DB + URL rewrite) | ~1.1 s |
| Warm page load (front page) | ~25 ms |
| `wpf wp option get blogname` | ~160 ms |

## Install

```sh
# Nix
nix profile install github:anandrajaram21/wp-fast

# Go
go install github.com/anandrajaram21/wp-fast/cmd/wpf@latest

# From source
git clone git@github.com:anandrajaram21/wp-fast.git && cd wp-fast && nix develop -c just build   # → bin/wpf
```

Supported on macOS (Apple Silicon and Intel) and Linux (x86_64 and arm64).

## Quick start

```sh
wpf setup                  # once: trusted HTTPS + hosts access (asks for your password once)
wpf create blog            # ./blog → https://blog.local
cd blog && wpf login --open   # wp-admin, no password
```

### HTTPS that just works

`wpf setup` creates a local certificate authority and trusts it in the system keychain (or the Linux trust store). After that, every site is HTTPS by default with a valid certificate. There's nothing to do per site, and you never need to click through a warning. Certificates are minted on the fly for each domain, including `*.domain` for subdomain multisite. PHP also trusts the CA, so loopback requests from Site Health, cron and the REST API work.

Setup also installs a tiny root-owned helper that may **only** edit wpf's block in `/etc/hosts`. Creating, renaming or deleting sites never asks for a password again.

Sites live at `https://<name>.local`. Change the TLD with `wpf config set tld test`. Captured mail is at `https://mailpit.local`.

Domains are limited to reserved local TLDs: `.local`, `.test`, `.localhost`, `.internal` and `.example`. The CA is name-constrained to the same list, and the privileged helper refuses anything else. So even a leaked CA key or a misbehaving process can't impersonate or redirect real internet domains.

## Sites anywhere

A site is just a directory:

```
shop/
├── wpf.json          # name, domain, PHP, database, https (commit this)
├── app/public/       # WordPress
├── app/sql/          # database exports
├── conf/php/*.ini    # your PHP overrides
├── conf/mysql/my.cnf # your MySQL overrides
├── logs/             # php, fpm, mysql, web access/error
├── .wpf/db/          # database files (git-ignored)
├── AGENTS.md, CLAUDE.md, .mcp.json, .agents/skills/wpf/   # for AI agents
└── .gitignore
```

- `wpf create <name>` makes `./<name>`. `wpf create ~/code/x` puts it anywhere.
- `wpf init` turns the **current directory** into a site. In an empty directory it installs fresh WordPress. In a directory that already has WordPress (at the root or in `app/public`) it keeps your files and points `wp-config.php` at the local database. In a cloned repo that has a `wpf.json` it registers that site.
- Inside a site directory, every command targets that site automatically. Elsewhere, pass the name: `wpf info shop`, or use `--site shop`.

## Commands

| | |
| --- | --- |
| **Sites** | `create`, `init`, `import`, `clone`, `export`, `list`, `info`, `start`, `stop [--all]`, `restart`, `delete`, `set`, `blueprint save/list/delete` |
| **Working with a site** | `open [--admin\|--mail]`, `login`, `wp …`, `eval`, `db query/tables/schema/export/import/search-replace/shell/info`, `mail list/read/clear`, `logs [-f]`, `env`, `shell` |
| **System** | `setup`, `doctor`, `daemon run/start/stop/restart/status/autostart`, `config get/set`, `runtime list/install/remove`, `mcp`, `agent install/skill`, `schema`, `uninstall`, `version` |

Examples:

```sh
wpf create shop --php 8.3 --db mariadb:system --multisite subdirectory
wpf import backup.zip --name restored        # zip/dir with WordPress + .sql; URLs rewritten
wpf clone shop shop-staging                  # files + DB, URLs rewritten
wpf set shop --php 8.5                       # switch PHP (downloads if needed)
wpf set shop --domain shop.test              # rewrites URLs in the database
wpf set shop --db mysql:9.7                  # migrates data to another engine/version
wpf wp plugin install woocommerce --activate
wpf db query "SELECT ID, post_title FROM wp_posts LIMIT 5"
wpf db export backup.sql.gz
wpf eval 'echo home_url();'
wpf mail read latest
wpf logs --service php -f
eval "$(wpf env)"                            # wp, php, mysql on PATH for this site
wpf blueprint save shop starter && wpf create next --blueprint starter
wpf daemon autostart                         # start at login; running sites come back after reboot
```

Database credentials are `root` / `root`, database `local`, on `127.0.0.1:<port>` (see `wpf db info`) or the unix socket. They're deliberately simple for local development. The servers listen on loopback only, but on a machine shared with other users, those users could reach the TCP port too. Every outgoing email is captured by Mailpit and tagged with the site that sent it.

## For AI agents

- **JSON everywhere.** Add `--json` (or set `WPF_JSON=1`). Stdout always holds exactly one JSON document, and progress goes to stderr.
- **Structured errors**: `{"error": {"code": "not_found", "message": "...", "hint": "run `wpf list` to see sites"}}`, plus [documented exit codes](#exit-codes).
- **Self-describing.** `wpf schema` prints every command, flag and exit code as JSON.
- **Never blocks on prompts.** When stdin isn't a terminal, destructive commands require `--yes` and nothing asks for passwords.
- **Idempotent.** Starting a running site succeeds, and commands that need a running site start it.
- **One-time login links.** `wpf login --json` returns a URL valid for 5 minutes. Hand it to a browser tool and you're in wp-admin.
- **Mail verification.** `wpf mail list --json` and `wpf mail read latest --json` cover password resets, WooCommerce orders and forms.
- **Read-only SQL by default.** `wpf db query` runs inside a READ ONLY transaction unless you pass `--write`.
- **Per-site agent files.** Every new site gets `AGENTS.md`, a `CLAUDE.md` that imports it, a `wpf` skill (`.agents/skills/wpf/SKILL.md`, linked into `.claude/skills/`) and a `.mcp.json`. Refresh them with `wpf agent install`.

### MCP server and Claude Code plugin

```sh
# Claude Code plugin: the wpf skill + MCP server in every project
claude plugin marketplace add anandrajaram21/wp-fast
claude plugin install wpf@wpf

# or just the MCP server
claude mcp add --scope user wpf -- wpf mcp     # or: wpf mcp install
wpf mcp config                                 # snippets for Codex, Cursor, Claude Desktop, …
```

Tools: `site_list`, `site_info`, `site_create`, `site_start`, `site_stop`, `site_restart`, `site_delete`, `site_clone`, `site_export`, `site_import`, `site_set`, `wp_cli`, `php_eval`, `db_query` (read-only), `db_execute`, `db_tables`, `db_schema`, `db_export`, `db_import`, `search_replace`, `login_url`, `mail_list`, `mail_read`, `mail_clear`, `logs`, `doctor`, `blueprint_list`, `blueprint_save`. Resources: `wpf://sites` and `wpf://sites/{site}`.

### Exit codes

| Code | Meaning |
| --- | --- |
| 0 | success |
| 1 | internal error |
| 2 | usage / invalid input |
| 3 | not found |
| 4 | conflict (name, domain or directory already used) |
| 5 | setup required (`wpf setup`) |
| 6 | not running / unavailable |
| 7 | port in use |
| 8 | download failed |
| 9 | a PHP/database process failed (the error hint includes its log tail) |
| 10 | unsupported on this platform |

## Configuration

`~/.wpf/config.json` (`wpf config get`, `wpf config set <key> <value>`):

| Key | Default | |
| --- | --- | --- |
| `tld` | `local` | domain suffix for new sites (`local`, `test`, `localhost`, `internal` or `example`) |
| `http_port`, `https_port` | `80`, `443` | router ports (non-default ports appear in URLs) |
| `allow_lan` | `false` | serve other devices on your network (otherwise loopback only) |
| `default_php` | `8.4` | |
| `default_database` | `mysql:8.4` | `mysql:8.0\|8.4\|9.7`, `mariadb:<version>`, `<engine>:system` |
| `default_https` | `true` | |
| `admin_user`, `admin_password`, `admin_email` | `admin`, `password`, `admin@example.com` | |
| `mail_smtp_port`, `mail_http_port` | `1025`, `8025` | |

Set `WPF_HOME` to keep all state somewhere other than `~/.wpf`.

## Troubleshooting

- `wpf doctor` checks HTTPS trust, the hosts helper, ports, the daemon and every site, and prints the fix for each problem.
- **Port 80/443 in use?** Another local web server is running. Stop it, or run `wpf config set https_port 8443` and `wpf config set http_port 8080`.
- **A site won't start?** The error includes the tail of the failing log. Also check `wpf logs --service mysql` and `--service fpm`.
- **Firefox shows a certificate warning?** Set `security.enterprise_roots.enabled` to `true` in `about:config` so Firefox uses the system trust store, or import `~/.wpf/ca/rootCA.pem` under Settings → Certificates.
- **Linux and ports 80/443:** `wpf setup` sets `net.ipv4.ip_unprivileged_port_start=80` so the daemon can bind them without root. This applies to every user on the machine. If you'd rather not, use high ports (`wpf config set http_port 8080`).
- **Managed MariaDB** builds exist for linux/amd64 only. On macOS, install MariaDB (nix, brew) and use `--db mariadb:system`. `--php system` works the same way, for example to use Xdebug.

## Uninstall

```sh
wpf uninstall     # stops everything, removes CA trust, the hosts helper and hosts entries
rm -rf ~/.wpf     # runtimes, caches, CA (your site directories are untouched)
```

## Development

See [AGENTS.md](AGENTS.md). In short: `nix develop` (or `direnv allow`), then `just check`. Run `just test-integration` for the full end-to-end suite.
