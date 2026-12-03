[← README](../README.md)

# Configuration

Global settings, per-site manifests (`wpf.json`), PHP/MySQL overrides, system runtimes, and state isolation.

**Contents:** [Global config](#global-config) · [Site manifest (`wpf.json`)](#site-manifest-wpfjson) · [PHP & MySQL overrides](#php--mysql-overrides) · [Managed vs. system runtimes](#managed-vs-system-runtimes) · [State directory (`WPF_HOME`)](#state-directory-wpf_home) · [Autostart at login](#autostart-at-login)

---

## Global config

Stored at `~/.wpf/config.json` (mode `0600`). View or modify with `wpf config get` and `wpf config set <key> <value>`:

| Key | Default | Description |
| --- | --- | --- |
| `tld` | `local` | Default domain suffix for new sites (`local`, `test`, `localhost`, `internal`, or `example`) |
| `http_port` | `80` | Router HTTP port (non-80 ports appear in HTTP URLs) |
| `https_port` | `443` | Router HTTPS port (non-443 ports appear in HTTPS URLs) |
| `allow_lan` | `false` | Bind router on all interfaces instead of loopback-only |
| `default_php` | `8.4` | Default PHP version (`8.1`–`8.5` or `system`) |
| `default_database` | `mysql:8.4` | Default DB (`mysql:8.0\|8.4\|9.7`, `mariadb:<ver>`, or `<engine>:system`) |
| `default_https` | `true` | Enable HTTPS on new sites |
| `admin_user` | `admin` | Default WordPress admin username |
| `admin_password` | `password` | Default WordPress admin password |
| `admin_email` | `admin@example.com` | Default WordPress admin email |
| `first_db_port` | `10000` | Starting loopback port allocated to per-site MySQL/MariaDB TCP listeners |
| `mail_smtp_port` | `1025` | Local Mailpit SMTP port |
| `mail_http_port` | `8025` | Local Mailpit web UI port (also proxied at `https://mailpit.<tld>`) |

```sh
wpf config get
wpf config set tld test
wpf config set default_php 8.3
wpf config set https_port 8443   # automatically restarts the daemon
```

> [!WARNING]
> Setting `allow_lan` to `true` exposes your local HTTP/HTTPS router to other devices on your local network. Database servers always remain bound to `127.0.0.1` and Unix sockets.

## Site manifest (`wpf.json`)

Every site directory has a `wpf.json` that you can commit to Git so teammates reproduce the exact stack with `wpf init`:

```json
{
  "name": "shop",
  "domain": "shop.local",
  "aliases": ["www.shop.local"],
  "webroot": "app/public",
  "php": "8.4",
  "database": {
    "engine": "mysql",
    "version": "8.4"
  },
  "https": true,
  "multisite": ""
}
```

WordPress VIP sites also carry `"platform": "vip"` and a `vip` object with the pinned `vip-go-mu-plugins-built` commit (`mu_plugins`) and the linked VIP repository relative to the site directory (`repo`). Regular sites omit both keys. See [WordPress VIP](vip.md).

> [!IMPORTANT]
> Prefer `wpf set` over editing `wpf.json` directly while a site is registered — `wpf set` keeps `/etc/hosts`, router routes, database URLs, and multisite tables in sync.

## PHP & MySQL overrides

Generated runtime configs (`php.ini`, `php-fpm.conf`, `my.cnf`) live under `~/.wpf/run/<site-id>/` and are rewritten on every start. Place persistent overrides in your site's `conf/` directory, then run `wpf restart`:

- **PHP:** Drop any `.ini` file into `conf/php/` (e.g. `conf/php/custom.ini`):
  ```ini
  memory_limit = 512M
  upload_max_filesize = 256M
  post_max_size = 256M
  max_execution_time = 300
  ```
- **MySQL / MariaDB:** Edit `conf/mysql/my.cnf`:
  ```ini
  [mysqld]
  max_allowed_packet = 256M
  innodb_buffer_pool_size = 256M
  ```

## Managed vs. system runtimes

`wpf` downloads static PHP, official MySQL/MariaDB, Mailpit, and WP-CLI builds into `~/.wpf/runtimes/` on first use and shares them across sites.

```sh
wpf runtime list                  # show installed and downloadable versions
wpf runtime install php 8.3       # pre-download a version
wpf runtime remove php 8.2 --yes  # reclaim disk space
wpf runtime install vip-mu-plugins master  # cache WordPress VIP's mu-plugins (see vip.md)
```

To use locally installed binaries from Nix, Homebrew, or your OS package manager (for example, to enable Xdebug or run MariaDB on macOS), pass `system`:

```sh
wpf create demo --php system --db mariadb:system
wpf set shop --php system
```

## State directory (`WPF_HOME`)

Set `WPF_HOME` to keep all `wpf` state (config, site registry, CA, sockets, downloaded runtimes, blueprints) isolated from `~/.wpf`:

```sh
WPF_HOME=/tmp/wpf-sandbox wpf config set http_port 18080
WPF_HOME=/tmp/wpf-sandbox wpf config set https_port 18443
WPF_HOME=/tmp/wpf-sandbox wpf create demo
```

`WPF_HOME` does not cover `/etc/hosts`: on a machine where `wpf setup` ran, a sandbox would still rewrite the real hosts block through the privileged helper, dropping your real sites' domains. Point sandboxes at their own hosts file with `WPF_HOSTS_FILE`; wpf then writes only that file and never calls the helper:

```sh
export WPF_HOME=/tmp/wpf-sandbox WPF_HOSTS_FILE=/tmp/wpf-sandbox/hosts
touch "$WPF_HOSTS_FILE"
```

## Autostart at login

Keep `wpfd` (and whichever sites were running before reboot) coming back automatically at login:

```sh
wpf daemon autostart        # installs launchd agent (macOS) or systemd user unit (Linux)
wpf daemon autostart --off  # removes the login service
```

The login item runs wpf by the path you invoked it with, without resolving symlinks, so a
package-manager path such as `/run/current-system/sw/bin/wpf` (Nix) or `/opt/homebrew/bin/wpf`
keeps working across updates. If it ever points at a binary that is gone or isn't the current
wpf, `wpf doctor` flags it; run `wpf daemon autostart` again to fix it.
