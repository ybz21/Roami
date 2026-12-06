# Swarm 与 OKR 长期运行可靠性评审与整改

> **创建日期**：2026-12-02｜**看板更新**：2026-12-06（合入基线 `97b7649f`）
> **总追踪 Issue**：[#1287](https://github.com/ybz21/Roami/issues/1287)
> **范围**：Swarm 引擎与 Go 宿主层（`agent-runtime/src/roami_agent/`、`internal/cli/swarm/`、`internal/agent/execution/`、`internal/server/agent-runtime.go`）、OKR 全栈后端（`agent-runtime/src/roami_okr/`、`roami_publication/`、`internal/okr/`、`internal/api/projects/`）、前端 Swarm / OKR / 共享 Agent UI（`frontend/src/components/{swarm,projects/okr,agent}/`）及「Agent 框架零 OKR」架构边界。

## 文档索引（3 份核心文档 + 本入口）

- **[综合评审报告（report.md）](./report.md)** — 合并全部多智能体评审、线上实证、隔离复现与 Rebase 后最新源码定位，完整覆盖团队（Swarm）引擎/Go 宿主、OKR 全栈后端、前端交互与代码缺陷，以及「Agent 框架零 OKR」全栈残留审计。
- **[目标架构与双 Codex 交付体系（architecture.md）](./architecture.md)** — 明确 `swarm` = 「团队」中文语义规范、四层「零 OKR」目标系统架构（L0 宿主 / L1 通用 Agent 与团队引擎 / L2 独立 OKR 与适配器 / L3 前端工作台）及 `gpt-6.2-sol` 编码 + `gpt-6.1-sol` 审查的双 Codex 协作流水线。
- **[分阶段工作计划与 Issue 拆分（remediation-plan.md）](./remediation-plan.md)** — 按 **4 个阶段 / 11 个原子 Issue（#1288–#1298）** 编排的可执行工作计划，包含 Mermaid 依赖图、改动文件范围、实施要点与验收标准。

## 评审时的结论

Swarm 把「推进」押在 **LLM 自觉调用工具 + 单进程调度器轮询**上、把「一致性」押在 **冻结 + 事后校验 + 409 打回**上，却缺少 lease 停机恢复、异常监督、超时看门狗、SQLite 索引与留存治理；OKR 存在四源分裂、历史碰撞静默丢写（`memoryVersionApplied`）与 32 MiB 平方级快照撞墙撕裂；前端切标签页会整树卸载 Swarm 并使 OKR 文件页永久失活，且 `/okr` 故障会连带封死独立 Swarm；Agent 框架已完成首轮拆包与门禁，但距严格「**零 OKR**」仍有通用模块归位、Schema 去绑、SPI 收口与前端解耦待完成。

## 实证与隔离复现摘要

- **线上实证（团队「Roami宣传执行」`sw-6302…`，存活约 25 天）**：14 成员全 active 无退休、6 任务 failed、1 卡 `waiting_user` 1.5 天；174 协调批次中 83 个无回执、31 个死批次冻结 33 条回执；单成员累计 57 轮；`context.compact` 失败 46 次、`turn.run` 失败 130 次、`swarm.member.select_model` 最高重试 40 次；`events` 69,296 行、`messages` 24,684 行、`jobs` 3,492 行持续增长；`meta.db` 遗留 14 个旧僵尸团队。
- **隔离复现（已验证）**：① 冻结回执后、写观察凭证前重启 → 原 Main 观察凭证 0、可重投回执 0；② 单个损坏 OKR 指针 → 阻断全节点自动采集（健康项目请求 0）；③ 合成复盘第 4 次撞 32 MiB 上限 → `state/current.json` 停在第 3 份但 JSONL 已写入第 4 份；④ `prepared` 操作遇版本推进后重试持续冲突。

## 整改追踪看板（总追踪 [#1287](https://github.com/ybz21/Roami/issues/1287)）

| 阶段 | 编号 | Issue / 提交 | 优先级 | 主题 | 状态 |
| :---: | :---: | :--- | :---: | :--- | :---: |
| **前置** | **W-00** | 总追踪 [#1287](https://github.com/ybz21/Roami/issues/1287) | P0 | 首轮拆包：`roami-agent` 入口恢复、标准 wheel 剥离 OKR/发布、`--application`、`roami_publication` 拆包、`v38` 表更名、架构门禁（Go、Python、双 wheel 验证） | **已合入 main**（[#1303](https://github.com/ybz21/Roami/pull/1303)） |
| **Phase 1**<br>P0 止血 | **W-01** | [#1288](https://github.com/ybz21/Roami/issues/1288) | **P0** | OKR `team.md` 历史碰撞丢写、32 MiB 快照撕裂与单项目采集阻断 | **已合入 main**（[#1302](https://github.com/ybz21/Roami/pull/1302)） |
| | **W-02** | [#1289](https://github.com/ybz21/Roami/issues/1289) | **P0** | 团队（Swarm）优雅停机标 `failed`、回执冻结丢失、调度器异常死亡与 `resume_work` 死锁 | **已合入 main**（[#1301](https://github.com/ybz21/Roami/pull/1301)） |
| | **W-12** | [#1299](https://github.com/ybz21/Roami/issues/1299) | **P0** | 持久化 Main/成员会话 `SESSION_TARGET_NOT_FOUND` 自动复活、`team.md` 滚动归档与连续失败告警 | **已合入 main**（[#1306](https://github.com/ybz21/Roami/pull/1306)） |
| | **W-03** | [#1290](https://github.com/ybz21/Roami/issues/1290) | **P0** | 本地 Socket 身份伪造、`project_okr_update` 权限旁路与 Markdown 外链信标 | **已合入 main**（[#1308](https://github.com/ybz21/Roami/pull/1308)） |
| | **W-04** | [#1291](https://github.com/ybz21/Roami/issues/1291) | **P0** | 前端切页卸载团队视图、OKR 文件页失活、独立团队被 `/okr` 封死与选模卡死 | **已合入 main**（[#1305](https://github.com/ybz21/Roami/pull/1305)） |
| **Phase 2**<br>P1 稳定 | **W-05** | [#1292](https://github.com/ybz21/Roami/issues/1292) | **P1** | SQLite 8 组高频索引、消 10Hz/1Hz 无效写、破 Claude 64 MiB 断崖与 SSE 扇出风暴 | **已合入 main**（[#1309](https://github.com/ybz21/Roami/pull/1309)） |
| | **W-06** | [#1293](https://github.com/ybz21/Roami/issues/1293) | **P1** | 选模/等待无限重试、Codex `nativeLaunchKey`、blocker 白名单、跨事务分裂写与 compact livelock | **已合入 main**（[#1311](https://github.com/ybz21/Roami/pull/1311)） |
| | **W-07** | [#1294](https://github.com/ybz21/Roami/issues/1294) | **P1** | OKR 归档团队锁死主对话、Go/Python Skill 预算漂移与持锁跨进程重入 | **已合入 main**（[#1307](https://github.com/ybz21/Roami/pull/1307)） |
| **Phase 3**<br>零 OKR | **W-08** | [#1295](https://github.com/ybz21/Roami/issues/1295) | **P1** | 后端 11 个通用框架模块归位、Schema 去项目/渠道绑定、6 窄 SPI 与 CI 红线 | **已合入 main**（[#1312](https://github.com/ybz21/Roami/pull/1312)） |
| | **W-09** | [#1296](https://github.com/ybz21/Roami/issues/1296) | **P1** | 前端团队（Swarm）与共享 Agent UI 彻底清除 OKR 耦合及 CI 门禁 | **已合入 main**（[#1310](https://github.com/ybz21/Roami/pull/1310)） |
| | **W-13** | [#1300](https://github.com/ybz21/Roami/issues/1300) | **P1** | 宣传业务迁至项目 Skill/Connector，宿主审批、交接、采集与复盘完成[单轮隔离验收](./w13-acceptance.md) | **已合入 main**（[#1320](https://github.com/ybz21/Roami/pull/1320)） |
| | **W-13b** | [#1300](https://github.com/ybz21/Roami/issues/1300) | **P1** | [Skill 四层物理归位](../../../skills/README.md)、安装与打包路径同步、CI 红线 | **本次本地提交** |
| **Phase 4**<br>P2 收口 | **W-10** | [#1297](https://github.com/ybz21/Roami/issues/1297) | **P2** | 群聊协议渲染、成员管理/退休恢复、NULL 模型配置、`view-state` 与 `Race.tsx` 治理 | **已合入 main**（[#1313](https://github.com/ybz21/Roami/pull/1313)） |
| | **W-11** | [#1298](https://github.com/ybz21/Roami/issues/1298) | **P2** | 统一轮次/回执/交接状态机、收编 `meta.db` 旧群、旧设计废弃与 Prompt 模板化 | **已合入 main**（[#1314](https://github.com/ybz21/Roami/pull/1314)） |

[#1304](https://github.com/ybz21/Roami/pull/1304) 属于 P2P 设置改动。W-13 的真实平台回执、转写与连续多日定时运行保留在[上线验收记录](./w13-acceptance.md#合并前与线上验收)。

## W-08 后端验收

- `bash scripts/dev/quality/agent-wheel-check.sh` 分别安装标准与产品 wheel，检查包边界并初始化 Schema v41。标准 wheel 回归覆盖独立团队的持续委派、原生 Main、Main 和 Review 模型配置及重启后的连续唤醒。
- `agent-runtime/tests/test_scoped_coordination_upgrade.py` 覆盖从 v22、v36、v37、v38、v39 升级，核对原作用域、不可变版本、独立评审及未知结果回执。旧回执重试沿用原执行标识。
- `scripts/dev/quality/check.sh quick` 运行 Go 和 Python 回归。架构审计拦截核心路径中的业务标识及产品包对框架内部模块和 SQL 的直接访问。

## W-11 三账本与旧团队归档

- 团队轮次以任务尝试及已应用的修订为依据。执行回执绑定原运行和结果摘要，投递绑定原 Main 批次，模型观察绑定已持久化的提示词清单。消息路由决定交接收件人和处理回执，批次事件为丢失的投递索引提供恢复依据。新交接索引只保存引用，结果投递只冻结历史结果正文及其来源。状态机在 SQLite 写事务内重建能核实的记录，沿用原作用域、执行修订和授权检查。通过原工具消息、结果摘要和提示词清单恢复 `task_status` 观察。结果更新前审计事件保留原正文，供旧批次按原摘要恢复。正文无法核实时，批次明确报告证据缺失。
- `meta.db` v15 原地归档旧团队，将原状态保存到 `swarms.legacy_status`，保留原 ID、成员、看板和消息库。旧团队从项目历史入口读取。历史查询合计最多拷贝 64 MiB（数据库及 WAL），同一时刻最多一个临时快照，源文件变化时重新加载。
- 清理休眠会话时同时核对 `meta.db` 和实例登记的 `runtime.db`，应用删除期间持有运行库写锁。隔离复现使用实际运行库迁移和 native 成员实例，验证普通孤立记录可以删除，成员记录和旧团队历史依然可读。定向回归另覆盖回执、轮次及交接索引丢失后的并发重试。
