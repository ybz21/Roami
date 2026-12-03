# Swarm 与 OKR 全链路综合评审报告

> **创建日期**：2026-12-02｜**整合与基线同步**：2026-12-03（原始评审基线 `80d90bd5`，首轮边界整改已 rebase 至 `origin/main` `c6d0092f`）
> **配套文档**：[目录入口与追踪看板](./README.md)｜[分阶段工作计划与 Issue 拆分](./remediation-plan.md)
> **评审范围**：
> - **Swarm 引擎与 Go 宿主**：`agent-runtime/src/roami_agent/`、`internal/cli/swarm/`、`internal/agent/execution/`、`internal/session/backend/`、`internal/server/agent-runtime.go`、`prompts/`、`skills/`
> - **OKR 全栈后端**：`agent-runtime/src/roami_okr/`、`agent-runtime/src/roami_publication/`、`internal/okr/`、`internal/api/projects/project_okr*.go`、`internal/server/project-okr.go`
> - **前端与交互**：`frontend/src/components/{swarm,projects/okr,agent}/`、`frontend/src/app/`、`frontend/src/api.ts`
> - **架构红线**：**Agent 框架里不要有任何关于 OKR 的**（含直连依赖、伪装业务、构建入口、数据库约束与前端共享层）

---

## 0. 执行摘要、多源核验修正与架构前提

### 0.1 四句话总结论

1. **Swarm 长跑撑不住的本质**：把「推进」押在 **LLM 自觉调用工具 + 单进程调度器轮询**上，把「一致性」押在 **冻结 + 事后校验 + 409 打回**上，却缺少超时、看门狗、对账、索引和留存治理；更致命的是 **优雅停机（`SIGTERM`）把运行中 job 标为 `failed` 击穿启动恢复**、**调度器遇未白名单异常静默死亡**、**回执冻结后 Main 中断无重投路径**、**`resume_work` 部分失败永久变砖**、**本地 Unix Socket 缺调用者鉴权**，以及 **Claude 长会话 64 MiB transcript 静默断崖**。
2. **OKR 子系统的核心风险**：状态分裂在项目文件系统、`project-okr.db`、旧 `meta.db/swarm.db`、Python `runtime.db` 四个无原子性存储间；存在两个 Critical 级数据缺陷——**`memoryVersionApplied` 历史文件碰撞导致回退/重复编辑返回 200 但静默丢写**，以及 **`confirmedSnapshot` 内嵌全量历史 `Workspace` 平方级膨胀撞 32 MiB 硬墙（且先写 JSONL 后校验上限导致视图撕裂）**；另有单项目损坏拖垮全节点采集、持排他文件锁跨进程重入、`project_okr_update` 权限旁路。
3. **前端与交互的断层**：「后端协议完整，前端几乎全丢」+「切一次浏览器标签页就能破坏状态」——成员增删零 UI 入口、退休成员从 UI 蒸发、NULL 模型成员配置死锁、群聊丢弃 `kind/replyTo/revision` 与作者视觉身份；代码层面 `useSwarmSnapshot` 切页清空 `data=null` 整树卸载 `ManagedSwarm`、`OkrProjectFiles` 切页后 `visible` 永久卡 `false`、`/okr` 故障会连带封死所有独立 `#/swarm/<id>` 路由。
4. **「Agent 框架零 OKR」当前进度**：首轮边界整改已在 W-00 落地（`roami-agent` 默认入口恢复 `roami_agent.app:main`、标准 wheel 不含 `roami_okr`/`roami_publication`/`okr-development`、Go 通过 `--application` 显式装配、`roami_publication` 拆包、`v38` 表改名、架构门禁拦截框架导入产品包），但**尚未清零**——`roami_okr/` 里仍有 11 个通用框架模块待归位，存储访问虽经 `#1263` 收敛至 `okr_facade`（16 条导入）但仍共享运行库表与原生 SQL，DB 层仍留 `0027` 社媒渠道枚举与 `0025`/`0031` 项目作用域硬限，`roami_agent`/Go CLI/Proxy/前端共享组件仍有明确残留。

### 0.2 多轮评审口径核验与修正（以此为准）

| 议题 | 早期评审描述 | 交叉复核后的最终结论 |
| --- | --- | --- |
| 协调类 job 崩溃搁浅 | 初版称 `swarm.coordinate`/`inbox.wakeup`/`goal.start`/`goal.daily` 崩溃会搁浅在 `state='running'` | **已修正**：这 5 个控制 job 在单次 SQLite 写事务内运行 `advance()`（`scheduler.py:194-218`），**从未持久化 `state='running'`**，强杀只会回滚。真正的丢失路径是：① **冻结回执后、Main 写入 `swarm_result_observations` 前中断**（S-C2）；② **优雅停机 `SIGTERM` 把运行中 job 标为 `failed`** 击穿全部 `recover()`（S-C1）；③ 调度器未捕获 `sqlite3.Error` 静默死亡（S-C3）。 |
| 存储「全库无清理」 | 初版称全库无 `DELETE` | **已收窄**：`ArtifactStore`（`artifact_retention.py`）已有保留期 GC；真正缺留存/归档的是 `events`/`messages`/`jobs`/`swarm_posts`/`swarm_inbox`/`swarm_commands`/`swarm_member_rounds`/`task_attempts`/`turns`、OKR `state/confirmed-revisions/*.json` 及内存 `SwarmPlans.locks`。 |
| Rebase `c6d0092f` 后的目录与边界变化 | 初版引用旧 `backend/`、`cmd/roami/` 及 46 处 `roami_okr -> storage` 直连 | **已更新至最新实盘**：`#1263` 拆出 `roami_rsi` 并将 OKR 存储导入收敛为 16 条 `okr_facade` 导入；`#1265/#1268/#1274/#1276/#1282` 将 `backend/` 与 `cmd/roami/` 业务下沉至 `internal/{api/projects,cli/agent,okr,server,agent/execution/claude}`；`#1286` 清零禁名守卫基线。`#1302`、`#1301` 分别合入 OKR 数据安全与 Swarm 恢复整改。本次 W-00 在 Swarm v37 迁移之后应用 v38 项目绑定迁移。 |

