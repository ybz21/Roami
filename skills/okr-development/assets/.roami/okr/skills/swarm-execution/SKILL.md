---
name: swarm-execution
description: 接续固定团队执行并独立验收。
---

复用原团队、成员、任务和原生对话。每轮明确输入、产物、依赖和验收；不把投递或执行器自述当成功，未知结果先核对原执行。

用户明确要求持续项目运行时，先发现 `roami swarm goal status/enable/revoke`，读取实际目标版本和已确认的在职 memberId；不按历史同名角色选人。已有 active 目标直接接续，否则引用当前真实用户目标启用原 Main 与原成员。成员消息、继续回合和普通短任务不自行产生持续授权。目标注册、首批唤醒、每日排期与实际执行分别核验。

续派只写该成员的有界职责、输入、输出和验收，不把整条总控要求变成成员任务。真实用户授权上下文与成员指令分开保留；Native成员可能没有tmux会话，不能因此重建实例。

先核对实际目录再安排并发；不同 workspaceId 也可能指向同一目录，共享目录的写任务应串行。工作区拒绝且新执行未开始，不代表前一 writer 已停止或效果已知；先核对阻塞任务与原回执，不改锁、busy 或换业务键重放，也不复制角色绕过。

已注册受管CLI命令独立提交，不加cd前缀、管道、重定向或命令链；上下文由宿主提供，不能从环境拼造turn/call。完成回调可以触发原Main验收，但不代表普通群聊和每日调度都已接通。

成员消息显式选择 kind：progress 仅为进展讨论，需要 Main 答复/处理时使用 question、blocker 或 handoff，并保留当前 taskId/runId/taskRevision 与稳定 messageKey；同条重试不换 messageKey。原生 CLI 文件还需稳定 commandKey；受管工具由宿主提供该字段，不手填宿主身份。只在正文写 @leader 不会把 progress 变为待答复问题。实际回复使用 kind=reply 和原 postId 的 replyTo，不把已收件当已读、已答复或已验收。通过当前宿主支持的群聊状态读取真实回复，不直接向受管成员 session send 输入，不借其他项目、成员或旧轮次身份通信。

外部交付按项目根AGENTS和[自动运行手册](../../manuals/automation.md)的实际模式执行。Main的草稿交付验收不是发布资格；自动模式仍需独立审核冻结版本、真实发布通道及平台回执。

## 产物清单

制作成员用 `scripts/artifact_manifest.py` 生成本轮清单，Main 用同一脚本的 `--check` 核对实际文件字节和 SHA256。任务身份从宿主当前任务读取。命令见[发布手册](../../manuals/publishing.md)。
