# 原子 Issue 拆解手册：持久目标外围框架

> 前置：[README](./README.md)｜[设计总览](./index.html)｜[产品设计](./product.html)｜[技术设计](./tech.html)
> 基线 origin/main `04ef7c36`（止血 PR #1327 **已合入 main**，其行为属主线，不再单列前置）。
> 中文统一「团队」（技术标识 `swarm`）；每个 Issue 遵循 20261202 评审确立的双执行者流程（编码 + 独立只读审查，LGTM 针对 SHA）。
> **迁移纪律**：每个 Issue 携带一个迁移单元（可含多表），合入时取 `storage/migrations.py` 下一个可用版本号——**不预占跳号**，保证任意单独合入顺序下 `upgrade_schema` 链连续。

## 依赖图（与正文一致；R6b 硬依赖 R6a）

```mermaid
flowchart LR
    R1["R1 unknown 对账闭环"]
    R2["R2 目标账本与<br/>Reconciler 宿主接线"]
    R3["R3 门禁·熔断·一键恢复<br/>+ 工作区预约落库"]
    R4["R4 审批接力续跑<br/>（可信人类授权契约）"]
    R5["R5 脉搏看板前端<br/>+ roami swarm pulse"]
    R6a["R6a 成员退休建议"]
    R6b["R6b 检查点式上下文滚动"]
    R7["R7 职责硬边界 CI 红线扩展"]
    R1 --> R3
    R1 --> R4
    R2 --> R3
    R2 --> R4
    R2 --> R5
    R2 --> R6a
    R6a --> R6b
    R6b --> R7
    R3 --> R4
    R3 --> R5
    R4 --> R5
    R6a --> R5
    R1 --> R7
    R2 --> R7
    R3 --> R7
    R4 --> R7
    R5 --> R7
```

拆分说明：原 R1 的「unknown 对账」与「工作区预约」是可分离故障域——预约落库并入 R3（门禁的直接前置，随 R3 独立验收）；R6 拆为 R6a（退休建议）与 R6b（上下文滚动），**R6b 硬依赖 R6a**（`rollover_generations` 计数列在 R6a 的 `swarm_member_health` 表上）。共 8 个 Issue。

---

## R1 · unknown 外部动作对账闭环

