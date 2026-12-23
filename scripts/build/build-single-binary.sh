#!/usr/bin/env bash
# 构建「极致单文件」roami 二进制：内嵌前端 WebUI + roami-term + 离线 agent-runtime wheels。
# 适用于仅挂载单个二进制文件的 Linux 沙盒环境，升级只需替换这一个可执行文件。
#
# 用法：
#   scripts/build/build-single-binary.sh                  # 默认构建当前宿主平台 backend/dist/roami-<os>-<arch>
#   GOOS=linux GOARCH=amd64 scripts/build/build-single-binary.sh
#   SKIP_FRONTEND=1 scripts/build/build-single-binary.sh  # 复用已构建的 frontend/dist
#   ROAMI_BUILD_VERSION=v0.3.0 scripts/build/build-single-binary.sh
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

HOST_OS="$(go env GOOS)"
HOST_ARCH="$(go env GOARCH)"
TARGET_OS="${GOOS:-$HOST_OS}"
TARGET_ARCH="${GOARCH:-$HOST_ARCH}"
TARGET="$TARGET_OS-$TARGET_ARCH"
VER="${ROAMI_BUILD_VERSION:-dev}"
CHANNEL="${ROAMI_BUILD_CHANNEL:-release}"
case "$CHANNEL" in release|development) ;; *) echo "Unknown build channel: $CHANNEL" >&2; exit 1 ;; esac
PYTHON_VERSION="${ROAMI_EMBED_PYTHON_VERSION:-3.12.13}"
PYTHON_SHORT="$(printf '%s' "$PYTHON_VERSION" | awk -F. '{print $1"."$2}')"
PYTHON_ABI="cp${PYTHON_SHORT/./}"
OUT="${OUT:-backend/dist/roami-$TARGET}"

WEBUI_DIST="$ROOT/internal/webui/site"
EMBED_DIR="$ROOT/internal/embedded/assets"
TERM_NAME="roami-term"
if [ "$TARGET_OS" = "windows" ]; then
  TERM_NAME="roami-term.exe"
fi

WHEEL_ARGS=(--only-binary=:all:)
if [ "$TARGET" != "$HOST_OS-$HOST_ARCH" ]; then
  case "$TARGET" in
    linux-amd64)
      WHEEL_ARGS+=(
        --platform manylinux_2_34_x86_64
        --platform manylinux_2_28_x86_64
        --platform manylinux_2_17_x86_64
        --platform manylinux2014_x86_64
        --platform linux_x86_64
        --python-version "$PYTHON_SHORT"
        --implementation cp
        --abi "$PYTHON_ABI"
      )
      ;;
    linux-arm64)
      WHEEL_ARGS+=(
        --platform manylinux_2_34_aarch64
        --platform manylinux_2_28_aarch64
        --platform manylinux_2_17_aarch64
        --platform manylinux2014_aarch64
        --platform linux_aarch64
        --python-version "$PYTHON_SHORT"
        --implementation cp
        --abi "$PYTHON_ABI"
      )
      ;;
    *)
      echo "Unsupported cross-target wheel build: host=$HOST_OS-$HOST_ARCH target=$TARGET" >&2
      exit 1
      ;;
  esac
fi

WORK="$(mktemp -d)"
cleanup() {
  rm -rf "$WORK"
  find "$EMBED_DIR" -mindepth 1 ! -name '.gitkeep' -exec rm -rf {} + 2>/dev/null || true
  rm -rf "$WEBUI_DIST"; mkdir -p "$WEBUI_DIST"; echo keep > "$WEBUI_DIST/.gitkeep"
}
trap cleanup EXIT

echo "==> 1/5 Preparing frontend WebUI..."
if [ "${SKIP_FRONTEND:-0}" != "1" ]; then
  ( cd "$ROOT/frontend" && npm ci && npm run build )
fi
[ -f "$ROOT/frontend/dist/index.html" ] || { echo "frontend/dist/index.html missing; build frontend first or unset SKIP_FRONTEND" >&2; exit 1; }
rm -rf "$WEBUI_DIST"; mkdir -p "$WEBUI_DIST"
cp -a "$ROOT/frontend/dist/." "$WEBUI_DIST/"
[ -s "$WEBUI_DIST/index.html" ] || { echo "Failed to stage frontend into $WEBUI_DIST" >&2; exit 1; }

