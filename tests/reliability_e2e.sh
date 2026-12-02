#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
launcher=scripts/dev/isolated-roami.sh
scope=
cleanup() {
  if [[ -n "$scope" ]]; then
    "$launcher" "$scope" --stop
    scope=
  fi
}
trap cleanup EXIT

isolated_test() {
  scope=$(mktemp -d /tmp/roami-reliability.XXXXXX)
  "$launcher" "$scope" "$@"
  cleanup
}

run_guard() {
  isolated_test env ROAMI_NATIVE_MEMORY_SCOPE_TEST=1 go test -count=1 -v ./cmd/roami-term -run '^TestNativePaneMemoryIsolation$'
  isolated_test env ROAMI_NATIVE_MEMORY_SCOPE_TEST=1 go test -count=1 -v ./cmd/roami -run '^TestNativeCLIMemoryOverrideIsPerInvocation$'
  isolated_test go test -count=1 -v ./internal/api -run '^TestNativeSessionProcessesIncludesBackgroundWindows$'
}

run_revive() {
  isolated_test go test -count=1 -v ./internal/api ./internal/terminal/pty -run '^TestDormant(SessionClose|LegacySessionRevivesOnNativeHost)$'
  local binary_dir
  binary_dir=$(mktemp -d /tmp/roami-reliability-bin.XXXXXX)
  go build -o "$binary_dir/" ./cmd/roami ./cmd/roami-term
  ROAMI_BIN="$binary_dir/roami" bash internal/cli/db/testdata/dormant-ledger.sh
}

run_ui() {
  (
    cd frontend
    npx vitest run src/components/sessions/native-session-list.test.tsx \
      src/components/sessions/SessionMemoryControl.test.tsx \
      src/components/sessions/SessionProcesses.test.tsx \
      src/components/sessions/SessionProcesses.behavior.test.tsx
  )
}

case "${1:-all}" in
  guard) run_guard ;;
  revive) run_revive ;;
  ui) run_ui ;;
  all) run_guard; run_revive; run_ui ;;
  *) echo "Usage: $0 [all|guard|revive|ui]" >&2; exit 2 ;;
esac
