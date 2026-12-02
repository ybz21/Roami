# Roami（ttmux）仓库代码合理性与目录结构梳理报告

> **评估基准**：2026-12-01 `main` 快照｜**最新进度同步**：2026-12-02（Phase 1 及 PR-07 已合入）  
> **配套整改方案**：[`remediation-plan.md`](./remediation-plan.md)｜[目录入口与最新进度](./README.md)  
> **评估范围**：全仓目录布局、Go 服务端与 CLI、Python `agent-runtime`、TypeScript/React 前端、插件体系、Skills、质量门禁与文档资产。

> [!NOTE]
> **整改状态更新（2026-12-02）**：本文档主体保留 2026-12-01 初次审计时的基线量化数据以便前后对照。截至 2026-12-02，以下核心 P0/P1 问题已通过 PR 解决并合入 `main`：
> - **已解决 P0-4**：PR #1246（`3abcff4b`）已将 282 个前端 Vitest 测试（2,096 用例）纳入 `check.sh` 与 CI，并落地 Go/Python 架构边界静态守卫（#1240 已关闭）。
> - **已解决 P0-1（插件/SDK 部分）& P1-2（足球示例路由）**：PR #1247（`ee61ac86`）已清除 13 条 `/football/*` 路由，迁移 `internal/plugin/rpc` 至 `pkg/plugin/rpc` 并解耦 `plugins/hostmonitor`（`pkg/`、`plugins/` 对 `internal/` 依赖归零，已部署至 `roami.service` `local-ee61ac86`）。
> - **已解决 P0-3（Python `storage/` 反向导入）**：PR #1249（`7a51229c`）已清零 `roami_agent/storage/` 12 个文件 13 处向上导入，5,374 项 pytest 全绿。
> - **已解决 P2（3 个违规泛化命名 + 过期 `AGENTS.md` 引用）& 基线清零**：已将 `file-utils.ts`、`shared_cron_runner.py` 规范重命名（`scripts/install/lib/common.sh` 留归 #1244），更新 `AGENTS.md:19`，并清零 `arch-boundary-audit.py` 中的 `GO_PUBLIC_BASELINE`、`STORAGE_BASELINE`（`NAME_BASELINE` 仅余 `scripts/install/lib/common.sh`）。
> - 其余待推进项（PR-06、PR-08、PR-09~16）详见 [整改方案](./remediation-plan.md) 与追踪 Issue #1241–#1244。

---

## 1. 总体结论与健康度评估

本仓库是一个体量约 **47 万行代码**（Python 19.3 万行、Go 18.0 万行、TS/TSX 10.0 万行，另含 CSS/JS/Shell/Kotlin 及 24.8 MB 文档）的多语言 Monorepo，核心由 **Go 宿主与 CLI**、**Python Agent/OKR 运行时**、**React Web/Mobile 前端** 和 **Android 客户端** 组成。

**核心判断**：
- **工程纪律强，底座扎实**：项目在测试覆盖率（Python 测试行数超过源码 1.27 倍、Go 核心包高比例配套单测）、规范单源化（`AGENTS.md`）、插件自注册机制、隔离测试脚本（`isolated-roami.sh`）以及按变更范围裁切 CI 的工程实践上显著优于同类快速迭代项目。
- **目录与边界“演化债务”突出**：随着产品从早期终端工具 `ttmux` → `roam` → `roami` 演进为集终端、P2P、浏览器镜像、模型网关、Agent 运行时、RSI 自进化评测、OKR 编排于一体的复合平台，**目录结构未能同步收敛**，出现了 4 类核心结构性问题：
  1. **Go 顶层双轨并存与边界穿透**：`backend/` 与 `internal/` 职责边界不清且出现反向依赖；`pkg/plugin/sdk` 与 `plugins/` 穿透依赖 `internal/`。
  2. **跨语言资产三角耦合**：Go 通过在 Python / Skills 目录放置 `.go` 文件做 `go:embed`，Python 打包脚本则反向越级读取 `../backend/api/prompts`、`../skills` 与根级 `../cases`。
  3. **Python 与前端局部扁平膨胀及分层倒置**：Python `roami_agent` 顶层存在 15 对双向依赖（其中 `storage` 持久层 12 处反向导入业务层）；前端 `components/agent/`（157 文件）与 `components/capabilities/`（112 文件）零子目录平铺，`src/` 根目录堆叠 48 个文件。
  4. **门禁缺口与历史残留**：282 个前端 Vitest 测试未纳入 `check.sh` 与任何 GitHub Actions；线上路由仍挂载 449 行内存足球示例 API（`/football/*`）；文档与 109 个评测 Case 占用大量根级与仓内空间。

### 分维度健康度总览

