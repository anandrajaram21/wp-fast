<p align="center"><img src="logo.svg" width="72" alt="wpf"></p>

# WordPress VIP mode

Any `wpf` site can run as a **WordPress VIP** site, which gives you a local environment close to VIP's own `vip dev-env` without Docker or Lando. VIP's dev-env is WordPress plus three things, and `wpf` sets up each of them natively:

| VIP dev-env (Lando) | `wpf` VIP mode |
| --- | --- |
| `vip-go-mu-plugins-built` mounted as `wp-content/mu-plugins` | Downloaded once per commit into `~/.wpf/runtimes/vip-mu-plugins/<sha>/`, then cloned into the site with copy-on-write (`clonefile` on macOS, so about 1 GB costs almost nothing) |
| `wp-config-defaults.php` (+ `SUNRISE` for multisite) | A generated block in `wp-config.php`, refreshed on every start |
| `dev-env-plugin.php` | `mu-plugins/wpf-vip.php`: no forced two-factor, no FIDO U2F, local integrations config, `wp dev-env-add-admin` |
| The application repo mounted into `wp-content` | `--vip-repo` symlinks `themes`, `plugins`, `client-mu-plugins`, `vip-config`, `images`, `languages`, `private` |

Regular sites are unaffected: VIP mode is opt-in per site.

## Create a VIP site

```sh
# Single site, no application code yet (empty client-mu-plugins and vip-config are created)
wpf create client --vip

# Multisite with the application repository linked in
wpf create client --multisite subdirectory --vip-repo ~/code/client-vip-repo

# Pin a specific mu-plugins branch, tag or commit (default: master, resolved to a commit)
wpf create client --vip --vip-mu-plugins 4f3c2a1e...
```

New VIP sites get the admin user **`vipgo`** (password from your config, `password` by default), because VIP's mu-plugins forbid the login `admin`, the same as VIP's dev-env. `wpf login` works as usual.

## Convert an existing site

```sh
wpf set mysite --vip on                                   # VIP platform only
wpf set mysite --vip on --vip-repo ~/code/client-vip-repo # and link the application code
wpf set mysite --vip off                                  # back to a regular site
```

`--vip on` never deletes your files:

- An existing `wp-content/mu-plugins/` (other than wpf's own `wpf.php`) is **moved** to `wp-content/mu-plugins.pre-vip`. VIP's platform mu-plugins take its place. Put your own must-use plugins in `client-mu-plugins/`, which VIP loads.
- An existing `sunrise.php` is moved to `sunrise.php.pre-vip`. VIP's sunrise loads `vip-config/client-sunrise.php` instead.
- With `--vip-repo`, a `wp-content` folder is replaced by a symlink only if it is missing, empty, already a symlink, or contains nothing but stock WordPress files (`twenty*` themes, Akismet, Hello Dolly, `index.php`). If it holds anything else, wpf refuses with a `conflict` error that lists the files: move them into the repository (or elsewhere) and retry. Symlinks that already point at the repository are kept.

`--vip off` reverses it: removes the VIP block from `wp-config.php`, the sunrise drop-in, the VIP mu-plugins and the symlinks into the repository, then restores `mu-plugins.pre-vip` and `sunrise.php.pre-vip`, and brings back stock `themes`/`plugins` from WordPress core if they are missing. If the active theme came from the repository, activate another one (`wpf wp theme activate twentytwentyfive`). Lines you added to `wp-config.php` yourself are never touched; wpf warns if one still mentions `vip-config`.

## Updating VIP's mu-plugins

The commit is pinned in `wpf.json`, the way WordPress core is pinned, so every machine runs the same platform code:

```json
{
  "platform": "vip",
  "vip": {
    "mu_plugins": "b24864260c36ab55cc5d07d61cce0065636a712a",
    "repo": "../client-vip-repo"
  }
}
```

```sh
wpf set mysite --vip-mu-plugins master        # newest commit on master
wpf set mysite --vip-mu-plugins <tag|commit>  # a specific version
wpf runtime install vip-mu-plugins master     # pre-download without changing a site
wpf runtime list                              # cached commits
wpf runtime remove vip-mu-plugins <sha> --yes # sites keep their own copy
```

When a site starts, wpf compares the commit in `wp-content/mu-plugins/.wpf-vip-mu-plugins` with `wpf.json` and installs the pinned one if they differ. A teammate's bump arrives with `git pull` and applies on the next `wpf start`. A fresh checkout with `"platform": "vip"` and no `mu-plugins` works the same way. The repository link is never created from `wpf.json` alone; pass `--vip-repo` once on each machine.

`wpf info` shows the platform, the pinned commit and the linked repository (`platform` and `vip` in `--json`).

## What the generated wp-config block does

It is inserted right after `$table_prefix`, where VIP's own `wp-config.php` loads its defaults, between `/* BEGIN wpf VIP` and `/* END wpf VIP */`:

- `VIP_GO_APP_ENVIRONMENT` / `VIP_GO_ENV` = `local`, `WPCOM_IS_VIP_ENV` = false, `FILES_CLIENT_SITE_ID`, `VIP_FILESYSTEM_USE_STREAM_WRAPPER` = false
- `DISALLOW_FILE_EDIT`, `DISALLOW_FILE_MODS`, `AUTOMATIC_UPDATER_DISABLED` (VIP's read-only filesystem), `WP_MAX_MEMORY_LIMIT` = 512M
- Cron Control locally (`WPCOM_VIP_LOAD_CRON_CONTROL_LOCALLY`, `WP_CRON_CONTROL_SECRET`), `JETPACK_STAGING_MODE`, `DISABLE_JETPACK_ACCOUNT_PROTECTION`, `FORCE_SSL_ADMIN` = false
- Loads `mu-plugins/lib/wpcom-error-handler`, `lib/class-vip-request-block.php` and `000-pre-vip-config/requires.php`, then the application's `wp-content/vip-config/vip-config.php`
- `WPVIP_INTEGRATIONS_CONFIG_DIR` = `<site>/conf/vip/integrations-config` (put `integrations.json` there)

Every constant is guarded with `defined() ||`, so your own `vip-config.php` or `wp-config.php` values win. A separate line just before `wp-settings.php` defines `SUNRISE` when `MULTISITE` is on, and `wp-content/sunrise.php` loads VIP's `lib/sunrise/sunrise.php`. (WordPress treats any install with `SUNRISE` defined as a multisite, so it must come after the multisite constants.)

Left out on purpose: Lando service discovery, Photon, `/dev/stderr` logging (PHP errors go to the site's `logs/php/error.log` as usual), `.env` handling and the auto-login key (use `wpf login`).

## Not yet supported

These VIP dev-env services are out of scope for v1. They are designed to arrive later as optional per-site services next to MySQL and PHP-FPM, configured in `wpf.json`:

- **Memcached object cache.** VIP's `drop-ins/object-cache.php` needs the `memcached` PHP extension (and uses `igbinary` when present). wpf's static PHP builds include neither, so the drop-in is not installed and WordPress uses its default non-persistent cache.
- **Elasticsearch / Enterprise Search.** `VIP_ELASTICSEARCH_*` are not defined. Define them in `vip-config.php` if you run your own Elasticsearch.
- **Photon** image resizing.

Other differences from VIP's dev-env:

- `wpf export` skips the VIP mu-plugins (they are reinstalled from `wpf.json` on import), and symlinked repository code is never exported.
- On non-default router ports (anything other than 443/80), new multisite subsites get a domain without the port. This affects all wpf multisites, not only VIP ones. Use the default ports for multisite work.
