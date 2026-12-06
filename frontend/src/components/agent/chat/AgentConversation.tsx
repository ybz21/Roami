import { useWorkspaceStateStore } from '../../../view-state'
import { usePageActive } from '../../../page-activity'
import { agentTimeline, groupAgentTimeline } from './agent-timeline'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { App, Dropdown, Input, Modal, Spin } from 'antd'
import { api } from '../../../api'
import { useRegisteredAgents } from '../../../agent-registry'
import { agentName, isAgentKind, type AgentKind } from '../../../agent-kind'
import { AgentLogo, ArrowDown, BellIcon, ChecklistIcon, ChevronDown, ClockIcon, CloseIcon, CodeIcon, FileTextIcon, MoreIcon, NotebookIcon, PanelRightIcon, RefreshIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import MobileSubPage from '../../MobileSubPage'
import ModelSelectionFields, { defaultModelChoice, modelChoiceRequest, type ModelChoice } from '../../capabilities/models/ModelSelectionFields'
import AgentMemory from '../memory/AgentMemory'
import { openAgentPage } from '../workspace/agent-page-route'
import AgentTasks from '../tasks/AgentTasks'
import { agentFailure } from './agent-request-failure'
import AgentWorkspaceRail from '../workspace/AgentWorkspaceRail'
import { useAgentWorkspace } from '../workspace/useAgentWorkspace'
import '../workspace/agent-workspace.css'
import { useAgentThread } from './useAgentThread'
import { useAgentData } from '../workspace/useAgentData'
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
import AgentComposerPlus from './AgentComposerPlus'
import AgentDraftFiles from './AgentDraftFiles'
import ConversationComposer from '../../chat/ConversationComposer'
import VoiceInput from '../../chat/VoiceInput'
import AgentMessageView from './AgentMessageView'
import AgentTaskActivity from '../tasks/AgentTaskActivity'
import AgentCompactionStatus from './AgentCompactionStatus'
import AgentContextDetails from './AgentContextDetails'
import AgentActivity from '../workspace/AgentActivity'
import { mainTaskActivities, groupExecutionSteps } from '../tasks/main-task-activity'
import { useAgentAttachments } from './useAgentAttachments'
import { useAgentModels } from './useAgentModels'
import { MODEL_SETTINGS_CHANGED } from './agent-models'
import { useAgentOutbox } from '../workspace/useAgentOutbox'
import AgentOutbox from '../workspace/AgentOutbox'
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
  const rsi = useAgentData<{ developmentRsi: boolean }>(project ? null : '/agent/status', 60_000)
  const workspace = useAgentWorkspace(node), wide = !project && size === 'large'
  const workspaceSelectionKey = 'roami.task.selection.' + (node || 'local') + ':' + cid
  const [workspaceTask, editWorkspaceTask] = useAgentDraft(workspaceSelectionKey)
  const setWorkspaceTask = (value: string) => { editWorkspaceTask(value); try { if (value) localStorage.setItem(workspaceSelectionKey, value); else localStorage.removeItem(workspaceSelectionKey) } catch { /* Keep selection in memory. */ } }
  const openWorkspaceTask = (id: string) => { setWorkspaceTask(id); workspace.change({ open: true, tab: 'tasks' }) }
  const [sending, setSending] = useState(false)
  const agents = useRegisteredAgents().filter(agent => agent.managed !== false)
  const [target, setTarget] = useState('direct'), [executor, setExecutor] = useState<AgentKind>('codex')
  const [taskModel, setTaskModel] = useState<ModelChoice>(defaultModelChoice)
  const [taskModelOpen, setTaskModelOpen] = useState(false)
  const taskModelTrigger = useRef<HTMLButtonElement>(null)
  const nativeTask = !project && target !== 'direct' && executor === 'native'
  const closeTaskModel = () => {
    setTaskModelOpen(false)
    requestAnimationFrame(() => taskModelTrigger.current?.focus({ preventScroll: true }))
  }
  const [panel, setPanel] = useState<'tasks' | 'memory' | 'context' | null>(null)
  const showPanel = (next: 'tasks' | 'memory' | 'context') => {
    if (!project && phone && next !== 'context') { openAgentPage(next); return }
    if (wide && next !== 'context') { workspace.change({ open: true, tab: next }); setWorkspaceTask(''); setPanel(null) }
    else setPanel(next)
  }
  const [source, setSource] = useState<AgentMessage | null>(null)
  const [memoryTitle, setMemoryTitle] = useState(''), [memoryBody, setMemoryBody] = useState('')
  const [error, setError] = useState('')
  const [commandsDismissed, setCommandsDismissed] = useState(false)
  const [commandsOpen, setCommandsOpen] = useState(false), [commandIndex, setCommandIndex] = useState(0)
  const [jumpLatest, setJumpLatest] = useState(false), [dragging, setDragging] = useState(false)
  const fileInput = useRef<HTMLInputElement>(null)
  const models = useAgentModels(node)
  const [modelRequest, setModelRequest] = useState(0)
  const scroll = useRef<HTMLDivElement>(null), stick = useRef(true), sendingRef = useRef(false)
  const activeCID = useRef(cid); activeCID.current = cid
  const pending = useRef<{ text: string; payload?: string; fields?: AgentRequestFields; receiptFields?: AgentRequestFields; target: string; executor: string; modelChoice?: ModelChoice; cid: string; key: string; attachmentIds: string[]; scope: string } | null>(null)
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
  const readingScope = useMemo(() => project && cid ? store.node(node).child('page', 'project-main', draftKey, cid, branch) : null, [Boolean(project), store, node, draftKey, cid, branch])
  const restoredScroll = useRef<typeof readingScope>(null)
  useLayoutEffect(() => {
    const element = scroll.current
    if (!readingScope || !element) return
    return () => { readingScope.set('scroll', { top: element.scrollTop, follow: stick.current }, 'view') }
  }, [readingScope])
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
    setTaskModelOpen(false); setTaskModel(defaultModelChoice)
    if (!sendingRef.current || pending.current?.cid !== cid) {
      setTarget('direct')
    }
  }, [draftKey])
  useLayoutEffect(() => {
    const pane = scroll.current
    if (!pane) return
    if (readingScope && restoredScroll.current !== readingScope && thread.view?.conversation.id === cid) {
      const saved = readingScope.get<{ top: number; follow: boolean }>('scroll')
      restoredScroll.current = readingScope
      if (saved && !focusMessage) { stick.current = saved.follow; if (!saved.follow) pane.scrollTop = saved.top }
    }
    if (stick.current) pane.scrollTop = pane.scrollHeight
  }, [thread.view?.messages, thread.view?.activities, cid, readingScope, focusMessage])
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
    const modelChoice = destination !== 'direct' && !value.startsWith('/') && nativeTask ? taskModel : undefined
    if (project?.blockedReason || (project && !project.isCurrent()) || (!value && !attachmentIds.length) || (consumeDraft && attachments.blocked) || sendingRef.current || readOnly || (destination !== 'direct' && !value.startsWith('/') && value.length > 20000)) return
    sendingRef.current = true; setSending(true); setError('')
    let request = pending.current
    try {
      const origin = await ensureConversation()
      const modelChanged = request?.modelChoice?.model !== modelChoice?.model || request?.modelChoice?.freeOnly !== modelChoice?.freeOnly
      if (!request || request.text !== value || request.target !== destination || request.executor !== executor || modelChanged || JSON.stringify(request.attachmentIds) !== JSON.stringify(attachmentIds) || (cid && !project && request.cid !== cid)) {
        const prepared = project?.prepareContext(value)
        const extension = typeof prepared === 'string' ? undefined : prepared
        request = { text: value, payload: extension?.payload ?? (typeof prepared === 'string' ? prepared : value), fields: extension?.fields, receiptFields: extension?.receiptFields, target: destination, executor, modelChoice, cid, key: newKey(), attachmentIds, scope: draftKey }
        pending.current = request
      }
      if (project && request.cid && request.cid !== origin) throw new Error('Project Main changed')
      request.cid = origin
      if (project) localStorage.setItem(request.scope + ':pending', JSON.stringify(request))
      const current = () => activeScope.current === request.scope && (!project || project.isCurrent()) && (activeCID.current === origin || (!activeCID.current && !cid))
      if (!current()) return
      if (destination !== 'direct' && !value.startsWith('/')) {
        await api('POST', '/agent/tasks', { conversationId: origin, goal: value, requestKey: request.key, executor,
          ...(request.modelChoice ? modelChoiceRequest(request.modelChoice) : {}),
          target: destination === 'loose' ? { kind: 'new_session' } : { kind: 'project', projectId: destination.slice(8) } })
        invalidateAgentData(agentDataKey('/agent/tasks?conversationId=' + encodeURIComponent(origin)))
        if (current()) { setTarget('direct'); setTaskModel(defaultModelChoice); setTaskModelOpen(false); showPanel('tasks') }
      } else {
        const { data } = await api('POST', `/agent/conversations/${encodeURIComponent(origin)}/messages`, { requestKey: request.key, text: request.payload ?? value, attachmentIds: request.attachmentIds, ...(request.fields || {}) })
        if (request.attachmentIds.length) attachments.clear(request.scope)
        if (!current()) { inbox?.refresh(); return }
        if (data.kind === 'ui_action' && data.action === 'model') {
          if (nativeTask) setTaskModelOpen(true)
          else setModelRequest(value => value + 1)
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
      if (consumeDraft && draftRef.current.trim() === value) { setDraft('', request.scope); try { localStorage.removeItem(request.scope) } catch {} }; setCommandsOpen(false); thread.refresh(); inbox?.refresh(); stick.current = true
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
  const beginMemory = useCallback((m: AgentMessage) => { setSource(m); setMemoryTitle((m.content.text || '').slice(0, 80)); setMemoryBody(m.content.text || '') }, [])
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
  const saveMemory = async () => {
    if (!source || project && !project.isCurrent()) return
    try { await api('POST', '/agent/memories', { title: memoryTitle, body: memoryBody, sourceMessageId: source.id, conversationId: cid }); setSource(null); message.success(t('agent.memorySaved')) } catch (reason) { message.error(agentFailure(reason, t)) }
  }
  const slash = !commandsDismissed && (commandsOpen || (draft.startsWith('/') && !draft.includes(' ') && !draft.includes('\n')))
    ? ['compact', 'model', 'status', 'tasks', 'memory', 'stop', 'help'].filter(name => commandsOpen || ('/' + name).startsWith(draft)) : []
  const addFiles = async (files: File[]) => {
    if (sending || readOnly || project && !project.isCurrent() || !files.length) return
    setTarget('direct')
    if (!await attachments.add(files)) message.error(t('agent.composer.fileLimit'))
  }
  const openCommand = (name: string) => { setCommandsOpen(false); setCommandsDismissed(true); setCommandIndex(0); void submit('/' + name, false) }
  const enqueue = () => {
    if (readOnly || sendingRef.current || attachments.blocked || target !== 'direct' || !cid || (!draft.trim() && !attachments.ids.length)) return
    if (!outbox.enqueue(draft.trim(), attachments.items.flatMap(item => item.reference ? [item.reference] : []))) { message.error(t('agent.outbox.storageFailed')); return }
    changeDraft(''); attachments.clear(); setCommandsOpen(false)
  }
  const queueDraft = !pending.current && !!cid && target === 'direct' && !draft.trim().startsWith('/') && (running || compacting || outbox.items.length > 0)
  const sendDraft = () => { if (queueDraft) enqueue(); else void submit() }
  const composerActions = {
    contextUsage: { cid: historical ? '' : cid, model: `${models.settings?.main?.model || ''}:${models.settings?.main?.contextWindow || ''}`, revision: `${thread.view?.turns.map(turn => turn.id + ':' + turn.state).join(',')}:${thread.view?.messages[thread.view.messages.length - 1]?.id}:${thread.view?.messages[thread.view.messages.length - 1]?.status}:${compact?.state}`, active: running || compacting },
    onContext: () => showPanel('context'),
    models, node, modelRequest, disabled: readOnly || sending, canCompact: !!cid && !readOnly && !compacting && !running && !project?.nativeModel && !project?.modelControlsDisabled,
    canDelegate: !project && !attachments.items.length, onFiles: () => fileInput.current?.click(), onTask: project ? undefined : () => setTarget('loose'),
    onCompact: () => { void submit('/compact', false) },
    onCommands: () => { setCommandsDismissed(false); setCommandsOpen(value => !value); setCommandIndex(0) },
    onSkill: (name: string) => { setTarget('direct'); changeDraft((draft ? draft + '\n\n' : '') + t('agent.composer.skillDraft', { name, path: 'skill://' + name }) + '\n') },
  }
  const moreMenu = { items: [
    ...(rsi.value?.developmentRsi === true ? [{ key: 'improvement', label: t('agent.improvement'), icon: <ClockIcon size={16} /> }] : []),
    { key: 'debug', label: t('agent.debug'), icon: <CodeIcon size={16} /> },
    ...(!wide ? [
      { key: 'memory', label: t('agent.memory'), icon: <NotebookIcon size={16} /> },
    ] : []),
  ], onClick: ({ key }: { key: string }) => { if (key === 'debug' || key === 'improvement') openAgentPage(key); else showPanel(key as 'tasks' | 'memory') } }
  const secondaryActions = <>
    <Dropdown trigger={['click']} menu={moreMenu}><button type="button" className="tt-act" aria-label={t('agent.composer.conversationMenu')}><MoreIcon size={18} /></button></Dropdown>
    <button type="button" className="tt-act agent-bell" aria-label={t('agent.notifications')} onClick={notifications}><BellIcon />{!!inbox?.unread && <span className="agent-badge">{inbox?.unread > 99 ? '99+' : inbox?.unread}</span>}</button>
  </>
  const conversationActions = <>
    <button type="button" className="tt-act" onClick={() => showPanel('tasks')}><ChecklistIcon size={18} />{t('agent.workspace.tasks')}</button>
    {secondaryActions}
  </>
  const panelTitle = panel ? t(`agent.${panel}`) : ''
  const taskModelTitle = t('agent.composer.model')
  const taskModelFields = <ModelSelectionFields value={taskModel} onChange={setTaskModel} scope="task" disabled={sending} />
  const latestUserSeq = useMemo(() => bodies.reduce((seq, m) => m.role === 'user' ? Math.max(seq, m.seq) : seq, 0), [bodies])

  const panelBody = <>

      {panel === 'tasks' && <AgentTasks selectedTask={project ? workspaceTask : undefined} onSelectTask={project ? setWorkspaceTask : undefined} projects={projects} key={`${node || 'local'}:${cid}`} cid={cid} onSession={(session) => { setPanel(null); onSession(session) }} onChanged={() => { thread.refresh(); inbox?.refresh() }} />}
      {panel === 'memory' && <AgentMemory cid={cid} projects={projects} select={(sourceCID, sourceBranch, sourceMessage) => { if (project && sourceCID !== cid) { setError(t('agent.requestFailed')); return }; setPanel(null); select(sourceCID, sourceBranch, sourceMessage) }} />}
      {panel === 'context' && <AgentContextDetails key={`${node || 'local'}:${cid}:${branch}`} cid={cid} node={node} branch={branch} compaction={compact} running={running} readOnly={readOnly} onCompact={() => { void submit('/compact', false) }} onCancel={() => { if (compact) void action(`/agent/conversations/${encodeURIComponent(cid)}/compactions/${encodeURIComponent(compact.operationId)}/cancel`) }}>
        <div className="agent-command-list">{['compact', 'status', 'tasks', 'memory', 'stop', 'help'].map((name) => <button className="tt-act" type="button" key={name} onClick={() => { changeDraft('/' + name + (name === 'compact' ? ' ' : '')); setPanel(null) }}><code>/{name}</code><span>{t('agent.command.' + name)}</span></button>)}</div>
      </AgentContextDetails>}
  </>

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
      <div className="agent-messages" role="region" aria-label={t('agent.title')} tabIndex={0} data-pagination-edge="start" ref={scroll} onScroll={() => { const element = scroll.current; if (element) { stick.current = element.scrollHeight - element.scrollTop - element.clientHeight < 80; setJumpLatest(!stick.current) } }}>
        <div className="agent-thread conversation-transcript"><AgentPageBoundary earlier more={!!thread.view?.page?.hasMore} loading={!!thread.loadingOlder} failed={!!thread.olderFailed} load={older} />{thread.loading && <Spin />}{history.entries.map(entry => entry.message ? <AgentMessageView key={entry.id} conversationId={cid} branchId={thread.view?.branchId} transformText={project?.displayText} item={entry.message} node={node} focused={entry.id === focusMessage} readOnly={readOnly} remember={beginMemory} onDelete={!project && !readOnly ? confirmDelete : undefined} canAnswer={!readOnly && !sending && entry.message.seq > latestUserSeq && !settledDispatches.has(entry.message.content.sessionReply?.dispatchId || '')} answer={answer} /> : <div key={entry.id} className="agent-execution-steps">{groupExecutionSteps(entry.activities).map(group => group[0].kind === 'tool' ? <AgentActivity key={group[0].id} items={group} onSession={onSession} conversationId={cid} branchId={thread.view?.branchId} /> : <AgentTaskActivity key={group[0].id} items={group} onTask={id => { if (project) { setWorkspaceTask(id); setPanel('tasks') } else if (phone || !wide) openAgentPage('tasks', id); else openWorkspaceTask(id) }} />)}</div>)}</div>
      </div>
      {jumpLatest && <button type="button" className="agent-jump-latest" aria-label={t('agent.composer.latest')} onClick={() => { stick.current = true; scroll.current?.scrollTo({ top: scroll.current.scrollHeight, behavior: 'smooth' }); setJumpLatest(false) }}><ArrowDown size={18} /></button>}
    </div>
    {error && <div className="agent-feedback error" role="alert">{error}</div>}
    <div className="agent-composer">
      <AgentCompactionStatus value={compact} onOpen={() => showPanel('context')} />
      <AgentOutbox key={draftKey} outbox={outbox} ready={outboxReady} running={running} />
      <ConversationComposer className="agent-compose-card" minRows={phone ? 1 : 2} value={draft} onChange={value => { changeDraft(value); setCommandsDismissed(false); setCommandIndex(0); if (!value) setCommandsOpen(false) }} label={project?.inputLabel || t('agent.message')} placeholder={project?.placeholder || t(target === 'direct' ? 'agent.placeholder' : 'composer.taskPlaceholder')} maxLength={target === 'direct' ? 100000 : 20000} disabled={readOnly} hasAttachments={!!attachments.ids.length}
        send={{ label: queueDraft ? t('agent.outbox.add') : project?.sendLabel || t(target !== 'direct' ? 'composer.createTask' : 'agent.send'), disabled: Boolean(project?.blockedReason) || sending || attachments.blocked || (target !== 'direct' && draft.trim().length > 20000), pending: sending, icon: queueDraft ? <ClockIcon size={16} /> : undefined, onClick: sendDraft }}
        stop={running && !readOnly ? { label: t('agent.stop'), onClick: () => { void action(`/agent/conversations/${encodeURIComponent(cid)}/messages`, { requestKey: newKey(), text: '/stop' }) } } : undefined}
        attachments={<AgentDraftFiles attachments={attachments} disabled={sending} imagesAvailable={!!models.settings?.main?.images} onError={() => message.error(t('agent.requestFailed'))} />}
        suggestions={<>{slash.length > 0 && <div className="agent-slash" role="listbox" aria-label={t('agent.commands')}>{slash.map((name, index) => <button type="button" key={name} role="option" aria-selected={index === commandIndex % slash.length} onClick={() => { if (commandsOpen) openCommand(name); else void submit('/' + name) }}><code>/{name}</code><span>{t('agent.command.' + name)}</span></button>)}</div>}
          {attachments.items.length > 0 && <div className="agent-compose-status"><span role="status">{t('agent.composer.attachmentMode')}</span></div>}</>}
        onPaste={event => { if (event.clipboardData.files.length) { event.preventDefault(); void addFiles(Array.from(event.clipboardData.files)) } }}
        onKeyDown={event => {
          if (slash.length && ['ArrowDown', 'ArrowUp', 'Enter', 'Escape'].includes(event.key)) {
            if (event.key === 'Escape') { event.preventDefault(); setCommandsOpen(false); setCommandsDismissed(true); return }
            if (event.key === 'ArrowDown' || event.key === 'ArrowUp') { event.preventDefault(); setCommandIndex(index => (index + (event.key === 'ArrowDown' ? 1 : -1) + slash.length) % slash.length); return }
            if (event.key === 'Enter' && !event.shiftKey) { event.preventDefault(); if (commandsOpen) openCommand(slash[commandIndex % slash.length]); else if (draft === '/' + slash[commandIndex % slash.length]) { void submit() } else { changeDraft('/' + slash[commandIndex % slash.length] + (slash[commandIndex % slash.length] === 'compact' ? ' ' : '')); setCommandsOpen(false) } }
          }
        }}
        leading={<AgentComposerPlus {...composerActions} mode={project ? undefined : { task: target !== 'direct', onChange: task => setTarget(task ? 'loose' : 'direct') }} onTaskModel={nativeTask ? () => setTaskModelOpen(true) : undefined} options={<>
          <Dropdown trigger={['click']} menu={{ selectedKeys: [target], items: [{ key: 'loose', label: t('agent.loose') }, ...projects.map(project => ({ key: 'project:' + project.id, label: project.name }))], onClick: ({ key }) => setTarget(key) }}><button type="button" className="tt-pill sel" aria-label={t('agent.destination')}>{target === 'loose' ? t('agent.loose') : projects.find(project => 'project:' + project.id === target)?.name}<ChevronDown /></button></Dropdown>
          <Dropdown overlayClassName="agent-executor-menu" trigger={['click']} menu={{ selectedKeys: [executor], items: [{ key: 'native', label: agentName('native'), icon: <AgentLogo kind="native" /> }, ...agents.map(({ kind }) => ({ key: kind, label: kind === 'claude' ? 'Claude Code' : agentName(kind), icon: <AgentLogo kind={kind} /> }))], onClick: ({ key }) => { if (key === 'native' || isAgentKind(key)) setExecutor(key) } }}><button type="button" className="tt-pill sel" aria-label={t('agent.executor')}><AgentLogo kind={executor} />{executor === 'claude' ? 'Claude Code' : agentName(executor)}<ChevronDown /></button></Dropdown></>} />}
        settings={nativeTask ? <button ref={taskModelTrigger} type="button" className="tt-pill agent-model-trigger" aria-label={taskModelTitle} aria-haspopup="dialog" aria-expanded={taskModelOpen} disabled={readOnly || sending} onClick={() => setTaskModelOpen(true)}><span>{taskModel.model === 'auto' ? t('modelSelection.auto') : taskModel.model}{taskModel.freeOnly ? ' · ' + t('modelSelection.freeOnly') : ''}</span><ChevronDown /></button> : project?.modelControlsDisabled ? undefined : project?.nativeModel ? <span className="tt-pill">{project.nativeModel}</span> : <AgentComposerPlus {...composerActions} modelTrigger />}
        voice={<VoiceInput inline scope={draftKey} hotkey={pageActive && !inactive} disabled={readOnly || inactive} accent="var(--accent)" onResult={text => changeDraft(draftRef.current + (draftRef.current ? '\n' : '') + text)} />} />
      <input ref={fileInput} type="file" multiple className="agent-file-input" aria-label={t('agent.composer.addFiles')} onChange={event => { const files = Array.from(event.target.files || []); event.target.value = ''; void addFiles(files) }} />
    </div>
    {dragging && <div className="agent-drop-zone"><FileTextIcon size={24} /><span>{t('agent.composer.dropFiles')}</span></div>}
    {nativeTask && taskModelOpen && (phone ? <MobileSubPage title={taskModelTitle} dialogLabel={taskModelTitle} search={false} onBack={closeTaskModel}><div className="agent-project-panel">{taskModelFields}</div></MobileSubPage>
      : <Modal title={taskModelTitle} open onCancel={closeTaskModel} footer={null}>{taskModelFields}</Modal>)}
    {phone && panel ? <MobileSubPage title={panelTitle} onBack={() => setPanel(null)}><div className="agent-project-panel">{panelBody}</div></MobileSubPage> : <Modal title={panelTitle} open={!!panel} onCancel={() => setPanel(null)} footer={null} destroyOnClose className={panel === 'tasks' ? 'agent-task-dialog' : undefined} wrapClassName={panel === 'tasks' ? 'agent-task-wrap' : undefined} centered={panel === 'tasks'} width={panel === 'tasks' ? 'calc(var(--sp-5) * 32)' : undefined}>{panelBody}</Modal>}
    <Modal destroyOnClose title={t('agent.remember')} open={!!source} onCancel={() => setSource(null)} onOk={() => { void saveMemory() }} okText={t('agent.save')} cancelText={t('common.cancel')} okButtonProps={{ 'aria-label': t('agent.save'), disabled: !memoryBody.trim() || memoryBody.length > 20000 }}>
      <label className="agent-field">{t('agent.memoryTitle')}<Input aria-label={t('agent.memoryTitle')} value={memoryTitle} maxLength={200} onChange={(e) => setMemoryTitle(e.target.value)} /></label>
      <label className="agent-field">{t('agent.memoryBody')}<Input.TextArea aria-label={t('agent.memoryBody')} value={memoryBody} autoSize={{ minRows: 4, maxRows: 10 }} maxLength={20000} onChange={(e) => setMemoryBody(e.target.value)} /></label>
    </Modal>
  </section>
  {inbox && !inactive && wide && workspace.open && <AgentWorkspaceRail key={`${node || 'local'}:${cid}:${thread.view?.branchId || ''}`} cid={cid} connected={thread.connected} actions={secondaryActions} inbox={inbox} tab={workspace.tab} task={workspaceTask} change={tab => { workspace.change({ tab }); setWorkspaceTask('') }} close={() => workspace.change({ open: false })} onTask={openWorkspaceTask} onSession={onSession} onChanged={() => { thread.refresh(); inbox?.refresh() }} projects={projects} select={select} />}
  </div>
}
