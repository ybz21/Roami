"""Default zh-CN copy for notification transports without a client locale."""

from roami_agent.protocol.errors import DomainError

DEFAULT_COPY = {
    "TURN_WATCHDOG_TIMEOUT": "本轮对话已超时。继续前请查看执行记录。",
    "TASK_QUEUE_STARVATION": "任务长时间等待分配。请在执行记录中查看阻塞原因。",
    "SCHEDULED_WAKE_BLOCKED": "定时唤醒持续受阻，已停止重试。请检查团队主会话。",
    "SCHEDULED_WAKE_FAILED": "团队定时唤醒连续失败两次（{code}）。请检查会话、模型路由和最近一次运行记录。",
    "MEMBER_RETIREMENT_SUGGESTED": "建议退休团队成员 {member}。请在团队成员列表中查看。",
    "CONTEXT_COMPACT_STALLED": "团队成员 {member} 的上下文压缩连续失败。请查看团队会话。",
    "ACTION_APPROVAL_SLA": "团队操作等待审批已超时。请查看待审批事项。",
    "ACTION_APPROVAL_REJECTED": "团队操作已驳回。请查看审批决定。",
    "ACTION_APPROVAL_NEEDS_HUMAN": "团队操作需要人工核对执行结果。请查看审批详情。",
}


def default_notice_text(notice_code, arguments):
    template = DEFAULT_COPY.get(notice_code)
    if template is None:
        raise DomainError("INVALID_NOTIFICATION")
    return template.format(**(arguments or {}))
