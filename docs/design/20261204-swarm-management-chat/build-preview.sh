#!/usr/bin/env bash
set -euo pipefail

design_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_dir="$(cd "$design_dir/../../.." && pwd)"
output="$design_dir"
if (( $# > 0 )); then
  if [[ $# != 1 || "$1" != /* ]]; then
    echo "Usage: bash build-preview.sh [/absolute/output-directory]" >&2
    exit 2
  fi
  output="$(realpath -m "$1")"
  if [[ "$output" == "$repo_dir" || "$output" == "$repo_dir/"* || "$repo_dir" == "$output/"* || "$output" == / ]]; then
    echo "Choose an output directory outside the repository." >&2
    exit 2
  fi

  mkdir -p "$output/assets"
  cp "$design_dir/"{README.md,acceptance.md,index.html,product.html,prototype.html,tech.html} "$output/"
  for asset in "$design_dir/assets/"*; do
    case "${asset##*/}" in
      office.js|conversation-preview.js|conversation-preview.css) ;;
      *) cp "$asset" "$output/assets/" ;;
    esac
  done
fi

"$repo_dir/frontend/node_modules/.bin/esbuild" "$design_dir/office-entry.ts" \
  --bundle --minify --format=iife --global-name=RoamiOffice --legal-comments=inline \
  --outfile="$output/assets/office.js"

NODE_PATH="$repo_dir/frontend/node_modules" "$repo_dir/frontend/node_modules/.bin/esbuild" "$design_dir/conversation-entry.tsx" \
  --bundle --minify --jsx=automatic --format=iife --global-name=RoamiConversation --legal-comments=inline --loader:.svg=dataurl \
  --outfile="$output/assets/conversation-preview.js"
