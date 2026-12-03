# Roami（ttmux）仓库代码结构整改方案

> **配套诊断报告**：[`report.md`](./report.md)｜[目录入口](./README.md)  
> **制定日期**：2026-12-01｜**最新进度同步**：2026-12-03（PR-01~PR-10、PR-12、PR-13a、PR-14a 已全部合入 `main`，`backend/` 源码已清零收拢至 `internal/`）  
> **目标**：在不中断线上部署、不破坏单二进制自包含构建、不引入大规模重写风险的前提下，分 **3 个阶段 / 16 个原子 PR** 系统收敛仓库目录结构、模块边界与质量门禁。

---

## 1. 整改原则与工程约束

1. **先立护栏，再搬代码**：Phase 1 先补齐前端 Vitest 门禁并落地架构边界静态检查脚本，确保后续每一次重构都在自动护栏保护下推进，且**已修复的边界不再回退**。
2. **一 PR 一主题，结构移动与行为改动分离**：纯目录迁移/重命名 PR 禁止顺手改业务逻辑，保证 diff 清晰、review 成本低、随时可 `git revert`。
3. **保留单一 `go.mod` 与现有发布链路**：继续保持 `scripts/build/build-roami.sh`、`install.sh`、`agent-runtime` wheel 打包与 Docker 构建可用，不盲目拆仓。
4. **严格遵守 `AGENTS.md` 质量与提交流程**：
   - 提交与 PR 标题遵循 Conventional Commits（`chore(arch): ...` / `refactor(backend): ...` / `ci(frontend): ...`）；
   - 每个 PR 必须通过 `scripts/dev/quality/check.sh full`（Go 改动通过 `scripts/dev/isolated-roami.sh` 隔离运行），并按规定附 PR 截图（非界面改动截终端验证输出，界面改动截改前/改后及手机端）。

---

## 2. 整改总览与 PR 排期看板

| 阶段 | PR 编号 | 整改主题 | 对应诊断项 | 优先级 | 状态（2026-12-03） | 追踪 Issue / 落地 PR |
| :---: | :---: | :--- | :---: | :---: | :---: | :--- |
| **Phase 1**<br>止血立规 | **PR-01** | 接入 282 个前端 Vitest 测试至 `check.sh` 与 CI | P0-4 | **P0** | **已完成** | #1240（已关）· PR #1246 (`3abcff4b`) |
| | **PR-02** | 清除生产残留 `/football/*` 示例 API | P1-2 | **P1** | **已完成** | #1241 · PR #1247 (`ee61ac86`) |
| | **PR-03** | 修复 `pkg/plugin/sdk` 与 `plugins/hostmonitor` 越界依赖 `internal/` | P0-1 | **P0** | **已完成** | #1241 · PR #1247 (`ee61ac86`) |
| | **PR-04** | 清理禁名文件、`workspace-state` 同名与过期 `AGENTS.md` | P1-3 / P2 | **P1** | **基本完成** | PR #1254 (`7a60dd50`) + PR #1255 (`26c4c113`)；仅余 `scripts/install/lib/common.sh` 留归 #1244 |
| | **PR-05** | 落地 Go/Python 架构边界静态守卫脚本（接入 `check.sh`）并清零已修复基线 | P0-1 / P0-3 | **P0** | **已完成** | #1240（已关）· PR #1246 (`3abcff4b`) + PR #1254 (`7a60dd50`) + PR #1256 (`e6c2db0d`) |
| **Phase 2**<br>边界收口 | **PR-06** | 切断 Go `internal -> backend` 反向依赖（迁出 `project`/`worktree`/`ttmux`） | P0-1 | **P0** | **已完成** | #1250（已关，#1241）· PR #1256 (`e6c2db0d`) |
| | **PR-07** | 消除 Python `storage/` 12 个文件的 13 处向上导入 | P0-3 | **P0** | **已完成** | #1242 · PR #1249 (`7a51229c`) |
| | **PR-08** | 抽离跨语言共享 Prompt 资产（解除 `agent-runtime` 穿透 `backend/api/prompts`） | P0-2 | **P0** | **已完成** | #1251（已关，#1242）· PR #1257 (`17d221eb`) |
| | **PR-09** | 拆分前端超大扁平目录 `components/agent/`(157f) 与 `components/capabilities/`(112f)（含 `workspace-state` 重命名） | P1-3 | **P1** | **已完成** | #1252（已关，#1243）· PR #1255 (`26c4c113`) |
| | **PR-10** | 拆分 `frontend/src/index.css`(3.5kL) 与 `i18n/locales/*.ts`(6.5kL) | P1-3 | **P1** | **已完成** | #1258（已关，#1243）· PR #1262 (`dbda9b99`) |
| | **PR-11** | 收敛前端 UI 技术栈（清理仅 3 处使用的 Radix/Tailwind 依赖）与优化构建内存 | P1-3 | **P1** | **进行中（Codex+Claude）** | #1270（#1243） |
| **Phase 3**<br>深度演进 | **PR-12** | Go `internal/` 前缀包层级归组（`agent*`/`session*`/`mem*`/`terminal*`）并清零 `GO_NAME_BASELINE` | P1-1 / P2 | **P1** | **已完成** | #1259（已关，#1241）· PR #1265 (`ecaad4aa`) |
| | **PR-13a** | 按领域归组 `backend/` 剩余 15 个包并统一收拢至 `internal/` | P0-1 / P1-1 | **P1** | **已完成** | #1267（已关，#1241）· PR #1268 (`f3dc4af0`) |
| | **PR-13b** | 拆分 Go 三大上帝包（`cmd/roami`、`internal/api`、`internal/agent/execution`） | P1-1 | **P1** | **PR-13b-1/2 进行中（Codex+Claude）** | #1271 / #1272（#1241） |
| | **PR-14** | Python RSI 独立成包 + `roami_okr` 门面（PR-14a）+ 根 `cases/` 迁入 `eval/cases/`（PR-14b） | P0-3 / P1-4 | **P1** | **PR-14a 已完成** / PR-14b 待排期 | #1260（已关，#1242）· PR #1263 (`7a55aa5b`) |
| | **PR-15** | 梳理 `skills/` 分类与收拢 6 处分散测试脚本入口 | P1-4 | **P2** | 待排期 | #1244 |
| | **PR-16** | `docs/` 24.8MB 瘦身与原型归口 + 历史品牌名（`ttmux`/`roam`）清理 | P1-2 / P1-4 | **P2** | 待排期 | #1244 |

