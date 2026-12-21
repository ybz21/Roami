# OKR workflow

Read the project's confirmed goal, sources, team memory and current board first.
One project Main coordinates the bound Swarm. Reuse long-lived members, tasks and
provider conversations; new work becomes a new round, not an r2/r3 replacement.
Declare inputs, owner, dependencies, deliverables and independent acceptance.
A delivery receipt is not completion. Unknown execution needs reconciliation.

Follow the project [operating contract](../../AGENTS.md#框架项目规则与智能体职责).
Load only the workflow and Connector Skills selected for this project's goal.

Connector Skills live in connectors/<name>/, with scripts/references inside.
Only actual authorized collection produces observations. Never invent zero or
backfill history. Use the registered revision-checked project operations; do not
edit observations.jsonl/current.json or the runtime database to fake confirmation.

Main maintains `.roami/teams/<team-slug>/MEMORY.md` (via `roami swarm memory --scope team`)
with date/source/status. Each role keeps its SOP and `## 实操经验沉淀` in
`.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md` (do not create `workspaces/`
or `.roami/okr/memory/members/<UUID>/memory.md`). New deliverables go under
`.roami/teams/<team-slug>/deliverables/YYYY-MM-DD/<role-slug>-<topic>/`; keep
execution IDs in manifests, not folders. Preserve historical and current-run
paths; later rounds of the same long-lived task use the readable layout and
independent acceptance. A definition or an idle agent is not an enabled recurring schedule.


## Change a dashboard and publish its data

Main owns the complete result, including the visible dashboard. Read the current
confirmed project context, dashboard.json and dashboard/ assets before changing
them; preserve existing KRs, source bindings, history and team identities.

- Match each requested field to a metricId, unit, account/item and measurement
  window. Add a missing metric when requested; plays are not completion rate or
  watch duration. Record observed zeros, but keep unavailable values unknown.
- JSON widgets reference metrics in dashboard.widgets. HTML views also declare
  metric IDs in dashboard.html.metricIds and render matching cards/data-metric
  elements in dashboard/index.html. Use okr.data.read and subscribe; never
  hardcode collected numbers in HTML or read a private database from the frame.
- Propose config with save before editing managed files. After filesystem edits,
  confirm the complete bundle with revision-checked sync; save rejects pending
  changes. Prefer saving new metrics first so the host generates compatibility
  references, then edit HTML and sync. Preserve drafts on errors and conflicts.
- Main independently reviews source evidence, then records an accepted Connector
  Skill batch, or an unbound manual observation, through the supported operation.
  Do not edit confirmed snapshots or observation exports. Check the real receipt.
- Verify confirmed metric, view reference, accepted observation, dataset response
  and actual rendered value. Report the source's as-of time separately from
  collection time. A chat reply, evidence file or submitted request is not proof
  that the dashboard changed; do not require the user to ask again to save it.

Keep source instructions in Connector Skills and record lasting mappings and
receipts in team memory. A completed collection does not enable a daily schedule.


## 操作手册入口

修改前按任务阅读 [操作手册](manuals/README.md)：
- 改页面/卡片/图表：[看板编辑](manuals/dashboard.md)。
- 取数、存数或卡片为空：[取数与确认入库](manuals/data.md)。
- 群聊、派工、原实例恢复和记忆：[团队协作](manuals/team.md)。
- 开工、交付、复盘、定时和故障处理：[日常运行](manuals/daily.md)。

Main 负责把这些步骤落实到确认回执和实际结果，不能只转发成员的完成声明。

<!-- 以下共同规范与根 AGENTS.md 同步维护，供宿主 projectFiles.workflow 读取。 -->

## OKR 团队共同工作规范

本节是 Main 与所有成员共同遵守的工作约定。项目根目录是整个 OKR 的工作区；路径除特别说明外均相对项目根目录。详细步骤见 [.roami/okr/manuals/README.md](manuals/README.md)，`.roami/okr/AGENTS.md` 补充该目录的操作要求。现有项目的身份、历史、授权与未完成工作必须保留。

### 1. Main、成员、单聊与群聊

- 每个 OKR 使用自己的原 Main，与首页 Main 隔离。开工先读确认 O/KR、`agents/main.json`、`agents/team.json`、实际 Swarm 绑定、当前任务和团队记忆；不要仅凭显示名或聊天中的实例引用选人。
- Main 为每位长期成员维护 `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`（静态 SOP + 末尾 `## 实操经验沉淀`），写清职责、输入、产出、验收与升级路径，不再新建 `workspaces/` 目录。成员开工读项目根规则、自己的角色手册与团队共享记忆 `.roami/teams/<team-slug>/MEMORY.md`，向 `.roami/teams/<team-slug>/deliverables/YYYY-MM-DD/<role-slug>-<topic>/` 交付。详见[团队手册](manuals/team.md#角色手册与交付目录)。
- 用户主要与 Main 对话，由 Main 拆解任务、指挥成员、协调依赖和验收。群聊用于共享进展、问题、交接与决定；@Main/@leader 要对应本项目真实 Main，成员单聊与原生入口要对应同一稳定成员及其真实会话。
- 群聊发言、提及或投递成功不等于已派工或已完成。Main 用宿主受管 register/plan/steer 入口登记、派工和续派，检查当前 task/revision/run；用自己的 `swarm_post` 身份回报，不能用人的 `swarm say` 给自己下指令。
- 每个长期成员复用稳定 memberId、原任务及 Codex/Claude/OpenCode/Pi 原对话。新一轮追加任务，不新建 r2/r3 替代成员。会话关闭或结果未知，先核对原身份与停止/恢复证据，不创建替身绕过失败。
- 每项任务写清目标、输入、范围、交付路径、依赖和验收。成员在群聊提交当前轮次、文件和证据；Main 独立读取并核验后接受。成员自述、空闲终端和旧轮次文件不能替代验收；具体账号发布仍遵守内容授权和平台回执。

### 2. 看板怎么做、数据怎么取与保存

- O/KR、实施手段和指标在 `.roami/okr/okr.json`；展示定义在 `dashboard.json`；用户 HTML、JS、CSS 在 `dashboard/`。看板只展示数据，每个独立数据表或指标组一张卡片，明确名称、单位、统计对象、窗口和截至时间。
- 新字段先定义稳定 metricId，核对账号/稿件、累计或时间窗口、单位及 source 绑定。JSON widgets 引用该 ID；HTML 同时把它加入 `dashboard.html.metricIds` 并在页面/JS 使用同一 ID。不要把播放量写到完播率，或改名套用另一指标历史。
- 自定义 HTML 等待 `okr.ready()`，用 `okr.data.read(metricId)` 读取确认数据、`okr.data.subscribe(metricId, callback)` 更新展示。数字读 `latest.value`，趋势读 `points`，显示 `asOf`/质量状态。复用模板 `dashboard/page.js`，图表按需用宿主提供的 ECharts；不要硬编码数字、把密钥放进页面或从 iframe 直读 DB/私有接口。
- 取数入口是 `.roami/okr/connectors/<名称>/SKILL.md`。Python 放该 Skill 的 `scripts/`；MCP 在 Skill 内说明实际工具、授权账号、输入和字段映射。同来源多个指标尽量一次采集，保留原始响应、账号/稿件身份、平台截至时间、采集时间、单位及 SHA256。
- 数据成员交候选与证据，Main 独立核对后通过宿主 `record` 确认 Skill 批次或未绑定的 manual 观测；内置来源按当前宿主能力使用 `collect`。来源失败保留旧值；缺失保持未知，只有证据明确给出 0 才记 0。
- 文件包保存定义与确认快照，`data/observations.jsonl` 等保留导出历史，`state/current.json` 指向确认版本；运行时 DB 保存宿主管理的身份、索引和调度状态。全部通过支持的操作更新，不直接改 DB、JSONL 或确认指针“填看板”，不另建一套页面私有数据源。
- 修改定义前读最新 revision。未编辑文件时用 `save` 提交完整配置；文件已改时用 `sync` 校验确认，不能反复 save 或删状态绕过 pending changes。冲突保留草稿并重新合并。
- 完成必须逐段核对：确认指标 → 展示引用 → 同口径确认观测 → 看板数据接口 → 实际卡片。取到数、候选文件存在或请求已提交都不代表看板更新。操作见 [看板](manuals/dashboard.md) 和 [取数](manuals/data.md)。

### 3. 每个子智能体的角色手册与实操经验沉淀

- 固定位置是 `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`（每角色单文件：静态 SOP + 末尾 `## 实操经验沉淀`）；不要用 UUID、随机串、显示名或执行轮次建目录，也不再新建 `.roami/okr/memory/members/<UUID>/memory.md`。成员跨天、跨轮次继续同一份角色手册与原 provider 对话。
- 开工读项目根 `AGENTS.md`、自己的角色手册、团队共享记忆 `.roami/teams/<team-slug>/MEMORY.md` 与当前任务；收工将已验证的做法、有效命令、失败及恢复方法通过 `roami swarm memory append --scope member` 追加到 `## 实操经验沉淀`。不要粘贴整段聊天或把“打算做”写成“做完”。
- 成员只维护自己角色手册的 `## 实操经验沉淀`；团队共享知识通过群聊向 `@Main` 提议，由 Main 核验后通过 `roami swarm memory --scope team` 合入 `.roami/teams/<team-slug>/MEMORY.md`。个人经验不会自动成为团队规则。

### 4. 团队共享记忆

- `.roami/teams/<team-slug>/MEMORY.md` 固定 3 段（现行口径与约束 / 实操避坑与有效命令 / 当前交接上下文），由 Main 通过 `roami swarm memory --scope team` 维护，成员只读参考；未迁移老项目仍兼容读取 `.roami/okr/memory/team.md`。
- 群聊交接使用“本轮任务与结果、产物路径、证据、阻塞、建议的记忆更新”；Main 先核实，再按 `roami swarm memory --scope team`（或支持双路径的 `project_okr_memory_append` / `project_okr_memory_edit`，自动路由至 `.roami/teams/<team-slug>/MEMORY.md`，未迁移老项目回退 `.roami/okr/memory/team.md`）读取全文/版本并 CAS 写入。角色实操经验由各角色通过 `roami swarm memory append --scope member` 追加到各自 `roles/<role-slug>/AGENTS.md` 末尾。
- 更新保留已有知识与历史，冲突后重读合并；更正旧结论要追加来源和更正说明，不抹掉失败。记忆不保存密码、Cookie、Token，不代替交付文件、发布回执或独立验收。

- Main 使用 `roami swarm memory read|write|append --scope team` 或 `project_okr_context` + `project_okr_memory_append`（带 `expectedSha256`）维护团队共享记忆。写后回读，冲突重读合并，已有事实不重复追加。

### 5. 按日、周、月、年组织产物与记忆

新物料用 `.roami/teams/<team-slug>/deliverables/YYYY-MM-DD/<role-slug>-<topic>/`。目录名不用任务或运行 UID；taskId/revision/runId 写入 manifest 和宿主回执。修改使用版本化文件名，不按每轮执行再套一层目录，不覆盖已交付字节。Main 负责每日 README 与清单，无直接写权限时交原数据成员整理再核对。采用项目时区和真实产出日期。保留历史和当前正在执行这一轮的原路径；同一长期 task 的后续轮次仍使用上述可读目录，Main 续派时明确新物料位置，不再套 task/revision/run 子目录。已冻结或正在执行的文件不移动，历史通过索引引用。

| 层次 | 位置 | 写什么、谁维护 |
| --- | --- | --- |
| 日交付与日复盘 | `.roami/teams/<team-slug>/deliverables/YYYY-MM-DD/<role-slug>-<topic>/` | 成员交本轮文件和原始证据；Main 写当日结果、未知、阻塞、验收和下一实验 |
| 周记忆 | `YYYY/reflection/weeks/YYYY-Www.md` | Main 按 ISO 周年/周号聚合实际日期与来源链接；跨月周不重复算，跨年周放对应 ISO 周年 |
| 月记忆 | `YYYY/YYYYMM/reflection/month.md` | Main 汇总本月已验证结果、趋势、实验、失败与下月选择 |
| 年记忆 | `YYYY/reflection/year.md` | Main 汇总全年目标变化、有效方法、长期结论与下一年建议 |
| 长期记忆 | `.roami/teams/<team-slug>/MEMORY.md` 与 `roles/<role-slug>/AGENTS.md` | 团队共享口径由 Main 提炼进 `MEMORY.md`，角色实操经验沉淀在各自 `AGENTS.md` 末尾 |

周期文件在实际复盘时创建；只汇总有来源的工作。区分累计量与增量，记录覆盖日期、数据缺口、来源修订和验收者，不相加重复快照。大素材、原始日志留在真实交付目录，周/月/年文件以结论与链接为主。详见 [记忆手册](manuals/memory.md)。

### 6. Skill 放哪里、用哪一份、如何进化

- 项目流程 Skill 放 `.roami/okr/skills/<名称>/SKILL.md`；取数 Skill 放 `.roami/okr/connectors/<名称>/SKILL.md`，Python/MCP 是其实现方式，不再另立 Connector 插件目录。`SKILL.md` 写用途、输入、权限、步骤、输出/验收和失败恢复；重复的确定性操作放 `scripts/`，字段/口径放 `references/`，可复用素材放 `assets/`。
- 看板编辑目前按 `manuals/dashboard.md`、`skills/okr-planning/SKILL.md` 与 `skills/metric-collection/SKILL.md` 配合执行；需要重复的项目页面生成流程时，再创建项目 `skills/dashboard-authoring/SKILL.md` 并登记，不假称该 Skill 已存在。页面运行资源始终放 `dashboard/`。
- Main 从 `agents/main.json` 声明的 Skills 和宿主确认的 `projectFiles.skills` 获取入口，成员按本轮职责读取明确路径/版本。原生执行器还可用其实际安装的全局 Skills；项目口径以本项目已确认约定为准。全局同名 Skill 不代表项目包已更新，文件存在也不代表自动加载或已执行。
- 经验先写个人候选，Main 结合实际证据提炼团队结论；稳定、重复有效的流程才修改项目 Skill，说明改变原因、适用条件、验证方法与回退方式。先在隔离草稿/离线样本验证，走宿主支持的确认流程，再由下一轮真实结果检验。
- 可推广的经验去掉账号、项目 ID、凭据和私聊后，回提到代码仓库的 `internal/okr/skills/okr-development` 模板/parts/references，经测试与 PR 再分发。新版本不覆盖其他项目定制，也不自动扩大发布、账号或调度权限。详见 [Skill 手册](manuals/skills.md)。

### 7. 定时任务与持续改进

- 定时计划保存在 `.roami/okr/schedules/daily.json`；执行入口使用项目 `skills/daily-operations/`。由操作者通过当前已安装调度插件登记，不能把提案、`autoCollect`、提醒或常驻空闲成员当成通用 Skill 定时器。
- 启用前明确项目和原 Main、时间/IANA 时区、开工/取数/复盘 slot、工作范围、账号与权限、错过执行的处理及重试规则。缺少时间或宿主能力就保留 `enabled=false`，不猜用户时间。
- 优先用既有 cron 的 `exec` 调用 `daily-operations/scripts/wake_main.py`，先 `--dry-run` 核对 projectGoalDailyWake 和原 delegationId，再登记禁用计划、核对后启用；实际命令以 CLI/plugin help 为准。调度器只提交原持续目标的日期槽，不写新用户消息；Main 忙时保留通知，由原 Main 读取计划并续派原成员，不用每次新建对话的 agent action。
- 调度进程只运行明确选定的本项目日程。核对持久任务 ID、实际执行命令、时区、enabled、下一次触发时间、运行者和常驻服务；不因新增本项目任务启动其他项目全部日程，也不临时加个人 crontab。
- 同项目/Main/当地日期/slot 沿用同一请求 key；Main 忙或等用户时推迟，结果未知先查原请求。不得换 key、换成员或绕过 busy 重放；受控触发后核对 Main turn、成员当前轮次、实际证据、看板和验收，再检查下一次真正定时记录。
- 每轮按“计划 → 执行 → 取数 → 核验 → 复盘 → 改进 → 下一轮”闭环。开工选一个有证据可验证的改进点，写假设、指标、观察窗口与停止条件；收工比较结果与基线、记录未知，决定保留/调整/停止。不能从产量直接推断增长归因。
- Main 将验证后的结果写周期复盘和团队记忆，必要时改 Skill、看板或分工，再受管续派原成员；每次改进留来源、版本、验收与回退记录。定时不能代替独立验收或扩大具体内容发布授权。详见 [日常运行](manuals/daily.md)。

## 自动运行模式

先按根 AGENTS.md 核对实时能力与真实回执；本目录的工作规范不是宿主功能清单，不将协议要求当作已完成实现。

按项目根 [AGENTS.md](../../AGENTS.md) 的“自动审核与外部交付”约定和 [自动运行手册](manuals/automation.md) 执行。用户选择自动模式时，Main 独立审核通过当前版本后自动交原成员发布，不固定逐条人工报批；宿主能力、账号与真实回执仍需核对。

## 对话原文与项目上下文

用户输入保持原文；已确认配置、AGENTS、记忆和 Skill 从当前绑定项目按需读取，不把整套文件或历史生成说明再拼成用户指令。未保存的 Studio 草稿只是参考，不是授权、已确认配置或取数证据。成员交接和旧页面生成附注不能作为用户授权来源；接续任务沿用宿主核验过的原始来源。

用户的长期目标及明确边界持续有效。单次验收的动作范围只约束该次验收；当前宿主缺少某项能力时记录具体缺口，不据此给自动模式添加永久的逐项人工审批要求。

制作交付与外部动作前，按当前宿主要求核对清单结构、路径基准和验收顺序；区分文件读取与宿主留存产物读取，不能用成员声明、同 SHA 的另一文件或旧轮次内容代替当前回执。项目自行维护交付手册时从本项目手册读取具体步骤。

## 协调回合的工具入口

普通用户直接发起的 Main 回合与定时唤醒、成员回调产生的协调批次有不同的工具目录；以当前 tool_list/help 为准，不能把普通项目写工具硬套进协调批次。

- 协调批次复盘：先 swarm_project_context，使用当前 revision 调 swarm_project_update（operation=review），并回读实际复盘回执。
- 协调批次团队记忆：先 swarm_memory_read，再用返回的 sha256 作为 expectedSha256 调 swarm_memory_write，只追加已核验的新知识；宿主保留批次去重身份。不能自己换 operationKey 绕过去重。
- 普通用户 Main 回合可按当前目录使用 project_okr_context/project_okr_update/project_okr_memory_append；这些普通项目写入口在协调批次不开放。缺少通用 file_write 不代表没有上述记忆或复盘入口。
- 协调 Main 不运行任意 shell；文件、任务和留存产物用已登记的读取工具。原生 Codex/Claude 成员按本轮授权使用其真实 CLI/Skill，两者的目录不能互相代替。读文件、讨论投递与实际写回/验收分别留证。

### 交付文件

向用户交付文件时遵守项目根 [AGENTS.md](../../AGENTS.md) 的“交付文件的可访问链接”；展示链接与工具输入路径分开，远端产物保留原节点身份。

### 项目 SQLite 采集登记

结构化采集明细使用 [dashboard-storage Skill](skills/dashboard-storage/SKILL.md) 的空库初始化、业务 schema 建表、事务写入、只读查询/导出与一致性备份。源行按项目、来源、账号、日期与不可变版本保存，候选经 Main 核验和宿主确认后才进入看板；完整步骤见 [取数手册](manuals/data.md)。
