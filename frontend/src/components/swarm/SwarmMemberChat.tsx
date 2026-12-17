import { createPortal } from 'react-dom'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Spin } from 'antd'
import { api } from '../../api'
import { TerminalIcon } from '../../icons'
import { useI18n } from '../../i18n'
import { usePersistedViewState } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'
import { useSessionOverview } from '../../session-overview'
import { nodeApi, useCurrentNodeId } from '../cluster/node-url'
import { openAgentPage } from '../agent/workspace/agent-page-route'
import type { TaskDetail } from '../agent/tasks/agent-task-protocol'
import NativeSession from '../agent/native/NativeSession'
import { Timestamp } from '../Timestamp'
import ConversationComposer from '../chat/ConversationComposer'
import ExecutorSessionChat from '../chat/ExecutorSessionChat'
import type { SwarmTeamMember } from './swarm-members'
import type { SwarmSnapshot } from './swarm-protocol'
import { swarmActionErrorKey } from './swarm-action-error'
import { useSwarmPrivateMessages } from './useSwarmPrivateMessages'
import { memberDraft, transferMemberDraft } from './swarm-member-draft'
import { memberSession, memberSessionIdentity } from './swarm-member-session'
import { cleanMemberName, cleanSwarmMessageText } from './swarm-chat-model'
import SwarmSessionRecovery from './SwarmSessionRecovery'

type PendingDelivery = { text: string; revision: number | null; key: string; workId: string; taskId?: string }
type MemberPending = PendingDelivery & (
  { kind: 'private'; recipientMemberId: string; taskId: string; revision: number }
  | { kind: 'wake'; recipientMemberId: string }
  | { kind: 'unassigned'; recipientMemberId: string }
  | { kind: 'legacy' | 'conflict' }
)

function readPending(value: unknown, memberId: string): MemberPending | null {
  const record = value as Partial<PendingDelivery & { kind: string; recipientMemberId: string }> | null
  if (!record || typeof record.text !== 'string' || typeof record.key !== 'string' || typeof record.workId !== 'string') return null
  const revision = typeof record.revision === 'number' && Number.isInteger(record.revision) ? record.revision : null
  const base = { text: record.text, revision, key: record.key, workId: record.workId,
    taskId: typeof record.taskId === 'string' ? record.taskId : undefined }
  if (record.kind === 'private') return record.recipientMemberId === memberId && base.taskId && revision !== null
    ? { ...base, kind: 'private', recipientMemberId: memberId, taskId: base.taskId, revision } : { ...base, kind: 'conflict' }
  if (record.kind === 'wake') return record.recipientMemberId === memberId
    ? { ...base, kind: 'wake', recipientMemberId: memberId } : { ...base, kind: 'conflict' }
  if (record.kind === 'unassigned') return record.recipientMemberId === memberId
    ? { ...base, kind: 'unassigned', recipientMemberId: memberId } : { ...base, kind: 'conflict' }
  return { ...base, kind: record.kind === 'conflict' ? 'conflict' : 'legacy' }
}

function seedPending(data: SwarmSnapshot, member: SwarmTeamMember, key: string): MemberPending | null {
  const legacy = memberDraft(data.id, member)
  const old = legacy?.saved?.pending
  const marker = readPersisted(key + ':migration')
  if (!old?.body || old.key === marker || marker === legacy?.raw) return null
  if (old.body.workId !== member.work?.id && legacy?.key.endsWith(':thread:' + member.id) !== true) return null
  return readPending({ text: old.body.text, revision: old.body.taskRevision, key: old.key, workId: old.body.workId }, member.id)
}

