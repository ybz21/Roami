import { lazy, Suspense, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Spin } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { CloseIcon } from '../../icons'
import BackButton from '../BackButton'
import MobileSubPage from '../MobileSubPage'
import { nodeApi } from '../cluster/node-url'
import { artifactPreviewHref } from '../agent/tasks/artifact-preview-route'
import { taskTopic } from '../agent/tasks/task-topic'
import { usePagedAgentData } from '../agent/workspace/usePagedAgentData'
import type { AgentTask } from '../agent/workspace/agent-protocol'
import Markdown from '../markdown/Markdown'
import type { SwarmTeamMember } from './swarm-members'
import { swarmStateToken, type SwarmMember, type SwarmSnapshot, type SwarmWork } from './swarm-protocol'

const tabs = ['settings', 'artifacts', 'tasks'] as const
const TaskInspector = lazy(() => import('../agent/tasks/AgentTasks').then(module => ({ default: module.TaskInspector })))
type MemberTab = typeof tabs[number]
type Artifact = { id: string; name: string }
type ExecutionReceipt = {
  receiptId: string; source: 'host_execution_result'; taskId: string; taskRevision: number; runId: string
  resultSha256: string; executionState: string; outcomeKnown: boolean | null; inputStopped: boolean | null
}
type Round = {
  id: number; task_id: string; revision: number; request_text: string | null; sourceUnavailable?: boolean; state: string
  attempts?: { runId: string }[]; artifacts?: Artifact[]; verification?: NonNullable<SwarmWork['evidence']>['verification']
  executionReceipt?: ExecutionReceipt
}
type MemberDetail = { member: SwarmMember & { duty: string }; rounds: { items: Round[]; hasMore: boolean; nextBefore: number | null } }
type TaskSelection = { id: string; label: string; round?: Round; source: string }