### 0.3 三代架构演进、实证数据与隔离复现

| 代 | 指挥者 | 状态存储 | 成员形态 | 推进机制 | 文档 |
| --- | --- | --- | --- | --- | --- |
| 一代 | 独立 `cc-<群>` Claude 会话 | 每群 `swarm.db` | tmux pane | master 轮询巡检 | `docs/design/swarm/蜂群编排设计.md` |
| 二代 | master 收敛为成员 | Go `meta.db` | tmux pane | 监听循环 + 游标 | `docs/design/swarm/蜂群广场*.md` 等 5 篇 |
| **三代（现行）** | **绑定发起蜂群的 Roami Main 对话** | **Python `runtime.db`** | **native `roami-term` 会话（tmux 已弃用）** | **事件驱动 job 队列** | `docs/design/20261103-swarm-main-three/` |

- **关键架构事实**：第二代「master 常驻 10–30s 巡检循环」被显式删除（`20261103-swarm-main-three/technical-design.md:59-61`）；新会话强制 native `roami-term`（`internal/session/backend/types.go:27-28`、`internal/agent/execution/session-lifecycle.go:102-106`），`pane_dead` 只属旧 group 路径；Go CLI `roami swarm *` 是瘦 HTTP 客户端（30s 超时、无重试），Go 后端仅做代理与台账，全部 Swarm 业务在 Python `agent-runtime`（约 52 个 `swarm_*` 文件、8,800+ 行）。
- **历史线上实证**（活跃蜂群「Roami宣传执行」`sw-6302…`，存活约 25 天，`~/.roami/database/agents/runtime.db` + `meta.db`）：
  - 14 成员全部 active、无一退休（含 `x-content`/`x-content-r2` 重复成员）；6 任务 `failed`、1 卡 `waiting_user` 1.5 天；单成员累计 57 轮对话（`bili-video-r2` 57 轮 / `x-content-r2` 53 轮 / `data-watch` 50 轮）。
  - **174 个协调批次中 83 个无回执**（turn 状态：61 completed / 17 failed / 5 interrupted）；另有 **31 个批次冻结了 33 条回执但 turn 已死**。
  - 全库失败 job：`turn.run` 130 次、`memory.extract` 95 次、`context.compact` 46 次、`swarm.member.select_model` 9 次（最高重试 40 次）。
  - 表行数单调增长：`events` 69,296、`messages` 24,684、`jobs` 3,492（done/failed 全留）、`swarm_commands` 724、`swarm_posts` 652、`swarm_member_rounds` 209、`swarm_inbox` 183。
  - `meta.db` 遗留 14 个旧版僵尸群（`--help` 自 2026-08-11 起恒 `running`）。
- **隔离复现验证**（全部已用隔离测试稳定复现）：
  1. 批次认领冻结回执后重启 → 原 Main 轮次 `interrupted`、观察凭证为 0、可重投回执为 0；
  2. 排序靠前的 OKR 工作区指针改为无效 JSON → 全局自动采集报错，健康项目发起取数请求 0 次；
  3. 合成复盘第 4 次撞 32 MiB 上限 → `state/current.json` 停在第 3 份，但 `data/*.jsonl` 已写入第 4 份；
  4. 写入 `prepared` 复盘后提交一条无关观测推进版本 → 用最新版本和同一操作键重试持续冲突。

---

## 1. Swarm 引擎与 Go 宿主层评审

### 1.1 致命缺陷（Critical）

| ID | 问题 | 关键位置 | 根因与影响 |
| --- | --- | --- | --- |
| **S-C1** | **优雅停机将运行中 job 永久标 `failed`，击穿启动恢复** | `app.py:702-705`、`scheduler.py:250-257`、`runner.py:949-982`、`transcript.py:515-542`、`maintenance.py:44-50`、`memory/jobs.py:47-54` | `Runtime.close()` 取消 `self.active` 触发 `CancelledError` → `UPDATE jobs SET state='failed' WHERE id=? AND state='running'`；下次启动所有 `recover()` 只捞 `state='running'`（且 `memory.extract` `dedupe_key` 阻止重入、`dispatch.recover` 将未提交 attempt 判为 `unknown`）。**`SIGTERM` 正常重启比 `SIGKILL` 更具破坏性**，表中已有的 `jobs.lease_owner/lease_until_ms/lease_epoch` 完全闲置。 |
| **S-C2** | **冻结回执后、Main 写入观察凭证前中断，回执永久跳过** | `swarm_coordination_results.py:57-84`、`swarm_completion_bridge.py:164-178`、`transcript.py:515-537` | 协调事务冻结回执进 `swarm_coordination_results` 后，若 Main turn 在写入 `swarm_result_observations` 前重启/中断（标 `interrupted`、`turn.run` 标 `failed`），`pending()` 无条件排除已冻结行、完成桥直接 `finish(observed=False)`。隔离测试证实重投为 0，对应线上 31 死批次 / 33 条丢失回执。 |
| **S-C3** | **调度器与后台监控协程遇未白名单异常静默永久死亡** | `scheduler.py:46-60`、`app.py:520-539, 556-655` | `Scheduler.run()` 与全部 `_monitor_*` 仅捕获 `(DomainError, OSError[, TimeoutError])`。一次 `sqlite3.OperationalError: database is locked`（`busy_timeout=1000ms`）或 `JSONDecodeError` 即可杀停协程；无重启或 crash-fast 监督，HTTP 仍报健康但全节点冻结。 |
| **S-C4** | **`resume_work` 部分失败导致 `swarm.work.pause` 永久死锁** | `swarm_work_control.py:35-150`、`swarm_work_pause.py:46-71`、`swarm_plans.py:692-695` | `prepare()` 提前落库 `commandKey` 回执并返 `revision+1`，随后事务外逐个 steer 目标；第 2+ 目标失败时 `pause` job 仍 `queued` 但目标 1 已改 revision/开跑。后续任何重试均被 `assert_stopped()` 409 拒绝，且 `active_pause` 永不清空，阻塞 `pause`/`resume`/`stop`/`archive`——蜂群彻底变砖。 |
| **S-C5** | **`roami agent execution launch` 无超时 + Go 阻塞 `flock`** | `roami_cli.py:132-139, 533`、`tools/process.py:103-112`、`internal/agent/execution/execution.go`、`session-lifecycle.go:457-585` | `launch` 配置 `timeout=None`，Go 侧阻塞 `filelock.Lock` 无超时；且 `poll()` 跳过存在活跃 `task.run` 的任务，**连 `deadlineMs` 都不触发**。一次卡死永久占满 worker 槽与目录锁。 |
| **S-C6** | **本地 Unix Socket 缺调用者凭证，成员可伪造 `human`/Main/同行** | `swarm_routes.py:13, 168-306`、`swarm_message_binding.py:9-57`、`internal/cli/swarm/runtime-client.go:64`、`mutations.go:116-119` | 所有成员同 OS 用户直连 `0600` socket；CLI 固定发 `X-Roami-Owner: local`，仅靠客户端环境变量（`env -u` 绕过）防误用；`/member-posts` 直接信任请求体 `{taskId, runId, taskRevision}`。被 prompt 注入的成员可伪造人类指令、伪造同行 `yieldToMain=true` 强杀同行任务、或直接调用 `/control` 停止/归档蜂群。 |
| **S-C7** | **推进全靠 LLM 自觉，中间态无超时/看门狗/对账** | `runner.py:586-594`、`swarm_repository.py:108`、`swarm_goal_continuation.py:86`、`swarm_goal_continuity.py:179`、`roami_cli.py:206-210` | 完成判定是 LLM×LLM×LLM 链：Main 不调 `swarm_verify` 则 `waiting_user` 永久阻塞下游；不调 `swarm_goal_wait` 则次日无唤醒；成员观测不设 `deadlineMs` 即无超时，钩子链断后 `busy/unknown` 永不告警不重派。 |