**建议标题**：`feat(agent): 未知外部动作证据绑定对账闭环`
**优先级**：P0｜**前置**：无（#1327 已在主线）
**范围**：断点 B1/B5 的 unknown 收口；技术设计能力 2 的对账部分

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/external_action_reconciliation.py`（拟新增）
- 迁移单元：`tool_call_reconciliations` 表（合入时分配版本号）
- `agent-runtime/src/roami_agent/dispatch/turn_watchdog.py:88`（`_record_stop` 后接入闭环）
- 读取证据（只读）：`internal/agent/execution/record/receipt.go`（`record.Status` 内嵌 `Receipt`）、`execution.go:161 Status()`、`session-lifecycle.go:106 markSessionUnknown`、`providers/native_conversation.py:321 stopped()`

**核心验收**（全部故障注入；终态判定见 tech.html 能力 2 的三类误判禁令）：
1. 注入「watchdog 取消 + nativeStop=confirmed」→ **必须 `needs_human`**（停止≠未执行；`stopped()` 只核 inputStopped/outcomeKnown）。
2. 注入「外部已提交后进程取消」→ 必须 `needs_human`。
3. 注入「请求已被外部接受、本地所有结果缺失」/「`tool_result` 存在但为 timeout」/「适配器查询暂时查无」→ 三者均 `needs_human`（缺证不当未执行、不当已完成）。
4. 注入「原生侧持久停止记录含 `executionStarted=false` 正向标记」→ `confirmed_not_submitted`；「tool call 有非超时成功结果记录」→ `confirmed_done`。
5. 注入「第二条未知输入导致 `SESSION_PROMPT_MISMATCH`」→ `needs_human`；人工批准只能决定处置并留审计。
6. 证据元组 `(owner, launch_key, prompt_id, tool_call_id, intent_id, revision, hash)` 完整落库；launch 级证据不能外推为逐动作结论（单测断言）。
7. 留存守卫：`needs_human` 与被回执/幂等键引用的对账行不因超窗删除（配合 R6b 的 `runtime_retention.py` 基座验收）。

**执行建议**：Codex 编码（证据绑定与 SQLite 事务），Claude 审查证据语义；或按现行分工 Codex 写核心、独立会话只读严审。

---

## R2 · 持久目标控制循环：账本与宿主接线

**建议标题**：`feat(swarm): 持久目标 Reconciler、脉搏账本与调度接线`
**优先级**：P0｜**前置**：无（可与 R1 并行）
**范围**：技术设计能力 1 全部 + 能力 4（账本部分）

**涉及模块**：
- `agent-runtime/src/roami_agent/dispatch/goal_reconciler.py`、`storage/swarm_goal_pulse.py`（拟新增）
- 迁移单元：`swarm_goal_pulse`（含 `config_epoch` / `last_consumed_window`）/ `swarm_pulse_events` / `swarm_pulse_admissions`（含 `config_epoch` / 不可变 `occurrence_window`，`pulse_id` 唯一）表（含唯一约束与索引）
- **接线**（关键交付）：
  - `swarm.goal.pulse` 控制 job 在 `roami_agent/app.py` **核心注册区无条件装配**（仿 :491/:498 的 `self.scheduler.control_jobs[JOB_KIND] = …` 模式，不进 :495-496 的可选插件分支）；`dispatch/scheduler.py:69/:81/:291/:303/:476` 既有机制承载。
  - **两种触发身份分离**：健康拍不调用 `queue_schedule_trigger` 复用项目 marker（`swarm_schedule_trigger.py:24` 的 marker 哈希是永久去重，复用只会命中旧 done job）。
  - **pulse admission 契约（实际改动，非假设现有接口）**：`swarm_coordination.enqueue`（`storage/swarm_coordination.py:29`）现无去重键/pulse 参数、空输入返回 None（:59-60）、batch_id 随机（:80）——拟扩展 `pulse_occurrence=(goal_id, pulse_id, occurrence_window, config_epoch)` 入参：同事务以 `swarm_pulse_admissions.pulse_id` 唯一约束去重（崩溃重试不产生第二个 batch），持久 pulse→batch/turn 唯一映射；pulse 输入由 Reconciler 投影为目标续跑指令、受原 delegation 授权（不复用 `initialGoalId`/`scheduleTrigger` 伪装）；Main 空闲且收件箱/回执为空 → 健康拍只观察（outcome=observed）不申请 admission。
  - **运行期到期扫描**：常驻扫描任务与 `app.py:571` `asyncio.create_task(self.scheduler.run())` 同批启动；`recover_leases()`（scheduler.py:90）补队仅覆盖崩溃重启；**窗口身份两段式**：去重键 `swarm.goal.pulse:<goal_id>:<config_epoch>:<occurrence_window>`（occurrence_window 入队时采样、不可变；config_epoch 进身份防 interval 切换撞键），扫描/恢复只复用固定 occurrence 身份；完成时重新采样 completion_window，同 epoch 原子推进 `last_consumed_window=max(last_consumed_window, occurrence_window, completion_window)`、`next_due=(last_consumed_window+1)*interval`（CAS 守卫 `WHERE config_epoch=<handler epoch>`；已完成 pulse 重放只返回原结果不推进；时钟回拨被 max 吸收；epoch 切换重置窗口状态、旧 epoch 完成不污染新 epoch），**不是 now+interval**。
  - 派工前重验 `current_delegation`（`storage/swarm_delegations.py:67`）/ `source_digest`（:15）。
- 现有锚点只读复用：`storage/swarm_schedule_trigger.py:13/:40`、`storage/transcript_repository.py:104`、`storage/swarm_state_machine.py:46`、`storage/swarm_goal_checkpoint.py:362`

**核心验收**（故障注入）：
1. **零应用插件**的独立团队启动后：连续三拍各自触发、各拍独立且各自幂等（同 due 窗口重复触发只产生一个 pulse job）、跨日后继续按拍。
2. 重启 runtime → 到期目标补队恰好一拍；断言**不会把同一已 done 的 wake job 当作推进成功**（协调批次 job ID 每拍不同）。
3. **停机 N 个窗口（如 10）后只生成一个补偿拍**（occurrence_window=当前窗），完成后 next_due 落在未来窗口、不逐窗追赶历史；并用具体数值覆盖：interval 900→1800 切换不撞旧 done key（config_epoch 进身份）、执行跨 3 窗后 next_due>完成时刻（如入队 t=1800/完成 t=4500 → next_due=5400）、同 pulse 完成重试不跳过未来窗（重放只返回原结果）、旧 epoch 在途完成被 CAS 拒绝不污染新 epoch、时钟回拨不倒退。
4. **Main 空闲且收件箱/回执为空** → 健康拍只观察（outcome=observed）、不申请 admission、不视为推进成功。
5. **同拍崩溃重试不新增第二个 batch**（`swarm_pulse_admissions.pulse_id` 唯一断言）。
6. Reconciler 只写账本与申请协调 admission；派工落点与 `swarm.goal.wake` 链路一致（对账断言 admission 归口唯一，无双重事实源）。
7. 注入「delegation 撤销 / 目标完成 / 归档 / 来源哈希变更」→ 派工前重验拦截，不再派工。
8. 注入 `MAIN_BUSY` 连续 12 次 → 目标进 `stalled`；熔断期拍继续跑（只对账不派工）。
9. 五态迁移矩阵逐格验证；执行器自述与 L2 请求无法改写 `state`（单写者断言）；Paused 与 `swarm_work_pause` 四态共存。

**执行建议**：Codex 编码；审查重点为「两种触发身份分离」「Reconciler 不直接派工」与幂等重入。

---

## R3 · Preflight 门禁、熔断器、一键恢复与工作区预约落库

**建议标题**：`feat(swarm): Preflight 自愈门禁、目标熔断器与工作区预约`
**优先级**：P0｜**前置**：R2（账本）、R1（unknown 闭环供检查项 1）
**范围**：断点 B3/B4 收口 + 同目录互斥落库；技术设计能力 3 + 能力 2 的预约部分；**含 `roami swarm recover` CLI**

**涉及模块**：
- `agent-runtime/src/roami_agent/dispatch/preflight_gate.py`（拟新增）
- 迁移单元：`swarm_recovery_attempts`、`workspace_reservations` 表
- `agent-runtime/src/roami_agent/dispatch/scheduler.py`（领取/释放写预约；`workspace_reservations()` :40 改为读表 + 内存缓存）
- `agent-runtime/src/roami_agent/providers/native_revival.py`（仅对已证明 missing 且 `assert_revival_safe` 前提满足的会话复活）
- **API/CLI 归属**：`POST /agent/swarms/:sid/recovery/run` handler 注册于 `agent-runtime/src/roami_agent/server/swarm_routes.py`（**`authority.require_host` host-mutation**，:216/:219 既有机制；`SwarmSocketAuth.protect_team_resource` 显式登记新路径）；Go `agent-runtime.go` 透传登记；`roami swarm recover <群>` 命令面在 `internal/cli/swarm`（复用同一恢复序列，帮助文案留在既有 CLI/bash 路径）
- gateway 路由预检契约（拟新增，三层：读配置/缓存验证/实际准入——不得以 `internal/api/agent/agent_capabilities.go:102`（仅本地帮助文档）作为可达性依据）

**核心验收**（故障注入）：
1. 注入「成员会话 dormant + tmux 退役」（B4 现场形态）→ 确认 missing 后自动复活；占位冲突时登记 `swarm_recovery_attempts`，三核实通过后采用已完成恢复。
2. 注入「unknown 态会话」→ 门禁先走对账，**不**直接 `prepare_revival`（unknown ≠ missing 断言）。
3. **证据未闭环时恢复被阻断**：`needs_human` 未决 → 恢复序列第一步即停，fail-closed；闭环后才继续。
4. 注入「自愈动作中途失败」→ 停在下一步前，重试幂等（同一 fence）。
5. 注入「熔断打开后重复调 recovery/run（Web 与 CLI 并发）」→ 序列单飞（去重），逐项回执可审计。
6. 注入「调度器崩溃时持预约」→ 过期租约回收预约，同目录成员恢复领取；并发下 fence_token CAS 不出现双持有。
7. **成员伪造测试**：同 owner 成员进程以自身凭证 / 直连 `X-Roami-Owner` header 调 recovery/run → require_host 拒绝。
8. fail-closed 断言：任一检查项不可核实 → 本拍不 Dispatch；围栏永不被恢复动作清除。
9. gateway 预检三层分别有回执；「实际准入」失败 → 不派工。
10. CLI：`roami swarm recover` 走同一序列与同一鉴权链；`--help` 结构符合 CLI 帮助规范。

**执行建议**：Codex 编码（Go/Python 双侧），独立会话复跑根因 B4 场景。

---

## R4 · 外部动作人机审批接力续跑（可信人类授权契约）

**建议标题**：`feat(swarm): 可信人类审批账本、精准暂停与证据门重派`
**优先级**：P1｜**前置**：R1（不重放与对账证据）、R2（waiting_approval 投影）、R3（恢复占位与 require_host 链路）
**范围**：技术设计能力 6 全部

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/approval_gate.py`（拟新增）
- 迁移单元：`approval_gate_decisions`（独立人类决策账本：decision/actor_owner/authority_evidence/reason/idempotency_key/CAS 字段）、`approval_gate_claims`（durable action claim：claim_state prepared/submitted/settled + 提交证据键，UNIQUE(intent, version)）、`approval_gate_events`、`action_intents` 扩列（pause_scope/resume_run）
- **实现归属**：Python handler 注册于 `agent-runtime/src/roami_agent/server/swarm_routes.py`，**必须 `authority.require_host`**（:216/:219 既有机制；`SwarmSocketAuth.protect_team_resource` 显式登记新路径）；Go `agent-runtime.go` 仅透传
- 现有锚点（保持语义不变）：`storage/action_approval.py:105 record_decision`（Agent 独立审查）、`:138 record_receipt`（通用命令幂等收据）、`:57 record_version`（哈希去重）、`:49 latest()`、`coordinator/action_approval.py:448 handoffId`（宿主移交凭证）、`server/http.py:45 Owner`（仅 header 别名，明确不作为人类鉴权）
- `tools/action_approval.py`、`spi.py:14` 导出

