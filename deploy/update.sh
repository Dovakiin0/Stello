#!/usr/bin/env bash
set -euo pipefail

REPO="${STELLO_REPO:-Dovakiin0/Stello}"
TARGET_VERSION="${STELLO_VERSION:-latest}"
FORCE=false
ALLOW_UNVERIFIED=false
BIN_PATH="/usr/local/bin/stello"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version|-v)
      [[ $# -ge 2 ]] || { echo "Missing value for $1"; exit 1; }
      TARGET_VERSION="$2"
      shift 2
      ;;
    --force|-f)
      FORCE=true
      shift
      ;;
    --allow-unverified)
      ALLOW_UNVERIFIED=true
      shift
      ;;
    --help|-h)
      echo "Usage: update.sh [--version <tag>] [--force] [--allow-unverified]"
      exit 0
      ;;
    *)
      echo "Unknown option: $1"
      exit 1
      ;;
  esac
done

if [[ $EUID -ne 0 ]]; then
  echo "Please run as root (e.g. curl ... | sudo bash or sudo bash $0)"
  exit 1
fi

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "Systemd updater supports Linux only."
  exit 1
fi

if ! command -v systemctl >/dev/null 2>&1; then
  echo "systemctl not found."
  exit 1
fi

case "$(uname -m)" in
  x86_64|amd64)   ARCH="amd64" ;;
  aarch64|arm64)  ARCH="arm64" ;;
  *)
    echo "Unsupported architecture: $(uname -m)"
    exit 1
    ;;
esac

CURRENT_VERSION=""
if [[ -x "$BIN_PATH" ]]; then
  CURRENT_VERSION="$("$BIN_PATH" --version 2>/dev/null | awk '{print $2}' || true)"
fi

if [[ "$TARGET_VERSION" == "latest" ]]; then
  echo "Checking latest release for ${REPO}..."
  LATEST_URL="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest")"
  RESOLVED_TAG="${LATEST_URL##*/}"
  if [[ -z "$RESOLVED_TAG" || "$RESOLVED_TAG" == "latest" ]]; then
    RESOLVED_TAG="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n1)"
  fi
  if [[ -z "$RESOLVED_TAG" ]]; then
    echo "Could not resolve latest release tag from GitHub."
    exit 1
  fi
else
  RESOLVED_TAG="$TARGET_VERSION"
fi

if [[ "$FORCE" != "true" && -n "$CURRENT_VERSION" && "$CURRENT_VERSION" == "$RESOLVED_TAG" ]]; then
  echo "Stello is already up to date (${CURRENT_VERSION}). Pass --force to reinstall."
  exit 0
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

ASSET="stello-linux-${ARCH}"
BASE_URL="https://github.com/${REPO}/releases/download/${RESOLVED_TAG}"

echo "Downloading ${ASSET} (${RESOLVED_TAG})..."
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

chmod 0755 "${TMP_DIR}/${ASSET}"

BACKUP_BIN=""
if [[ -f "$BIN_PATH" ]]; then
  BACKUP_BIN="${TMP_DIR}/stello.bak"
  cp -p "$BIN_PATH" "$BACKUP_BIN"
fi

WAS_ACTIVE=false
if systemctl is-active --quiet stello 2>/dev/null; then
  WAS_ACTIVE=true
  echo "Stopping stello service..."
  systemctl stop stello
fi

install -m 0755 "${TMP_DIR}/${ASSET}" "$BIN_PATH"

if [[ "$WAS_ACTIVE" == "true" ]] || systemctl is-enabled --quiet stello 2>/dev/null; then
  if ! systemctl start stello || ! systemctl is-active --quiet stello; then
    echo "error: new binary failed to start; rolling back..." >&2
    if [[ -n "$BACKUP_BIN" && -f "$BACKUP_BIN" ]]; then
      install -m 0755 "$BACKUP_BIN" "$BIN_PATH"
      systemctl start stello || true
    fi
    exit 1
  fi
fi

NEW_VERSION="$("$BIN_PATH" --version 2>/dev/null | awk '{print $2}' || echo "$RESOLVED_TAG")"
echo "Updated Stello: ${CURRENT_VERSION:-none} -> ${NEW_VERSION}"
echo "Status: systemctl status stello"
