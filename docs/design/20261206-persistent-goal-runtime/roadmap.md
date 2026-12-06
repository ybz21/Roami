# 原子 Issue 拆解手册：持久目标外围框架

> 前置：[README](./README.md)｜[设计总览](./index.html)｜[产品设计](./product.html)｜[技术设计](./tech.html)
> 基线 origin/main `04ef7c36`（止血 PR #1327 **已合入 main**，其行为属主线，不再单列前置）。
> 中文统一「团队」（技术标识 `swarm`）；每个 Issue 遵循 20261202 评审确立的双执行者流程（编码 + 独立只读审查，LGTM 针对 SHA）。
> **迁移纪律**：每个 Issue 携带一个迁移单元（可含多表），合入时取 `storage/migrations.py` 下一个可用版本号——**不预占跳号**，保证任意单独合入顺序下 `upgrade_schema` 链连续。

## 依赖图（与正文一致）

```mermaid
flowchart LR
    R1["R1 unknown 对账闭环"]
    R2["R2 目标账本与<br/>Reconciler 宿主接线"]
    R3["R3 门禁·熔断·一键恢复<br/>+ 工作区预约落库"]
    R4["R4 审批接力续跑<br/>（人类授权契约）"]
    R5["R5 脉搏看板前端"]
    R6a["R6a 成员退休建议"]
    R6b["R6b 检查点式上下文滚动"]
    R7["R7 职责硬边界 CI 红线扩展"]
    R1 --> R3
    R1 --> R4
    R2 --> R3
    R2 --> R4
    R2 --> R5
    R2 --> R6a
    R2 --> R6b
    R3 --> R4
    R3 --> R5
    R4 --> R5
    R6a --> R5
    R1 --> R7
    R2 --> R7
    R3 --> R7
    R4 --> R7
    R5 --> R7
    R6a --> R7
    R6b --> R7
```

拆分说明：原 R1 的「unknown 对账」与「工作区预约」是可分离故障域——预约落库并入 R3（门禁的直接前置，随 R3 独立验收）；R6 拆为 R6a（退休建议）与 R6b（上下文滚动）两个独立验收工作项。共 8 个 Issue。

---

## R1 · unknown 外部动作对账闭环