**核心验收**（故障注入，覆盖全部重启/伪造场景）：
1. 「批准后未执行」重启 → **先核 durable 执行主张**（`approval_gate_claims`、handoffId、原生接受记录、能力 2 对账）；仅存在绑定该动作的正向未提交证明才重派执行棒（同一 intent 幂等键、不绕 fence）；无正向证明 → `needs_human`。断言无任何补签 receipt 路径。
2. **正常首派**：新 intent 第一次批准能执行一次（claim prepared→submitted→settled）；重复批准命中同一 claim 不二次执行；claim 落库后提交前崩溃可恢复（prepared=正向未提交）；提交后结果前崩溃只对账（submitted=提交不明）。
3. 「外部已执行但结果落库前崩溃」/「请求已被外部接受、本地缺失」/「tool_result 为 timeout」→ 走 R1 对账三分法，绝不重放。
4. 「驳回后重启」→ 保持 rejected，原因进收件箱，无 receipt。
5. 「旧版本批准」→ `base_version_id != latest` 拒绝（版本 CAS 单测）；「同 owner 成员进程伪造 human 自批」（成员凭证 / 直连 header）→ `require_host` 拒绝并留审计；「幂等键重复提交」→ 返回既有决策；「同版本并发不同决策」→ 先提交生效、后到 superseded。
6. 精准暂停隔离：等待审批的 delegation 不阻塞其他成员轮次（并发回归）；SLA 超时升级通知。
7. Agent 独立审查链路回归：`record_decision` 原签名与 proof 校验行为不变。

