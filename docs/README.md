# Roami 文档

## 使用与部署

| 文档 | 内容 |
| --- | --- |
| [功能列表](./features.zh-CN.md) · [English](./features.md) | 按能力查找产品功能 |
| [中文路线图](../ROADMAP.zh-CN.md) · [Roadmap](../ROADMAP.md) | RSI 自进化、SuperWork 数字分身与 OKR 自动执行 |
| [安装与部署](./install/README.md) | CLI 安装、Web 控制台、远程访问与故障排查 |
| [Agent UI SDK 第三方集成指南](./integration/sdk-integration.md) · [效果展示](./integration/index.html) | 远程 Roami 地址接入、BFF 换票、React / Web Component / Iframe 嵌入、截图示例与 Skill / MCP / 工作目录注入 |
| [手机与 Android App](./deploy/mobile.md) | 安装、签名、通知与构建 |
| [产品演进](./product-evolution/README.md) | 产品各阶段的关键提交与版本依据 |

## 现行架构

- [整体架构图（HTML）](./architecture/roami-architecture.html)总览 Go 宿主、CLI、存储、模型网关、Agent Runtime 与前端分层及依赖关系。
- [统一 CLI 入口](../cmd/roami/cli.go)与[子命令实现](../internal/cli/)说明命令如何注册和分派。
- [Web 服务端](../internal/server/README.md)说明 Go 服务分层、本地开发和构建方式。
- [Agent Runtime](../agent-runtime/README.md)说明 Python 执行服务、存储与 Go 宿主的边界。
- [插件开发](../plugins/README.md)说明插件清单、生命周期与开发流程。

## 开发规范

- [仓库规则](../AGENTS.md)与[提交约定](./development/commit-convention.md)覆盖变更、验证和提交流程。
- [Roami UI 设计规范](./development/ui-design-system.md)、[手机 Material 细则](./development/mobile-material-ui.md)、[国际化规范](./development/i18n.md)与 [Web UI 验收清单](./development/web-ui-checklist.md)覆盖前端开发和真机验收。
- [会话 CLI](./development/session-cli.md)与[浏览器 CLI](./development/chrome-cli.md)记录现行命令和操作方式。
- [前端独立原型](../frontend/prototypes/README.md)记录原型入口、构建脚本和归档快照。

## 设计归档

[设计索引](./design/README.md)收录按日期归档的提案、原型、修订与验收记录，也保留按主题组织的历史设计入口。新增提案归入 `docs/design/YYYYMMDD-topic/`，由主题的 `README.md` 链接相关材料。
