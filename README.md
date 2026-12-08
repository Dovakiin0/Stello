<p align="center">
  <img src="bg.jpeg" alt="Stello" width="760">
</p>

# Stello

**Stello is all you need — on a fresh VPS or an existing server.**

ArgoCD-style GitOps, Vault-style encrypted secrets, and optional automatic HTTPS ingress in one tiny Go binary with SQLite. Connect **one Git infrastructure repository** and manage your Docker Compose apps, environment secrets, container logs, private registries, and domains straight from the dashboard — without Kubernetes, external databases, or Node.js overhead.

---

## Quick Start: Pick Your Server Setup

### Option 1: Fresh Server (Under 20 Seconds)

Blank Linux VPS with nothing installed yet (no Git, no Docker, no reverse proxy):

1. Point a DNS `A`/`AAAA` record (e.g. `ops.example.com`) to your server IP and make sure ports `80` and `443` are open.
2. Run one command:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --domain ops.example.com
   ```

   What happens automatically:
   - Installs `git`, Docker Engine, and the Docker Compose plugin if missing.
   - Installs Stello as a hardened `systemd` service bound to `127.0.0.1:8080`.
   - Starts built-in Caddy (`caddy:2-alpine`) on ports `80`/`443` with automatic Let's Encrypt HTTPS proxying to Stello over a private Unix socket.
   - Prints a one-time first-boot setup token from `/var/lib/stello/setup.token`.

3. Open **`https://ops.example.com`**, enter the setup token to create your admin account, connect your infra Git repo, and attach secrets + subdomains to your apps directly from the dashboard.

---

### Option 2: Existing Server — Without a Reverse Proxy

Already have Docker and apps running, and ports `80`/`443` are free:

- Run the same command to keep existing Docker setup intact and immediately bring up HTTPS for Stello:

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --domain ops.example.com
  ```

- **Or** install without `--domain` first, open the dashboard over an SSH tunnel (`ssh -L 8080:127.0.0.1:8080 user@server`), and enable **Settings → Ingress (Caddy HTTPS)** whenever you're ready:

  ```bash
  curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash
  ```

- Once Caddy Ingress is enabled, open any application's **Domains** tab to point `api.example.com` or `app.example.com` at any Compose service + internal container port — your `docker-compose.yml` files don't even need host `ports:`, and you can add custom Caddyfile directives (checked with `caddy validate` before zero-downtime `caddy reload`).

---

### Option 3: Existing Server — With Your Own Reverse Proxy (Nginx / Caddy / Traefik / Cloudflare Tunnel)

Already running Nginx, Caddy, Traefik, or Cloudflare Tunnel on ports `80`/`443`:

1. Built-in Caddy Ingress is **disabled by default**, so Stello never touches ports `80`/`443`. Install Stello on localhost (pass `--port 9090` if port `8080` is already in use, or `--skip-docker` if you prefer managing Docker yourself):

   ```bash
   curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash
   # Or on a custom port:
   curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/install.sh | sudo bash -s -- --port 9090
   ```

2. Point your existing proxy to `127.0.0.1:8080` (or your custom port):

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

   **Cloudflare Tunnel:** Point the hostname service to `http://127.0.0.1:8080` (and set `STELLO_TRUST_PROXY=true` in `/etc/stello/stello.env` if `cloudflared` runs outside host loopback, then `sudo systemctl restart stello`).

---

## Features

- **Single Binary + SQLite (WAL):** No external database, no Node/React build step, minimal RAM/CPU footprint (deployment history automatically trims to the last 10 runs per project).
- **Single Infra Repo + Auto-Discovery & Auto-Prune:** Connect one Git repository as your source of truth; Stello auto-discovers every `*compose*.yml` app, prunes deleted stacks cleanly, and auto-heals split services.
- **ArgoCD-style Selective Sync & Webhook/Polling Switch:** Hashes each project's Compose directory + secrets so only changed apps redeploy. Toggle directly between **Webhook** (GitHub, Gitea, GitLab at `POST /webhooks/git`) and background **Polling**.
- **In-Memory Per-Project Secrets (Vault-style):** Encrypted at rest with AES-256-GCM in SQLite and injected via `cmd.Env` + key-name-only Compose override on `stdin` (`-f -`) — plaintext `.env` files never touch disk. Includes missing `${VAR}` detection, bulk `.env` import, and a Vault-style **JSON toggle editor**.
- **Optional Built-in Caddy HTTPS Ingress:** Opt-in `caddy:2-alpine` ingress on ports `80`/`443` with automatic Let's Encrypt TLS, per-app **Domains** tab (no host `ports:` needed via `stello_ingress`), safe `caddy validate` checks, zero-downtime `caddy reload`, and advanced global/raw Caddyfile editing.
- **Automatic Post-Deploy Image Cleanup:** Removes unused older tags (such as previous commit-SHA tags) for deployed project images and dangling layers without touching any in-use or unrelated images.
- **Private Container Registries:** Save encrypted `ghcr.io`, `docker.io`, or GitLab registry credentials under **Settings** — injected ephemerally via `DOCKER_CONFIG` during deploys.
- **Live Dashboard & Notifications:** Instant app search (`/` shortcut), status filters, live container health + log viewer, SSE deployment streams, GitHub release update check in Settings, and Discord / Telegram / SMTP Email alerts.