| 评估维度 | 健康度 | 一句话诊断 |
| :--- | :---: | :--- |
| **顶层目录布局** | 🟡 中低 | 19 个一级目录职责混杂，`cases/`、`assets/`（1 文件）、`configs/`（1 文件）、`tests/`（6 文件）颗粒度严重不均 |
| **Go 代码架构** | 🟡 中 | `modelgateway`/`cli` 分包优秀，但 `backend/` vs `internal/` 双轨、4 个上帝包、`internal/` 40 个一级子包平铺、命名混用 |
| **Python 运行时** | 🟡 中 | `protocol` 零出向依赖与高测试占比是亮点，但 `storage` 反向依赖业务层、15 对双向导入、RSI（`improvement`）耦合 `server/app` |
| **前端 Web 架构** | 🟠 偏低 | `src/` 与大模块目录严重扁平化、同名状态文件冲突、Antd/Radix+Tailwind/手写 CSS 三套并存、6GB 内存构建 |
| **插件与扩展体系** | 🟢 良 | `pkg/plugin/manifest` + 自注册机制清晰，仅需修复 2 处对 `internal/` 的越界依赖 |
| **测试与质量门禁** | 🟡 中高 | 单测密度高、增量 CI 精良，但 **282 个前端测试未接入 CI**，且测试入口分散在 6 个目录 |
| **文档与资产治理** | 🟠 偏低 | `docs/` 达 24.76 MB（含 386 个 HTML 原型），与 `frontend/prototypes/` 重叠，部分规则引用已过期文档 |

---

## 2. 仓库全景盘点（量化数据）

### 2.1 顶层目录分布

| 顶层目录 | 总文件数 | 代码文件 | 代码行数 | 体积 (KB) | 核心职责 | 结构定位评价 |
| :--- | ---: | ---: | ---: | ---: | :--- | :--- |
| `agent-runtime/` | 966 | 930 | 175,171 | 7,362 | Python Agent 与 OKR 运行时（含 36 个迁移、417 个测试） | 相对独立，但根目录混入 `commands.go` 且打包强依赖外部 3 处路径 |
| `frontend/` | 934 | 918 | 105,651 | 6,875 | React + Vite Web/Mobile SPA（含 282 个测试） | 独立子项目，但内部目录扁平、含 `prototypes/` 与 docs 重叠 |
| `internal/` | 635 | 631 | 104,498 | 3,530 | Go 内部核心包（40 个一级子包，含 4.9k 行嵌入式 JS） | 一级子包过多且命名范式不统一，存在 3 处反向依赖 `backend/` |
| `docs/` | 1,143 | 482 | 81,810 | **24,761** | 设计文档、HTML 原型（378 个）、截图、评审记录 | **占非 `.git` 体积一半以上**，目录命名规则混杂 |
| `backend/` | 343 | 325 | 64,475 | 2,264 | Go HTTP/WS 服务端与部分领域包（含 Node 浏览器驱动） | 与 `internal/` 职责边界不清，且以公开包暴露在根模块下 |
| `cmd/` | 79 | 79 | 11,958 | 387 | `cmd/roami`（统一 CLI+Server）、`cmd/roami-term` | `cmd/roami` 膨胀至 42 源码文件、扇出 36 |
| `skills/` | 168 | 60 | 9,011 | 662 | 研发工作流 Skill + 产品模板 Skill + 领域 Python 工具 Skill | 混杂三类生命周期截然不同的内容，且含 `okr-template.go` |
| `scripts/` | 69 | 62 | 7,366 | 309 | 构建、安装、质量检查、自测、验收、压测脚本 | 覆盖面广，但与根 `install.sh`/`start.sh`/`tests/` 边界重叠 |
| `plugins/` | 43 | 41 | 6,578 | 232 | 内置 Go 插件（`cron`/`im`/`keepalive`/`hostmonitor`/`reviewmesh`） | 结构清晰，仅 `hostmonitor` 越界导入 `internal/procctl` |
| `cases/` | 592 | 50 | 5,037 | 746 | 109 个 RSI 评测与机制回归用例目录 | **纯评测数据集却直铺仓库根目录** |
| `mobile/` | 49 | 18 | 1,419 | 151 | Android Kotlin 客户端（`mobile/android`） | 独立、轻量、干净 |
| `pkg/` | 4 | 4 | 968 | 33 | 公开插件协议与 SDK（`pkg/plugin/manifest`、`sdk`） | 定位清晰，但 `pkg/plugin/sdk` 导入了 `internal/plugin/rpc` |
| `(root)` | 14 | 2 | 870 | 169 | `go.mod`、`AGENTS.md`、`README*`、`install.sh`、`start.sh` | 较克制，仅 `install.sh`(28KB)/`start.sh`(13KB) 偏重 |
| `tests/` | 6 | 4 | 647 | 40 | 少量端到端 Shell 测试脚本 | 与 `scripts/dev/selftest/`、`agent-acceptance/` 分裂 |
| `assets/` | 1 | 0 | 0 | <1 | 仅 `logo-mobius.svg` 1 个文件 | 极度稀疏，与另外 4 处静态资源目录分散 |
| `configs/` | 1 | 0 | 0 | 1 | 仅 `config.yaml.template` 1 个文件 | 极度稀疏 |
| `.github/` / `.githooks/` | 10 | 0 | 0 | 14 | 5 个 CI 工作流 + 2 个 Git 钩子 | 规范齐全，唯漏跑前端 Vitest |

