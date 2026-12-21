#!/usr/bin/env bash
# 构建「单一自包含」roami 二进制：把前端(frontend/dist)与 ttmux CLI 内嵌进后端。
#
# 用法：
#   scripts/build/build-roami.sh                 # 构建当前平台 → backend/dist/roami-<os>-<arch>
#   GOOS=darwin GOARCH=arm64 scripts/build/build-roami.sh
#   SKIP_FRONTEND=1 GOOS=linux GOARCH=arm64 scripts/build/build-roami.sh   # 复用已构建前端（CI 多目标时）
#
# 结束后会把内嵌占位文件还原，保持工作树干净（避免误提交构建产物）。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

GOOS="${GOOS:-$(go env GOOS)}"
GOARCH="${GOARCH:-$(go env GOARCH)}"
OUT="${OUT:-backend/dist/roami-$GOOS-$GOARCH}"
TERM_OUT="${TERM_OUT:-backend/dist/roami-term-$GOOS-$GOARCH}"

WEBUI_DIST="internal/webui/site"

restore() {
  rm -rf "$WEBUI_DIST"; mkdir -p "$WEBUI_DIST"; echo keep > "$WEBUI_DIST/.gitkeep"
}
trap restore EXIT

# 1) 前端构建（架构无关；SKIP_FRONTEND=1 时复用已构建的 frontend/dist）
if [ "${SKIP_FRONTEND:-0}" != "1" ]; then
  ( cd frontend && npm ci && npm run build )
fi
[ -f frontend/dist/index.html ] || { echo "frontend/dist 未构建"; exit 1; }

# 2) 前端产物 → 后端内嵌目录
rm -rf "$WEBUI_DIST"; mkdir -p "$WEBUI_DIST"
cp -r frontend/dist/. "$WEBUI_DIST/"
[ -s "$WEBUI_DIST/index.html" ] || { echo "内嵌前端失败: $WEBUI_DIST/index.html 缺失" >&2; exit 1; }

# 4) 编译 roami（内嵌前端 + CLI）与原生终端宿主 roami-term
mkdir -p "$(dirname "$OUT")" "$(dirname "$TERM_OUT")"
VER="${ROAMI_BUILD_VERSION:-dev}"
CHANNEL="${ROAMI_BUILD_CHANNEL:-release}"
case "$CHANNEL" in release|development) ;; *) echo "Unknown build channel: $CHANNEL" >&2; exit 1 ;; esac
CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
  go build -ldflags "-X main.version=${VER} -X main.buildChannel=${CHANNEL}" -o "$ROOT/$OUT" ./cmd/roami
CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
  go build -ldflags "-X main.version=${VER}" -o "$ROOT/$TERM_OUT" ./cmd/roami-term

echo "built $OUT ($(du -h "$OUT" | cut -f1))"
echo "built $TERM_OUT ($(du -h "$TERM_OUT" | cut -f1))"
