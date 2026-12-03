---
name: wpf
description: Run, inspect and manage local WordPress sites with the wpf CLI or its MCP server — site lifecycle, WP-CLI, PHP eval, database queries, one-time admin login, captured email, logs, and PHP/domain/HTTPS settings. Use for any task that needs a running local WordPress site, its database, wp-admin, or outgoing mail.
---

# Working with local WordPress sites via `wpf`

**wpf** runs local WordPress sites natively (PHP-FPM + MySQL/MariaDB) at HTTPS `.local` domains with no containers. Commands auto-detect the site when run inside its directory; outside a site directory, pass `--site <name>` (lifecycle/info/logs/set commands also accept `[site]` as a positional argument).

## Golden rules

- Add `--json` to any command (or set `WPF_JSON=1`) for machine-readable output on stdout. Progress goes to stderr; errors look like `{"error": {"code", "message", "hint"}}` and exit non-zero.
- Discover existing sites with `wpf list --json`; inspect one site completely with `wpf info [site] --json` (URLs, status, PHP/WordPress versions, DB credentials, log paths).
- Commands that need a running site start it automatically. Never manage PHP/MySQL processes manually.
- Prefer `wpf` commands over editing generated files. Never edit `wpf.json` by hand while a site is registered; use `wpf set`.
- WordPress files live in the `webroot` from `wpf.json` (default `app/public`). PHP changes take effect immediately — no build or restart step needed.
- Non-interactive mode never prompts: pass `--yes` for destructive commands (`wpf delete`, `wpf blueprint delete`, `wpf runtime remove`).

## Everyday commands

| Task | Command |
| --- | --- |
| List / inspect sites | `wpf list --json`, `wpf info [site] --json` |
| Create / adopt / delete | `wpf create <name> --json`, `wpf init --json`, `wpf delete <site> --yes --json` |
| Start / stop / restart | `wpf start [site]`, `wpf stop [site]`, `wpf restart [site]` |
| Run WP-CLI | `wpf wp plugin list --format=json` (use `--site <name>` outside a site dir) |
| Run PHP inside WordPress | `wpf eval 'echo get_option("blogname");'` |
| SQL (read-only) | `wpf db query "SELECT ID, post_title FROM wp_posts LIMIT 5" --json` |
| SQL (writes) | `wpf db query --write "UPDATE wp_options SET ..."` |
| Tables / columns | `wpf db tables --json`, `wpf db schema wp_posts --json` |
| Export / import DB | `wpf db export [file.sql.gz]`, `wpf db import dump.sql` |
| Search-replace (serialization safe) | `wpf db search-replace old new [--dry-run]` |
| Log in to wp-admin | `wpf login [site] --json` returns a one-time URL (valid 5 min) for a browser tool |
| Captured email | `wpf mail list [site] --json`, `wpf mail read latest --json` (`--all` across all sites) |
| Logs | `wpf logs [site] --service php -n 100` (`php`, `fpm`, `mysql`, `access`, `web`) |
| Change PHP / domain / HTTPS | `wpf set [site] --php 8.3`, `--domain new.local`, `--https off`, `--db mariadb:system` |
| WordPress VIP sites | `wpf create <name> --vip [--vip-repo <repo>]`, `wpf set [site] --vip on\|off`, `--vip-mu-plugins master` to update; `wpf info --json` shows `platform` and `vip.mu_plugins`. VIP's admin user is `vipgo` (the login `admin` is forbidden on VIP) |
| Shell with `wp`, `php`, `mysql` on PATH | `eval "$(wpf env [site])"` |
| Discover full CLI schema | `wpf schema` |

## Debugging checklist

1. `wpf info [site] --json`: verify `status` is `running`; if `failed`, read `error`.
2. `wpf logs [site] --service php -n 50` for PHP fatals/warnings; `--service access` for HTTP status codes; `--service mysql` or `--service fpm` for startup failures.
3. Enable WordPress debug logging: `wpf wp config set WP_DEBUG true --raw` and `wpf wp config set WP_DEBUG_LOG true --raw` (writes `wp-content/debug.log`).
4. `wpf doctor --json` checks HTTPS trust, hosts helper, ports, daemon, and every site.

## MCP server

`wpf mcp` exposes 34 typed tools (`site_*`, `wp_cli`, `php_eval`, `db_query`, `db_execute`, `db_tables`, `db_schema`, `db_export`, `db_import`, `search_replace`, `login_url`, `mail_*`, `logs`, `doctor`, `blueprint_*`, `runtime_list`, `config_get`, `config_set`, `daemon_status`) and 2 resources (`wpf://sites`, `wpf://sites/{site}`). Every site's `.mcp.json` registers it automatically.
