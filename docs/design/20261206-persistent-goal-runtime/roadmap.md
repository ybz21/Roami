# 原子 Issue 拆解手册：持久目标外围框架

> 前置：[README](./README.md)｜[设计总览](./index.html)｜[产品设计](./product.html)｜[技术设计](./tech.html)
> 基线 `35a665ea`；**止血前置 PR #1327（open，未合入）为 R1/R2/R3 的合入前置**——若 #1327 尚未合入，先完成其评审合入，再并行推进 P0。
> 中文统一「团队」（技术标识 `swarm`）；每个 Issue 遵循 20261202 评审确立的双执行者流程（编码 + 独立只读审查，LGTM 针对 SHA）。

## 依赖图

```mermaid
flowchart LR
    P1327["PR #1327 止血前置（open）"] --> R1
    P1327 --> R2
    P1327 --> R3
    R1["R1 三层看门狗收口<br/>unknown 对账闭环"] --> R4["R4 审批接力续跑"]
    R2["R2 目标账本与脉搏拍<br/>Goal Reconciler"] --> R3["R3 自愈门禁与熔断器"]
    R2 --> R4
    R2 --> R5["R5 脉搏看板前端"]
    R3 --> R5
    R2 --> R6["R6 成员生命周期<br/>与上下文卫生"]
    R3 --> R7["R7 职责硬边界 CI 红线扩展"]
```

---

## R1 · 执行面隔离：unknown 对账闭环与显式工作区预约

