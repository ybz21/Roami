# Roami Agent UI SDK 设计方案

把 Roami 的多智能体控制台抽象为**可独立发布的 UI SDK（`@roami/agent-sdk` 系列包）**，方便第三方平台（内部研发平台、IDE、低代码平台、SaaS 工作台等）以 React 组件、Web Component 或托管 Iframe 三种形态嵌入，开箱获得**智能体切换（Claude Code、Codex、OpenCode、Pi、Antigravity、Roami 内置助手）**、**对话/终端双模视图**，并支持由宿主**动态传入 Skill、MCP、上下文文件夹与工作目录**。

## 结论先行

**完全可行，且 Roami 现有底座已具备约 70% 核心能力**（多智能体 `internal/agent` 注册体系、`ExecutorSessionChat` + `ChatShell` + `Terminal` 双模组件、`roami-term` 原生持久会话、`internal/worktree`、`agent-runtime` 的 Skill/MCP 管线）。

真正需要补齐的不是重造一套聊天框，而是 **5 项面向第三方嵌入的工程化抽象**：

1. **前端实例隔离与容器自适应**：剥离 `api.ts` / `node-url.ts` 的全局单例与同源假设，改为实例级 `RoamiClient` + `RoamiProvider`；CSS 作用域隔离（`.roami-sdk` / Shadow DOM）并用容器宽度替代 `window` 全局布局断点。
2. **安全鉴权与边界围栏**：新增 BFF 服务端换票签发的短期 `Scoped Embed Token`（绑定 `allowedRoots`、允许的 Agent 列表与 MCP 策略），支持跨域 CORS / `frame-ancestors` 与安全 WS Ticket。
3. **会话级能力覆盖层（Session Runtime Overlay）**：解决不同 CLI 智能体配置异构与全局污染问题，为每个嵌入会话动态物化临时 Skill 目录与 MCP 配置文件，会话销毁时自动回收。
4. **三种工作目录与文件夹接入模式**：同时支持宿主机白名单路径绑定、浏览器/内存文件树上传物化、Git Worktree 隔离工作区，以及多上下文文件夹（RO/RW）挂载与 `@path` 引用。
5. **分层发布与体积控制**：拆分 L0 Client / L1 Headless Hooks / L2 UI 组件 / Web Component / Iframe Bridge，将基础聊天核心包控制在 `< 180 KB gzip`，重型终端与文件预览按需懒加载。

## 实现落地进度

已完成核心后端远程接入控制面与可独立发布的 `@roami/agent-sdk` 前端 SDK 包（支持配置远程 Roami 地址 `serverUrl` + 可选 Hub `nodeId` + 运行时重连/切服）：

- **后端远程接入与安全围栏**：
  - `internal/server/config/config.go` + `config.yaml.template`：新增 `sdk:` 配置段与 `ROAMI_SDK_*` 环境变量（`api_key`、`allowed_origins`、`frame_ancestors`、`allowed_roots`、`allowed_mcp_hosts`、`max_upload_bytes`）。
  - `internal/server/auth/sdk_token.go` + `auth.go`：支持 BFF 签发短期 `Scoped EmbedToken`（Bearer）、30 秒一次性 WebSocket Ticket 与策略 Claims 上下文透传。
  - `internal/server/sdk_cors.go` + `server.go` + `hub.go` + `internal/terminal/pty/pty.go`：单机与 Hub 均支持远程来源 CORS 预检、远程 WebSocket Origin 白名单与 `/embed/agent` `frame-ancestors`。
  - `internal/sdk/{policy,overlay,workspace}.go` + `internal/api/sdk/handler.go`：实现目录与符号链接围栏、禁止前端任意 `stdio` MCP、六类 Agent 隔离 `Session Runtime Overlay`、三模式工作区（`path`/`upload`/`worktree`）与 `/api/sdk/{health,tokens,ws-ticket,agents,workspaces,sessions}` 完整端点。
- **前端可发布 UI SDK 包（`frontend/sdk/`，`@roami/agent-sdk`）**：
  - `@roami/agent-sdk/client`：`RoamiClient` 支持远程 `serverUrl`、多机 Hub `nodeId`、运行时 `setEndpoint()`、`/api/sdk/health` 延迟探测、BFF `mintEmbedToken()`、浏览器文件夹上传与远程 `wss://` 终端建连。
  - `@roami/agent-sdk/react`：`RoamiProvider`、`useRemoteConnection`、`useAgentSession` Headless Hooks。
  - `@roami/agent-sdk/ui`：`<RoamiAgentStudio />` 与 `<RoamiAgentChat />`，内建远程 Roami 地址配置与探活弹层、智能体切换与交接确认、工作目录与挂载文件夹面板、Skill/MCP 覆盖层抽屉与对话/终端双模视图（作用域 `.roami-sdk` CSS 零全局污染，核心包 ~16 KB gzip）。
  - `@roami/agent-sdk/element` & `@roami/agent-sdk/embed`：Shadow DOM Web Component（`<roami-agent-studio>`）与 Hosted Iframe Bridge（`createRoamiIframe`）。

## 文档导航

- [设计总览（index.html）](index.html) — 可行性评估、整体架构图、三层 SDK 形态对比、现有资产复用盘点与分阶段 Roadmap
- [产品与交互设计（product.html）](product.html) — 第三方接入场景、组件解剖、智能体切换与上下文交接 UX、Skill/MCP/文件夹/工作目录交互规范、窄栏与移动端适配
- [技术架构设计（tech.html）](tech.html) — Monorepo 分包与体积预算、React / Web Component / Iframe 完整 API 与 TS 类型契约、Embed Token 安全协议、多 Agent Skill/MCP 适配矩阵、工作区挂载与前端解耦改造清单
- [可交互原型（prototype.html）](prototype.html) — 模拟第三方研发平台嵌入 `<RoamiAgentStudio>` 的高保真可交互原型（支持切换智能体、修改工作目录、挂载文件夹、动态注入 Skill/MCP、切换嵌入布局与主题、实时查看事件流与集成代码）

## 关联基线

- [前端应用拆分（20261020-前端应用拆分）](../20261020-前端应用拆分/README.md)
- [热门技能与本机 Agent 安装（20261111-popular-skills）](../20261111-popular-skills/README.md)
- [三平台原生终端（20261120-native-pty）](../20261120-native-pty/README.md)
- [产品层独立窗格分屏（20261126-workspace-pane-split）](../20261126-workspace-pane-split/README.md)