**建议标题**：`feat(agent): 未知外部动作证据绑定对账闭环`
**优先级**：P0｜**前置**：无（#1327 已在主线）
**范围**：断点 B1/B5 的 unknown 收口；技术设计能力 2 的对账部分

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/external_action_reconciliation.py`（拟新增）
- 迁移单元：`tool_call_reconciliations` 表（合入时分配版本号）
- `agent-runtime/src/roami_agent/dispatch/turn_watchdog.py:88`（`_record_stop` 后接入闭环）
- 读取证据（只读）：`internal/agent/execution/record/receipt.go`（`record.Status` 内嵌 `Receipt`）、`execution.go:161 Status()`、`session-lifecycle.go:106 markSessionUnknown`、`providers/native_conversation.py:307 stopped()`

**核心验收**（全部故障注入）：
1. 注入「watchdog 取消 + nativeStop=confirmed」→ **必须 `needs_human`**（停止≠未执行；#1327 `stopped()` 只核 inputStopped/outcomeKnown），生成审批卡，绝不重放。
2. 注入「外部已提交后进程取消」（反例）→ 必须 `needs_human`，禁止任何路径判为未提交。
3. 注入「launch 从未提交 + tool call 无原生痕迹」→ `confirmed_not_submitted`，同 intent 新版本允许重新入队；「tool call 有明确结果记录」→ `confirmed_done` 按已执行消费。
4. 注入「第二条未知输入导致 `SESSION_PROMPT_MISMATCH`」（复现根因 B1 现场）→ `needs_human`；人工批准只能决定处置并留审计，不能改判事实。
5. 证据元组 `(owner, launch_key, prompt_id, tool_call_id, intent_id, revision, hash)` 完整落库；launch 级证据不能外推为逐动作结论（单测断言）。

**执行建议**：Codex 编码（证据绑定与 SQLite 事务），Claude 审查证据语义；或按现行分工 Codex 写核心、独立会话只读严审。

---

## R2 · 持久目标控制循环：账本与宿主接线

**建议标题**：`feat(swarm): 持久目标 Reconciler、脉搏账本与调度接线`
**优先级**：P0｜**前置**：无（可与 R1 并行）
**范围**：技术设计能力 1 全部 + 能力 4（账本部分）

**涉及模块**：
- `agent-runtime/src/roami_agent/dispatch/goal_reconciler.py`、`storage/swarm_goal_pulse.py`（拟新增）
- 迁移单元：`swarm_goal_pulse` / `swarm_pulse_events` 表（含唯一约束与索引）
- **接线**（关键交付）：`RuntimePlugin.control_jobs`（`spi.py:123`）注册 `swarm.goal.pulse` 控制 job；`dispatch/scheduler.py:81/:291/:303/:476` 的既有控制 job 机制承载；`recover_leases()`（:90）内补漏拍；派工复用 `queue_schedule_trigger`（`spi.py:24`）与既有 `ScheduleTrigger` marker（`spi.py:98`），不构造项目 marker
- 现有锚点只读复用：`storage/swarm_schedule_trigger.py:16/:53`、`storage/transcript_repository.py:104`、`storage/swarm_state_machine.py:46`、`storage/swarm_goal_checkpoint.py:362`

**核心验收**（故障注入）：
1. 注入 `MAIN_BUSY` 连续 12 次 → 目标进 `stalled`，无任何无限退避路径。
2. 重启 runtime → 到期目标补队恰好一拍（漏多拍只补一拍）；同一 due 窗口重复触发只产生一个 job（dedupe 断言）。
3. 派工仍由 Scheduler/`swarm.goal.wake` 完成，Reconciler 只写账本（对账断言两链路 job ID 一致，无双重事实源）。
4. 注入「delegation 撤销 / 目标完成 / 归档 / 来源哈希变更」→ 派工前 `current_delegation`/`source_digest` 重验拦截，不再派工。
5. 五态迁移矩阵逐格验证；执行器自述与 L2 请求无法改写 `state`（单写者断言）；Paused 与 `swarm_work_pause` 四态共存。

**执行建议**：Codex 编码；审查重点为「Reconciler 不派工」「marker 来源」与幂等重入。

---

## R3 · Preflight 门禁、熔断器、一键恢复与工作区预约落库

**建议标题**：`feat(swarm): Preflight 自愈门禁、目标熔断器与工作区预约`
**优先级**：P0｜**前置**：R2（账本）、R1（unknown 闭环供检查项 1）
**范围**：断点 B3/B4 收口 + 同目录互斥落库；技术设计能力 3 + 能力 2 的预约部分

**涉及模块**：
- `agent-runtime/src/roami_agent/dispatch/preflight_gate.py`（拟新增）
- 迁移单元：`swarm_recovery_attempts`、`workspace_reservations` 表
- `agent-runtime/src/roami_agent/dispatch/scheduler.py`（领取/释放写预约；`workspace_reservations()` :40 改为读表 + 内存缓存）
- `agent-runtime/src/roami_agent/providers/native_revival.py`（仅对已证明 missing 且 `assert_revival_safe` 前提满足的会话复活）
- `agent-runtime/src/roami_agent/server/swarm_routes.py`（`POST /agent/swarms/:sid/recovery/run` handler，拟新增）+ `internal/server/agent-runtime.go` 透传登记
- gateway 路由预检契约（拟新增，三层：读配置/缓存验证/实际准入——**不得**以 `internal/api/agent/agent_capabilities.go:102`（仅本地帮助文档）作为可达性依据）

**核心验收**（故障注入）：
1. 注入「成员会话 dormant + tmux 退役」（B4 现场形态）→ 确认 missing 后自动复活；占位冲突时登记 `swarm_recovery_attempts`，三核实通过后采用已完成恢复，不再十轮 `ALREADY_CLAIMED`。
2. 注入「unknown 态会话」→ 门禁先走对账，**不**直接 `prepare_revival`（unknown ≠ missing 断言）。
3. 注入「自愈动作中途失败」→ 停在下一步前，重试幂等（同一 fence）。
4. 注入「熔断打开后重复调 recovery/run」→ 序列单飞（去重），逐项回执可审计。
5. 注入「调度器崩溃时持预约」→ 过期租约回收预约，同目录成员恢复领取；并发下 fence_token CAS 不出现双持有。
6. fail-closed 断言：任一检查项不可核实 → 本拍不 Dispatch；围栏永不被恢复动作清除。
7. gateway 预检三层分别有回执；「实际准入」失败 → 不派工。

**执行建议**：Codex 编码（Go/Python 双侧），独立会话复跑根因 B4 场景。

---

## R4 · 外部动作人机审批接力续跑（人类授权契约）

**建议标题**：`feat(swarm): 人类审批门禁、精准暂停与批准后重派执行棒`
**优先级**：P1｜**前置**：R1（不重放与对账证据）、R2（waiting_approval 投影）、R3（恢复占位）
**范围**：技术设计能力 6 全部

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/approval_gate.py`（拟新增：人类决策契约，owner 鉴权 + `base_version_id` 版本 CAS + 审计）
- 迁移单元：`approval_gate_events` 表 + `action_intents` 扩列（pause_scope/resume_run）
- **实现归属**：Python handler 注册于 `roami_agent/server/swarm_routes.py`（owner 鉴权沿用 `server/http.py`），Go `agent-runtime.go` 仅透传
- 现有锚点（保持语义不变）：`storage/action_approval.py:105 record_decision`（Agent 独立审查，不复用为人类 API）、`:138 record_receipt`（通用命令幂等收据）、`:57 record_version`（哈希去重）、`:49 latest()`、`coordinator/action_approval.py:448 handoffId`（宿主移交凭证）
- `tools/action_approval.py`、`spi.py:14` 导出

