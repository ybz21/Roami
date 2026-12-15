#!/usr/bin/env bash
# Launch the standalone offline RSI Case Runner UI (never touches live roami.service).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
UI_DIR="$ROOT/frontend/dist-rsi"
HOST="${ROAMI_RSI_HOST:-127.0.0.1}"
PORT="${ROAMI_RSI_PORT:-13580}"

if [ ! -f "$UI_DIR/rsi.html" ] || [ -n "$(find "$ROOT/frontend/rsi.html" "$ROOT/frontend/src/rsi-standalone.tsx" "$ROOT/frontend/src/rsi-standalone.css" "$ROOT/frontend/src/components/agent/rsi" -newer "$UI_DIR/rsi.html" 2>/dev/null | head -n 1)" ]; then
  echo "==> Building standalone offline RSI UI (frontend/dist-rsi/)..."
  (cd "$ROOT/frontend" && npm run build:rsi)
fi

echo "==> Starting offline RSI Case Runner at http://$HOST:$PORT"
exec uv run --project "$ROOT/agent-runtime" roami-agent-evaluate ui \
  --ui-dir "$UI_DIR" \
  --host "$HOST" \
  --port "$PORT" \
  "$@"
