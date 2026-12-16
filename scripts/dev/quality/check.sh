#!/usr/bin/env bash
# Unified repository quality gate for local hooks and CI.
#
# Usage:
#   scripts/dev/quality/check.sh quick   # pre-commit friendly
#   scripts/dev/quality/check.sh full    # complete affected checks
#   scripts/dev/quality/check.sh release # all checks, regardless of changed paths
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
MODE="${1:-full}"
SUITE="${QUALITY_SUITE:-all}"

cd "$ROOT"

suite_enabled() {
  [ "$SUITE" = all ] || [ "$SUITE" = "$1" ]
}

section() {
  printf '\n==> %s\n' "$1"
}

changed_files() {
  if git rev-parse --verify HEAD >/dev/null 2>&1; then
    git -c core.quotePath=false diff --name-only --cached --diff-filter=ACMR
  else
    git -c core.quotePath=false diff --name-only --cached --diff-filter=ACMR
  fi
}

tracked_source_files() {
  git ls-files -z \
    '*.go' '*.py' '*.sh' '*.bash' '*.ts' '*.tsx' '*.js' '*.jsx' '*.mjs' '*.cjs' \
    ':!:frontend/dist/*' ':!:frontend/node_modules/*' |
    while IFS= read -r -d '' file; do
      [ ! -f "$file" ] || printf '%s\0' "$file"
    done
}

staged_files="$(changed_files || true)"
staged_matches() {
  [ -n "$staged_files" ] && printf '%s\n' "$staged_files" | grep -Eq "$1"
}

if suite_enabled audit; then
  section "CLI entry audit"
  node scripts/dev/quality/cli-entry-audit.mjs
  if [ "$MODE" != quick ] || staged_matches '^(scripts/|\.githooks/|docs/design/)'; then
    bash scripts/dev/selftest/install-storage-preflight.sh
    bash scripts/dev/selftest/install-release-discovery.sh
    bash scripts/dev/selftest/daily-release-tag.sh
    bash scripts/dev/selftest/install-antigravity-cli.sh
    bash scripts/dev/selftest/retired-session-entries.sh
    bash scripts/dev/selftest/python-check-scope.sh
    node --test scripts/dev/selftest/python-check-plan.test.mjs
    node --test scripts/dev/selftest/design-index.test.mjs
  fi

  section "Architecture boundary audit"
  python3 scripts/dev/quality/arch-boundary-audit.py
  if [ "$MODE" != quick ] || staged_matches '^scripts/dev/quality/arch-boundary-audit'; then
    python3 scripts/dev/quality/arch-boundary-audit-test.py
  fi

  section "Shell syntax"
  shell_files="$(git ls-files '*.sh' 'scripts/*.sh')"
  if [ -n "$shell_files" ]; then
    while IFS= read -r f; do
      [ -f "$f" ] || continue
      bash -n "$f"
    done <<< "$shell_files"
  fi

  section "Go formatting"
  go_files="$(git ls-files '*.go')"
  if [ -n "$go_files" ]; then
    unformatted="$(gofmt -l $(printf '%s\n' "$go_files" | while IFS= read -r f; do [ ! -f "$f" ] || printf '%s\n' "$f"; done))"
    if [ -n "$unformatted" ]; then
      printf 'Go files need gofmt:\n%s\n' "$unformatted" >&2
      exit 1
    fi
  fi
fi

python_plan="$(node scripts/dev/quality/python-check-plan.mjs "$MODE" --lines)"
python_enabled() {
  [[ $'\n'"$python_plan"$'\n' == *$'\n'"$1=true"$'\n'* ]]
}
section "Python check plan"
printf '%s\n' "$python_plan"
if (suite_enabled go || suite_enabled python) && python_enabled python && ! command -v uv >/dev/null 2>&1; then
  echo "uv is missing. Install uv, then run: cd agent-runtime && uv sync --frozen" >&2
  exit 1
fi
if suite_enabled python && { [ "$MODE" != quick ] || staged_matches '^skills/catalog/'; }; then
  for profile in presentation tabular market video; do
    if python_enabled "$profile"; then
      bash scripts/dev/quality/python-skill-dependencies.sh "$profile"
    fi
  done
fi
if suite_enabled go; then
  if python_enabled go; then
    if [ "$MODE" = quick ]; then
      mapfile -t changed_go_pkgs < <(
        printf '%s\n' "$staged_files" |
          grep -E '\.go$' |
          while IFS= read -r f; do
            [ -f "$f" ] || continue
            printf './%s\n' "$(dirname "$f")"
          done | sort -u
      )
      if [ "${#changed_go_pkgs[@]}" -gt 0 ]; then
        section "Go vet (changed packages)"
        go vet "${changed_go_pkgs[@]}"
        section "Go tests (changed packages)"
        go test "${changed_go_pkgs[@]}"
      else
        section "Go tests skipped in quick mode (no staged .go files)"
      fi
    else
      section "Go vet"
      go vet ./...
      section "Go tests"
      go test ./...
    fi
  else
    section "Go tests skipped (no related changes)"
  fi
