<!-- design-summary: 将 Roami 多智能体控制台产品化为可独立发布与远程接入的 Agent UI SDK（v2 升级：复用 Roami 原生对话+右侧文件内核、持久化会话列表与清空/新建、四层多用户隔离、上传 Skill 压缩包/目录与导入 MCP 配置）。 -->

# Roami Agent UI SDK 设计方案（v1 → v2 演进）

把 Roami 的多智能体控制台抽象为**可独立发布的 UI SDK（`@roami/agent-sdk` 系列包）**，方便第三方平台（内部研发平台、IDE、低代码平台、多租户 SaaS 工作台等）以 React 组件、Web Component 或托管 Iframe 三种形态嵌入，开箱获得**动态多智能体选择（Claude Code、Codex、OpenCode、Pi、Antigravity、MiniMax Code 及未来新注册智能体）**、**Roami 原生渲染对话 + 实时终端 + 右侧文件工作区**、**持久化会话列表与多用户隔离**，并支持**代码注入 + 界面上传 Skill 压缩包/目录与 MCP 配置**。

---

## v2 架构升级总纲（2026-12-10 复盘与重构）

v1 在 ChemMind 真实联调中暴露出三个**结构性致命短板**：① SDK 内手搓极简气泡壳，没有复用 Roami 主前端的真实渲染对话内核（折叠推理、合并工具卡、底部「实时输出（终端）」小窗、模型切换、中止按钮与右侧文件预览）；② 组件 mount/切换视图无条件新建一次性内存会话，刷新或切换即丢正在跑的对话，且没有会话列表与清空/新建闭环；③ 直接软链宿主机 `~/.claude/{projects,sessions}` 与 `~/.codex/sessions`，缺乏多用户强属主校验与隔离，存在历史串台与越权风险。

v2 从**提供基础能力底座**的思路进行系统重构，核心涵盖四大支柱：

### 1. 为上层提供哪些基础能力（3 层开放，复用原生内核）
- **UI 核心形态**：本质即 **Roami 原生对话框（折叠推理 + `groupRuns`/`ToolRun` 合并工具卡 + Markdown + 底部可折叠「实时输出（终端）」小窗 + `+` 上传/模型切换/语音/中止完整输入区）+ 右侧可折叠文件工作区**，顶部支持一键切全屏原生终端。
- **工程复用**：通过抽离 `AgentUiTransport` 接口，直接复用 `frontend/src/components/chat/`（`ChatShell`、`Message`、`runs.ts`、`ToolRun`、`LiveTail`、`ConversationComposer`、`VoiceInput`）、`terminal/` 与 `files/`，彻底消灭两套 UI 割裂。
- **三层开放**：
  - **L0 Headless 引擎**：鉴权续期、会话 CRUD/Ensure/Reset/Interrupt、动态发现 Agent 与模型、Skills/MCP 上传与注入、文件工作区 API、事件总线（`onTurnEnd`/`onToolCall`/`onFileChanged`）与命令式句柄 `controllerRef`。
  - **L1 原子积木**：`<RoamiConversation />`、`<RoamiTerminal />`、`<RoamiFilePane />`、`<RoamiSessionBar />`、`<RoamiCapabilityDrawer />`。
  - **L2 复合工作台**：`<RoamiAgentWorkbench />`（宽屏左右分栏，窄抽屉自动转为覆盖侧栏）。

### 2. 会话如何管理（持久化 + 默认会话列表 + 清空/新建）
- **逻辑会话与底层进程彻底解耦**：SQLite 持久化 `sdk_sessions` / `sdk_workspaces` 表；状态机支持 `created` → `running` ↔ `hibernated`（空闲 15 分钟自动释放 PTY，保留 transcript 与精确 `provider_session_id`，发消息时自动 `--resume` 无感唤醒）→ `archived` / `deleted`。
- **四种开箱会话模式（默认 `multi` 自动恢复最近活跃会话）**：
  1. **`multi`（默认）**：刷新页面、关开抽屉或切换「精简对话 ↔ 完整工作台」时，**自动恢复当前用户最近活跃会话**（0 条时才初始化 1 条）；顶栏常驻**「会话列表」**入口，随时切换、重命名、**清空对话（Reset）**、**+ 新建会话**、归档或删除。
  2. **`bound`**：按业务键（如 `scopeKey="plan:SITest3"`）幂等绑定，切方案自动切回专属会话。
  3. **`single`**：单用户单主会话，隐藏历史列表，仅保留「清空对话（Reset）」。
  4. **`controlled`**：完全由上层传 `sessionId` 接管，SDK 绝不隐式新建。
- **「清空对话（Reset）」语义**：终止旧进程、递增 `generation` 并分配全新 `provider_session_id`，清空对话流但**完整保留工作区文件、Skills/MCP 与业务绑定**。

