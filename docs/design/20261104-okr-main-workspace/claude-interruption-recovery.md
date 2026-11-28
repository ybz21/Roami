# Claude 原实例中断后的可信接续

## 产品设计与用户故事

工具审核拒绝命令时，Claude 可能留下缺失的 PostToolUse 回调。用户正式取消后，原生终端已经停止，宿主仍会显示取消中。本设计只为已经正式送达的取消补齐失败证明，让原成员在下一轮继续同一个 provider；不把部分执行或取消当成完成。

## 技术设计

`session-claude-interrupted.go` 提供只读原生记录证明与显式 reconciliation；普通 status 不隐式清理。入口仍为 `agent execution reconcile-session`，只处理有正式 interrupt-request 的 Claude 原轮次。

必须同时满足：

- 原 executor、provider、会话进程、工作目录、provider home、host proof、prompt hash、turn 和 writer lease 一致；取消请求匹配且已送达。
- 受保护的原生 transcript 包含该真实输入，UUID parent/logicalParent 可连通；每个同步工具都有原生 tool_result。后台、子智能体、未知工具或未完成工具一律拒绝。
- 原生压缩边界必须关联当前输入、无未完成工具，并有原生可见摘要。压缩不擦除工具责任。
- 最后一条有效对话记录为正式取消之后的原生中断标记，其后不能有新输入、回答或 API 请求。工具输出里出现相同文字不算中断。
- 缺失的每个 hook tool 都能逐一匹配上述已结束工具；系统进程检查也证明没有仍在执行的归属进程。
- workspace 写锁内再次验证原会话及两次稳定 transcript SHA，之后先保存原 lifecycle、工具结束证据与 SHA，再走标准 failed/result/lifecycle 路径。

结果为 `failed / CLAUDE_SESSION_INTERRUPTED`，包含 inputStopped、outcomeKnown、stopEvidence。保留原 provider、原文件和历史，不自动重发输入、不修改任务数据库或全局 busy。后续 provider recovery 必须重新校验该 SHA、原身份和未显式关闭状态。当前实现要求 reconciliation 时原物理会话仍存在，不扩展到任意丢失终端的恢复。

## 验收

专项覆盖正常中断、原生压缩、工具发现，以及伪造标记、异项目、异轮次、后台工具、未配对结果、活进程、writer 变化、显式关闭、证据变化和幂等接续。真实实例仅做只读探测：72 个原生工具均有结束结果，14 个缺失 hook 逐一命中；正式取消后的中断标记及进程停止证明成立。生产 reconciliation 与恢复后的真实命令执行需部署后独立记录，不在此提前声明通过。

## 2026-11-11 生产回读

PR #897 合入 `d1d445e433352a3abcc33ff37e28bb59bdfa8d52`，正常 full、最终提交 quick 和全部 CI 通过。冻结包 `okr-claude-d1d445e4` 同时包含 #893 的默认 provider home 修复和 #895 的 WorkBuddy 传输适配。

使用冻结包 CLI 的正式 reconciliation，将原数据分析 r4 记为 `failed / CLAUDE_SESSION_INTERRUPTED`，inputStopped 与 outcomeKnown 均为 true；保持原 SID `2026-1111-1950-00sz` 和 provider `6d4e9b67-ce0b-4287-b0ca-39106ca3fc67`。原生证据 SHA 为 `b801d0b9bacb8fc52b0e90e07b2e939765a7c94e47b129c918d16e839f43e585`。

随后正式 idle guard 通过，Agent 与依赖 Web 一并更新。健康版本、生产 index 与冻结包一致，网关模型配置前后相等；仅恢复本次持有的 Swarm 暂停 revision38，不触手机、不改任务数据库或手工 busy。证据保留在 `/tmp/okr-member-migration-20261111/{claude-r4-formal-reconciliation.json,team-deployment.json}`。

原 Main 已保存接续指令，明确继续原数据分析和运营成员、独立验收发布登记/Connector/真实看板，X01 unknown 不重放；当前仍需核验实际续派和真实工具执行，不能将消息保存或中断失败记作业务闭环通过。

### 真实写文件后的增量记录

r5 在原实例内实际写出一个探针文本，原生历史新增 `file-history-delta`（字段为 messageId/snapshotMessageId/trackingPath/backup/timestamp）。这是原生文件追踪元数据，和已支持的 file-history-snapshot 一样，不代表新工具调用。停止证明需要识别它；否则合法写入之后的取消会被未知元数据挡住。两种记录都仍受整个原轮次完整工具配对、正式中断、稳定 SHA、实际进程与 workspace 归属证明约束，不据此推断写入成功。

本轮另外发现自动审核仍有 `Request was aborted`，原生错误转储明确为 classifier unavailable/timed out；不能把传输修复或探针文本存在当 Python/Connector 已可执行。保留 auto 模式和原模型路由，继续定位原生审核延迟。

## 无截止时间的原生输入