### 2.2 语言与测试代码占比

| 语言 | 文件数 | 总行数 | 备注 |
| :--- | ---: | ---: | :--- |
| Python (`.py`) | 1,018 | 193,165 | `agent-runtime/src` 76,975 行 vs **`agent-runtime/tests` 97,630 行**（测试/源码比 **1.27**） |
| Go (`.go`) | 1,056 | 179,549 | 含 `internal`、`backend`、`cmd`、`plugins`、`pkg` 及 2 个根外 embed 文件；核心包单测接近 1:1 |
| HTML (`.html`) | 386 | 70,757 | 主要集中在 `docs/design/` 原型（单个最高 8,983 行） |
| TSX / TS (`.tsx`/`.ts`) | 879 | 100,275 | `frontend/src` 源码 78,324 行（含 12,931 行 i18n）+ 测试 26,179 行（282 个测试文件） |
| CSS (`.css`) | 104 | 12,599 | 仅 `frontend/src/index.css` 一份就占 3,494 行 |
| JS / MJS (`.js`/`.mjs`) | 60 | 11,391 | 含 `internal/modelplugins/runtime/` 嵌入式 JS 4,921 行及 `backend/browser/automation/` 2,020 行 |
| Shell (`.sh`) | 47 | 4,345 | 安装、启动、质量门禁、隔离运行器与自测 |
| SQL / Kotlin | 56 | 3,378 | 36 个 Agent SQLite 迁移 + Android 客户端 |

---

## 3. 值得肯定的设计亮点

在剖析问题之前，应客观肯定仓库中已经形成的高质量工程实践（后续重构应保留并向全仓推广）：

1. **规则单一事实源（Single Source of Truth）**：`AGENTS.md` 集中维护所有协作与工程规范，`CLAUDE.md` 通过 `@AGENTS.md` 薄指针引入，从机制上避免了多 Agent 规则漂移。
2. **极强的自动化测试与隔离意识**：
   - Python `agent-runtime` 测试代码量（97.6k 行）超过源码（77.0k 行）；
   - Go `internal/agentexecution`（74 源码 / 70 测试）、`backend/api`（73 / 71）、`internal/modelgateway/service`（39 / 45）保持高测试密度；
   - `scripts/dev/isolated-roami.sh` 与 `isolated-tmux.py` 严格隔离测试实例，避免污染宿主机 live 会话。
3. **局部优秀的分层与模块化样板**：
   - Go `internal/modelgateway/` 按职责拆分为 13 个内聚子包（`accounting`、`catalog`、`directory`、`hostroute`、`httpapi`、`lan`、`monitor`、`protocol`、`routing`、`service`、`storage`、`upstream`）；
   - Python `roami_agent/protocol/` 做到 **0 出向依赖**，成为纯粹的跨模块契约层；
   - Python `roami_agent/app.py` 作为唯一组合根导入 `roami_okr`，避免 `roami_agent` 其余子包散乱反向引用 OKR 逻辑。
4. **精细化的增量质量门禁设计**：`scripts/dev/quality/python-check-plan.mjs` 按变更文件自动决定是否触发 Go / Python / Skill 专项检查，并配合 `i18n:check`、`hover:check`、`cli-entry-audit.mjs`、>1MB 二进制拦截钩子，显著缩短日常反馈回路。

---

## 4. 核心结构性问题剖析

以下问题按架构影响程度分为 **P0（架构边界/可靠性风险）**、**P1（目录膨胀/可维护性瓶颈）**、**P2（规范漂移/代码洁癖）**，所有结论均附具体路径与实证数据。

---

### P0-1：Go 顶层 `backend/` 与 `internal/` 双轨并存，出现反向依赖与 `pkg/plugins` 边界穿透

**现象与证据**：
仓库根目录单 `go.mod`（`module github.com/ybz21/Roami`）下，同时存在 `internal/`（40 个一级子包，104k 行）和公开路径 `backend/`（18 个一级子包，64k 行）。从 Go 静态依赖扫描（仅非测试源码）可见：

```mermaid
flowchart LR
  cmd["cmd/ (79f)"] -->|34 edges| internal["internal/ (40 subpkgs)"]
  cmd -->|7 edges| backend["backend/ (18 subpkgs)"]
  cmd -->|1 edge| ar["agent-runtime/commands.go"]
  backend -->|57 edges| internal
  backend -->|1 edge| skills["skills/okr-template.go"]
  internal -.->|"3 reverse edges"| backend
  internal -->|1 edge| ar
  internal -->|5 edges| plugins["plugins/"]
  plugins -->|10 edges| pkg["pkg/plugin/*"]
  plugins -.->|"1 edge"| internal
  pkg -.->|"1 edge: sdk -> internal/plugin/rpc"| internal
```

