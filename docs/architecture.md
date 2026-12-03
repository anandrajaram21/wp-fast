[← README](../README.md)

# Architecture

How `wpf` routes requests, supervises processes, keeps startup times around a second, and enforces local security boundaries.

**Contents:** [Overview](#overview) · [Request lifecycle](#request-lifecycle) · [Daemon & supervision](#daemon--supervision) · [Fast site provisioning](#fast-site-provisioning) · [Security model](#security-model) · [Package map](#package-map)

---

## Overview

`wpf` is a single static Go binary (`CGO_ENABLED=0`) that plays three roles depending on how it is invoked:

1. **CLI & MCP client/server (`wpf …`, `wpf mcp`):** Thin adapters over `internal/app` that prepare runtimes, mutate manifests/registries, and talk to the daemon over a local Unix socket (`~/.wpf/run/wpfd.sock`).
2. **Background daemon (`wpf daemon run` / `wpfd`):** Hosts the HTTP/1.1 + HTTP/2 router on ports 80/443, supervises per-site PHP-FPM, MySQL/MariaDB, and shared Mailpit, and serves a local JSON control API. The daemon never downloads anything (`runtime.Manager.Offline = true`).
3. **Privileged hosts helper (`wpf-helper`):** The exact same binary installed root-owned as `/Library/PrivilegedHelperTools/wpf-helper` (macOS) or `/usr/local/libexec/wpf-helper` (Linux), dispatching immediately to `internal/helper` where it can **only** rewrite `wpf`'s delimited block in `/etc/hosts`.

```mermaid
flowchart LR
    Client["Browser / curl / AI Agent"] -->|"HTTP/HTTPS :80 :443"| Router["wpfd Router"]
    CLI["wpf CLI / wpf mcp"] -->|"Unix socket API"| Daemon["wpfd Control Plane"]
    Daemon --> Router
    Daemon --> Sup["Process Supervisor"]
    Router -->|"Static files"| WebRoot["app/public/"]
    Router -->|"FastCGI (Unix socket)"| FPM["PHP-FPM (per site)"]
    Router -->|"Reverse proxy"| Mailpit["Mailpit (shared)"]
    FPM -->|"Unix socket / loopback"| DB["MySQL / MariaDB (per site)"]
    FPM -->|"SMTP :1025"| Mailpit
    Sup -.->|"supervises"| FPM
    Sup -.->|"supervises"| DB
    Sup -.->|"supervises"| Mailpit
```

## Request lifecycle

1. **TLS termination:** `internal/router` looks up the SNI hostname against the active route table (supporting exact domains, aliases, and `*.domain` for subdomain multisite) and mints a cached leaf certificate signed by the local CA.
2. **Route & resolve:** `internal/router/resolve.go` cleans the URL path, rejects `..`/NUL/dotfile/sensitive paths (`wp-config.php`, `.htaccess`, etc.), resolves subdirectory multisite rewrites, and classifies each request as static file, PHP script (with `PATH_INFO` support), directory slash redirect, or front-controller fallback (`index.php`).
3. **FastCGI execution:** `internal/fcgi` streams the HTTP request over the site's short Unix socket (`~/.wpf/run/<8-char-id>/php-fpm.sock`, staying well within macOS's 104-byte `sun_path` limit) directly to PHP-FPM — no nginx or Apache layer in between.
4. **Access & error logs:** Requests are logged to `<site>/logs/web/access.log` with sensitive query parameters (such as login tokens) redacted.

## Daemon & supervision

- **Process groups & clean shutdown:** Every child process runs in its own process group (`Setpgid: true`). On stop, `internal/supervisor` sends `SIGTERM` (or `SIGQUIT` for graceful PHP-FPM drain), waits for exit, and escalates to `SIGKILL` on timeout.
- **Readiness probes:** Sites report `running` only once MySQL/MariaDB answers a real socket ping and PHP-FPM accepts FastCGI connections.
- **Crash recovery:** Unexpected exits restart with exponential backoff; stopping a site cancels any pending backoff immediately.
- **State restoration:** When the daemon stops due to OS shutdown (`SIGTERM`/`SIGINT`) or `wpf daemon restart`, running sites are recorded and restored automatically on next start.

