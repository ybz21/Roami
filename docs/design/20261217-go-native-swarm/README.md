<!-- design-summary: Go 原生极简 Swarm 内核技术设计与 6 阶段任务拆分（每 Swarm 独立 DB、任意换框架/模型、共享目录并发、Idle Tick/Cron 与 OKR 极简接入） -->
# Go 原生极简 Swarm 内核技术设计与任务拆分

- 入口总览：[index.html](index.html)
- UI 与交互原型：[prototype.html](prototype.html)（Swarm v2 群聊富文本、实时协作舞台动效、右侧复用 `FileView` 产物预览与桌面/手机双端适配）
  - 2026-12-18 评审修订：验收改为发群聊消息、状态由对话推导；执行器补齐 7 种，换执行器展示 4 步交接与切换时机；新增「待处理」默认 Tab 与只读「成员私信」视图；团队暂停常驻横幅；终端打开时可继续发消息；聊天正文限宽，右栏随画布缩放。
- 技术设计文档：[tech.html](tech.html)
- 任务拆分（边界 / 架构 / 接口）：[tasks.html](tasks.html)
- 现状与目标架构图：[swarm-architecture.html](../../architecture/swarm-architecture.html)

## 核心设计共识

1. **Go 原生内核**：直接在 Go 服务端实现 `internal/swarm` + `internal/api/swarm`，直连 `roami-term` 与模型网关，消除 Go ↔ Python 跨进程代理与多套状态机同步。
2. **每 Swarm 独立 DB 实例（物理防串）**：全局薄名录（`swarm-catalog.db`，1 表 8 字段）+ 每 Swarm 独立 `~/.roami/swarms/<swarm_id>/swarm.db`（7 张极简表），物理隔离不串库、不污染项目 Git 目录。
3. **共享 Project 目录并发，无目录锁、无设备隔离**：成员在同一项目目录并行运行，`roami chrome / adb` 直接走 CLI。
4. **身份与会话彻底解耦，任意换框架与换模型**：成员 = 稳定身份 +「长久主线任务」，底层执行器支持在 `Claude Code / Codex / mcode / OpenCode / Pi / Antigravity / Native` 与网关最新模型间 4 步热互切。
5. **协作五件套 + 纯对话验收**：长久主线与任务板 CRUD、群聊/私信与 `@` 自动唤醒、产物存储列表（验收走对话，不造审批状态机）、Idle Tick（轻量 Hook + PTY 静默兜底）+ 自定义 Cron 闹钟。
6. **OKR 极简扩展**：复用现有 Go `internal/okr` 与前端 5-Tab，补充 4 条 `roami okr` 薄 CLI 读写目标与看板指标。