具体越界边清单：
1. **`internal/` 反向依赖 `backend/`（3 条边，7 处导入）**：
   - `internal/agentexecution/workspace.go`、`workspace-cleanup.go`、`workspace-lease.go`、`workspace-registry.go` → `backend/project`、`backend/worktree`
   - `internal/metadb/metadb.go:14` → `backend/ttmux`
   - 根因：`backend/project`、`backend/worktree` 实际承担了领域服务角色，却放到了 Web 服务端目录 `backend/` 中，迫使底层 `internal/agentexecution` 向上引用 `backend/`。
2. **`pkg/` 公开 SDK 依赖 `internal/`**：
   - `pkg/plugin/sdk/sdk.go:12` 导入 `github.com/ybz21/Roami/internal/plugin/rpc`。
   - 风险：`pkg/` 在 Go 语义下代表对外稳定公开契约；虽然直接消费者可通过 `pkg/plugin/sdk` 间接编译，但任何需要扩展/复用 RPC 类型的外部插件都无法导入 `internal/plugin/rpc`，且模糊了公共协议与宿主内部实现的边界。
3. **`plugins/` 直接依赖 `internal/`**：
   - `plugins/hostmonitor/swap.go:12` 直接导入 `internal/procctl`，打破了“内置插件与外部插件共享同一 `pkg/plugin/sdk` 契约”的设计原则。
4. **`backend/` 未受 `internal/` 编译保护**：
   - `backend/api`、`backend/server`、`backend/auth`、`backend/okr` 等均为业务内部实现，放在顶层 `backend/` 既不具备对外复用价值，又造成“新代码到底该放 `backend/` 还是 `internal/`”的持续认知分裂（例如：`internal/modelgateway/httpapi` 在 `internal/`，而其他 HTTP 接口在 `backend/api`；`internal/sessionhost` 和 `internal/terminal` 在 `internal/`，而 `backend/pty` 在 `backend/`）。

---

### P0-2：跨语言资产形成“三角反向穿透”耦合

**现象与证据**：
当前 Go、Python、Skills、评测集之间存在多处为了打包/嵌入而做的“跨边界硬穿刺”：

1. **Go 文件侵入非 Go 目录**（因 `//go:embed` 不允许 `..` 上级路径）：
   - `agent-runtime/commands.go`（`package agentcommands`）：嵌在 Python 项目根目录下，被 `cmd/` 与 `internal/` 作为 Go 包导入，用于读取 `src/roami_agent/commands.json` 与 `src/roami_okr/commands.json`。
   - `skills/okr-template.go`（`package okrtemplate`）：嵌在 `skills/` 目录下，被 `backend/` 导入以嵌入 `okr-development/assets/` 模板。
2. **Python 打包反向穿透仓库父目录**（`agent-runtime/case_build.py:11-47`）：
   - `agent-runtime` 构建 wheel 时，硬编码向父目录读取三处外部资产：
     - `../backend/api/prompts/` 下的 6 个 canonical prompt Markdown 文件（核心 Agent prompt 居然存放在 Go 的 `backend/api/` 下！）；
     - `../skills/okr-development`；
     - 仓库根目录 `../cases/`（109 个评测用例目录）。
3. **Go 包内嵌套大型 JS / Node.js 运行时**：
   - `backend/browser/automation/` 在 Go 包内直接放置 `package.json`、`driver.mjs`（1,048 行）及独立 `node_modules/`；
   - `internal/modelplugins/runtime/` 内嵌 5 个 JS 文件共 **4,921 行**（其中 `magpie-host.js` 单文件 **3,757 行**、`magpie-pi.js` **1,110 行**，且无对应 JS 单元测试与独立 `package.json`/lint 配置）。

**后果**：
- 任何子系统都无法独立构建、独立发版或迁移为独立子目录；
- Prompts 归属 Go `backend/api/` 而实际消费者包含 Python `agent-runtime`，导致修改一处极易遗漏另一端打包约束。

---

### P0-3：Python `agent-runtime` 存在 15 对双向子包依赖，`storage` 层严重向上穿透

**现象与证据**：
对 `agent-runtime/src/roami_agent/`（457 个 `.py` 文件、7.7 万行）进行 AST 级导入分析，发现顶层 16 个子包之间存在 **15 对双向依赖**：

| 双向依赖对 | 正向 vs 反向导入数 | 主要架构异味 |
| :--- | :---: | :--- |
| `dispatch` ↔ `storage` | 131 vs 4 | 持久层反向引用调度/取消/修订/生成逻辑 |
| `conversation` ↔ `storage` | 32 vs 7 | 持久层反向引用会话内容解析、活动事件与空闲判断 |
| `context` ↔ `storage` | 24 vs 1 | 持久层反向引用任务证据提取 |
| `replies` ↔ `storage` | 12 vs 1 | 持久层反向引用产物链接生成 |
| `improvement` ↔ `server` | 5 vs 7 | 评测/自进化子系统与 HTTP 服务层双向耦合 |
| `conversation` ↔ `dispatch` | 1 vs 11 | 会话层与任务派发层双向缠绕 |
| `dispatch` ↔ `executors` | 5 vs 3 | 派发层与执行器层缺少清晰接口反转 |
| 其他 8 对 | 1~3 互指 | `context`/`conversation`/`memory`/`replies`/`retrieval`/`publication` 之间形成网状互调 |

