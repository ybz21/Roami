#!/usr/bin/env bash
# Build and deploy a local Roami development release, always keeping agent-runtime in sync.
#
# Usage:
#   scripts/dev/deploy-local.sh
#   SKIP_FRONTEND=1 scripts/dev/deploy-local.sh
#   FORCE_RUNTIME=1 scripts/dev/deploy-local.sh
#   NO_RESTART=1 scripts/dev/deploy-local.sh
#   scripts/dev/deploy-local.sh --print-fingerprint [agent-runtime-dir]
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

runtime_fingerprint() {
  local dir="${1:-$ROOT/agent-runtime}"
  python3 - "$dir" <<'PY'
import hashlib, os, sys
from pathlib import Path

root = Path(sys.argv[1])
h = hashlib.sha256()

def add_file(path: Path) -> None:
    rel = path.relative_to(root).as_posix()
    h.update(rel.encode("utf-8"))
    h.update(b"\0")
    h.update(path.read_bytes())
    h.update(b"\0")

for name in ("pyproject.toml", "uv.lock", "case_build.py"):
    p = root / name
    if p.is_file():
        add_file(p)

def add_tree(base: Path, prefix: str) -> None:
    if not base.is_dir():
        return
    for dirpath, dirnames, filenames in os.walk(base):
        dirnames[:] = sorted(d for d in dirnames if d != "__pycache__")
        for fn in sorted(filenames):
            if fn.endswith((".pyc", ".pyo")):
                continue
            path = Path(dirpath) / fn
            rel = f"{prefix}/{path.relative_to(base).as_posix()}"
            h.update(rel.encode("utf-8"))
            h.update(b"\0")
            h.update(path.read_bytes())
            h.update(b"\0")

add_tree(root / "src", "src")
add_tree(root / "migrations", "migrations")

repo_root = root.parent
prompts = root / "prompts" if (root / "prompts").is_dir() else repo_root / "prompts"
add_tree(prompts, "prompts")
okr_skill = (
    root / "internal/okr/skills/okr-development"
    if (root / "internal/okr/skills/okr-development").is_dir()
    else repo_root / "internal/okr/skills/okr-development"
)
add_tree(okr_skill, "internal/okr/skills/okr-development")

print(h.hexdigest())
PY
}

deps_fingerprint() {
  local dir="${1:-$ROOT/agent-runtime}"
  python3 - "$dir" <<'PY'
import hashlib, sys
from pathlib import Path

root = Path(sys.argv[1])
h = hashlib.sha256()
for name in ("uv.lock",):
    p = root / name
    if p.is_file():
        h.update(p.read_bytes())
print(h.hexdigest())
PY
}

write_wheel_requirements() {
  local runtime_dir="$1"
  python3 - "$runtime_dir" <<'PY'
import hashlib, sys, zipfile
from email.parser import Parser
from pathlib import Path

runtime = Path(sys.argv[1])
wheels_dir = runtime / "wheels"
lines = []
for whl in sorted(wheels_dir.glob("*.whl")):
    with zipfile.ZipFile(whl) as zf:
        meta_name = next((n for n in zf.namelist() if n.endswith(".dist-info/METADATA")), None)
        if not meta_name:
            raise SystemExit(f"missing METADATA in {whl.name}")
        meta = Parser().parsestr(zf.read(meta_name).decode("utf-8"))
        name = meta["Name"].strip().lower().replace("_", "-")
        version = meta["Version"].strip()
    digest = hashlib.sha256(whl.read_bytes()).hexdigest()
    lines.append(f"{name}=={version} --hash=sha256:{digest}")
(runtime / "requirements.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")
PY
}

if [ "${1:-}" = "--print-fingerprint" ]; then
  runtime_fingerprint "${2:-$ROOT/agent-runtime}"
  exit 0
fi

