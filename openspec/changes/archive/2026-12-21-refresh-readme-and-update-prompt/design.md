# Design

## Context

See [proposal.md](proposal.md) for motivation and scope. Current state verified from the repository:
- `README.md` (298 lines) covers core deployment, Compose guidelines, reverse proxy snippets, configuration flags, security notes, and releases, but predates `89f516c` (2FA/passkeys), `3699971` (Domains & DNS + Cloudflare auto `A` records), `d705c60` (`stello upgrade` CLI), and `update_check.go` (background release polling).
- `internal/web/update_check.go` defines `updateCmd = "curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/master/deploy/update.sh | sudo bash"` (missing `refs/heads/` and outdated relative to `stello upgrade`).
- `cmd/stello/cli.go` defines `defaultUpdateScriptURL = "https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh"` and handles `upgrade`, `version`, and `help`.
- `internal/web/handlers_auth.go` passes `UpdateCmd` to `settings.html`, and `internal/web/templates/settings.html` renders it inside the `.notice-warn` block with a Copy button.
- `internal/ingress/cloudflare.go` manages Cloudflare DNS `A` records (`LookupZoneID`, `UpsertARecord`, delete cleanup). `internal/ingress/caddy.go` uses stock `caddy:2-alpine` without a DNS-01 plugin.

## Goals / Non-Goals

**Goals:**
- Bring `README.md` into 100% factual alignment with the current codebase, CLI flags, installer scripts, and UI labels.
- Make the top of `README.md` faster to scan via badges, a Quickstart comparison table, and a plain-ASCII architecture diagram.
- Tuck dense secondary reference sections into collapsible `<details>` blocks (while keeping Installation, Quickstart, Update, and core Compose guidelines immediately visible).
- Update the Settings update banner to promote `stello upgrade` with a canonical `refs/heads/master` `deploy/update.sh` fallback note for older installs.

**Non-Goals:**
- Editing `internal/ingress/`, `cmd/stello/`, `deploy/`, or adding new features/screenshots (no binary images generated in this change).
- Restructuring documentation into a multi-file `docs/` site — Stello stays single-README.
- Modifying `openspec/config.yaml` or introducing new dependencies.

## Decisions

### 1. README information architecture
Order sections from fastest path to deepest reference:
1. Banner image (`bg.jpeg`), title, one-line tagline, and 3 shields.io badges (Release, Go version, MIT License).
2. **Quickstart** table comparing 4 paths (Fresh VPS `--domain`, Localhost + SSH tunnel, Existing proxy, Docker Compose) with links/anchors, followed immediately by the default `curl ... install.sh` command.
3. **How It Works** — concise bullets updated for 2FA/Passkeys, Domains & DNS (Cloudflare auto `A` records, not DNS-01), background update check, GitOps selective sync, in-memory secrets, Caddy HTTPS, and live dashboard/cleanup.
4. **Architecture** — plain-ASCII diagram (`+`, `-`, `|`, `-->`) showing Git repo, Stello (`SQLite + AES-256-GCM Vault + Reconciler`), `/var/run/docker.sock`, Compose apps, optional `stello-caddy` over Unix socket + `stello_ingress`, and optional Cloudflare DNS API.
5. **Updating** — primary `stello upgrade` command, optional flags (`--version`/`-v`, `--force`/`-f`, `--allow-unverified`), `stello version`/`help`, Linux systemd-only note, and fallback `deploy/update.sh` link.
6. **Infra Repo & Compose Guide** — folder tree, example `docker-compose.yml`, and key guidelines (including `0.0.0.0` binding, omitting `ports:` for HTTP/HTTPS, and when to keep `ports:`).
7. **Advanced** — keep `--domain` and Existing Reverse Proxy snippets visible, and group dense reference blocks (Installer options + service management + uninstall, Docker/Docker Compose, Private registries + Static sites/Custom Caddyfile blocks, Configuration tables, Security & Operations, Local dev & Releases) cleanly with `<details>` where appropriate.
8. **License & Contributing** — brief footer linking to [`LICENSE`](LICENSE) (MIT, Bishal Subedi) and noting issues/PRs on GitHub.

*Rationale:* Preserves single-file simplicity while reducing vertical scroll for first-time users.
*Alternative considered:* Splitting reference docs into `docs/`. Rejected because a single-binary tool with <400 lines of docs is easier to maintain and search in one `README.md`.

### 2. Accurate Cloudflare & Ingress terminology
Explicitly describe Cloudflare integration as **automatic DNS `A` record management** (`Zone:Read` + `Zone:DNS:Edit`, auto public IPv4 detection, per-route proxy toggle, cleanup on delete), and state that TLS certificates are obtained via standard Let's Encrypt HTTP/TLS challenges using `caddy:2-alpine` (not ACME DNS-01).

*Rationale:* Matches `internal/ingress/cloudflare.go` and `internal/ingress/caddy.go` rather than commit message `3699971` (`DNS-01`).

### 3. Split `updateCmd` and `updateFallbackCmd` in Settings
In `internal/web/update_check.go`:
- Set `updateCmd = "stello upgrade"`.
- Add `updateFallbackCmd = "curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh | sudo bash"`.
In `internal/web/handlers_auth.go`:
- Pass `"UpdateFallbackCmd": updateFallbackCmd` alongside `"UpdateCmd": updateCmd`.
In `internal/web/templates/settings.html`:
- Render `{{.UpdateCmd}}` as the primary copyable code block with Copy button, and add one muted line underneath noting the fallback `{{.UpdateFallbackCmd}}` for older installs without `stello upgrade`.

*Rationale:* Operators running current releases get the clean `stello upgrade` command with automatic rollback, while operators still on pre-`stello upgrade` versions aren't stranded. Using the `refs/heads/master` URL matches `cmd/stello/cli.go` and `README.md`.

### 4. Tests
In `internal/web/update_check_test.go`, add a focused handler test verifying that `GET /settings` with an authenticated user, `cfg.Version = "v1.3.5"`, and a stubbed release server returning `v1.4.0` renders `stello upgrade` and the canonical `refs/heads/master/deploy/update.sh` fallback URL (and omits both when already up to date).

## Risks / Trade-offs

- **Risk:** `<details>` tags in GitHub-flavored Markdown can slightly hurt Ctrl+F when collapsed in some viewers (though GitHub expands/searches fine in modern browsers) → **Mitigation:** Only collapse genuinely secondary reference tables (e.g., full installer flags, Docker run details, env var reference), keeping Quickstart, How It Works, Architecture, Updating, and Compose guidelines open.
- **Risk:** `shields.io` badges depend on external HTTP requests when viewing on GitHub → **Mitigation:** Use standard, reliable GitHub/Go/MIT shields.io endpoints with clear alt text; no local assets required.
- **Risk:** Exact UI labels can drift again in future changes → **Mitigation:** Verify every label referenced in `README.md` against `internal/web/templates/` during apply.
- **Risk:** Inline `onclick="copyText('{{.UpdateCmd}}', this)"` in `settings.html` → **Mitigation:** `stello upgrade` contains no quotes or special characters; keep the fallback command as plain `<code>` text (or also safely copyable) without escaping hazards.