---

## 3. Phase 1：止血与低风险立即可做（第 1 周）

> 特点：改动面小、收益立竿见影、几乎零行为风险，建议优先连续合入。

### PR-01：`ci(frontend): 补齐 Vitest 单元测试至统一质量门禁`

- **问题根因**：`AGENTS.md:337` 明确要求前端改动必须运行 `npx vitest run`，但 `scripts/dev/quality/check.sh:99-111` 与全部 5 个 `.github/workflows/*.yml` 均未调用 `vitest`，导致 282 个前端测试脱离 CI 护航。
- **改动文件**：
  - `scripts/dev/quality/check.sh`
  - `.github/workflows/quality.yml`（如直接复用 `check.sh` 则仅需核对超时与并发参数）
- **实施步骤**：
  1. 先在本机执行 `(cd frontend && npx vitest run)`，确认现有 282 个测试全绿；若存在已有失败用例，拆分为前置修复 commit 或记录并修复后再启用门禁。
  2. 在 `scripts/dev/quality/check.sh` 的 `Frontend checks` 段中，于 `npm run typecheck` 后加入：
     ```bash
     if [ "$MODE" != quick ]; then
       section "Frontend tests"
       (cd frontend && npx vitest run)
     fi
     ```
     （若单测总耗时在 15 秒内，也可在 `quick` 模式按前端变更条件触发）。
  3. 同步核查 `scripts/dev/quality/python-check-plan.mjs`，如有必要补齐 `frontend` 变更判定标志，避免非前端改动徒增 CI 耗时。
- **验收标准**：
  - `scripts/dev/quality/check.sh full` 输出明确包含 `Frontend tests` 并全部通过；
  - 故意破坏一个组件测试时，`check.sh full` 返回非 0。

---

### PR-02：`refactor(api): 移除生产服务残留的 /football/* 示例接口`

- **问题根因**：`backend/api/football.go`（449 行内存假数据 CRUD）仍在 `backend/server/server.go:340-352` 暴露了 13 条线上 HTTP 路由，全仓无任何业务调用。
- **改动文件**：
  - 删除 `backend/api/football.go`
  - 编辑 `backend/api/api.go`：移除 `API.Football` 字段及 `NewFootballStore()` 初始化
  - 编辑 `backend/server/server.go:340-352`：删除 13 条 `/football/*` 路由注册
- **实施步骤**：
  1. 执行 `git grep -i football` 确认除上述 3 个 Go 文件与 `docs/product-evolution/commits.md` 历史记录外无其他引用。
  2. 删除文件与字段/路由引用。
- **验收标准**：
  - `go test ./backend/... ./cmd/...` 全绿；
  - `scripts/dev/isolated-roami.sh <dir> scripts/dev/quality/check.sh full` 通过。

---

### PR-03：`refactor(plugin): 修复 pkg/plugin/sdk 与 plugins/hostmonitor 对 internal/ 的越界依赖`

- **问题根因**：
  - 公开 SDK `pkg/plugin/sdk/sdk.go:12` 导入了 `internal/plugin/rpc`；
  - 内置插件 `plugins/hostmonitor/swap.go:12` 直接导入 `internal/procctl`（仅调用 `procctl.ProcessAlive(pid)` 与 `procctl.SetDetached(cmd)` 两处）。
