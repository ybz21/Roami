import { useWorkspaceStateStore } from '../../../view-state'
import { usePageActive } from '../../../page-activity'
import { agentTimeline, groupAgentTimeline } from './agent-timeline'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { App, Dropdown, Spin } from 'antd'
import { api } from '../../../api'
import type { AgentKind } from '../../../agent-kind'
import { ArrowDown, BellIcon, CalendarIcon, ChecklistIcon, CodeIcon, FileTextIcon, MoreIcon, NotebookIcon, PanelRightIcon, RefreshIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import { openAgentPage } from '../workspace/agent-page-route'
import { agentFailure } from './agent-request-failure'
import AgentWorkspaceRail from '../workspace/AgentWorkspaceRail'
import { useAgentWorkspace } from '../workspace/useAgentWorkspace'
import '../workspace/agent-workspace.css'
import { useAgentThread } from './useAgentThread'
import { useBoundaryLoad } from '../workspace/useBoundaryLoad'
import AgentPageBoundary from '../workspace/AgentPageBoundary'
import { agentDataKey, invalidateAgentData } from '../workspace/agent-data-cache'
import { useAgentDraft } from './useAgentDraft'
import { useAgentMessageFocus } from './useAgentMessageFocus'
import { useVisibleAgentReads } from './useVisibleAgentReads'
import type { AgentInboxState } from '../workspace/useAgentInbox'
import type { AgentMessage } from '../workspace/agent-protocol'
import type { AgentPreparedMessage, AgentRequestFields } from './agent-request-fields'
import { queuedRequestFields } from './agent-request-fields'
import AgentMessageView from './AgentMessageView'
import AgentTaskActivity from '../tasks/AgentTaskActivity'
import AgentActivity from '../workspace/AgentActivity'
import { mainTaskActivities, groupExecutionSteps } from '../tasks/main-task-activity'
import { useAgentAttachments } from './useAgentAttachments'
import { useAgentModels } from './useAgentModels'
import { MODEL_SETTINGS_CHANGED } from './agent-models'
import { useAgentOutbox } from '../workspace/useAgentOutbox'
import AgentConversationComposer from './AgentConversationComposer'
import AgentConversationDialogs, { type ConversationPanel } from './AgentConversationDialogs'
import './agent-chat.css'

const newKey = () => crypto.randomUUID()

export type HomeConversationProps = {
  cid: string; branch: string; focusMessage?: string; inactive?: boolean; node: string | null; inbox: AgentInboxState; inboxOpen: boolean
  select: (cid: string, branch?: string, message?: string) => void; notifications: () => void
  projects: { id: string; name: string }[]; onSession: (session: string) => void; onOverview: () => void
  mobileActionsHost?: HTMLElement | null
}
export type ProjectConversationBinding = {
  nativeModel?: string; modelControlsDisabled?: boolean; blockedReason?: string
  draftKey: string; ensureConversation: () => Promise<string>; isCurrent: () => boolean
  prepareContext: (text: string) => AgentPreparedMessage; displayText: (text: string, content?: AgentMessage['content']) => string
  revivePending?: (saved: Record<string, unknown>) => { fields?: AgentRequestFields; receiptFields?: AgentRequestFields } | undefined
  onUpdated?: () => void; onCurrentBranch?: () => void
  inputLabel: string; placeholder: string; sendLabel: string
}
type Props = Omit<Partial<HomeConversationProps>, 'cid' | 'node'> & {
  cid: string; node: string | null; project?: ProjectConversationBinding
}
const noop = () => {}
export default function AgentConversation({ cid, branch = '', focusMessage = '', inactive = false, node, inbox, inboxOpen = false, select = noop, notifications = noop, projects = [], onSession = noop, mobileActionsHost, project }: Props) {
  const pageActive = usePageActive()
  const { t } = useI18n(), { phone, size } = useLayout(), { message, modal } = App.useApp()
  const thread = useAgentThread(cid, branch, node, focusMessage)
  const workspace = useAgentWorkspace(node), wide = !project && size === 'large'
  const workspaceSelectionKey = 'roami.task.selection.' + (node || 'local') + ':' + cid
  const [workspaceTask, editWorkspaceTask] = useAgentDraft(workspaceSelectionKey)
  const setWorkspaceTask = (value: string) => { editWorkspaceTask(value); try { if (value) localStorage.setItem(workspaceSelectionKey, value); else localStorage.removeItem(workspaceSelectionKey) } catch { /* Keep selection in memory. */ } }
  const openWorkspaceTask = (id: string) => { setWorkspaceTask(id); workspace.change({ open: true, tab: 'tasks' }) }
  const [sending, setSending] = useState(false)
  const [target, setTarget] = useState('direct'), [executor, setExecutor] = useState<AgentKind>('codex')
  const [panel, setPanel] = useState<ConversationPanel>(null)
  const showPanel = (next: Exclude<ConversationPanel, null>) => {
    if (!project && phone && next !== 'context') { openAgentPage(next); return }
    if (wide && next !== 'context') { workspace.change({ open: true, tab: next }); setWorkspaceTask(''); setPanel(null) }
    else setPanel(next)
  }
  const [source, setSource] = useState<AgentMessage | null>(null)
  const [error, setError] = useState('')
  const [jumpLatest, setJumpLatest] = useState(false), [dragging, setDragging] = useState(false)
  const models = useAgentModels(node)
  const [modelRequest, setModelRequest] = useState(0)
  const scroll = useRef<HTMLDivElement>(null), threadContent = useRef<HTMLDivElement>(null), stick = useRef(true), sendingRef = useRef(false)
  const activeCID = useRef(cid); activeCID.current = cid
  const pending = useRef<{ text: string; payload?: string; fields?: AgentRequestFields; receiptFields?: AgentRequestFields; target: string; executor: string; cid: string; key: string; attachmentIds: string[]; scope: string } | null>(null)
  const pendingOwner = useRef('')
  const createKey = useMemo(newKey, [cid, node])
  const draftKey = project?.draftKey || `roami.agent.draft.${node || 'local'}.${cid || 'new'}`
  const [draft, setDraft] = useAgentDraft(draftKey)
  if (pendingOwner.current !== draftKey) {
    pendingOwner.current = draftKey; pending.current = null
    if (project) {
      try {
        const saved = JSON.parse(localStorage.getItem(draftKey + ':pending') || 'null')
        if (saved && typeof saved.text === 'string' && typeof saved.payload === 'string' && typeof saved.key === 'string') {
          const revived = project?.revivePending?.(saved)
          pending.current = { ...saved, text: saved.text.trim(), target: 'direct', executor: 'codex', cid: saved.conversationId || saved.cid || '', attachmentIds: saved.attachmentIds || [], scope: draftKey,
            fields: saved.fields || revived?.fields, receiptFields: saved.receiptFields || revived?.receiptFields }
        }
      } catch { /* Preserve malformed receipts for explicit recovery. */ }
    }
  }
  const store = useWorkspaceStateStore()
  const readingScope = useMemo(() => cid ? store.node(node).child('page', project ? 'project-main' : 'agent-chat', draftKey, cid, branch) : null, [Boolean(project), store, node, draftKey, cid, branch])
  const scrollStorageKey = cid ? `roami.agent.scroll:${node || 'local'}:${cid}:${branch}` : ''
  const restoredScroll = useRef<typeof readingScope>(null)
  const pendingRestoreTop = useRef<number | null>(null)
  useLayoutEffect(() => {
    const element = scroll.current
    if (!readingScope || !element) return
    return () => {
      const next = { top: element.scrollTop, follow: stick.current }
      readingScope.set('scroll', next, 'view')
      if (scrollStorageKey) {
        try { sessionStorage.setItem(scrollStorageKey, JSON.stringify(next)) } catch {}
      }
    }
  }, [readingScope, scrollStorageKey])
  useLayoutEffect(() => {
    const pane = scroll.current
    const inner = threadContent.current
    if (!pane || !inner || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => {
      if (pane.clientHeight === 0) return
      if (stick.current) {
        pane.scrollTop = pane.scrollHeight
      } else if (pendingRestoreTop.current !== null) {
        pane.scrollTop = pendingRestoreTop.current
        if (pane.scrollHeight >= pendingRestoreTop.current + pane.clientHeight) {
          pendingRestoreTop.current = null
        }
      }
    })
    observer.observe(inner)
    observer.observe(pane)
    return () => observer.disconnect()
  }, [cid, branch])
  const activeScope = useRef(draftKey); activeScope.current = draftKey
  const draftRef = useRef(draft); draftRef.current = draft
  const attachments = useAgentAttachments(draftKey)
  const mainCID = project ? cid : inbox?.conversations[0]?.id
  const completed = useRef(new Set<string>())
  useEffect(() => {
    const fresh = (thread.view?.messages || []).filter(item => item.role === 'assistant' && item.status === 'completed' && !completed.current.has(item.id))
    if (fresh.length) { fresh.forEach(item => completed.current.add(item.id)); project?.onUpdated?.() }
  }, [thread.view?.messages, project?.onUpdated])
  useEffect(() => {
    if (pageActive && !inactive && !inboxOpen && cid === mainCID && inbox?.cursor && thread.view && inbox.cursor > thread.view.snapshotCursor) thread.refresh()
  }, [pageActive, inactive, inboxOpen, cid, mainCID, inbox?.cursor, thread.view?.snapshotCursor, thread.refresh])
  const historical = !!thread.view && (thread.view.branchId !== thread.view.conversation.active_branch_id || (!!mainCID && cid !== mainCID))
  const readOnly = historical || (!project && !mainCID)
  const running = thread.view?.turns.some((item) => item.state === 'running' || item.state === 'queued') || false
  const compact = thread.view?.compaction
  const compacting = compact?.state === 'queued' || compact?.state === 'running' || compact?.state === 'started'
  const outboxReady = !project?.blockedReason && !readOnly && !sending && !compacting && thread.connected && thread.view?.conversation.id === cid
  const outbox = useAgentOutbox(project ? draftKey + ':' + cid : draftKey, outboxReady, !running, async item => {
    if (project && !project.isCurrent()) throw new Error('Conversation changed')
    const owner = draftKey, origin = cid
    const queued = item as unknown as Record<string, unknown>
    const queuedFields = queuedRequestFields(queued)
    const receiptFields = item.receiptFields || (Object.keys(queuedFields).length ? queuedFields : undefined)
    const { data } = await api('POST', `/agent/conversations/${encodeURIComponent(origin)}/messages`, { requestKey: item.id, text: item.payload ?? item.text, attachmentIds: item.attachments.map(file => file.id), ...queuedFields })
    if (activeScope.current !== owner || project && !project.isCurrent()) return
    if (data.kind === 'message') thread.accepted(data, item.text, receiptFields)
    thread.refresh(); inbox?.refresh()
  }, project ? text => project.prepareContext(text) : undefined)
  const bodies = useMemo(() => (thread.view?.messages || []).filter(m => m.role === 'user' || m.role === 'assistant').map(m => project && m.role === 'user' && m.content.text ? { ...m, content: { ...m.content, text: project.displayText(m.content.text, m.content) } } : m), [thread.view?.messages, project?.displayText])
  const settledDispatches = useMemo(() => new Set(bodies.filter(m => ['completed', 'failed'].includes(m.content.sessionReply?.status || '')).map(m => m.content.sessionReply!.dispatchId)), [bodies])
  const timeline = useMemo(() => groupAgentTimeline(agentTimeline(bodies, mainTaskActivities(thread.view?.activities || []))), [bodies, thread.view?.activities])
  const visible = useMemo(() => bodies.filter(m => m.content.text || m.content.replyPreview?.text || m.content.question || m.content.taskStatus || m.content.attachments?.length || m.status === 'streaming'), [bodies])
  const history = { entries: timeline }
  const prepend = useRef<{ top: number; height: number } | null>(null)
  const older = () => {
    if (!scroll.current || thread.loadingOlder) return
    prepend.current = { top: scroll.current.scrollTop, height: scroll.current.scrollHeight }
    stick.current = false
    void thread.loadOlder()
  }
  useBoundaryLoad(scroll, older, !!thread.view?.page?.hasMore && !thread.loadingOlder && !thread.olderFailed, 'start')
  useLayoutEffect(() => {
    if (!thread.loadingOlder && prepend.current && scroll.current) {
      scroll.current.scrollTop = prepend.current.top + scroll.current.scrollHeight - prepend.current.height
      prepend.current = null
    }
  }, [thread.view?.messages, thread.loadingOlder])
  const eventIds = history.entries.map(entry => entry.message?.completedEventId || '').join(',')
  useVisibleAgentReads(pageActive && !inactive && !panel && !source && !inboxOpen ? cid : '', scroll, eventIds, inbox?.refresh || noop)

  useEffect(() => {
    if (pageActive && !project && !inactive && mainCID && !branch && !focusMessage && cid !== mainCID) select(mainCID)
    if (!project && cid === mainCID) { try { localStorage.setItem(`roami.agent.last.${node || 'local'}`, cid) } catch {} }
  }, [cid, mainCID, branch, focusMessage, node, select, inactive, project, pageActive])

  useEffect(() => {
    if (!project) stick.current = true
    setError(''); setWorkspaceTask(''); setPanel(null); setSource(null)
    if (!sendingRef.current || pending.current?.cid !== cid) {
      setTarget('direct')
    }
  }, [draftKey])
  useLayoutEffect(() => {
    const pane = scroll.current
    if (!pane) return
    if (readingScope && restoredScroll.current !== readingScope && thread.view?.conversation.id === cid) {
      let saved = readingScope.get<{ top: number; follow: boolean }>('scroll')
      if (!saved && scrollStorageKey) {
        try {
          const raw = sessionStorage.getItem(scrollStorageKey)
          if (raw) {
            const parsed = JSON.parse(raw) as { top?: number; follow?: boolean }
            if (parsed && typeof parsed.top === 'number' && typeof parsed.follow === 'boolean') {
              saved = { top: parsed.top, follow: parsed.follow }
            }
          }
        } catch {}
      }
      restoredScroll.current = readingScope
      if (saved && !focusMessage && !saved.follow && saved.top > 0) {
        stick.current = false
        pendingRestoreTop.current = saved.top
        pane.scrollTop = saved.top
        if (pane.clientHeight > 0 && pane.scrollHeight >= saved.top + pane.clientHeight) {
          pendingRestoreTop.current = null
        }
        setJumpLatest(true)
      } else if (!focusMessage) {
        stick.current = true
        pendingRestoreTop.current = null
        setJumpLatest(false)
      }
    }
    if (stick.current) pane.scrollTop = pane.scrollHeight
  }, [thread.view?.messages, thread.view?.activities, cid, readingScope, scrollStorageKey, focusMessage])
  useAgentMessageFocus(scroll, cid, branch, focusMessage, visible.map((item) => item.id).join(','), stick)
  const changeDraft = (value: string) => { draftRef.current = value; setDraft(value); try { localStorage.setItem(draftKey, value) } catch {} }
  const ensureConversation = async () => {
    if (project) return project.ensureConversation()
    if (cid) return cid
    const { data } = await api('POST', '/agent/main-conversation', { requestKey: createKey })
    if (activeCID.current === cid) {
      const destination = `roami.agent.draft.${node || 'local'}.${data.id}`
      attachments.transfer(destination)
      setDraft(draftRef.current, destination)
      try { localStorage.setItem(destination, draftRef.current); localStorage.removeItem(draftKey) } catch {}
      if (pending.current?.scope === draftKey) pending.current.scope = destination
      select(data.id)
    }
    inbox?.refresh(); return data.id as string
  }
  const submit = async (text = draft, consumeDraft = true, direct = false) => {
    const destination = direct ? 'direct' : target
    const attachmentIds = consumeDraft ? attachments.ids : []
    const value = text.trim()
    if (project?.blockedReason || (project && !project.isCurrent()) || (!value && !attachmentIds.length) || (consumeDraft && attachments.blocked) || sendingRef.current || readOnly || (destination !== 'direct' && !value.startsWith('/') && value.length > 20000)) return
    sendingRef.current = true; setSending(true); setError('')
    let request = pending.current
    try {
      const origin = await ensureConversation()
      if (!request || request.text !== value || request.target !== destination || request.executor !== executor || JSON.stringify(request.attachmentIds) !== JSON.stringify(attachmentIds) || (cid && !project && request.cid !== cid)) {
        const prepared = project?.prepareContext(value)
        const extension = typeof prepared === 'string' ? undefined : prepared
        request = { text: value, payload: extension?.payload ?? (typeof prepared === 'string' ? prepared : value), fields: extension?.fields, receiptFields: extension?.receiptFields, target: destination, executor, cid, key: newKey(), attachmentIds, scope: draftKey }
        pending.current = request
      }
      if (project && request.cid && request.cid !== origin) throw new Error('Project Main changed')
      request.cid = origin
      if (project) localStorage.setItem(request.scope + ':pending', JSON.stringify(request))
      const current = () => activeScope.current === request.scope && (!project || project.isCurrent()) && (activeCID.current === origin || (!activeCID.current && !cid))
      if (!current()) return
      if (destination !== 'direct' && !value.startsWith('/')) {
        await api('POST', '/agent/tasks', { conversationId: origin, goal: value, requestKey: request.key, executor,
          target: destination === 'loose' ? { kind: 'new_session' } : { kind: 'project', projectId: destination.slice(8) } })
        invalidateAgentData(agentDataKey('/agent/tasks?conversationId=' + encodeURIComponent(origin)))
        if (current()) { setTarget('direct'); showPanel('tasks') }
      } else {
        const { data } = await api('POST', `/agent/conversations/${encodeURIComponent(origin)}/messages`, { requestKey: request.key, text: request.payload ?? value, attachmentIds: request.attachmentIds, ...(request.fields || {}) })
        if (request.attachmentIds.length) attachments.clear(request.scope)
        if (!current()) { inbox?.refresh(); return }
        if (data.kind === 'ui_action' && data.action === 'model') {
          setModelRequest(value => value + 1)
        }
        else if (data.kind === 'model') { if (data.executor) message.info(data.model); else { window.dispatchEvent(new Event(MODEL_SETTINGS_CHANGED)); message.success(t('agent.models.switched', { name: data.model })) } }
        else if (data.kind === 'ui_action') showPanel(data.action === 'tasks' ? 'tasks' : 'memory')
        else if (data.kind === 'commands') showPanel('context')
        else if (data.kind === 'compaction') { thread.accepted(data, ''); setPanel(null) }
        else if (data.kind === 'status') showPanel('context')
        else if (data.kind === 'message' && origin === cid) thread.accepted(data, value, request.receiptFields)
      }
      if (!current()) { inbox?.refresh(); return }
      if (pending.current === request) { pending.current = null; if (project) localStorage.removeItem(request.scope + ':pending') }
      if (consumeDraft && draftRef.current.trim() === value) { setDraft('', request.scope); try { localStorage.removeItem(request.scope) } catch {} }; thread.refresh(); inbox?.refresh(); stick.current = true
      if (consumeDraft && !project) { try { localStorage.removeItem(`roami.agent.draft.${node || 'local'}.new`) } catch {} }
      return true
    } catch (reason) {
      const owner = request?.cid || cid
      if ((!project || project.isCurrent()) && activeScope.current === (request?.scope || draftKey) && (project || activeCID.current === owner || (!activeCID.current && !cid))) {
        setError(agentFailure(reason, t))
      }
    }
    finally { sendingRef.current = false; setSending(false) }
  }
  const action = async (path: string, body: any = {}) => {
    if (project && !project.isCurrent()) return
    try { await api('POST', path, body); thread.refresh(); inbox?.refresh() } catch (reason) { message.error(agentFailure(reason, t)) }
  }
  const beginMemory = useCallback((m: AgentMessage) => { setSource(m) }, [])
  const deleteMessage = (item: AgentMessage) => {
    if (project || readOnly || !cid) return
    modal.confirm({
      title: t('agent.deleteMessageTitle'),
      content: t('agent.deleteMessageConfirm'),
      okText: t('agent.deleteMessageAction'),
      cancelText: t('common.cancel'),
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await api('DELETE', `/agent/conversations/${encodeURIComponent(cid)}/messages/${encodeURIComponent(item.id)}`)
          thread.remove(item.id)
          thread.refresh()
          inbox?.refresh()
          message.success(t('agent.messageDeleted'))
        } catch (reason) {
          message.error(agentFailure(reason, t))
        }
      },
    })
  }
  const deleteRef = useRef(deleteMessage); deleteRef.current = deleteMessage
  const confirmDelete = useCallback((item: AgentMessage) => deleteRef.current(item), [])
  const submitRef = useRef(submit); submitRef.current = submit
  const answer = useCallback(async (text: string) => await submitRef.current(text, false, true) === true, [])
  const addFiles = async (files: File[]) => {
    if (sending || readOnly || project && !project.isCurrent() || !files.length) return
    setTarget('direct')
    if (!await attachments.add(files)) message.error(t('agent.composer.fileLimit'))
  }
  const enqueue = () => {
    if (readOnly || sendingRef.current || attachments.blocked || target !== 'direct' || !cid || (!draft.trim() && !attachments.ids.length)) return
    if (!outbox.enqueue(draft.trim(), attachments.items.flatMap(item => item.reference ? [item.reference] : []))) { message.error(t('agent.outbox.storageFailed')); return }
    changeDraft(''); attachments.clear()
  }
  const queueDraft = !pending.current && !!cid && target === 'direct' && !draft.trim().startsWith('/') && (running || compacting || outbox.items.length > 0)
  const sendDraft = () => { if (queueDraft) enqueue(); else void submit() }
  const contextRevision = `${thread.view?.turns.map(turn => turn.id + ':' + turn.state).join(',')}:${thread.view?.messages[thread.view.messages.length - 1]?.id}:${thread.view?.messages[thread.view.messages.length - 1]?.status}:${compact?.state}`
  const moreMenu = { items: [
    { key: 'debug', label: t('agent.debug'), icon: <CodeIcon size={16} /> },
    ...(!wide ? [
      { key: 'memory', label: t('agent.memory'), icon: <NotebookIcon size={16} /> },
      { key: 'calendar', label: t('agent.calendar'), icon: <CalendarIcon size={16} /> },
    ] : []),
  ], onClick: ({ key }: { key: string }) => { if (key === 'debug' || key === 'calendar') openAgentPage(key); else showPanel(key as 'tasks' | 'memory') } }
  const railActions = <Dropdown trigger={['click']} menu={moreMenu}><button type="button" className="tt-act" aria-label={t('agent.composer.conversationMenu')}><MoreIcon size={18} /></button></Dropdown>
  const conversationActions = <>
    <button type="button" className="tt-act" onClick={() => showPanel('tasks')}><ChecklistIcon size={18} />{t('agent.workspace.tasks')}</button>
    {railActions}
    <button type="button" className="tt-act agent-bell" aria-label={t('agent.notifications')} onClick={notifications}><BellIcon />{!!inbox?.unread && <span className="agent-badge">{inbox?.unread > 99 ? '99+' : inbox?.unread}</span>}</button>
  </>
  const latestUserSeq = useMemo(() => bodies.reduce((seq, m) => m.role === 'user' ? Math.max(seq, m.seq) : seq, 0), [bodies])

  return <div className="agent-workspace" style={inactive ? { display: 'none' } : undefined}><section className={`agent-chat${dragging ? ' is-dragging' : ''}`} aria-label={t('agent.title')}
    onDragOver={event => { if (event.dataTransfer.types.includes('Files')) { event.preventDefault(); setDragging(true) } }}
    onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDragging(false) }}
    onDrop={event => { if (event.dataTransfer.files.length) { event.preventDefault(); setDragging(false); void addFiles(Array.from(event.dataTransfer.files)) } }}>
    {!project && !phone && !(wide && workspace.open) && <div className="agent-chat-actions">
      {conversationActions}
      {wide && <button type="button" className="tt-act" aria-label={t('agent.workspace.toggle')} title={t('agent.workspace.title')} aria-pressed={workspace.open} onClick={() => workspace.change({ open: true })}><PanelRightIcon size={18} /></button>}
    </div>}
    {pageActive && !project && !inactive && phone && mobileActionsHost && createPortal(
      <>
        <button type="button" className="tt-mobile-topbar-icon" aria-label={t('agent.workspace.tasks')} onClick={() => showPanel('tasks')}><ChecklistIcon size={20} /></button>
        <Dropdown trigger={['click']} menu={moreMenu}><button type="button" className="tt-mobile-topbar-icon" aria-label={t('agent.composer.conversationMenu')}><MoreIcon size={20} /></button></Dropdown>
      </>, mobileActionsHost)}
    {(inbox?.unavailable || thread.failed) && <div className="agent-feedback" role="status"><span>{t(thread.view ? 'agent.reconnecting' : 'agent.unavailable')}</span><button type="button" className="tt-act" aria-label={t('agent.retry')} onClick={() => { inbox?.refresh(); thread.refresh() }}><RefreshIcon /></button></div>}
    {historical && <div className="agent-feedback"><span>{t('agent.historicalBranch')}</span><button type="button" className="tt-act" onClick={() => project ? project.onCurrentBranch?.() : select(mainCID || cid)}>{t('agent.currentConversation')}</button></div>}
    <div className="agent-reading">
      <div className="agent-messages" role="region" aria-label={t('agent.title')} tabIndex={0} data-pagination-edge="start" ref={scroll} onScroll={() => { const element = scroll.current; if (element) { pendingRestoreTop.current = null; stick.current = element.scrollHeight - element.scrollTop - element.clientHeight < 80; setJumpLatest(!stick.current); if (scrollStorageKey) { try { sessionStorage.setItem(scrollStorageKey, JSON.stringify({ top: element.scrollTop, follow: stick.current })) } catch {} } } }}>
        <div ref={threadContent} className="agent-thread conversation-transcript"><AgentPageBoundary earlier more={!!thread.view?.page?.hasMore} loading={!!thread.loadingOlder} failed={!!thread.olderFailed} load={older} />{thread.loading && <Spin />}{history.entries.map(entry => entry.message ? <AgentMessageView key={entry.id} conversationId={cid} branchId={thread.view?.branchId} transformText={project?.displayText} item={entry.message} node={node} focused={entry.id === focusMessage} readOnly={readOnly} remember={beginMemory} onDelete={!project && !readOnly ? confirmDelete : undefined} canAnswer={!readOnly && !sending && entry.message.seq > latestUserSeq && !settledDispatches.has(entry.message.content.sessionReply?.dispatchId || '')} answer={answer} /> : <div key={entry.id} className="agent-execution-steps">{groupExecutionSteps(entry.activities).map(group => group[0].kind === 'tool' ? <AgentActivity key={group[0].id} items={group} onSession={onSession} conversationId={cid} branchId={thread.view?.branchId} /> : <AgentTaskActivity key={group[0].id} items={group} onTask={id => { if (project) { setWorkspaceTask(id); setPanel('tasks') } else if (phone || !wide) openAgentPage('tasks', id); else openWorkspaceTask(id) }} />)}</div>)}</div>
      </div>
      {jumpLatest && <button type="button" className="agent-jump-latest" aria-label={t('agent.composer.latest')} onClick={() => { stick.current = true; scroll.current?.scrollTo({ top: scroll.current.scrollHeight, behavior: 'smooth' }); setJumpLatest(false) }}><ArrowDown size={18} /></button>}
    </div>
    {error && <div className="agent-feedback error" role="alert">{error}</div>}
    <AgentConversationComposer cid={cid} node={node} draftKey={draftKey} draft={draft} onDraftChange={changeDraft}
      onVoiceResult={text => changeDraft(draftRef.current + (draftRef.current ? '\n' : '') + text)}
      phone={phone} pageActive={pageActive} inactive={inactive} project={project} projects={projects}
      target={target} onTargetChange={setTarget} executor={executor} onExecutorChange={setExecutor}
      sending={sending} readOnly={readOnly} historical={historical} running={running} compacting={compacting}
      compaction={compact} contextRevision={contextRevision} models={models} modelRequest={modelRequest}
      attachments={attachments} outbox={outbox} outboxReady={outboxReady} queueDraft={queueDraft}
      onSend={sendDraft} onSubmitCommand={(command, consumeDraft) => { void submit(command, consumeDraft) }}
      onStop={() => { void action(`/agent/conversations/${encodeURIComponent(cid)}/messages`, { requestKey: newKey(), text: '/stop' }) }}
      onOpenContext={() => showPanel('context')} onAddFiles={addFiles} />
    {dragging && <div className="agent-drop-zone"><FileTextIcon size={24} /><span>{t('agent.composer.dropFiles')}</span></div>}
    <AgentConversationDialogs cid={cid} branch={branch} node={node} phone={phone} project={project} projects={projects}
      panel={panel} onClosePanel={() => setPanel(null)} workspaceTask={workspaceTask} onSelectWorkspaceTask={setWorkspaceTask}
      compaction={compact} running={running} readOnly={readOnly} onSession={onSession}
      onChanged={() => { thread.refresh(); inbox?.refresh() }} onSelectConversation={select} onMemoryError={setError}
      onCompact={() => { void submit('/compact', false) }}
      onCancelCompaction={() => { if (compact) void action(`/agent/conversations/${encodeURIComponent(cid)}/compactions/${encodeURIComponent(compact.operationId)}/cancel`) }}
      onInsertCommand={changeDraft} memorySource={source} onCloseMemory={() => setSource(null)} />
  </section>
  {inbox && !inactive && wide && workspace.open && <AgentWorkspaceRail key={`${node || 'local'}:${cid}:${thread.view?.branchId || ''}`} cid={cid} connected={thread.connected} actions={railActions} inbox={inbox} tab={workspace.tab} task={workspaceTask} change={tab => { workspace.change({ tab }); setWorkspaceTask('') }} close={() => workspace.change({ open: false })} onTask={openWorkspaceTask} onSession={onSession} onChanged={() => { thread.refresh(); inbox?.refresh() }} onDispatchTodo={!readOnly ? (prompt => { void submit(prompt, false) }) : undefined} projects={projects} select={select} />}
  </div>
}
