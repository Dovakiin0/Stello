<p align="center">
  <img src="bg.jpeg" alt="Stello" width="460">
</p>

# Stello

<p align="center">
  <a href="https://github.com/Dovakiin0/Stello/releases/latest"><img src="https://img.shields.io/github/v/release/Dovakiin0/Stello?sort=semver" alt="Latest release"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Dovakiin0/Stello" alt="MIT License"></a>
</p>

**Stello is all you need — on a fresh VPS or an existing server.**

ArgoCD-style GitOps, Vault-style encrypted secrets, and optional automatic HTTPS ingress in one tiny Go binary with SQLite. Connect **one Git infrastructure repository** and manage your Docker Compose apps, environment secrets, container logs, private registries, domains, and DNS straight from the dashboard — without Kubernetes, external databases, or Node.js overhead.

---

## Quickstart

Pick the setup that matches your server:

| Scenario | Recommended Path | Ports Touched |
| --- | --- | --- |
| Fresh VPS with a domain | [Fresh VPS with Auto-HTTPS](#fresh-vps-with-auto-https) (`--domain`) | `80` / `443` via Caddy |
| Localhost + SSH tunnel (default) | [Installation](#installation) | `127.0.0.1:8080` only |
| Existing reverse proxy / tunnel | [Existing Reverse Proxy](#existing-reverse-proxy) | `127.0.0.1:<port>` only |
| Containerized deployment | [Docker and Docker Compose](#docker-and-docker-compose) | `127.0.0.1:8080` (configurable) |
| Shared hosting / cPanel (no Docker) | [Shared Hosting and cPanel](#shared-hosting-and-cpanel) (`stello-deploy`) | SFTP (`22`) or FTPS/FTP (`21`) |

---

## Installation

Run on a Linux server with `systemd`:

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash
```

What this does automatically:
1. Installs `git`, Docker Engine, and the Docker Compose plugin if missing.
2. Installs Stello as a hardened `systemd` service bound to `127.0.0.1:8080`.
3. Prints a one-time setup token from `/var/lib/stello/setup.token`.

Open the dashboard over an SSH tunnel (`ssh -L 8080:127.0.0.1:8080 user@server` → `http://localhost:8080`), enter the setup token to create your admin account, and connect your infra Git repo.

---

## How It Works

- **Single Binary + SQLite (WAL):** No external database or runtime dependencies. Deployment history automatically trims to the last 10 runs per project.
- **GitOps Auto-Discovery & Selective Sync:** Point Stello at one Git repository. It discovers every `*compose*.yml` app, hashes each project's Compose directory + secrets so only changed apps redeploy, prunes deleted stacks, and auto-heals split services. Trigger syncs via **Webhooks** (`POST /webhooks/git` for GitHub, Gitea, GitLab) or background **Polling**.
- **In-Memory Encrypted Secrets:** Secrets are encrypted at rest with AES-256-GCM in SQLite (`master.key`) and injected via `cmd.Env` + a key-name-only Compose override on `stdin` (`-f -`) — plaintext `.env` files never touch disk. Includes missing `${VAR}` detection, bulk `.env` import, and a JSON toggle editor.
- **Optional Built-in Caddy HTTPS:** Enable **Settings → Ingress (Caddy HTTPS)** to run stock `caddy:2-alpine` on ports `80`/`443` with automatic Let's Encrypt TLS (standard HTTP/TLS challenges). Attach and edit domain routes (including optional per-route custom Caddy directives) under **Project → Domains** without exposing host `ports:`; Caddy routes over `stello_ingress` and checks changes via `caddy validate` before zero-downtime `caddy reload`.
- **Domains & DNS (Cloudflare Auto-DNS):** Manage root zones under **Domains & DNS** (`/domains`). Save a Cloudflare API token (`Zone:Read` + `Zone:DNS:Edit`, encrypted at rest) with automatic public IPv4 detection so attaching or deleting a subdomain automatically upserts or cleans up its DNS `A` record, with a per-route proxy toggle (DNS-only option for mail/non-HTTP services). *(Note: this manages DNS `A` records, not ACME DNS-01 challenges.)*
- **2FA & Passkeys:** Protect the admin account under **Settings → Two-factor authentication** (TOTP with QR setup and 8 recovery codes) and **Settings → Passkeys** (WebAuthn registration and discoverable passkey login).
- **Live Dashboard, Update Check & Cleanup:** Instant app search (`/`), container health + live log viewer, SSE deploy streams, Discord / Telegram / SMTP Email alerts, background GitHub Release checks (sidebar dot + **Settings** banner), and automatic post-deploy cleanup of unused older image tags and dangling layers.

---

## Architecture

```text
                         +---------------------------------+
                         |      Infra Git Repository       |
                         |  (apps/*/docker-compose.yml)    |
                         +----------------+----------------+
                                          |
                                 webhook or polling
                                          |
                                          v
+-----------------+      +---------------------------------+      +------------------+
|  Browser / CLI  +----->|             Stello              +----->|  Cloudflare API  |
| (2FA / Passkey) |      | - SQLite (WAL) + AES-256-GCM    |      | (optional auto   |
+-----------------+      |   vault (master.key)            |      |  DNS A records)  |
                         | - Reconciler + update check     |      +------------------+
                         | - In-memory secret injection    |
                         +---------+---------------+-------+
                                   |               |
                       Unix socket |               | /var/run/docker.sock
                        (optional) |               |
                                   v               v
                    +------------------+   +---------------+
                    |   stello-caddy   |   |  Docker /     |
                    | (caddy:2-alpine) +-->|  Compose Apps |
                    |   ports 80/443   |   +---------------+
                    +------------------+     stello_ingress
```

---

## Updating

On Linux `systemd` installations:

```bash
stello upgrade
```

This fetches the latest GitHub Release, verifies its SHA-256 checksum, restarts `stello.service`, and automatically rolls back if startup fails (preserving `/var/lib/stello` and `/etc/stello`).

Optional flags and CLI subcommands:

```bash
stello upgrade --version v1.5.0   # -v: pin a specific release tag
stello upgrade --force            # -f: reinstall even if already on target version
stello upgrade --allow-unverified # skip checksum check if checksums.txt is unavailable
stello version                    # print version and exit
stello help                       # show full CLI usage and server flags
```

`stello upgrade` supports Linux `systemd` installations only and honors `STELLO_REPO` and `STELLO_VERSION`. On older installs that do not yet include `stello upgrade`, run the updater script directly:

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh | sudo bash
```

---

## Infra Folder Structure

Use standard `docker-compose.yml` files — no custom manifest format required:

```text
infra-repo/
├── apps/
│   ├── api/
│   │   ├── docker-compose.yml
│   │   └── nginx.conf
│   └── web/
│       └── docker-compose.yml
```

---

## Docker Compose Example

```yaml
services:
  api:
    image: ghcr.io/example/api:latest
    restart: unless-stopped
    environment:
      - HOSTNAME=0.0.0.0
      - PORT=8080
      - DATABASE_URL=${DATABASE_URL}
      - API_SECRET=${API_SECRET}
    volumes:
      - api-data:/data
    networks:
      - app-net

volumes:
  api-data:

networks:
  app-net:
    external: true
```

Key guidelines:
- **Secrets without `.env` files:** Reference `${VAR}` in `environment:` and add values in **Project → Secrets**. Stello injects them in memory and never writes `.env` files to disk.
- **Omit `ports:` for HTTP/HTTPS apps:** When using built-in Caddy Ingress (**Project → Domains**), Stello joins the service to `stello_ingress` and routes directly to its internal container port, keeping services off your public VPS IP.
- **Bind `0.0.0.0` inside the container:** Services listening only on `127.0.0.1` inside a container cannot be reached by `stello-caddy`.
- **When to keep `ports:`:** Keep `ports:` only for non-HTTP protocols (e.g. `25`, `465`, `587`, `993`) or host-local access (`127.0.0.1:5432:5432`).

---

## Shared Hosting and cPanel

For shared hosting / cPanel without Docker, use the standalone **`stello-deploy`** CLI binary (zero SQLite/server dependencies) from GitHub Actions or your local machine. It is app-agnostic: it transfers only changed files using a remote SHA-256 manifest (`<dest>/.htstello-sync.json`, whose `.ht` prefix is blocked from HTTP by Apache and LiteSpeed even inside `public_html`).

```bash
# Or install directly with Go (requires Go 1.26+)
go install github.com/Dovakiin0/Stello/v2/cmd/stello-deploy@latest
```

```yaml
concurrency:
  group: deploy-cpanel-${{ github.ref }}
  cancel-in-progress: false

steps:
  - name: Download stello-deploy
    run: |
      curl -fsSL https://github.com/Dovakiin0/Stello/releases/latest/download/stello-deploy-linux-amd64 -o /usr/local/bin/stello-deploy
      chmod +x /usr/local/bin/stello-deploy

  - name: Deploy Next.js standalone to cPanel
    env:
      STELLO_HOST: ${{ secrets.CPANEL_HOST }}
      STELLO_USER: ${{ secrets.CPANEL_USER }}
      STELLO_SSH_KEY: ${{ secrets.CPANEL_SSH_KEY }}
    run: stello-deploy ./.next/standalone /home/user/app --exclude node_modules --delete --restart
```

- **Env vars:** `STELLO_HOST` (required), `STELLO_USER` (required), `STELLO_SSH_KEY` (inline PEM or key file path for SFTP), `STELLO_PASSWORD` (FTPS/FTP, or SFTP password fallback), optional `STELLO_PORT` (defaults: `22` sftp, `21` ftps/ftp), optional `STELLO_HOST_KEY` (pins SSH host key when set; skips host-key prompt with a notice when unset).
- **Flags:** `--protocol sftp|ftps|ftp` (default `sftp`), repeatable `--exclude <glob>` (protects both upload and remote delete, e.g. cPanel's `node_modules` symlink), `--delete` (removes only files previously tracked in `.htstello-sync.json`, leaving untracked uploads/`.env`/`.htaccess` alone), `--restart` (writes a UTC timestamp to `<dest>/tmp/restart.txt` for Passenger), `--dry-run`, `--version`, `--help`.
- **Keep `concurrency:` enabled** in GitHub Actions so two deploys do not race on `.htstello-sync.json`. Dotfiles (`.next/`, `.htaccess`) are included by default while `.git` and `.htstello-sync.json` are always skipped.

---

## Advanced

### Fresh VPS with Auto-HTTPS

Point a DNS `A`/`AAAA` record (e.g. `ops.example.com`) to your server with ports `80` and `443` open, then pass `--domain`:

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --domain ops.example.com
```

This starts built-in Caddy (`caddy:2-alpine`) on ports `80`/`443` with automatic Let's Encrypt HTTPS proxying to Stello over a private Unix socket, so you can open `https://ops.example.com` immediately.

---

### Existing Reverse Proxy

Built-in Caddy Ingress is **disabled by default**, so Stello never touches ports `80`/`443`. Install on localhost (optionally passing `--port 9090` if `8080` is taken, or `--skip-docker` if Docker is already managed):

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --port 9090
```

Then proxy to `127.0.0.1:8080` (or your custom port):

**Caddy:**
```caddyfile
ops.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

**Nginx:**
```nginx
server {
    listen 443 ssl http2;
    server_name ops.example.com;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_buffering off; # required for live SSE deploy logs
    }
}
```

**Cloudflare Tunnel:** Point the hostname service to `http://127.0.0.1:8080`. If `cloudflared` runs outside host loopback, set `STELLO_TRUST_PROXY=true` in `/etc/stello/stello.env` and run `sudo systemctl restart stello`.

---

<details>
<summary><strong>Installer Options, Service Management &amp; Uninstall</strong></summary>

Supported `deploy/install.sh` flags:

| Flag | Description |
| --- | --- |
| `--port`, `-p <1-65535>` | Custom listen port (default `8080`) |
| `--addr`, `-a <host:port>` | Explicit listen address |
| `--expose` | Bind `0.0.0.0` (not recommended without a firewall / TLS proxy) |
| `--domain`, `-d <fqdn>` | Enable built-in Caddy HTTPS ingress for the dashboard on first boot |
| `--version`, `-v <tag>` | Pin a specific GitHub Release tag (default `latest`) |
| `--skip-docker` | Skip automatic Docker Engine + Compose plugin installation |
| `--allow-unverified` | Skip SHA-256 verification if `checksums.txt` is unavailable |
| `--help`, `-h` | Show installer usage |

Examples:

```bash
# Custom localhost port (127.0.0.1:9090)
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --port 9090

# Pin a specific release + skip automatic Docker installation
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --version v1.4.5 --skip-docker

# Install from a locally built binary
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o stello ./cmd/stello
sudo bash deploy/install.sh --port 9090 ./stello
```

Change bind address or port later in `/etc/stello/stello.env`:

```bash
sudo sed -i 's/^STELLO_ADDR=.*/STELLO_ADDR=127.0.0.1:9090/' /etc/stello/stello.env
sudo systemctl restart stello
```

Service management:

```bash
sudo systemctl status stello
sudo journalctl -u stello -f
```

Clean uninstall (removes `stello.service`, `stello-caddy`, `/usr/local/bin/stello`, `/etc/stello`, `/var/lib/stello`, and the `stello` user while leaving deployed app containers untouched):

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/uninstall.sh | sudo bash

# Or keep /var/lib/stello (SQLite database, master key, cloned repo):
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/uninstall.sh | sudo bash -s -- --keep-data
```

</details>

---

### Docker and Docker Compose

<details>
<summary><strong>Run Stello in Docker / Docker Compose</strong></summary>

> **Important:** Mount the data directory at the **exact same path** on both host and container (`/var/lib/stello:/var/lib/stello`). Because Stello talks to the host Docker socket, any relative bind mount inside a deployed `docker-compose.yml` (such as `./nginx.conf:/etc/nginx/nginx.conf`) is resolved by the host Docker daemon using that path.

**Using Docker Compose:**

```bash
git clone https://github.com/Dovakiin0/Stello.git
cd Stello
sudo mkdir -p /var/lib/stello
docker compose up -d --build

# Or customize port / bind interface (defaults to 127.0.0.1:8080)
STELLO_BIND=0.0.0.0 STELLO_PORT=9090 docker compose up -d --build
```

**Using `docker run`:**

```bash
sudo mkdir -p /var/lib/stello
docker build -t stello:latest .
docker run -d \
  --name stello \
  --restart unless-stopped \
  -p 127.0.0.1:8080:8080 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /var/lib/stello:/var/lib/stello \
  stello:latest
```

</details>

---

<details>
<summary><strong>Private Registries, Static Sites &amp; Custom Caddyfile Blocks</strong></summary>

**Private Container Registries (GHCR / Docker Hub / GitLab):**  
Open **Settings → Container registries** in the dashboard and save your credentials (for example `ghcr.io` with your GitHub username and a PAT with `read:packages`). Credentials stay encrypted in SQLite and are injected ephemerally via `DOCKER_CONFIG` during deploys.

**Static Sites &amp; Host Systemd Services:**  
Place static files under `/var/lib/stello/caddy/www` (mounted read-only at `/srv/www` inside Caddy) and proxy host/systemd services with `host.docker.internal:<port>` via **Settings → Ingress (Caddy HTTPS) → Advanced Caddyfile customization** (**Global options** and **Extra custom Caddyfile blocks**). Per-route directives can also be added directly inside **Project → Domains → Custom Caddy directives (optional)**.

</details>

---

<details>
<summary><strong>Configuration Reference</strong></summary>

**Server flags &amp; environment variables:**

| Flag | Env Var | Default | Description |
| --- | --- | --- | --- |
| `--addr` | `STELLO_ADDR` | `127.0.0.1:8080` | HTTP listen address |
| `--data-dir` | `STELLO_DATA_DIR` | `./data` | Directory for `stello.db`, `master.key`, cloned repo, and Caddy state |
| `--base-url` | `STELLO_BASE_URL` | _(auto from request)_ | Public base URL displayed for Git webhook endpoints |
| `--ingress-domain` | `STELLO_INGRESS_DOMAIN` | — | Optional dashboard domain to enable built-in Caddy HTTPS ingress on first run |
| `--trust-proxy` | `STELLO_TRUST_PROXY` | `false` | Trust `X-Forwarded-Proto` / `X-Forwarded-For` from non-loopback proxy peers |
| `--version` | — | — | Print version and exit |
| — | `STELLO_MASTER_KEY` | _(auto-generated `master.key`)_ | Optional 64-hex-char AES-256 master encryption key |
| — | `STELLO_SETUP_TOKEN` | _(auto-generated `setup.token`)_ | Optional override for the one-time first-boot admin setup token |

**Installer, updater &amp; Docker Compose environment variables:**

| Env Var | Used By | Default | Description |
| --- | --- | --- | --- |
| `STELLO_REPO` | `install.sh`, `update.sh`, `stello upgrade` | `Dovakiin0/Stello` | GitHub `owner/repo` source for releases and scripts |
| `STELLO_VERSION` | `install.sh`, `update.sh`, `stello upgrade` | `latest` | Target release tag (e.g. `v1.5.0`) |
| `STELLO_DOMAIN` | `install.sh` | — | Equivalent to `--domain` |
| `STELLO_BIND` | `docker-compose.yml` | `127.0.0.1` | Host interface bound for port publishing |
| `STELLO_PORT` | `install.sh`, `docker-compose.yml` | `8080` | Host listen / published port |

</details>

---

### Security & Operations

- **Docker socket & Git trust boundary:** Stello controls Docker via `/var/run/docker.sock` (`SupplementaryGroups=docker` under systemd, `/var/lib/stello` locked to `0700 stello:stello`). Access to the Docker socket and push access to the connected infra Git repo both carry host-equivalent privileges.
- **Localhost-first + HTTPS:** Stello binds to `127.0.0.1:8080` by default so plaintext HTTP and `/setup` are never exposed publicly. Use built-in Caddy Ingress, an external TLS proxy, or an SSH/VPN tunnel.
- **Authentication & MFA:** Argon2id password hashing (with timing-equalized unknown-user verification and concurrency cap), atomic single-admin `/setup`, optional **TOTP 2FA** (with 8 one-time recovery codes), optional **WebAuthn Passkeys** (including discoverable login), per-IP login rate limiting, and SHA-256 hashed `HttpOnly` / `SameSite=Lax` sessions (revoked & rotated on password change).
- **Web & Webhook Hardening:** `http.NewCrossOriginProtection` CSRF checks, security headers (`X-Frame-Options: DENY`, `CSP frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`), and fail-closed HMAC/token webhook auth with delivery-ID replay protection (`X-GitHub-Delivery`, `X-Gitea-Delivery`, `X-Gitlab-Event-UUID`).
- **Backup & Recovery (`stello.db` + `master.key`):** Encrypted secrets, registry tokens, Cloudflare API tokens, TOTP secrets, and Git credentials in `/var/lib/stello/stello.db` cannot be decrypted without `/var/lib/stello/master.key` (or `STELLO_MASTER_KEY`):
  ```bash
  sudo sqlite3 /var/lib/stello/stello.db ".backup /tmp/stello-backup.db"
  sudo cp /var/lib/stello/master.key /tmp/stello-master.key
  ```

---

<details>
<summary><strong>Local Development &amp; Releases</strong></summary>

Requirements: Go 1.26+ (`go.mod` targets `go 1.26.9`), `git`, and Docker with the Compose plugin.

```bash
go build -o stello ./cmd/stello
./stello --addr 127.0.0.1:8080 --data-dir ./data
```

Run checks:

```bash
go vet ./...
go test -count=1 ./...
```

Push a `v*` tag to trigger [`.github/workflows/release.yml`](.github/workflows/release.yml), which tests, cross-compiles static binaries (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`) with `checksums.txt`, and publishes a GitHub Release:

```bash
git tag v1.5.0
git push origin v1.5.0
```

</details>

---

## Contributing & License

Issues and pull requests are welcome on [GitHub](https://github.com/Dovakiin0/Stello).  
Released under the [MIT License](LICENSE) — © 2026 Bishal Subedi.