### 1.2 高危缺陷（High）

- **[S-H1] 单线程 SQLite + `synchronous=FULL` + 高频无效写 + 8 组关键索引缺失**（`database.py:32,83,100,125-159`、`0001_initial.sql`、`scheduler.py:46-110`、`memory/jobs.py:56-100`、`roami_cli.py:448,553`）：
  - 读写共用 `max_workers=1`、`synchronous=FULL`、`pending>=256 -> 503 WRITER_BUSY`；
  - 空闲也持续 fsync：`MemoryJobs.scan()` 每 100ms 一次 `write=True` 写事务（10Hz）；`CodingExecutor.poll()` 每秒对每个活跃成员无条件 `UPDATE task_attempts`（N fsync/s）+ 每秒每成员 spawn Go 子进程；`app.py:651` 每秒无条件 `wakeup.set()`；
  - 缺失索引：`events(task_id)`、`events(turn_id)`、`events(kind)`、`jobs(kind, aggregate_id)`、`turns(conversation_id)`、`tasks(state)`、`tasks(parent_task_id)`、`tool_calls(turn_id)`、`swarm_coordination_batches(delegation_id)`——全表扫随历史线性恶化。
- **[S-H2] SSE 多端扇出风暴 + 每次写工具鉴权算全量快照 + 8MB 硬上限**（`swarm_routes.py:308-344`、`swarm_catalog.py:11-15,52-63`、`swarm_repository.py:122-146`、`runtime-client.go:17,101`）：
  - 每次 Main 对话任意事件唤醒所有 SSE 客户端，各自独立重算全量 `snapshot()`（N+1 DFS、全表扫、`native_content` 解密、子进程读 roster/memory）；每次 Main 写工具调用的 `main()` 鉴权也算完整 `snapshot(include_memory=True)`；快照超 8MB 直接 `SWARM_RESPONSE_TOO_LARGE` 使 `status`/`follow` 彻底失效。
- **[S-H3] Claude 长会话 Transcript 64 MiB 静默断崖**（`internal/agent/execution/claude/report.go:186` 及 9 个调用方）：
  - `info.Size() > 64<<20` 直接静默返回 `"", nil`，长寿成员（线上 57 轮）越线后全部 10 条观测、报错、压缩检测、补交与恢复路径静默失效。
- **[S-H4] 上下文衰减 livelock + 截断遗忘 + 准入 409**（`context/maintenance.py:182,208,280-283`、`prompt_builder.py:623`、`context_admission.py:11-58`、`swarm_plans.py:941`）：
  - 摘要期间源消息变更即 `WORKING_BRIEF_SOURCE_CHANGED` 409 作废重试（越忙越压不成，线上失败 46 次）；团队记忆超 8000 字符截断、reference 只留 8 条，无「按需重载早期证据」机制，且 Main 既当运动员又当裁判。
- **[S-H5] 三账本无统一状态机，靠补丁与 409 维持一致**（`swarm_member_rounds` / `task_result_receipts + swarm_coordination_results + swarm_result_observations` / `swarm_inbox + swarm_coordination_inputs`）：
  - 同一事实多处双写，仓库堆积 40+ `*_CONFLICT` 409 错误码与 19+ 补丁模块；漂移导致停摆而非自愈。
- **[S-H6] `swarm_inbox_recovery` 漏掉 `turns.state='interrupted'`**（`swarm_inbox_recovery.py:27`）：
  - 仅过滤 `('completed','failed','cancelled')`，导致重启/暂停/打断批次中冻结的成员提问永远无法恢复回复。
- **[S-H7] `swarm_member_model_selection` 无限 60s 重试 + `attempts==0` 逻辑错误锁死成员**（`swarm_member_model_selection.py:166-230`）：
  - 无重试上限，且第 195 行仅在 `attempts == 0` 时允许 `before_input` 永久错误拒单；第 0 次超时后哪怕成员已退休/绑定变更仍无限 60s 重试（线上见 40 次重试），永久阻塞 steer、退休与关会话。
