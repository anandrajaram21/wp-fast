---
name: wpf
description: Run, inspect and change this local WordPress site with the wpf CLI or its MCP server - WP-CLI, database queries, one-time admin login, captured email, logs, PHP/domain/HTTPS settings. Use for any task that needs the running site, its database, wp-admin, or outgoing mail.
---

# Working with a wpf WordPress site

This directory is a local WordPress site managed by **wpf**: native PHP-FPM + MySQL/MariaDB, served over HTTPS at a `.local` domain. Every command works from anywhere inside the site directory; outside it, pass the site name as the first argument or with `--site`.

## Golden rules

- Add `--json` to any command for machine-readable output on stdout. Errors look like `{"error": {"code", "message", "hint"}}` and exit non-zero.
- `wpf info --json` tells you everything: URL, admin URL, status, PHP/WordPress versions, DB credentials, log paths.
- Commands that need the site auto-start it. You never need to manage processes yourself.
- Prefer `wpf` commands over editing generated files. Never edit `wpf.json` by hand while the site is running; use `wpf set`.
- WordPress files live in the `webroot` from `wpf.json` (default `app/public`). Code changes take effect immediately; there is no build or restart step for PHP.

## Everyday commands

| Task | Command |
| --- | --- |
| Site details | `wpf info --json` |
| Start / stop / restart | `wpf start`, `wpf stop`, `wpf restart` |
| Run WP-CLI | `wpf wp plugin list --format=json` (any WP-CLI command) |
| Run PHP inside WordPress | `wpf eval 'echo get_option("blogname");'` |
| SQL (read-only) | `wpf db query "SELECT ID, post_title FROM wp_posts LIMIT 5" --json` |
| SQL (writes) | `wpf db query --write "UPDATE wp_options SET ..."` |
| Tables / columns | `wpf db tables --json`, `wpf db schema wp_posts --json` |
| Export / import DB | `wpf db export [file.sql.gz]`, `wpf db import dump.sql` |
| Search-replace (serialization safe) | `wpf db search-replace old new [--dry-run]` |
| Log in to wp-admin | `wpf login --json` returns a one-time URL (valid 5 min). Open it in a browser tool. |
| Captured email | `wpf mail list --json`, `wpf mail read latest --json` |
| Logs | `wpf logs --service php -n 100` (`php`, `fpm`, `mysql`, `access`, `web`) |
| Change PHP / domain / HTTPS | `wpf set --php 8.3`, `wpf set --domain new.local`, `wpf set --https=false` |
| Shell with `wp`, `php`, `mysql` on PATH | `eval "$(wpf env)"` |

## Debugging checklist

1. `wpf info --json`: is `status` `running`? If `failed`, read `error`.
2. `wpf logs --service php -n 50` for PHP fatals/warnings; `--service access` for HTTP status codes.
3. Turn on WordPress debugging: `wpf wp config set WP_DEBUG true --raw` and `wpf wp config set WP_DEBUG_LOG true --raw` (log goes to `wp-content/debug.log`).
4. `wpf doctor --json` checks HTTPS trust, hosts entries and the daemon.

## MCP

`wpf mcp` is a stdio MCP server exposing the same operations as tools (site lifecycle, `wp_cli`, `php_eval`, `db_query`, `db_execute`, `login_url`, `mail_list`, `mail_read`, `logs`, ...). This project's `.mcp.json` registers it for MCP-aware agents.
