[← README](../README.md)

# Troubleshooting

Common issues and how to diagnose or fix them quickly.

**Contents:** [Run `wpf doctor`](#run-wpf-doctor) · [Ports 80/443 already in use](#ports-80443-already-in-use) · [Firefox certificate warnings](#firefox-certificate-warnings) · [Linux unprivileged ports](#linux-unprivileged-ports) · [MariaDB on macOS](#mariadb-on-macos) · [Site won't start](#site-wont-start) · [Broken or missing site directories](#broken-or-missing-site-directories) · [Isolated testing](#isolated-testing)

---

## Run `wpf doctor`

Start here — `wpf doctor` checks the local CA, system trust store, hosts helper, `/etc/hosts` entries, router ports, daemon health, and every registered site, printing an actionable fix for any failing check:

```sh
wpf doctor
wpf doctor --json
```

## Ports 80/443 already in use

Another local web server (Apache, nginx, Caddy, Herd, Valet, Docker, or another local WordPress app) is listening on port 80 or 443.

**Option 1:** Stop the conflicting server (check with `lsof -nP -iTCP:80,443 -sTCP:LISTEN` on macOS or `ss -tlnp` on Linux).

**Option 2:** Move `wpf` to high ports (which also requires no privileged-port setup on Linux):

```sh
wpf config set http_port 8080
wpf config set https_port 8443
```

Non-default ports are automatically included in site URLs (`https://shop.local:8443`).

## Firefox certificate warnings

Firefox uses its own certificate store by default instead of the OS trust store.

- **Recommended:** Open `about:config` in Firefox and set `security.enterprise_roots.enabled` to `true`, then restart Firefox.
- **Alternative:** Import `~/.wpf/ca/rootCA.pem` manually under **Settings → Privacy & Security → Certificates → View Certificates → Authorities → Import**.

## Linux unprivileged ports

To let the non-root `wpfd` daemon bind ports 80 and 443 on Linux, `wpf setup` sets `net.ipv4.ip_unprivileged_port_start=80` via sysctl.

> [!NOTE]
> That sysctl applies to all users on the host. If you prefer not to lower `ip_unprivileged_port_start`, skip low ports and run `wpf` on high ports instead (`wpf config set http_port 8080 && wpf config set https_port 8443`).

## MariaDB on macOS

Official managed MariaDB tarballs are only published for `linux/amd64`. On macOS (or Linux `arm64`), install MariaDB with your system package manager and point `wpf` at it with `mariadb:system`:

```sh
brew install mariadb              # macOS (Homebrew)
sudo apt install mariadb-server   # Debian/Ubuntu
sudo dnf install mariadb-server   # Fedora/RHEL
nix profile install nixpkgs#mariadb  # Nix
wpf create shop --db mariadb:system
```

The same `:system` pattern works for PHP (`--php system`) when you need a custom local build or extensions such as Xdebug.

## Site won't start

Startup errors include the tail of the failing service's log. Inspect full logs with:

```sh
wpf logs --service mysql -n 100
wpf logs --service fpm -n 100
wpf logs --service php -n 100
wpf logs --service web -n 100
```

Also check the daemon log at `~/.wpf/logs/daemon.log`.

For WordPress application errors, enable `WP_DEBUG_LOG`:

```sh
wpf wp config set WP_DEBUG true --raw
wpf wp config set WP_DEBUG_LOG true --raw
```

## Broken or missing site directories

If a site's folder was deleted manually or its `wpf.json` became corrupted, `wpf list` shows its status as `missing`. Remove the stale registry entry cleanly with:

```sh
wpf delete <site> --yes
```

## Isolated testing

To test `wpf` or reproduce an issue without touching your real `~/.wpf` setup, sites, keychain, or `/etc/hosts`:

```sh
export WPF_HOME=/tmp/wpf-test WPF_HOSTS_FILE=/tmp/wpf-test/hosts
mkdir -p "$WPF_HOME" && touch "$WPF_HOSTS_FILE"   # keeps the real /etc/hosts block untouched
wpf config set http_port 18080
wpf config set https_port 18443
wpf create demo
curl --resolve demo.local:18443:127.0.0.1 --cacert "$WPF_HOME/ca/rootCA.pem" https://demo.local:18443/
```
