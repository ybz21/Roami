#!/usr/bin/env bash
# Build a single self-contained roami binary embedding:
#   1. React WebUI (internal/webui/site)
#   2. roami-term static binary (internal/embedded/assets/roami-term)
#   3. Offline agent-runtime wheel archive (internal/embedded/assets/agent-runtime.tar.gz)
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

TARGET_OS="${GOOS:-linux}"
TARGET_ARCH="${GOARCH:-amd64}"
VERSION="${ROAMI_BUILD_VERSION:-v0.2.1-sandbox.2}"
PYTHON_VERSION="${ROAMI_EMBED_PYTHON_VERSION:-3.12}"

WORK="$(mktemp -d)"
cleanup() {
  rm -rf "$WORK"
  rm -f "$ROOT/internal/embedded/assets/roami-term" "$ROOT/internal/embedded/assets/agent-runtime.tar.gz"
  find "$ROOT/internal/webui/site" -mindepth 1 ! -name '.gitkeep' -exec rm -rf {} + 2>/dev/null || true
}
trap cleanup EXIT

echo "==> 0/4 Staging frontend/dist into internal/webui/site..."
test -f "$ROOT/frontend/dist/index.html" || { echo "frontend/dist/index.html missing; run npm run build in frontend/" >&2; exit 1; }
find "$ROOT/internal/webui/site" -mindepth 1 ! -name '.gitkeep' -exec rm -rf {} +
cp -a "$ROOT/frontend/dist/." "$ROOT/internal/webui/site/"

echo "==> 1/4 Building roami-term ($TARGET_OS/$TARGET_ARCH)..."
CGO_ENABLED=0 GOOS="$TARGET_OS" GOARCH="$TARGET_ARCH" \
  go build -ldflags="-s -w" -o "$ROOT/internal/embedded/assets/roami-term" ./cmd/roami-term

echo "==> 2/4 Building offline agent-runtime wheels (Python $PYTHON_VERSION)..."
mkdir -p "$WORK/runtime/wheels"
ROAMI_AGENT_PRODUCT_BUNDLE=1 uv build --wheel --out-dir "$WORK/runtime/wheels" agent-runtime
uv export --project agent-runtime --frozen --no-dev --no-emit-project \
  --format requirements.txt --output-file "$WORK/requirements.lock.txt" >/dev/null

PYTHON_EXE="$(uv python find "$PYTHON_VERSION" 2>/dev/null || which python3)"
uv run --no-project --python "$PYTHON_EXE" --with pip==25.3 \
  python -m pip wheel --require-hashes --no-cache-dir --only-binary=:all: \
  --wheel-dir "$WORK/runtime/wheels" -r "$WORK/requirements.lock.txt"

cp agent-runtime/pyproject.toml "$WORK/runtime/pyproject.toml"
python3 - "$WORK/runtime" <<'PY'
import hashlib, sys, zipfile
from email.parser import Parser
from pathlib import Path

rt = Path(sys.argv[1])
wheels = sorted((rt / "wheels").glob("*.whl"))
assert any(w.name.startswith("roami_agent-") for w in wheels), "roami_agent wheel missing"
pins = []
for w in wheels:
    with zipfile.ZipFile(w) as zf:
        meta = next(n for n in zf.namelist() if n.endswith(".dist-info/METADATA"))
        dist = Parser().parsestr(zf.read(meta).decode())
        pins.append(f"{dist['Name']}=={dist['Version']} --hash=sha256:{hashlib.sha256(w.read_bytes()).hexdigest()}")
(rt / "requirements.txt").write_text("\n".join(pins) + "\n")
print(f"Pinned {len(pins)} wheels in requirements.txt")
PY

echo "==> 3/4 Packing agent-runtime.tar.gz..."
tar -czf "$ROOT/internal/embedded/assets/agent-runtime.tar.gz" -C "$WORK/runtime" pyproject.toml requirements.txt wheels
ls -lh "$ROOT/internal/embedded/assets/"

echo "==> 4/4 Building single-file roami ($TARGET_OS/$TARGET_ARCH, version=$VERSION)..."
mkdir -p "$ROOT/backend/dist"
OUT="$ROOT/backend/dist/roami-$TARGET_OS-$TARGET_ARCH"
CGO_ENABLED=0 GOOS="$TARGET_OS" GOARCH="$TARGET_ARCH" \
  go build -ldflags="-s -w -X main.version=$VERSION" -o "$OUT" ./cmd/roami
chmod +x "$OUT"
ls -lh "$OUT"
sha256sum "$OUT"
