# Proposal

## Why

`README.md` has drifted behind recent releases: it omits 2FA (TOTP + recovery codes), WebAuthn passkeys, the **Domains & DNS** Cloudflare auto-DNS workflow, the background update checker, several CLI/installer flags, and updated UI labels. It is also dense in the lower sections without a quickstart comparison or architecture overview. Separately, the in-app update banner in **Settings** (`internal/web/update_check.go`) still instructs users to run `curl ... deploy/update.sh` (without `refs/heads/`) instead of the new `stello upgrade` CLI command.

## What Changes

- **Sync `README.md` with current codebase behavior:**
  - Document **Two-factor authentication** (TOTP with QR setup and 8 recovery codes) and **Passkeys** (WebAuthn registration and discoverable login) in *How It Works* and *Security & Operations*.
  - Document **Domains & DNS** (`/domains`): base domain (TLD zone) registration, encrypted Cloudflare API tokens (`Zone:Read` + `Zone:DNS:Edit`), automatic public IPv4 detection, automatic `A` record upsert/cleanup when attaching/removing subdomains, and per-route proxy toggle (DNS-only option for non-HTTP services like mail). Clarify that Stello manages Cloudflare DNS `A` records rather than ACME DNS-01 challenges (Caddy uses stock `caddy:2-alpine`).
  - Document **per-route custom Caddy directives**, route editing under **Project → Domains**, and exact UI labels (**Settings → Ingress (Caddy HTTPS) → Advanced Caddyfile customization → Global options / Extra custom Caddyfile blocks**).
  - Document the full **CLI surface** (`stello upgrade` with `-v/--version`, `-f/--force`, `--allow-unverified`; `stello version`; `stello help`; Linux systemd-only note) and **installer options** (`--port`/`-p`, `--addr`/`-a`, `--expose`, `--domain`/`-d`, `--version`/`-v`, `--skip-docker`, `--allow-unverified`).
  - Document the **background release update check** (GitHub Releases polling, sidebar/Settings indicator) alongside `stello upgrade`.
  - Expand the **Configuration** table (or add scoped sub-tables) to cover server flags/env vars plus installer/updater env vars (`STELLO_REPO`, `STELLO_VERSION`, `STELLO_DOMAIN`) and Compose overrides (`STELLO_BIND`, `STELLO_PORT`).
  - Note `go 1.26+` (matching `go.mod` `1.26.9`).
- **Tighten and reorganize `README.md`:**
  - Keep the hero concise and add a compact **Quickstart Options** comparison table (Fresh VPS with `--domain`, Localhost + SSH Tunnel, Existing Reverse Proxy, Docker / Compose) so operators pick the right install path immediately.
  - Wrap dense reference sections (installer flags, Docker/Compose deployment, configuration table, local dev & releases) in clean, scannable sections or collapsible `<details>` blocks where helpful without hiding essential onboarding steps.
- **Add visual and project extras to `README.md`:**
  - Add status badges (latest GitHub release, Go version, MIT license).
  - Add a plain-ASCII architecture diagram showing Git repo → Stello (SQLite + Vault + Reconciler) → Docker socket / Compose stacks + optional `stello-caddy` Unix socket / `stello_ingress` + optional Cloudflare DNS API.
  - Add a concise **Contributing & License** footer linking to [LICENSE](LICENSE).
- **Align in-app update prompt:**
  - Update `updateCmd` in `internal/web/update_check.go` from the raw `curl ... deploy/update.sh` one-liner (missing `refs/heads/`) to `stello upgrade`, and update the **Settings** banner copy in `internal/web/templates/settings.html` to mention the `deploy/update.sh` fallback (using the canonical `refs/heads/master` URL) for older installs that do not yet have `stello upgrade`.
  - Add/update tests in `internal/web/update_check_test.go` covering the displayed upgrade command on the Settings page.

## Capabilities

### New Capabilities
- `update-notifications`: Governs the dashboard's release update detection, sidebar/Settings update indicators, and the operator upgrade command presented in the Settings update banner.

### Modified Capabilities
<!-- None — openspec/specs/ currently has no durable specs. -->

## Impact

- `README.md` — full documentation refresh (accuracy sync, reorganization, quickstart table, badges, ASCII architecture diagram, LICENSE link).
- `internal/web/update_check.go` — change `updateCmd` to `stello upgrade` (and add fallback script URL constant using `refs/heads/master` if rendered in the Settings template).
- `internal/web/handlers_auth.go` — pass fallback update script command to the Settings template context (if rendered separately from `UpdateCmd`).
- `internal/web/templates/settings.html` — update the update banner copy to promote `stello upgrade` with a concise fallback note for older binaries.
- `internal/web/update_check_test.go` — verify the update banner renders `stello upgrade` and the canonical fallback URL.
- No database migrations, API route changes, new dependencies, or breaking changes.
