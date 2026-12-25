<!-- design-summary: IM 连接器双向打通方案：复用 SuperWork 连接器与 Hook 沙箱，实现 Plugin→CLI/Capability 自动绑定、对话一句话发消息、以及消息流入首页个人智能体与对话式动态规则脚本 -->
# IM 连接器与飞书/钉钉双向打通方案

将本地 `super-work` 的多平台个人账号连接器（飞书、钉钉、邮箱、Slack、GitHub）、统一消息工作区与 Hook 规则沙箱引入 Roami，打通 **出站（一句话自动发消息）** 与 **入站（SuperWork 消息流入首页个人智能体 + 对话生成与动态调整规则脚本）** 的完整双向闭环。

## 核心结论

- **定位选择**：采用 **「插件承载业务连接器 + 平台提供通用绑定底座」**。连接器直接升级现有内置插件 `roam.im-bridge`（保留原插件 ID 兼容现有机器人管家与通知配置，快捷 CLI 为 `roami im-bridge <subcmd>`，Agent 工具名为 `im_bridge_*`），平台层补齐 `Plugin → Roami CLI / Agent ToolDirectory` 自动注册与 `PluginWebview` 托管。
- **出站（一句话发消息）**：扩展 `manifest.Contributes.Commands` 声明参数 Schema 与风险等级；插件启用后自动开放 `roami im-bridge` CLI 并同步到 `agent-runtime` 的 `/v1/tool-directory`，支持查人消歧、确认卡/白名单发信、幂等键防重与真实平台回执；`confirm-send` / `ui-send` 仅限用户 UI 触发（`ExposeToAgent=false`），Agent 无法绕过确认门禁。
- **入站（打通首页个人智能体，Phase 4 规划中）**：规划通过本机受控通路将 IM 消息事件注入首页个人智能体（`main-conversation`），支持实时 / 平台未读延迟 / 定时汇总触发，以及仅摘要 / 起草回复 / 白名单自动回复 / 派生任务四档执行。
- **对话式动态规则脚本**：已落地 `rules.py` 版本化管理（`rule-get`/`rule-draft`/`rule-preview`/`rule-publish`/`rule-rollback` 与 `inbound-config`）及前端内嵌工作区；基于 `hook_runner.py` 真实 Python 沙箱执行与 `POST /v1/main-conversation/inbound-events` 真实唤醒将在 Phase 4 接入。

## 当前实现状态

- **已落地（Phase 1–4 核心闭环）**：
  - Plugin→CLI/Agent 自动绑定底座（`manifest.CommandContrib` 扩展、`agent-capabilities.json` 快照、`ToolDirectory` 热加载）；
  - `roam.im-bridge` 多账号连接器、跨租户搜人消歧、不可绕过的发信策略门禁 + 一次性 `confirm_token`（`pending-list` / `confirm-send` / `ui-send` 均 `ExposeToAgent=false`）；
  - 飞书/钉钉 CLI OAuth 授权验证命令（`oauth-start` / `oauth-status`）与 `sync` 评估触发命令；
  - 真实 Python 隔离沙箱（`rule_runner.py`：AST 检查 + CPU/内存/文件限制 + 受限内建白名单）驱动 `rule-draft`/`rule-preview` 与入站门禁（静默时段、每小时限流、`max_action` 天花板裁剪）；
  - `agent-runtime` 入站路由 `POST /v1/main-conversation/inbound-events`（按 `eventUid` 幂等提交至首页主会话并唤醒个人智能体）与内嵌 Webview UI（含待确认发信卡片与 OAuth 授权入口）。

## 文档导航

- [方案总览（index.html）](./index.html) — 背景、插件 vs 平台能力选型对比、双向数据通路全览
- [产品与交互设计（product.html）](./product.html) — 出站一句话发消息、入站个人智能体配置、触发/执行模式与对话式动态规则体验
- [可交互原型（prototype.html）](./prototype.html) — 高保真 5 场景交互原型（插件入口、SuperWork 风格消息工作区、连接器向导、一句话自动发消息、**个人智能体入站与对话动态改规则脚本**，支持深浅色与手机视口）
- [插件与连接器统一页面原型（unified-plugins-prototype.html）](./unified-plugins-prototype.html) — 参照 Antigravity 插件页设计，将飞书、钉钉、邮箱（IMAP/POP3/SMTP）、Slack、GitHub 连接器与系统插件统一进「能力 → 插件」市场目录，并支持 SuperWork 一键迁入
- [技术架构与原型（tech.html）](./tech.html) — SuperWork 嵌入方案、Plugin→CLI/Capability 自动绑定协议、入站通路与 `rules.py` 规则沙箱引擎、完整 CLI JSON 契约与安全路线图
