#!/usr/bin/env bash
set -euo pipefail

tag="$1"
commit="$2"
pattern='refs/tags/dev-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]'
refs="$(git ls-remote --tags --sort=-refname origin "$pattern" "$pattern^{}")"
read -r last_commit last_ref <<< "${refs%%$'\n'*}"
last_tag="${last_ref#refs/tags/}"
last_tag="${last_tag%'^{}'}"

if [[ -n "$last_tag" && ! "$tag" > "$last_tag" ]]; then
  printf 'Skipping %s because %s is already tagged.\n' "$tag" "$last_tag" >&2
elif [[ "$commit" == "$last_commit" ]]; then
  printf 'Skipping %s because %s already contains this commit.\n' "$tag" "$last_tag" >&2
else
  printf '%s\n' "$tag"
fi
