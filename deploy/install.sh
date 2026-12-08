#!/usr/bin/env bash
set -euo pipefail

REPO="${STELLO_REPO:-Dovakiin0/Stello}"
VERSION="${STELLO_VERSION:-latest}"
LISTEN_ADDR="${STELLO_ADDR:-}"
LISTEN_PORT="${STELLO_PORT:-}"
BIND_HOST="127.0.0.1"
ADDR_EXPLICIT=false
SKIP_DOCKER=false
ALLOW_UNVERIFIED=false
INGRESS_DOMAIN="${STELLO_DOMAIN:-}"
LOCAL_BIN=""

if [[ -n "$LISTEN_ADDR" || -n "$LISTEN_PORT" ]]; then
  ADDR_EXPLICIT=true
fi

while [[ $# -gt 0 ]]; do
  case "$1" in
    --port|-p)
      [[ $# -ge 2 ]] || { echo "Missing value for $1"; exit 1; }
      LISTEN_PORT="$2"
      ADDR_EXPLICIT=true
      shift 2
      ;;
    --addr|-a)
      [[ $# -ge 2 ]] || { echo "Missing value for $1"; exit 1; }
      LISTEN_ADDR="$2"
      ADDR_EXPLICIT=true
      shift 2
      ;;
    --expose)
      BIND_HOST="0.0.0.0"
      shift
      ;;
    --domain|-d)
      [[ $# -ge 2 ]] || { echo "Missing value for $1"; exit 1; }
      INGRESS_DOMAIN="$2"
      shift 2
      ;;
    --skip-docker)
      SKIP_DOCKER=true
      shift
      ;;
    --allow-unverified)
      ALLOW_UNVERIFIED=true
      shift
      ;;
    --version|-v)
      [[ $# -ge 2 ]] || { echo "Missing value for $1"; exit 1; }
      VERSION="$2"
      shift 2
      ;;
    --help|-h)
      echo "Usage: install.sh [--port <1-65535>] [--addr <host:port>] [--expose] [--domain <fqdn>] [--skip-docker] [--allow-unverified] [--version <tag>] [local-binary]"
      exit 0
      ;;
    -*)
      echo "Unknown option: $1"
      exit 1
      ;;
    *)
      LOCAL_BIN="$1"
      shift
      ;;
  esac
done

if [[ -n "$LISTEN_PORT" ]]; then
  if ! [[ "$LISTEN_PORT" =~ ^[0-9]+$ ]] || (( LISTEN_PORT < 1 || LISTEN_PORT > 65535 )); then
    echo "Invalid port: $LISTEN_PORT (must be 1..65535)"
    exit 1
  fi
  if [[ -z "$LISTEN_ADDR" ]]; then
    LISTEN_ADDR="${BIND_HOST}:${LISTEN_PORT}"
  fi
fi

if [[ -z "$LISTEN_ADDR" ]]; then
  LISTEN_ADDR="${BIND_HOST}:8080"
fi

if [[ -n "$INGRESS_DOMAIN" ]]; then
  if ! [[ "$INGRESS_DOMAIN" =~ ^[A-Za-z0-9._:-]+$ ]]; then
    echo "Invalid domain: $INGRESS_DOMAIN"
    exit 1
  fi
fi

if [[ $EUID -ne 0 ]]; then
  echo "Please run as root (e.g. curl ... | sudo bash or sudo bash $0)"
  exit 1
fi

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "Systemd installer supports Linux only."
  exit 1
fi

if ! command -v systemctl >/dev/null 2>&1; then
  echo "systemctl not found. Use Docker Compose instead (see README.md)."
  exit 1
fi

install_pkg() {
  local pkg="$1"
  if command -v apt-get >/dev/null 2>&1; then
    DEBIAN_FRONTEND=noninteractive apt-get update -y >/dev/null 2>&1 || true
    DEBIAN_FRONTEND=noninteractive apt-get install -y "$pkg"
  elif command -v dnf >/dev/null 2>&1; then
    dnf install -y "$pkg"
  elif command -v yum >/dev/null 2>&1; then
    yum install -y "$pkg"
  elif command -v apk >/dev/null 2>&1; then
    apk add --no-cache "$pkg"
  else
    return 1
  fi
}