- **精确影响清单（已实测）**：
  - `internal/plugin/rpc/` 仅 2 文件：`rpc.go`、`rpc_test.go`；
  - 全部 4 个导入方：`pkg/plugin/sdk/sdk.go`、`internal/plugin/daemon.go`、`internal/plugin/host.go`、`internal/plugin/hostapi.go`；
  - `plugins/hostmonitor/swap.go:112, 189`。
- **实施步骤**：
  1. `git mv internal/plugin/rpc pkg/plugin/rpc`；
  2. 将上述 4 个 Go 文件中的导入路径从 `github.com/ybz21/Roami/internal/plugin/rpc` 更新为 `github.com/ybz21/Roami/pkg/plugin/rpc`；
  3. 解耦 `plugins/hostmonitor/swap.go`：
     - 方案 A（推荐）：在 `plugins/hostmonitor/` 内新增平台文件（`proc_unix.go` / `proc_other.go`，约 25 行）实现进程存活检测与 `Setsid` 脱离，或将该能力抽到 `pkg/plugin/sdk` 宿主辅助接口；
     - 移除 `plugins/hostmonitor/swap.go` 对 `internal/procctl` 的导入。
- **验收标准**：
  - `go list -f '{{.Imports}}' ./pkg/... ./plugins/...` 输出中 **0 条**包含 `/internal/`；
  - `go test ./pkg/... ./plugins/... ./internal/plugin/...` 全绿。

---

### PR-04：`chore(naming): 消除 workspace-state 同名冲突、清理违规泛化命名与过期文档引用`

- **问题根因**：
  - `frontend/src/workspace-state.ts`（客户端视图缓存 store）与 `frontend/src/app/workspace-state.ts`（服务端 `/workspace` 状态机）同名不同义；
  - 3 个文件违反 `AGENTS.md:195`（禁止 `helpers`/`utils`/`common`/`misc`/`shared`）；
  - `AGENTS.md:19` 仍引用已废弃的 `docs/design/web/04-frontend.md`。
- **精确改动清单（已实测）**：
  1. **消除 `workspace-state` 同名冲突**：
     - `frontend/src/app/workspace-state.ts` → `frontend/src/app/workspace-tabs-state.ts`
     - `frontend/src/app/workspace-state.test.ts` → `frontend/src/app/workspace-tabs-state.test.ts`
     - 更新全部 **3 个引用方**：`frontend/src/app/useWorkspaceState.ts`、`frontend/src/app/task-workspace.test.tsx`、`frontend/src/app/workspace-tabs-state.test.ts`。
  2. **清理 3 个违规泛化命名文件**：
     - `frontend/src/components/files/file-utils.ts` → 按实际职责重命名为 `file-format.ts`（或拆为 `file-path-format.ts`），更新全部 **8 个导入方**（`Message.tsx`、`FileBrowser.tsx`、`FilePathBar.tsx`、`file-icons.tsx`、`CsvView.tsx`、`FileView.tsx`、`OfficeView.tsx`、`P2PTransferStatus.tsx`）；
     - `agent-runtime/src/roami_agent/executors/shared_cron_runner.py` → `cron_runner_protocol.py`（或 `cron_runner_base.py`），同步重命名 `test_shared_cron_runner.py`，更新唯一源码导入方 `systemd_cron_runner.py`；
     - `scripts/install/lib/common.sh` → `scripts/install/lib/install-env.sh`（按实际函数职责命名），更新唯一调用方 `scripts/install/preflight.sh` 及自身注释。
  3. **修正过期文档指针**：
     - 更新 `AGENTS.md:19`，将前端结构指针改为实际生效的架构文档（`docs/design/20261020-前端应用拆分/README.md` 与 `docs/design/20261113-文件工作区状态/architecture.md`）。
- **验收标准**：
  - `npm run typecheck && npx vitest run && npm run build` 通过；
  - Python `uv run --frozen pytest` 与 `bash -n scripts/install/**/*.sh` 通过；
  - 泛化命名扫描在源码目录中命中数为 0。

---

### PR-05：`ci(arch): 新增 Go 与 Python 架构边界守卫检查脚本`

- **目标**：用极轻量的自动化检查固化架构红线，并支持维护一份“待清理白名单（Baseline）”，做到**存量逐步削减、增量严格零新增**。
- **新增文件**：
  - `scripts/dev/quality/arch-boundary-audit.py`（或 `.mjs`，复用仓库已有的 Node 检查体系）
  - 接入 `scripts/dev/quality/check.sh`
- **守卫规则清单**：
  1. **Go 规则**：
     - `pkg/...` 与 `plugins/...` **严格禁止**导入任何 `github.com/ybz21/Roami/internal/...`（PR-03 后直接设为 0 容忍）；
     - `internal/...` **禁止新增**导入 `github.com/ybz21/Roami/backend/...`（初始白名单仅登记存量 3 条边，PR-06 完成后归零）；
     - 源码文件名禁止新增 `helpers`/`utils`/`common`/`misc`/`shared`；
     - 新增 Go 文件禁止出现连字符与下划线混用（`*-*_*.go`）。
  2. **Python 规则**：
     - `roami_agent.protocol` **严格 0 出向依赖**（不得导入同包其他任何子包）；
     - `roami_agent.storage` **禁止新增**对 `conversation`/`dispatch`/`context`/`replies`/`server`/`executors` 的导入（初始登记存量 13 处，PR-07 完成后归零）；
     - `roami_agent` 除 `app.py` 外，禁止其他模块直接导入 `roami_okr`。