- **[S-H8] `tasks.state='verifying'` 零恢复路径**（`runner.py:465-596, 928-1000`）：
  - `verify()` 异常后 job 变 `failed`，`tasks.state` 永久卡死在 `verifying`。
- **[S-H9] `swarm_model_wait` 无限 15 分钟阻塞 Main + `swarm_goal_checkpoint` blocker 白名单过窄 + 4 处非原子分裂写**（`swarm_model_wait.py:52-76`、`swarm_goal_checkpoint.py:238-245`、`swarm_verification.py:189-223`、`swarm_plans.py:171-205, 878-960, 1148-1186`）：
  - 15 分钟死循环长期占用 Main；`failed_member_attempt` 只认 2 个模型错误码导致成员真实业务失败时 Main 既记不了 blocker 又结束不了回复；`verify()`/`create()`/`advance()`/`send()` 跨事务分裂写引发丢验收审计、孤儿群、`TypeError` 崩 `advance` 与幽灵消息。

### 1.3 中低危缺陷（Medium / Low）

- **[S-M1] control 单车道（capacity=1）+ 1Hz 无退避忙等 + `LIMIT 100` 队头饥饿 + `control_jobs` 异常 0ms 紧循环**（`scheduler.py:64-83,119-143,187-192`、`swarm_inbox_wakeup.py:119`、`swarm_completion_bridge.py:187,200`、`swarm_daily_goal.py:101`）。
- **[S-M2] 串行子进程轮询瓶颈 & 僵尸 `interrupted` 永久占槽**（`roami_cli.py:519-573`）。
- **[S-M3] `swarm_completion_bridge` 遇非白名单 `DomainError` 直接重抛标 `failed` 丢回执**（`swarm_completion_bridge.py:181-191`）。
- **[S-M4] 存储无留存策略 + 单锁串行 + `SwarmPlans.locks` 内存泄漏**（`swarm_plans.py:58,1133`）。
- **[S-M5] 两套存储割裂（Go `meta.db` 旧群 vs Python `runtime.db`）+ `dormant-prune` 仅认 metadb 表可能误清纯 native 成员台账**（`internal/session/store/dormant-prune.go:182`）。
- **[S-M6] 其余边界缺陷**：`control("stop")` 中途异常漏停其余任务；`pause_work` 未判空 `plans.chat`；`swarm_verification.py:154-173` 无法验收无 artifact 任务；`swarm_goal_enable/revoke` 同 turn `commandKey` 冲突；`docs/design/swarm/` 六篇旧设计未标废弃、编排纪律硬编码在 `swarm_plans.py:180-181` 英文长 prompt 中；`swarm_plans.py:1079` 缺 `attempt` 判空、`1143` 每次重启建重复 `swarm.advance`、`process.py:108-112` `wait()` 后无条件 `os.killpg`。

---

## 2. OKR 全栈后端评审（Go `internal/okr` + `internal/api/projects` + Python `roami_okr`）

### 2.1 四源状态分裂架构隐患
单个 OKR 项目的状态分散在 4 个无跨库原子性的存储中：① 项目文件系统 `.roami/okr/`（`state/current.json`、`confirmed-revisions/*.json`、`okr.json`、`agents/*.json`、`memory/team.md`、`memory/history/*.md`、`data/*.jsonl`、`evidence/*.json`）；② Go `project-okr.db`（`workspaces`、`file_workspaces`、`project_operations`）；③ Go `meta.db` + `swarms/<id>/swarm.db`；④ Python `runtime.db`（`project_*` 与 `swarm_*`）。

### 2.2 致命缺陷（Critical）

| ID | 问题 | 关键位置 | 复现路径与影响 |
| --- | --- | --- | --- |
| **O-C1** | **`memoryVersionApplied` 历史碰撞静默丢弃合法 `team.md` 写入** | `internal/okr/memory-append-receipts.go:26-41, 84-90`、`internal/okr/memory-edit.go:105-111` | 只要 `memory/history/<resultSHA256>.md` 存在即判「已应用」跳过写盘。`team.md` 从 `B→A`（留存 `history/<sha(B)>.md`）后，任何用全新 `operation_key` 把内容改回 `B`（或删后重追加同行）的操作都会跳过写 `team.md`、在 SQLite 标 `applied` 并返回 HTTP 200，**写入静默丢失**。 |
| **O-C2** | **`confirmedSnapshot` 平方级膨胀撞 32 MiB 硬墙 + 写入顺序撕裂** | `internal/okr/project-files.go:38-43, 754-802, 830, 896` | 每次 review 把整份含历史观察/复盘的 `Workspace` 塞进 `snapshot.Evidence`（`evidence/<id>.json` 写了从未读），且历史确认快照永不清理，近似 `O(R*(O+R+B))` 增长。更糟的是 **32 MiB 校验发生在写完 JSONL/证据之后、更新 `state/current.json` 之前**——撞墙后全部写接口永久 `400 OKR_INVALID`，且 JSONL 投影与确认版本不一致（已隔离复现）。 |

### 2.3 高危缺陷（High）

