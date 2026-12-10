#!/usr/bin/env bash
set -euo pipefail

release_tag="$(cd "$(dirname "$0")/../../.." && pwd)/scripts/build/daily-release-tag.sh"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
# Git hooks can pass the main worktree's index and repository to this script.
while IFS= read -r name; do unset "$name"; done < <(git rev-parse --local-env-vars)
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null

git init -q "$fixture/repo"
git init -q --bare "$fixture/origin"
cd "$fixture/repo"
git remote add origin "$fixture/origin"
git -c user.name=Test -c user.email=test@example.invalid commit -qm first --allow-empty
first="$(git rev-parse HEAD)"
git tag v0.2.1
git tag dev-manual
git push -q origin --tags

expect_tag() {
  local label="$1" expected="$2" actual
  actual="$(bash "$release_tag" "$3" "$4")"
  if [[ "$actual" != "$expected" ]]; then
    printf 'FAIL: %s (expected %q, got %q)\n' "$label" "$expected" "$actual" >&2
    exit 1
  fi
  printf 'PASS: %s\n' "$label"
}

expect_tag 'first daily release with conventional tags present' dev-20261210 dev-20261210 "$first"
git -c user.name=Test -c user.email=test@example.invalid tag -am daily dev-20261210
git push -q origin --tags
expect_tag 'skip days without new commits' '' dev-20261211 "$first"

git -c user.name=Test -c user.email=test@example.invalid commit -qm next --allow-empty
next="$(git rev-parse HEAD)"
expect_tag 'skip another commit on a day already published' '' dev-20261210 "$next"
expect_tag 'publish the next day with a new commit' dev-20261211 dev-20261211 "$next"
git tag dev-20261211
git push -q origin --tags
expect_tag 'skip stale retries after a newer daily release' '' dev-20261210 "$first"
expect_tag 'skip an unchanged lightweight tag' '' dev-20261212 "$next"

git remote set-url origin "$fixture/missing"
if bash "$release_tag" dev-20261212 "$next" >/dev/null 2>&1; then
  printf 'FAIL: unavailable remote should fail the release plan\n' >&2
  exit 1
fi
printf 'PASS: unavailable remote fails the release plan\n'