- **验收标准**：
  - 在当前基线上运行通过；
  - 模拟新增一条违规导入时，脚本精准输出违规文件、行号与规则说明并以非 0 退出。

---

## 4. Phase 2：边界收口与核心解耦（第 2–3 周）

> 特点：聚焦最核心的架构债——切断 Go 反向依赖、理顺 Python 分层、拆分跨语言资源与前端超大平铺目录。

### PR-06：`refactor(go): 切断 internal -> backend 反向依赖`

- **问题根因**：`internal/agentexecution` 依赖 `backend/project`（17 处全仓引用）与 `backend/worktree`（28 处全仓引用），`internal/metadb` 依赖 `backend/ttmux`（32 处全仓引用）。
- **实施方案（建议拆为 2 个小 PR 以降低冲突）**：
  - **PR-06a（迁移 `project` 与 `worktree`）**：
    1. 将 `backend/project` → `internal/project`、`backend/worktree` → `internal/worktree`（或归组至 `internal/workspace/project`、`internal/workspace/worktree`）；
    2. 使用 `gofmt` / 批量导入替换更新 17 + 28 个文件的导入路径；
    3. 如 `backend/worktree/service.go`（1,853 行）可顺手留待 PR-13 拆分，本 PR 只做包迁移动作，保持零逻辑变更。
  - **PR-06b（解耦 `internal/metadb -> backend/ttmux`）**：
    1. 检查 `internal/metadb/metadb.go:14` 调用 `backend/ttmux` 的具体方法（主要是进程内 session 适配或 ANSI 清理等）；
    2. 将 `backend/ttmux` 迁入 `internal/sessioncompat`（或让 `metadb` 直接调用 `internal/application` / `internal/session`），彻底清除 `backend/ttmux` 对历史命名与反向引用的双重包袱；
    3. 将 `arch-boundary-audit` 中 `internal -> backend` 的白名单清空为 **0 容忍**。
- **验收标准**：
  - Go 静态依赖检查中 `internal -> backend` 边数为 **0**；
  - `scripts/dev/isolated-roami.sh <dir> go test ./...` 全绿。

---

### PR-07：`refactor(agent-runtime): 消除 storage 层向上依赖并收口 15 对双向导入`

- **问题根因**：`roami_agent/storage/`（69 文件）中有 12 个文件共 13 处反向导入上层业务包，导致持久层无法独立测试且极易引发循环导入。
- **逐文件精确解耦方案（基于 AST 扫描结果）**：

| # | 违规文件与导入符号 | 归类 | 推荐整改动作 |
| :-: | :--- | :---: | :--- |
| 1 | `storage/database.py:13` ← `conversation.message_content.LITERAL_CONTENT` | 常量/值对象 | 将 `LITERAL_CONTENT` 与 `message_content` 纯函数下沉至 `protocol/message_content.py`，`conversation` 保留兼容重导出 |
| 2 | `storage/request_coverage.py:5` ← `conversation.message_content.message_content` | 同上 | 同 #1，改从 `protocol.message_content` 导入 |
| 3 | `storage/swarm_delegations.py:6` ← `conversation.message_content.message_content` | 同上 | 同 #1，改从 `protocol.message_content` 导入 |
| 4 | `storage/native_transcript.py:5` ← `conversation.activity_payloads.preview` | 纯文本截断 | 将 `preview()` 下沉至 `protocol/text_preview.py`（零依赖纯函数） |
| 5 | `storage/swarm_completion_bridge.py:5` ← `conversation.activity_events.activity_event` | 事件构造器 | 将事件数据结构/工厂下沉至 `protocol/activity_events.py` |
| 6 | `storage/swarm_members.py:89` ← `dispatch.swarm_provider_generations.provider_summary` | 纯摘要映射 | 将 `provider_summary` 下沉至 `protocol/swarm_providers.py` |
| 7 | `storage/turn_journal.py:5,9` ← `context.task_evidence.completion_for_reply`, `replies.artifact_links.deliverable_links` | 业务聚合混入存储 | 将回执证据组装与链接提取上移至 `conversation/` 或 `replies/` 写入前预处理，`turn_journal.py` 只负责序列化与落库 |
| 8 | `storage/member_instances.py:35` ← `conversation.transcript.Conversations` | 业务编排混入存储 | 通过参数注入 transcript repository 或将跨表协调函数移至 `dispatch/` 服务层 |
| 9 | `storage/swarm_coordination.py:5` ← `conversation.idle.assert_main_idle` | 业务前置守卫 | 由调用方（`dispatch/`/`conversation/`）校验空闲态后再调用存储写入，或以 callable guard 注入 |
| 10 | `storage/swarm_coordination_tasks.py:6` ← `dispatch.task_sessions.assert_session_open` | 业务前置守卫 | 同 #9，校验逻辑留在 `dispatch/task_sessions.py`，存储层仅执行原子 SQL 事务 |
| 11 | `storage/swarm_member_yield.py:5` ← `dispatch.task_cancellation.request_task_cancellation` | 业务动作混入存储 | 将取消触发动作上移至 `dispatch/` 编排器，`storage` 只负责状态字段更新并返回待取消任务 ID |
| 12 | `storage/swarm_work_pause.py:60` ← `dispatch.task_revisions.TaskRevisions` | 跨表业务编排 | 拆分为底层 `TaskRevisionStore`（留在 `storage/`）与业务服务 `TaskRevisions`（留在 `dispatch/`） |