**执行建议**：Claude 编码（SPI 层 + 契约），Codex 审查幂等、CAS、鉴权链与账本一致性。

---

## R5 · 团队健康与脉搏看板（前端 + 契约 + pulse CLI）

**建议标题**：`feat(swarm): 团队脉搏看板、pulse 契约与 roami swarm pulse`
**优先级**：P1｜**前置**：R2、R3（契约与数据）、**R4**（待批卡数据）、**R6a**（退休建议卡数据）
**范围**：技术设计能力 4（UI 部分）；product.html 原型的落地；**含 `roami swarm pulse` CLI**

**涉及模块**：
- `frontend/src/components/swarm/SwarmPulsePanel.tsx`（拟新增）
- `frontend/src/components/swarm/useSwarmSnapshot.ts`（扩展 delta 字段）
- `frontend/src/i18n/locales/{zh-CN,en-US}/swarm.ts`（新增 key，文案用「团队」）
- **实现归属**：Python `agent-runtime/src/roami_agent/server/swarm_routes.py` 的 `GET /agent/swarms/:sid/pulse` handler（拟新增，只读）；Go `agent-runtime.go` 透传登记；`roami swarm pulse <群>` 命令面在 `internal/cli/swarm`（调用同一契约，`--help` 符合 CLI 帮助规范）
- 手机档：脉搏摘要进既有团队页，详情走 `MobileSubPage` 二级页