if ! command -v git >/dev/null 2>&1; then
  echo "git not found — installing git..."
  if ! install_pkg git; then
    echo "Failed to install git automatically. Please install git and re-run."
    exit 1
  fi
fi

if [[ "$SKIP_DOCKER" != "true" ]]; then
  if ! command -v docker >/dev/null 2>&1; then
    echo "Docker not found — installing Docker Engine + Compose plugin..."
    if ! curl -fsSL https://get.docker.com | sh; then
      echo "Failed to install Docker automatically. Install Docker Engine and re-run (or pass --skip-docker)."
      exit 1
    fi
    systemctl enable --now docker || true
  elif ! systemctl is-active --quiet docker 2>/dev/null; then
    systemctl enable --now docker || true
  fi

  if command -v docker >/dev/null 2>&1 && ! docker compose version >/dev/null 2>&1; then
    echo "Docker Compose plugin not found — installing docker-compose-plugin..."
    install_pkg docker-compose-plugin || echo "warning: could not install docker-compose-plugin automatically."
  fi
elif ! command -v docker >/dev/null 2>&1; then
  echo "warning: docker CLI not found (--skip-docker specified)."
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

if [[ -n "$LOCAL_BIN" ]]; then
  if [[ ! -f "$LOCAL_BIN" ]]; then
    echo "Local binary not found at: $LOCAL_BIN"
    exit 1
  fi
  BIN_SRC="$LOCAL_BIN"
else
  case "$(uname -m)" in
    x86_64|amd64)   ARCH="amd64" ;;
    aarch64|arm64)  ARCH="arm64" ;;
    *)
      echo "Unsupported architecture: $(uname -m)"
      exit 1
      ;;
  esac

  ASSET="stello-linux-${ARCH}"
  if [[ "$VERSION" == "latest" ]]; then
    BASE_URL="https://github.com/${REPO}/releases/latest/download"
  else
    BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
  fi

  echo "Downloading ${ASSET} (${VERSION}) from ${REPO}..."
  curl -fsSL "${BASE_URL}/${ASSET}" -o "${TMP_DIR}/${ASSET}"

  if curl -fsSL "${BASE_URL}/checksums.txt" -o "${TMP_DIR}/checksums.txt"; then
    if ! grep -q " ${ASSET}$" "${TMP_DIR}/checksums.txt"; then
      echo "error: ${ASSET} not listed in checksums.txt" >&2
      exit 1
    fi
    (cd "$TMP_DIR" && grep " ${ASSET}$" checksums.txt | sha256sum -c -)
  elif [[ "$ALLOW_UNVERIFIED" == "true" ]]; then
    echo "warning: checksums.txt not found; skipping checksum verification (--allow-unverified)." >&2
  else
    echo "error: could not download checksums.txt; aborting (pass --allow-unverified to bypass)." >&2
    exit 1
  fi

  BIN_SRC="${TMP_DIR}/${ASSET}"
fi

if systemctl is-active --quiet stello 2>/dev/null; then
  echo "Stopping running stello service for upgrade..."
  systemctl stop stello
fi

if ! id -u stello >/dev/null 2>&1; then
  useradd --system --home /var/lib/stello --shell /usr/sbin/nologin stello
fi

DOCKER_SUPP=""
if getent group docker >/dev/null 2>&1; then
  usermod -aG docker stello || true
  DOCKER_SUPP="SupplementaryGroups=docker"
fi

install -d -m 0700 -o stello -g stello /var/lib/stello
install -d -m 0750 -o root -g stello /etc/stello
install -m 0755 "$BIN_SRC" /usr/local/bin/stello