fi
if suite_enabled python; then
  if python_enabled runtime; then
    section "Python Agent runtime"
    if [ "$MODE" = quick ]; then
      mapfile -t changed_py_tests < <(
        printf '%s\n' "$staged_files" |
          grep -E '^agent-runtime/tests/test_.*\.py$' |
          sed 's|^agent-runtime/||' |
          while IFS= read -r f; do
            [ -f "agent-runtime/$f" ] || continue
            printf '%s\n' "$f"
          done | sort -u
      )
      (
        cd agent-runtime &&
          uv sync --frozen --quiet &&
          uv run --frozen ruff check src tests &&
          uv run --frozen ruff format --check src tests &&
          if [ "${#changed_py_tests[@]}" -gt 1 ]; then
            uv run --frozen pytest -q -n auto --dist loadfile "${changed_py_tests[@]}"
          elif [ "${#changed_py_tests[@]}" -eq 1 ]; then
            uv run --frozen pytest -q "${changed_py_tests[@]}"
          fi
      )
    else
      if python_enabled rsi; then
        (cd agent-runtime && uv sync --frozen --quiet && uv run --frozen ruff check src tests && uv run --frozen ruff format --check src tests && uv run --frozen pytest -q -n auto --dist loadfile)
      else
        (cd agent-runtime && uv sync --frozen --quiet && uv run --frozen ruff check src tests && uv run --frozen ruff format --check src tests && uv run --frozen pytest -q -n auto --dist loadfile --ignore-glob='tests/test_improvement_*.py' --ignore-glob='tests/test_evaluation_*.py' --ignore-glob='tests/test_native_evaluation_*.py')
      fi
    fi
  else
    section "Python Agent runtime skipped (no related changes)"
  fi

  if [ "$MODE" != quick ] || staged_matches '^skills/catalog/'; then
    for profile in presentation tabular market video; do
      if python_enabled "$profile"; then
        section "Python Skill: $profile"
        bash scripts/dev/quality/python-skill-check.sh "$profile"
      fi
    done
  fi
fi

if suite_enabled frontend; then
  run_frontend=false
  if [ "$MODE" = quick ]; then
    staged_matches '^frontend/' && run_frontend=true || true
  elif python_enabled frontend; then
    run_frontend=true
  fi
  if [ "$run_frontend" = true ]; then
    section "Frontend checks"
    if [ ! -d frontend/node_modules ]; then
      echo "frontend/node_modules is missing. Run: cd frontend && npm install" >&2
      exit 1
    fi
    (cd frontend && npm run i18n:check)
    (cd frontend && npm run hover:check)
    (cd frontend && npm run typecheck)
    if [ "$MODE" != quick ]; then
      section "Frontend tests"
      (cd frontend && npx vitest run)

      section "Frontend build"
      (cd frontend && NODE_OPTIONS=--max-old-space-size=4096 npx vite build && node scripts/compress-dist.mjs)
    fi
  else
    section "Frontend checks skipped (no related changes)"
  fi
fi

if suite_enabled audit; then
  section "Secret scan"
  mapfile -d '' -t scan_files < <(tracked_source_files)
  if [ "${#scan_files[@]}" -gt 0 ]; then
    if grep -nEI '(api[_-]?key|secret|token|password|passwd|private[_-]?key)[[:space:]]*[:=][[:space:]]*["'\''][^"'\'']{12,}' "${scan_files[@]}"; then
      echo "Potential hard-coded secret found. Move secrets to .env or documented configuration." >&2
      exit 1
    else
      scan_status=$?
      if [ "$scan_status" -ne 1 ]; then
        echo "Secret scan failed to read source files." >&2
        exit "$scan_status"
      fi
    fi
  fi

  section "Staged file policy"
  staged="$(changed_files || true)"
  if [ -n "$staged" ]; then
    if printf '%s\n' "$staged" | grep -Eq '(^|/)(node_modules|dist|coverage)/'; then
      echo "Generated dependency/build output is staged. Remove node_modules, dist, or coverage files from the commit." >&2
      exit 1
    fi
    if printf '%s\n' "$staged" | grep -Eq '(^|/)\.env$'; then
      echo ".env must not be committed. Use configs/config.yaml.template for documented config instead." >&2
      exit 1
    fi
    # 按内容拦编译产物：上面两条按名字认，而名字永远认不出下一个意外——
    # 一个 34MB 的后端二进制曾经落在 .gitignore 没盖住的路径上，就这么进了一次提交。
    # 仓库里最大的正经文件也就几百 KB，1MB 以上的二进制一律当误提交。
    while IFS= read -r f; do
      [ -n "$f" ] && [ -f "$f" ] || continue
      size="$(wc -c < "$f" | tr -d ' ')"
      [ "$size" -gt 1048576 ] || continue
      grep -Iq . "$f" 2>/dev/null && continue   # -I：二进制文件永不匹配
      echo "$f is a $((size / 1024 / 1024))MB binary. Build output must not be committed — add it to .gitignore." >&2
      exit 1
    done <<EOF
$staged
EOF
  fi
fi

section "Quality gate passed"