**建议标题**：`feat(agent): 未知外部动作对账闭环与工作区预约落库`
**优先级**：P0｜**前置**：PR #1327 合入（承接其 turn_watchdog / workspace_reservations）
**范围**：断点 B1/B5 的收口；技术设计能力 2

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/external_action_reconciliation.py`（拟新增）
- `agent-runtime/src/roami_agent/storage/workspace_reservations.py`（拟新增）
- `agent-runtime/migrations/0044_*.sql`（拟新增两表）
- `agent-runtime/src/roami_agent/dispatch/turn_watchdog.py`（#1327 新增，`_record_stop` 后接入闭环）
- `agent-runtime/src/roami_agent/dispatch/scheduler.py`（领取/释放时写预约）
- `internal/agent/execution/journal/journal.go`、`execution.go:161 Status`（只读取证，不改语义）

**核心验收**（全部故障注入）：
1. 注入「watchdog 取消 + 原生已确认停止」→ 对账产出 `confirmed_abandoned`，同 intent 新版本允许重新入队；`confirmed_done` 场景直接消费回执不重放。
2. 注入「第二条未知输入导致 `SESSION_PROMPT_MISMATCH`」（复现根因 B1 现场）→ 对账停在 `needs_human`，生成审批卡，绝不重放。
3. 注入「调度器崩溃时持预约」→ 过期租约回收预约，同目录成员恢复领取；并发下 fence_token CAS 不出现双持有。
4. Go writer journal 释放时序回归：Python 释放占位后 Go 仍拒绝无终态接收（journal.go flock + `LAUNCH_KEY_CONFLICT`）。

**执行建议**：Codex 编码（状态机与 SQLite 事务），Claude 审查并发/恢复边界；或按现行分工 Codex 写核心、独立会话只读严审。

---

## R2 · 持久目标控制循环与五态脉搏账本

**建议标题**：`feat(swarm): 持久目标 Reconciler 与五态脉搏账本`
**优先级**：P0｜**前置**：无（可与 R1 并行；R3 依赖本 Issue 的账本表）
**范围**：技术设计能力 1 + 能力 4（账本部分）

**涉及模块**：
- `agent-runtime/migrations/0043_swarm_goal_pulse.sql`（拟新增）
- `agent-runtime/src/roami_agent/dispatch/goal_reconciler.py`（拟新增）
- `agent-runtime/src/roami_agent/storage/swarm_goal_pulse.py`（拟新增）
- 现有锚点只读复用：`storage/swarm_schedule_trigger.py:15/:51`、`storage/control_retry.py:6`、`storage/transcript_repository.py:104`、`storage/swarm_state_machine.py`、`storage/swarm_goal_checkpoint.py`

**核心验收**（故障注入）：
1. 注入 `MAIN_BUSY` 连续 12 次 → 目标进 `stalled`，无任何无限退避路径（对照 B3 的 attempts=340）。
2. 注入「账本写者与派工并发」→ 派工仍由 Scheduler/`swarm.goal.wake` 完成，Reconciler 只写账本（无双重事实源：对账断言两链路 job ID 一致）。
3. 五态迁移矩阵逐格验证：进入/退出条件、迁移写 `swarm_pulse_events`；执行器自述与 L2 请求无法改写 `state`。
4. Paused 语义与既有 `swarm_work_pause` 四态状态机共存：暂停 → Paused，恢复回位。

**执行建议**：Codex 编码；审查重点为「Reconciler 不派工」与幂等重入。

---

## R3 · 唤醒前自愈门禁与熔断器

**建议标题**：`feat(swarm): Preflight 自愈门禁、目标熔断器与一键恢复`
**优先级**：P0｜**前置**：R2（账本表）；R1（unknown 闭环供门禁检查项 4）
**范围**：断点 B3/B4 收口；技术设计能力 3

**涉及模块**：
- `agent-runtime/src/roami_agent/dispatch/preflight_gate.py`（拟新增）
- `agent-runtime/migrations/0045_swarm_recovery_attempts.sql`（拟新增）
- `agent-runtime/src/roami_agent/providers/native_revival.py:15/:57`（复用复活）
- `internal/agent/execution/provider-recovery.go`（#1327 三核实语义的 Python 侧对账登记）
- `internal/api/agent/` 与 `internal/server/agent-runtime.go`（登记 `POST /agent/swarms/:sid/recovery/run` 透传）

**核心验收**（故障注入）：
1. 注入「成员会话 dormant + tmux 退役」（B4 现场形态）→ 门禁自动复活；复活被占位冲突时登记 `swarm_recovery_attempts` 并在满足三核实后采用已完成恢复，不再十轮 `ALREADY_CLAIMED`。
2. 注入「自愈动作中途失败」→ 停在下一步前，重试幂等（同一 fence）。
3. 注入「熔断打开后重复调 recovery/run」→ 序列单飞（去重），逐项回执可审计。
4. fail-closed 断言：任一检查项不可核实 → 本拍不 Dispatch；围栏（生命周期/未知对账）永不被恢复动作清除。

**执行建议**：Codex 编码（Go/Python 双侧），独立会话复跑根因 B4 场景。

---

## R4 · 外部动作人机审批接力续跑

**建议标题**：`feat(swarm): 审批门禁精准暂停与批准后续跑`
**优先级**：P1｜**前置**：R1（不重放规则）、R2（waiting_approval 状态）
**范围**：技术设计能力 6

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/approval_gate.py`（拟新增）
- `agent-runtime/migrations/0047_approval_gate.sql`（拟新增）
- 现有锚点：`storage/action_approval.py:15`（`record_version:57` 哈希去重、`record_decision`、`record_receipt`）、`tools/action_approval.py`、`spi.py:14`
- `internal/server/agent-runtime.go`（登记 approvals decision 透传）

**核心验收**（故障注入）：
1. 注入「审批中重启 runtime」→ 重启后 intent 回 waiting_approval；已有 decision 缺 receipt → 补签续跑；两者皆缺 → 不重放，升级人工。
2. 同一 manifest 重复提交 → `record_version` 哈希去重单版本；决策绑定 `revision + sha + intent` 校验失败即拒绝。
3. 精准暂停隔离：等待审批的 delegation 不阻塞其他成员轮次（并发回归）。
4. SLA 升级：等待超阈值发结构化通知（notice_code 通道）。

