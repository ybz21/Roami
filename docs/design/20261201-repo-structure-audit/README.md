# 仓库代码结构梳理与分阶段整改

> **创建日期**：2026-12-01｜**最新进展更新**：2026-12-03  
> **范围**：全仓目录布局、Go 服务端/CLI、Python `agent-runtime`、前端 Web/Mobile、插件体系、Skills、质量门禁与文档资产。

## 文档索引

- [仓库代码合理性与目录结构梳理报告（report.md）](./report.md) — 全仓量化盘点、架构亮点、按 P0/P1/P2 分级的结构性问题（附依赖图与实证路径）及目标目录蓝图。
- [分阶段仓库代码结构整改方案（remediation-plan.md）](./remediation-plan.md) — 按 **3 个阶段 / 16 个原子 PR** 拆解的可执行落地手册，包含逐文件/符号级解耦清单、验收命令与阶段量化指标（已持续同步完成状态）。

## 整改落地进展（截至 2026-12-03）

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
| **PR-10** | 模块化拆分 `index.css` 与 `i18n/locales/*.ts` | PR #1262 (`dbda9b99`) | #1258（已关闭）· 隶属 #1243 | `index.css` 拆入 `src/styles/*`，中英文 6,357 词条按域拆分且键值零差异，`i18n-audit.mjs` 升级为 type checker 检测 |
| **PR-14a** | 抽离 `roami_rsi` 独立包并收敛 `roami_okr` 存储耦合 | PR #1263 (`7a55aa5b`) | #1260（已关闭）· 隶属 #1242 | `roami_rsi` 独立成顶层包，`server/http.py` 反向导入归零，`roami_okr` 16 文件统一经 `okr_facade` 门面访问 |
| **PR-12** | 按领域归组 Go `internal/` 前缀平铺包 | PR #1265 (`ecaad4aa`) | #1259（已关闭）· 隶属 #1241 | 4 组 21 个包迁入 `internal/{agent,session,memguard,terminal}/*`（一级目录 42 → 21），`GO_NAME_BASELINE` 清零；已部署至 `192.168.120.188`（`local-ecaad4aa`） |
| **PR-13a** | 按领域归组 `backend/` 剩余 15 个包并收拢至 `internal/` | PR #1268 (`f3dc4af0`) | #1267（已关闭）· 隶属 #1241 | 原 `backend/` 15 个包全部迁入 `internal/{server,terminal/pty,remote,cluster,api,okr,search}`，`backend/` 跟踪源码清零，Go 代码统一为 `cmd/`→`internal/`→`pkg/`←`plugins/` 四层 |

### 当前推进中（第四批 · Codex 开发 + Claude 评审）

1. **#1270（隶属 #1243 · PR-11，P1）**：收敛仅 3–4 处使用的 Radix/Tailwind 双 UI 栈（删除 `components/ui/` 与 10 个冗余依赖）并优化 Vite 构建分包与内存（合入后 #1243 收官）。
2. **#1271（隶属 #1241 · PR-13b-1，P1）**：下沉 `cmd/roami/` 业务子命令（`agent-*`、`native-session-*`、`adb`/`model`/`project-okr`/`speech`）至 `internal/cli/*`，瘦身主入口。
3. **#1272（隶属 #1241 · PR-13b-2，P1）**：按业务路由域拆解 `internal/api/`（144 Go 文件）为持有窄接口的领域子包。

### 后续规划（第五批终章收尾）

- **#1241 · PR-13b-3**：拆解 `internal/agent/execution/`（按 Provider 抽子包）及嵌入式 JS 治理。
- **#1242 · PR-14b**：根 `cases/`（109 目录）与评测脚本迁入 `eval/`，并移除 PR-14a 兼容重导出垫片（合入后 #1242 收官）。
- **#1244 · PR-15 / PR-16**：清理 `scripts/install/lib/common.sh`（清零 `NAME_BASELINE`）、厘清 `skills/` 分类、收拢 6 处分散测试脚本、`docs/` 历史原型瘦身与历史品牌名（`ttmux`/`roam`）清理（合入后 #1244 收官）。