- **[O-H1] 单个损坏项目拖垮全节点 `/api/okr` 并中止全部健康项目定时采集**（`internal/okr/project-files.go:45-64`、`collector.go:156-180`、`internal/api/projects/project_okr.go`）：`Store.workspaces()` 遇首个错误即 `return nil, err`（已隔离复现，健康项目发起请求 0 次）。
- **[O-H2] Python 归档蜂群后 Go `okr.json` 不同步，导致既有 OKR 主对话彻底打不开**（`roami_okr/http.py:42-52`、`main.py:22-35`）：`project_main` 先校 `project_team` 再查既有 `project_mains`，旧 `swarm` ID 归档即永久报 `409 PROJECT_OKR_TEAM_UNAVAILABLE`。
- **[O-H3] Go/Python Skill 预算与命名校验漂移，导致项目全部 Swarm 写工具 503**（`project-capabilities.go:112-135`、`project-files.go:617-633` vs `roami_okr/swarm_memory.py:102,142-163`、`swarm_tools.py:93,150`）：Go 分别校验项目 skill 与最多 32 个 connector `SKILL.md` 不计总和且不拦重名、写 `team.md` 不校 UTF-8；Python 求和超 65,536/重名/SHA 不匹配即 503，吞错后丢失 `operationReceiptsSupported: True`，连带封死 `swarm_project_update` 和 `swarm_project_review`。
- **[O-H4] 持 `.roami/okr/.lock` 排他锁期间跨进程重入 `Go -> CLI -> Python -> CLI -> Go`**（`store.go:190-223`、`project-files.go:909-932`、`project_okr_team_bindings.go:12-34`、`internal/api/projects/project_okr.go`）：`SaveValidated`/`SyncValidated` 在排他锁内调 `roami swarm ls/status`（拉全量群再过滤），触发 Python 回调 `roami project okr roster/show`，锁持有长达 10s 且极易超时。
- **[O-H5] `project_okr_update` 安全旁路**（`roami_okr/tools.py:24-35, 77-93`、`swarm_tools.py:83-143`、`review.py:49-75`）：开放 `operation="memory"`（可用 `mode="replace"` 清空 `team.md` 或伪造 `operationKey`）和 `operation="review"`（跳过宿主 `review:<turnId>` 绑定）；`sync` 与 `swarm_project_update(save)` 均漏检 `conversation_id == binding["conversation"]`。
- **[O-H6] `MainModelSelections` 永久锁死队列 + Codex 原生 Main 必现 `KeyError: 'nativeLaunchKey'`**（`main_model_selection.py:25-28,99-100,152-156`、`native_main_capabilities.py:42-43,113-115,141-145`）：非 `BEFORE_INPUT` 永久错误无限 60s 重试阻塞所有后续配置与每日恢复；Codex 原生 Main 未写 `nativeLaunchKey` 却被第 142 行无条件索引。

### 2.4 中低危缺陷（Medium / Low）

- **[O-M1] 两阶段幂等写入缺少失效终态**：`project_operations` 停在 `prepared` 后若无关操作推进了版本，同 key 重试永久冲突且无清理（已隔离复现，`project-fact-receipts.go:9`、`project-operation-receipts.go:110`）。
- **[O-M2] `GET` / 定时采集无锁写 `AGENTS.md` + `updateMemory` 先解锁再读返回值 + 首次保存失败遗留空 `.roami/okr/`**（`project-capabilities.go:21-41`、`project-files.go:817,988-992`）。
- **[O-M3] 路径/符号链接/平台兼容缺口**：`workspace_files.py:62-73` 在 `/var->/private/var` 等符号链接工作区下相对 `file_read` 失效；`project_files_windows.go` 缺 `O_NOFOLLOW` 与句柄相对 rename；`goal_schedule.py:124-130` 硬编码 `/usr/bin/python3` 在 macOS/venv/NixOS 必 409。
- **[O-M4] HTML Dashboard 纵深防御缺口**：主隔离（`sandbox="allow-scripts"` + `default-src 'none'; connect-src 'none'`）有效，但 `dashboard-markup.go:53-84` 漏检 `xlink:href`/`poster`/`ping`/CSS `url()`/`@import`；`nonce` 暴露于 iframe URL query；内联库迫使 CSP 放开 `script-src 'unsafe-inline' data:`。
- **[O-M5] `overview.go:45-63` 依赖切片顺序而非 `CapturedAt`**（当日纠错/补录污染基线与最新值）；**`project_okr_legacy.go:111,353-405`** 每次请求无缓存拷贝最多 128 MiB 临时文件 + 查询缺 `ORDER BY`。
- **[O-L1] 校验/常量多源漂移**：memory 上限存在 `65536 bytes` / `64000 chars` / `65536 chars` 三口径；`PUT /okr/memory` 静默忽略 `revision`；Python 幂等对比混淆 `True == 1`；`connector-skills.go:83-87` 重复循环；`internal/api/projects/project_okr.go` 缺 `a.Projects` 判空。

---

## 3. 前端 Swarm / OKR / 共享 Agent UI 评审

### 3.1 产品与交互层结构性断层

1. **成员增删零 UI 入口 & 退休成员从 UI 蒸发**：
   - 全前端零调用 `POST /v1/swarms/{sid}/members`，`NewSwarmModal` 仅 4 个基础字段，增删全靠跟 Main 说自然语言；
   - 后端将退休成员放入 `retiredMembers`（`swarm_repository.py:424`），但前端 `SwarmSnapshot` 类型未声明该字段（`swarm-protocol.ts:20-34`）——成员一退休即从列表/工作室/设置里蒸发，可逆的 restore 能力不可发现；
   - 归档无确认弹窗，且 i18n 未用文案（称「杀掉成员会话」）、工具描述、归档提示三处行为描述互相矛盾；
   - 重复成员（`x-content` vs `x-content-r2`）无派生/轮次标识，`SwarmRelations` 为死代码；术语晦涩（裸显 `native` 代码字符串）。
2. **配模型「配的 ≠ 跑的」与异步 202 黑洞**：
   - 存在 6 处模型来源（`agent.toml` main/worker、claude profile、网关 catalog、团队级 Main+Review、成员级、单次执行级）、3 套不同源目录（网关逻辑路由名 / 裸 wire 名 / claude profile），无「团队默认模型」层；线上同一成员 `provider_generations.model` 跨 7 代混用 UUID、短别名、路由名三种命名；
   - **NULL 模型成员在 UI 永久配不了模型**（`SwarmTeamSettings.tsx:139-140` 要求 `registered.model` 非空，而设初始模型的 `execution-migrations` 接口前端零调用）；迁移省略 model 会抹回 NULL；`protocol/swarm_provider.py:6-10` 遇差异直接 409 隐藏而非暴露；
   - 成员选模 pending 无服务端投影（刷新即丢）、后端失败 reason 码前端不展示、运行中仅置灰无原因且 placeholder「未配置」误导。