- **实施顺序**：先处理 #1–#6（纯下沉至 `protocol/`，1 个 PR），再处理 #7–#12（控制反转/编排上移，1–2 个 PR），完成后将 `arch-boundary-audit` 中 `storage` 向上导入白名单清零。
- **验收标准**：
  - `cd agent-runtime && uv run --frozen ruff check src tests && uv run --frozen pytest -q` 全绿；
  - `roami_agent.storage` 对非 `storage`/`protocol` 子包的导入数归零，顶层双向依赖对从 15 对至少压降至 ≤ 8 对。

---

### PR-08：`refactor(prompts): 抽离跨语言共享 Prompt 资产，解除跨目录硬穿透`

- **问题根因**：6 个核心执行 Prompt Markdown 文件存放在 Go 目录 `backend/api/prompts/`，导致 Python 打包脚本、Dockerfile、运行时代码与单测全部硬编码穿透父目录访问。
- **精确联动清单（已实测全部 6 处）**：
  1. `backend/api/prompts/` → 迁至顶层 `prompts/`（或 `contracts/prompts/`，与 Go/Python 平级）；
  2. 在 `prompts/` 下放置极简 `embed.go`（`package prompts` + `//go:embed *.md`），替代原先在 `backend/api/agent_capabilities.go:18` 的本地 embed；
  3. `agent-runtime/case_build.py:14`：从 `root.parent / "backend/api/prompts"` 改为 `root.parent / "prompts"`；
  4. `agent-runtime/improvement.Dockerfile:27` 与 `improvement.Dockerfile.dockerignore:17-19`：更新 `COPY prompts/...`；
  5. `agent-runtime/src/roami_agent/context/execution_brief.py:12`：更新回退查找路径；
  6. `agent-runtime/tests/test_execution_brief.py:21`：更新单测源路径。
- **后续延伸**：同模式评估将 `agent-runtime/src/{roami_agent,roami_okr}/commands.json` 也统一到 `contracts/commands/`，让 `agent-runtime/` 彻底移除根目录的 `commands.go`。
- **验收标准**：
  - `go test ./backend/api/...` 通过；
  - `cd agent-runtime && uv build --wheel`（构建 wheel 验证 `CaseBuildHook`）与 `uv run --frozen pytest tests/test_execution_brief.py` 通过。

---

### PR-09：`refactor(frontend): 按子域拆分 components/agent 与 components/capabilities 超大扁平目录`

- **问题根因**：`components/agent/` 平铺 157 文件（0 子目录）、`components/capabilities/` 平铺 112 文件（0 子目录），文件查找与代码评审成本极高。
- **建议拆为 2 个纯目录重组 PR（不改任何 JSX/逻辑）**：
  - **PR-09a：`frontend/src/components/agent/` 拆分为 6 个内聚子目录**：
    - `chat/`：`AgentChat`、`AgentConversation`、`AgentMessageView`、`AgentComposerPlus`、`AgentDraftFiles`、`AgentModelPicker`、`AgentCompactionStatus`、`AgentContext*`、`AgentReplyPreview`、`AgentQuestion` 及对应 hooks/css
    - `tasks/`：`AgentTasks`、`AgentTaskActivity`、`AgentTaskRecord`、`AgentDeliveryStatus`、`Task*`、`ArtifactPreviewPage`、`main-task-activity`、`task-*`、`useAgentTask`
    - `memory/`：`AgentMemory`、`MemoryList`、`MemoryDetail`、`memory-*`、`agent-memory-events`、`useMemoryCatalog`
    - `rsi/`：`AgentImprovement`、`Rsi*`、`rsi-*`、`audio-verification-evidence`、`experiment-workflow.css`、`useRsiArtifact`
    - `native/`：`NativeConversation`、`NativeSession*`、`native-session.css`、`native-transcript.ts`
    - `workspace/`（或保留顶层入口）：`AgentHomePage`、`AgentWorkspaceRail`、`AgentPageBoundary`、`AgentHistory`、`AgentActivity`、`AgentDebug`、`AgentNotifications*`、`AgentInbox`、`AgentOutbox`、`AgentReminders` 及共享协议 `agent-protocol.ts`
  - **PR-09b：`frontend/src/components/capabilities/` 拆分为 5 个内聚子目录**：
    - `gateway/`：`Gateway*`、`ModelGatewayWorkspace`、`gateway-*`
    - `aggregation/`：`Aggregation*`、`ModelAggregationWorkspace`、`RoutingStrategyPreview`、`routing-preview`、`use-aggregation-member-drag`、`model-member-facts`、`model-routing-*`
    - `magpie/`：`Magpie*`、`magpie-*`
    - `models/`：`ModelHub*`、`ModelCapabilities*`、`ModelMonitoring*`、`ModelSelectionFields`、`ModelSourceEditor`、`ModelUsage*`、`LocalModelSources`、`SourcePricingSettings`、`AgentModels`、`RoamiAgent*`、`model-*`、`source-*`
    - `market/`：`CapabilitiesPage`、`Capability*`、`MarketSources`、`SkillMarketDetail`、`AgentCatalog`、`AgentBalance`、`CatalogDeleteAction`、`capability-format`、`catalog-deletion`、`market-error`、`skill-document`
  - **平滑迁移技巧**：可在 `components/agent/index.ts`、`components/capabilities/index.ts` 提供清晰 barrel 导出给外部模块（如 `AppRoutes.tsx`、`Projects.tsx`），减少跨特性相对路径深度。