**核心验收**（故障注入，覆盖评审要求的四个场景 + 两个伪造场景）：
1. 「批准后未执行」重启 → 以批准为授权**重派执行棒**（新 run），回执只能来自执行证据；断言无任何补签 receipt 路径。
2. 「外部已执行但结果落库前崩溃」→ 走 R1 对账：有证据 `confirmed_done` 按已执行消费，无证据 `needs_human`，绝不重放。
3. 「驳回后重启」→ 保持 rejected，原因进收件箱，无 receipt。
4. 「旧版本批准」→ `base_version_id` != latest 即拒绝（版本 CAS 单测）；「跨 owner 伪造」→ 身份校验拒绝并写审计。
5. 精准暂停隔离：等待审批的 delegation 不阻塞其他成员轮次（并发回归）；SLA 超时升级通知。
6. Agent 独立审查链路回归：`record_decision` 原签名与 proof 校验行为不变。

**执行建议**：Claude 编码（SPI 层 + 契约），Codex 审查幂等、CAS 与账本一致性。

---

## R5 · 团队健康与脉搏看板（前端 + 契约）

**建议标题**：`feat(swarm): 团队脉搏看板与诊断入口`
**优先级**：P1｜**前置**：R2、R3（契约与数据）、**R4**（待批卡数据）、**R6a**（退休建议卡数据）——此前版本漏声明
**范围**：技术设计能力 4（UI 部分）；product.html 原型的落地

**涉及模块**：
- `frontend/src/components/swarm/SwarmPulsePanel.tsx`（拟新增）
- `frontend/src/components/swarm/useSwarmSnapshot.ts`（扩展 delta 字段）
- `frontend/src/i18n/locales/{zh-CN,en-US}/swarm.ts`（新增 key，文案用「团队」）
- **实现归属**：Python `roami_agent/server/swarm_routes.py` 的 `GET /agent/swarms/:sid/pulse` handler（拟新增）+ Go `agent-runtime.go` 透传登记
- 手机档：脉搏摘要进既有团队页，详情走 `MobileSubPage` 二级页

**核心验收**：
1. 聚合五态（含评审定义的聚合优先级）、成员脉搏、待批卡、恢复入口按原型渲染；零 emoji、SVG 图标、Roami tokens。
2. 看板只读宿主账本：无任何改状态的写入口；通知沿用 notice_code 本地化（AgentInbox 模式）。
3. `npm run typecheck && npm run i18n:check && npm run hover:check && npx vitest run && npm run build` 全绿。
4. 桌面视口 1280 / 1920 / 2560 / 3440 逐档截图检查（右栏工作台开/关两种状态）、手机真机验收（web-ui-checklist）。
5. 故障注入：pulse API 不可用时看板降级显示最近快照，不阻塞主对话。

