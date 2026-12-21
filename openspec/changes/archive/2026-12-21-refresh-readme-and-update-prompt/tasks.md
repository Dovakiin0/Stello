# Tasks

## 1. Align In-App Update Banner

- [x] 1.1 Update `internal/web/update_check.go` to set `updateCmd = "stello upgrade"` and add `updateFallbackCmd` using `https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh`, and pass `UpdateFallbackCmd` from `internal/web/handlers_auth.go`; verify `go build ./...` succeeds.
- [x] 1.2 Update the update notice block in `internal/web/templates/settings.html` to show `{{.UpdateCmd}}` as the primary copyable command and `{{.UpdateFallbackCmd}}` as a secondary fallback note for older installs without `stello upgrade`; verify template syntax compiles and renders via handler tests in 1.3.
- [x] 1.3 Add a test in `internal/web/update_check_test.go` covering the Settings update banner when an update is available (renders `stello upgrade` and the canonical `refs/heads/master/deploy/update.sh` fallback) and when up to date (banner omitted); verify `go test -count=1 ./internal/web/...` passes.

## 2. Refresh `README.md`

- [x] 2.1 Add shields.io badges (latest GitHub release, Go 1.26+, MIT license), tighten the hero intro, and add the 4-path **Quickstart** comparison table linking to the relevant sections (`--domain`, SSH tunnel, existing reverse proxy, Docker Compose); verify every internal `#anchor` matches its target heading.
- [x] 2.2 Add a plain-ASCII **Architecture** diagram (`+`, `-`, `|`, `-->`) covering Git repo → Stello (`SQLite`, `AES-256-GCM Vault`, `Reconciler`) → Docker socket / Compose apps, optional `stello-caddy` (Unix socket + `stello_ingress`), and optional Cloudflare DNS API; verify diagram alignment uses ASCII-only characters.
- [x] 2.3 Update **How It Works**, **Updating**, and **Security & Operations** to document 2FA (TOTP + 8 recovery codes), WebAuthn Passkeys, **Domains & DNS** (Cloudflare auto `A` record management with `Zone:Read` + `Zone:DNS:Edit`, auto IPv4, proxy toggle, cleanup — explicitly distinguishing from ACME DNS-01), background release update checking, per-route custom Caddy directives/editing, and the full CLI surface (`stello upgrade` with `-v/--version`, `-f/--force`, `--allow-unverified`; `stello version`; `stello help`; Linux systemd-only note); verify claims match `handlers_mfa.go`, `cloudflare.go`, `caddy.go`, `cli.go`, and `update_check.go`.
- [x] 2.4 Reorganize **Advanced** with collapsible `<details>` blocks for dense reference sections (installer flags `--port`/`-p`, `--addr`/`-a`, `--expose`, `--domain`/`-d`, `--version`/`-v`, `--skip-docker`, `--allow-unverified`, service management & uninstall, Docker/Compose, private registries & static sites/custom Caddyfile labels matching `settings.html`, expanded configuration tables covering `STELLO_REPO`/`STELLO_VERSION`/`STELLO_DOMAIN`/`STELLO_BIND`/`STELLO_PORT`, and local dev/releases) and add a **Contributing & License** footer linking to [`LICENSE`](LICENSE); verify all links, UI labels, and flags match repo files.

## 3. Verification

- [x] 3.1 Run `go vet ./... && go test -count=1 ./...` and confirm all checks pass with zero regressions.
- [x] 3.2 Run `git diff --stat` and inspect `README.md` formatting/anchors/ASCII alignment to confirm only the scoped files changed and no broken Markdown links or anchors remain.

## Workflow follow-up

- Archive the change after the user reviews and approves the applied edits.
