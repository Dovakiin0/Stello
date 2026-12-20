<p align="center">
  <img src="bg.jpeg" alt="Stello" width="460">
</p>

# Stello

**Stello is all you need — on a fresh VPS or an existing server.**

ArgoCD-style GitOps, Vault-style encrypted secrets, and optional automatic HTTPS ingress in one tiny Go binary with SQLite. Connect **one Git infrastructure repository** and manage your Docker Compose apps, environment secrets, container logs, private registries, and domains straight from the dashboard — without Kubernetes, external databases, or Node.js overhead.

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

Open the dashboard over an SSH tunnel (`ssh -L 8080:127.0.0.1:8080 user@server` → `http://localhost:8080`), enter the setup token to create your admin account, and connect your infra Git repo. To expose Stello with HTTPS directly or run behind an existing proxy, see [Advanced](#advanced).

---

## How to Update

```bash
stello upgrade
```

This fetches the latest GitHub Release, verifies its SHA-256 checksum, restarts `stello.service`, and automatically rolls back if startup fails (preserving `/var/lib/stello` and `/etc/stello`).

Optional flags:

```bash
stello upgrade --version v1.5.0   # Pin a specific release tag
stello upgrade --force            # Reinstall even if already on target version
```

---

## How It Works

- **Single Binary + SQLite (WAL):** No external database or runtime dependencies. Deployment history automatically trims to the last 10 runs per project.
- **GitOps Auto-Discovery & Selective Sync:** Point Stello at one Git repository. It discovers every `*compose*.yml` app, hashes each project's Compose directory + secrets so only changed apps redeploy, prunes deleted stacks, and auto-heals split services. Trigger syncs via **Webhooks** (`POST /webhooks/git` for GitHub, Gitea, GitLab) or background **Polling**.
- **In-Memory Encrypted Secrets:** Secrets are encrypted at rest with AES-256-GCM in SQLite (`master.key`) and injected via `cmd.Env` + a key-name-only Compose override on `stdin` (`-f -`) — plaintext `.env` files never touch disk. Includes missing `${VAR}` detection, bulk `.env` import, and a JSON toggle editor.
- **Optional Built-in Caddy HTTPS:** Enable **Settings → Ingress (Caddy HTTPS)** to run `caddy:2-alpine` on ports `80`/`443` with automatic Let's Encrypt TLS. Attach domains per app under **Project → Domains** without exposing host `ports:` (Caddy routes over `stello_ingress`, validated via `caddy validate` before zero-downtime `caddy reload`).
- **Live Dashboard & Cleanup:** Instant app search (`/`), container health + live log viewer, SSE deploy streams, Discord / Telegram / SMTP Email alerts, and automatic post-deploy cleanup of unused older image tags and dangling layers.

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

## Advanced

### Fresh VPS with Auto-HTTPS (`--domain`)

Point a DNS `A`/`AAAA` record (e.g. `ops.example.com`) to your server with ports `80` and `443` open, then pass `--domain`:

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --domain ops.example.com
```

This starts built-in Caddy (`caddy:2-alpine`) on ports `80`/`443` with automatic Let's Encrypt HTTPS proxying to Stello over a private Unix socket, so you can open `https://ops.example.com` immediately.

---

### Using an Existing Reverse Proxy (Caddy / Nginx / Traefik / Cloudflare Tunnel)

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

### Installer Options, Service Management & Uninstall

```bash
# Custom localhost port (127.0.0.1:9090)
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --port 9090

# Bind all interfaces explicitly (not recommended without a firewall / TLS proxy)
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --expose --port 9090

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

Manual update script fallback (if not using `stello upgrade`):

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh | sudo bash
```

Clean uninstall (removes `stello.service`, `stello-caddy`, `/usr/local/bin/stello`, `/etc/stello`, `/var/lib/stello`, and the `stello` user while leaving deployed app containers untouched):

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/uninstall.sh | sudo bash

# Or keep /var/lib/stello (SQLite database, master key, cloned repo):
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/uninstall.sh | sudo bash -s -- --keep-data
```

---

### Running Stello in Docker / Docker Compose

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

---

### Private Container Registries (GHCR / Docker Hub / GitLab)

Open **Settings → Container registries** in the dashboard and save your credentials (for example `ghcr.io` with your GitHub username and a PAT with `read:packages`). Credentials stay encrypted in SQLite and are injected ephemerally via `DOCKER_CONFIG` during deploys.

---

### Static Sites & Host Systemd Services

Place static files under `/var/lib/stello/caddy/www` (mounted read-only at `/srv/www` inside Caddy) and proxy host/systemd services with `host.docker.internal:<port>` via **Settings → Ingress → Custom Caddyfile blocks**.

---

### Configuration

| Flag               | Env Var                 | Default                         | Description                                                                   |
| ------------------ | ----------------------- | ------------------------------- | ----------------------------------------------------------------------------- |
| `--addr`           | `STELLO_ADDR`           | `127.0.0.1:8080`                | HTTP listen address                                                           |
| `--data-dir`       | `STELLO_DATA_DIR`       | `./data`                        | Directory for `stello.db`, `master.key`, cloned repo, and Caddy state         |
| `--base-url`       | `STELLO_BASE_URL`       | _(auto from request)_           | Public base URL displayed for Git webhook endpoints                           |
| `--ingress-domain` | `STELLO_INGRESS_DOMAIN` | —                               | Optional dashboard domain to enable built-in Caddy HTTPS ingress on first run |
| `--trust-proxy`    | `STELLO_TRUST_PROXY`    | `false`                         | Trust `X-Forwarded-Proto` / `X-Forwarded-For` from non-loopback proxy peers   |
| `--version`        | —                       | —                               | Print version and exit                                                        |
| —                  | `STELLO_MASTER_KEY`     | _(auto-generated `master.key`)_ | Optional 64-hex-char AES-256 master encryption key                            |
| —                  | `STELLO_SETUP_TOKEN`    | _(auto-generated `setup.token`)_| Optional override for the one-time first-boot admin setup token               |

---

### Security & Operations

- **Docker socket & Git trust boundary:** Stello controls Docker via `/var/run/docker.sock` (`SupplementaryGroups=docker` under systemd, `/var/lib/stello` locked to `0700 stello:stello`). Access to the Docker socket and push access to the connected infra Git repo both carry host-equivalent privileges.
- **Localhost-first + HTTPS:** Stello binds to `127.0.0.1:8080` by default so plaintext HTTP and `/setup` are never exposed publicly. Use built-in Caddy Ingress, an external TLS proxy, or an SSH/VPN tunnel.
- **Backup & Recovery (`stello.db` + `master.key`):** Encrypted secrets, registry tokens, and Git credentials in `/var/lib/stello/stello.db` cannot be decrypted without `/var/lib/stello/master.key` (or `STELLO_MASTER_KEY`):
  ```bash
  sudo sqlite3 /var/lib/stello/stello.db ".backup /tmp/stello-backup.db"
  sudo cp /var/lib/stello/master.key /tmp/stello-master.key
  ```
- **Built-in Web Hardening:** Argon2id password hashing (with timing-equalized unknown-user verification and concurrency cap), atomic single-admin `/setup`, per-IP login rate limiting, SHA-256 hashed `HttpOnly` / `SameSite=Lax` sessions (revoked & rotated on password change), `http.NewCrossOriginProtection` CSRF checks, security headers (`X-Frame-Options: DENY`, `CSP frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`), and fail-closed HMAC/token webhook auth with delivery-ID replay protection (`X-GitHub-Delivery`, `X-Gitea-Delivery`, `X-Gitlab-Event-UUID`).

---

### Local Development & Releases

Requirements: Go 1.26+, `git`, and Docker with the Compose plugin.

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
