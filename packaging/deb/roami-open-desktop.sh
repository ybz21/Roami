#!/usr/bin/env bash
# Desktop entry helper: ensure user service is running, then open the local console URL.
set -euo pipefail

if command -v systemctl >/dev/null 2>&1 && systemctl --user status >/dev/null 2>&1; then
  if ! systemctl --user is-active --quiet roami.service; then
    systemctl --user start roami.service || true
  fi
fi

PORT="${ROAMI_WEB_PORT:-13579}"
URL="https://127.0.0.1:${PORT}"
if [ "${ROAMI_WEB_TLS:-1}" = "0" ]; then
  URL="http://127.0.0.1:${PORT}"
fi

if command -v xdg-open >/dev/null 2>&1; then
  exec xdg-open "$URL"
fi
echo "Roami console: $URL"