其中最值得警惕的三类边界问题：
1. **`storage/`（69 文件，9,780 行）承载了过多业务编排逻辑**：共 12 个文件反向导入上层业务包，例如：
   - `storage/swarm_work_pause.py` → `dispatch.task_revisions`
   - `storage/swarm_member_yield.py` → `dispatch.task_cancellation`
   - `storage/swarm_coordination_tasks.py` → `dispatch.task_sessions`
   - `storage/turn_journal.py` → `context.task_evidence`、`replies.artifact_links`
   - `storage/database.py` → `conversation.message_content`
2. **RSI 自进化模块（`improvement/`）体量过大且耦合 `server`/`app`**：
   - `improvement/` 共 **136 个文件、19,735 行代码**（占整个 `roami_agent` 源码的 **25.6%**），本质上是离线评测与自我改进平台，却内嵌在在线服务包 `roami_agent` 中，且反向依赖 `server.configuration`、`server.model_settings`、`app`、`dispatch.routing`、`replies.source_review`。
3. **`roami_okr/`（32 文件）对 `roami_agent` 内部实现强耦合**：
   - 虽然 `roami_agent` 仅由 `app.py` 单点导入 `roami_okr`（19 处，设计良好），但 `roami_okr` 内部共有 **111 处导入**指向 `roami_agent`，其中 **46 处直连 `roami_agent.storage`**、3 处直连 `server`，而非通过稳定抽象层访问。

---

### P0-4：质量门禁缺口——282 个前端 Vitest 测试未纳入 `check.sh` 与 CI

**现象与证据**：
- `AGENTS.md` 第 336–337 行明确规定：
  > Frontend changes must additionally pass `npm run typecheck && npm run i18n:check && npm run hover:check && npx vitest run && npm run build`.
- 实际检查 `scripts/dev/quality/check.sh` 第 99–111 行：仅执行了 `i18n:check`、`hover:check`、`typecheck` 与 `build`，**完全遗漏了 `npx vitest run`（或 `npm test`）**。
- 实际检查全部 5 个 GitHub Actions 工作流（`quality.yml`、`frontend-i18n.yml`、`pr-review.yml`、`release.yml`、`android-apk.yml`）：**无一执行 `vitest` / `npm test`**。

**后果**：前端已经积累的 **282 个测试文件、26,179 行测试代码** 在 PR 合入阶段缺乏自动回归保障，极易出现测试静默腐化。

---

### P1-1：Go `internal/` 组织范式割裂 + 四个超大“上帝包”

**1. `internal/` 一级子包平铺过多（40 个）且分组风格割裂**：
- **层级化分组（良好）**：`internal/modelgateway/*`（13 子包）、`internal/cli/*`（10 子包）、`internal/plugin/*`（2 子包）。
- **前缀平铺（杂乱）**：其余领域全部用前缀拼接平铺在 `internal/` 根目录下：
  - Agent 域（7 个并列顶层包）：`agent`、`agentexecution`、`agentinventory`、`agentlifecycle`、`agentproviders`、`agentruntime`、`agentstartup`
  - Session 域（8 个并列顶层包）：`session`、`sessionbackend`、`sessioncoord`、`sessionhost`、`sessionipc`、`sessionlifecycle`、`sessionreview`、`sessionstore`
  - 内存守护域（5 个并列顶层包）：`memalert`、`memguard`、`mempause`、`memrelief`、`memthrottle`
  - 终端域（5 个并列顶层包）：`terminal`、`terminallog`、`terminalui`、`tmuxruntime`、`ttyraw`
  - 极小单文件包：`gitcontext`（19 行）、`filelock`（75 行）、`id`（85 行）、`mempause`（51 行）

**2. 四个超大扁平 Go 包与巨型单文件**：

| Go 包 | 源码文件 / 行数 | 测试文件 / 行数 | 内部扇出（导入本仓包数） | 问题表现 |
| :--- | :---: | :---: | :---: | :--- |
| `backend/api` | **73f / 17,613L** | 71f / 10,557L | **28** | 所有业务（文件、Git、Agent、Claude/Codex 日志、搜索、收件箱、足球示例等）挤在单一 `package api` |
| `internal/agentexecution` | **74f / 11,763L** | 70f / 12,287L | **22** | Claude/Codex/Antigravity/OpenCode 适配、取消信号、恢复、工作区租约全部混在一个扁平包内 |
| `internal/modelgateway/service` | **39f / 5,339L** | 45f / 8,071L | **17** | 网关服务层承担过多编排细节 |
| `cmd/roami` | **42f / 7,743L** | 34f / 3,550L | **36** | 42 个文件直铺 `package main`，其中 `agent-*.go` 占 19 个、`native-session-cli.go` 单文件达 1,731 行 |