**执行建议**：Claude 编码（SPI 层 + 契约），Codex 审查幂等与账本一致性。

---

## R5 · 团队健康与脉搏看板（前端 + 契约）

**建议标题**：`feat(swarm): 团队脉搏看板与诊断入口`
**优先级**：P1｜**前置**：R2、R3（契约与数据就绪）
**范围**：技术设计能力 4（UI 部分）；product.html 原型的落地

**涉及模块**：
- `frontend/src/components/swarm/SwarmPulsePanel.tsx`（拟新增）
- `frontend/src/components/swarm/useSwarmSnapshot.ts`（扩展 delta 字段）
- `frontend/src/i18n/locales/{zh-CN,en-US}/swarm.ts`（新增 key，文案用「团队」）
- `internal/server/agent-runtime.go`（登记 `GET /agent/swarms/:sid/pulse`）
- 手机档：脉搏摘要进既有团队页，详情走 `MobileSubPage` 二级页

**核心验收**：
1. 五态计数、成员脉搏、待批卡、恢复入口按原型渲染；零 emoji、SVG 图标、Roami tokens（对照 product.html）。
2. 看板只读宿主账本：无任何改状态的写入口；通知沿用 notice_code 本地化（AgentInbox 模式）。
3. `npm run typecheck && npm run i18n:check && npm run hover:check && npx vitest run && npm run build` 全绿；桌面 1280/1920 + 手机真机验收（web-ui-checklist）。
4. 故障注入：pulse API 不可用时看板降级显示最近快照，不阻塞主对话。

**执行建议**：Claude 编码（前端），Codex 审查契约与 i18n。

---

## R6 · 成员生命周期与长期上下文卫生

**建议标题**：`feat(swarm): 成员退休建议与检查点式上下文滚动`
**优先级**：P1｜**前置**：R2（脉搏拍承载健康计数）
**范围**：断点 B6 收口；技术设计能力 5

**涉及模块**：
- `agent-runtime/src/roami_agent/storage/swarm_member_health.py`、`context_rollover.py`（拟新增）
- `agent-runtime/migrations/0046_member_health.sql`（拟新增）
- 现有锚点：`dispatch/swarm_member_lifecycle.py`、`swarm_member_stop.py`、retirement 迁移 0033、`storage/context_admission.py`、provider generations（0031）
- 新通知码 `MEMBER_RETIREMENT_SUGGESTED`、`CONTEXT_COMPACT_STALLED`（replies/notice 通道）

**核心验收**（故障注入）：
1. 注入「成员连续 3 轮失败 / 闲置超窗」→ 建议卡出现；退休走既有 lifecycle 入口，历史/记忆/身份保留且可恢复；静默删除路径断言不存在。
2. 注入「compact 连续失败」→ 检查点重放构造摘要成功，脱离死循环；rollover 交接后工作项与目录身份不变。
3. rollover 代数超限 → 成员进入退休候选。
4. 长跑回归：模拟 200 拍，`swarm_member_health` 无无限增长行（留存归档策略生效）。

**执行建议**：Codex 编码（上下文/状态），Claude 审查生命周期与 UI 提示。

---

## R7 · 职责硬边界：审计红线扩展与文案清退

**建议标题**：`chore(quality): 持久目标账本红线与蜂群文案清退`
**优先级**：P2｜**前置**：R1–R6 全部合入（红线收口既有能力）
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

- **P0**：#1327 合入 → R1、R2 并行 → R3。
- **P1**：R4、R5、R6 并行推进。
- **P2**：R7 收口。
- **北极星总验收**：在隔离实例建立带外部动作的真实团队——Preflight 全绿进入自动运转；连续多日定时唤醒零人工干预；人为注入 Turn 卡死 / 队列饥饿 / 会话 dormant / 审批等待四类故障，全部经看板可诊断、自愈或一键恢复闭环；执行器自述无法改变任何宿主状态。验收记录按规范落入本目录。