echo "==> 2/5 Building embedded $TERM_NAME ($TARGET_OS/$TARGET_ARCH)..."
mkdir -p "$EMBED_DIR"
CGO_ENABLED=0 GOOS="$TARGET_OS" GOARCH="$TARGET_ARCH" \
  go build -ldflags="-s -w -X main.version=${VER}" \
  -o "$EMBED_DIR/$TERM_NAME" ./cmd/roami-term

echo "==> 3/5 Building offline agent-runtime wheels (Python $PYTHON_VERSION, target=$TARGET)..."
mkdir -p "$WORK/runtime/wheels" "$WORK/runtime/pip-bootstrap"
PYTHON_STORE="${UV_PYTHON_INSTALL_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/roami-build/python}"
uv python install "$PYTHON_VERSION" --install-dir "$PYTHON_STORE" --no-bin
PYTHON_EXE="$(UV_PYTHON_INSTALL_DIR="$PYTHON_STORE" uv python find --managed-python --no-python-downloads "$PYTHON_VERSION")"

ROAMI_AGENT_PRODUCT_BUNDLE=1 uv build --wheel --out-dir "$WORK/runtime/wheels" agent-runtime
uv export --project agent-runtime --frozen --no-dev --no-emit-project \
  --format requirements.txt --output-file "$WORK/requirements.lock.txt" >/dev/null

if [ "$TARGET" != "$HOST_OS-$HOST_ARCH" ]; then
  uv run --no-project --python "$PYTHON_EXE" --with pip==25.3 \
    python -m pip download --no-deps --require-hashes --no-cache-dir "${WHEEL_ARGS[@]}" \
    --dest "$WORK/runtime/wheels" -r "$WORK/requirements.lock.txt"
else
  uv run --no-project --python "$PYTHON_EXE" --with pip==25.3 \
    python -m pip wheel --require-hashes --no-cache-dir "${WHEEL_ARGS[@]}" \
    --wheel-dir "$WORK/runtime/wheels" -r "$WORK/requirements.lock.txt"
fi
uv run --no-project --python "$PYTHON_EXE" --with pip==25.3 \
  python -m pip download --no-deps --no-cache-dir --only-binary=:all: \
  --dest "$WORK/runtime/pip-bootstrap" pip==25.3

cp "$ROOT/agent-runtime/pyproject.toml" "$WORK/runtime/pyproject.toml"
"$PYTHON_EXE" - "$WORK/runtime" <<'PY'
import hashlib
import sys
import zipfile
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
        pins.append(
            f"{dist['Name']}=={dist['Version']} "
            f"--hash=sha256:{hashlib.sha256(w.read_bytes()).hexdigest()}"
        )
(rt / "requirements.txt").write_text("\n".join(pins) + "\n")
print(f"Pinned {len(pins)} wheels in requirements.txt")
PY

echo "==> 4/5 Packing agent-runtime.tar.gz..."
tar -czf "$EMBED_DIR/agent-runtime.tar.gz" -C "$WORK/runtime" pyproject.toml requirements.txt wheels pip-bootstrap
ls -lh "$EMBED_DIR/"

echo "==> 5/5 Building single-file roami ($TARGET_OS/$TARGET_ARCH, version=$VER, channel=$CHANNEL)..."
mkdir -p "$(dirname "$ROOT/$OUT")"
CGO_ENABLED=0 GOOS="$TARGET_OS" GOARCH="$TARGET_ARCH" \
  go build -ldflags="-s -w -X main.version=${VER} -X main.buildChannel=${CHANNEL}" \
  -o "$ROOT/$OUT" ./cmd/roami
chmod +x "$ROOT/$OUT"
echo "built $OUT ($(du -h "$ROOT/$OUT" | cut -f1))"
if command -v sha256sum >/dev/null; then
  sha256sum "$ROOT/$OUT"
else
  shasum -a 256 "$ROOT/$OUT"
fi
