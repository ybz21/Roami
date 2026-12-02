# 仓库代码结构梳理与分阶段整改

> **日期**：2026-12-01｜**范围**：全仓目录布局、Go 服务端/CLI、Python `agent-runtime`、前端 Web/Mobile、插件体系、Skills、质量门禁与文档资产。

## 文档索引

- [仓库代码合理性与目录结构梳理报告（report.md）](./report.md) — 全仓量化盘点、架构亮点、按 P0/P1/P2 分级的结构性问题（附依赖图与实证路径）及目标目录蓝图。
- [分阶段仓库代码结构整改方案（remediation-plan.md）](./remediation-plan.md) — 按 **3 个阶段 / 16 个原子 PR** 拆解的可执行落地手册，包含逐文件/符号级解耦清单、验收命令与阶段量化指标。

## 核心摘要

1. **Phase 1（止血立规，PR-01 ~ PR-05）**：补齐 282 个前端 Vitest 测试至 `check.sh`/CI、清除线上残留 `/football/*` 示例路由、修复 `pkg/plugin/sdk` 与 `plugins/hostmonitor` 对 `internal/` 的越界依赖、消除 `workspace-state.ts` 同名冲突与违规泛化命名、落地 Go/Python 架构边界守卫脚本。
2. **Phase 2（边界收口，PR-06 ~ PR-11）**：切断 Go `internal -> backend` 反向依赖、清零 Python `roami_agent/storage/` 的 13 处向上导入、抽离跨语言共享 `prompts/`、按子域拆分前端 `components/agent/`（157 文件）与 `components/capabilities/`（112 文件）、模块化拆分 `index.css`/`i18n` 并收敛 Radix/Tailwind 双 UI 栈。
3. **Phase 3（深度演进，PR-12 ~ PR-16）**：Go `internal/` 40 个一级子包按域归组并逐步收拢 `backend/*`、拆分四大 Go 上帝包、Python RSI（`improvement/`）独立成包与 `cases/` 迁入 `eval/cases/`、厘清 `skills/` 分类与 `docs/` 资产瘦身。
