#!/usr/bin/env bash
# Validate a built macOS .dmg: mount, check Roami.app layout, and exercise read-only bundle setup/probe.
# Usage: scripts/dev/selftest/dmg-package-test.sh <path/to/Roami-*.dmg>
set -euo pipefail
[ "$(uname -s)" = "Darwin" ] || { echo "dmg-package-test.sh must run on macOS" >&2; exit 1; }

DMG="${1:?path to .dmg required}"
[ -f "$DMG" ] || { echo ".dmg not found: $DMG" >&2; exit 1; }

WORK="$(mktemp -d)"
MOUNT_POINT="$WORK/mnt"
mkdir -p "$MOUNT_POINT"
cleanup() {
  hdiutil detach "$MOUNT_POINT" -force >/dev/null 2>&1 || true
  chmod -R u+w "$WORK/ro-apps" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

hdiutil attach "$DMG" -mountpoint "$MOUNT_POINT" -nobrowse -readonly >/dev/null
test -d "$MOUNT_POINT/Roami.app"
test -L "$MOUNT_POINT/Applications"
test -x "$MOUNT_POINT/Roami.app/Contents/MacOS/Roami"
test -x "$MOUNT_POINT/Roami.app/Contents/Resources/bundle/bin/roami"
test -x "$MOUNT_POINT/Roami.app/Contents/Resources/bundle/bin/roami-term"
test -f "$MOUNT_POINT/Roami.app/Contents/Resources/bundle/manifest.json"
test ! -e "$MOUNT_POINT/Roami.app/Contents/Resources/bundle/runtime/.venv"

# Verify read-only .app materializes .venv outside the app bundle
mkdir -p "$WORK/ro-apps" "$WORK/venv"
cp -R "$MOUNT_POINT/Roami.app" "$WORK/ro-apps/Roami.app"
chmod -R a-w "$WORK/ro-apps/Roami.app"

BUNDLE="$WORK/ro-apps/Roami.app/Contents/Resources/bundle"
"$BUNDLE/bin/roami" agent setup --runtime-dir "$BUNDLE/runtime" --venv-dir "$WORK/venv"
test ! -e "$BUNDLE/runtime/.venv"
test -x "$WORK/venv/bin/python"
"$BUNDLE/bin/roami" agent install-probe --runtime-dir "$BUNDLE/runtime" --venv-dir "$WORK/venv"

echo "macOS .dmg read-only verification passed."
