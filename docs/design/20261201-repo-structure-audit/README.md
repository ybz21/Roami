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
| **收尾强化** | 清零已修复基线 + 清理禁名文件 + 修订过期文档引用 | PR #1254 (`7a60dd50`) | #1244 | `GO_PUBLIC_BASELINE`、`STORAGE_BASELINE` 全部清零升级为 0 容忍硬拦截（`NAME_BASELINE` 仅余 `scripts/install/lib/common.sh`）；重命名 `file-utils.ts`→`file-format.ts`、`shared_cron_runner.py`→`minute_cron_runner.py`；更新 `AGENTS.md:19` |
| **PR-06** | 切断 Go `internal -> backend` 反向依赖 | PR #1256 (`e6c2db0d`) | #1250（已关闭）· 隶属 #1241 | `backend/{project,worktree,ttmux}` 迁入 `internal/`，`GO_INTERNAL_BASELINE` 清零升级为 0 容忍硬拦截 |
| **PR-08** | 抽离 6 个跨语言核心执行 Prompt | PR #1257 (`17d221eb`) | #1251（已关闭）· 隶属 #1242 | 6 个规范 Prompt 迁至顶层 `prompts/`（含 `prompts/embed.go`），Go / Python / Docker 跨目录硬穿透清零 |
| **PR-04 前端 + PR-09** | 重命名 `workspace-state` 并拆分前端超大扁平目录 | PR #1255 (`26c4c113`) | #1252（已关闭）· 隶属 #1243 | `app/workspace-state.ts`→`workspace-tabs-state.ts`；`components/agent/`（157f → 6 子域）与 `components/capabilities/`（112f → 5 子域）拆分完成，产物字节级一致；已部署至 `192.168.120.188`（`local-26c4c113`） |

### 当前推进中（第三批 · Codex 开发 + Claude 评审）

1. **#1258（隶属 #1243 · PR-10，P1）**：模块化拆分 `frontend/src/index.css`（3.5k 行）至 `src/styles/` 并按域拆分 `i18n/locales/{zh-CN,en-US}.ts`（各 ~6.5k 行）。
2. **#1259（隶属 #1241 · PR-12，P1）**：按领域归组 `internal/` 4 组前缀平铺包（`agent/*`、`session/*`、`memguard/*`、`terminal/*`），清零 `GO_NAME_BASELINE`。
3. **#1260（隶属 #1242 · PR-14a，P1）**：将 `roami_agent/improvement/` 抽离为独立 `roami_rsi` 包、消除 `server/http.py` 双向依赖，并收敛 `roami_okr` 对 `roami_agent.storage` 内部的 46 处直连。

### 后续规划（第四批收尾）

- **#1243 · PR-11**：收敛仅 3–4 处使用的 Radix/Tailwind 双 UI 栈并优化 Vite 构建内存与分包（待 #1258 合入后衔接）。
- **#1241 · PR-13**：拆分 Go 四大上帝包（`backend/api`、`internal/agent/execution`、`cmd/roami`）并逐步收拢 `backend/*`（待 #1259 合入后衔接）。
- **#1242 · PR-14b**：根 `cases/`（109 目录）与评测脚本迁入 `eval/`，并移除 PR-14a 兼容重导出垫片（待 #1260 合入后衔接）。
- **#1244 · PR-15 / PR-16**：清理 `scripts/install/lib/common.sh`（清零 `NAME_BASELINE`）、厘清 `skills/` 分类、收拢 6 处分散测试脚本、`docs/` 历史原型瘦身与历史品牌名（`ttmux`/`roam`）清理。