upsert_env_var() {
  local key="$1" val="$2" file="$3"
  if grep -q "^${key}=" "$file"; then
    sed -i "s|^${key}=.*|${key}=${val}|" "$file"
  else
    printf "\n%s=%s\n" "$key" "$val" >> "$file"
  fi
}

ENV_FILE="/etc/stello/stello.env"
if [[ ! -f "$ENV_FILE" ]]; then
  cat > "$ENV_FILE" <<EOF
# Stello systemd environment overrides
STELLO_ADDR=${LISTEN_ADDR}
# STELLO_BASE_URL=https://deploy.example.com
# STELLO_MASTER_KEY=<64-hex-chars>
# STELLO_TRUST_PROXY=true
EOF
  chmod 0640 "$ENV_FILE"
  chown root:stello "$ENV_FILE"
elif [[ "$ADDR_EXPLICIT" == "true" ]]; then
  upsert_env_var "STELLO_ADDR" "$LISTEN_ADDR" "$ENV_FILE"
fi

if [[ -n "$INGRESS_DOMAIN" ]]; then
  upsert_env_var "STELLO_INGRESS_DOMAIN" "$INGRESS_DOMAIN" "$ENV_FILE"
  upsert_env_var "STELLO_BASE_URL" "https://${INGRESS_DOMAIN}" "$ENV_FILE"
fi

ACTIVE_ADDR="$LISTEN_ADDR"
if [[ "$ADDR_EXPLICIT" != "true" ]] && grep -q '^STELLO_ADDR=' "$ENV_FILE"; then
  ACTIVE_ADDR="$(grep '^STELLO_ADDR=' "$ENV_FILE" | tail -n1 | cut -d= -f2-)"
fi

cat > /etc/systemd/system/stello.service <<EOF
[Unit]
Description=Stello — Lightweight Docker Compose GitOps & Secrets Manager
Documentation=https://github.com/${REPO}
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=simple
User=stello
Group=stello
${DOCKER_SUPP}
ExecStart=/usr/local/bin/stello --data-dir /var/lib/stello
EnvironmentFile=-/etc/stello/stello.env
WorkingDirectory=/var/lib/stello
Restart=on-failure
RestartSec=5s
LimitNOFILE=65536
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true

[Install]
WantedBy=multi-user.target
EOF

chmod 0644 /etc/systemd/system/stello.service

systemctl daemon-reload
systemctl enable --now stello

for _ in 1 2 3 4 5 6; do
  [[ -f /var/lib/stello/setup.token ]] && break
  sleep 0.5
done

echo ""
echo "Stello is installed and running ($(/usr/local/bin/stello --version 2>/dev/null || echo 'ready'))."
echo "  Listening:   ${ACTIVE_ADDR}"
if [[ -f /var/lib/stello/setup.token ]]; then
  echo "  Setup token: $(tr -d '\r\n' </var/lib/stello/setup.token)"
fi
if [[ -n "$INGRESS_DOMAIN" ]]; then
  echo "  Dashboard:   https://${INGRESS_DOMAIN} (Caddy auto-HTTPS)"
  echo "  DNS check:   Ensure ${INGRESS_DOMAIN} A/AAAA record points to this server and ports 80/443 are open."
else
  echo "  Dashboard:   http://localhost:${ACTIVE_ADDR##*:}"
  if [[ "$ACTIVE_ADDR" == 127.0.0.1:* || "$ACTIVE_ADDR" == localhost:* ]]; then
    echo "  Access tip:  Bound to localhost. Enable built-in Caddy HTTPS in Settings -> Ingress, use Nginx, or SSH tunnel:"
    echo "               ssh -L ${ACTIVE_ADDR##*:}:127.0.0.1:${ACTIVE_ADDR##*:} user@server"
  fi
fi
echo "  Backup tip:  Back up /var/lib/stello/master.key and /var/lib/stello/stello.db safely."
echo "  Config file: /etc/stello/stello.env (edit STELLO_ADDR + systemctl restart stello to change bind/port)"
echo "  Status:      systemctl status stello"
echo "  Logs:        journalctl -u stello -f"
