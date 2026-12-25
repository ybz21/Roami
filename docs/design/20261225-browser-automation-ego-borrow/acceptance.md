# 浏览器自动化演进验收记录（借鉴 ego-lite）

日期：2026-12-25

## 1. 交付 PR 索引

| 期数 | 内容 | PR | 状态 |
|---|---|---|---|
| **P0-A** | `cdp-session.mjs`（禁 `Runtime.enable`/`Debugger.enable`、OOPIF 树、Dialog 快速失败）、`page-snapshot.mjs`（跨 iframe `@ref`）、`browser-observation.mjs` 统一签名、设计方案与 `AGENTS.md` | #1557 | 已合入 (`9ed3b28f5`) |
| **P0-B + P1** | `page-actions.mjs`（直连 CDP `click/fill/type/press/wait/goto`）、`batch-runner.mjs`（声明式 JSON `roami chrome batch`）、`.scoped-v9` daemon socket `stdin` 透传 | #1558 | 已合入 (`0d2ddbcf1`) |
| **P2 后端 & CLI** | `internal/browsertabs` 权威 `controlState`/`controlReason`、REST `GET/PATCH /api/browser/tabs`、`roami chrome handoff/takeover` 与变更动作门控（`CHROME_USER_IN_CONTROL`） | #1559 | 已合入 (`cf4926692`) |
| **P2 前端镜像 UI** | `BrowserControlBanner`（全 token 极简控制条）与 `⋯` 菜单接管/交还切换、中英双语 i18n、Vitest 单测 | #1560 | 已合入 (`b3f039195`) |
| **默认直连切换 & 端到端验收** | `DEFAULT_DIRECT_VERBS` 全量切到直连 CDP、`directGoto` 补齐 `Security.enable` 自签 HTTPS 兼容、真实 Chrome 端到端验收测试（`direct-acceptance.test.mjs`） | 本分支 (`chore/browser-ego-acceptance`) | 验证通过 |

## 2. 真实 Chrome 端到端验收结果

- **反风控探针（0 触发）**：
  - `cdp-session.test.mjs` 与 `direct-acceptance.test.mjs` 在真实本地 headless Chrome 上执行完整直连链路（`directGoto` → `captureSnapshot` → `directFill` → `directType` → `directPress` → `directWait` → `directClick` → `observeDirectPage`）。
  - 页面内 `Error.stack` getter 陷阱与 `console.debug(Proxy)` 序列化陷阱触发计数均为 `0`（`window.__cdpTrapTriggered === false`）。
- **跨域 OOPIF `@ref` 快照与点击**：
  - 本地起双端口跨源页面（`127.0.0.1` 主页内嵌 `localhost` 跨域 iframe），`DirectCdpSession.frameSessions()` 正确识别 `isOopif: true` 及其 `parentFrameId`。
  - `captureSnapshot()` 生成单棵含 `Iframe [frameId=...]` 与 `button "Cross-Origin Pay" [ref=N]` 的紧凑树，`directClick(@ref)` 自动换算跨进程坐标并在顶层会话派发鼠标事件，命中跨域 iframe 按钮。
- **单轮多步批处理与受控输入**：
  - `executeBatch` 在单次调用内完成 `goto → snapshot → fill → type → press(Enter) → wait → title` 7 步表单提交流程，触发标准 `input` + `change` 事件并返回结构化结果。
- **全量回归**：
  - `node --test internal/remote/browser/automation/*.test.mjs`：全量通过（含真实 Chrome 验收用例）。
  - `go test ./internal/browsertabs/... ./internal/remote/browser/automation/...`：全量通过。
  - 前端 `BrowserView` / `BrowserControlBanner`：`typecheck`、`i18n:check`、`hover:check`、`vitest`、`vite build` 与 PR #1560 CI 全绿（Android 真机局域网点按核验待真机接入后补充）。
