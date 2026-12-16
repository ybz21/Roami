<!-- design-summary: 四形态统一发版打包方案：完整运行包 + 启动脚本、Linux deb、macOS dmg（含菜单栏 Roami.app）与 Windows msi，统一只读载荷/可写环境边界、Windows 适配缺口审计、升级回滚契约、签名预留钩子与 CI 矩阵 -->
# 多形态发版打包方案（Release Packaging）

统一 Roami 发版产物体系，从单一规范完整运行包（`roami` + `roami-term` + 独立 Python 运行时 + 哈希锁定离线 wheels）派生四种面向不同用户与部署环境的交付形态：**二进制 + 启动脚本**、**Linux `.deb`**、**macOS `.dmg`（含菜单栏 `Roami.app`）**、**Windows `.msi`**，同时保持现有 `install.sh` 一键脚本 100% 向后兼容，并为后续商业签名/公证预留标准钩子。

- [设计总览（index.html）](index.html) — 发版产物矩阵、统一派生架构图、核心架构决策（只读载荷与可写 `.venv` 分离、Windows 缺口实测）与分阶段落地路线
- [产品与体验设计（product.html）](product.html) — 四类形态的目标用户与安装/首启/升级/卸载路径、macOS 菜单栏 `Roami.app` 交互规格、Linux/Windows 服务与未签名引导
- [技术实现设计（tech.html）](tech.html) — 统一运行时路径与 `manifest.json` 契约、四类打包脚本与目录布局、Windows 编译与 IPC/进程托管改造、签名钩子、CI/CD 流水线与验收矩阵

关联基线：[三平台原生终端（20261120-native-pty）](../20261120-native-pty/README.md)
