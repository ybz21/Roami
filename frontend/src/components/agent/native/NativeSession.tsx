import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Dropdown, Modal, Spin } from 'antd'
import { ChevronRight, PlusIcon, RoamiLogo } from '../../../icons'
import { api } from '../../../api'
import { useI18n } from '../../../i18n'
import { usePageEffect } from '../../../page-activity'
import { ChatShell } from '../../chat/ChatShell'
import { Typing } from '../../chat/blocks'
import { ChatMessage } from '../../chat/Message'
import { toAgentStatus } from '../../chat/status'
import { deriveFromMessages } from '../../chat/status-derive'
import { buildTaskIndex } from '../../chat/tasks'
import { pairToolResults } from '../../chat/useTranscript'
import RenameSessionModal from '../../sessions/RenameSessionModal'
import { updateSessionLabel, useSessionLabel } from '../../sessions/session-label'
import { useSessionProject } from '../../sessions/session-project'
import { nativeSessionName } from '../../sessions/session-record'
import AgentMessageView from '../chat/AgentMessageView'
import AgentModelPicker from '../chat/AgentModelPicker'
import { agentResourceUrl } from '../chat/agent-resource-url'
import { useAgentModels } from '../chat/useAgentModels'
import { TaskProcess } from '../tasks/AgentTaskRecord'
import { TaskResult } from '../tasks/TaskOutput'
import { taskFailureKey } from '../tasks/task-failure'
import { taskSessionError } from '../tasks/task-session-error'
import { useAgentTask } from '../tasks/useAgentTask'
import { agentDataKey } from '../workspace/agent-data-cache'
import { openAgentPage } from '../workspace/agent-page-route'
import type { AgentMessage, AgentSnapshot } from '../workspace/agent-protocol'
import { useAgentData } from '../workspace/useAgentData'
import NativeSessionArtifacts from './NativeSessionArtifacts'
import { nativeTranscript } from './native-transcript'
import '../tasks/agent-tasks.css'
import './native-session.css'

type Metadata = {
  nativeSessionId: string; taskId: string; projectId?: string; title?: string
  conversationId?: string; branchId?: string; revision?: number; lifecycle?: string
  model?: string | null; freeOnly?: boolean; directory?: string | null; branch?: string | null
}
type Page = AgentSnapshot & { before: number | null }

export default function NativeSession({ id, sessionName, node, projects, onChanged, onSession, onOpenFile, onOpenGit, embedded = false, expectedTask, onManagedSend, blockedReason }: {
  onManagedSend?: (text: string) => Promise<void>; blockedReason?: string
  expectedTask?: { id: string; projectId?: string; conversationId: string; branchId: string; revision: number }
  id: string; sessionName?: string; node: string | null; embedded?: boolean; projects: { id: string; name: string }[]
  onChanged: () => void; onSession?: (id: string) => void
  onOpenFile?: (path: string, line?: number) => void; onOpenGit?: () => void
}) {
  const { t } = useI18n()
  const session = useAgentData<Metadata>('/agent/native-sessions/' + encodeURIComponent(id), 0)
  useEffect(() => { if (session.value?.title && !sessionName) updateSessionLabel(nativeSessionName(id), session.value.title) }, [id, sessionName, session.value?.title])
  const matches = !expectedTask || session.value?.nativeSessionId === id && session.value.taskId === expectedTask.id && (!expectedTask.projectId || session.value.projectId === expectedTask.projectId) && session.value.conversationId === expectedTask.conversationId && session.value.branchId === expectedTask.branchId && session.value.revision === expectedTask.revision && session.value.lifecycle === 'open'
  return <>
    {session.value && !matches && <p role="alert">{t('swarm.member.sessionUnavailable')} <button type="button" className="tt-act" onClick={session.refresh}>{t('agent.retry')}</button></p>}
    {session.loading && <Spin />}
    {session.failed && <p role="alert">{t('agent.activity.detailsUnavailable')} <button type="button" className="tt-act" onClick={session.refresh}>{t('agent.retry')}</button></p>}
    {session.value && matches && <SessionConversation key={agentDataKey('/agent/native-sessions/' + id)} sessionName={sessionName} embedded={embedded} metadata={session.value} refreshMetadata={session.refresh} node={node} projects={projects} onChanged={onChanged} onSession={onSession} onOpenFile={onOpenFile} onOpenGit={onOpenGit} onManagedSend={onManagedSend} blockedReason={blockedReason} />}
  </>
}