---

## Installer Options, Updates & Uninstall (systemd)

### Installer flags & local binary installs

```bash
# Fresh server with custom localhost port (127.0.0.1:9090)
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

### Auto-Update

Downloads the latest release binary from GitHub Releases, verifies its SHA-256 checksum, restarts `stello.service`, and automatically rolls back if startup fails (preserving `/var/lib/stello` and `/etc/stello`):

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh | sudo bash
```

Optional flags: `--version v1.4.5` to pin a version, `--force` to reinstall.

### Clean Uninstall

Removes `stello.service`, the `stello-caddy` ingress container (if present), `/usr/local/bin/stello`, `/etc/stello`, `/var/lib/stello`, and the `stello` system user (deployed application containers are left untouched):

```bash
curl -fsSL https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/uninstall.sh | sudo bash
```

Keep your SQLite database, master key, and cloned repo at `/var/lib/stello`:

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

---

## Private Container Registries (GHCR / Docker Hub / GitLab)

To pull private images in your Compose stacks, open **Settings → Container registries** in the Stello dashboard and save your credentials (for example `ghcr.io` with your GitHub username and a PAT with `read:packages`). Credentials stay encrypted in SQLite and are injected via an ephemeral `DOCKER_CONFIG` directory during deploys.

---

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

## Writing a `docker-compose.yml` for Stello

Because Stello manages TLS routing and runtime secrets in memory, most HTTP apps only need a short, minimal Compose file:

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
- **Omit `ports:` for HTTP/HTTPS apps:** When you attach a domain in **Project → Domains**, Stello automatically joins the service to `stello_ingress` and routes Caddy directly to its internal container port. Omitting `ports:` keeps your services unexposed on your public VPS IP.
- **Bind `0.0.0.0` inside the container:** Services listening only on `127.0.0.1` inside a container cannot be reached by `stello-caddy`. Binding `0.0.0.0` with no `ports:` mapping remains private inside Docker.
- **When to keep `ports:`:** Keep `ports:` only for non-HTTP protocols (for example SMTP/IMAP `25`, `465`, `587`, `993`) or host-local CLI access (`127.0.0.1:5432:5432`, never bare `5432:5432`).
- **Secrets without `.env` files:** Reference `${VAR}` in `environment:` and add the values in **Project → Secrets**. Stello injects them only into `docker compose up`'s memory and never writes `.env` files to disk.
- **Static sites & systemd services:** Place static files under `/var/lib/stello/caddy/www` (mounted read-only at `/srv/www` inside Caddy) and proxy host/systemd services with `host.docker.internal:<port>` via **Settings → Ingress → Custom Caddyfile blocks**.

---

## Configuration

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

## Security & Operations

- **Docker socket & Git trust boundary:** Stello controls Docker via `/var/run/docker.sock` (via `SupplementaryGroups=docker` under systemd, with `/var/lib/stello` locked to `0700 stello:stello`). Access to the Docker socket and push access to the connected infra Git repo both carry host-equivalent privileges. Only connect trusted repositories and restrict dashboard access.
- **Localhost-first + HTTPS:** Stello binds to `127.0.0.1:8080` by default so plaintext HTTP and `/setup` are never exposed on public interfaces. Use built-in Caddy Ingress (`--domain` / **Settings → Ingress**), an external TLS proxy, or an SSH/VPN tunnel. If an external reverse proxy connects from a non-loopback address (for example a bridge container), set `STELLO_TRUST_PROXY=true`.
- **Backup & Recovery (`stello.db` + `master.key`):** Encrypted secrets, registry tokens, and Git credentials in `/var/lib/stello/stello.db` cannot be decrypted without `/var/lib/stello/master.key` (or `STELLO_MASTER_KEY`). Back up both safely:
  ```bash
  sudo sqlite3 /var/lib/stello/stello.db ".backup /tmp/stello-backup.db"
  sudo cp /var/lib/stello/master.key /tmp/stello-master.key
  ```
- **Built-in Web Hardening:** Argon2id password hashing (with timing-equalized unknown-user verification and concurrency cap), atomic single-admin `/setup`, per-IP login rate limiting, SHA-256 hashed `HttpOnly` / `SameSite=Lax` sessions (revoked & rotated on password change), `http.NewCrossOriginProtection` CSRF checks, security headers (`X-Frame-Options: DENY`, `CSP frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`), and fail-closed HMAC/token webhook auth with delivery-ID replay protection (`X-GitHub-Delivery`, `X-Gitea-Delivery`, `X-Gitlab-Event-UUID`).

---

## Local Development

Requirements: Go 1.26+, `git`, and Docker with the Compose plugin.

```bash
go build -o stello ./cmd/stello
./stello --addr 127.0.0.1:8080 --data-dir ./data
```

Run tests:

```bash
go vet ./...
go test -count=1 ./...
```

---

## Publishing GitHub Releases

Push a version tag matching `v*` to trigger [`.github/workflows/release.yml`](.github/workflows/release.yml), which runs all tests, cross-compiles static binaries (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`) with `checksums.txt`, and publishes a GitHub Release:

```bash
git tag v1.5.0
git push origin v1.5.0
```
