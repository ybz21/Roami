import { useEffect, useRef, useState } from 'react'
import { Spin } from 'antd'
import { agentDataKey } from './agent-data-cache'
import { api } from '../../../api'
import { useI18n } from '../../../i18n'
import { getHashParams } from '../../../route-hash'
import { cronJobRoute } from '../../cron/cron-api'
import type { InboxItem } from '../../inbox/InboxPage'
import AgentReminders from './AgentReminders'
import type { AgentInboxState } from './useAgentInbox'
import type { AgentNotice } from './agent-protocol'
import { usePagedAgentData } from './usePagedAgentData'
import { useBoundaryLoad } from './useBoundaryLoad'
import AgentPageBoundary from './AgentPageBoundary'
import { useAgentData } from './useAgentData'
import { notificationDestination } from './notification-destination'
import './agent-notifications.css'

function noticePreview(notice: AgentNotice, t: ReturnType<typeof useI18n>['t']) {
  switch (notice.notice_code) {
    case 'TURN_WATCHDOG_TIMEOUT': return t('agent.notification.turnTimeout')
    case 'TASK_QUEUE_STARVATION': return t('agent.notification.taskQueueStarvation')
    case 'SCHEDULED_WAKE_BLOCKED': return t('agent.notification.scheduledWakeBlocked')
    case 'SCHEDULED_WAKE_FAILED': return t('agent.notification.scheduledWakeFailed')
    case 'ACTION_APPROVAL_SLA': return t('agent.notification.approvalSla')
    case 'ACTION_APPROVAL_REJECTED': return t('agent.notification.approvalRejected')
    case 'ACTION_APPROVAL_NEEDS_HUMAN': return t('agent.notification.approvalNeedsHuman')
    case 'CONTEXT_COMPACT_STALLED':
      if (notice.notice_args?.member) return t('agent.notification.contextCompactStalled', { member: notice.notice_args.member })
      break
    case 'MEMBER_RETIREMENT_SUGGESTED':
      if (notice.notice_args?.member) return t('agent.notification.memberRetirementSuggested', { member: notice.notice_args.member })
      break
  }
  return (notice.summary ?? '').replace(/!?\[([^\]\n]+)\]\([^\n)]*(?:\)|$)/gu, '$1').replace(/`([^`]+)`/gu, '$1').replace(/\*\*([^*\n]+)\*\*/gu, '$1')
}

function formatScheduledBody(body: string | undefined, t: ReturnType<typeof useI18n>['t']) {
  if (!body) return ''
  const trimmed = body.trim()
  if (!trimmed.startsWith('{')) return body
  try {
    const parsed: unknown = JSON.parse(trimmed)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return body
    const record = parsed as Record<string, unknown>
    for (const field of ['error', 'message', 'reason', 'summary'] as const) {
      const value = record[field]
      if (typeof value === 'string' && value.trim()) return value.trim()
      if (field === 'error' && value && typeof value === 'object' && !Array.isArray(value)) {
        const nested = (value as Record<string, unknown>).message
        if (typeof nested === 'string' && nested.trim()) return nested.trim()
      }
    }
    return t('agent.notification.scheduledPayloadFallback')
  } catch {
    return body
  }
}

export default function AgentInbox({ inbox, select, onNavigate, conversationId, includeScheduled }: { conversationId?: string; includeScheduled?: boolean; inbox: AgentInboxState; onNavigate?: () => void; select: (cid: string, branch?: string, message?: string) => void }) {
  const { t } = useI18n()
  const cid = conversationId || inbox.conversations[0]?.id
  const scheduled = useAgentData<{ items: InboxItem[] }>(includeScheduled ? '/inbox?scope=cron&limit=50' : null, 5000, 15_000)
  if (!cid) {
    const sortedScheduled = [...(scheduled.value?.items ?? [])].sort((a, b) => b.at - a.at)
    return <div className="agent-notifications-body agent-inbox">
      <section className="agent-panel-list">
        {sortedScheduled.map(item => <ScheduledNoticeButton key={'cron:' + item.id} item={item} onNavigate={onNavigate} refresh={scheduled.refresh} />)}
        {inbox.unavailable ? <p role="alert">{t('agent.requestFailed')}<button type="button" className="tt-act" onClick={inbox.refresh}>{t('agent.retry')}</button></p> : <Spin />}
      </section>
    </div>
  }
  return <ConversationInbox key={agentDataKey('/agent/conversations/' + encodeURIComponent(cid))} conversationId={cid}
    inbox={inbox} select={select} onNavigate={onNavigate} scheduled={scheduled} />
}

type ScheduledInbox = ReturnType<typeof useAgentData<{ items: InboxItem[] }>>
type TimelineEntry =
  | { kind: 'cron'; at: number; item: InboxItem }
  | { kind: 'agent'; at: number; notice: AgentNotice }

function ScheduledNoticeButton({ item, onNavigate, refresh }: { item: InboxItem; onNavigate?: () => void; refresh: () => void }) {
  const { t, locale } = useI18n()
  const preview = formatScheduledBody(item.body, t)
  return <button type="button" className="agent-notice" data-unread={!item.read}
    onClick={() => {
      if (!item.read) void api('POST', '/inbox/read', { ids: [item.id] }).then(refresh).catch(() => {})
      const params = getHashParams().toString()
      onNavigate?.()
      location.hash = '#/' + cronJobRoute('runs', item.label) + (params ? '?' + params : '')
    }}>
    <b>{t(item.type === 'cron.error' ? 'cron.noticeFailed' : 'cron.noticeDone', { name: item.label })}</b>
    {preview && <span>{preview}</span>}
    <small>{new Date(item.at * 1000).toLocaleString(locale)}</small>
  </button>
}

function ConversationInbox({ inbox, select, onNavigate, conversationId, scheduled }: {
  conversationId: string; inbox: AgentInboxState; onNavigate?: () => void; scheduled: ScheduledInbox
  select: (cid: string, branch?: string, message?: string) => void
}) {
  const { t, locale } = useI18n()
  const [unreadOnly, setUnreadOnly] = useState(false), [busy, setBusy] = useState(false), [failed, setFailed] = useState(false)
  const query = '&conversationId=' + encodeURIComponent(conversationId)
  const summary = useAgentData<{ cursor: number; unread: number; conversationId?: string }>('/agent/notifications/summary?conversationId=' + encodeURIComponent(conversationId), 10000)
  const pages = usePagedAgentData<AgentNotice>('/agent/notification-list?limit=20&unreadOnly=' + unreadOnly + query, 10000)
  const scope = agentDataKey('/agent/notification-list' + query)
  const [acknowledged, setAcknowledged] = useState({ scope, cursor: 0 })
  const scopedSummary = summary.value?.conversationId === conversationId ? summary.value : undefined
  const readThrough = acknowledged.scope === scope ? acknowledged.cursor : 0
  const scheduledItems = scheduled.value?.items ?? []
  const scheduledUnread = scheduledItems.filter(item => !item.read)
  const visibleScheduled = unreadOnly ? scheduledUnread : scheduledItems
  const notices = pages.items.filter(n => n.conversation_id === conversationId && (!unreadOnly || !n.read && n.id > readThrough))
  const timeline: TimelineEntry[] = [
    ...visibleScheduled.map(item => ({ kind: 'cron' as const, at: item.at * 1000, item })),
    ...notices.map(notice => ({ kind: 'agent' as const, at: notice.created_ms, notice })),
  ].sort((a, b) => b.at - a.at)
  const container = useRef<HTMLDivElement>(null)
  useBoundaryLoad(container, () => { void pages.loadMore() }, pages.hasMore && !pages.loadingMore && !pages.moreFailed)
  const navigation = useRef(0)
  useEffect(() => () => { navigation.current++ }, [scope])
  const openNotice = async (notice: Pick<AgentNotice, 'conversation_id' | 'branch_id' | 'message_id'>) => {
    const version = ++navigation.current, origin = location.hash, nodeScope = scope
    setFailed(false)
    try {
      const destination = await notificationDestination(notice, inbox.conversations[0]?.id || '')
      if (version !== navigation.current || origin !== location.hash || nodeScope !== agentDataKey('/agent/notification-list' + query)) return
      if (destination) { onNavigate?.(); location.hash = destination }
      else select(notice.conversation_id, notice.branch_id, notice.message_id)
    } catch { if (version === navigation.current) setFailed(true) }
  }
  const markAll = async () => {
    setBusy(true); setFailed(false)
    const cursor = Math.max(scopedSummary?.cursor || 0, ...notices.map(n => n.id))
    try {
      const next = api('POST', '/agent/notifications/read?conversationId=' + encodeURIComponent(conversationId), { eventId: cursor })
        .then(() => { setAcknowledged({ scope, cursor }); pages.refresh(); summary.refresh() })
      const cronRead = scheduledUnread.length
        ? api('POST', '/inbox/read', { ids: scheduledUnread.map(item => item.id) }).then(scheduled.refresh)
        : undefined
      await Promise.all([next, cronRead])
    }
    catch { setFailed(true) }
    finally { setBusy(false); inbox.refresh() }
  }
  return <div ref={container} className="agent-notifications-body agent-inbox">
    <div className="agent-inbox-toolbar"><div role="group" aria-label={t('agent.notification.messages')}>
      <button type="button" className="tt-act" aria-pressed={!unreadOnly} onClick={() => setUnreadOnly(false)}>{t('agent.notification.all')}</button>
      <button type="button" className="tt-act" aria-pressed={unreadOnly} onClick={() => setUnreadOnly(true)}>{t('agent.notification.unread')}</button>
    </div><button type="button" className="tt-act" disabled={busy || !(scopedSummary?.unread ?? notices.filter(item => !item.read).length) && !scheduledUnread.length} onClick={() => { void markAll() }}>{t('agent.notification.readAll')}</button></div>
    {failed && <p role="alert">{t('agent.requestFailed')}</p>}
    {!unreadOnly && <section><h3>{t('agent.notification.reminders')}</h3><AgentReminders conversationId={conversationId} select={(cid, branch, message) => { void openNotice({ conversation_id: cid, branch_id: branch || '', message_id: message }) }} /></section>}
    <section className="agent-panel-list"><h3>{t('agent.notification.messages')}</h3>
      {pages.loading && <Spin />}
      {pages.failed && <p role="alert">{t('agent.requestFailed')}<button type="button" className="tt-act" onClick={pages.refresh}>{t('agent.retry')}</button></p>}
      {!pages.loading && !pages.failed && !timeline.length && <p className="agent-muted">{t('agent.noNotifications')}</p>}
      {timeline.map(entry => entry.kind === 'cron'
        ? <ScheduledNoticeButton key={'cron:' + entry.item.id} item={entry.item} onNavigate={onNavigate} refresh={scheduled.refresh} />
        : <button type="button" className="agent-notice" data-unread={!entry.notice.read && entry.notice.id > readThrough} key={'agent:' + entry.notice.id} onClick={() => { void openNotice(entry.notice) }}>
            <b>{entry.notice.title === 'New conversation' ? t('agent.new') : entry.notice.title}</b><span>{noticePreview(entry.notice, t)}</span><small>{new Date(entry.notice.created_ms).toLocaleString(locale)}</small>
          </button>)}
      <AgentPageBoundary more={pages.hasMore} loading={pages.loadingMore} failed={pages.moreFailed} load={() => { void pages.loadMore() }} />
    </section>
  </div>
}
