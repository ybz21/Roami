#!/usr/bin/env bash
# Validate a built .deb package structure and (when root or --install) exercise install/remove lifecycle.
# Usage: scripts/dev/selftest/deb-package-test.sh <path/to/roami_*.deb> [--install]
set -euo pipefail
DEB="${1:?path to .deb required}"
DO_INSTALL="${2:-}"
[ -f "$DEB" ] || { echo ".deb not found: $DEB" >&2; exit 1; }

echo "==> Inspecting .deb metadata"
dpkg-deb -I "$DEB"
CONTENTS="$(dpkg-deb -c "$DEB")"
for expected in \
  "./usr/lib/roami/bin/roami" \
  "./usr/lib/roami/bin/roami-term" \
  "./usr/lib/roami/bin/roami-open-desktop" \
  "./usr/lib/roami/runtime/pyproject.toml" \
  "./usr/lib/systemd/user/roami.service" \
  "./usr/lib/systemd/system/roami@.service" \
  "./usr/share/applications/roami.desktop" \
  "./usr/bin/roami"; do
  printf '%s\n' "$CONTENTS" | grep -Fq "$expected" || { echo "Missing expected path in .deb: $expected" >&2; exit 1; }
done
if printf '%s\n' "$CONTENTS" | grep -Fq "runtime/.venv"; then
  echo "ERROR: .deb must not bundle pre-built runtime/.venv" >&2
  exit 1
fi
echo "Metadata and layout verification passed."

if [ "$DO_INSTALL" = "--install" ]; then
  [ "$(id -u)" -eq 0 ] || { echo "--install requires root (use inside CI container or sudo)" >&2; exit 1; }
  TEST_HOME="$(mktemp -d)"
  trap 'rm -rf "$TEST_HOME"' EXIT
  mkdir -p "$TEST_HOME/.roami"
  echo "sentinel" > "$TEST_HOME/.roami/keep-me.txt"

  dpkg -i "$DEB"
  test -x /usr/bin/roami
  test -x /usr/lib/roami/runtime/.venv/bin/python
  /usr/bin/roami version
  /usr/bin/roami agent install-probe --runtime-dir /usr/lib/roami/runtime --venv-dir /usr/lib/roami/runtime/.venv

  dpkg -r roami
  test ! -e /usr/lib/roami/runtime/.venv
  test -f "$TEST_HOME/.roami/keep-me.txt"
  echo "Full .deb install/probe/remove lifecycle test passed."
fi
