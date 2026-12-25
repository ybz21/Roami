<!-- design-summary: 借鉴 ego-lite 的无 Runtime.enable 反风控、跨 iframe 统一 @ref 快照、单轮脚本批处理与人机接管协议，在不魔改 Chromium 的前提下演进 roami chrome 驱动 -->

# 浏览器自动化演进技术方案（借鉴 ego-lite）

完整技术设计见 [tech.html](tech.html)，独立架构图见 [architecture.html](architecture.html)。

## 1. 背景与定位

调研 `citrolabs/ego-lite` 后，明确了两个结论：

1. **不直接用 `ego-lite` 替换 `roami chrome`**：`ego-lite` 浏览器本体闭源且当前仅支持 macOS/Windows（无 Linux），不暴露标准 `--remote-debugging-port`，无法接入 Roami 的 LAN Web/手机端镜像（`screencast_cdp.go`），也会丢失 Roami 已有的持久化动作回执（`operationId`）、场景签名校验（`expected-scene`）和标签池生命周期管理。
2. **在现有架构内吸收其高价值设计**：Roami 已具备 Unix-socket 常驻 daemon（`internal/remote/browser/automation/driver.mjs`）和单目标 CDP 代理（`scoped-cdp.mjs`），可以在**不魔改 Chromium 内核**的前提下，通过驱动层演进直接获得以下收益：
   - 降低 CDP 风控拦截率（绕开 `Runtime.enable` 特征）；
   - 降低复杂网页任务的 LLM 往返轮次与 Token 消耗（Code-first 单轮多步执行 + 紧凑语义快照）；
   - 补齐跨域 iframe / OOPIF 操作能力（统一 `@ref` 寻址）；
   - 提升异常鲁棒性与人机协同体验（弹窗快速失败、点击超时探针、标准化人机接管原因码）。

## 2. 架构原则（大道至简、结构清晰）

遵循仓库 `AGENTS.md` 的极简架构与清晰分层原则（已吸收架构自查与 DeepSeek 独立评审意见）：

- **独立传输，不耦合 Playwright 代理**：现有 `scoped-cdp.mjs` 专服务于 Playwright `connectOverCDP` 且强制重写 `Target.setAutoAttach`。新的 `cdp-session.mjs` 直接基于 `ws` 建立独立直连会话，互不干扰。
- **做减法、砍掉高风险复杂件**：
  - **砍掉 `node:vm` 任意脚本沙箱**：`node:vm` 在 Node.js 中并非安全边界（注入的宿主函数可经 `.constructor` 逃逸）。P1 改为**声明式 JSON 步骤批处理（`roami chrome batch`）**，零逃逸、可静态校验、原生兼容 `ManagedChrome` 与回执边界。
  - **砍掉主世界点击超时探针**：向页面主世界注入监听会反向破坏反风控目标，且渲染器卡死时回读同样超时；统一复用 Roami 现有的 `outcomeKnown: false` + `--no-retry` + `operationId` 幂等体系。
- **职责单一，支持零冲突并行开发**：
  - `cdp-session.mjs`：独立 `ws` 单目标 CDP 会话（严禁 `Runtime.enable`/`Debugger.enable`，按需 `Page/Network/Accessibility/DOM`）、OOPIF 会话树、Dialog 快速失败；
  - `page-snapshot.mjs`：跨同源 iframe / 跨域 OOPIF 的 `Accessibility.getFullAXTree` 无损裁剪、全局 `@N` ref 注册表与 `DOM.resolveNode` 解析；
  - `browser-observation.mjs`：抽离单一 `scene` 求值函数（注入 Playwright 或 DirectCDP evaluator），保证 `signature` / `navigationSignature` 逐字节一致；
  - `driver.mjs` + `process.go` + `launcher.sh`：集中负责编排、嵌入落盘、socket 升级（`.scoped-v8`）与渐进放量（`ROAMI_CHROME_DIRECT_VERBS`）。

## 3. 分期演进清单

| 期数 | 模块 | 核心改造点 | 涉及文件 |
|---|---|---|---|
| **P0-A** | 独立直连 CDP + 弹窗快速失败 + 只读/快照 `@ref` | 新增 `cdp-session.mjs`（独立 `ws`、禁 `Runtime.enable`、OOPIF 树、Dialog 快速失败）与 `page-snapshot.mjs`（AXTree 裁剪与 `@ref`）；重构 `browser-observation.mjs` 共享单一签名求值；通过 `ROAMI_CHROME_DIRECT_VERBS` 渐进放量（先只读/观测/快照，再迁写动作并补齐 actionability 契约测试） | `cdp-session.mjs`（新）、`page-snapshot.mjs`（新）、`browser-observation.mjs`、`driver.mjs`、`process.go`、`launcher.sh`、`internal/cli/chrome/chrome.go` |
| **P0-B** | 写动作收敛与一致性验证 | 基于直连会话补齐 `click / fill / type / press / goto` 的等待与可见性检查、React 受控输入事件与 OOPIF 坐标实测，通过双引擎一致性测试矩阵后再将默认路径切到直连 CDP | `page-actions.mjs`（新）、`driver.mjs`、e2e 契约测试 |
| **P1** | 声明式单轮多步批处理 + `dialog` 子命令 | 扩展 daemon 协议透传 `stdin`（兼顾冷启动路径），新增 `roami chrome batch`（声明式 JSON 步骤，取代 `node:vm`）与 `roami chrome dialog accept|dismiss` | `batch-runner.mjs`（新）、`driver.mjs`、`launcher.sh`、`chrome.go` |
| **P2** | 标准化人机控制权边界 | 在 Go 宿主 `internal/browsertabs`（权威状态归属）增加 `controlState` / `controlReason` 与租约校验；阻断所有变更型命令（含 `eval` / `dialog` / `batch`），联动 Web 镜像接管与交还 | `internal/browsertabs/`、`internal/remote/browser/`、`driver.mjs`、前端 `BrowserView` |

## 4. 核心设计约束

- **兼容优先**：升级 daemon socket 后缀（`.scoped-v8`），不强杀旧 daemon；`process.go` 与 `launcher.sh` 同步嵌入全部新增 `.mjs` 模块；保留 `operation-receipts.mjs`、场景签名、`ManagedChrome` 与 `--no-retry` 契约。
- **反风控完整性**：同一目标页一旦走直连路径，不因单个选择器隐式回退到 Playwright 触发 `Runtime.enable`；显式区分直连命令与 `pdf`/`record` 边界。
- **文件命名**：遵循仓库约定，按领域职责命名，不使用 `helpers`/`utils`。

## 5. 验收要点

- **反风控探针验证**：在本地反 CDP 探针页面（`Error.stack` getter + `console.debug` 序列化探针 + `navigator.webdriver` 检查）上，直连路径触发率为 0，对比旧 Playwright 路径可复现显著改善。
- **OOPIF 与快照验证**：构造含同源 iframe、跨域 OOPIF 与重复 `backendNodeId` 的本地 fixture，验证 `@ref` 唯一且点击/输入准确落到目标 frame。
- **单轮执行与安全验证**：验证 `roami chrome batch` 在 1 次调用内完成多步表单流程；采用声明式 JSON 步骤（无 `node:vm` 代码执行），受步数上限、输出字节截断与总超时看门狗约束。
- **回归测试**：`go test ./internal/remote/browser/... ./internal/browsertabs/...` 与 `node --test internal/remote/browser/automation/*.test.mjs` 全量通过。

完整验收记录与 PR 索引见 [acceptance.md](acceptance.md)。
