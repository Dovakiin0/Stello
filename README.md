<p align="center">
  <img src="bg.jpeg" alt="Stello" width="760">
</p>

# Stello

Lightweight, single-binary Docker Compose GitOps & secrets deployment dashboard written in Go. Designed for low-resource servers.

## Features

- **Single Binary + SQLite (WAL):** No external database, no Node/React frontend build, minimal RAM footprint.
- **Single Infra Repo + Auto-Discovery:** Connect one Git infrastructure repository as your single source of truth; Stello automatically scans for every `*compose*.yml` application on connect and on subsequent pushes.
- **ArgoCD-style Selective Sync:** Tracks a deterministic SHA-256 hash of each project's Compose files and secrets. Changing one app's `docker-compose.yml` or secrets only redeploys that app.
- **Git Webhooks + Polling:** Supports GitHub (`X-Hub-Signature-256`), Gitea (`X-Gitea-Signature`), and GitLab (`X-Gitlab-Token`) at `POST /webhooks/git` plus lightweight `git ls-remote` polling.
- **In-Memory Per-Project Secrets (Dopbase-style):** Encrypted at rest with AES-256-GCM in SQLite. At deploy time, secrets are injected strictly into that project's `docker-compose.yml` services via `cmd.Env` and an in-memory key-name-only Compose override on `stdin` (`-f -`) — plaintext `.env` files never touch disk, and secrets are scrubbed from deployment logs.
- **Smart Secrets Onboarding:** Detects `${VAR}` references inside your Compose files and highlights missing variables with one-click chips.
- **Live Dashboard & SSE Logs:** Dark developer-tool UI with an expandable/retractable sidebar, live container health (`docker compose ps`), live deployment log streaming over SSE, and container log viewer.
- **Notifications:** Discord webhooks, Telegram bots, and SMTP Email configured directly in the UI.

---

## Install on Linux (systemd — Recommended)

Requires `curl`, `git`, and Docker Engine with the Compose plugin on the server.

### One-line install from GitHub Releases

By default, the installer binds Stello to `127.0.0.1:8080` so the dashboard is not exposed unencrypted on public interfaces. Put it behind an HTTPS reverse proxy (Caddy/Nginx), access it over an SSH tunnel/VPN, or pass `--expose` / `--addr` to bind another interface.

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash
```

Optional overrides (custom port, bind address, or pinned release):

```bash
# Custom localhost port (e.g. 9090 -> 127.0.0.1:9090)
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --port 9090

# Bind all interfaces explicitly (not recommended without a firewall / TLS proxy)
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --expose --port 9090

# Pin release tag + custom bind address
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --addr 127.0.0.1:9090 --version v0.1.0
```

Or install from a locally built binary:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o stello ./cmd/stello
sudo bash deploy/install.sh --port 9090 ./stello
```

To change the bind address or port later, edit `STELLO_ADDR` in `/etc/stello/stello.env` and restart:

```bash
sudo sed -i 's/^STELLO_ADDR=.*/STELLO_ADDR=127.0.0.1:9090/' /etc/stello/stello.env
sudo systemctl restart stello
```

Manage the service:

```bash
sudo systemctl status stello
sudo journalctl -u stello -f
```

### Auto-Update (systemd)

Downloads the latest release binary from GitHub Releases, verifies its SHA-256 checksum, restarts `stello.service`, and automatically rolls back if startup fails (preserving `/var/lib/stello` and `/etc/stello`):

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh | sudo bash
```

Optional flags: `--version v0.2.0` to pin a version, `--force` to reinstall.

### Clean Uninstall (systemd)

Removes the `stello` systemd unit, `/usr/local/bin/stello`, `/etc/stello`, `/var/lib/stello`, and the `stello` system user (deployed application containers are left untouched):

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/uninstall.sh | sudo bash
```

To keep your SQLite database, master key, and cloned repo at `/var/lib/stello`:

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/uninstall.sh | sudo bash -s -- --keep-data
```

---

## Docker & Docker Compose Setup

If you prefer running Stello inside a container instead of systemd:

> **Important:** Mount the data directory at the **exact same path** on both host and container (`/var/lib/stello:/var/lib/stello`). Because Stello talks to the host Docker socket, any relative bind mount inside a deployed `docker-compose.yml` (such as `./nginx.conf:/etc/nginx/nginx.conf`) is resolved by the host Docker daemon using that path.

### Using Docker Compose

```bash
git clone https://github.com/Dovakiin0/Stello.git
cd Stello
sudo mkdir -p /var/lib/stello
docker compose up -d --build

