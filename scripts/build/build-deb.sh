#!/usr/bin/env bash
# Build a Debian/Ubuntu .deb package from the canonical complete bundle.
#
# Usage:
#   scripts/build/build-deb.sh [--bundle-dir DIR | --archive TAR.GZ] [--arch amd64|arm64] [--version VER] [--out-dir DIR]
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

ARCH="${ROAMI_DEB_ARCH:-$(go env GOARCH 2>/dev/null || dpkg --print-architecture)}"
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
  amd64|arm64) ;;
  *) echo "Unsupported Debian arch: $ARCH (expected amd64 or arm64)" >&2; exit 2 ;;
esac

command -v dpkg-deb >/dev/null 2>&1 || { echo "dpkg-deb is required to build .deb packages" >&2; exit 1; }

if [ -z "$BUNDLE_DIR" ] && [ -z "$ARCHIVE" ]; then
  ARCHIVE="$ROOT/backend/dist/roami-linux-${ARCH}.tar.gz"
fi

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

if [ -z "$BUNDLE_DIR" ]; then
  [ -f "$ARCHIVE" ] || { echo "Bundle archive not found: $ARCHIVE" >&2; exit 1; }
  BUNDLE_DIR="$WORK/bundle"
  mkdir -p "$BUNDLE_DIR"
  tar -xzf "$ARCHIVE" -C "$BUNDLE_DIR"
fi

[ -f "$BUNDLE_DIR/bin/roami" ] || { echo "Bundle missing bin/roami: $BUNDLE_DIR" >&2; exit 1; }
[ -d "$BUNDLE_DIR/runtime" ] || { echo "Bundle missing runtime/: $BUNDLE_DIR" >&2; exit 1; }

DEB_VERSION="$(python3 "$ROOT/scripts/build/release-version.py" "$VERSION" --field deb --run-number "${GITHUB_RUN_NUMBER:-0}")"
STAGE="$WORK/pkg"
mkdir -p \
  "$STAGE/DEBIAN" \
  "$STAGE/usr/lib/roami" \
  "$STAGE/usr/bin" \
  "$STAGE/usr/lib/systemd/user" \
  "$STAGE/usr/lib/systemd/system" \
  "$STAGE/usr/share/applications" \
  "$STAGE/usr/share/bash-completion/completions" \
  "$STAGE/usr/share/icons/hicolor/192x192/apps" \
  "$STAGE/usr/share/icons/hicolor/512x512/apps" \
  "$STAGE/usr/share/icons/hicolor/scalable/apps"

# Copy canonical read-only payload into /usr/lib/roami (never include pre-built .venv).
cp -a "$BUNDLE_DIR/bin" "$STAGE/usr/lib/roami/"
cp -a "$BUNDLE_DIR/runtime" "$STAGE/usr/lib/roami/"
rm -rf "$STAGE/usr/lib/roami/runtime/.venv"
[ -d "$BUNDLE_DIR/install" ] && cp -a "$BUNDLE_DIR/install" "$STAGE/usr/lib/roami/"
[ -d "$BUNDLE_DIR/licenses" ] && cp -a "$BUNDLE_DIR/licenses" "$STAGE/usr/lib/roami/"
[ -f "$BUNDLE_DIR/manifest.json" ] && cp -a "$BUNDLE_DIR/manifest.json" "$STAGE/usr/lib/roami/"
cp "$ROOT/packaging/deb/roami-open-desktop.sh" "$STAGE/usr/lib/roami/bin/roami-open-desktop"
chmod 0755 "$STAGE/usr/lib/roami/bin/roami" "$STAGE/usr/lib/roami/bin/roami-open-desktop"
[ -f "$STAGE/usr/lib/roami/bin/roami-term" ] && chmod 0755 "$STAGE/usr/lib/roami/bin/roami-term"

# CLI symlinks in /usr/bin
ln -s ../lib/roami/bin/roami "$STAGE/usr/bin/roami"
ln -s ../lib/roami/bin/roami "$STAGE/usr/bin/roam"
if [ -f "$STAGE/usr/lib/roami/bin/roami-term" ]; then
  ln -s ../lib/roami/bin/roami-term "$STAGE/usr/bin/roami-term"
fi

