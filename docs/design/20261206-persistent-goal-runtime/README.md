# 持久目标驱动团队持续运转：外围框架架构设计（方向 1）

> **创建日期**：2026-12-06｜**基线**：origin/main `04ef7c36`（[PR #1327](https://github.com/ybz21/Roami/pull/1327) 止血已 squash 合入，其看门狗/退避/安全恢复行为均属主线）
> **评审修订**：按 Reviewer F1–F8 修订（unknown 对账证据绑定、审批四层区分、Reconciler 宿主接线、门禁检查顺序、上下文管线衔接、Issue 拆分与迁移纪律、原型令牌与交互接线）。
> **上游设计**：[团队与 Agent 框架目标架构](../20261202-swarm-longevity-review/architecture.md)｜[根因取证报告](./root-cause.md)（原稿 `/tmp/roami-stop-bleeding/root-cause.md`，已收档）
> **目标**：让一个目标驱动的团队（swarm，中文统一「团队」）7×24 自动稳定运转——不需要人盯着，也不需要 LLM「自觉」。

---

## 1. 一句话结论

#1327 止血解决了「卡死时没人知道、没人拦、没人喊人」；但**团队持久运转缺的不是某个修复，而是一层外围框架**：宿主（L0）与通用团队引擎（L1）必须自己持有「目标 → 脉搏 → 熔断 → 审批接力 → 成员卫生」的控制循环，把「推进目标」的责任从 LLM 自觉挪到宿主强制。本设计给出这套外围框架的完整架构、交互原型与原子 Issue 拆解。

## 2. 线上 6 大实证断点

证据源为 `/tmp/roami-stop-bleeding/root-cause.md`（2026-12-06 CST，只读 SQLite 与 journal）。PR #1327 先控制 B1–B4 的影响，后续 PR 收口 B4–B6。

| # | 断点 | 现场证据 | 状态 |
| --- | --- | --- | --- |
| B1 | **Main Turn 无界占用**：Turn `14aabf6d…` 13:39 起 running，13:51 后无任何事件，无独立 deadline；`NativeConversation._stream` 对 unknown 态持续轮询永不收敛，第二条未知 2 字符输入使 prompt 绑定错位（`SESSION_PROMPT_MISMATCH`） | lifecycle `state=unknown`、receipt 停在 submitting、无 `result.json` | **已合入**：Turn 无进展 10min / 墙钟 60min 看门狗（`dispatch/turn_watchdog.py:13-14/:114`） |
| B2 | **成员队列饥饿**：4 个 `task.run` 入队 6 分钟 queued/attempts=0，四成员与 Main canonical directory 全部相同，同目录互斥静默排队，无任何告警 | 13:45–13:51 四笔 queued，任务运行态计数 0 | **已合入**：首领等待 5min 告警（`swarm_recovery_watchdog.py:9/:132`）+ `workspace_reservations` 阻塞摘要（`workspace_queue.py:40`） |
| B3 | **计划唤醒空转**：`8847bd57` 累计 attempts=340，`defer_control` 仅 64s 封顶、无次数/时间上限、无阻断事件 | `MAIN_BUSY` 反复回退 340 次 | **已合入**：1s 起指数退避至 5min，第 12 次熔断（`swarm_schedule_trigger.py:14-15/:83-98`） |
| B4 | **恢复占位永久冲突**：十轮恢复 5×`SESSION_TARGET_NOT_FOUND` + 4×`ALREADY_CLAIMED`；`automaticRecoverySpec` 整份等值比较，无法走安全未提交重试 | generation 10 占位 vs generation 11 已成功恢复 | **已收口**（#1342）。Preflight 先查证据，再复用已确认的恢复占位，人工触发按团队单飞。 |
| B5 | **未知外部动作无对账闭环**：watchdog 取消后 `tool_calls.state='unknown'`、Go writer journal 仍指向原生 launch、无 result 的 turn 永久悬挂；回执消费与否只认观察凭证，unknown 动作既不能重放也不能确认放弃 | `_record_stop` 只置 unknown 不闭环；release 须 Go 以已知终态再放行 | **已收口**（#1339、#1342、#1343）。逐动作证据绑定、恢复证据门禁与可信审批接力一并生效。 |
| B6 | **长期上下文与成员卫生缺失**：25 天存活团队 14 成员全 active 无退休、单成员 57 轮、`context.compact` 失败 46 次、`events` 69,296 行无归档治理 | [20261202 评审](../20261202-swarm-longevity-review/README.md)线上实证 | **已收口**（#1340、#1341、#1344）。脉搏展示退休建议，检查点滚动和有界归档保留活跃证据。 |

## 3. 设计文档

| 文档 | 内容 |
| --- | --- |
| [设计总览（index.html）](./index.html) | L0 宿主 / L1 持久目标与团队控制面 / L2 项目应用层三层架构图，「Preflight → Auto-Heal → Dispatch → Observe → Circuit-Break / Approval Handoff」控制循环图 |
| [产品设计与交互原型（product.html）](./product.html) | 「立项与编队 → 自动搭建 → 7×24 脉搏运转 → 异常熔断/一键诊断恢复 → 人机审批接力续跑 → 成员退休卫生」完整用户旅程；桌面 + 手机两档「团队健康与脉搏看板」可交互原型 |
| [技术实现设计（tech.html）](./tech.html) | 7 大外围框架能力的数据结构、SQLite Schema 演进（迁移号按合入顺序分配，不预占跳号）、状态机、fail-closed 围栏与 API/CLI 契约，逐一锚定现行代码（路径:行号 + 符号名实测） |
| [原子 Issue 拆解手册（roadmap.md）](./roadmap.md) | P0/P1/P2 共 8 个高内聚原子 Issue（评审后由 7 拆分：预约并入 R3、R6 拆 a/b）：依赖、模块范围、实现归属、验收标准（含故障注入）与双执行者建议；迁移号按合入顺序分配，不预占跳号 |

## 4. 七大外围框架能力（映射断点）

1. **持久目标控制循环**（Goal Reconciler & Pulse Cadence）— 单一事实源的目标账本，周期性「对账而非续跑」。
2. **执行面隔离与三层看门狗** — 租约存活（L0）、业务进展（L1）、原生停止证明（L0/L1 边界）分层，承接 #1327 的前两层并把「unknown」变成可闭环状态。
3. **唤醒前自愈门禁与熔断器** — Preflight Auto-Heal Gate + Circuit Breaker + 一键恢复动作，fail-closed；检查顺序先证据后复活（unknown ≠ missing）。
4. **通用目标健康与脉搏账本** — Healthy / Degraded / Stalled / WaitingApproval / Paused 五态投影（聚合优先级显式定义），只由宿主写，UI 只读。
5. **成员生命周期与长期上下文卫生** — 闲置/长期失败自动建议退休归档，Checkpointed Context Rollover 衔接现有 context 管线防 compact 死循环。
6. **通用外部动作人机审批接力续跑** — Agent 审查 / 人类授权 / 宿主 handoff / 外部执行结果四层证据严格区分，批准后重派执行棒。
7. **L0/L1 vs L2 职责硬边界** — 通用强制保障 vs `.roami/okr/` 项目自治，永久 CI 红线（`arch-boundary-audit.py` 扩展）。

能力 → 断点覆盖：能力 2→B1/B5，能力 3→B3/B4，能力 4→B6，能力 5→B6，能力 6→B5，能力 1→全部（脉搏驱动），能力 7→长期护栏。

## 5. 八个原子 Issue 的落地记录

| Issue | 合入或交付 | 已落地 |
| --- | --- | --- |
| R1 #1329 | #1339 · `e17068fe` | 按外部动作与执行证据对账。未知结果进入人工处置，恢复时沿用原幂等绑定。迁移 0045。 |
| R2 #1330 | #1338 · `84c6a863` | 持久目标账本、脉搏调度、窗口去重和恢复接线。迁移 0043。 |
| R3 #1331 | #1342 · `5c677cb1` | 唤醒前证据门禁、熔断、一键恢复和带围栏的工作区预约。迁移 0047。 |
| R4 #1332 | #1343 · `47b3459a` | 可信人类审批、版本绑定的执行领取和证据门重派。迁移 0048。 |
| R5 #1333 | #1344 · `75bd892e` | 团队脉搏的只读接口、桌面与手机看板及 `roami swarm pulse`。 |
| R6a #1334 | #1340 · `c17a2566` | 成员健康计数、退休建议和恢复后的计数重置。迁移 0044。 |
| R6b #1335 | #1341 · `0c07a74f` | 检查点式上下文滚动、失败回放和有界归档。迁移 0046。 |
| R7 #1336 | #1345 · `de21525f` | 审计覆盖 11 张账本表、宿主单写者和团队文案。存量账本 SQL 收拢到 storage，保留原事务。隔离注入验证红态，真实仓库验证绿态。 |

R1–R7 已合入，Schema 为 v48。R7 的自动化验收位于 [test_persistent_goal_redlines.py](../../../agent-runtime/tests/test_persistent_goal_redlines.py)，终端截图保存在 `/tmp/roami-r7-1336/validation-r7-1336.png`。

## 6. 验收证据

- [北极星总验收报告](./acceptance.md)记录 S1–S6、隔离全栈验证与联调加固。
- HTML 渲染截图（CDP 设备模拟，桌面 1440 + 手机 390 视口）：`/tmp/roami-persistent-goal-design/`（不入库）。
- CDP 交互断言（`render-check.json`）：批准 / 驳回（必填原因）/ 暂停恢复 / 熔断入口 / 恢复失败重试 / 聚合优先级（降级+待批并存、恢复后仍有待批）/ 退休恢复 / 手机两端同源，六视口组合零横向溢出。
- **零业务耦合口径**：原型的成员名与动作名全部为通用名称（`main/writer/reviewer/operator/analyst`、`external_action.commit`），不含渠道或宣传业务；`OKR` / 「蜂群」字样只出现在 L2 职责边界与 CI 红线说明中，L1 数据、接口与原型均无业务符号。
- 相对链接、HTML 语法、零 emoji、零业务耦合检查与 `arch-boundary-audit.py`、`check.sh quick` 结果见提交说明。

### R6b 实施与验证

- 压缩前为成员保存来源区间。连续两次失败后，宿主从同一版本的来源构造有界摘录，并通过消息页和通知发件箱提醒。摘录仅作历史参考。
- 使用 `roami swarm member rollover SWARM_ID MEMBER_ID --file rollover.json` 切换暂停执行后的成员会话。命令帮助列出原任务修订、原执行轮次、成员代次和新会话准备键。CLI 原生执行器使用已绑定的转录尾部。其他支持持久会话的执行器只交接已确认停止的执行摘要。
- 热账本保留 30 天，每类每次最多归档 128 行。冷归档保存原键与原行。需要人工对账、待审或仍被引用的证据保留在热账本。
- 故障注入见 `agent-runtime/tests/test_context_rollover.py` 和 `agent-runtime/tests/test_swarm_context_rollover.py`。本地命令日志与桌面、安卓通知截图保存在 `/tmp/roami-r6b-1335/`。

### R5 实施与验证（#1333）

- `GET /agent/swarms/:sid/pulse` 在现有 Owner 和团队范围内读取 Schema v48。返回聚合状态、目标拍次和到期时间、成员健康、审批卡及恢复诊断。五态依次为 `paused`、`stalled`、`waiting_approval`、`degraded`、`healthy`。新拍在既有事件中保留宿主观察到的成员状态，旧事件继续显示目标历史。
- `roami swarm pulse SWARM_ID` 和 `--json` 使用同一份快照。桌面在团队右侧工作区打开脉搏，手机从团队摘要进入二级页。独立读取失败时保留已知脉搏，主对话继续工作。审批、恢复和成员生命周期沿用各自的宿主接口及版本检查。
- 隔离实例用 Firefox 在 1280、1920、2560、3440 CSS px 检查右栏开关、内容区尺寸与鼠标命中。注入脉搏接口 503 后保留历史并切换到 Main。用真实点击核对带原因驳回、退休、恢复成员和诊断回执，并检查中英文界面。隔离实例缺少模型配置，诊断在路由检查安全阻断。Redmi Note 8 上用 Chrome 实测摘要、详情滚动、标题栏返回、系统返回和底栏导航。真机使用 USB 反向转发连接隔离 HTTPS 服务。
- CLI 原始输出、门禁日志、浏览器断言与三张验收截图保存在 `/tmp/roami-r5-1333/`。
