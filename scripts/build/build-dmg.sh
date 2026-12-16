#!/usr/bin/env bash
# Build macOS Roami.app (native Swift menu-bar app embedding the complete runtime bundle)
# and package it into a drag-to-Applications .dmg.
#
# Usage:
#   scripts/build/build-dmg.sh [--bundle-dir DIR | --archive TAR.GZ] [--arch arm64|amd64] [--version VER] [--out-dir DIR]
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

[ "$(uname -s)" = "Darwin" ] || { echo "build-dmg.sh must run on macOS" >&2; exit 1; }

ARCH="${ROAMI_DARWIN_ARCH:-$(go env GOARCH)}"
VERSION="${ROAMI_BUILD_VERSION:-dev}"
BUNDLE_DIR=""
ARCHIVE=""
OUT_DIR="$ROOT/backend/dist"

while [ $# -gt 0 ]; do
  case "$1" in
    --bundle-dir) BUNDLE_DIR="$2"; shift 2 ;;
    --archive)    ARCHIVE="$2"; shift 2 ;;
    --arch)       ARCH="$2"; shift 2 ;;
    --version)    VERSION="$2"; shift 2 ;;
    --out-dir)    OUT_DIR="$2"; shift 2 ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done

case "$ARCH" in
  arm64) SWIFT_TARGET="arm64-apple-macosx13.0" ;;
  amd64) SWIFT_TARGET="x86_64-apple-macosx13.0" ;;
  *) echo "Unsupported macOS arch: $ARCH (expected arm64 or amd64)" >&2; exit 2 ;;
esac

if [ -z "$BUNDLE_DIR" ] && [ -z "$ARCHIVE" ]; then
  ARCHIVE="$ROOT/backend/dist/roami-darwin-${ARCH}.tar.gz"
fi

