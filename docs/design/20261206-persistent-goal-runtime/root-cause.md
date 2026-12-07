# 持久团队卡死根因

生产证据仅来自 SQLite `mode=ro` 和只读 journal 检查，时间为 CST。工作区基线为 `35a665ea`。

1. **Main Turn 长期占用。** Turn `14aabf6dc77742b3a40a9eeb3a22093e` 13:39 进入 running，13:51:22 最后一次 `tool.completed` / `capability.completed`，四次 steer 已返回。原生 launch `project-main:14aabf6dc77742b3a40a9eeb3a22093e:a3baec19a8c82fe3d731ea12` 的 spec 为 `timeoutSeconds=0`，receipt 停在 submitting，缺少 `result.json`。对应 lifecycle 保留该 launch、`state=unknown`、`unknownReason=SESSION_PROMPT_MISMATCH`、一条未清 tool 记录。Go 的 UserPromptSubmit 校验在 prompt 或提交状态不匹配时拒绝绑定，现有 Claude 对账在缺少完整证据时不会写终态。只读对照原生转录：13:39:05 同一 prompt ID 的用户记录包含完整的绑定输入，随后发生多轮工具调用；13:41:53 同一 provider 会话收到另一条 2 字符用户输入，prompt ID 变成 `255e4a30…`，与受管 prompt `eefd3198…` 不同。最后一次 steer 和 13:51:30 的结束文本属于新 prompt；不能当作旧 launch 的完成证据。现场无证据指向第二条输入的发送方。Python `NativeConversation._stream` 对无 result 的 unknown 持续轮询，定期 reconcile 的失败也可以继续等；整个 Main Turn 没有独立 deadline。Scheduler 的持续续租只表示 runtime 活着，无法识别这类挂起。
2. **成员队列饥饿。** 13:45–13:51 入队的四个当前 task.run（`f6e97ecd`、`1fea9c2a`、`1f5553ce`、`20c7d708`）均为 queued/attempts=0/无租约。同期 running job 查询只返回该 turn.run，任务运行态计数为 0。四个当前成员 generation 与 Main 的 canonical directory 全部相同。Scheduler 在租约领取前用 `running_native_mains` 和 `occupied_directories` 将同目录成员排除，和 Main/Worker 并发配额无关。Go 还有独立的 writer journal，现场 `writer.json` 仍指向原生 launch。释放 Python 调度占位之后，Go 仍须以已知终态或其他已有安全证明判定能否接收新写入。
3. **计划唤醒空转。** `8847bd57` 在只读复核时已到 attempts=340。running Main 触发 `assert_main_idle` 的 MAIN_BUSY；`swarm_schedule_trigger.advance` 将其送到通用 `defer_control`，64 秒封顶但没有次数/时间上限，也没有阻断事件或告警。暂停和待用户回复走同一重试路径。
4. **恢复占位永久冲突。** 12-02 21:00 至 12-06 09:00 的十轮记录中，五轮 SESSION_TARGET_NOT_FOUND、一轮 SESSION_RECOVERY_SOURCE_CHANGED、四轮 SESSION_RECOVERY_ALREADY_CLAIMED（包括 `8bc97ea6`）。原 Main generation 10 指向准备入口 `promotion-main-free-classifier-10`。其 lifecycle 旧 claim 的 prior 副本（现在保存在已成功替代执行的 `provider-restore-prior-claim.json`）指向该绑定实际最后的受管 continuation `project-main:f398fb20…:9eccee32fe8557a5976d17b8`，并带不同标题；prior 的 journal 已记录 executionStarted=false、inputStopped=true、outcomeKnown=true、exitCodeSource=not_started。Go `automaticRecoverySpec` 先对整份 Spec 做等值比较，差异直接报占位冲突，无法走安全的未提交重试。随后现场的成功恢复（generation 11）仍使用实际 continuation 作为 recoveredFrom，保留成功且停止已知回执。自动采用已完成恢复需要验证同一原绑定、真实来源和当前准备状态，单纯移除或重置 claim 会把已提交和未知恢复重新放行。preflight 的 SESSION_PREPARATION_UNCONFIRMED 是独立的当前就绪检查，原生状态有 active launch / unknown / 未清工具时应继续报告未就绪。

## 止血默认值

- Turn 无进展 10 分钟、墙钟 60 分钟，原生取消确认最多等待 60 秒。诊断分别记录宿主 await 和原生停止证据。
- 首次任务领取等待 5 分钟告警并提高调度优先级。目录用摘要标识，只在同一会话公开阻塞 Turn 的标识。
- 单次计划唤醒从 1 秒开始指数退避，间隔至多 5 分钟，第 12 次仍受阻即结束该次唤醒并告警。其他计划触发仍按各自实例独立判断。
