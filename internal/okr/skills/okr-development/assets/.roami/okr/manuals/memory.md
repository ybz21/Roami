# 个人、团队与周期记忆手册

共同规则见项目根 AGENTS.md 第 3–5 节。下列路径均相对项目根目录。

## 角色：单文件手册 + 实操经验沉淀

成员使用人类可读的 ASCII `<role-slug>`，固定维护 `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`（静态 SOP + 末尾 `## 实操经验沉淀`），不再使用 UUID 目录或 `.roami/okr/memory/members/<UUID>/memory.md`。首次实际需要时由 Main 建立角色手册，不按 r1/r2 或日期重开记忆。接新任务时读取项目根 `AGENTS.md`、自己的角色手册、团队共享记忆 `.roami/teams/<team-slug>/MEMORY.md` 与最近一次复盘，检查旧知识是否仍适用。

每条候选用以下信息描述：日期/时区、具体结论、适用账号/来源/方法、证据相对路径与本轮 task/revision/run、验证者、状态（待验证/有效/已替代）、下一步。脚本参数或查数方法可以简要记录，原始响应和完整日志仍放交付目录。

成员只维护自己的笔记；共享结论通过群聊交 Main。若宿主只允许 Main 写共享记忆，成员通过群聊交提议；个人笔记按实际文件权限维护，不能把只写 team.md 的接口当成任意文件写入口。原生对话记忆不能替代这份可交接文件，整理对话也不能制造业务成功。

## 团队：从证据提炼可复用结论

Main 每次更新前读取完整文件和当前 SHA/版本。team.md 使用当前项目 memory 的 CAS 操作；decisions.md 和个人文件走各自实际文件权限与单一写入者约定，写前复核原字节，发现变化就合并。Swarm 记忆按其自身 CAS 协议。不能将其中一个接口当作任意路径的写入口，不能拿旧全文覆盖他人刚补的内容。

- `.roami/teams/<team-slug>/MEMORY.md`（团队共享记忆，固定 3 段，仅 Main 通过 `roami swarm memory --scope team` 维护，成员只读参考；未迁移的老项目回退读 `.roami/okr/memory/team.md`）：来源口径、指标映射、职责/交接约定、验证有效的方法及当前交接上下文。
- `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`（每角色单文件，末尾 `## 实操经验沉淀` 供该角色通过 `roami swarm memory append --scope member` 追加避坑与有效命令）。
- Swarm 记忆由其自身受支持接口管理。只有实际回读证明同步，才能说与项目文件一致；不凭同名判断同一存储。

群聊提议可按“结论；本轮证据路径；适用范围；待 Main 验证；建议放入哪个文件”写一条短消息。Main 独立检查证据，将验证状态和真实作者写清，再更新长期知识。成员命名为 `main-acceptance` 的文件仍是成员交付，不代表 Main 已验收。

## 时间：事实在日目录，结论按周期提炼

1. 日交付：`.roami/teams/<team-slug>/deliverables/YYYY-MM-DD/<role-slug>-<topic>/`（未迁移老项目保留历史 `materials/` 只读不动）。Main 在日 README/manifest 中登记相对路径、所属 KR/方法、所有者、轮次、产出时间、字节数、SHA、来源和验收状态。跨天任务不移动原目录。
2. 日复盘：当天 `reflection/` 中引用实际回执，写结果、数据截至/采集时间、未知、失败与下一实验，不用计划充作完成。
3. 周复盘：`YYYY/reflection/weeks/YYYY-Www.md`，YYYY/周号按项目时区对应日期的 ISO 周年计算。例如 2027-01-01 属于 2026-W53，应放 `2026/reflection/weeks/2026-W53.md`，并链接 2027 的实际日目录。
4. 月复盘：`YYYY/YYYYMM/reflection/month.md`。年复盘：`YYYY/reflection/year.md`。依据实际公历月/年，跨周期的同一文件保留一个原件，用链接引用。
5. 所有周期摘要记录覆盖日期、来源文件/数据修订、已核验结果、缺口、有效经验、被否定假设、下一决定及维护者。没有实际复盘就不预建“已完成”空目录；同一快照不能重复加总为增量。
6. 将仍适用的结论上提到个人/团队长期记忆；证据保留在日期目录，不把所有聊天复制成永久上下文。下一轮主动读相关摘要与索引，需要细节再打开原始证据。

归档不是删除：旧决定、失败回执、原始素材和哈希都保留。任何凭据和登录态都不得进入记忆与产物索引。


## Main 的团队记忆读写入口

Swarm v2 团队优先使用 `roami swarm memory read|write|append|compact --scope team` 维护 `.roami/teams/<team-slug>/MEMORY.md`（支持 `--expected-sha256` CAS 与超 80% 自动滚动归档至 `.roami/teams/<team-slug>/archive/YYYY-MM.md`）；成员维护自己角色手册的 `## 实操经验沉淀` 使用 `roami swarm memory append --scope member`。