- **验收标准**：
  - `cd frontend && npm run typecheck && npm run i18n:check && npm run hover:check && npx vitest run && npm run build` 全绿；
  - 桌面与手机端抽样打开 Agent 主页、任务详情、能力/模型中心核验无渲染回归。

---

### PR-10：`refactor(frontend): 模块化拆分 index.css(3.5kL) 与 i18n 词条文件(6.5kL)`

- **问题根因**：`frontend/src/index.css`（3,494 行）与 `i18n/locales/{zh-CN,en-US}.ts`（各 ~6,470 行）成为全仓冲突热点。
- **实施方案**：
  1. **CSS 拆分**：在 `frontend/src/styles/` 下按层级拆分：
     - `tokens.css`（暗/亮色 CSS 变量、字体/间距/圆角阶梯）
     - `reset-base.css`（`html, body { overflow: hidden }`、基础排版、滚动条）
     - `primitives.css`（`.tt-pagehead`、`.tt-act`、按钮/标签/通用卡片）
     - `shell-layout.css`（桌面骨架、侧边栏、终端 Dock）
     - `mobile-material.css`（从 `src/` 移入 `src/styles/`）
     - 保留 `src/index.css` 仅作为顺序 `@import` 入口，保证样式级联顺序 100% 不变。
  2. **i18n 拆分**：在 `frontend/src/i18n/locales/zh-CN/` 与 `en-US/` 下按一级页面/域拆分为具名领域文件（如 `core.ts`、`shell.ts`、`sessions.ts`、`terminal.ts`、`files.ts`、`projects.ts`、`agent.ts`、`capabilities.ts`、`settings.ts`、`plugins.ts`，遵守 `AGENTS.md` 避免 `common`/`shared`/`utils`），原 `zh-CN.ts`/`en-US.ts` 汇总展开导出；同步核对 `frontend/scripts/i18n-audit.mjs` 是否兼容多文件读取（必要时一并适配）。
- **验收标准**：
  - `npm run i18n:check`、`npm run hover:check`、`npm run typecheck`、`npx vitest run`、`npm run build` 全绿；
  - 导出对象键集合与拆分前完全一致（可写一次性对比脚本校验 `Object.keys` 零增删）。

---

### PR-11：`refactor(frontend): 收敛 Radix/Tailwind 双 UI 栈并优化 Vite 构建分包`

- **问题根因**：`antd` 在 184 个文件使用，但为仅有的 3 个业务组件（`VoiceInput.tsx`、`AggregationMemberOrder.tsx`、`model-controls.tsx`）及 `tool-parts.tsx` 引入了 9 个 `@radix-ui/*` + Tailwind CSS v4 + CVA 依赖，造成样式心智割裂；同时多款巨型第三方库打入主流程导致构建需要 6 GB 堆内存。
- **实施方案**：
  1. **UI 栈收敛**：
     - 核查 `VoiceInput.tsx`、`AggregationMemberOrder.tsx`、`model-controls.tsx`、`model-controls.css`、`tool-parts.tsx` 中对 `components/ui/*`、`@radix-ui/*`、`cva`、`twMerge` 及 Tailwind 工具类的具体依赖；
     - 用现有 `antd` 组件或项目标准 `<button type="button">` + 设计系统 token 样式替换上述 4–5 处用法；
     - 删除 `frontend/src/components/ui/`（仅 54 行），从 `frontend/package.json` 移除 9 个冗余依赖（6 个 `@radix-ui/*`、`tailwindcss`、`@tailwindcss/vite`、`class-variance-authority`、`clsx`、`tailwind-merge`）及 `vite.config.ts` 中的 Tailwind 插件。
  2. **构建内存与产物体积优化**：
     - 核查 `monaco-editor`、`echarts`、`mermaid`、`three`、`pdfjs-dist`、`xlsx-js-style`、`docx-preview` 是否均已通过动态 `import()` 懒加载，并在 `vite.config.ts` 的 `rollupOptions.output.manualChunks` 中做合理分块；
     - 测试降低 `NODE_OPTIONS=--max-old-space-size`（目标从 6144 MB 降至 ≤ 3072 MB）。
