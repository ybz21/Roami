# 仓库代码结构梳理与分阶段整改

> **创建日期**：2026-12-01｜**最新进展更新**：2026-12-02  
> **范围**：全仓目录布局、Go 服务端/CLI、Python `agent-runtime`、前端 Web/Mobile、插件体系、Skills、质量门禁与文档资产。

## 文档索引

- [仓库代码合理性与目录结构梳理报告（report.md）](./report.md) — 全仓量化盘点、架构亮点、按 P0/P1/P2 分级的结构性问题（附依赖图与实证路径）及目标目录蓝图。
- [分阶段仓库代码结构整改方案（remediation-plan.md）](./remediation-plan.md) — 按 **3 个阶段 / 16 个原子 PR** 拆解的可执行落地手册，包含逐文件/符号级解耦清单、验收命令与阶段量化指标（已持续同步完成状态）。

## 整改落地进展（截至 2026-12-02）

### 已完成并合入 `main`

| 编号 | 对应事项 | PR / 提交 | 关联 Issue | 实际落地结果 |
| :---: | :--- | :---: | :---: | :--- |
| **文档** | 梳理报告与整改方案归档 | PR #1234 (`1bf52e7a`) | — | 已入库并登记至 `docs/design/README.md` |
| **PR-01 + PR-05** | 接入 282 个前端 Vitest 门禁 + Go/Python 架构边界守卫 | PR #1246 (`3abcff4b`) | #1240（已关闭） | `check.sh` `full`/`release` 与 CI 已跑全量 Vitest（282 文件 / 2,096 用例）；新增 `arch-boundary-audit.py` + 4 组守卫自测 |
| **PR-02 + PR-03** | 移除 `/football/*` 残留路由 + 修复 `pkg`/`plugins` 依赖 `internal` | PR #1247 (`ee61ac86`) | #1241（Phase 1 完成） | 13 条 `/football/*` 路由清零；`internal/plugin/rpc` 迁至 `pkg/plugin/rpc`、`plugins/hostmonitor` 解耦 `procctl`，已部署至本机 `roami.service`（`local-ee61ac86`） |
| **PR-07** | 清零 Python `roami_agent/storage/` 12 文件 13 处向上导入 | PR #1249 (`7a51229c`) | #1242（P0 完成） | `storage/` 对非 `storage`/`protocol` 导入归零，`protocol/` 保持 0 出向依赖，5,374 项 pytest 全绿 |
| **收尾强化** | 清零已修复基线 + 清理 3 个泛化命名 + 修订过期文档引用 | 本分支 (`chore/baseline-zero-and-docs-progress`) | #1244 | `GO_PUBLIC_BASELINE`、`STORAGE_BASELINE` 全部清零（`NAME_BASELINE` 仅余 `scripts/install/lib/common.sh`）升级为 0 容忍硬拦截；重命名 `file-utils.ts`→`file-format.ts`、`shared_cron_runner.py`→`minute_cron_runner.py`（`scripts/install/lib/common.sh` 留归 #1244 统一清理）；更新 `AGENTS.md:19` |

### 下一批待推进（Phase 2 核心）

1. **#1250（隶属 #1241 · PR-06，P0）**：切断 Go 仅剩的 3 条 `internal -> backend` 反向依赖（迁出 `backend/project`、`backend/worktree`，解除 `internal/metadb -> backend/ttmux`）并清零 `GO_INTERNAL_BASELINE`。
2. **#1251（隶属 #1242 · PR-08，P0）**：将 6 个跨语言核心 Prompt 从 `backend/api/prompts/` 抽离至独立共享 `prompts/` 目录。
3. **#1252（隶属 #1243 · PR-04 前端 + PR-09，P1）**：重命名 `frontend/src/app/workspace-state.ts` 消除同名冲突，按子域拆分 `components/agent/`（157 文件 → 6 子域）与 `components/capabilities/`（112 文件 → 5 子域）。

### 后续规划（Phase 2 后半段 & Phase 3）

- **#1243 · PR-10 / PR-11**：拆分 `index.css`（3,494 行）与 `i18n/locales/*.ts`（6,470 行）；收敛仅 3–4 处使用的 Radix/Tailwind 双 UI 栈并优化 Vite 构建内存。
- **#1241 · PR-12 / PR-13**：Go `internal/` 前缀包层级归组、拆分四大上帝包并逐步收拢 `backend/*`。
- **#1242 · PR-14**：Python RSI（`improvement/`）独立成包、根 `cases/` 迁入 `eval/cases/`。
- **#1244 · PR-15 / PR-16**：厘清 `skills/` 分类、收拢 6 处分散测试脚本、`docs/` 历史原型瘦身与历史品牌名（`ttmux`/`roam`）清理。