**核心验收**：
1. 聚合五态（含显式聚合优先级）、成员脉搏、待批卡、恢复入口按原型渲染；零 emoji、SVG 图标、Roami tokens。
2. 看板只读宿主账本：无任何改状态的写入口；通知沿用 notice_code 本地化（AgentInbox 模式）。
3. `npm run typecheck && npm run i18n:check && npm run hover:check && npx vitest run && npm run build` 全绿。
4. 桌面视口 1280 / 1920 / 2560 / 3440 逐档截图检查（右栏工作台开/关两种状态、控件 bounds 不跨 pane）、手机真机验收（web-ui-checklist）。
5. CLI：`roami swarm pulse` 输出聚合五态与最近拍；错误路径复用既有 CLI 错误语义。
6. 故障注入：pulse API 不可用时看板降级显示最近快照，不阻塞主对话。

**执行建议**：Claude 编码（前端 + CLI 命令面），Codex 审查契约与 i18n。

---

## R6a · 成员退休建议

**建议标题**：`feat(swarm): 成员健康计数与自动退休建议`
**优先级**：P1｜**前置**：R2（脉搏拍承载健康计数）
**范围**：技术设计能力 5 的退休建议部分（与 R6b 可独立合入、独立验收；R6b 硬依赖本 Issue）

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/swarm_member_health.py`（拟新增；每成员一行、行数有界）
- 迁移单元：`swarm_member_health` 表（含 `rollover_generations` 列——R6b 依赖）
- 现有锚点：`dispatch/swarm_member_lifecycle.py`、`swarm_member_stop.py`、retirement 迁移 0033、前端 `swarm-members.ts`
- 新通知码 `MEMBER_RETIREMENT_SUGGESTED`（replies/notice 通道，拟新增）

**核心验收**（故障注入）：
1. 注入「成员连续 3 轮失败 / 闲置超窗」→ 建议卡出现；退休走既有 lifecycle 入口，历史/记忆/身份保留且可恢复；静默删除路径断言不存在。
2. 长跑回归：模拟 200 拍，`swarm_member_health` 行数 = 成员数（有界断言）。

**执行建议**：Codex 编码（规则与计数），Claude 审查生命周期与 UI 提示。

---

## R6b · 检查点式上下文滚动

**建议标题**：`feat(swarm): 检查点式上下文滚动与记忆归档契约`
**优先级**：P1｜**前置**：**R6a 已合入（硬依赖：`swarm_member_health.rollover_generations` 计数列）**；R2（脉搏拍）
**范围**：断点 B6 的 compact 死循环收口；技术设计能力 5 的 rollover 与留存策略部分

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/context_rollover.py`（拟新增）
- 迁移单元：`context_rollover_checkpoints` 表
- **衔接现有管线**（只读复用）：`context/projection.py:30/:47/:137/:225`、`context/maintenance.py:44/:52/:244`、`storage/context_admission.py:54`（准入守卫，不绕过）
- **留存基座（真实归档）**：`storage/runtime_retention.py`（:46 `collect_runtime_history`，只清 settled/unreferenced）；新增账本的窗口/批量/归档载体与**证据保护守卫**挂到该基座
- provider generations（迁移 0031）与 `dispatch/swarm_provider_generations.py`（新 generation 受控准备 + 原绑定 CAS）
- `RuntimePlugin.memory_backend`（`spi.py:115`）扩展通用记忆滚动归档契约（拟新增）；现有 `team.md` 滚动归档在 `internal/okr/memory-edit.go:95-114`，由 L2 插件对接新契约，框架不反向依赖 OKR
- 新通知码 `CONTEXT_COMPACT_STALLED`（拟新增）