### 3. 多用户与多租户隔离（4 层纵深防御）
- **L1 身份与属主围栏**：BFF 签发短期 `EmbedToken` 强绑定四元组 `Principal = (appId, tenantId, userId, scopeKey)`；全部会话、工作区、文件、Skill/MCP 库接口及 30 秒一次性 WS Ticket 强制属主过滤，越权返回 `404`。
- **L2 Agent 运行态与历史隔离**：**彻底废除软链宿主机 `~/.claude/{projects,sessions}` 与 `~/.codex/sessions`**；每个 `(appId, tenantId, userId)` 拥有独立 `sdk-tenants/<app>/<tenant>/<user>/agent-state/`；模型调用不接触宿主机真实 Key，统一走 **Roami Go Gateway** 签发 per-user 代理凭证；启动时绑定显式 `--session-id <uuid>`，Transcript Reader 按隔离目录 + UUID 精确读取，杜绝历史串台。
- **L3 工作区与执行沙箱**：支持 `managed`（多用户默认独立沙箱）/ `worktree`（共享仓自动分支）/ `path + RO 挂载` 三种模式，以及三级进程隔离（Tier 1 独立 `HOME` + 目录围栏 / Tier 2 Linux `bwrap` mount+user namespace 物理防 bash 穿透 / Tier 3 Per-Tenant 容器或远端节点）。
- **L4 并发配额与网关计量**：单用户活跃 PTY 上限（默认 2，超限自动 LRU 休眠）、空闲自动休眠、单用户磁盘配额，以及由 **Roami Go Gateway** 按 `(appId, tenantId, userId)` 统一执行配额准入与用量统计。

### 4. 上传 Skill 与上传/导入 MCP（用户自管理能力库）
- **上传 Skill**：支持上传 **`.zip` / `.tar.gz` Skill 压缩包**（含 `SKILL.md` + `scripts/`/`references/`/`assets/`）、**本地 Skill 目录**（`webkitdirectory`）或单文件 `SKILL.md`；服务端防 Zip Slip / Zip Bomb 校验并解析 YAML Frontmatter，按 `(appId, tenantId, userId)` 持久化到用户 Skill 库（`sdk_user_skills`），支持一键启停、绑定会话或设为默认。
- **上传 / 导入 MCP**：支持上传标准 **`mcp.json`**（兼容 Claude / Cursor `mcpServers` JSON 批量导入）或通过表单配置远程 MCP（`streamable_http` / `sse` + Header SecretRef）；服务端逐条校验 `AllowedMCPHosts`（防 SSRF）与 `stdio` 模板白名单（禁止不可信用户上传任意 `stdio` 命令），持久化到 `sdk_user_mcps`，并与宿主 `locked: true` 预置能力按 `宿主锁定 > 会话显式传入 > 用户库启用` 优先级合并物化。

---

## v1 已落地基础（当前分支基线）

- **后端远程接入与动态注册**：`internal/server/config/config.go` + `internal/api/sdk/` + `internal/sdk/{policy,overlay,overlay_registry,workspace}.go` + `internal/server/sdk_mount.go`（热更新配置 API `GET/PUT /api/sdk/config`、动态 Agent 注册表与 `StrictScopedLauncher`、EmbedToken / WS Ticket / CORS、远程转录与语音转写端点）。
- **Roami Web 设置页**：`设置 › Agent UI SDK` 精简配置页（一键启用与生成密钥、允许来源与工作目录白名单）。
- **前端 SDK 包（`frontend/sdk/`，`@roami/agent-sdk`）**：已打通远程 `serverUrl`、实机 `@xterm/xterm` 终端、Web Component 与 Iframe Bridge、基础文件浏览与上传/语音入口（待按本设计文档 v2 实施 P0 → P1 → P2 全面重构升级）。

---

## 文档导航

- [设计总览（index.html）](index.html) — v1 → v2 架构演进总览、整体架构图、三层 SDK 形态对比、现有资产复用盘点与 P0/P1/P2 落地路线
- [产品与交互设计（product.html）](product.html) — 原生「对话框 + 实时终端小窗 + 右侧文件区」解剖、基础能力契约、四种会话模式与会话列表交互、**上传 Skill / 导入 MCP 交互规范**、容器自适应与 ChemMind 集成示例
- [技术架构设计（tech.html）](tech.html) — Monorepo 分包、TypeScript 契约、Embed Token 安全协议、**`AgentUiTransport` 原生内核复用**、**SQLite 持久化会话与状态机**、**四层多用户隔离（L1–L4）**、**Skill/MCP 上传安全校验与存储 Schema**
- [可交互原型（prototype.html）](prototype.html) — 模拟第三方平台嵌入 `<RoamiAgentStudio>` 的高保真可交互原型

## 关联基线

- [前端应用拆分（20261020-前端应用拆分）](../20261020-前端应用拆分/README.md)
- [热门技能与本机 Agent 安装（20261111-popular-skills）](../20261111-popular-skills/README.md)
- [三平台原生终端（20261120-native-pty）](../20261120-native-pty/README.md)
- [产品层独立窗格分屏（20261126-workspace-pane-split）](../20261126-workspace-pane-split/README.md)