Claude 把长输入包装成粘贴块时，宿主可能把开始回调归为 `SESSION_PROMPT_MISMATCH`。原生会话允许无任务截止时间。显式对账在这种情况下用本次已保存的 `spec.json` 修改时间限定证据范围。带截止时间的执行继续使用回执确定提交下界。

验证仍要求原准备会话、同一写入租约、匹配完整输入的唯一原生记录和后续完成证明。早于提交的记录、与规格矛盾的回执或缺少原生证明会拒绝收口。隔离回归覆盖无截止时间的正常粘贴、陈旧输入和矛盾回执。

## 取消后由后续直接输入证明停止

准备过的持久 Claude 会话可能保留旧提示的生命周期字段，而新执行已经持有目录租约。若新输入未进入原生会话，完整提示对账无法为该执行生成结果。已有显式取消时，宿主可以用同一提供者在此后收到的直接输入、关联的原生合成拒绝、无待处理队列和进程检查证明当前写入已经停止。

仅认可带原准备身份的单一原生会话。持久规格之后的记录必须全部可解释，含工具、当前受管输入标识、普通模型回答、后续未结束输入和矛盾的时间或身份均拒绝。锁内重读证据并确认依然是原租约。接受时留下停止证明，旧执行明确保留结果未知，正常接续获取新的目录租约。结果未知的业务动作继续走原业务键对账。

隔离测试覆盖结果未知的停止、下一轮取得目录、无取消、拒绝早于取消、当前受管输入、后续输入、未出队输入、普通回答、原生链路错位和未完成工具。线上记录只读核验同时通过原生拒绝链与进程证明，线上恢复由正式对账命令执行并另行核验结果。

原 Main 继续执行时，已提交的长上下文可能在压缩阶段收到 `400 MODEL_HTTP_400`。同一原生提示后按父记录逐项核对日期或模型附件，再核对原生的零用量合成拒绝和停止证明。该路径记录 `CLAUDE_COMPACTION_INPUT_REJECTED`，允许队列继续，将输入拒绝保留为明确的失败。该错误码和可自动等待重试的路由耗尽码分别处理。

## 中断前的截图读取

原 B 站成员读取截图、交回阻塞并主动让出后，Claude 已记录当前输入的中断，宿主仍保留目录租约。中断对账把同一回合里读取截图后生成的尺寸说明识别成新的用户输入，导致原 Main 的接续回合无法取得目录。

中断对账复用已完成回合的图片说明校验。说明需要关联同一提示、同一提供者和同一工作目录内的成功图片读取，并匹配 Claude 原生的尺寸文本。工具配对、正式取消、稳定原始记录和进程停止证明共同决定目录能否交还。业务提交状态按平台回执核对。

## Gateway 模型的会话级压缩窗口

受管 Claude 使用 Gateway 模型别名时，会按别名推断上下文容量。Roami 宣传 Main 的原生
`/context` 显示默认窗口 100 万 token。候选配置含 96 万 token 的 WorkBuddy 模型和
26.2 万 token 的 Gemma 模型。聚合下游可能在压缩触发前拒绝输入。

Gateway 保留单模型的 `contextWindow`，聚合另提供已知候选的最小上下文容量。运行时在
已验证的 Gateway 配置中按原生模型 ID 传给 Claude 的 `modelSettings`。会话级设置保留
用户已配置的更低窗口。缺少容量证据或低于 Claude 支持的最小压缩窗口时不填写该项。
Gateway 保留现有选择策略和费用准入。原生会话保留现有钩子和审核模型设置。

用 Claude Code 2.1.332 在隔离环境验证，`roami-claude/free` 的 `/context` 显示
26.2 万 token 的自动压缩窗口。既有上下文超出可用容量的会话仍需独立核验原实例恢复。

受管 Claude 启动或恢复前向 Gateway 查询所选模型与审批模型的目录。Gateway 沿保存的聚合路由读取启用候选的来源，
复用有效缓存及同源并发请求。普通目录读取行为保持原样。回归测试验证空缓存时能读到嵌套候选的 262144 token
窗口，重复查询只取数一次，并且不会访问禁用候选或无关来源。

## 失败压缩后的会话空闲确认

现场的自动压缩已明确收到 400 并结算停止，随后手工执行的 `/compact` 也收到 400，`/context` 正常显示容量报告。
这两次本地诊断留下的记录会使宿主暂时无法确认空闲。宿主对账时核对原停止回执对应的完整前缀，确认此后只有
同一原生会话中完整的压缩错误和只读容量报告，并检查原进程及子进程状态。核对通过后只恢复原会话的空闲状态，
原轮次仍为失败，已排队的模型选择沿用原请求。测试覆盖前缀变化、会话不匹配、诊断不完整和新的模型或工具活动。
[Claude Code Gateway 模型上下文配置](https://code.claude.com/docs/en/model-config#correct-the-window-for-a-gateway-or-custom-model-id)

已用生产原始记录只读复验，核对同一回合的中断时刻、98 个成对工具结果和原生进程停止证明。专项也覆盖关联错误、任意文本、缺少图片结果、其他工具和未结束工具的拒绝场景。