通过 OKR 工具接口时，先发现 `project_okr_context` / `project_okr_memory_append`，读取 `projectFiles.teamMemorySha256`，再以 `expectedSha256` 和仅新增的 `content` 调 append（宿主自动路由到当前生效的 `.roami/teams/<team-slug>/MEMORY.md`，未迁移老项目回退 `.roami/okr/memory/team.md`）。冲突重读合并，成功后回读；同一事实不重复追加，身份核对不能写成登录或发布成功。

## 协调回合的工具入口

普通用户直接发起的 Main 回合与定时唤醒、成员回调产生的协调批次有不同的工具目录；以当前 tool_list/help 为准，不能把普通项目写工具硬套进协调批次。

- 协调批次复盘：先 swarm_project_context，使用当前 revision 调 swarm_project_update（operation=review），并回读实际复盘回执。
- 协调批次团队记忆：先 swarm_memory_read，再用返回的 sha256 作为 expectedSha256 调 swarm_memory_write，只追加已核验的新知识；宿主保留批次去重身份。不能自己换 operationKey 绕过去重。
- 普通用户 Main 回合可按当前目录使用 project_okr_context/project_okr_update/project_okr_memory_append；这些普通项目写入口在协调批次不开放。缺少通用 file_write 不代表没有上述记忆或复盘入口。
- 协调 Main 不运行任意 shell；文件、任务和留存产物用已登记的读取工具。原生 Codex/Claude 成员按本轮授权使用其真实 CLI/Skill，两者的目录不能互相代替。读文件、讨论投递与实际写回/验收分别留证。

## 更正当前规则：局部修改，不用追加冒充替换

追加只新增知识，不能让顶部旧规则自动失效。需要改现行规则时，Swarm v2 团队先用 `roami swarm memory read --scope team` 读取全文与 SHA，再用 `roami swarm memory write --scope team --expected-sha256 <SHA>` 就地修订；通过 OKR 记忆编辑入口时，确认 `projectFiles.memoryEditsSupported=true`，使用 `project_okr_memory_edit` 或 `swarm_memory_edit` 对当前团队记忆文件提交 `expectedSha256` 与 `edits` 数组（宿主双路径兼容 `.roami/teams/<team-slug>/MEMORY.md` 与旧 `.roami/okr/memory/team.md`）。

提交 `expectedSha256` 与 `edits` 数组，每项包含精确的 `oldText` 和 `newText`。最多 16 项，旧片段必须各自唯一且互不重叠；不要上传全文、路径、正则或 SQL。新规则注明来源和日期，必要时在同一替换片段内保留旧规则的“已替代”说明。宿主保存原文件历史，历史事实与失败证据不得抹掉。

宿主固定操作身份：普通 Main 按原回合与修改内容生成，协调 Main 按原批次生成。超时后保持同一修改内容对账，不通过新键重放；CAS 冲突先重读，确认其他人修改后再决定如何合并。同键重试会返回原回执，不能据此断言当前文件仍是原结果。

写后必须再次读取真实文件，核对目标段落已改、无关知识保留，并记录当前 SHA 与操作回执。若后来有合法追加，当前 SHA 可以不同于回执 resultSha256；不得回滚这些新知识。只收到回执或在末尾补说明，都不等于原位置已更正。

## 容量与归档

团队共享记忆（`.roami/teams/<team-slug>/MEMORY.md`，旧项目回退 `.roami/okr/memory/team.md`）是当前可复用知识摘要：Swarm v2 建议保持 ≤ 150 行 / 16 KB（80% 触发自动按月滚动归档至同级 `archive/YYYY-MM.md`）；OKR 受管写入口 UTF-8 硬上限为 65536 字节（80% 触发自动滚动归档）。中文按字节计算，追加前留出空间。`OKR_MEMORY_CAPACITY` / `ERR_MEMORY_CAPACITY` 不表示登录失效，也不应通过换调用或反复追加重试。

超限时优先执行 `roami swarm memory compact --scope team` 或重新读取全文及当前 SHA 做摘要整理：保留当前现行规则、未决事项、来源路径与原作者，将重复逐次执行记录缩为日期范围和证据索引。历史归档保留在同级 `archive/YYYY-MM.md`，不能删除原始证据。先回读整理结果，再追加新知识；CAS 冲突必须重读，不能覆盖别人修改。

整理前对比全部 oldText/newText 的 UTF-8 字节数，整理后回读实际总量；容量恢复必须确实减少当前摘要并为后续复盘留出空间，增加字节的编辑不算压缩成功。触发类型、日期与批次身份是历史事实：只更正已核对的具体 batch/job/turn，不因“刚才的复盘”等含糊指代把其他自然定时记录改成人工触发。