SHA="$(git -C "$ROOT" rev-parse --short=9 HEAD)"
RELEASE_NAME="${ROAMI_BUILD_VERSION:-local-$SHA}"
RELEASE_ROOT="${ROAMI_LOCAL_RELEASE_ROOT:-$HOME/.local/share/roami-agent-development}"
RELEASE_DIR="$RELEASE_ROOT/releases/$RELEASE_NAME"
GOOS="${GOOS:-$(go env GOOS)}"
GOARCH="${GOARCH:-$(go env GOARCH)}"
PYTHON_VERSION="${ROAMI_PYTHON_VERSION:-3.12.13}"

mkdir -p "$RELEASE_DIR/bin"

if [ "${SKIP_BINARY:-0}" != "1" ]; then
  echo "==> Building binaries ($RELEASE_NAME)..."
  ROAMI_BUILD_VERSION="$RELEASE_NAME" ROAMI_BUILD_CHANNEL=development \
    bash "$ROOT/scripts/build/build-roami.sh"
  install -m 0755 "$ROOT/backend/dist/roami-$GOOS-$GOARCH" "$RELEASE_DIR/bin/roami.tmp.$$"
  mv -f "$RELEASE_DIR/bin/roami.tmp.$$" "$RELEASE_DIR/bin/roami"
  install -m 0755 "$ROOT/backend/dist/roami-term-$GOOS-$GOARCH" "$RELEASE_DIR/bin/roami-term.tmp.$$"
  mv -f "$RELEASE_DIR/bin/roami-term.tmp.$$" "$RELEASE_DIR/bin/roami-term"
fi

link_runtime() {
  local target="$1"
  local link_path="$2"
  if [ "$target" = "$link_path" ]; then
    return 0
  fi
  if [ -d "$link_path" ] && [ ! -L "$link_path" ]; then
    mv "$link_path" "${link_path}.replaced.$$"
  fi
  ln -sfn "$target" "$link_path"
}

RUNTIME_FP="$(runtime_fingerprint "$ROOT/agent-runtime")"
DEPS_FP="$(deps_fingerprint "$ROOT/agent-runtime")"
PREV_RUNTIME=""
if [ -e "$RELEASE_ROOT/current/runtime" ]; then
  PREV_RUNTIME="$(readlink -f "$RELEASE_ROOT/current/runtime" || true)"
fi

REUSE_RUNTIME=0
if [ "${FORCE_RUNTIME:-0}" != "1" ] && [ -n "$PREV_RUNTIME" ] \
  && [ -f "$PREV_RUNTIME/.runtime-fingerprint" ] \
  && [ "$(cat "$PREV_RUNTIME/.runtime-fingerprint")" = "$RUNTIME_FP" ] \
  && [ -x "$PREV_RUNTIME/.venv/bin/python" ]; then
  REUSE_RUNTIME=1
fi

if [ "$REUSE_RUNTIME" = "1" ]; then
  echo "==> Reusing up-to-date agent-runtime ($PREV_RUNTIME, fp=${RUNTIME_FP:0:12})"
  link_runtime "$PREV_RUNTIME" "$RELEASE_DIR/runtime"
