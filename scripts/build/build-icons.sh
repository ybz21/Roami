#!/usr/bin/env bash
# Generate platform icons (.icns, .ico, PNG sizes) from frontend/public/logo-mark-512.png.
# Usage: scripts/build/build-icons.sh <output-dir>
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUT="${1:?output directory required}"
SRC_PNG="$ROOT/frontend/public/logo-mark-512.png"
SRC_SVG="$ROOT/frontend/public/logo-mark.svg"

[ -f "$SRC_PNG" ] || { echo "Missing source icon: $SRC_PNG" >&2; exit 1; }
mkdir -p "$OUT"
cp "$SRC_PNG" "$OUT/roami-512.png"
[ -f "$ROOT/frontend/public/logo-mark-192.png" ] && cp "$ROOT/frontend/public/logo-mark-192.png" "$OUT/roami-192.png"
[ -f "$SRC_SVG" ] && cp "$SRC_SVG" "$OUT/roami.svg"

# macOS .icns (native sips + iconutil on Darwin)
if [ "$(uname -s)" = "Darwin" ] && command -v sips >/dev/null && command -v iconutil >/dev/null; then
  ICONSET="$OUT/AppIcon.iconset"
  rm -rf "$ICONSET"
  mkdir -p "$ICONSET"
  for sz in 16 32 128 256 512; do
    sips -z "$sz" "$sz" "$SRC_PNG" --out "$ICONSET/icon_${sz}x${sz}.png" >/dev/null
    sz2=$((sz * 2))
    if [ "$sz2" -le 512 ]; then
      sips -z "$sz2" "$sz2" "$SRC_PNG" --out "$ICONSET/icon_${sz}x${sz}@2x.png" >/dev/null
    else
      cp "$SRC_PNG" "$ICONSET/icon_${sz}x${sz}@2x.png"
    fi
  done
  iconutil -c icns "$ICONSET" -o "$OUT/AppIcon.icns"
  rm -rf "$ICONSET"
fi

# Windows .ico via Pillow when available (or Python fallback)
if command -v python3 >/dev/null; then
  python3 - "$SRC_PNG" "$OUT/roami.ico" <<'PY' || true
import sys
from pathlib import Path

src, dst = Path(sys.argv[1]), Path(sys.argv[2])
try:
    from PIL import Image
except ImportError:
    sys.exit(0)

img = Image.open(src).convert("RGBA")
img.save(dst, format="ICO", sizes=[(16, 16), (32, 32), (48, 48), (64, 64), (128, 128), (256, 256)])
PY
fi

echo "generated icons in $OUT"
