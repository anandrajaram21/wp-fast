[← README](../README.md)

# Getting Started

Install `wpf`, run the one-time system setup, and create or adopt your first local WordPress site.

**Contents:** [Install](#install) · [One-time setup](#one-time-setup) · [HTTPS & hosts file](#https--hosts-file) · [Site layout](#site-layout) · [Adopting existing sites](#adopting-existing-sites) · [Uninstall](#uninstall)

---

## Install

`wpf` ships as a single static binary with zero runtime dependencies (it downloads PHP, MySQL/MariaDB, Mailpit, and WP-CLI on demand into `~/.wpf/runtimes`).

**Go (any platform, Go 1.27+):**

```sh
go install github.com/anandrajaram21/wp-fast/cmd/wpf@latest
```

The binary lands in `$(go env GOPATH)/bin` (usually `~/go/bin`). Make sure that directory is on your `PATH`:

```sh
export PATH="$PATH:$(go env GOPATH)/bin"   # add to ~/.zshrc, ~/.bashrc, etc.
```

**Nix:**

```sh
nix profile install github:anandrajaram21/wp-fast
```

**From source:**

```sh
git clone https://github.com/anandrajaram21/wp-fast.git
cd wp-fast
CGO_ENABLED=0 go build -trimpath -o bin/wpf ./cmd/wpf   # writes ./bin/wpf
sudo install -m 755 bin/wpf /usr/local/bin/wpf          # optional: put it on your PATH
```

If you use Nix, `nix develop -c just build` does the same with the pinned toolchain and stamps the version from `git describe`.

Check the install with `wpf version`.

Supported platforms: macOS (`arm64`, `amd64`) and Linux (`amd64`, `arm64`).

## One-time setup

```sh
wpf setup
```

`wpf setup` is idempotent and safe to re-run — it only performs missing steps:

1. **Local CA & trust store:** Creates a local certificate authority at `~/.wpf/ca/` and adds it to your system trust store (macOS Keychain or Linux system CA bundle).
2. **Hosts helper:** Installs a tiny root-owned helper (`wpf-helper`) authorized via sudoers to **only** rewrite wpf's delimited block in `/etc/hosts`.
3. **Default runtimes:** Downloads default PHP, MySQL, Mailpit, WP-CLI, and WordPress core (skip with `--no-download`).
4. **Daemon:** Starts `wpfd` on ports 80 and 443. Pass `--autostart` to also launch the daemon (and previously running sites) at login.

> [!NOTE]
> Your administrator password is requested once during `wpf setup` (steps 1 and 2). After that, creating, renaming, starting, or deleting sites never prompts for a password.

Verify everything is healthy at any time:

```sh
wpf doctor
```

## HTTPS & hosts file

Every site is served over HTTPS by default (`https://<name>.local`):

- **On-the-fly certificates:** Leaf certs are minted dynamically by the daemon for each site domain and its `*.domain` wildcard (for subdomain multisite).
- **PHP loopback trust:** `wpf` writes a combined CA bundle for PHP (`curl.cainfo` and `openssl.cafile`), so WordPress Site Health, WP-Cron, and loopback REST API calls pass TLS verification.
- **Name-constrained CA:** Both the CA's X.509 Name Constraints and `wpf-helper` restrict hostnames to reserved local TLDs: `.local`, `.test`, `.localhost`, `.internal`, and `.example`. Even a leaked local CA key cannot mint certificates for real public domains.
- **Custom TLD:** Change the default suffix for new sites with `wpf config set tld test`.
- **Captured mail UI:** Reach Mailpit at `https://mailpit.local` (or `https://mailpit.<tld>`).

## Site layout

A site is a self-contained directory anywhere on disk:

```text
shop/
├── wpf.json                       # site manifest: name, domain, PHP, DB, HTTPS (commit this)
├── app/
│   ├── public/                    # WordPress web root
│   └── sql/                       # default directory for database dumps
├── conf/
│   ├── php/*.ini                  # custom PHP INI overrides
│   └── mysql/my.cnf               # custom MySQL/MariaDB overrides
├── logs/                          # php/{error,fpm}.log, mysql/error.log, web/{access,error}.log
├── .wpf/                          # local DB data & runtime state (git-ignored)
├── AGENTS.md                      # project guide for AI coding agents
├── CLAUDE.md                      # imports AGENTS.md for Claude Code
├── .mcp.json                      # registers `wpf mcp` for MCP-aware tools
├── .agents/skills/wpf/SKILL.md    # embedded wpf skill (symlinked into .claude/skills/)
└── .gitignore
```

Create a site in the current directory or at any explicit path:

```sh
wpf create shop                 # creates ./shop → https://shop.local
wpf create ~/code/client-site   # creates ~/code/client-site → https://client-site.local
```

Inside any subdirectory of a site, `wpf` automatically detects the site from your working directory:

```sh
cd shop
wpf info
wpf login --open
wpf wp plugin list
```

Outside a site directory, pass the site name, domain, ID, or path:

```sh
wpf info shop
wpf --site shop wp plugin list
```

## Adopting existing sites

`wpf init` turns the **current directory** into a `wpf` site:

- **Empty directory:** Installs fresh WordPress.
- **Existing WordPress checkout** (at root or `app/public`): Keeps your files, provisions a local database, and points `wp-config.php` at it.
- **Cloned repo with `wpf.json`:** Honors the committed PHP/database/domain settings and registers the site.

```sh
cd ~/code/existing-wp-project
wpf init
```

You can also import a backup zip or directory (including an optional `.sql` / `.sql.gz` dump, with automatic URL rewriting):

```sh
wpf import backup.zip --name restored
```

## Uninstall

```sh
wpf uninstall     # stops all sites, removes CA trust, hosts helper, and /etc/hosts entries
rm -rf ~/.wpf     # removes cached runtimes, blueprints, and CA (your site directories are untouched)
```
