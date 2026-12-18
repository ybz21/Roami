#!/usr/bin/env bash
# Assemble the static site into OUT (default _site); images come from docs/ so they stay single-sourced.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/_site}"
rm -rf "$OUT"
mkdir -p "$OUT/assets"
cp "$ROOT"/site/index.html "$ROOT"/site/style.css "$ROOT"/site/main.js "$OUT/"
cp "$ROOT"/docs/assets/logo-mobius.svg "$ROOT"/docs/assets/roami-agent-gods.webp "$OUT/assets/"
cp "$ROOT"/docs/screenshots/current/*.webp "$OUT/assets/"
touch "$OUT/.nojekyll"
echo "site built: $OUT"
