import { createPortal } from 'react-dom'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Spin } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { usePersistedViewState } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'
import { useSessionOverview } from '../../session-overview'
import { nodeApi, useCurrentNodeId } from '../cluster/node-url'
import { openAgentPage } from '../agent/workspace/agent-page-route'
import type { TaskDetail } from '../agent/tasks/agent-task-protocol'
import NativeSession from '../agent/native/NativeSession'
import ExecutorSessionChat from '../chat/ExecutorSessionChat'
import type { SwarmTeamMember } from './swarm-members'
import type { SwarmSnapshot } from './swarm-protocol'
import { useSwarmPrivateMessages } from './useSwarmPrivateMessages'
import { memberDraft, transferMemberDraft } from './swarm-member-draft'
import { memberSession, memberSessionIdentity } from './swarm-member-session'

type MemberPending = { text: string; revision: number; key: string; workId: string }
function seedPending(data: SwarmSnapshot, member: SwarmTeamMember, key: string): MemberPending | null {
  try {
    const legacy = memberDraft(data.id, member)
    const old = legacy && readPersisted(key + ':migration') !== legacy.raw ? legacy.saved?.pending : null
    const saved = JSON.parse(readPersisted(key) || 'null') || (old?.body?.workId === member.work?.id ? { text: old.body.text, revision: old.body.taskRevision, key: old.key, workId: old.body.workId } : null)
    return saved && typeof saved.text === 'string' && Number.isInteger(saved.revision) && typeof saved.key === 'string' && typeof saved.workId === 'string' ? saved : null
  } catch { return null }
}