- **验收标准**：
  - `npm run build` 成功且首屏 JS bundle 体积持平或下降；
  - 按 `docs/development/web-ui-checklist.md` 对受影响的语音输入、模型控制与聚合排序页面做桌面 + Android 真机触控验收并附前后截图。

---

## 5. Phase 3：中长期目录大一统与治理（按迭代自然推进）

> 特点：体量较大，建议借日常需求迭代窗口逐步推进，切忌冻结主干搞“大停工重构”。

### PR-12：`refactor(go): internal/ 前缀平铺包层级归组与命名规范收敛`

- **目标**：将 `internal/` 从 40 个一级子包收敛至 ~15 个清晰领域目录，对齐 `internal/modelgateway/*` 与 `internal/cli/*` 的成熟范式：
  - `internal/agent/{core,execution,inventory,lifecycle,providers,runtime,startup}`（收拢原 7 个 `agent*` 包）
  - `internal/session/{core,backend,coord,host,ipc,lifecycle,review,store}`（收拢原 8 个 `session*` 包）
  - `internal/memguard/{guard,alert,pause,relief,throttle}`（收拢原 5 个 `mem*` 包）
  - `internal/terminal/{core,log,ui,tmux,ttyraw}`（收拢原 5 个终端包）
- **命名收敛策略**：不一次性重命名存量 258 个 `kebab-case.go`（避免破坏 `git blame`），但通过 `AGENTS.md` + `arch-boundary-audit` 约定：**新创建的 Go 文件统一采用 `snake_case.go`**，并优先清理已存在的 12 个 `kebab-case_os.go` 混血文件名。

---

### PR-13：`refactor(go): 拆分四大上帝包并将 backend/ 逐步收拢至 internal/`

- **拆包优先级（按扇出与文件数排序）**：
  1. **`backend/api/`（73 源码 + 71 测试，扇出 28）**：按业务路由组拆分为 `api/files`、`api/git`、`api/sessions`、`api/agent`、`api/activity`、`api/inbox`、`api/settings` 等子包，每个子包持有最小依赖接口而非共享一个全能 `*API` 巨型结构体。
  2. **`internal/agentexecution/`（74 源码 + 70 测试，扇出 22）**：按 Provider 拆出 `claude/`、`codex/`、`antigravity/`、`opencode/` 子包，核心目录仅留统一生命周期、取消围栏、回执所有权与工作区租约接口。
  3. **`cmd/roami/`（42 源码 + 34 测试，扇出 36）**：将 19 个 `agent-*.go` 与 1,731 行 `native-session-cli.go` 的业务执行逻辑下沉至 `internal/cli/agent/` 与 `internal/cli/session/`，`cmd/roami/` 只保留极薄的命令注册与退出码映射。
  4. **收拢 `backend/*` → `internal/*`**：待以上拆包稳定后，将 `backend/{server,api,auth,browser,cluster,config,home,okr,p2p,phone,pty,race,search,stream,agentproxy}` 整体迁入 `internal/`，根目录下彻底消除 Go `backend/` vs `internal/` 双轨困惑。
  5. **嵌入式 JS 独立治理**：将 `internal/modelplugins/runtime/`（4,921 行 JS，含 3,757 行 `magpie-host.js`）与 `backend/browser/automation/`（Node 项目）拆出清晰源码目录并补齐 lint/单测。

---

### PR-14：`refactor(eval): Python RSI（improvement/）独立成包与根级 cases/ 归位`

- **目标**：
  1. 将 `roami_agent/improvement/`（136 文件、19.7k 行）拆分为 `agent-runtime/src/roami_rsi/`（或独立 pyproject workspace 包），通过 HTTP/CLI 契约或显式公开接口与 `roami_agent` 交互，彻底消除 `improvement <-> server/app` 双向依赖；
  2. 为 `roami_okr/`（32 文件）定义窄化的 `AgentRuntimePort` / `StoragePort` 接口，将 46 处直连 `roami_agent.storage` 内部实现的耦合收敛到统一门面；
  3. 将仓库根目录 109 个评测目录 `cases/` 迁至 `eval/cases/`，并将 `scripts/dev/agent-evaluation/` 与 `scripts/dev/agent-acceptance/` 归口至 `eval/`，同步更新 `agent-runtime/case_build.py` 与文档路径。

---

### PR-15：`chore(repo): 厘清 skills/ 分类与收拢分散的测试脚本入口`