3. **群聊协议字段被前端丢弃 & 三视图割裂**：
   - 后端返回 `kind/replyTo/recipientMemberId/sourceRevision/sourceRunId`，前端全部未渲染且所有作者同一样式（`swarm.css:33-37`），`question`/`blocker`/`handoff` 淹没在普通进度里；
   - Main 验收 turn 含内部 ID 原文直出群聊（违背 `AGENTS.md`），Web 群聊看不到成员执行报告（`ManagedSwarm.tsx:277` `result:` 为死代码，与 CLI 口径不一致）；
   - 首屏默认落 Main 私聊而非群聊；未派工 native 成员点进去滤掉 Main 回复变单边对话；`posts LIMIT 100` 与 `mainMessages LIMIT 50` 无「加载更早」静默截断；`@提及` 仅行首生效。

### 3.2 代码级致命与高危缺陷

| ID | 级别 | 问题 | 位置 | 机制与影响 |
| --- | --- | --- | --- | --- |
| **F-C1** | Critical | **切浏览器标签页清空 `data=null`，整树卸载 `ManagedSwarm`** | `useSwarmSnapshot.ts:37-38`、`page-activity.tsx:10-20`、`Swarm.tsx:22-24` | `usePageEffect` 在每次切回标签页时重置 `data: null`，触发 `<Spin />` 销毁 WebGL 工作室、已打开设置弹窗、滚动位置与选模轮询态。 |
| **F-C2** | Critical | **`OkrProjectFiles` 切一次标签页后 `visible` 永久卡死 `false`** | `OkrProjectFiles.tsx:12-17` | `usePageEffect` 重挂 `visibilitychange` 时未调用 `update()`，导致 OKR「文件」与「团队记忆」两页永久失活。 |
| **F-H1** | High | **`/okr` 故障连带封死所有独立 Swarm 路由（`#/swarm/<id>`）** | `AppRoutes.tsx:94-107`、`useProjectDirectory.ts:136-143` | `projectSwarms` 强依赖 `loadOkrDirectory()` 成功；`/okr` 报错时所有独立 Swarm URL 显示 `okr.swarmLoadFailed`。 |
| **F-H2** | High | **SSE 404 丢失、401 死循环、静默群闪红、`useAgentThread` 固定 2s 无退避** | `api.ts:140-145`、`useSwarmSnapshot.ts:50-61`、`useAgentThread.ts:33-39,157` | `openEventStream` 未挂 `.status` 致 404 分支失效；401 不停重试；正常空闲断流不归零 `failures` 触发指数退避闪红；`useAgentThread` 违反刷新预算。 |
| **F-H3** | High | **`ProjectOkr` 共享 AbortController 陷阱 + `SwarmTeamSettings` 永久禁用** | `ProjectOkr.tsx:60-77,98-111`、`SwarmTeamSettings.tsx:67-81,163-172`、`visible-poll.ts:24-26` | 轮询超时/切页取消共享 signal 连带打断手动 `reload()` 报 `"Aborted"`；切回标签页重置 `initialTick` 硬等 30s；`pollWhileVisible` 吞掉选模 POST 异常致行永久禁用且每 2s 重发。 |
| **F-H4** | High | **`OkrHtmlDashboard` 切页重建 iframe / 发双份快照 / FOUC / 数据口径偏差** | `OkrHtmlDashboard.tsx:24-32,43-54,70-77,95-97`、`dashboard-datasets.ts:15-24` | 切页销毁 iframe 丢图表状态；`rAF` 读 token 易晚于 `onLoad`；发两份全量快照；不过滤日期区间且硬编码 `lastError: null`。 |
| **F-H5** | High | **零 `view-state.tsx` 接入 + 模块全局 Map + 15+ 裸 `localStorage`** | `swarm-conversation-selection.ts:4`、`ProjectOkr.tsx:37`、`ManagedSwarm.tsx:44-63,189`、`TeamMemory.tsx:22-42` | 切路由静默丢草稿；全局 `handledMainRequests` Map 违反 `AGENTS.md`；隐私模式/满配额直接白屏。 |

### 3.3 中危安全、性能与规范缺陷

- **[F-M1] Swarm Markdown 外链图片信标泄露**：`MarkdownImpl.tsx:61,102` 默认 `allowImages=true`，prompt 注入的 `![](https://...)` 自动外发请求，且 `agent-resource-url.ts:5-7` 将 `/home/...` 改写为带鉴权的 `/api/file/...`。
- **[F-M2] 性能与 DOM 缺陷**：`studio-scene.ts:91-92` 每帧（60fps）`getComputedStyle` + 未转义 ID 拼 `querySelector`；切页反复重建 `WebGLRenderer`；`ManagedSwarm.tsx:280` 全局 `document.querySelector` 在 `retain` 下聚焦错页；`OkrMainChat.tsx:27` key 含 `workspace?.swarm` 建群瞬间重载聊天。
- **[F-M3] `Race.tsx` 全面违反 `AGENTS.md`**：原始 5s `setInterval` + 每会话 N+1 轮询；10+ 硬编码颜色与非标字号；`<span/div onClick>` 非按钮；非 codex 代理错标 `'Claude'`；无移动端适配。
- **[F-M4] 移动端返回栏与死代码**：手机端独立 Swarm 无法返回列表（`ManagedSwarm.tsx:132` + `MobileNavigation.tsx:25,35`）；`OkrBuildWorkspace.tsx:25` 用文字按钮且叠双返回栏；5 个死组件（`OkrCurrentStatus`/`OkrTeamMemory`/`OkrReviewEvidence`/`OkrInitiatives`/`SwarmRelations`）、`OkrConfiguration.tsx:23-43` 硬编码 `ybz21/Roami` 模板、`'nextAction'` 配置项被 `OkrDashboard.tsx:14` 过滤、6 处硬编码 `Asia/Shanghai`。

---

## 4. Agent 框架「零 OKR」边界审计与解耦蓝图

> **核心铁律**：Agent 框架（`roami_agent`、Go 通用执行/Swarm 宿主、前端 `components/agent/` & `components/swarm/`）**不得包含任何 OKR 业务概念、社媒发布渠道或每日运营节奏**。创建软件交付/成本管理等新 OKR 或独立 Swarm 时，宣传角色、渠道、频率与发布步骤绝不应成为默认工作流。