**执行建议**：Claude 编码（前端），Codex 审查契约与 i18n。

---

## R6a · 成员退休建议

**建议标题**：`feat(swarm): 成员健康计数与自动退休建议`
**优先级**：P1｜**前置**：R2（脉搏拍承载健康计数）
**范围**：技术设计能力 5 的退休建议部分（与 R6b 可独立合入、独立验收）

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/swarm_member_health.py`（拟新增；每成员一行、行数有界）
- 迁移单元：`swarm_member_health` 表
- 现有锚点：`dispatch/swarm_member_lifecycle.py`、`swarm_member_stop.py`、retirement 迁移 0033、前端 `swarm-members.ts`
- 新通知码 `MEMBER_RETIREMENT_SUGGESTED`（replies/notice 通道，拟新增）

**核心验收**（故障注入）：
1. 注入「成员连续 3 轮失败 / 闲置超窗」→ 建议卡出现；退休走既有 lifecycle 入口，历史/记忆/身份保留且可恢复；静默删除路径断言不存在。
2. 长跑回归：模拟 200 拍，`swarm_member_health` 行数 = 成员数（有界断言），归档策略对事件类新账本生效。

**执行建议**：Codex 编码（规则与计数），Claude 审查生命周期与 UI 提示。

---

## R6b · 检查点式上下文滚动

**建议标题**：`feat(swarm): 检查点式上下文滚动与记忆归档契约`
**优先级**：P1｜**前置**：R2（脉搏拍）；建议在 R6a 后合入（复用 rollover_generations 计数）
**范围**：断点 B6 的 compact 死循环收口；技术设计能力 5 的 rollover 部分

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/context_rollover.py`（拟新增）
- 迁移单元：`context_rollover_checkpoints` 表
- **衔接现有管线**（只读复用）：`context/projection.py:30/:47/:137/:225`（fingerprint / projection_policy / model_messages / 压缩器）、`context/maintenance.py:44/:52/:244`、`context/retention_policy.py`、`storage/context_admission.py:54`（准入守卫，不绕过）
- provider generations（迁移 0031）与 `dispatch/swarm_provider_generations.py`（新 generation 受控准备 + 原绑定 CAS）
- `RuntimePlugin.memory_backend`（`spi.py:115`）扩展通用记忆滚动归档契约（拟新增）；现有 `team.md` 滚动归档在 `internal/okr/memory-edit.go:95-114`，由 L2 插件对接新契约，框架不反向依赖 OKR
- 新通知码 `CONTEXT_COMPACT_STALLED`（拟新增）

**核心验收**（故障注入）：
1. 注入「compact 连续失败」→ 检查点重放构造摘要成功，脱离死循环；摘要 digest 与来源区间指纹绑定，来源重写/分支变更即失效。
2. 注入「成员在途执行未停稳」→ 交接被拒绝（fence 不绕过断言）；停稳并取得停止证明后才允许新 generation 接管（原绑定 CAS）。
3. 非原生执行器 → 仅摘要级交接且账本标注证据等级；不伪造完整性。
4. 记忆归档契约：L2 插件经 `memory_backend` 对接，`internal/okr` 现有实现不改语义；框架层无 okr 符号（arch audit 断言）。
5. `context_rollover_checkpoints` 按时间窗归档，有界留存断言。

**执行建议**：Codex 编码（上下文/状态），Claude 审查生命周期与准入边界。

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
- **P1**：R4、R6a、R6b 并行；R5 在 R3/R4/R6a 数据就绪后推进。
- **P2**：R7 收口。
- **北极星总验收**：在隔离实例建立带外部动作的真实团队——Preflight 全绿进入自动运转；连续多日定时唤醒零人工干预；重启后仍按拍运行、重复唤醒仅一个 job、撤销/完成后不再派工；人为注入 Turn 卡死 / 队列饥饿 / 会话 dormant / 审批等待 / 「外部已提交后取消」五类故障，全部经看板可诊断、自愈或一键恢复闭环；执行器自述无法改变任何宿主状态。验收记录按规范落入本目录。
