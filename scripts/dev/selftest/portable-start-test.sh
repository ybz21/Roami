#!/usr/bin/env bash
# End-to-end smoke test for the portable archive (tar.gz + bundled start.sh).
# Usage: scripts/dev/selftest/portable-start-test.sh <path/to/roami-os-arch.tar.gz>
set -euo pipefail
ARCHIVE="${1:?portable bundle archive required}"
[ -f "$ARCHIVE" ] || { echo "Archive not found: $ARCHIVE" >&2; exit 1; }

WORK="$(mktemp -d)"
cleanup() {
  if [ -x "$WORK/app/start.sh" ]; then
    ROAMI_HOME="$WORK/home" ROAMI_DATA="$WORK/home" "$WORK/app/start.sh" stop >/dev/null 2>&1 || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

mkdir -p "$WORK/app" "$WORK/home"
tar -xzf "$ARCHIVE" -C "$WORK/app"
[ -x "$WORK/app/start.sh" ] || { echo "Missing executable start.sh in archive" >&2; exit 1; }
[ -x "$WORK/app/bin/roami" ] || { echo "Missing bin/roami in archive" >&2; exit 1; }
[ -x "$WORK/app/bin/roami-term" ] || { echo "Missing bin/roami-term in archive" >&2; exit 1; }

PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
cat > "$WORK/home/config.yaml" <<EOF
web:
  bind: "127.0.0.1:${PORT}"
  tls: false
EOF

export ROAMI_HOME="$WORK/home"
export ROAMI_DATA="$WORK/home"
export ROAMI_CONFIG="$WORK/home/config.yaml"
export ROAMI_WEB_BIND="127.0.0.1:${PORT}"
export ROAMI_WEB_TLS="0"

"$WORK/app/start.sh" start
"$WORK/app/start.sh" status
python3 - "http://127.0.0.1:${PORT}" <<'PY'
import json, sys, urllib.request
base = sys.argv[1]
with urllib.request.urlopen(base + "/", timeout=10) as resp:
    assert resp.status == 200, f"unexpected root status: {resp.status}"
    html = resp.read().decode("utf-8", errors="replace")
    assert "Roami" in html and "ttmux 控制台" not in html, "embedded React WebUI missing"
with urllib.request.urlopen(base + "/api/version", timeout=10) as resp:
    assert resp.status == 200, f"unexpected version status: {resp.status}"
    payload = json.loads(resp.read().decode("utf-8"))
    assert payload.get("data", {}).get("webui") is True, f"webui flag not true: {payload}"
PY
"$WORK/app/bin/roami" agent installed-status
"$WORK/app/start.sh" stop
echo "Portable bundle smoke test passed."