### 4.1 首轮边界整改已完成项（本次 W-00，已验证通过）

- **入口与标准包解绑**：`pyproject.toml` 保留 `roami-agent = "roami_agent.app:main"`，默认 wheel 仅含 `roami_agent` 与 `#1263` 独立出的 `roami_rsi`；`case_build.py` 仅在 `ROAMI_AGENT_PRODUCT_BUNDLE=1` 时打入 `roami_okr`、`roami_publication` 与 `skills/okr-development`；
- **显式应用装配**：`internal/cli/agent/agent.go` 的 `agentRuntimeArgs` 改为 `python -m roami_agent.app --application roami_okr.runtime`；
- **发布应用拆包与导入门禁**：发布工具、媒体审查编排、自动模式与 X/B站适配器已迁出至 `agent-runtime/src/roami_publication`；`scripts/dev/quality/arch-boundary-audit.py` 禁止 `roami_agent` 导入 `roami_okr` 和 `roami_publication`；
- **Schema 表更名与身份归位**：`0038_project_bindings.sql` 将 4 张表原地更名为 `project_conversations` / `project_mains` / `project_main_providers` / `project_main_review_models`；项目对话身份解析迁至 `roami_agent/conversation/project_identity.py`；
- **回归验证**：隔离标准/产品 wheel 构建与 Schema v38 初始化、架构审计及 6 项自测、Go 受影响包测试、Python 定向回归与 Ruff。

### 4.2 距离「严格零 OKR」仍未清零的全栈残留

| 层级 | 残留位置 | 具体残留内容 |
| --- | --- | --- |
| **Python `roami_agent` 核心** | `storage/artifact_store.py:16,282,329-342`、`context/main_media_images.py:8-9,37,88`、`context/chat_images.py:67,104`、`tools/review_input_recovery.py:4-58` | 仍保留 `publication_media` 产物特判、`swarm_publication_media` 工具查询与 `PUBLICATION_*` 恢复引导 |
| **Python `roami_agent` 节奏与提示词** | `storage/swarm_daily_goal.py`、`dispatch/scheduler.py:74,77,129,204`、`storage/swarm_coordination.py`、`context/swarm_coordination.py:38-70`、`dispatch/swarm_goal_continuity.py:21-51`、`tools/swarm_goal_catalog.py:20,48-49`、`server/configuration.py:37,44`、`dispatch/swarm_plans.py:433` | 仍硬编码 `swarm.goal.daily` / `dailySlot` / `native_project_main` 标记；`prompts/task-report-swarm.md:17`（`materials/本轮/manifest.json`）残留 |
| **SQLite Schema（`agent-runtime/migrations/`）** | `0023_swarm_project_scopes.sql`、`0025_swarm_coordination.sql:24`、`0027_swarm_publications.sql:9,20`、`0031_swarm_provider_generations.sql:22` | `0027` 写死 `CHECK(channel IN ('x','bilibili'))` 并强绑 `project_mains`；`0025`/`0031` 触发器强制 `scope_project_id IS NOT NULL` 禁止独立蜂群使用持续委派与 provider generation；`0023` 外键硬绑 `project_mains` |
| **通用框架能力归属与存储耦合** | `roami_okr/`、`roami_agent/storage/okr_facade.py` | 11 个通用框架模块仍错放在 `roami_okr/`；`okr_facade`（16 条导入）仍暴露通用 `row`/`rows` 等操作并与运行库共享表结构；`roami_okr/runtime.py` 靠继承并配置 18+ 运行时内部属性装配 |
| **Go CLI / 代理 / 技能** | `internal/cli/swarm/{daily.go,swarm.go,help.go}`、`internal/server/agent-runtime.go:67-72`、`internal/agent/execution/claude/model_selection_test.go`、`skills/sync-skills.sh:68-71`、`skills/okr-template.go` | 共享 `roami swarm` CLI 暴露 `daily` 子命令；`agent-runtime.go` 代理仅 OKR 挂载的 `/execution/retry-daily` 等 6 条路由；核心技能同步脚本硬编码 `okr-development` |
| **前端共享层** | `AppRoutes.tsx:94-107`、`useProjectDirectory.ts:136-143`、`SwarmTeamSettings.tsx:9,50-53,130-136`、`LegacySwarmHistory.tsx:18-19`、`SwarmMainChat.tsx:42-46,62`、`swarm.css:218-220`、`locales/*.ts`、`components/agent/{workspace/agent-protocol.ts,chat/useAgentThread.ts,workspace/useAgentOutbox.ts,chat/AgentConversation.tsx,chat/agent-request-failure.ts,workspace/notification-destination.ts}` | 独立 Swarm 被 `/okr` 目录故障封死；Swarm 组件直接导入 `okr-directory`、硬编码 `/okr/legacy-swarm`、`.okr-*` 样式及「本 OKR 的负责人」；通用 Agent 对话协议与通知路由硬编码 `okrContext`、`OKR_*` 错误码和 `#/okr/:id` 跳转 |

### 4.3 `roami_okr/` 模块归属重划与 6 个窄 SPI 目标架构

- **应迁回 `roami_agent` 并去 OKR 化的通用框架能力（11 文件）**：`main.py`、`file_scope.py`、`main_execution.py`、`main_model_selection.py`、`main_review_model.py`、`native_main.py`、`native_main_capabilities.py`（剥离 OKR/publication 工具名）、`native_workspace_queue.py`、`settled_route_recovery.py`、`daily_model_recovery.py`（去掉 `dailySlot` 特判）、`coordination_artifacts.py`（去掉 `media_tool_artifact`）。
- **纯 OKR 业务模块（13 文件 + `commands.json`，留在独立 `roami_okr`）**：`authoring_skill.py`、`connector_batch_receipts.py`、`coordination.py`、`coordination_writes.py`、`goal_schedule.py`、`intake.py`、`memory_edit.py`、`message_content.py`、`project.py`、`review.py`、`swarm_memory.py`、`tools.py`、`__init__.py`。
- **胶水层拆分为窄 SPI（8 文件）**：`coordination_policy.py`、`coordination_catalog.py`（通用 Swarm 协调准入沉回 `roami_agent`，OKR/发布规则改插件 hook）、`runtime.py`、`http.py`、`execution_routes.py`（通用路由归回 `roami_agent/server/`，移除 `retry-daily`）、`daily_routes.py`、`command_paths.py`、`swarm_tools.py`。