此外存在多个超千行单体源码文件：`backend/worktree/service.go`（1,853 行）、`cmd/roami/native-session-cli.go`（1,731 行）、`internal/sessionhost/vt.go`（1,230 行）、`backend/browser/screencast.go`（1,051 行），以及 Python 的 `server/http.py`（1,296 行）、`dispatch/swarm_plans.py`（1,182 行）、`dispatch/runner.py`（1,001 行）。

---

### P1-2：生产代码中残留无关示例 API 与三代历史品牌命名

1. **生产 HTTP 服务挂载了 449 行内存“足球经理”示例 API**：
   - `backend/api/football.go`（449 行，内置 `Northbridge FC`、`Harbor United`、`Lin Wei` 等硬编码假数据）在 `backend/api/api.go` 中初始化，并在 **`backend/server/server.go:340-352`** 正式挂载了 **13 个线上接口**（`/football/players`、`/football/teams`、`/football/transfers` 等）。
   - 该模块在前端、CLI、Agent 与测试中均无业务消费，明显属于早期开发/演示/联调遗留代码，应从生产服务中彻底移除。
2. **已退役入口与三代品牌名（`ttmux` / `roam` / `roami`）并存**：
   - `AGENTS.md:265` 已宣布 `ttmux` 入口退役，但 `backend/ttmux/` 仍作为核心会话适配器存在并被 `internal/metadb` 依赖（包名与语义已经过时，实际已转为调用进程内 `internal/cli` 与 `internal/tmuxruntime`）。
   - 命名割裂：`frontend/package.json` 仍叫 `ttmux-web-ui`、全站 CSS 前缀仍为 `.tt-*`、`.gitignore` 仍保留 `/cli/ttmux-cli-go`、`ttmux-web`、`/backend/roam`；字体和示例插件仍叫 `roam-symbols-*.woff2`、`roam-plugin.json`；`AGENTS.md:367` 的 PR 截图 URL 指向 `ybz21/Roam` 而 `go.mod` 为 `ybz21/Roami`。

---

### P1-3：前端 `frontend/src/` 扁平化失控、概念同名冲突与三套 UI/样式并存

1. **缺少清晰的分层目录，`src/` 根与大特性目录严重扁平**：
   - `frontend/src/` 根目录下直接堆放 **48 个文件**（31 源码 + 17 测试），混合了 API 客户端（`api.ts`）、路由（`route-hash.ts`）、主题（`theme.tsx`）、图标（`icons.tsx`）、布局（`layout.ts`）、偏好设置（`preferences.ts`）、轮询（`visible-poll.ts`、`session-poll.ts`）、状态（`view-state.tsx`、`workspace-state.ts`）、设备工具（`avd-profile.ts`、`phone-devices.ts`）以及 3,494 行主样式表 `index.css`。
   - `components/agent/` 平铺 **157 个文件**（102 源码 + 55 测试，**0 个子目录**），混合了聊天、任务、记忆、RSI、收件箱、调试、上下文用量等多个子域。
   - `components/capabilities/` 平铺 **112 个文件**（83 源码 + 29 测试，**0 个子目录**），混合了模型管理、网关、聚合池、Magpie 插件、能力市场等子域。
   - 通用基础组件散落两处：`BackButton.tsx`、`MobileSubPage.tsx`、`ErrorBoundary.tsx`、`UpdateBanner.tsx` 直接平铺在 `components/` 根目录，而 `components/ui/` 下仅有 7 个合计 54 行的 Radix 封装文件。
2. **文件同名但概念完全不同**：
   - `frontend/src/workspace-state.ts`：`WorkspaceStateStore`（客户端内存视图/草稿/缓存快照存储）；
   - `frontend/src/app/workspace-state.ts`：`createWorkspaceState`（与后端 `GET/PATCH /workspace` 同步终端与文件标签的状态机）。
   - 两者同名且都在高频使用路径上，极易在 import 自动补全和代码评审中混淆。
3. **三套 UI/样式体系并存，依赖冗余与构建过重**：
   - **`antd` 是事实标准**（184 个源码文件导入）；
   - 同时 `package.json` 引入了 **9 个 Tailwind + Radix + CVA 生态依赖**（6 个 `@radix-ui/*` + `tailwindcss` + `@tailwindcss/vite` + `class-variance-authority` + `clsx` + `tailwind-merge`），但全仓仅 **3 个业务文件**（`VoiceInput.tsx`、`AggregationMemberOrder.tsx`、`model-controls.tsx`）使用了 `components/ui/` 或 `@radix-ui`！
   - 样式层面又存在 3,494 行单体 `index.css` + 373 行 `mobile-material.css` + 61 个分散 CSS 文件。
   - 国际化文件 `i18n/locales/zh-CN.ts`（6,470 行）与 `en-US.ts`（6,461 行）均为巨型单文件，多人并行改动极易产生合并冲突。
   - 前端将 `monaco-editor`、`echarts`、`mermaid`、`three`、`pdfjs-dist`、`xlsx-js-style`、`docx-preview`、`antd`、`xterm` 全部打入同一 SPA，构建脚本不得不配置 `NODE_OPTIONS=--max-old-space-size=6144`（6 GB 堆内存）。