function SessionConversation({ sessionName: externalSessionName, embedded, metadata, refreshMetadata, node, projects, onChanged, onSession, onOpenFile, onOpenGit, onManagedSend, blockedReason }: {
  sessionName?: string
  onManagedSend?: (text: string) => Promise<void>; blockedReason?: string; embedded?: boolean
  metadata: Metadata; refreshMetadata: () => void; node: string | null
  projects: { id: string; name: string }[]; onChanged: () => void; onSession?: (id: string) => void
  onOpenFile?: (path: string, line?: number) => void; onOpenGit?: () => void
}) {
  const { t } = useI18n(), snapshot = useAgentTask(metadata.taskId), models = useAgentModels(node, 'worker')
  const sessionName = externalSessionName || nativeSessionName(metadata.nativeSessionId), savedLabel = useSessionLabel(sessionName)
  const activeProject = useSessionProject(sessionName)
  const title = savedLabel !== sessionName ? savedLabel : metadata.title || 'Roami'
  const detail = snapshot.detail.value, task = detail?.task
  const intent = useMemo(() => { try { return task?.intent_json ? JSON.parse(task.intent_json) : {} } catch { return {} } }, [task?.intent_json])
  const sessionModel = metadata.model ?? (intent.model && intent.model !== 'auto' ? String(intent.model) : '')
  const closed = detail?.sessionClosure?.state === 'closed'
  const closing = detail?.sessionClosure?.state === 'closing'
  const closeError = ['failed', 'unknown'].includes(detail?.sessionClosure?.state || '') ? taskSessionError(detail?.sessionClosure?.error_code || undefined, t) : ''
  const active = !!task && ['queued', 'preparing', 'running', 'verifying', 'cancelling'].includes(task.state)
  const path = '/agent/native-sessions/' + encodeURIComponent(metadata.nativeSessionId) + '/conversation'
  const conversation = useAgentData<Page>(path, 0, active ? 3000 : 0)
  const [renaming, setRenaming] = useState(false), [confirm, setConfirm] = useState(false), [panel, setPanel] = useState<'process' | 'artifacts' | null>(null)
  const [older, setOlder] = useState<AgentMessage[]>([]), [before, setBefore] = useState<number | null | undefined>()
  const [busy, setBusy] = useState(false), [error, setError] = useState('')
  const draftKey = 'roami.native.draft.' + agentDataKey(path)
  const pending = useRef<{ text: string; revision: number; key: string } | null>(null)
  const sending = useRef(false), alive = useRef(true), olderRequest = useRef<AbortController | null>(null)
  const restoredSteering = useRef(''), observed = useRef('')

  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  usePageEffect(() => {
    const hidden = () => { if (document.hidden) olderRequest.current?.abort() }
    document.addEventListener('visibilitychange', hidden)
    return () => { olderRequest.current?.abort(); document.removeEventListener('visibilitychange', hidden) }
  }, [path])

  const steering = detail?.steering
  const progressKey = task ? [task.revision, detail?.attempts[0]?.id, detail?.attempts[0]?.state, detail?.attempts[0]?.finishedMs].join(':') : ''
  useEffect(() => {
    if (!progressKey) return
    if (observed.current && observed.current !== progressKey) conversation.refresh()
    observed.current = progressKey
  }, [progressKey, conversation.refresh])

  useEffect(() => {
    if (!steering || !['blocked', 'cancelled'].includes(steering.state) || restoredSteering.current === steering.operationId) return
    restoredSteering.current = steering.operationId
    if (steering.text) {
      try { if (!localStorage.getItem(draftKey)?.trim()) localStorage.setItem(draftKey, steering.text) } catch { /* Ignore storage errors. */ }
    }
  }, [steering?.operationId, steering?.state, steering?.text, draftKey])

  const mutation = async (action: string, body: unknown) => {
    if (sending.current || !task || snapshot.detail.failed) return false
    sending.current = true; setBusy(true); setError('')
    try {
      await api('POST', '/agent/tasks/' + encodeURIComponent(task.id) + '/' + action, body)
      if (alive.current) { snapshot.refresh(); conversation.refresh(); onChanged() }
      return true
    } catch (reason: any) {
      if (alive.current) { setError(taskSessionError(reason?.apiError?.code, t)); snapshot.refresh() }
      if (reason?.apiError?.code === 'TASK_REVISION_CHANGED') pending.current = null
      return false
    } finally { sending.current = false; if (alive.current) setBusy(false) }
  }

  const sendMessage = async (raw: string) => {
    const text = raw.trim()
    if (!text || !task || closed || closing || blockedReason || sending.current) throw new Error('')
    if (onManagedSend) {
      sending.current = true; setBusy(true); setError('')
      try {
        await onManagedSend(text)
        if (alive.current) { snapshot.refresh(); conversation.refresh() }
        return
      } catch (reason) {
        if (alive.current) setError(reason instanceof Error ? reason.message : t('agent.requestFailed'))
        throw reason
      } finally { sending.current = false; if (alive.current) setBusy(false) }
    }
    if (!pending.current || pending.current.text !== text) pending.current = { text, revision: task.revision, key: crypto.randomUUID() }
    const request = pending.current
    const ok = await mutation('steer', { text, revision: request.revision, requestKey: request.key })
    if (!ok) throw new Error('')
    pending.current = null
  }

  const answer = async (text: string) => { try { await sendMessage(text); return true } catch { return false } }

  const selectModel = async (nextModel: string) => {
    const cleaned = nextModel.replace(/^gateway:/, '')
    await api('PATCH', '/agent/native-sessions/' + encodeURIComponent(metadata.nativeSessionId), { model: cleaned })
    if (alive.current) { refreshMetadata(); snapshot.refresh(); onChanged() }
    return true
  }

  const beforeCursor = before === undefined ? conversation.value?.before : before
  const loadOlder = async () => {
    if (!beforeCursor || sending.current || document.hidden) return
    const controller = new AbortController(); olderRequest.current = controller
    let timedOut = false
    const timeout = setTimeout(() => { timedOut = true; controller.abort() }, 15_000)
    sending.current = true; setBusy(true); setError('')
    try {
      const response = await api('GET', path + '?before=' + beforeCursor, undefined, { signal: controller.signal })
      if (alive.current && !controller.signal.aborted) { setOlder(previous => [...response.data.messages, ...previous]); setBefore(response.data.before) }
    } catch { if (alive.current && (!controller.signal.aborted || timedOut)) setError(t('agent.requestFailed')) }
    finally { clearTimeout(timeout); if (olderRequest.current === controller) olderRequest.current = null; sending.current = false; if (alive.current) setBusy(false) }
  }

  const messages = useMemo(() => [...new Map([...older, ...(conversation.value?.messages || [])].map(item => [item.id, item])).values()]
    .filter(item => ['user', 'assistant', 'tool'].includes(item.role) && (item.content.text || item.content.tool_calls?.length || item.content.question || item.content.taskStatus || item.content.attachments?.length || item.status === 'streaming'))
    .sort((a, b) => a.seq - b.seq), [older, conversation.value?.messages])

  const { results, view } = useMemo(() => {
    const paired = pairToolResults(nativeTranscript(messages))
    if (!active) for (const message of paired.view) for (const block of message.blocks) {
      if (block.kind === 'tool_use' && block.id && !paired.results[block.id]) paired.results[block.id] = { kind: 'tool_result', toolUseId: block.id, text: t('agent.task.outcomeUnknown'), isError: true }
    }
    return paired
  }, [messages, active, t])

  const sources = useMemo(() => new Map(messages.map(message => [message.id, message])), [messages])
  const tasks = useMemo(() => buildTaskIndex(view, results), [view, results])
  const derived = useMemo(() => deriveFromMessages(view), [view])
  const status = useMemo(() => ({
    ...toAgentStatus({}, tasks),
    branch: activeProject?.branch || metadata.branch || undefined,
    elapsed: derived.elapsed,
  }), [activeProject?.branch, metadata.branch, derived, tasks])

  const resolveHref = useCallback((href: string) => agentResourceUrl(href, node), [node])
  const projectId = task?.projectId || metadata.projectId
  const current = detail?.attempts[0]
  const failure = task?.state === 'failed' && current?.revision === task.revision ? taskFailureKey(detail?.outcome?.errorCode || current.result?.summary) || 'agent.requestFailed' : ''
  const stopping = detail?.steering?.state === 'stopping'
  const disabled = busy || !task || snapshot.detail.failed || closed || closing || stopping
  const streaming = messages.some(item => item.role === 'assistant' && item.status === 'streaming')
  const artifacts = snapshot.artifacts.value || []
  const savedDraft = useMemo(() => {
    if (!closed) return ''
    try { return (localStorage.getItem(draftKey) || '').trim() } catch { return '' }
  }, [closed, draftKey])

  const hasNotices = Boolean((!closed && failure) || steering?.state === 'blocked' || error || closeError || stopping || closed || closing || snapshot.detail.failed || conversation.failed)
  const notices = hasNotices ? <div className="native-session-notices">
    {snapshot.detail.failed && <p role="alert">{t('agent.activity.detailsUnavailable')} <button type="button" className="tt-act" onClick={snapshot.refresh}>{t('agent.retry')}</button></p>}
    {conversation.failed && <p role="alert">{t('agent.activity.detailsUnavailable')} <button type="button" className="tt-act" onClick={conversation.refresh}>{t('agent.retry')}</button></p>}
    {!closed && failure && <p role="alert">{t(failure)}</p>}
    {steering?.state === 'blocked' && <p role="alert">{taskSessionError(steering.errorCode, t)}</p>}
    {(error || closeError) && <p role="alert">{error || closeError}</p>}
    {stopping && <p role="status">{t('agent.task.steering.stopping')}</p>}
    {closed && <p role="status">{t('agent.task.sessionClosed')}</p>}
    {closing && <p role="status">{t('agent.task.sessionClosing')}</p>}
  </div> : undefined

  const emptyHint = conversation.loading || (!detail && !snapshot.detail.failed)
    ? <Spin />
    : !conversation.failed ? t('agent.task.noConversation') : undefined

  return <div className="native-session">
    {!embedded && <header className="tt-pagehead native-session-head"><span className="native-session-mark"><RoamiLogo size={20} /></span><div className="native-session-identity"><h2>{title}</h2><div className="native-session-meta">{task && <span className="agent-task-state" data-state={task.state} role="status">{t(active ? 'mobile.st.running' : 'mobile.st.idle')}</span>}{projectId && <a href={'#/projects/' + encodeURIComponent(projectId)}>{projects.find(project => project.id === projectId)?.name || t('agent.task.project')}</a>}</div></div></header>}
    <div className="native-session-body">
      <ChatShell
        name={sessionName}
        draftKey={draftKey}
        uploadDirectory={metadata.directory || undefined}
        accent="var(--accent)"
        agent="native"
        placeholder={t('chat.sendTo', { name: title })}
        sendLabel={t('agent.send')}
        messages={view}
        results={results}
        tasks={tasks}
        status={status}
        hasEarlier={Boolean(beforeCursor)}
        onLoadEarlier={loadOlder}
        onOpenFile={onOpenFile}
        onOpenGit={onOpenGit}
        emptyHint={emptyHint}
        readOnly={closed}
        composerDisabled={disabled}
        blockedReason={blockedReason}
        busy={active || streaming}
        liveOutput={false}
        showPromptPanel={false}
        showOutbox={false}
        onSend={sendMessage}
        onStop={active ? () => { void mutation('cancel', {}) } : undefined}
        stopDisabled={disabled}
        pending={streaming ? <span className="agent-typing" aria-label={t('agent.responding')} /> : active ? <Typing color="var(--accent)" /> : undefined}
        notices={notices}
        afterTranscript={closed && savedDraft ? <details className="agent-task-requirements"><summary><ChevronRight />{t('agent.task.unsentDraft')}</summary><p>{savedDraft}</p></details> : undefined}
        renderMessage={message => {
          const source = message.id ? sources.get(message.id) : undefined
          const hasExtra = Boolean(source && (source.content.question || source.content.taskStatus || source.content.attachments?.length))
          const clean = message.blocks.some(block => block.kind === 'native_extra') ? { ...message, blocks: message.blocks.filter(block => block.kind !== 'native_extra') } : message
          return <Fragment key={message.id}>
            {clean.blocks.length > 0 && <ChatMessage m={clean} results={results} side="native" resolveHref={resolveHref} />}
            {hasExtra && source && <AgentMessageView item={{ ...source, content: { ...source.content, text: undefined, tool_calls: undefined } }} node={node} readOnly focused={false} remember={() => {}} canAnswer={!disabled && !blockedReason && source.seq === messages[messages.length - 1]?.seq} answer={answer} />}
          </Fragment>
        }}
        composerLeading={({ pickFiles }) => <Dropdown trigger={['click']} menu={{
          items: [
            { key: 'files', label: t('chat.uploadToCwd'), disabled: disabled || !metadata.directory },
            { key: 'process', label: t('agent.task.sessionTab.process'), disabled: !detail },
            { key: 'artifacts', label: t('agent.task.sessionTab.artifacts'), disabled: !detail },
            { key: 'details', label: t('agent.task.details') },
            { key: 'rename', label: t('session.rename'), disabled: closed || closing },
            ...(!closed ? [{ key: 'close', label: t('session.close'), disabled: busy || !task || snapshot.detail.failed || closing || !detail?.attempts[0] }] : []),
          ],
          onClick: ({ key }) => {
            if (key === 'files') pickFiles()
            else if (key === 'process') setPanel('process')
            else if (key === 'artifacts') setPanel('artifacts')
            else if (key === 'details') openAgentPage('tasks', metadata.taskId)
            else if (key === 'rename') setRenaming(true)
            else setConfirm(true)
          },
        }}><button type="button" className="tt-pill ico" aria-label={t('chat.more')}><PlusIcon size={16} /></button></Dropdown>}
        composerSettings={<AgentModelPicker models={models} disabled={closed || closing || !task || snapshot.detail.failed} node={node} selectedModel={sessionModel || undefined} onSelectModel={selectModel} hideReasoning />}
      />
    </div>
    {renaming && <RenameSessionModal session={sessionName} onClose={() => setRenaming(false)} onDone={() => { refreshMetadata(); onChanged() }} />}
    <Modal open={panel !== null} onCancel={() => setPanel(null)} footer={null} destroyOnClose width={640} title={panel ? t('agent.task.sessionTab.' + panel) : ''}>
      {panel === 'process' && detail && <div className="native-session-process"><TaskProcess id={metadata.taskId} active={active} onSession={sessionId => { setPanel(null); onSession?.(sessionId) }} /><details className="agent-task-requirements"><summary><ChevronRight />{t('agent.task.reports')}</summary>{detail.attempts.map(attempt => <section className="agent-task-attempt" key={attempt.id}><b>{t('agent.task.revision', { n: attempt.revision })}</b><span>{t('agent.state.' + attempt.state)}</span><div className="agent-task-attempt-record"><TaskResult attempt={attempt} artifacts={artifacts} /></div></section>)}{detail.attemptsTruncated && <small>{t('agent.task.moreHistory')}</small>}</details></div>}
      {panel === 'artifacts' && detail && <NativeSessionArtifacts detail={detail} artifacts={artifacts} failed={snapshot.artifacts.failed} retry={snapshot.refresh} />}
    </Modal>
    <Modal className="native-session-confirm" open={confirm} title={t('session.closeConfirm', { name: title })} okText={t('session.close')} cancelText={t('common.cancel')} confirmLoading={busy} onCancel={() => { if (!busy) setConfirm(false) }} onOk={() => { void mutation('close-session', { revision: task?.revision, runId: detail?.attempts[0]?.id }).then(ok => { if (ok && alive.current) setConfirm(false) }) }}>{error && <p role="alert">{error}</p>}</Modal>
  </div>
}