```mermaid
flowchart TB
    subgraph Core["roami_agent 通用框架（零 OKR、零社媒、零 daily）"]
        Boot["roami_agent.app:main"]
        CoreMod["ScopedMain / NativeMain / Swarm Engine (通用 scope_kind+scope_id)"]
        Gov["通用动作审批账本 (ActionIntent / ImmutableVersion / Review / Receipt)"]
        SPI["6 个窄 SPI：RuntimePlugin / ScopeProvider / MessageContextCodec / ToolAdmissionHook / ScheduleTrigger / ActionApprovalLedger"]
    end

    subgraph Apps["按需装配的独立应用/适配器包"]
        OKR["roami_okr 应用包<br/>project_okr_* / .roami/okr/* / okrContext / daily 触发器"]
        Pub["roami_publication 平台适配器<br/>x / bilibili / 媒体校验（基于通用动作审批账本）"]
    end

    OKR -->|仅依赖公开 SPI，禁连 storage.*| SPI
    Pub -->|仅依赖公开 SPI，禁连 storage.*| SPI
```

**CI 永久红线（升级 `scripts/dev/quality/arch-boundary-audit.py`）**：
1. 禁止 `roami_agent/**`、`internal/cli/swarm/**`、`internal/agent/execution/**`、`internal/server/agent-runtime.go`、`frontend/src/components/{swarm,agent}/**` 出现不区分大小写的 `okr`/`bilibili`/`x_channel`/`reviewedPublications`/`daily-operations`；
2. 禁止 `roami_okr`/`roami_publication` 导入 `roami_agent.storage.*`/`dispatch.*`/`server.*` 内部模块，仅允许公开 `spi`/`protocol`；
3. CI 在卸载两产品包的干净环境中通过 `roami-agent --initialize` 与核心单测；
4. 前端禁止 `components/{swarm,agent}` 导入 `projects/okr`，并加 e2e 验证 `/api/okr` 返回 500 时独立 `#/swarm/<id>` 仍正常可用。

---

## 附录：关键代码证据索引（按 `c6d0092f` 最新路径）

- **Swarm Python**：`agent-runtime/src/roami_agent/app.py:501-720`、`dispatch/scheduler.py:46-264`、`dispatch/runner.py:465-596,928-1000`、`dispatch/swarm_work_control.py:35-150`、`dispatch/swarm_plans.py:58,171-205,433,692-734,878-960,1079,1133-1186`、`dispatch/swarm_member_model_selection.py:166-230`、`storage/database.py:32,83,100,125-227`、`storage/swarm_repository.py:108-146,263,327-424`、`storage/swarm_coordination_results.py:57-84`、`storage/swarm_completion_bridge.py:164-200`、`storage/swarm_inbox_recovery.py:27`、`storage/swarm_verification.py:154-223`、`storage/swarm_model_wait.py:13,52-76`、`storage/swarm_goal_checkpoint.py:238-245`、`context/maintenance.py:44-50,182-283`、`executors/roami_cli.py:132-139,448,519-573`、`server/swarm_routes.py:13,168-344`、`tools/swarm_catalog.py:11-63`。
- **Swarm Go**：`internal/cli/swarm/{runtime-client.go,mutations.go,daily.go,chat-stream.go}`、`internal/agent/execution/{execution.go,session-lifecycle.go:102-106,457-585,claude/report.go:186}`、`internal/session/store/dormant-prune.go:182`、`internal/server/agent-runtime.go:13-72`。
- **OKR Go & Python**：`internal/okr/{memory-append-receipts.go:26-90,memory-edit.go:105-111,project-files.go:38-64,617-633,754-830,896-992,project-capabilities.go:21-135,collector.go:156-180,store.go:190-223,overview.go:45-63,project-fact-receipts.go:9,project-operation-receipts.go:110,dashboard-markup.go:53-84}`、`internal/api/projects/{project_okr.go,project_okr_team_bindings.go:12-34,project_okr_legacy.go:111-405}`、`agent-runtime/src/roami_okr/{runtime.py,http.py,main.py,tools.py,swarm_tools.py,swarm_memory.py,main_model_selection.py,native_main_capabilities.py,coordination_policy.py,goal_schedule.py}`。
- **边界与构建**：`agent-runtime/{pyproject.toml,case_build.py}`、`agent-runtime/migrations/{0017,0019,0021,0023,0025,0027,0031,0032,0034,0035,0037}_*.sql`、`internal/cli/agent/agent.go`、`scripts/dev/quality/arch-boundary-audit.py:115-167`。
- **前端**：`frontend/src/app/{AppRoutes.tsx:94-107,useProjectDirectory.ts:136-183}`、`frontend/src/api.ts:140-145`、`frontend/src/components/swarm/{useSwarmSnapshot.ts,ManagedSwarm.tsx,Swarm.tsx,SwarmTeamSettings.tsx,SwarmMainChat.tsx,LegacySwarmHistory.tsx,Race.tsx,swarm-protocol.ts,swarm-conversation-selection.ts,swarm.css,studio/studio-scene.ts}`、`frontend/src/components/projects/okr/{ProjectOkr.tsx,OkrProjectFiles.tsx,OkrHtmlDashboard.tsx,OkrMainChat.tsx,OkrDashboard.tsx,OkrConfiguration.tsx,OkrBuildWorkspace.tsx,dashboard-datasets.ts}`、`frontend/src/components/agent/{workspace/agent-protocol.ts,chat/useAgentThread.ts,chat/AgentConversation.tsx,chat/agent-request-failure.ts,workspace/notification-destination.ts}`。