# Systemd units & desktop entry
cp "$ROOT/packaging/deb/roami.user.service" "$STAGE/usr/lib/systemd/user/roami.service"
cp "$ROOT/packaging/deb/roami@.service" "$STAGE/usr/lib/systemd/system/roami@.service"
cp "$ROOT/packaging/deb/roami.desktop" "$STAGE/usr/share/applications/roami.desktop"
chmod 0644 \
  "$STAGE/usr/lib/systemd/user/roami.service" \
  "$STAGE/usr/lib/systemd/system/roami@.service" \
  "$STAGE/usr/share/applications/roami.desktop"

# Icons
ICONS="$WORK/icons"
bash "$ROOT/scripts/build/build-icons.sh" "$ICONS" >/dev/null
[ -f "$ICONS/roami-192.png" ] && cp "$ICONS/roami-192.png" "$STAGE/usr/share/icons/hicolor/192x192/apps/roami.png"
[ -f "$ICONS/roami-512.png" ] && cp "$ICONS/roami-512.png" "$STAGE/usr/share/icons/hicolor/512x512/apps/roami.png"
[ -f "$ICONS/roami.svg" ] && cp "$ICONS/roami.svg" "$STAGE/usr/share/icons/hicolor/scalable/apps/roami.svg"

# Static bash completion when executable runs on host
if "$STAGE/usr/lib/roami/bin/roami" completion > "$STAGE/usr/share/bash-completion/completions/roami" 2>/dev/null; then
  chmod 0644 "$STAGE/usr/share/bash-completion/completions/roami"
else
  rm -f "$STAGE/usr/share/bash-completion/completions/roami"
fi

# Maintainer scripts
for script in preinst postinst prerm postrm; do
  cp "$ROOT/packaging/deb/$script" "$STAGE/DEBIAN/$script"
  chmod 0755 "$STAGE/DEBIAN/$script"
done

INSTALLED_SIZE="$(du -sk "$STAGE/usr" | awk '{print $1}')"
sed \
  -e "s/@DEB_VERSION@/${DEB_VERSION}/g" \
  -e "s/@DEB_ARCH@/${ARCH}/g" \
  -e "s/@INSTALLED_SIZE@/${INSTALLED_SIZE}/g" \
  "$ROOT/packaging/deb/control.tmpl" > "$STAGE/DEBIAN/control"
chmod 0644 "$STAGE/DEBIAN/control"

mkdir -p "$OUT_DIR"
chmod 0755 "$STAGE" "$STAGE/DEBIAN"
chmod -R go-w "$STAGE/DEBIAN" "$STAGE/usr"
OUT_DEB="$OUT_DIR/roami_${DEB_VERSION}_${ARCH}.deb"
dpkg-deb --root-owner-group --build "$STAGE" "$OUT_DEB"

# Optional GPG signing hook
if [ -n "${DEB_GPG_PRIVATE_KEY:-}" ]; then
  if command -v dpkg-sig >/dev/null 2>&1 && command -v gpg >/dev/null 2>&1; then
    GPG_HOME="$WORK/gnupg"
    mkdir -p "$GPG_HOME"
    chmod 0700 "$GPG_HOME"
    printf '%s' "$DEB_GPG_PRIVATE_KEY" | base64 -d | gpg --homedir "$GPG_HOME" --batch --import
    KEY_ID="$(gpg --homedir "$GPG_HOME" --list-secret-keys --with-colons | awk -F: '$1=="sec"{print $5; exit}')"
    if [ -n "${DEB_GPG_PASSPHRASE:-}" ]; then
      GNUPGHOME="$GPG_HOME" dpkg-sig --sign builder -k "$KEY_ID" -g "--batch --yes --pinentry-mode loopback --passphrase-fd 0" "$OUT_DEB" <<< "$DEB_GPG_PASSPHRASE"
    else
      GNUPGHOME="$GPG_HOME" dpkg-sig --sign builder -k "$KEY_ID" -g "--batch --yes" "$OUT_DEB"
    fi
    echo "Signed $OUT_DEB with GPG key $KEY_ID"
  else
    echo "WARNING: DEB_GPG_PRIVATE_KEY is set but dpkg-sig/gpg is missing; leaving UNSIGNED." >&2
  fi
else
  echo "UNSIGNED: DEB_GPG_PRIVATE_KEY not set; skipping .deb GPG signature."
fi

(cd "$OUT_DIR" && sha256sum "$(basename "$OUT_DEB")" > "$(basename "$OUT_DEB").sha256")
echo "built $OUT_DEB ($(du -h "$OUT_DEB" | cut -f1))"
