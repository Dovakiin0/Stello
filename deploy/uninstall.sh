#!/usr/bin/env bash
set -euo pipefail

KEEP_DATA=false
for arg in "$@"; do
  case "$arg" in
    --keep-data) KEEP_DATA=true ;;
    *)
      echo "Unknown option: $arg"
      echo "Usage: $0 [--keep-data]"
      exit 1
      ;;
  esac
done

if [[ $EUID -ne 0 ]]; then
  echo "Please run as root (e.g. curl ... | sudo bash or sudo bash $0)"
  exit 1
fi

echo "Uninstalling Stello..."

if command -v systemctl >/dev/null 2>&1; then
  if systemctl is-active --quiet stello 2>/dev/null; then
    systemctl stop stello
  fi
  if systemctl is-enabled --quiet stello 2>/dev/null; then
    systemctl disable stello
  fi
  rm -f /etc/systemd/system/stello.service
  systemctl daemon-reload
  systemctl reset-failed stello 2>/dev/null || true
fi

if command -v docker >/dev/null 2>&1; then
  docker rm -f stello-caddy >/dev/null 2>&1 || true
fi

rm -f /usr/local/bin/stello
rm -rf /etc/stello

if [[ "$KEEP_DATA" == "true" ]]; then
  echo "Preserved /var/lib/stello (--keep-data)."
else
  rm -rf /var/lib/stello
  if id -u stello >/dev/null 2>&1; then
    userdel stello 2>/dev/null || true
  fi
  if getent group stello >/dev/null 2>&1; then
    groupdel stello 2>/dev/null || true
  fi
fi

echo "Stello removed cleanly. Existing application Docker containers were left untouched."