export default function SwarmMemberDetails({ data, member, settings, onClose, onSession, onChanged }: {
  data: SwarmSnapshot; member?: SwarmTeamMember; settings: ReactNode; onClose: () => void
  onSession: (id: string) => void; onChanged: () => void
}) {
  const { t, locale } = useI18n(), { phone } = useLayout()
  const [tab, setTab] = useState<MemberTab>('settings')
  const [task, setTask] = useState<TaskSelection>()
  const tabId = useId()
  const taskList = useRef<HTMLDivElement>(null)
  const taskReturn = useRef<{ source: string; top: number }>()
  const title = member?.name || t('swarm.conversation.main')
  const path = member?.registered ? `/agent/swarms/${encodeURIComponent(data.id)}/members/${encodeURIComponent(member.id)}` : null
  const scope = path && nodeApi(path)
  const request = useRef<AbortController>()
  const [detail, setDetail] = useState<MemberDetail>()
  const [busy, setBusy] = useState(false), [failed, setFailed] = useState(false)
  const seeRecords = tab !== 'settings'
  const mainTasks = usePagedAgentData<AgentTask>(!member && tab === 'tasks' && data.mainConversationId
    ? '/agent/task-list?conversationId=' + encodeURIComponent(data.mainConversationId) + '&limit=20&filter=all' : null, 0)

  const load = async (before?: number) => {
    if (!path || !scope) return
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    setBusy(true); setFailed(false)
    const current = () => !controller.signal.aborted && nodeApi(path) === scope
    try {
      const response = await api('GET', path + (before ? '?before=' + before : ''), undefined, { signal: controller.signal })
      const next = response.data as MemberDetail
      if (!current()) return
      if (next.member.id !== member?.id || next.member.swarm_id !== data.id) throw new Error('MEMBER_BINDING_CHANGED')
      setDetail(prior => before && prior ? { ...next, rounds: { ...next.rounds, items: [...prior.rounds.items, ...next.rounds.items] } } : next)
    } catch { if (current()) setFailed(true) }
    finally { if (current()) setBusy(false) }
  }
  useEffect(() => {
    if (!seeRecords || !path) return
    void load()
    return () => request.current?.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scope, seeRecords])

  useLayoutEffect(() => {
    if (task || !taskReturn.current || !taskList.current) return
    taskList.current.scrollTop = taskReturn.current.top
    const opener = Array.from(taskList.current.querySelectorAll<HTMLButtonElement>('[data-round]')).find(el => el.dataset.round === taskReturn.current?.source)
    opener?.focus({ preventScroll: true })
    taskReturn.current = undefined
  }, [task])

  const openTask = (next: TaskSelection) => {
    taskReturn.current = { source: next.source, top: taskList.current?.scrollTop || 0 }
    setTask(next)
  }
  const selectTab = (next: MemberTab) => { setTask(undefined); setTab(next) }
  const tabList = <div className="swarm-member-tabs" role="tablist" aria-label={title} onKeyDown={event => {
    const current = tabs.indexOf(tab)
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? tabs.length - 1 :
      event.key === 'ArrowRight' ? (current + 1) % tabs.length : event.key === 'ArrowLeft' ? (current + tabs.length - 1) % tabs.length : -1
    if (next < 0) return
    event.preventDefault()
    selectTab(tabs[next])
    event.currentTarget.querySelectorAll('button')[next]?.focus({ preventScroll: true })
  }}>{tabs.map(key => <button type="button" key={key} role="tab" id={tabId + '-' + key} aria-controls={tabId + '-panel-' + key}
    aria-selected={tab === key} tabIndex={tab === key ? 0 : -1} onClick={() => selectTab(key)}>{t('swarm.workspace.tab.' + key)}</button>)}</div>

  const roundLabel = (round: Round) => t('swarm.member.round', { number: new Intl.NumberFormat(locale).format(round.revision) })
  const rounds = detail?.rounds.items || []
  const eligibleRounds = rounds.filter(round => !round.sourceUnavailable)
  const currentFiles = member?.work?.evidence?.artifacts || []
  const currentRound = rounds.find(round => !round.sourceUnavailable && round.task_id === member?.work?.task_id && round.revision === member?.work?.revision)
  const artifactLinks = (files: Artifact[], receiptId?: string) => <ul className="swarm-member-files">{files.map(file =>
    <li key={file.id}><a href={artifactPreviewHref(file.id)} target={phone ? undefined : '_blank'} rel="noopener noreferrer">{file.name}</a>
      {file.id === receiptId && <small>{t('swarm.workspace.receipt')}</small>}</li>)}</ul>
  const roundVerification = (round: Round) => round.verification ?? (round === currentRound ? member?.work?.evidence?.verification : undefined)
  const unverifiableReceipt = (round: Round) => {
    const verification = roundVerification(round)
    return verification?.receiptAvailability === 'unavailable' || verification?.externalAction === 'unavailable'
  }
  const memberFiles = eligibleRounds.filter(round => round.artifacts?.length || unverifiableReceipt(round))
  const roundFiles = (round: Round) => {
    const receipt = roundVerification(round)?.receipt?.artifactId
    const unavailable = unverifiableReceipt(round)
    const files = (round.artifacts || []).filter(file => !unavailable || file.id !== receipt)
    return <>{files.length > 0 && artifactLinks(files, unavailable ? undefined : receipt)}
      {unavailable && <p className="swarm-note">{t('swarm.workspace.receiptUnavailable')}</p>}</>
  }
  const executionEvidence = (round?: Round) => {
    const result = round?.executionReceipt
    if (!round || !result || result.source !== 'host_execution_result' || result.taskId !== round.task_id ||
      result.taskRevision !== round.revision || !round.attempts?.some(attempt => attempt.runId === result.runId)) return null
    const state = ['succeeded', 'failed', 'interrupted', 'cancelled', 'running', 'unknown', 'blocked'].includes(result.executionState) ? result.executionState : 'unknown'
    return <details className="swarm-receipt-record">
      <summary>{t('swarm.workspace.executionReceipt')} · {t('swarm.managed.state.' + state)} · {t(result.outcomeKnown === true ? 'swarm.workspace.outcomeKnown' : 'swarm.workspace.outcomeUnconfirmed')}</summary>
      <dl><dt>{t('swarm.workspace.receiptId')}</dt><dd>{result.receiptId}</dd>
        <dt>{t('swarm.workspace.runId')}</dt><dd>{result.runId}</dd>
        <dt>{t('swarm.workspace.resultHash')}</dt><dd>{result.resultSha256}</dd></dl>
    </details>
  }
  const files = <>{memberFiles.map(round => <section key={round.id}><h4>{roundLabel(round)}</h4>{roundFiles(round)}</section>)}
    {!path && currentFiles.length > 0 && artifactLinks(currentFiles, member?.work?.evidence?.verification?.receipt?.artifactId)}
    {!busy && !failed && !memberFiles.length && (path || !currentFiles.length) && <p className="swarm-note">{t('swarm.workspace.noArtifacts')}</p>}</>

  const taskRow = (id: string, source: string, label: string, state: string, hint?: string, round?: Round) => <li key={source}>
    <button type="button" className="swarm-task-row" data-round={source} onClick={() => openTask({ id, source, label, round })}>
      <strong>{label}</strong>{hint && <small>{hint}</small>}<span className="swarm-state" style={{ color: `var(${swarmStateToken(state)})` }}>{t('swarm.managed.state.' + state)}</span>
    </button></li>
  const ownedMainTasks = mainTasks.items.filter(item => item.origin_conversation_id === data.mainConversationId
    && (!data.target.projectId || item.projectId === data.target.projectId) && !data.work.some(work => work.task_id === item.id))
  const memberTasks = rounds.map(round => {
    const work = !round.sourceUnavailable && data.work.find(item => item.memberId === member?.id && item.task_id === round.task_id)
    const label = work ? work.title : round === currentRound && member?.work ? member.work.title : roundLabel(round)
    return taskRow(round.task_id, String(round.id), label, round.state,
      round === currentRound ? roundLabel(round) : t('swarm.workspace.historyRound'), round)
  })
  const currentWork = member?.work
  if (currentWork?.task_id && !rounds.some(round => round.task_id === currentWork.task_id && round.revision === currentWork.revision)) {
    memberTasks.unshift(taskRow(currentWork.task_id, 'current', currentWork.title, currentWork.state))
  }
  const taskRows = member ? memberTasks : ownedMainTasks.map(item =>
    taskRow(item.id, item.id, taskTopic(item) || t('agent.task.untitled'), item.state))
  const loadMore = detail?.rounds.nextBefore
  const tasks = <>
    {mainTasks.loading && !member && <Spin />}
    {mainTasks.failed && !member && <p role="alert">{t('agent.requestFailed')} <button type="button" className="tt-act" onClick={mainTasks.refresh}>{t('agent.retry')}</button></p>}
    <ul className="swarm-member-task-list">{taskRows}</ul>
    {!taskRows.length && !busy && !failed && !mainTasks.loading && !mainTasks.failed && <p className="swarm-note">{t('swarm.member.noRounds')}</p>}
    {!member && mainTasks.hasMore && <button type="button" className="tt-act" disabled={mainTasks.loadingMore} onClick={() => void mainTasks.loadMore()}>{t('swarm.member.earlier')}</button>}
  </>
  const records = <>
    {path && busy && !detail && <Spin />}
    {path && failed && <p role="alert">{t('swarm.member.loadFailed')} <button type="button" className="tt-act" disabled={busy} onClick={() => void load()}>{t('agent.retry')}</button></p>}
    {tab === 'tasks' && detail?.member.duty && <details><summary>{t('swarm.duty')}</summary><Markdown>{detail.member.duty}</Markdown></details>}
    {tab === 'artifacts' ? files : tasks}
    {path && loadMore != null && <button type="button" className="tt-act" disabled={busy} onClick={() => void load(loadMore)}>{t('swarm.member.earlier')}</button>}
  </>
  const closeTask = () => setTask(undefined)
  const header = <header className="swarm-workspace-head swarm-member-head">
    {phone && <BackButton onClick={onClose} />}
    <div className="swarm-head-title"><strong title={title}>{title}</strong></div>
    {tabList}
    {!phone && <button type="button" className="tt-act swarm-icon-action" aria-label={t('common.close')} onClick={onClose}><CloseIcon /></button>}
  </header>
  const current = task && (!member || currentWork?.task_id === task.id && (!task.round || currentWork.revision === task.round.revision))
  const taskDetail = task && <section className="swarm-member-task-detail">
    <header className="swarm-workspace-head swarm-member-head">
      <BackButton label={t('swarm.workspace.backToMemberTasks')} onClick={closeTask} />
      <div className="swarm-head-title"><strong>{task.label}</strong></div>
      {!phone && <button type="button" className="tt-act swarm-icon-action" aria-label={t('common.close')} onClick={onClose}><CloseIcon /></button>}
    </header>
    <div className="swarm-member-panel-body">
      {task.round?.sourceUnavailable ? <p>{t('swarm.member.sourceUnavailable')}</p> : current ? <Suspense fallback={<Spin />}><TaskInspector id={task.id} hideBack onBack={closeTask}
        select={id => openTask({ id, label: t('swarm.workspace.tab.tasks'), source: task.source })} onSession={onSession} onChanged={onChanged} /></Suspense> :
        <>{task.round && <p>{t('swarm.managed.state.' + task.round.state)}</p>}
          {task.round?.request_text && <Markdown>{task.round.request_text}</Markdown>}
          {task.round && roundFiles(task.round)}</>}
      {current && task.round && unverifiableReceipt(task.round) && <p className="swarm-note">{t('swarm.workspace.receiptUnavailable')}</p>}
      {!task.round?.sourceUnavailable && executionEvidence(task.round)}
    </div>
  </section>
  const memberPanel = <section className="swarm-member-panel" aria-label={title} hidden={!!task}>
    {header}
    {tabs.map(key => <div className="swarm-member-panel-body" key={key} ref={key === 'tasks' ? taskList : undefined} id={tabId + '-panel-' + key}
      role="tabpanel" aria-labelledby={tabId + '-' + key} tabIndex={0} hidden={tab !== key}>{tab === key ? key === 'settings' ? <>
        {settings}
        {member?.work?.attempt?.interactionCode === 'CLAUDE_GATEWAY_COMPATIBILITY_WAIT' && <p className="swarm-note" role="status">{t('agent.task.gatewayCompatibilityNotice')}</p>}
      </> : records : null}</div>)}
  </section>
  return phone ? task ? <MobileSubPage key="task" onBack={closeTask}>{taskDetail}</MobileSubPage> :
    <MobileSubPage key="member" onBack={onClose}>{memberPanel}</MobileSubPage> : <>{memberPanel}{taskDetail}</>
}
