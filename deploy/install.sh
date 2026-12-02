#!/usr/bin/env bash
set -euo pipefail

REPO="${STELLO_REPO:-Dovakiin0/Stello}"
VERSION="${STELLO_VERSION:-latest}"
LISTEN_ADDR="${STELLO_ADDR:-}"
LISTEN_PORT="${STELLO_PORT:-}"
BIND_HOST="127.0.0.1"
ADDR_EXPLICIT=false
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
    --version|-v)
      [[ $# -ge 2 ]] || { echo "Missing value for $1"; exit 1; }
      VERSION="$2"
      shift 2
      ;;
    --help|-h)
      echo "Usage: install.sh [--port <1-65535>] [--addr <host:port>] [--expose] [--version <tag>] [local-binary]"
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

if ! command -v git >/dev/null 2>&1; then
  echo "git is required on the host. Install git and re-run."
  exit 1
fi

if ! command -v docker >/dev/null 2>&1; then
  echo "warning: docker CLI not found. Install Docker Engine + Compose plugin before deploying apps."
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
    (cd "$TMP_DIR" && grep " ${ASSET}$" checksums.txt | sha256sum -c -)
  else
    echo "warning: checksums.txt not found; skipping checksum verification."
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
  if grep -q '^STELLO_ADDR=' "$ENV_FILE"; then
    sed -i "s|^STELLO_ADDR=.*|STELLO_ADDR=${LISTEN_ADDR}|" "$ENV_FILE"
  else
    printf "\nSTELLO_ADDR=%s\n" "$LISTEN_ADDR" >> "$ENV_FILE"
  fi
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

[Install]
WantedBy=multi-user.target
EOF

chmod 0644 /etc/systemd/system/stello.service

systemctl daemon-reload
systemctl enable --now stello

echo ""
echo "Stello is installed and running ($(/usr/local/bin/stello --version 2>/dev/null || echo 'ready'))."
echo "  Listening:   ${ACTIVE_ADDR}"
echo "  Dashboard:   http://localhost:${ACTIVE_ADDR##*:}"
if [[ "$ACTIVE_ADDR" == 127.0.0.1:* || "$ACTIVE_ADDR" == localhost:* ]]; then
  echo "  Access tip:  Bound to localhost. Use an HTTPS reverse proxy (Caddy/Nginx) or SSH tunnel:"
  echo "               ssh -L ${ACTIVE_ADDR##*:}:127.0.0.1:${ACTIVE_ADDR##*:} user@server"
fi
echo "  Backup tip:  Back up /var/lib/stello/master.key and /var/lib/stello/stello.db safely."
echo "  Config file: /etc/stello/stello.env (edit STELLO_ADDR + systemctl restart stello to change bind/port)"
echo "  Status:      systemctl status stello"
echo "  Logs:        journalctl -u stello -f"