- **目标**：
  1. 明确区分两类 Skill：
     - 仓库自身研发流程 Skill（`babysit-pr`、`dev-roles`、`cc-swarm`）归入 `.agents/skills/` 或 `skills/repo/`；
     - 产品随行分发 Skill（`roami-session`、`okr-development` 及垂直领域 Python Skill `market-series-report`/`presentation-edit`/`tabular-analysis`/`video-assembly`）归入 `skills/bundled/`（并与 `agent-runtime/src/roami_agent/skills/` 明确文档边界）；
  2. 收拢分散的 6 处测试/验收脚本：将根 `tests/`（仅 6 文件）与 `scripts/dev/selftest/` 合并统一，明确“单测随模块走、系统级 E2E/自测统一放 `tests/`（按 `e2e/`、`selftest/`、`bench/` 分目录）”。

---

### PR-16：`chore(docs): 治理 24.8MB 文档资产与收尾历史品牌命名`

- **目标**：
  1. **文档体积与目录规范治理**：
     - 统一 `docs/design/` 索引，区分“现行架构文档（`docs/architecture/`）”与“历史设计提案（`docs/design/YYYYMMDD-*`）”；
     - 对不再演进的历史大体积 HTML 原型（如 8,983 行单文件）与旧版截图（5.43 MB），评估采用与 `pr-shots` 类似的归档分支或外部托管策略，控制主干克隆体积；
     - 将 `frontend/prototypes/`（13 文件）明确收口至 `docs/design/` 或通过独立脚本按需构建，不再混在生产前端项目根目录；
     - 合并极度稀疏的单文件根目录：`assets/logo-mobius.svg` 归入 `docs/assets/` 或 `frontend/public/`。
  2. **历史品牌命名收尾**：
     - `frontend/package.json`：`name` 从 `ttmux-web-ui` 改为 `roami-web-ui`；
     - 清理 `.gitignore` 中已退役的历史规则（`/cli/ttmux-cli-go`、`ttmux-web`、`/backend/roam`）；
     - 统一 `plugins/examples/hello-py/roam-plugin.json`、`AGENTS.md:367` 中 `ybz21/Roam` 等残留引用。

---

## 6. 量化验收指标（整改前后对比目标）

每完成一个阶段，可重复运行同一套静态扫描脚本核验进度：

| 架构指标 | 整改前（当前基线） | Phase 1 目标 | Phase 2 目标 | Phase 3 目标 |
| :--- | :---: | :---: | :---: | :---: |
| 前端 Vitest 纳入 CI / `check.sh` | 0 / 282（未接入） | **282 / 282（全量接入）** | 保持全量 | 保持全量 |
| `pkg/` & `plugins/` → `internal/` 越界边 | 2 条 | **0 条（CI 硬拦截）** | 0 条 | 0 条 |
| Go `internal/` → `backend/` 反向依赖边 | 3 条（7 处导入） | 3 条（白名单锁死） | **0 条（CI 硬拦截）** | 0 条（`backend/` 收拢） |
| 生产残留无关示例路由（`/football/*`） | 13 条 / 449 行 | **0 条** | 0 条 | 0 条 |
| 违反 `AGENTS.md` 禁名（`utils/common/shared`） | 3 处代码文件 | **0 处（CI 硬拦截）** | 0 处 | 0 处 |
| Python `storage/` 向上导入处数 | 13 处（12 文件） | 13 处（白名单锁死） | **0 处（CI 硬拦截）** | 0 处 |
| Python 顶层子包双向依赖对 | 15 对 | 15 对 | ≤ 8 对 | ≤ 3 对（RSI 独立） |
| 前端超大零子目录平铺文件夹（>100 文件） | 2 个（157f / 112f） | 2 个 | **0 个** | 0 个 |
| 前端并存 UI 组件框架数 | 2 套（Antd + Radix/TW） | 2 套 | **1 套（统一 Antd）** | 1 套 |
| 跨语言硬穿透 `../backend/api/prompts` | 6 处 | 6 处 | **0 处** | 0 处 |
| Go `internal/` 一级子包数 | 40 个 | 40 个 | ~42 个（含迁入） | **≤ 18 个（按域归组）** |
| 仓库根级评测数据集目录数（`cases/`） | 109 个目录直铺根下 | 109 个 | 109 个 | **0（归入 `eval/cases/`）** |

---

## 7. 执行建议

- **最小启动闭环**：建议直接从 **PR-01 → PR-02 → PR-03 → PR-04 → PR-05** 启动，总投入约 **3 个工作日** 即可补齐最大的质量门禁漏洞、清除线上脏代码、锁死架构退化红线，为后续 Phase 2 的结构拆解打好安全垫。
- **并行拆解**：Phase 2 中 Go 侧（PR-06）、Python 侧（PR-07）、前端侧（PR-09/10/11）与共享 Prompts（PR-08）**互相无代码冲突**，可在不同 worktree 或由多 Agent 并行推进。