4. **文档规范滞后**：
   - `AGENTS.md:19` 仍指示前端结构遵循 `docs/design/web/04-frontend.md`，但该文档本身已注明所列 `web/src/{shell,api,store,hooks,pages}` 及 `react-router`/`Zustand` 均为早期草案，与当前代码完全不符。

---

### P1-4：仓库根级膨胀，测试、技能与文档资产归属混乱

1. **评测数据集直铺仓库根目录**：`cases/` 包含 **109 个用例目录（592 个文件）**，与 `cmd/`、`internal/`、`frontend/` 平级放在根目录，视觉噪音大；它本质属于 Agent/RSI 评测资产（`agent-runtime` 与 `scripts/dev/agent-evaluation` 消费），却没有归入统一的 `eval/` 或 `benchmarks/` 目录。
2. **测试与验证脚本分散在 6 个入口**：
   - 单元/组件测试：`*_test.go`、`agent-runtime/tests/`、`frontend/src/**/*.test.*`、`skills/*/tests/`；
   - 集成/E2E/自测分散在：根 `tests/`（6 文件）、`scripts/dev/selftest/`（11 文件）、`scripts/dev/agent-acceptance/`（9 文件）、`scripts/dev/agent-evaluation/`（6 文件）、`scripts/dev/p2p/`（4 文件）、`scripts/dev/bench/`（1 文件）。
3. **`skills/` 混杂三类完全不同角色的内容 + 存在两处 `skills/`**：
   - 根 `skills/` 同时包含：① 仓库自身研发流程 Skill（`babysit-pr`、`dev-roles`、`cc-swarm`）；② 产品内置能力/模板 Skill（`roami-session`、`okr-development` + Go 文件 `okr-template.go`）；③ 自带完整 Python 源码与 pytest 套件的垂直业务 Skill（`market-series-report`、`presentation-edit`、`tabular-analysis`、`video-assembly`，共 ~9,000 行代码，还专门在 `scripts/dev/quality/` 写了一套 profile 检查逻辑）。
   - 同时 `agent-runtime/src/roami_agent/skills/` 下还存在另一套内置 Skill（`browser_use`、`roami`）。
4. **`docs/` 体积膨胀至 24.76 MB（1,143 文件）且原型存放双轨**：
   - 仅 `docs/design/` 就占 16.68 MB（1,053 文件，含 378 个 HTML 原型，最大单文件 `gateway-model-system/orchestration/current.html` 达 8,983 行），`docs/screenshots/` 占 5.43 MB；
   - `docs/design/` 下混存 100 个 `YYYYMMDD-中文或英文主题` 目录和 9 个无日期目录（`web`、`cluster`、`p2p`、`plugin`、`gateway-model-system` 等）；
   - `frontend/prototypes/`（13 个 TSX/CSS 原型文件）与 `docs/design/` 原型职责重叠。
5. **碎片化单文件根目录**：`assets/`（仅 1 个 SVG）、`configs/`（仅 1 个模板），而图片/静态资产实际散落在 `assets/`、`docs/assets/`、`docs/screenshots/`、`frontend/public/`、`frontend/src/assets/` 五处。

---

### P2：命名规范漂移与局部规则违背

1. **Go 源码文件命名风格严重不统一**：
   - 统计非测试 `.go` 文件：`kebab-case` 共 **258 个**（`cmd` 30、`internal` 152、`backend` 74、`plugins` 2），`snake_case` 共 **74 个**，且 `internal/` 下出现 **12 个连字符与下划线混用**的文件（如 `pty-scope_linux.go`、`codex-initial-process_linux.go`、`session-cancel-signal_other.go`）。
   - Go 生态因构建标签（`_linux.go`、`_darwin.go`、`_test.go`）普遍采用 `snake_case.go`，连字符命名在遇到平台后缀时必然退化为 `kebab-case_os.go` 的割裂形态。
2. **少量文件违反 `AGENTS.md` 明文禁止的泛化命名**（禁止 `helpers`/`utils`/`common`/`misc`/`shared`）：
   - `frontend/src/components/files/file-utils.ts`
   - `agent-runtime/src/roami_agent/executors/shared_cron_runner.py`（及对应测试）
   - `scripts/install/lib/common.sh`
   - （`roam-symbols-misc.woff2` 为字体资产可豁免，但代码文件应按领域命名，如 `file-path-format.ts`、`cron_runner.py`、`logging.sh`。）
3. **跨模块特征交叉耦合（前端）**：
   - `components/terminal` → `components/sessions`（19 处）、`components/projects` → `components/sessions`（16 处）、`components/capabilities` → `components/settings`（16 处），反映出共享领域类型/Hook 尚未从具体页面组件中抽离。

---

## 5. 目标目录架构蓝图（推荐形态）

在不拆仓库、保持单一 `go.mod` 与现有部署习惯的前提下，建议逐步向如下清晰边界收敛：

