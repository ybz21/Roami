#!/usr/bin/env bash
# Selftest for scripts/dev/deploy-local.sh runtime fingerprint and sync guarantees.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

cp -a "$ROOT/agent-runtime/pyproject.toml" "$WORK/"
cp -a "$ROOT/agent-runtime/uv.lock" "$WORK/"
mkdir -p "$WORK/src/roami_agent" "$WORK/migrations" "$WORK/prompts" "$WORK/internal/okr/skills/okr-development"
printf 'x = 1\n' > "$WORK/src/roami_agent/sample.py"
printf 'SELECT 1;\n' > "$WORK/migrations/0001.sql"
printf '# prompt\n' > "$WORK/prompts/task-execution.md"
printf '# skill\n' > "$WORK/internal/okr/skills/okr-development/SKILL.md"

fp1="$(bash "$ROOT/scripts/dev/deploy-local.sh" --print-fingerprint "$WORK")"
fp2="$(bash "$ROOT/scripts/dev/deploy-local.sh" --print-fingerprint "$WORK")"
[ -n "$fp1" ] || { echo "empty runtime fingerprint" >&2; exit 1; }
[ "$fp1" = "$fp2" ] || { echo "non-deterministic runtime fingerprint: $fp1 != $fp2" >&2; exit 1; }

# __pycache__ noise must not perturb the fingerprint.
mkdir -p "$WORK/src/roami_agent/__pycache__"
printf 'bytecode' > "$WORK/src/roami_agent/__pycache__/sample.cpython-312.pyc"
fp_cache="$(bash "$ROOT/scripts/dev/deploy-local.sh" --print-fingerprint "$WORK")"
[ "$fp1" = "$fp_cache" ] || { echo "__pycache__ changed runtime fingerprint" >&2; exit 1; }

# Source, migration, prompt, and OKR skill changes must all invalidate the fingerprint.
printf 'x = 2\n' > "$WORK/src/roami_agent/sample.py"
fp3="$(bash "$ROOT/scripts/dev/deploy-local.sh" --print-fingerprint "$WORK")"
[ "$fp1" != "$fp3" ] || { echo "source edit did not change runtime fingerprint" >&2; exit 1; }

printf 'SELECT 2;\n' > "$WORK/migrations/0001.sql"
fp4="$(bash "$ROOT/scripts/dev/deploy-local.sh" --print-fingerprint "$WORK")"
[ "$fp3" != "$fp4" ] || { echo "migration edit did not change runtime fingerprint" >&2; exit 1; }

printf '# prompt v2\n' > "$WORK/prompts/task-execution.md"
fp5="$(bash "$ROOT/scripts/dev/deploy-local.sh" --print-fingerprint "$WORK")"
[ "$fp4" != "$fp5" ] || { echo "prompt edit did not change runtime fingerprint" >&2; exit 1; }

printf '# skill v2\n' > "$WORK/internal/okr/skills/okr-development/SKILL.md"
fp6="$(bash "$ROOT/scripts/dev/deploy-local.sh" --print-fingerprint "$WORK")"
[ "$fp5" != "$fp6" ] || { echo "okr skill edit did not change runtime fingerprint" >&2; exit 1; }

# Reuse decision: stamped runtime with matching fingerprint is reused without rebuilding.
FAKE_ROOT="$WORK/releases-root"
REAL_FP="$(bash "$ROOT/scripts/dev/deploy-local.sh" --print-fingerprint "$ROOT/agent-runtime")"
mkdir -p "$FAKE_ROOT/releases/local-prev/runtime-prev/.venv/bin"
printf '#!/bin/sh\nexit 0\n' > "$FAKE_ROOT/releases/local-prev/runtime-prev/.venv/bin/python"
chmod +x "$FAKE_ROOT/releases/local-prev/runtime-prev/.venv/bin/python"
printf '%s\n' "$REAL_FP" > "$FAKE_ROOT/releases/local-prev/runtime-prev/.runtime-fingerprint"
ln -sfn "$FAKE_ROOT/releases/local-prev/runtime-prev" "$FAKE_ROOT/releases/local-prev/runtime"
ln -sfn "$FAKE_ROOT/releases/local-prev" "$FAKE_ROOT/current"

# Existing real runtime directory must be replaced cleanly (not nested inside).
mkdir -p "$FAKE_ROOT/releases/local-reuse-test/runtime/stale-marker"

SKIP_BINARY=1 SKIP_PROBE=1 NO_RESTART=1 \
  ROAMI_LOCAL_RELEASE_ROOT="$FAKE_ROOT" \
  ROAMI_BUILD_VERSION="local-reuse-test" \
  bash "$ROOT/scripts/dev/deploy-local.sh" >/dev/null

[ -L "$FAKE_ROOT/releases/local-reuse-test/runtime" ] || { echo "expected runtime to be a symlink after replacing real directory" >&2; exit 1; }
TARGET="$(readlink -f "$FAKE_ROOT/current/runtime")"
EXPECTED="$(readlink -f "$FAKE_ROOT/releases/local-prev/runtime-prev")"
[ "$TARGET" = "$EXPECTED" ] || { echo "expected matching runtime to be reused: got $TARGET, want $EXPECTED" >&2; exit 1; }

echo "deploy-local-runtime-sync selftest passed"