export default function SwarmMemberChat({ data, member, onMain, onSession, onChanged, actionsContainer }: { data: SwarmSnapshot; member: SwarmTeamMember; onMain: () => void; onSession: (id: string) => void; onChanged: () => void; actionsContainer?: HTMLElement | null }) {
  const { t } = useI18n(), node = useCurrentNodeId(), sessions = useSessionOverview(!data.archived)
  const identity = nodeApi('/agent/swarms/' + data.id) + ':' + memberSessionIdentity(data, member)
  const [loaded, setLoaded] = useState<{ identity: string; detail?: TaskDetail }>({ identity: '' })
  const [retry, setRetry] = useState(0)
  const [showRecords, setShowRecords] = useState(false)
  const privateHistory = useSwarmPrivateMessages(data.id, member.id)
  const blockedReason = member.registered?.intakePaused ? t('swarm.workspace.intakePaused') : data.workPause ? t('swarm.work.paused') :
    !privateHistory.supported ? t(privateHistory.loading ? 'common.loading' : 'swarm.workspace.privateUnavailable') : ''
  const taskId = member.work?.task_id
  const pendingKey = 'roami.swarm.member.pending:' + nodeApi('/agent/swarms/' + data.id) + ':' + member.id
  const [pending, setPending] = usePersistedViewState<MemberPending | null>('swarm.member.pending:' + data.id + ':' + member.id, pendingKey, () => seedPending(data, member, pendingKey), { policy: value => value ? 'draft' : 'view' })
  const pendingRef = useRef(pending); pendingRef.current = pending
  useEffect(() => {
    const legacy = memberDraft(data.id, member), current = pendingRef.current
    if (!current || legacy?.saved?.pending?.key !== current.key) return
    writePersisted(pendingKey, JSON.stringify(current)); writePersisted(pendingKey + ':migration', legacy.raw)
  }, [pendingKey, pending, data.id, member.id])
  const send = async (text: string) => {
    if (blockedReason) throw new Error(blockedReason)
    if (!member.work?.task_id || !member.work.revision || !target || data.archived || nodeApi('/agent/swarms/' + data.id) + ':' + memberSessionIdentity(data, member) !== identity) throw new Error(t('swarm.member.sessionUnavailable'))
    const previous = pendingRef.current
    const request = previous && previous.text === text && previous.workId === member.work!.id ? previous : { text, revision: member.work!.revision, workId: member.work!.id, key: crypto.randomUUID() }
    if (request !== previous) { pendingRef.current = request; setPending(request) }
    writePersisted(pendingKey, JSON.stringify(request))
    try {
      await api('POST', '/agent/swarms/' + encodeURIComponent(data.id) + '/messages', {
        audience: 'member', recipientMemberId: member.id,
        text: request.text, workId: request.workId, taskRevision: request.revision, commandKey: request.key,
      })
    } catch (cause) {
      const code = (cause as { apiError?: { code?: string } }).apiError?.code
      if (code === 'SWARM_MEMBER_INTAKE_PAUSED' || code === 'TASK_REVISION_CHANGED') {
        if (pendingRef.current?.key === request.key) { pendingRef.current = null; setPending(null); writePersisted(pendingKey, null) }
        onChanged()
        if (code === 'SWARM_MEMBER_INTAKE_PAUSED') throw new Error(t('swarm.workspace.intakePaused'))
      }
      throw cause
    }
    if (pendingRef.current?.key === request.key) {
      pendingRef.current = null; setPending(null); writePersisted(pendingKey, null)
    }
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
  const target = loaded.identity === identity && loaded.detail ? memberSession(data, member, loaded.detail, sessions.failed ? [] : sessions.value) : null
  const loading = loaded.identity !== identity
  const recordsAction = <button type="button" className="tt-act" aria-pressed={showRecords} onClick={() => setShowRecords(value => !value)}>{t('swarm.workspace.privateRecords')}</button>
  const nativeAction = target?.kind === 'native' && <button type="button" className="tt-act" onClick={() => openAgentPage('session', target.id)}>{t('swarm.managed.openSession')}</button>
  const actions = <>{nativeAction}{recordsAction}</>
  const recordsPane = showRecords && <div className="swarm-private-records" role="region" aria-label={t('swarm.workspace.privateRecords')}>
    {!privateHistory.supported ? <p role="status">{t(privateHistory.loading ? 'common.loading' : 'swarm.workspace.privateUnavailable')} <button type="button" className="tt-act" onClick={privateHistory.refresh}>{t('agent.retry')}</button></p> : <>
      {privateHistory.hasEarlier && <button type="button" className="tt-act" disabled={privateHistory.loadingMore} onClick={() => void privateHistory.loadEarlier()}>{t('swarm.member.earlier')}</button>}
      {privateHistory.moreFailed && <p role="alert">{t('agent.requestFailed')}</p>}
      {privateHistory.records.length ? <ol>{privateHistory.records.map(item => <li key={item.id}><p>{item.text}</p><time dateTime={new Date(item.createdMs).toISOString()}>{new Date(item.createdMs).toLocaleString()}</time></li>)}</ol> :
        <p className="swarm-note">{t('swarm.workspace.noPrivateRecords')}</p>}
    </>}
  </div>
  return <section className="swarm-member-chat" aria-label={member.name}>
    {(!target || target.kind === 'native') && (actionsContainer === undefined ? <div className="swarm-member-session-actions">{actions}</div> : actionsContainer && createPortal(actions, actionsContainer))}
    {recordsPane}
    <div hidden={showRecords} className="swarm-member-transcript">
      {loading ? <Spin /> : !target ? <div className="swarm-note" role="status"><p>{t(taskId ? 'swarm.member.sessionUnavailable' : 'swarm.member.unassigned')}</p><div className="swarm-detail-actions">{taskId && <><button type="button" className="tt-act" onClick={() => setRetry(value => value + 1)}>{t('agent.retry')}</button><button type="button" className="tt-act" onClick={() => openAgentPage('tasks', taskId)}>{t('swarm.managed.openTask')}</button></>}<button type="button" className="tt-act" onClick={onMain}>{t('swarm.relations.adjustMain')}</button></div></div> :
        target.kind === 'native' ? <NativeSession key={target.id} id={target.id} node={node} projects={[]} embedded expectedTask={{ id: target.taskId, projectId: target.projectId, conversationId: member.registered!.instance!.conversationId, branchId: member.registered!.instance!.branchId, revision: member.work!.revision! }} onChanged={onChanged} onSession={onSession} onManagedSend={send} blockedReason={blockedReason} /> :
          <MemberCLIChat key={identity} swarmId={data.id} member={member} sessionId={target.id} sessionIdentity={sessions.value.find(session => session.name === target.id)?.identity} executor={target.kind} onSend={send} onSession={onSession} actionsContainer={actionsContainer} extraActions={recordsAction} blockedReason={blockedReason} />}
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