```text
roami/
├── cmd/                       # 极薄入口：仅参数解析与依赖装配
│   ├── roami/                 # 拆分 agent/session 子命令至 internal/cli/*
│   └── roami-term/
├── pkg/                       # 真正对外稳定的公开契约（禁止依赖 internal/）
│   └── plugin/                # manifest + rpc + sdk
├── internal/                  # 所有 Go 私有实现（收拢原 backend/，按领域分层）
│   ├── server/                # 原 backend/server + auth + http 路由装配
│   ├── api/                   # 按域拆分子包：files/ git/ sessions/ agent/ cluster/ okr/
│   ├── domain/ (或按一级域分组)
│   │   ├── agent/             # 收拢原 7 个 internal/agent* + backend/agentproxy
│   │   ├── session/           # 收拢原 8 个 internal/session* + 原 backend/ttmux 适配
│   │   ├── terminal/          # 收拢 terminal* + tmuxruntime + ttyraw + backend/pty
│   │   ├── memguard/          # 收拢原 5 个 internal/mem*
│   │   ├── workspace/         # 收拢 backend/project + backend/worktree（彻底消除反向依赖）
│   │   ├── modelgateway/      # 保持现有 13 子包优秀结构
│   │   ├── modelplugins/      # Go 宿主逻辑（JS 运行时迁至 runtime-js/ 独立管理与测试）
│   │   ├── browser/           # Go 镜像控制（Playwright 驱动迁至独立的 node 子目录）
│   │   ├── cluster/ p2p/ phone/ okr/ search/
│   │   └── storage/           # storage + metadb + filelock + fsguard
│   ├── cli/                   # CLI 命令族实现
│   └── plugin/                # 宿主插件加载与 RPC 调度
├── plugins/                   # 内置插件（严格只依赖 pkg/plugin/*，零 internal/ 依赖）
├── prompts/ (或 contracts/)   # 跨语言共享静态契约：prompts/、commands.json、okr-template/
├── agent-runtime/             # Python 在线运行服务（保持 roami_agent 核心精简）
│   ├── src/roami_agent/       # storage 仅依赖 protocol；拆分出独立 evaluation/rsi 包或子包
│   ├── src/roami_okr/         # 通过清晰 service/port 接口接入 roami_agent
│   ├── migrations/
│   └── tests/
├── eval/                      # 收拢原根级 cases/ + scripts/dev/agent-evaluation/ + acceptance
├── frontend/
│   └── src/
│       ├── app/               # 应用启动、路由、Shell（workspace-tabs-state 消除同名冲突）
│       ├── api/               # 请求客户端、SSE/WS、接口类型
│       ├── hooks/             # 跨页面复用 Hook（layout/preferences/poll/page-activity）
│       ├── stores/            # view-state-store 等客户端状态
│       ├── styles/            # 拆分原 3,494 行 index.css 为 tokens/base/layout/mobile
│       ├── components/        # 纯通用基础组件（合并原散落组件与 ui/，统一基于 Antd）
│       ├── features/          # 按业务域分组，agent/ 与 capabilities/ 内部按子域建子目录
│       ├── i18n/locales/      # 按业务域分模块拆分 6.4k 行词条文件再汇总导出
│       └── p2p/
├── mobile/android/            # Android 客户端（保持现状）
├── skills/                    # 区分 repo-skills/（研发流程）与 product-skills/（随产品分发）
├── scripts/                   # build/ install/ deploy/ dev/ quality/（收拢根 tests/ 与 selftest/）
└── docs/                      # 规范文档与核心设计保留；历史大体积 HTML 原型/截图考虑归档或独立分支
```

---

## 6. 分阶段重构路线图（摘要）

具体按 PR 拆解的实施清单、精确文件与符号级改动表、验证命令与量化验收指标见配套整改文档：[`remediation-plan.md`](./remediation-plan.md)。

- **Phase 1（低风险止血立规，PR-01 ~ PR-05）**：接入 282 个前端 Vitest 测试至 `check.sh`/CI、清除 `/football/*` 残留路由、修复 `pkg/plugin/sdk` 与 `plugins/hostmonitor` 越界依赖、清理同名冲突与违规泛化命名、落地 Go/Python 架构边界静态守卫。
- **Phase 2（边界收口与核心解耦，PR-06 ~ PR-11）**：切断 Go `internal -> backend` 反向依赖、清零 Python `storage/` 13 处向上导入、抽离跨语言 `prompts/`、按子域拆分 `components/agent/` 与 `components/capabilities/`、拆分 `index.css` 与 `i18n`、收敛 Radix/Tailwind 双 UI 栈。
- **Phase 3（中长期目录大一统与治理，PR-12 ~ PR-16）**：Go `internal/` 前缀包归组与收拢 `backend/*`、拆分四大 Go 上帝包、Python RSI（`improvement/`）独立成包与 `cases/` 迁入 `eval/cases/`、`skills/` 与测试入口收拢、`docs/` 资产瘦身与历史品牌名收尾。

---

*报告结束。所有指标与路径均通过对工作区源码的静态扫描与人工核验得出。*