export default function SwarmMemberChat({ data, member, onMain, onGroup, onSession, onChanged, actionsContainer }: { data: SwarmSnapshot; member: SwarmTeamMember; onMain: () => void; onGroup?: () => void; onSession: (id: string) => void; onChanged: () => void | Promise<void>; actionsContainer?: HTMLElement | null }) {
  const { t } = useI18n(), node = useCurrentNodeId(), sessions = useSessionOverview(!data.archived)
  const identity = nodeApi('/agent/swarms/' + data.id) + ':' + memberSessionIdentity(data, member)
  const [loaded, setLoaded] = useState<{ identity: string; detail?: TaskDetail }>({ identity: '' })
  const [retry, setRetry] = useState(0)
  const [showRecords, setShowRecords] = useState(false)
  const privateHistory = useSwarmPrivateMessages(data.id, member.id)
  const taskId = member.work?.task_id
  const wakeDraftKey = 'roami.swarm.member.wake-draft:' + nodeApi('/agent/swarms/' + data.id) + ':' + member.id
  const [wakeDraft, setWakeDraft] = usePersistedViewState('swarm.member.wakeDraft:' + data.id + ':' + member.id, wakeDraftKey, '', {
    policy: value => value ? 'draft' : 'view', parse: raw => raw, serialize: value => value || null,
  })
  const [wakeSending, setWakeSending] = useState(false)
  const [wakeError, setWakeError] = useState('')
  const [wakeSent, setWakeSent] = useState(false)
  const pendingKey = 'roami.swarm.member.pending:' + nodeApi('/agent/swarms/' + data.id) + ':' + member.id
  const [pending, setPending] = usePersistedViewState<MemberPending | null>('swarm.member.pending:' + data.id + ':' + member.id,
    pendingKey, () => seedPending(data, member, pendingKey), { policy: value => value ? 'draft' : 'view',
      parse: raw => readPending(JSON.parse(raw), member.id) })
  const pendingRef = useRef(pending); pendingRef.current = pending
  const storePending = (next: MemberPending | null) => {
    pendingRef.current = next
    setPending(next)
    writePersisted(pendingKey, next ? JSON.stringify(next) : null)
  }
  const needsReview = (value: MemberPending | null) => Boolean(value && (
    value.kind === 'unassigned' ? Boolean(taskId)
      : value.kind === 'wake' ? (value.taskId || '') !== (taskId || '')
        : value.kind !== 'private' || value.workId !== member.work?.id || value.taskId !== taskId
  ))
  const reviewRequired = needsReview(pending)
  const memberWritable = !data.archived && member.state !== 'retired'
    && !member.registered?.retiredAtMs && Boolean(member.registered)
  const blockedReason = reviewRequired ? t('swarm.workspace.pendingReviewRequired') :
    member.registered?.intakePaused ? t('swarm.workspace.intakePaused') : data.workPause ? t('swarm.work.paused') :
    !privateHistory.supported && !privateHistory.loading ? t('swarm.workspace.privateUnavailable') : ''
  useEffect(() => {
    const legacy = memberDraft(data.id, member), current = pendingRef.current
    if (current && legacy?.saved?.pending?.key === current.key) {
      writePersisted(pendingKey + ':migration', current.key)
    }
  }, [pendingKey, pending, data.id, member.id])
  const discardPending = () => {
    const current = pendingRef.current
    if (!current || !needsReview(current)) return
    if (memberDraft(data.id, member)?.saved?.pending?.key === current.key) writePersisted(pendingKey + ':migration', current.key)
    storePending(null)
  }
  useEffect(() => {
    setWakeError('')
    setWakeSent(false)
  }, [identity])
  const sendLightweight = async (text: string, previous: MemberPending | null) => {
    const request: MemberPending = previous?.kind === 'wake' && previous.text === text ? previous : {
      kind: 'wake', recipientMemberId: member.id, text, revision: null, workId: member.work?.id || '', taskId, key: crypto.randomUUID(),
    }
    if (request !== previous) storePending(request)
    try {
      await api('POST', '/agent/swarms/' + encodeURIComponent(data.id) + '/messages', {
        audience: 'member', recipientMemberId: request.recipientMemberId,
        text: request.text, commandKey: request.key,
      })
    } catch (cause) {
      const code = (cause as { apiError?: { code?: string } }).apiError?.code
      if (code === 'REQUEST_KEY_CONFLICT') {
        if (pendingRef.current?.key === request.key) storePending({ ...request, kind: 'conflict' })
        throw new Error(t('swarm.workspace.pendingConflict'))
      }
      if (code === 'SWARM_MEMBER_INTAKE_PAUSED' || code === 'TASK_REVISION_CHANGED' || code === 'SWARM_WORK_PAUSED' || code === 'TASK_SESSION_CLOSED') {
        if (pendingRef.current?.key === request.key) storePending(null)
        onChanged()
        const mapped = swarmActionErrorKey(code)
        if (mapped) throw new Error(t(mapped))
      }
      throw cause
    }
    if (pendingRef.current?.key === request.key) storePending(null)
    privateHistory.refresh()
    onChanged()
  }
  const send = async (text: string) => {
    const previous = pendingRef.current
    if (needsReview(previous)) throw new Error(t('swarm.workspace.pendingReviewRequired'))
    if (blockedReason) throw new Error(blockedReason)
    if (!memberWritable || nodeApi('/agent/swarms/' + data.id) + ':' + memberSessionIdentity(data, member) !== identity) {
      throw new Error(t('swarm.member.sessionUnavailable'))
    }
    if (!target || !member.work?.task_id || !member.work.revision) {
      await sendLightweight(text, previous)
      return
    }
    const request: MemberPending = previous?.kind === 'private' && previous.text === text ? previous : {
      kind: 'private', recipientMemberId: member.id, text, revision: member.work.revision,
      workId: member.work.id, taskId: member.work.task_id, key: crypto.randomUUID(),
    }
    if (request !== previous) storePending(request)
    try {
      await api('POST', '/agent/swarms/' + encodeURIComponent(data.id) + '/messages', {
        audience: 'member', recipientMemberId: request.recipientMemberId,
        text: request.text, workId: request.workId, taskRevision: request.revision, commandKey: request.key,
      })
    } catch (cause) {
      const code = (cause as { apiError?: { code?: string } }).apiError?.code
      if (code === 'REQUEST_KEY_CONFLICT') {
        if (pendingRef.current?.key === request.key) storePending({ ...request, kind: 'conflict' })
        throw new Error(t('swarm.workspace.pendingConflict'))
      }
      if (code === 'TASK_REVISION_CHANGED' || code === 'TASK_SESSION_CLOSED') {
        if (pendingRef.current?.key === request.key) storePending(null)
        await sendLightweight(text, null)
        return
      }
      if (code === 'SWARM_MEMBER_INTAKE_PAUSED' || code === 'SWARM_WORK_PAUSED') {
        if (pendingRef.current?.key === request.key) storePending(null)
        onChanged()
        const mapped = swarmActionErrorKey(code)
        if (mapped) throw new Error(t(mapped))
      }
      throw cause
    }
    if (pendingRef.current?.key === request.key) storePending(null)
    privateHistory.refresh()
    onChanged()
  }
  useEffect(() => {
    if (!taskId || member.registered?.instance && member.registered.instance.state !== 'assigned' || data.archived) { setLoaded({ identity }); return }
    const controller = new AbortController()
    void api('GET', '/agent/tasks/' + encodeURIComponent(taskId), undefined, { signal: controller.signal }).then(response => {
      if (!controller.signal.aborted) setLoaded({ identity, detail: response.data })
    }).catch(() => { if (!controller.signal.aborted) setLoaded({ identity }) })
    return () => controller.abort()
  }, [identity, retry, data.archived])
  const loading = loaded.identity !== identity
  const { target, recoverable } = memberSession(data, member, loading ? undefined : loaded.detail, sessions.failed ? [] : sessions.value)
  const canRecover = recoverable && sessions.loaded && !sessions.failed
  const latestAttempt = loading ? undefined : loaded.detail?.attempts?.[0]
  const isPrelaunchFailed = !canRecover && Boolean(taskId) && latestAttempt?.state === 'failed'
    && (!latestAttempt?.sessionId || latestAttempt?.result?.executionStarted === false)
    && !member.registered?.provider?.sessionId
  const isQueuedOrStarting = !canRecover && Boolean(taskId)
    && (member.work?.state === 'queued'
      || member.work?.state === 'preparing'
      || (member.work?.state === 'running' && !member.work?.attempt?.sessionId && !latestAttempt?.sessionId))
  const canRetryMember = !target && !canRecover && memberWritable && Boolean(member.work)
    && !data.paused && !data.workPause
    && (
      (!taskId && Boolean(member.work?.dispatch_error))
      || (Boolean(taskId)
        && ['failed', 'cancelled', 'interrupted'].includes(member.work?.state || '')
        && latestAttempt?.state !== 'unknown'
        && latestAttempt?.result?.outcomeKnown !== false
        && latestAttempt?.result?.inputStopped !== false)
    )
  const retryMember = async () => {
    setWakeError('')
    try {
      await api('POST', '/agent/swarms/' + encodeURIComponent(data.id) + '/members/' + encodeURIComponent(member.id) + '/retry', {
        expectedRevision: data.revision,
        commandKey: crypto.randomUUID(),
      })
    } catch (cause) {
      await onChanged()
      throw cause
    }
    setRetry(value => value + 1)
    await onChanged()
  }
  const canComposeOffline = !target && memberWritable
  const offlineStatus = wakeSent
    ? (!taskId ? 'swarm.member.startSent' : 'swarm.member.wakeSent')
    : !taskId ? 'swarm.member.unassignedStart'
      : canRecover ? 'swarm.member.dormantWake'
        : isQueuedOrStarting ? 'swarm.member.queuedStarting'
          : isPrelaunchFailed ? 'swarm.member.prelaunchFailed'
            : 'swarm.member.sessionUnavailable'
  const sendWake = async () => {
    const body = wakeDraft.trim()
    if (!body || wakeSending || blockedReason || !canComposeOffline) return
    setWakeSending(true)
    setWakeError('')
    try {
      await send(body)
      setWakeDraft('')
      setWakeSent(true)
    } catch (cause) {
      const code = (cause as { apiError?: { code?: string } }).apiError?.code
      const mapped = swarmActionErrorKey(code)
      setWakeError(mapped ? t(mapped) : cause instanceof Error && cause.message ? cause.message : t('agent.requestFailed'))
    } finally {
      setWakeSending(false)
    }
  }
  const hasAgentPrivateRecords = privateHistory.records.some(item => item.authorKind && item.authorKind !== 'human')
  const recordsAction = hasAgentPrivateRecords && <button type="button" className="tt-act" aria-pressed={showRecords} onClick={() => setShowRecords(value => !value)}>{t('swarm.workspace.privateRecords')}</button>
  const nativeAction = target?.kind === 'native' && <button type="button" className="tt-act swarm-icon-action" aria-label={t('swarm.managed.openSession')} onClick={() => openAgentPage('session', target.id)}><TerminalIcon size={15} /></button>
  const actions = <>{recordsAction}{nativeAction}</>
  const renderPrivateItem = (item: typeof privateHistory.records[number]) => {
    const isHuman = !item.authorKind || item.authorKind === 'human'
    const route = !isHuman && item.author
      ? t('swarm.workspace.privateRoute', { from: cleanMemberName(item.author), to: cleanMemberName(item.recipientName || member.name) })
      : null
    const cleaned = cleanSwarmMessageText(item.text, t('swarm.chat.internalId'))
    return <li key={item.id} data-author-kind={isHuman ? 'human' : item.authorKind}>
      {route && <small>{route}</small>}
      <p className={isHuman ? 'swarm-human-card' : undefined}>{cleaned}</p>
      <Timestamp value={item.createdMs} />
    </li>
  }
  const recordsPane = showRecords && <div className="swarm-private-records" role="region" aria-label={t('swarm.workspace.privateRecords')}>
    {!privateHistory.supported ? <p role="status">{t(privateHistory.loading ? 'common.loading' : 'swarm.workspace.privateUnavailable')} <button type="button" className="tt-act" onClick={privateHistory.refresh}>{t('agent.retry')}</button></p> : <>
      {privateHistory.hasEarlier && <button type="button" className="tt-act" disabled={privateHistory.loadingMore} onClick={() => void privateHistory.loadEarlier()}>{t('swarm.member.earlier')}</button>}
      {privateHistory.moreFailed && <p role="alert">{t('agent.requestFailed')}</p>}
      {privateHistory.records.length ? <ol>{privateHistory.records.map(renderPrivateItem)}</ol> :
        <p className="swarm-note">{t('swarm.workspace.noPrivateRecords')}</p>}
    </>}
  </div>
  const previousTask = pending?.taskId || (pending?.workId === member.work?.id ? taskId : undefined)
  return <section className="swarm-member-chat" aria-label={member.name}>
    {(!target || target.kind === 'native' || hasAgentPrivateRecords) && (actionsContainer === undefined ? <div className="swarm-member-session-actions">{actions}</div> : actionsContainer && createPortal(actions, actionsContainer))}
    {reviewRequired && <div className="swarm-work-status swarm-delivery-review">
      <p role="alert">{t(pending?.kind === 'legacy' ? 'swarm.workspace.legacyPending' : 'swarm.workspace.pendingConflict')}</p>
      <div className="swarm-detail-actions">
        {previousTask && <button type="button" className="tt-act" onClick={() => openAgentPage('tasks', previousTask)}>{t('swarm.managed.openTask')}</button>}
        {onGroup && <button type="button" className="tt-act" onClick={onGroup}>{t('swarm.workspace.viewSharedChat')}</button>}
        <button type="button" className="tt-act" onClick={discardPending}>{t('swarm.workspace.discardPending')}</button>
      </div>
    </div>}
    {recordsPane}
    <div hidden={showRecords} className="swarm-member-transcript">
      {loading ? <Spin /> : !target && canComposeOffline ? <div className="swarm-member-wake">
        <div className="swarm-member-wake-head">
          <SwarmSessionRecovery
            key={identity}
            status={offlineStatus}
            swarmId={canRecover ? data.id : undefined}
            refresh={canRetryMember ? retryMember : canRecover || (taskId && !isQueuedOrStarting) ? async () => { setRetry(value => value + 1); await onChanged() } : undefined}
          >
            {taskId && <button type="button" className="tt-act" onClick={() => openAgentPage('tasks', taskId)}>{t('swarm.managed.openTask')}</button>}
            <button type="button" className="tt-act" onClick={onMain}>{t('swarm.relations.adjustMain')}</button>
          </SwarmSessionRecovery>
        </div>
        <div className="swarm-private-records swarm-member-wake-log">
          {privateHistory.supported && privateHistory.hasEarlier && <button type="button" className="tt-act" disabled={privateHistory.loadingMore} onClick={() => void privateHistory.loadEarlier()}>{t('swarm.member.earlier')}</button>}
          {privateHistory.moreFailed && <p role="alert">{t('agent.requestFailed')}</p>}
          {privateHistory.supported && privateHistory.records.length > 0 && <ol>{privateHistory.records.map(renderPrivateItem)}</ol>}
        </div>
        {wakeError && <p className="swarm-member-wake-error" role="alert">{wakeError}</p>}
        {blockedReason && !reviewRequired && <p className="swarm-note" role="status">{blockedReason}</p>}
        <ConversationComposer
          className="swarm-chat-composer"
          value={wakeDraft}
          onChange={value => { setWakeDraft(value); if (wakeError) setWakeError('') }}
          label={t('agent.message')}
          placeholder={t(!taskId ? 'swarm.member.startPlaceholder' : 'swarm.member.wakePlaceholder')}
          disabled={!!blockedReason}
          send={{ label: t('common.send'), pending: wakeSending, disabled: !!blockedReason, onClick: () => void sendWake() }}
        />
      </div> : !target ? <SwarmSessionRecovery
        key={identity}
        status={taskId ? 'swarm.member.sessionUnavailable' : 'swarm.member.unassigned'}
        swarmId={canRecover ? data.id : undefined}
        refresh={(taskId || member.registered?.provider) && !data.archived ? async () => { setRetry(value => value + 1); await onChanged() } : undefined}
      >
        {taskId && <button type="button" className="tt-act" onClick={() => openAgentPage('tasks', taskId)}>{t('swarm.managed.openTask')}</button>}
        <button type="button" className="tt-act" onClick={onMain}>{t('swarm.relations.adjustMain')}</button>
      </SwarmSessionRecovery> :
        target.kind === 'native' ? <NativeSession key={target.id} id={target.id} node={node} projects={[]} embedded expectedTask={{ id: target.taskId, projectId: target.projectId, conversationId: member.registered!.instance!.conversationId, branchId: member.registered!.instance!.branchId, revision: member.work!.revision! }} onChanged={onChanged} onSession={onSession} onManagedSend={send} blockedReason={blockedReason} /> :
          <MemberCLIChat key={identity} swarmId={data.id} member={member} sessionId={target.id} sessionIdentity={sessions.value.find(session => session.name === target.id)?.identity} executor={target.kind} onSend={send} onSession={onSession} actionsContainer={actionsContainer} extraActions={null} blockedReason={blockedReason} />}
    </div>
  </section>
}

function MemberCLIChat({ swarmId, member, sessionId, sessionIdentity, executor, onSend, onSession, actionsContainer, extraActions, blockedReason }: {
  swarmId: string; member: SwarmTeamMember; sessionId: string; sessionIdentity?: string; executor: string; onSend: (text: string) => Promise<void>; onSession: (id: string) => void
  actionsContainer?: HTMLElement | null; extraActions: React.ReactNode; blockedReason?: string
}) {
  const [ready, setReady] = useState(false)
  useLayoutEffect(() => { transferMemberDraft(swarmId, member, sessionId); setReady(true) }, [swarmId, member.id, sessionId])
  return ready ? <ExecutorSessionChat sessionId={sessionId} sessionIdentity={sessionIdentity} executor={executor} storageKey={'roami.swarm.member.view:' + nodeApi('/sessions/' + encodeURIComponent(sessionId))} onSend={onSend} onSession={onSession} actionsContainer={actionsContainer} extraActions={extraActions} blockedReason={blockedReason} /> : <Spin />
}