**核心验收**（故障注入）：
1. 注入「compact 连续失败」→ 检查点重放构造摘要成功，脱离死循环；摘要 digest 与来源区间指纹绑定，来源重写/分支变更即失效。
2. 注入「成员在途执行未停稳」→ 交接被拒绝（fence 不绕过断言）；停稳并取得停止证明后才允许新 generation 接管（原绑定 CAS）。
3. 非原生执行器 → 仅摘要级交接且账本标注证据等级；不伪造完整性。
4. **留存与证据保护**：超时间窗的**未决审批 / `needs_human` 对账行 / 在用 checkpoint / 被动作或幂等键引用的证据**不被删除；冷归档可回读去重，**归档缺行不被解读为未执行**（回读不到即 `needs_human`）；重复动作仍被去重。
5. 记忆归档契约：L2 插件经 `memory_backend` 对接，`internal/okr` 现有实现不改语义；框架层无 okr 符号（arch audit 断言）。
6. `context_rollover_checkpoints` 按窗口批量归档，容量有界断言。

**执行建议**：Codex 编码（上下文/状态），Claude 审查生命周期、准入与留存守卫。

---

## R7 · 职责硬边界：审计红线扩展与文案清退

**建议标题**：`chore(quality): 持久目标账本红线与蜂群文案清退`
**优先级**：P2｜**前置**：R1–R6b 全部合入（红线收口既有能力）
**范围**：技术设计能力 7

**涉及模块**：
- `scripts/dev/quality/arch-boundary-audit.py`（新增表名红线、宿主单写者红线、「蜂群」文案红线；锚点 `main():297`、`BUSINESS_TERMS:41`、`frontend_zero_okr_violations:289`）
- `frontend/src/i18n/locales/zh-CN/swarm.ts` 等残留「蜂群」清退（20261202 评审决议）
- `agent-runtime/tests/` 增审计自测

**核心验收**：
1. 人为在 L2 注入账本表写路径 / 业务符号 → 审计失败并给出违规位置。
2. 前端 swarm/agent 目录注入 okr/蜂群字样 → 审计失败。
3. `python3 scripts/dev/quality/arch-boundary-audit.py` 在干净树上零违规；`check.sh quick` 全绿。

**执行建议**：Claude 编码（脚本与文案），独立会话验证红线真的拦得住（红/绿两态各验一次）。

---

## 排期与总验收

- **P0**：R1、R2 并行 → R3（迁移号按合入顺序自然递增，任意顺序可独立合入）。
- **P1**：R4、R6a 并行 → R6b（硬依赖 R6a）→ R5（待 R3/R4/R6a 数据就绪）。
- **P2**：R7 收口。
- **北极星总验收**：在隔离实例建立带外部动作的真实团队——Preflight 全绿进入自动运转；**零应用插件独立团队连续多日按拍运转**；重启后仍按拍运行、重复唤醒仅一个 job、撤销/完成后不再派工；人为注入 Turn 卡死 / 队列饥饿 / 会话 dormant / 审批等待 / 「外部已提交后取消」五类故障，全部经看板可诊断、自愈或一键恢复闭环；证据未闭环时恢复被阻断；执行器自述无法改变任何宿主状态。验收记录按规范落入本目录。
