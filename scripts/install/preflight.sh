# scripts/install/preflight.sh — 系统检查/前置：打印平台横幅、建目录。
# 依赖 lib/install-log.sh 和 lib/platform.sh（已 source）。
# shellcheck shell=bash

preflight() {
    step "平台: ${PLAT_H} · 架构: ${ARCH_H} · 包管理器: ${PKG:-未知}"
    mkdir -p "$INSTALL_DIR" "$DATA_DIR/logs" "$DATA_DIR/groups"
}