# Or customize port / bind interface (defaults to 127.0.0.1:8080)
STELLO_BIND=0.0.0.0 STELLO_PORT=9090 docker compose up -d --build
```

### Using `docker run`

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

For initial setup on a remote server bound to localhost, forward the port over SSH (`ssh -L 8080:127.0.0.1:8080 user@server`) or put Stello behind an HTTPS reverse proxy first, then open `http://localhost:8080` to create your admin account, connect your infra repo, and configure any required secrets.

### Private Container Registries (GHCR / Docker Hub / GitLab)

To pull private images in your Compose stacks, open **Settings → Container registries** in the Stello dashboard and save your registry credentials (for example `ghcr.io` with your GitHub username and a PAT with `read:packages` scope). Credentials are encrypted with AES-256-GCM in SQLite and injected via an ephemeral `DOCKER_CONFIG` directory during deploys.

---

## Local Development

Requirements: Go 1.26+, `git`, and Docker with the Compose plugin.

```bash
go build -o stello ./cmd/stello
./stello --addr :8080 --data-dir ./data
```

Run tests:

```bash
go vet ./...
go test -count=1 ./...
```

---

## Publishing GitHub Releases

Push a version tag matching `v*` to trigger [`.github/workflows/release.yml`](.github/workflows/release.yml), which tests the codebase, builds static binaries (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`) with `checksums.txt`, and publishes a GitHub Release:

```bash
git tag v0.1.0
git push origin v0.1.0
```

---

## Configuration

| Flag            | Env Var              | Default                         | Description                                                                   |
| --------------- | -------------------- | ------------------------------- | ----------------------------------------------------------------------------- |
| `--addr`        | `STELLO_ADDR`        | `127.0.0.1:8080`                | HTTP listen address                                                           |
| `--data-dir`    | `STELLO_DATA_DIR`    | `./data`                        | Directory for `stello.db`, `master.key`, and cloned repo                      |
| `--base-url`    | `STELLO_BASE_URL`    | _(auto from request)_           | Public base URL displayed for Git webhook endpoints                           |
| `--trust-proxy` | `STELLO_TRUST_PROXY` | `false`                         | Trust `X-Forwarded-Proto` / `X-Forwarded-For` from non-loopback proxy peers   |
| `--version`     | —                    | —                               | Print version and exit                                                        |
| —               | `STELLO_MASTER_KEY`  | _(auto-generated `master.key`)_ | Optional 64-hex-char AES-256 master encryption key                            |

## Security & Operations

- **Docker socket & Git trust boundary:** Stello controls Docker via `/var/run/docker.sock` (via `SupplementaryGroups=docker` under systemd, with `/var/lib/stello` locked to `0700 stello:stello`). Access to the Docker socket and push access to the connected infra Git repo both carry host-equivalent privileges. Only connect trusted repositories and restrict dashboard access.
- **Localhost-first + HTTPS reverse proxy:** Stello binds to `127.0.0.1:8080` by default so plaintext HTTP and the first-boot `/setup` page are never exposed directly on public interfaces. Place Caddy or Nginx in front with TLS (or use an SSH tunnel / Tailscale / WireGuard):
  ```caddyfile
  deploy.example.com {
      reverse_proxy 127.0.0.1:8080
  }
  ```
  ```nginx
  server {
      listen 443 ssl http2;
      server_name deploy.example.com;
      location / {
          proxy_pass http://127.0.0.1:8080;
          proxy_set_header Host $host;
          proxy_set_header X-Forwarded-Proto $scheme;
          proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
          proxy_buffering off; # required for live SSE deploy logs
      }
  }
  ```
  If your reverse proxy runs on a different host/container network (non-loopback), set `STELLO_TRUST_PROXY=true` so `Secure` cookies and rate-limit client IPs use forwarded headers.
- **Backup & Recovery (`stello.db` + `master.key`):** Encrypted secrets, registry tokens, and Git credentials in `/var/lib/stello/stello.db` cannot be decrypted without the AES-256 key in `/var/lib/stello/master.key` (or `STELLO_MASTER_KEY`). Back up both safely (ideally storing the key separately from DB snapshots):
  ```bash
  sudo sqlite3 /var/lib/stello/stello.db ".backup /tmp/stello-backup.db"
  sudo cp /var/lib/stello/master.key /tmp/stello-master.key
  ```
- **Built-in Web Hardening:** Argon2id password hashing (with timing-equalized unknown-user verification and concurrency cap), atomic single-admin `/setup`, per-IP login rate limiting, SHA-256 hashed `HttpOnly` / `SameSite=Lax` sessions (revoked & rotated on password change), `http.NewCrossOriginProtection` CSRF checks, security headers (`X-Frame-Options: DENY`, `CSP frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`), and fail-closed HMAC/token webhook auth with delivery-ID replay protection (`X-GitHub-Delivery`, `X-Gitea-Delivery`, `X-Gitlab-Event-UUID`).

## Infra Repository Layout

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
