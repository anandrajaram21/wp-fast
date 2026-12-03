<div align="center">
  <img src="docs/logo.svg" width="96" height="96" alt="wpf">
  <h1>wpf</h1>
  <p><strong>Fast local WordPress sites from the command line.</strong><br>Native PHP &amp; MySQL/MariaDB with automatic trusted HTTPS — zero containers, built for humans and AI agents.</p>
  <p>
    <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux-0a7ea4?style=flat-square" alt="macOS and Linux">
    <img src="https://img.shields.io/badge/Go-static%20binary-00ADD8?style=flat-square" alt="Static Go binary">
    <img src="https://img.shields.io/badge/MCP-34%20tools-1f6feb?style=flat-square" alt="MCP server with 34 tools">
  </p>
  <p>
    <a href="docs/getting-started.md">getting started</a> ·
    <a href="docs/commands.md">commands</a> ·
    <a href="docs/agents.md">for AI agents</a> ·
    <a href="docs/configuration.md">configuration</a> ·
    <a href="docs/architecture.md">architecture</a> ·
    <a href="docs/troubleshooting.md">troubleshooting</a>
  </p>
</div>

---

```console
$ wpf create shop
✓ shop ready in 1.2s

shop  ● running
────────────────────────────────
URL        https://shop.local
Admin      https://shop.local/wp-admin/
Path       ~/code/shop
Web root   ~/code/shop/app/public
WordPress  6.8.1
PHP        8.4.23
Database   mysql 8.4.13 · 127.0.0.1:10000 · local (root/root)
Mail       https://mailpit.local
Logs       ~/code/shop/logs

Log in  admin / password  ·  wpf login shop
```

## Install

`wpf` is a single static binary. Install it with Go 1.27+ on any supported platform:

```sh
go install github.com/anandrajaram21/wp-fast/cmd/wpf@latest
```

This puts `wpf` in `$(go env GOPATH)/bin` (usually `~/go/bin`); add that directory to your `PATH` if it isn't already.

<details>
<summary>Other install methods (Nix, from source)</summary>

```sh
# Nix
nix profile install github:anandrajaram21/wp-fast

# From source (Go 1.27+)
git clone https://github.com/anandrajaram21/wp-fast.git
cd wp-fast
CGO_ENABLED=0 go build -trimpath -o bin/wpf ./cmd/wpf   # → bin/wpf
sudo install -m 755 bin/wpf /usr/local/bin/wpf          # optional: put it on your PATH
```

</details>

Supported on **macOS** (Apple Silicon & Intel) and **Linux** (`x86_64` & `arm64`). PHP, MySQL/MariaDB, Mailpit and WP-CLI are downloaded on demand; nothing else needs to be installed.

## Quick start

```sh
wpf setup                    # one-time: trusted HTTPS + hosts helper (asks for password once)
wpf create blog              # ./blog → https://blog.local
cd blog && wpf login --open  # open wp-admin, no password needed
```

## Why it's fast

- **Single static Go binary.** `wpf list` returns in under 10 ms.
- **No containers, no nginx/Apache.** One lightweight daemon routes HTTP/1.1 & HTTP/2 straight to each site's PHP-FPM over FastCGI and supervises PHP, MySQL/MariaDB, and Mailpit.
- **Copy-on-write everything.** WordPress core and a pre-initialized DB template are cloned via APFS `clonefile` (or reflinks), skipping slow database initialization.
- **Native static runtimes.** Static PHP builds (`8.1`–`8.5` with `imagick`, `intl`, `redis`, `opcache`, …) and official MySQL/MariaDB binaries are downloaded once and shared across sites.

Typical timings on an Apple Silicon Mac (runtimes cached):

| Operation | Typical time |
| --- | --- |
| `wpf create` (installed & running) | ~1.2 s |
| `wpf start` / `wpf stop` | ~0.4 s / ~0.5 s |
| `wpf clone` (files + DB + URL rewrite) | ~1.1 s |
| Warm front-page load | ~25 ms |
| `wpf wp option get blogname` | ~160 ms |

## Highlights

- **HTTPS that just works.** `wpf setup` trusts a local CA name-constrained to reserved local TLDs (`.local`, `.test`, `.localhost`, `.internal`, `.example`). Every site gets a valid certificate on the fly, including `*.domain` for subdomain multisite, and PHP trusts the CA for loopback requests. See [Getting Started](docs/getting-started.md#https--hosts-file).
- **Sites anywhere.** A site is a plain folder with `wpf.json`, `app/public/`, `conf/`, and `logs/`. Put sites anywhere (`wpf create ~/code/x`) or adopt an existing repo (`wpf init`). See [Getting Started](docs/getting-started.md#site-layout).
- **Built for AI agents.** `--json` (or `WPF_JSON=1`) on every command, structured errors with fix hints, `wpf schema`, read-only SQL by default, one-time wp-admin login links, captured email via Mailpit, per-site `AGENTS.md`/`CLAUDE.md`/`.mcp.json`, and a built-in **MCP server** (`wpf mcp`) with 34 tools. See [For AI Agents](docs/agents.md).
- **WordPress VIP mode.** `wpf create client --vip --vip-repo ~/code/client-repo` (or `wpf set --vip on`) runs VIP's platform mu-plugins, VIP's local wp-config and sunrise, and your VIP repository natively, without Docker. See [WordPress VIP](docs/vip.md).
- **Polished CLI.** TTY-aware colors, aligned tables, and status badges for humans; automatically plain when piped or when `NO_COLOR` is set.

## Documentation

| Guide | What it covers |
| --- | --- |
| [Getting Started](docs/getting-started.md) | Install, `wpf setup`, automatic HTTPS & CA trust, site layout, `wpf init`, uninstall |
| [Commands](docs/commands.md) | Full CLI reference — sites, WP-CLI, PHP eval, database, mail, blueprints, daemon |
| [For AI Agents](docs/agents.md) | JSON contract, exit codes, `wpf schema`, Claude Code plugin, and all 34 MCP tools |
| [WordPress VIP](docs/vip.md) | VIP mode: platform mu-plugins, VIP wp-config, linking a VIP repo, converting sites, updating the pinned mu-plugins |
| [Configuration](docs/configuration.md) | Global settings, `wpf.json`, PHP/MySQL config overrides, system runtimes, `WPF_HOME` |
| [Architecture](docs/architecture.md) | Request flow, daemon design, security model, and Go package map |
| [Troubleshooting](docs/troubleshooting.md) | `wpf doctor`, port conflicts, Firefox CA trust, Linux ports, macOS MariaDB |
| [AGENTS.md](AGENTS.md) | Contributor & coding-agent guide for developing `wpf` itself |

## Uninstall

```sh
wpf uninstall     # stops sites, removes CA trust, hosts helper, and /etc/hosts entries
rm -rf ~/.wpf     # removes cached runtimes and CA (your site folders stay untouched)
```

## Development

The dev toolchain is pinned in `flake.nix`. With Nix:

```sh
nix develop       # or `direnv allow`
just check        # fmt + lint + unit tests + build
just test-race    # full suite with Go race detector
just test-integration  # end-to-end test with real PHP, MySQL, and HTTPS
```

Without Nix, install [Go](https://go.dev/dl/) 1.27+, [just](https://github.com/casey/just), [golangci-lint](https://golangci-lint.run/), [gotestsum](https://github.com/gotestyourself/gotestsum) and `goimports` (`go install golang.org/x/tools/cmd/goimports@latest`) with your package manager of choice, then run the same `just` recipes. `just fmt` also runs `nixfmt`; skip it with `gofmt -w cmd internal && goimports -w cmd internal` if you don't have it.