else
  RUNTIME_DIR="$RELEASE_DIR/runtime-${RUNTIME_FP:0:12}"
  echo "==> Rebuilding agent-runtime ($RUNTIME_DIR, fp=${RUNTIME_FP:0:12})..."
  rm -rf "$RUNTIME_DIR"
  mkdir -p "$RUNTIME_DIR/wheels"

  if [ -n "$PREV_RUNTIME" ] && [ -x "$PREV_RUNTIME/python/bin/python3" ]; then
    cp -a "$PREV_RUNTIME/python" "$RUNTIME_DIR/python"
  else
    PYTHON_STORE="${UV_PYTHON_INSTALL_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/roami-build/python}"
    uv python install "$PYTHON_VERSION" --install-dir "$PYTHON_STORE" --no-bin
    PYTHON_EXE="$(UV_PYTHON_INSTALL_DIR="$PYTHON_STORE" uv python find --managed-python --no-python-downloads "$PYTHON_VERSION")"
    PYTHON_HOME="$(cd "$(dirname "$PYTHON_EXE")/.." && pwd)"
    cp -a "$PYTHON_HOME" "$RUNTIME_DIR/python"
  fi

  uv export --project "$ROOT/agent-runtime" --frozen --no-dev --no-emit-project \
    --format requirements.txt --output-file "$RUNTIME_DIR/requirements.lock.txt" >/dev/null

  REUSE_WHEELS=0
  if [ -n "$PREV_RUNTIME" ] && [ -d "$PREV_RUNTIME/wheels" ]; then
    if [ -f "$PREV_RUNTIME/.deps-fingerprint" ] && [ "$(cat "$PREV_RUNTIME/.deps-fingerprint")" = "$DEPS_FP" ]; then
      REUSE_WHEELS=1
    elif [ -f "$PREV_RUNTIME/requirements.lock.txt" ] \
      && diff -q <(grep -v '^#' "$PREV_RUNTIME/requirements.lock.txt") <(grep -v '^#' "$RUNTIME_DIR/requirements.lock.txt") >/dev/null 2>&1; then
      REUSE_WHEELS=1
    fi
  fi

  if [ "$REUSE_WHEELS" = "1" ]; then
    cp -a "$PREV_RUNTIME/wheels/." "$RUNTIME_DIR/wheels/"
    rm -f "$RUNTIME_DIR/wheels"/roami_agent-*.whl
  else
    uv run --no-project --python "$RUNTIME_DIR/python/bin/python3" --with pip==25.3 \
      python -m pip wheel --require-hashes --no-cache-dir --only-binary=:all: \
      --wheel-dir "$RUNTIME_DIR/wheels" -r "$RUNTIME_DIR/requirements.lock.txt"
  fi

  if ! ROAMI_AGENT_PRODUCT_BUNDLE=1 uv build --wheel --offline --out-dir "$RUNTIME_DIR/wheels" "$ROOT/agent-runtime"; then
    ROAMI_AGENT_PRODUCT_BUNDLE=1 uv build --wheel --out-dir "$RUNTIME_DIR/wheels" "$ROOT/agent-runtime"
  fi

  cp "$ROOT/agent-runtime/pyproject.toml" "$RUNTIME_DIR/pyproject.toml"
  write_wheel_requirements "$RUNTIME_DIR"

  "$RUNTIME_DIR/python/bin/python3" -m venv "$RUNTIME_DIR/.venv"
  uv pip install --python "$RUNTIME_DIR/.venv/bin/python" \
    --offline --no-index --find-links "$RUNTIME_DIR/wheels" \
    -r "$RUNTIME_DIR/requirements.txt"

  printf '%s\n' "$RUNTIME_FP" > "$RUNTIME_DIR/.runtime-fingerprint"
  printf '%s\n' "$DEPS_FP" > "$RUNTIME_DIR/.deps-fingerprint"

  if [ "${SKIP_PROBE:-0}" != "1" ] && [ -x "$RELEASE_DIR/bin/roami" ]; then
    "$RELEASE_DIR/bin/roami" agent install-probe --runtime-dir "$RUNTIME_DIR"
  fi

  link_runtime "$RUNTIME_DIR" "$RELEASE_DIR/runtime"
fi

PREV_CURRENT="$(readlink -f "$RELEASE_ROOT/current" 2>/dev/null || true)"
if [ -n "$PREV_CURRENT" ] && [ "$PREV_CURRENT" != "$RELEASE_DIR" ]; then
  ln -sfn "$PREV_CURRENT" "$RELEASE_ROOT/previous"
fi
ln -sfn "$RELEASE_DIR" "$RELEASE_ROOT/current"

echo "==> Deployed $RELEASE_NAME -> $RELEASE_ROOT/current"
if [ "${NO_RESTART:-0}" != "1" ]; then
  echo "==> Restarting roami.service..."
  systemctl --user restart roami.service
  ready=0
  for _ in $(seq 1 30); do
    if "$RELEASE_ROOT/current/bin/roami" agent status >/dev/null 2>&1; then
      ready=1
      break
    fi
    sleep 0.5
  done
  "$RELEASE_ROOT/current/bin/roami" agent status
  [ "$ready" = "1" ]
fi
