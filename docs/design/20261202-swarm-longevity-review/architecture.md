# 团队（Swarm）与 Agent 框架目标架构及双 Codex 交付体系

> **创建日期**：2026-12-03（基线 `c6d0092f` + 首轮边界整改 W-00）
> **配套文档**：[目录入口](./README.md)｜[综合评审报告](./report.md)｜[分阶段工作计划与 Issue 拆分](./remediation-plan.md)
> **总追踪 Issue**：[#1287](https://github.com/ybz21/Roami/issues/1287)

---

## 1. 领域定义与中文术语统一（`swarm` = 「团队」）

代码与 CLI 协议继续沿用 `swarm` 作为稳定技术标识符（路由 `/v1/swarms`、命令 `roami swarm`、表前缀 `swarm_*`），**但在所有产品界面、中文文案、提示词、设计文档与 Issue 描述中，`swarm` 的唯一中文含义统一为「团队」**，全面清退旧文档与 i18n 中残留的「蜂群」说法（如 `frontend/src/i18n/locales/zh-CN/swarm.ts:30-31` 的「新建蜂群 / 没有独立蜂群」统一改为「新建团队 / 没有独立团队」）。

| 英文技术标识 | 规范中文含义 | 职责边界 |
| --- | --- | --- |
| `Swarm` | **团队** | 由 1 名团队负责人协调多名长期成员围绕目标协作的受管单元 |
| `Standalone Swarm` | **独立团队** | 不依附任何项目或 OKR、可随时独立创建和运行的通用团队（`scope_kind = NULL`） |
| `Scoped Swarm` | **项目团队** | 绑定不透明 `(scope_kind, scope_id)` 的团队（如某 OKR 项目挂载的团队）；框架不感知 `scope_kind` 的具体业务 |
| `Main / Leader` | **团队负责人** | 负责规划、派工、独立验收与下一轮决策的主对话；不再在通用文案中写死「本 OKR 的负责人」 |
| `Member` | **团队成员** | 拥有稳定身份、长期目录、执行器与模型代际的协作角色（区别于单次执行轮次） |
| `Work Item` | **工作项** | 团队计划中的任务节点与依赖关系 |
| `Round` | **执行轮次** | 成员对工作项的一次实际受管执行（绑定 `taskId` + `revision` + `runId`） |
| `Receipt` | **可信回执** | 由宿主签发并校验的不可篡改执行结果与消费观察凭证（Executor 自述永不覆盖宿主回执） |
| `Inbox / Handoff` | **团队收件箱 / 交接** | 成员提问（`question`）、阻塞（`blocker`）、交接（`handoff`）与回复（`reply`）的结构化通道 |
| `Retired Member` | **已退休成员** | 软停用但保留历史、记忆与身份的成员，支持在 UI 中查看并一键恢复 |

---

## 2. 四层目标系统架构（严格「Agent 框架零 OKR」）

```mermaid
flowchart TB
    subgraph L3["L3 · 前端工作台（frontend/src）"]
        UI_Core["通用团队与 Agent UI（零 OKR）<br/>• 独立团队路由与 /okr 解耦<br/>• useSwarmSnapshot 切页保活 + SSE 合并<br/>• 群聊全协议字段渲染 + 成员增删/退休恢复 + 模型闭环<br/>• view-state.tsx 统一草稿与导航态"]
        UI_OKR["OKR 产品工作台（projects/okr）<br/>• 通过通用扩展槽位接入 Agent 对话与通知<br/>• 去除宣传模板硬编码"]
    end

    subgraph L2["L2 · 通用 OKR 扩展层（--application 按需装配，禁连框架内部表，不含具体行业发布代码）"]
        App_OKR["roami_okr + Go internal/okr<br/>• 通用 OKR 生命周期：建立 → 搭建 → Preflight 自检 → 自动运转<br/>• 按需读 evidence/<id>.json（破 32 MiB 墙）+ team.md 自动滚动归档<br/>• 操作回执防 history 碰撞 + 单项目采集隔离"]
        Proj_Biz["具体项目自己的业务资产（留在项目仓库 .roami/okr/，绝不放进 agent-runtime/src/）<br/>• 例：「Roami宣传」项目自持 X / B站发布 Skill、媒体审校、取数 Connector、日程<br/>• 原 agent-runtime/src/roami_publication（24 文件/2,975 行）彻底移出并下沉至此"]
    end

    subgraph L1["L1 · 通用 Agent & 团队引擎（roami_agent — 严格零 OKR / 零社媒 / 零 daily）"]
        SPI["6 个窄 SPI（roami_agent.spi）<br/>RuntimePlugin | ScopeProvider | MessageContextCodec<br/>ToolAdmissionHook | ScheduleTrigger | ActionApprovalLedger"]
        TeamEngine["团队（Swarm）核心引擎<br/>• 不透明 (scope_kind, scope_id) 作用域<br/>• 统一状态机（轮次 + 回执 + 交接合一）<br/>• pause 状态机（pausing→paused→resuming→done）<br/>• 看门狗 SLA（waiting_user/死批次/超时升级）<br/>• 上下文按需证据重载 & 无 livelock 压缩"]
        Sched["租约式持久化调度器（Lease Scheduler）<br/>• jobs.lease_owner/until/epoch（SIGTERM 不标 failed）<br/>• 异常隔离监督 + 指数退避 + 有界重试上限<br/>• 读写连接分离 + 8 组高频索引 + 留存归档 GC"]
        Auth["本地凭证鉴权网关<br/>• per-run / per-role 签发凭证，防成员伪造 human/同行"]
    end

    subgraph L0["L0 · Go 宿主页与原生执行底座（internal/session + internal/agent/execution + roami-term）"]
        Host["• native roami-term PTY 宿主 & 受控工作区隔离<br/>• 有界超时 launch + 可中断文件锁<br/>• Claude/Codex 增量尾读 Transcript（破 64 MiB 断崖）<br/>• 仅代理通用 Agent/团队 API（移出 retry-daily）"]
    end

    UI_Core --> Auth
    UI_OKR --> App_OKR
    UI_OKR -.扩展槽位.-> UI_Core
    App_OKR -->|仅依赖公开 SPI| SPI
    Proj_Biz -->|调用通用工具 + ActionApprovalLedger| App_OKR
    SPI --> TeamEngine
    TeamEngine --> Sched
    TeamEngine --> Host
    Sched --> Host
```

### 2.1 L1 团队引擎与调度器关键设计决策

1. **租约式停机与崩溃恢复（替代 `CancelledError -> failed`）**：
   - 所有长期运行 job 持 `lease_owner` + `lease_until_ms` + `lease_epoch`；
   - `SIGTERM` 优雅停机仅释放租约或保留可恢复态，永不覆写 `state='failed'`；启动恢复统一收编过期租约与 `tasks.state='verifying'`；
   - `Scheduler.run()` 与全部后台监控循环使用全异常隔离边界 + 指数退避告警，避免单次 `SQLITE_BUSY` 静默杀停调度器。
2. **统一团队状态机与消费凭证对账（终结回执丢失与 409 停摆）**：
   - 轮次、回执、收件箱交接以统一状态流转管理；
   - 回执是否消费**唯一以 `swarm_result_observations` 为准**——若批次已冻结但原团队负责人在写观察凭证前中断，宿主按回执 ID 重新投递给原负责人，不重复执行外部未知动作；
   - `swarm.work.pause` 改为显式四态状态机（`pausing → paused → resuming → done`），任何单目标失败均可安全幂等重试；
   - 补齐后台看门狗（Watchdog）：对超 SLA 的 `waiting_user`、`dispatch_error`、死批次回执与停滞运行态自动对账、重投或升级给用户。
3. **长跑性能与存储治理**：
   - SQLite 补齐 8 组高频索引（`events`、`jobs`、`turns`、`tasks`、`tool_calls`、`swarm_coordination_batches`），分离只读查询与写事务，消除空闲 10Hz/1Hz 无效 fsync；
   - SSE 按 `swarm_id` 合并计算并推送增量/分页快照，解除 8MB 响应上限；
   - Claude/Codex 会话 transcript 改为增量尾读，彻底破除 64 MiB 静默断崖；
   - 新增历史记录留存归档任务（`events`/`jobs`/`swarm_*`）与 `SwarmPlans.locks` 清理。
4. **严格「零 OKR」与 6 个窄 SPI**：
   - `roami_agent` 不含任何 `okr`、`bilibili`、`x_channel`、`reviewedPublications`、`daily-operations` 符号与表约束；
   - 错放在 `roami_okr/` 的 11 个通用框架模块（`main_execution`、`main_model_selection`、`native_main*`、`settled_route_recovery` 等）归位 `roami_agent/`；
   - `roami_okr` 与 `roami_publication` 仅通过 `roami_agent.spi` 6 个窄接口装配，禁止触碰 `roami_agent.{storage,dispatch,server}.*`，由 `arch-boundary-audit.py` 在 CI 强制拦截。

### 2.2 L2 OKR 通用层与具体项目业务下沉（彻底移出 `roami_publication`）

- **`agent-runtime/src/roami_publication/`（24 文件、2,975 行）必须彻底移出 `agent-runtime/src/`**（见 [#1300](https://github.com/ybz21/Roami/issues/1300)）：线上 `swarm_publication_items` 仅存 16 条（13 条 X、3 条 B站），全属于「Roami宣传」这一个具体 OKR 的业务。将 X/B站 API、社媒域白名单、中文正则、图文/视频审校下沉为项目自带的 `.roami/okr/skills/` 与 `connectors/`，框架侧只保留通用的无渠道 `ActionApprovalLedger`（不可变版本哈希 + 独立确认 + 幂等回执）与可选媒体读取工具；历史 16 条记录只读保留不破坏。
- **「建立 OKR → 先搭建 → 自动运转」三阶段北极星闭环（终极验收 Case：Roami宣传自动运转）**：
  1. **阶段 A · 建立与搭建（Bootstrap）**：创建 OKR → 对话生成单一真源 `AGENTS.md`（消除根目录与 `.roami/okr/AGENTS.md` 双份分叉）、`okr.json`、`agents/team.json`、项目专属 Skills/Connectors（如宣传项目的 X/B站发布与取数 Skill）与定时日程 `schedules/`。
  2. **阶段 B · 就绪自检（Readiness Preflight）**：校验 Main 与成员会话可达、模型路由有效（拦截失效的 `existing-main`）、Cron 触发链路与权限闭环。
  3. **阶段 C · 7×24 自动运转与自愈（Autonomous Operation）**：
     - **持久化会话自动复活（[#1299](https://github.com/ybz21/Roami/issues/1299)）**：当绑定会话因宿主机重启或 tmux 退役报 `SESSION_TARGET_NOT_FOUND` / `dormant` 时，凭记录的 `provider_id` 在 native `roami-term` 中自动 `--resume` 复活升代，终结「连续 8 轮定时唤醒静默失败 60 小时」；
     - **`team.md` 自动滚动归档（[#1299](https://github.com/ybz21/Roami/issues/1299)）**：逼近 65,536B 上限时自动归档旧条目至 `memory/archive/YYYY-MM.md`（当前 Roami宣传 `team.md` 已达 `65,525B`，仅剩 11 字节！）；
     - **快照与数据安全（[#1288](https://github.com/ybz21/Roami/issues/1288)）**：移除 `memoryVersionApplied` 历史碰撞丢写、`confirmedSnapshot` 改按需读 `evidence/<id>.json`（当前 Roami宣传已膨胀 26 倍至 `6.96 MiB` / 总 `271.6 MiB`）、单项目采集隔离；
     - **连续失败告警**：定时唤醒或 `memory.extract` 连续失败 ≥2 次自动向用户发出高优通知。

### 2.3 `skills/` 目录分层归属与迁出方案（具体业务直接挪到具体项目里）

当前根级 `skills/` 混放了 **4 个完全不同架构层级** 的 10 个 Skill 与 1 个 Go 嵌入包（`skills/okr-template.go`）。原则非常明确：**属于具体项目业务的 Skill/Connector/手册直接挪到具体项目仓库自己的 `.roami/okr/` 目录里，不留在 Roami 产品仓内**：

| 现有目录 / 文件 | 真实归属层级 | 目标去向（挪到哪里） | 关键理由 |
| --- | --- | --- | --- |
| `agent-runtime/src/roami_publication/` + `skills/okr-development/parts/connectors/{bilibili,publication-workload}/` + `assets/.roami/okr/manuals/publishing.md` + `examples/content-growth/` | **具体项目业务（「Roami宣传」）** | **直接挪进具体项目仓库**：`/home/ai/codes/roami-promotion/.roami/okr/{skills,connectors,manuals}/`（彻底移出 Roami 产品仓） | 这些全是「Roami宣传」这一个项目的社媒发布、B站取数与宣传审校逻辑；留在产品仓里会污染所有非宣传 OKR，且每次改渠道/改规则都要改 Roami 代码 |
| `skills/okr-development/`（清洗后的极简通用部分）+ `skills/okr-template.go` | **L2 · 通用 OKR 扩展层** | **移出根级 `skills/`** → 归入 OKR 模块内部（如 `internal/okr/skills/okr-development/`，Go embed 归位 `internal/okr`）；仅保留**零行业假设的 OKR 搭建方法**（收敛为单份 `AGENTS.md`、无 `publishing.md`、无 B站/X 样例）；`sync-skills.sh` 不再无条件向所有通用环境灌装 OKR Skill | `skills/okr-template.go` 使根级 `skills/` 成了被 `internal/okr` 导入的 Go 包，且原模板让每个新 OKR 默认背上宣传手册和双份分叉 `AGENTS.md` |
| `skills/roami-session/`、`skills/cc-swarm/` | **L0/L1 · 核心宿主与团队基础能力** | 留在核心宿主 Skill 入口（与 `agent-runtime/src/roami_agent/skills/` 互补，`cc-swarm` 统一中文「团队」并与 `roami-session` 去重） | 纯宿主 CLI 与通用团队协作协议，零 OKR 耦合 |
| `skills/babysit-pr/`、`skills/dev-roles/` | **本仓研发协作（Repo Dev）** | 迁出产品分发区 → 归入 Roami 仓库研发自用目录（如 `.agents/skills/` 或 `skills/dev/`），不混入终端产品 Skill | 只服务 Roami 自身仓库的 PR 轮询与软件研发分工 |
| `skills/market-series-report/`、`presentation-design/`、`presentation-edit/`、`tabular-analysis/`、`video-assembly/` | **通用工具 Skill / 可选能力** | 迁出根级 `skills/` → 与核心宿主隔离（按需供具体项目使用，例如「Roami宣传」按需选用 `video-assembly`，并从核心仓 `check.sh` 剥离对 `soffice` 的强依赖） | `sync-skills.sh` 本就不装这 5 个；混在根级拖累核心仓门禁依赖 `soffice` |

---

## 3. 整体开发流程设计（产品 OKR 闭环 + 多智能体工程交付流水线）

整体开发流程分两条互相咬合的主线：**产品侧**解决「一个项目建 OKR 后如何先搭建、再 7×24 自动运转」，**工程侧**解决「如何用总控 + Codex + Claude 高效把这 13 个 Issue 落地到 `main` 并拿 Roami宣传端到端验通」。

### 3.1 产品侧：OKR 项目全生命周期开发与运转流程（北极星流程）

```mermaid
flowchart LR
    S1["1. 立项定目标<br/>• 在目标项目建 OKR<br/>• Main 与用户对齐 O/KR、<br/>  验收口径与外部动作授权"]
    S2["2. 项目搭建（开发阶段）<br/>• Main 用极简 okr-development<br/>• 在具体项目 .roami/okr/ 生成:<br/>  单份 AGENTS.md / okr.json<br/>  team.json / 项目专属 Skills<br/>  与 Connectors / 定时日程<br/>• 预览并由用户确认生效"]
    S3["3. 就绪自检（Preflight）<br/>• 校验 Main/成员会话与模型路由<br/>• 每个项目 Skill/Connector 跑<br/>  只读 dry-run 验通输入输出<br/>• 实测 Cron 触发回写凭证<br/>• 检查记忆/快照/权限边界"]
    S4["4. 7×24 自动运转与自愈<br/>• 定时唤醒 → Main 派工/续派<br/>• 成员在隔离工作区交付证据<br/>• Main 独立验收 + 宿主回执<br/>• 项目 Skill 执行发布/取数/复盘<br/>• 宿主托底: 自动复活/租约恢复/<br/>  team.md 滚动归档/连续失败告警"]
    S5["5. 业务迭代（不改框架）<br/>• 增删渠道/改口径/调角色频率<br/>• 只改具体项目 .roami/okr/ 文件<br/>  与项目专属 Skill/Connector<br/>• 旧成员走退休保留历史<br/>• 原 Main + 原团队无缝接续"]

    S1 --> S2 --> S3
    S3 -->|自检不通过: 回到搭建修复| S2
    S3 -->|自检通过| S4
    S4 -->|复盘驱动调整或新需求| S5
    S5 -->|确认配置变更| S3
```

**产品流程的 4 条硬原则**：
1. **先搭建、自检过、再放手自动跑**：绝不允许在 `verifiedScheduledTrigger=false`、模型路由 403、成员未绑定或 Connector 未 dry-run 的状态下盲目进入自动运转。
2. **业务资产归项目自己**：所有平台逻辑（X/B站发布、媒体审校、业务取数、自定义看板）都活在具体项目的 `.roami/okr/` 里；改业务只改项目，不改 `agent-runtime`。
3. **宿主保底、不靠 LLM 自觉**：会话消失自动 `--resume` 复活升代、重启不丢在途任务与冻结回执、`team.md` 满容自动滚动归档、超 SLA 看门狗与连续失败 ≥2 次高优告警给人。
4. **成员长期演进、不堆叠僵尸**：角色升级沿用原成员或正式 retire 旧成员（UI 可见可恢复），不再出现 `x-content` / `x-content-r2` / `x-daily` 同场堆叠。

### 3.2 工程侧：多智能体并行开发与验收流水线（总控只出方案，指挥 Codex & Claude 干活）

```mermaid
flowchart TB
    subgraph Prep["Step 1–3 · 建隔离现场 & 预审前置"]
        A1["总控建隔离 Worktree<br/>(基于最新 origin/main)"]
        A2["fork 编码会话 (Writer)<br/>+ 审查会话 (Reviewer)"]
        A3["Reviewer 先读 Issue/架构/源码<br/>提前把 Review Checklist 发给 Writer"]
    end

    subgraph DevLoop["Step 4–5 · 编码自测 ↔ 异模型互审闭环"]
        B1["Writer 编码 + 隔离复现测试<br/>(isolated-roami.sh / vitest / arch-audit)<br/>本地 Conventional Commit（不 push）"]
        B2["Writer 用 roami session send<br/>提交 commit SHA + 门禁日志送审"]
        B3["Reviewer (gpt-6.1-sol, 严格只读)<br/>逐行严审 + 独立复跑关键测试"]
        B4{"审查结论"}
        B1 --> B2 --> B3 --> B4
        B4 -->|Request Changes| B1
    end

    subgraph Ship["Step 6–8 · 门禁收口 & 清理交接"]
        C1["总控核验 LGTM SHA & diff<br/>pr-shot.sh 备齐测试/真机截图"]
        C2["推送分支创建 PR (Closes #ID)<br/>盯 CI 与 PR Review 至合入 main"]
        C3["删远端/本地分支 + 清 worktree<br/>关子会话 + 更新看板 → 派下一棒"]
        C1 --> C2 --> C3
    end

    A1 --> A2 --> A3 --> B1
    B4 -->|明确 LGTM 针对 SHA| C1
```

#### 分工与模型调度矩阵

| 角色 | 会话命名规范 | 模型配置与优先级 | 适用任务与权限边界 |
| --- | --- | --- | --- |
| **总控编排（Architect）** | 父会话（`2026-1202-2245-5eqg`） | 主控模型 | **只做诊断、出架构方案、拆 Issue、建 worktree、指挥派活、盯进度、终审放行与清理，不直接改业务代码** |
| **Codex 编码（Writer）** | `codex-dev-<issue>` | `codex -m gpt-6.2-sol` | 后端核心状态机、恢复/租约、SQLite 索引、Go 宿主、复杂架构重构（如 `#1288`、`#1289`、`#1290`、`#1292`、`#1293`、`#1294`、`#1295`、`#1298`、`#1299`） |
| **Claude 编码（Writer）** | `claude-dev-<issue>` | **优先 `workbuddy`**（`.../pool/workbuddy/674a46764e54f343`），回退 **`qwen-plan/deepseek-v4.1-flash-1017`** | 前端页面修复、交互补齐、零 OKR 前端解耦、项目 Skill/文档迁入具体项目（如 `#1291`、`#1296`、`#1297`、`#1300`） |
| **独立审查（Reviewer）** | `codex-review-<issue>` | `codex -m gpt-6.1-sol` | **全程严格只读（零写操作、零 commit）**：编码前先发预审清单；送审后独立跑隔离测试、核查并发/恢复/安全/零 OKR 红线，给出精确到 commit SHA 的 `LGTM` 或逐行 `Request Changes` |

#### 四波次交付节奏与北极星总验收

1. **Wave 0（前置基础合入）**：`#1289` 已通过 PR #1301 合入，首轮拆包 `review-swarm-longevity`（W-00）待合入。
2. **Wave 1（P0 止血并行波，当前进行中）**：`#1288`（OKR 数据安全）已通过 PR #1302 合入，继续推进 `#1299`（会话自动复活 + `team.md` 滚动归档 + 告警）、`#1291`（前端切页与独立团队解耦），任一组获 LGTM 后立即接续 `#1290`（安全越权封堵）。
3. **Wave 2（P1 长跑性能与稳态波）**：并行推进 `#1292`（SQLite 索引/64 MiB 断崖/SSE）、`#1293`（选模上限/分裂写/compact livelock）、`#1294`（OKR 归档与持锁重入）。
4. **Wave 3（零 OKR 彻底清零 + 业务迁入具体项目）**：并行推进 `#1295`（后端能力归位/Schema/6 窄 SPI/CI 红线）、`#1296`（前端零 OKR）、`#1300`（`roami_publication` 与 `skills/okr-development` 宣传件彻底迁入 `/home/ai/codes/roami-promotion/.roami/okr/`）。
5. **Wave 4（P2 交互收口 + 北极星真机验收）**：完成 `#1297`（团队工作台交互补齐）与 `#1298`（三账本统一状态机与旧群收编）→ 在真实项目 **「Roami宣传」（`/home/ai/codes/roami-promotion`）** 完成终极验收：**搭建自检全绿 → 连续多日 `09:00 / 15:00 / 21:00` 自动唤醒 → 成员产出 → 独立验收 → 项目 Skill 发布与取数 → 复盘归档，零人工救火**！
