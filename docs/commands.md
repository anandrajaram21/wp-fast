[← README](../README.md)

# Commands

Complete CLI reference for `wpf`. Every command supports `--json` (or `WPF_JSON=1`) for machine-readable output and `-q`/`--quiet` to suppress progress lines on stderr.

**Contents:** [Global flags](#global-flags) · [Site lifecycle](#site-lifecycle) · [Working with a site](#working-with-a-site) · [Database](#database) · [Captured mail](#captured-mail) · [Blueprints](#blueprints) · [System & daemon](#system--daemon)

---

## Global flags

| Flag | Description |
| --- | --- |
| `--json` | Emit one structured JSON document on stdout (also `WPF_JSON=1`) |
| `-q`, `--quiet` | Suppress progress output on stderr |
| `-s`, `--site <selector>` | Target site by name, domain, ID, or path (default: current directory) |
| `-v`, `--version` | Print the `wpf` version (honors `--json`); root command only, e.g. `wpf --version` |

> [!TIP]
> Commands that take a site as an optional positional argument (`info`, `start`, `stop`, `restart`, `delete`, `set`, `export`, `open`, `login`, `logs`, `env`, `shell`, `mail`, `agent install`) accept either `wpf info shop` or `wpf --site shop info`.
> Passthrough and database subcommands (`wp`, `eval`, `db *`) always use `--site` (`-s`) when run outside a site directory: `wpf --site shop wp plugin list`.

## Site lifecycle

| Command | Description |
| --- | --- |
| `wpf create <name\|path>` | Create, install, and start a new WordPress site (`--vip`, `--vip-repo`, `--vip-mu-plugins` for a [WordPress VIP](vip.md) site) |
| `wpf init` | Adopt the current directory as a site (empty, existing WP, or `wpf.json`) |
| `wpf import <zip\|dir>` | Create a site from a backup archive or folder (auto-imports `.sql` & rewrites URLs) |
| `wpf clone <site> <new-name>` | Duplicate a site's files and database under a new name, rewriting URLs |
| `wpf export [site]` | Export files + fresh DB dump + `wpf.json` to a portable `.zip` |
| `wpf list` (`ls`) | List all sites with status, URL, PHP, database, and path |
| `wpf info [site]` | Show URLs, status, versions, DB credentials, aliases, and log paths |
| `wpf start [site]` | Start a site (idempotent if already running) |
| `wpf stop [site \| --all]` | Stop one site or every running site |
| `wpf restart [site]` | Restart PHP-FPM and the database (e.g. after editing `conf/`) |
| `wpf set [site]` | Change `--php`, `--domain`, `--https on\|off`, `--db`, `--alias`, or WordPress VIP mode (`--vip on\|off`, `--vip-repo`, `--vip-mu-plugins`) |
| `wpf delete [site]` (`rm`) | Stop and delete a site (`--keep-files` to unregister only; `--yes` to skip prompt) |

Common examples:

```sh
wpf create shop --php 8.3 --db mariadb:system --multisite subdirectory
wpf create demo --sql dump.sql.gz --table-prefix custom_
wpf create next --blueprint starter
wpf import backup.zip --name restored --php 8.4
wpf clone shop shop-staging
wpf set shop --php 8.5
wpf set shop --domain shop.test --alias www.shop.test
wpf set shop --https off
wpf set shop --db mysql:9.7           # migrates data via dump/import
wpf create client --multisite subdirectory --vip-repo ~/code/client-vip-repo   # WordPress VIP site
wpf set shop --vip on                 # convert to VIP (see docs/vip.md); --vip off reverts
wpf set client --vip-mu-plugins master # update the pinned VIP mu-plugins
wpf delete shop --yes
```

## Working with a site

| Command | Description |
| --- | --- |
| `wpf open [site]` | Open the site in your browser (`--admin` logs you in, `--mail` opens Mailpit, `--print` prints URL) |
| `wpf login [site]` | Generate a one-time wp-admin login URL valid for 5 minutes (`-u`, `--redirect`, `--open`) |
| `wpf wp [args...]` | Run any WP-CLI command against the site (`--json` captures stdout/stderr/exit code) |
| `wpf eval [code]` | Run PHP inside the loaded WordPress environment (argument, `-f file.php`, or stdin) |
| `wpf logs [site]` | Show recent site logs (`--service php\|fpm\|mysql\|access\|web`, `-n`, `-f` to follow) |
| `wpf env [site]` | Print shell exports putting the site's `wp`, `php`, and `mysql` on `PATH` |
| `wpf shell [site]` | Open an interactive subshell with `wp`, `php`, and `mysql` on `PATH` |

Examples:

```sh
wpf login --user editor --redirect /wp-admin/edit.php --open
wpf wp plugin install woocommerce --activate
wpf --site shop wp option get blogname
wpf eval 'echo home_url();'
wpf logs --service php --service access -n 50
wpf logs --service php -f
eval "$(wpf env)"
```

## Database

All `wpf db` subcommands auto-start the site if stopped. Local credentials are `root` / `root`, database `local`, listening on loopback TCP (`127.0.0.1:<port>`) and a per-site Unix socket.

| Command | Description |
| --- | --- |
| `wpf db query [sql]` | Run SQL in a `READ ONLY` transaction by default (`--write` to modify, `--limit`, or pipe via stdin) |
| `wpf db tables` | List tables with approximate row counts and sizes |
| `wpf db schema <table>` | Inspect a table's columns, types, keys, and defaults |
| `wpf db export [file]` | Dump to `.sql` or `.sql.gz` (`-` for stdout; default `app/sql/<name>-<time>.sql`) |
| `wpf db import <file>` | Import `.sql` or `.sql.gz` (`-` for stdin) and rewrite URLs (`--no-rewrite` to skip) |
| `wpf db search-replace <old> <new>` | Serialization-safe search/replace across all WP tables (`--dry-run` to preview) |
| `wpf db shell [mysql args...]` | Open the native `mysql` client connected to the site database |
| `wpf db info` | Show host, port, Unix socket, credentials, and connection URL |

Examples:

```sh
wpf db query "SELECT option_name, option_value FROM wp_options LIMIT 5"
wpf db query --write "UPDATE wp_options SET option_value='Staging' WHERE option_name='blogname'"
wpf db export backup.sql.gz
wpf db import prod.sql.gz
wpf db search-replace "https://prod.example.com" "https://shop.local" --dry-run
```

## Captured mail

Every outgoing email from every site is captured by Mailpit (nothing is ever delivered externally) and tagged with the sending site.

| Command | Description |
| --- | --- |
| `wpf mail list [site]` | List captured emails newest first (`--all` for all sites, `-n` limit) |
| `wpf mail read [id\|latest]` | Display headers and body (`--all` scopes `latest` across all sites) |
| `wpf mail clear [site]` | Delete captured emails for a site (or `--all` for every site) |

```sh
wpf mail list
wpf mail read latest
wpf mail clear --all
wpf open --mail               # open https://mailpit.local
```

## Blueprints

Save any configured site (files + database) as a reusable template:

```sh
wpf blueprint save shop woo-starter
wpf blueprint list
wpf create client-a --blueprint woo-starter
wpf blueprint delete woo-starter --yes
```

## System & daemon

| Command | Description |
| --- | --- |
| `wpf setup` | One-time setup: CA trust, hosts helper, default runtimes, daemon (`--no-download`, `--autostart`) |
| `wpf doctor` | Check CA trust, hosts helper, ports, daemon, and every site |
| `wpf daemon status\|start\|stop\|restart\|run` | Manage the background daemon (`wpfd`) |
| `wpf daemon autostart [--off]` | Launch daemon (and running sites) at login (launchd / systemd user service) |
| `wpf config get [key]` / `set <key> <val>` | View or edit `~/.wpf/config.json` |
| `wpf runtime list\|install\|remove` | Manage cached PHP, MySQL, MariaDB, Mailpit, WP-CLI builds and VIP mu-plugins commits (`wpf runtime install vip-mu-plugins master`) |
| `wpf mcp` / `mcp config` / `mcp install` | Run or register the stdio MCP server |
| `wpf agent install [site]` / `agent skill` | Write/refresh per-site agent files (`--force`) or print `SKILL.md` |
| `wpf schema` | Print every command, flag, env var, and exit code as JSON |
| `wpf uninstall` | Remove CA trust, hosts helper, and `/etc/hosts` entries (`--yes`) |
| `wpf version` | Print build version |