## Fast site provisioning

- **Pre-initialized DB templates:** On first use of a MySQL/MariaDB version, `internal/services` initializes a clean template data directory under `~/.wpf/templates/` once. Creating a new site copies that template with APFS `clonefile` (copy-on-write on macOS) or fast tree copy, avoiding a 5–10 second `mysqld --initialize` on every site.
- **Cached WordPress core:** WordPress tarballs are downloaded once and cloned into `app/public/`.
- **Cached VIP mu-plugins:** For [WordPress VIP](vip.md) sites, `internal/runtime` resolves a `vip-go-mu-plugins-built` branch to a commit (git smart-HTTP ref advertisement, no API token), downloads that commit's tarball once into `~/.wpf/runtimes/vip-mu-plugins/<sha>/`, and `internal/app` clones it into `wp-content/mu-plugins/` the same way as core. `app.startSite` re-syncs it when `wpf.json` pins another commit; the daemon never downloads it.
- **Parallel runtime downloads:** `app.prepare` downloads PHP, database, Mailpit, and WP-CLI concurrently and cancels siblings immediately on the first error.

## Security model

| Boundary | Enforcement |
| --- | --- |
| **Local CA** | X.509 Name Constraints restrict permitted DNS domains strictly to `.local`, `.test`, `.localhost`, `.internal`, `.example`. CA private key lives in `0700` `~/.wpf/ca/` with `0600` permissions. |
| **Hosts helper** | Root-owned binary verified for root-owned non-writable parent directories; validates every hostname against reserved local TLDs; refuses symlinks; serializes `/etc/hosts` writes with a file lock. |
| **Database** | Bound to `127.0.0.1` + `0700` run directory socket; `secure_file_priv = NULL` disables `LOAD_FILE`/`INTO OUTFILE`; `wpf db query` / `db_query` run inside `START TRANSACTION READ ONLY`. |
| **One-time login links** | 256-bit random token written to `0700` `login/` dir, valid 5 minutes, atomically claimed via `rename()` in `wpf-mu-plugin.php` (eliminating multi-use races), and validated against open redirects. |
| **Archive extraction** | Both runtime tarballs and `wpf import` zips extract inside `os.OpenRoot`, rejecting absolute paths, `..` traversal, hardlinks, escaping symlinks, and decompression bombs. |

## Package map

```text
cmd/wpf/              entry point; dispatches to internal/helper when invoked as wpf-helper
internal/cli/         Cobra commands & TTY-aware help/rendering (thin adapter over app)
internal/mcp/         MCP stdio server: 34 tools & 2 resources (thin adapter over app)
internal/app/         service layer: create, init, clone, import/export, set, db, mail, setup, doctor
internal/daemon/      wpfd: router + supervisor + Unix-socket JSON API + client
internal/router/      HTTP/HTTPS server, static files, WordPress rewrites, FastCGI bridge
internal/fcgi/        pure-Go FastCGI client
internal/supervisor/  child process lifecycle, readiness probes, crash backoff, stale cleanup
internal/services/    php.ini / php-fpm.conf / my.cnf generation, DB template provisioning
internal/runtime/     download, verify, extract, and locate PHP, MySQL, MariaDB, Mailpit, WP-CLI, WP core
internal/wp/          wp-config.php management, wpf-mu-plugin, WP-CLI runner, login tokens
internal/db/          SQL execution over Unix socket with read-only transaction support
internal/certs/       name-constrained local CA, cached on-the-fly leaf certs, OS trust store
internal/hosts/       managed block parser/writer for /etc/hosts
internal/helper/      root-owned hosts-sync helper and sudoers installer
internal/privileged/  non-interactive sudo policy and TTY detection
internal/site/        wpf.json manifest, ~/.wpf/sites.json registry, site lookup
internal/config/      ~/.wpf/config.json schema and validation
internal/paths/       centralized path definitions under ~/.wpf (or $WPF_HOME)
internal/errs/        structured errors with stable codes and exit codes
internal/output/      goroutine-safe Printer, JSON output, ANSI-aware tables & styling
```
