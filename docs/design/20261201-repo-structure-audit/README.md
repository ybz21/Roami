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
| **PR-07** | 清零 Python `roami_agent/storage/` 12 文件 13 处向上导入 | PR #1249 (`7a51229c`) | 隶属 #1242 | `storage/` 对非 `storage`/`protocol` 导入归零，`protocol/` 保持 0 出向依赖，5,374 项 pytest 全绿 |
| **收尾强化** | 清零已修复基线 + 清理禁名文件 + 修订过期文档引用 | PR #1254 (`7a60dd50`) | #1244 | 清零 `GO_PUBLIC_BASELINE`、`STORAGE_BASELINE`，剩余一项安装日志文件命名留待 PR-15；重命名 `file-utils.ts`→`file-format.ts`、`shared_cron_runner.py`→`minute_cron_runner.py`；更新 `AGENTS.md:19` |
| **PR-06** | 切断 Go `internal -> backend` 反向依赖 | PR #1256 (`e6c2db0d`) | #1250（已关闭）· 隶属 #1241 | `backend/{project,worktree,ttmux}` 迁入 `internal/`，`GO_INTERNAL_BASELINE` 清零升级为 0 容忍硬拦截 |
| **PR-08** | 抽离 6 个跨语言核心执行 Prompt | PR #1257 (`17d221eb`) | #1251（已关闭）· 隶属 #1242 | 6 个规范 Prompt 迁至顶层 `prompts/`（含 `prompts/embed.go`），Go / Python / Docker 跨目录硬穿透清零 |
| **PR-04 前端 + PR-09** | 重命名 `workspace-state` 并拆分前端超大扁平目录 | PR #1255 (`26c4c113`) | #1252（已关闭）· 隶属 #1243 | `app/workspace-state.ts`→`workspace-tabs-state.ts`；`components/agent/`（157f → 6 子域）与 `components/capabilities/`（112f → 5 子域）拆分完成，产物字节级一致；已部署至 `192.168.120.188`（`local-26c4c113`） |
| **PR-10** | 模块化拆分 `index.css` 与 `i18n/locales/*.ts` | PR #1262 (`dbda9b99`) | #1258（已关闭）· 隶属 #1243 | `index.css` 拆入 `src/styles/*`，中英文 6,357 词条按域拆分且键值零差异，`i18n-audit.mjs` 升级为 type checker 检测 |
| **PR-14a** | 抽离 `roami_rsi` 独立包并收敛 `roami_okr` 存储耦合 | PR #1263 (`7a55aa5b`) | #1260（已关闭）· 隶属 #1242 | `roami_rsi` 独立成顶层包，`server/http.py` 反向导入归零，`roami_okr` 16 文件统一经 `okr_facade` 门面访问 |
| **PR-12** | 按领域归组 Go `internal/` 前缀平铺包 | PR #1265 (`ecaad4aa`) | #1259（已关闭）· 隶属 #1241 | 4 组 21 个包迁入 `internal/{agent,session,memguard,terminal}/*`（一级目录 42 → 21），`GO_NAME_BASELINE` 清零；已部署至 `192.168.120.188`（`local-ecaad4aa`） |
| **PR-13a** | 按领域归组 `backend/` 剩余 15 个包并收拢至 `internal/` | PR #1268 (`f3dc4af0`) | #1267（已关闭）· 隶属 #1241 | 原 `backend/` 15 个包全部迁入 `internal/{server,terminal/pty,remote,cluster,api,okr,search}`，`backend/` 跟踪源码清零，Go 代码统一为 `cmd/`→`internal/`→`pkg/`←`plugins/` 四层 |
| **PR-11** | 收敛前端 UI 技术栈与优化构建 | [PR #1275](https://github.com/ybz21/Roami/pull/1275) (`58e03985`) | #1270、父 Issue #1243（均已关闭） | 移除 Radix/Tailwind 双栈与冗余依赖，调整 Vite 分包与构建内存 |
| **PR-13b-1** | 下沉 CLI 业务子命令 | [PR #1274](https://github.com/ybz21/Roami/pull/1274) (`665c877d`) | #1271（已关闭）· 隶属 #1241 | 业务子命令迁入 `internal/cli/`，`cmd/roami/` 保留命令入口与服务启动 |
| **PR-13b-2** | 按业务路由域拆分 `internal/api/` | [PR #1276](https://github.com/ybz21/Roami/pull/1276) (`275a1391`) | #1272（已关闭）· 隶属 #1241 | 领域子包持有各自的窄依赖，入口负责路由装配 |
| **PR-16a** | 清理历史品牌命名、明确前端原型边界与规范文档索引 | [PR #1281](https://github.com/ybz21/Roami/pull/1281) (`091ad843`) | #1280（已关闭）· 隶属 #1244 | 规范前端包名与 PR 截图仓库链接，补齐文档索引和独立原型构建说明 |
| **PR-13b-3** | 按 Provider 拆分 `internal/agent/execution/` | [PR #1282](https://github.com/ybz21/Roami/pull/1282) (`d0ec6068`) | #1279、父 Issue #1241（均已关闭） | Provider 实现分别归入 Claude、Codex、Antigravity、OpenCode、Pi 子包 |

### 收官事项

- **PR-14b 已取消（保留根级 `cases/`）**。PR-07、PR-08 和 PR-14a 已完成 Python 核心架构整改，父 Issue #1242 已关闭。[#1284](https://github.com/ybz21/Roami/issues/1284) · [#1242](https://github.com/ybz21/Roami/issues/1242)
- **PR-15 + PR-16b** 记录 [Skills 分类](../../../skills/README.md)和[测试入口](../../../tests/README.md)，将标志源文件归入 [docs/assets](../../assets/logo-mobius.svg)，清理退役忽略规则。安装日志脚本改名后，`GO_PUBLIC_BASELINE`、`GO_INTERNAL_BASELINE`、`STORAGE_BASELINE`、`GO_NAME_BASELINE`、`NAME_BASELINE` 五项均无豁免，合入后完成 #1244。[#1285](https://github.com/ybz21/Roami/issues/1285)