WORK="$(mktemp -d)"
TEMP_KEYCHAIN=""
cleanup() {
  if [ -n "$TEMP_KEYCHAIN" ]; then
    security delete-keychain "$TEMP_KEYCHAIN" >/dev/null 2>&1 || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

if [ -z "$BUNDLE_DIR" ]; then
  [ -f "$ARCHIVE" ] || { echo "Bundle archive not found: $ARCHIVE" >&2; exit 1; }
  BUNDLE_DIR="$WORK/bundle"
  mkdir -p "$BUNDLE_DIR"
  tar -xzf "$ARCHIVE" -C "$BUNDLE_DIR"
fi

[ -x "$BUNDLE_DIR/bin/roami" ] || { echo "Bundle missing bin/roami: $BUNDLE_DIR" >&2; exit 1; }
[ -d "$BUNDLE_DIR/runtime" ] || { echo "Bundle missing runtime/: $BUNDLE_DIR" >&2; exit 1; }

FILE_VER="$(python3 "$ROOT/scripts/build/release-version.py" "$VERSION" --field file --run-number "${GITHUB_RUN_NUMBER:-0}")"
SHORT_VER="$(python3 "$ROOT/scripts/build/release-version.py" "$VERSION" --field macos_short --run-number "${GITHUB_RUN_NUMBER:-0}")"
BUNDLE_VER="$(python3 "$ROOT/scripts/build/release-version.py" "$VERSION" --field macos_bundle --run-number "${GITHUB_RUN_NUMBER:-0}")"

APP="$WORK/Roami.app"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources/bundle"

# 1. Compile native Swift menu bar host
swiftc -O \
  -target "$SWIFT_TARGET" \
  -framework Cocoa \
  -framework CryptoKit \
  "$ROOT/packaging/macos/RoamiApp/ServiceController.swift" \
  "$ROOT/packaging/macos/RoamiApp/LaunchAgentManager.swift" \
  "$ROOT/packaging/macos/RoamiApp/MenuBarController.swift" \
  "$ROOT/packaging/macos/RoamiApp/main.swift" \
  -o "$APP/Contents/MacOS/Roami"
chmod 0755 "$APP/Contents/MacOS/Roami"

# 2. Info.plist & AppIcon.icns
sed \
  -e "s/@MACOS_SHORT_VERSION@/${SHORT_VER}/g" \
  -e "s/@MACOS_BUNDLE_VERSION@/${BUNDLE_VER}/g" \
  "$ROOT/packaging/macos/Info.plist.tmpl" > "$APP/Contents/Info.plist"

ICONS="$WORK/icons"
bash "$ROOT/scripts/build/build-icons.sh" "$ICONS" >/dev/null
[ -f "$ICONS/AppIcon.icns" ] && cp "$ICONS/AppIcon.icns" "$APP/Contents/Resources/AppIcon.icns"

# 3. Embed canonical read-only bundle (never embed a pre-built .venv)
cp -R "$BUNDLE_DIR/bin" "$APP/Contents/Resources/bundle/"
cp -R "$BUNDLE_DIR/runtime" "$APP/Contents/Resources/bundle/"
rm -rf "$APP/Contents/Resources/bundle/runtime/.venv"
[ -d "$BUNDLE_DIR/install" ] && cp -R "$BUNDLE_DIR/install" "$APP/Contents/Resources/bundle/"
[ -d "$BUNDLE_DIR/licenses" ] && cp -R "$BUNDLE_DIR/licenses" "$APP/Contents/Resources/bundle/"
[ -f "$BUNDLE_DIR/manifest.json" ] && cp "$BUNDLE_DIR/manifest.json" "$APP/Contents/Resources/bundle/"

# 4. Optional Apple code-signing hook
if [ -n "${APPLE_SIGN_IDENTITY:-}" ]; then
  if [ -n "${APPLE_CERT_P12_BASE64:-}" ]; then
    TEMP_KEYCHAIN="$WORK/roami-signing.keychain-db"
    KEYCHAIN_PW="$(openssl rand -hex 16)"
    security create-keychain -p "$KEYCHAIN_PW" "$TEMP_KEYCHAIN"
    security set-keychain-settings -lut 21600 "$TEMP_KEYCHAIN"
    security unlock-keychain -p "$KEYCHAIN_PW" "$TEMP_KEYCHAIN"
    printf '%s' "$APPLE_CERT_P12_BASE64" | base64 --decode > "$WORK/cert.p12"
    security import "$WORK/cert.p12" -P "${APPLE_CERT_PASSWORD:-}" -A -t cert -f pkcs12 -k "$TEMP_KEYCHAIN"
    security list-keychain -d user -s "$TEMP_KEYCHAIN"
  fi
  echo "==> Signing Roami.app binaries inside-out with $APPLE_SIGN_IDENTITY"
  find "$APP/Contents/Resources/bundle/runtime/python" -type f \( -name '*.dylib' -o -name '*.so' -o -perm -111 \) -print0 | \
    while IFS= read -r -d '' bin; do
      if file "$bin" | grep -q 'Mach-O'; then
        codesign --force --options runtime --timestamp --sign "$APPLE_SIGN_IDENTITY" "$bin"
      fi
    done
  codesign --force --options runtime --timestamp --sign "$APPLE_SIGN_IDENTITY" "$APP/Contents/Resources/bundle/bin/roami-term"
  codesign --force --options runtime --timestamp --sign "$APPLE_SIGN_IDENTITY" "$APP/Contents/Resources/bundle/bin/roami"
  codesign --force --options runtime --timestamp --sign "$APPLE_SIGN_IDENTITY" "$APP/Contents/MacOS/Roami"
  codesign --force --options runtime --timestamp --sign "$APPLE_SIGN_IDENTITY" "$APP"
  codesign --verify --deep --strict "$APP"
else
  echo "UNSIGNED: APPLE_SIGN_IDENTITY not set; applying ad-hoc signature to Roami.app."
  codesign --force --deep --sign - "$APP" || true
fi

# 5. Assemble compressed read-only .dmg
DMG_STAGE="$WORK/dmg-stage"
mkdir -p "$DMG_STAGE"
cp -R "$APP" "$DMG_STAGE/Roami.app"
ln -s /Applications "$DMG_STAGE/Applications"

mkdir -p "$OUT_DIR"
OUT_DMG="$OUT_DIR/Roami-${FILE_VER}-darwin-${ARCH}.dmg"
rm -f "$OUT_DMG"
hdiutil create -volname "Roami" -srcfolder "$DMG_STAGE" -ov -format UDZO "$OUT_DMG" >/dev/null

# 6. Optional Apple notarization hook
if [ -n "${APPLE_SIGN_IDENTITY:-}" ]; then
  codesign --force --timestamp --sign "$APPLE_SIGN_IDENTITY" "$OUT_DMG"
  if [ -n "${APPLE_NOTARY_KEY_ID:-}" ] && [ -n "${APPLE_NOTARY_ISSUER_ID:-}" ] && [ -n "${APPLE_NOTARY_KEY_P8:-}" ]; then
    printf '%s' "$APPLE_NOTARY_KEY_P8" | base64 --decode > "$WORK/AuthKey.p8"
    xcrun notarytool submit "$OUT_DMG" \
      --key "$WORK/AuthKey.p8" \
      --key-id "$APPLE_NOTARY_KEY_ID" \
      --issuer "$APPLE_NOTARY_ISSUER_ID" \
      --wait
    xcrun stapler staple "$OUT_DMG"
  else
    echo "UNSIGNED-NOTARY: APPLE_NOTARY_* secrets not set; skipping notarization."
  fi
fi

(cd "$OUT_DIR" && shasum -a 256 "$(basename "$OUT_DMG")" > "$(basename "$OUT_DMG").sha256")
echo "built $OUT_DMG ($(du -h "$OUT_DMG" | cut -f1))"
