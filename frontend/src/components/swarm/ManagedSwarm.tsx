import BackButton from '../BackButton'
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { currentNodeId, nodeApi, useCurrentNodeId } from '../cluster/node-url'
import { App, Spin } from 'antd'
import { api } from '../../api'
import { useSessionOverview } from '../../session-overview'
import { useLayout } from '../../layout'
import { useI18n } from '../../i18n'
import { useViewState, useWorkspaceStateStore } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'
import { CloseIcon, GearIcon, MoreIcon, PanelRightIcon, PauseIcon, PlayIcon, PlusIcon, UserIcon } from '../../icons'
import MobileSubPage from '../MobileSubPage'
import Markdown from '../markdown/Markdown'
import { RestrictedMarkdown } from '../markdown/markdown-resource-policy'
import { taskExecutor, type TaskDetail } from '../agent/tasks/agent-task-protocol'
import { openAgentPage } from '../agent/workspace/agent-page-route'
import { useSwarmSnapshot } from './useSwarmSnapshot'
import { swarmActionErrorKey } from './swarm-action-error'
import SwarmPulsePanel, { SwarmPulseSummary } from './SwarmPulsePanel'
import SwarmWorkspaceDivider, { useSwarmWorkspaceWidth } from './SwarmWorkspaceDivider'
import SwarmConversations from './SwarmConversations'
import SwarmMainChat from './SwarmMainChat'
import SwarmMemberChat from './SwarmMemberChat'
import SwarmSessionRecovery from './SwarmSessionRecovery'
import { useSwarmConversationSelection } from './swarm-conversation-selection'
import { matchesSwarmTaskFilter, swarmTaskFilters, type SwarmTaskFilter } from './swarm-task-filter'
import ConversationComposer from '../chat/ConversationComposer'
import SwarmMemberDetails from './SwarmMemberDetails'
import SwarmMark from './SwarmMark'
import SwarmTeamSettings, { SwarmAddMember } from './SwarmTeamSettings'
import { swarmRoleMembers, swarmMember, retiredSwarmMembers, type SwarmRoleBinding, type SwarmTeamMember } from './swarm-members'
import TeamMemory from './TeamMemory'
import ExternalAcceptance from './ExternalAcceptance'
import { artifactPreviewHref } from '../agent/tasks/artifact-preview-route'
import { matchesSwarmProject, swarmStateToken, type SwarmPost, type SwarmPostPage, type SwarmSnapshot, type SwarmWork } from './swarm-protocol'
import './swarm.css'

function State({ state }: { state: string }) {
  const { t } = useI18n()
  return <span className="swarm-state" style={{ color: `var(${swarmStateToken(state)})` }}>{t(`swarm.managed.state.${state}`)}</span>
}
export default function ManagedSwarm({ id, onBack, openTerm, embedded = false, projectId, identityKind, onManage, renderMain, mainRequest, onRecipientChange, roles }: { id: string; onBack: () => void; openTerm: (id: string) => void; embedded?: boolean; projectId?: string; legacyPath?: string; identityKind?: string; onManage?: () => void; renderMain?: (id: string, actions?: HTMLElement | null, workPaused?: boolean, recovery?: { swarmId: string; onRecovered: () => Promise<void> }) => ReactNode; mainRequest?: string; onRecipientChange?: (recipient: string) => void; roles?: SwarmRoleBinding[] }) {
  const { data, error, missing, refresh, pulse, pulseFailed, refreshPulse } = useSwarmSnapshot(id, true), { t, locale } = useI18n(), { phone } = useLayout(), { message, modal } = App.useApp()
  const [panel, setPanel] = useState<'settings' | 'add' | 'memory' | 'member' | ''>('')
  const [rosterOpen, setRosterOpen] = useState(false)
  const [resumeBlocked, setResumeBlocked] = useState(false)
  const [chatActions, setChatActions] = useState<HTMLDivElement | null>(null)
  const panelKey = 'roami.swarm.panel.v2:' + nodeApi('/agent/swarms/' + id)
  const store = useWorkspaceStateStore()
  const node = useCurrentNodeId()
  const panelScope = useMemo(() => store.node(node).child('page', panelKey), [store, node, panelKey])
  const [recipient, setRecipient] = useSwarmConversationSelection(panelKey + ':conversation', mainRequest)
  const [selected, setSelected] = useState(recipient), [detail, setDetail] = useState<string | null>(null), [busy, setBusy] = useState(false)
  const [tab, setTab] = useViewState('tab', () => {
    const saved = readPersisted(panelKey)
    return saved === 'pulse' ? 'pulse' : 'board'
  }, { scope: panelScope })
  const [pulseOpen, setPulseOpen] = useState(false)
  const sceneKey = panelKey + ':scene:' + (phone ? 'phone' : 'desktop')
  const [studioOpen, setStudioOpen] = useViewState(sceneKey, () => { const saved = readPersisted(sceneKey); return saved ? saved === 'on' : !phone }, { scope: panelScope })
  const taskList = useRef<HTMLUListElement>(null), taskScroll = useRef(0)
  const showWorkspace = (open: boolean) => { if (taskList.current) taskScroll.current = taskList.current.scrollTop; setStudioOpen(open); writePersisted(sceneKey, open ? 'on' : 'off') }
  const [memberDetail, setMemberDetail] = useState<string | null>(null)
  const projectMatches = !projectId || (data && matchesSwarmProject(data, projectId))
  const roster = useMemo(() => data && projectMatches ? swarmRoleMembers(data, roles, projectId) : null, [data?.members, data?.work, data?.memberProtocol, data?.currentMemberIds, data?.id, data?.target.projectId, projectMatches, roles, projectId])
  const registryUnavailable = !projectMatches || (roster?.configured && data?.memberProtocol !== 1)
  const members = roster?.members || [], currentMembers = roster?.current || []
  const registeredUnassigned = roster?.historical.filter(member => member.registered && !member.registered.workId && !member.roundCount) || []
  const directoryHistory = roster?.historical.filter(member => !registeredUnassigned.includes(member))
  const retiredMembers = useMemo(() => data && projectMatches ? retiredSwarmMembers(data) : [], [data?.retiredMembers, projectMatches])
  const [includeHistory, setIncludeHistory] = useState(false)
  const filterKey = panelKey + ':tasks'
  const [taskFilter, setTaskFilter] = useViewState('tasks', () => { const saved = readPersisted(filterKey); return swarmTaskFilters.includes(saved as SwarmTaskFilter) ? saved as SwarmTaskFilter : 'active' }, { scope: panelScope })
  const filterTasks = (value: SwarmTaskFilter) => { setTaskFilter(value); writePersisted(filterKey, value); taskScroll.current = 0 }
  const boardWork = roster?.unavailable ? [] : data?.work.filter(work => !roster?.configured || includeHistory || currentMembers.some(member => member.work?.id === work.id)) || []
  const filteredWork = boardWork.filter(work => matchesSwarmTaskFilter(work, taskFilter))
  const [teamOpen, setTeamOpen] = useState(false)
  const controlKey = useRef<{ action: string; revision: number; key: string } | null>(null)
  useEffect(() => { writePersisted(panelKey, tab) }, [tab, panelKey])
  useLayoutEffect(() => {
    if (!mainRequest || recipient !== 'main') return
    setSelected('main')
    setMemberDetail(null)
    setPanel(current => current === 'member' ? '' : current)
    setDetail(null)
    setTeamOpen(false)
    setPulseOpen(false)
  }, [mainRequest, recipient])
  const switchTab = (next: string) => {
    if (taskList.current) taskScroll.current = taskList.current.scrollTop
    setTab(next)
  }
  useLayoutEffect(() => { if (taskList.current) taskList.current.scrollTop = taskScroll.current }, [tab, detail, studioOpen])
  const workspaceVisible = phone ? studioOpen && !teamOpen && !detail && !panel : studioOpen || Boolean(panel)
  const workspaceHost = useRef<HTMLDivElement>(null)
  const workspaceSize = useSwarmWorkspaceWidth(workspaceHost, panelKey, Boolean(data) && !phone && workspaceVisible)
  const retryAt = !data?.paused && !data?.archived ? data?.mainModelWait?.retryAtMs : undefined
  const control = async (action: string) => {
    if (!data || busy) return
    if (!controlKey.current || controlKey.current.action !== action || controlKey.current.revision !== data.revision) controlKey.current = { action, revision: data.revision, key: crypto.randomUUID() }
    setBusy(true)
    try {
      await api('POST', `/agent/swarms/${encodeURIComponent(id)}/control`, { action, expectedRevision: data.revision, commandKey: controlKey.current.key })
      controlKey.current = null
      if (currentNodeId() === node) { setResumeBlocked(false); await refresh() }
    } catch (cause) {
      if (currentNodeId() !== node) return
      const error = cause as { status?: number; apiError?: { code?: string } }
      if (error.status === 409) controlKey.current = null
      if (action === 'resume_work' && error.apiError?.code === 'SWARM_MEMBER_INTAKE_PAUSED') setResumeBlocked(true)
      else message.error(t(swarmActionErrorKey(error.apiError?.code) ?? (action === 'resume_work' ? 'swarm.work.resumeFailed' : action === 'pause_work' ? 'swarm.work.pauseFailed' : 'swarm.managed.actionFailed')))
      await refresh()
    } finally { setBusy(false) }
  }
  const memberCommand = useRef<{ action: string; id: string; revision: number; key: string; removeFromDelegation?: boolean }>()
  const memberLifecycle = async (action: 'retire' | 'restore' | 'pause_intake' | 'resume_intake', memberId: string, options?: { removeFromDelegation?: boolean }) => {
    if (!data || busy) return
    setBusy(true)
    const prune = Boolean(options?.removeFromDelegation)
    if (!memberCommand.current || memberCommand.current.action !== action || memberCommand.current.id !== memberId || memberCommand.current.revision !== data.revision || Boolean(memberCommand.current.removeFromDelegation) !== prune) {
      memberCommand.current = { action, id: memberId, revision: data.revision, key: crypto.randomUUID(), removeFromDelegation: prune }
    }
    try {
      await api('POST', `/agent/swarms/${encodeURIComponent(id)}/members/lifecycle`, {
        action, memberIds: [memberId], expectedRevision: data.revision, commandKey: memberCommand.current.key,
        ...(prune ? { removeFromDelegation: true } : {}),
      })
      memberCommand.current = undefined
      if (currentNodeId() === node) await refresh()
    } catch (cause) {
      if (currentNodeId() !== node) return
      const error = cause as { status?: number; apiError?: { code?: string } }
      if (error.status === 409) memberCommand.current = undefined
      const code = error.apiError?.code
      message.error(t(swarmActionErrorKey(code) ?? (action === 'restore' ? 'swarm.member.restoreFailed' : 'swarm.workspace.memberActionFailed')))
      await refresh()
    } finally { setBusy(false) }
  }
  if (!data) return <div className="swarm-loading">{missing ? <><p role="alert">{t('swarm.managed.relinkTeam')}</p><button type="button" className="tt-act" onClick={onBack}>{t('swarm.managed.selectTeam')}</button></> : error ? <><p role="alert">{t('swarm.managed.unavailable')}</p><button type="button" className="tt-act" onClick={() => void refresh()}>{t('agent.retry')}</button></> : <Spin />}</div>
  if (projectId && registryUnavailable) return <p role="alert" className="swarm-stream-error">{t('swarm.member.registryUnavailable')}</p>
  const directoryMembers = [...members, ...retiredMembers]
  const inspectedMember = directoryMembers.find(member => member.id === memberDetail)
  const closePanel = () => {
    setPanel(''); setMemberDetail(null)
    if (memberDetail) requestAnimationFrame(() => {
      const trigger = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-member-settings]'))
        .find(element => element.dataset.memberSettings === memberDetail)
      trigger?.focus({ preventScroll: true })
    })
  }
  const work = roster?.unavailable ? undefined : data.work.find(item => item.id === detail)
  const openWork = (item: SwarmWork) => { setPanel(''); setMemberDetail(null); setSelected(swarmMember(members, item.id)?.id || item.id); setDetail(item.id); switchTab('board'); showWorkspace(true) }
  const openChat = (requested: string) => { const id = swarmMember(directoryMembers, requested)?.id || requested; setSelected(id); setRecipient(id); setTeamOpen(false); onRecipientChange?.(id) }
  const view = <div className="swarm-work-detail">
    {work && <><State state={work.state} />
      {work.evidence?.verification?.state === 'missing' && <p role="status">{t('swarm.managed.evidenceMissing')}</p>}
      {Boolean(work.evidence?.artifacts.length) && <section><h4>{t('swarm.managed.outputs')}</h4>{work.evidence!.artifacts.map(item => <p key={item.id}><a href={artifactPreviewHref(item.id)} target={phone ? undefined : '_blank'} rel="noopener noreferrer">{item.name}</a></p>)}</section>}
      {work.attempt?.summary && <details><summary>{t('swarm.managed.report')}</summary><Markdown>{work.attempt.summary}</Markdown></details>}
      {work.state === 'waiting_user' && work.deliverables?.some(item => item.kind === 'external_action') && <ExternalAcceptance key={work.id + ':' + work.revision} work={work} onAccepted={refresh} />}
      <details className="swarm-description"><summary>{t('swarm.managed.instructions')}</summary><Markdown>{work.goal}</Markdown><h4>{t('swarm.managed.acceptance')}</h4><Markdown>{work.acceptance}</Markdown></details>
      {work.dispatch_error && <p role="alert">{t(work.dispatch_error === 'SWARM_DEPENDENCY_NOT_VERIFIED' ? 'swarm.managed.dependencyBlocked' : 'swarm.managed.dispatchFailed')}</p>}
      {work.dependencies.length > 0 && <section><h4>{t('swarm.managed.dependencies')}</h4>{work.dependencies.map(dep => <p key={dep.upstreamId}>{data.work.find(item => item.id === dep.upstreamId)?.title}</p>)}</section>}
      <div className="swarm-detail-actions">{work.task_id && <button type="button" className="tt-act" onClick={() => openAgentPage('tasks', work.task_id!)}>{t('swarm.managed.openTask')}</button>}</div>
    </>}
  </div>
  const inspectMember = (id: string) => { setMemberDetail(id); setPanel('member') }
  const selectMember = (id: string) => { openChat(id); if (phone) showWorkspace(false) }
  const currentMember = swarmMember(directoryMembers, recipient)
  const directory = <SwarmConversations members={[...currentMembers, ...registeredUnassigned]} historical={directoryHistory} retired={retiredMembers} unbound={roster?.unbound}
    selected={recipient} onSelect={openChat} onSettings={inspectMember} onTask={id => { const item = data.work.find(work => work.id === id); if (item) openWork(item) }} />
  const dispatchStatus = data.workPause?.state === 'stopping' ? t('swarm.work.stoppingHint') : data.workPause?.state === 'blocked' ?
    t(swarmActionErrorKey(data.workPause.errorCode) ?? 'swarm.work.blockedHint') : data.workPause ? t('swarm.work.paused') : data.paused ? t('swarm.managed.paused') : t('swarm.workspace.dispatchOpen')
  const teamButtons = <>
    <button type="button" className="tt-act swarm-icon-action" aria-label={t('swarm.settings.addMember')} disabled={data.archived} onClick={() => setPanel('add')}><PlusIcon /></button>
    <button type="button" className="tt-act swarm-icon-action" aria-label={t('swarm.settings.title')} onClick={() => { setRosterOpen(false); setPanel('settings') }}><GearIcon /></button>
  </>
  const collapsed = !studioOpen || Boolean(panel)
  const workspaceButton = <button type="button" className="tt-act swarm-icon-action" aria-label={t('swarm.workspace.open')} aria-expanded={!collapsed}
    onClick={() => { closePanel(); showWorkspace(true) }}><PanelRightIcon /></button>
  const taskViewBack = () => { setDetail(null); setTimeout(() => {
    Array.from(taskList.current?.querySelectorAll<HTMLButtonElement>('[data-work-id]') || []).find(button => button.dataset.workId === detail)?.focus({ preventScroll: true })
  }) }
  const pulsePanel = <SwarmPulsePanel key={panelKey} pulse={pulse} failed={pulseFailed} refresh={refreshPulse} draftScope={panelScope} />
  const boardTab = tab !== 'pulse' || phone
  const workspaceHeader = () => <header className="swarm-workspace-head swarm-workbench-head">
    {phone ? <BackButton onClick={() => showWorkspace(false)} /> : work && boardTab && <BackButton label={t('swarm.workspace.backToTasks')} onClick={taskViewBack} />}
    <nav className="swarm-tabs" aria-label={t('swarm.managed.workspace')}>
      <button type="button" aria-pressed={boardTab} onClick={() => switchTab('board')}>{t('swarm.managed.tab.board')}</button>
      {phone ? <SwarmPulseSummary pulse={pulse} failed={pulseFailed} open={() => setPulseOpen(true)} /> :
        <button type="button" aria-pressed={tab === 'pulse'} onClick={() => switchTab('pulse')}>{t('swarm.pulse.title')}</button>}
    </nav>
    <div className="swarm-head-actions">{!phone && <button type="button" className="tt-act swarm-icon-action" aria-label={t('workspace.collapsePanel')} onClick={() => showWorkspace(false)}><CloseIcon /></button>}</div>
  </header>
  const workspace = <div className="swarm-workbench" ref={element => { if (element) element.inert = phone && pulseOpen }}>
    {workspaceHeader()}
    {!boardTab ? pulsePanel : <>
      {(!work || phone) && <div className="swarm-task-filters" role="group" aria-label={t('agent.task.filter.label')}>{swarmTaskFilters.map(value => <button type="button" key={value} aria-pressed={taskFilter === value} onClick={() => filterTasks(value)}>{t('agent.task.filter.' + value)}</button>)}{Boolean(roster?.historical.length || retiredMembers.length) && <button type="button" aria-pressed={includeHistory} onClick={() => setIncludeHistory(value => !value)}>{t('swarm.member.includeHistory')}</button>}</div>}
      {roster?.unavailable ? null : !phone && work ? view : !filteredWork.length ? <p className="swarm-note" role="status">{t(taskFilter === 'all' && !boardWork.length ? 'swarm.managed.planning' : 'agent.task.filter.empty')}</p> : <ul ref={taskList} className="swarm-task-list" aria-label={t('swarm.managed.tab.board')}>
        {filteredWork.map(item => <li key={item.id}><button type="button" className="swarm-task-row" data-work-id={item.id} aria-pressed={detail === item.id} onClick={() => openWork(item)}><strong>{item.title}</strong><small>{swarmMember(members, item.id)?.name || item.member_name}</small><State state={item.state} /></button></li>)}
      </ul>}
    </>}
  </div>
  const transition = (member: SwarmTeamMember) => {
    const restoring = member.state === 'retired'
    void memberLifecycle(restoring ? 'restore' : 'retire', member.id, restoring ? undefined : { removeFromDelegation: true })
  }
  const canManageMember = (member: SwarmTeamMember) => Boolean(member.registered) && !data.archived && !busy
  const disableRetire = (member: SwarmTeamMember) => member.state !== 'retired' && ['running', 'preparing', 'cancelling', 'queued', 'verifying', 'unknown'].includes(member.state)
  const scopeActions = inspectedMember && <section className="swarm-settings-member-actions">
    {inspectedMember.state !== 'retired' && <><p role="status">{t(inspectedMember.registered?.intakePaused === true ? 'swarm.workspace.intakePaused' :
      inspectedMember.registered?.intakePaused === false ? 'swarm.workspace.intakeOpen' : 'swarm.workspace.intakeUnsupported')}</p>
      {typeof inspectedMember.registered?.intakePaused === 'boolean' && <button type="button" className="tt-act" disabled={!canManageMember(inspectedMember)}
        onClick={() => modal.confirm({
          title: t(inspectedMember.registered!.intakePaused ? 'swarm.workspace.resumeIntake' : 'swarm.workspace.pauseIntake'),
          content: t('swarm.workspace.intakeHint', { name: inspectedMember.name }),
          onOk: () => memberLifecycle(inspectedMember.registered!.intakePaused ? 'resume_intake' : 'pause_intake', inspectedMember.id),
        })}>{t(inspectedMember.registered.intakePaused ? 'swarm.workspace.resumeIntake' : 'swarm.workspace.pauseIntake')}</button>}</>}
    <button type="button" className="tt-act" disabled={!canManageMember(inspectedMember) || disableRetire(inspectedMember)} onClick={() => transition(inspectedMember)}>{t(inspectedMember.state === 'retired' ? 'swarm.member.restore' : 'swarm.workspace.retire')}</button>
    {disableRetire(inspectedMember) && <div className="swarm-detail-actions">
      <p className="swarm-note">{t('swarm.workspace.retireBlocked')}</p>
      {inspectedMember.work?.task_id && <button type="button" className="tt-act" onClick={() => openAgentPage('tasks', inspectedMember.work!.task_id!)}>{t('swarm.managed.openTask')}</button>}
    </div>}
  </section>
  const workControl = <section className="swarm-team-controls">
    <h3>{t('swarm.workspace.workControl')}</h3>
    <p role="status">{dispatchStatus}</p>
    <div className="swarm-detail-actions">
      <button type="button" className="tt-act" disabled={busy || data.archived || Boolean(data.workPause)} onClick={() => void control(data.paused ? 'resume' : 'pause')}>{t(data.paused ? 'swarm.managed.resume' : 'swarm.managed.pause')}</button>
      <button type="button" className="tt-act swarm-work-control" disabled={busy || data.archived || ['stopping', 'blocked'].includes(data.workPause?.state || '')}
        onClick={() => data.workPause ? void control('resume_work') : modal.confirm({
          title: t('swarm.work.pause'),
          content: <><p>{t('swarm.workspace.pauseWorkHint')}</p>{data.mainState === 'running' && <p>{t('swarm.workspace.runningMain')}</p>}</>,
          onOk: () => control('pause_work'),
        })}>{data.workPause ? <PlayIcon /> : <PauseIcon />}{t(data.workPause?.state === 'stopping' ? 'swarm.work.stopping' : data.workPause ? 'swarm.work.resume' : 'swarm.work.pause')}</button>
    </div>
    {resumeBlocked && data.workPause && <>
      <p role="alert">{t('swarm.workspace.resumeIntakeBlocked')}</p>
      <div className="swarm-detail-actions">{members.filter(member => member.registered?.intakePaused === true).map(member =>
        <button type="button" className="tt-act" key={member.id} onClick={() => inspectMember(member.id)}>{member.name}</button>)}</div>
    </>}
    {data.workPause?.state === 'blocked' && <button type="button" className="tt-act" onClick={() => { closePanel(); switchTab('board'); showWorkspace(true) }}>{t('swarm.managed.tab.board')}</button>}
    <details className="swarm-more-settings"><summary>{t('common.more')}</summary>
      <button type="button" className="tt-act" onClick={() => setPanel('memory')}>{t('swarm.managed.memory')}</button>
      <button type="button" className="tt-act danger" disabled={busy || data.archived || Boolean(data.workPause)} onClick={() => modal.confirm({ title: t('swarm.managed.stopTitle'), content: t('swarm.managed.stopHint'), onOk: () => control('stop') })}>{t('swarm.managed.stop')}</button>
      <button type="button" className="tt-act" disabled={busy || data.archived || Boolean(data.workPause)} onClick={() => modal.confirm({ title: t('swarm.archiveConfirmTitle', { name: data.name }), content: t('swarm.archiveConfirmContent'), onOk: () => control('archive') })}>{t('swarm.archive')}</button>
    </details>
  </section>
  const rosterList = <ul className="swarm-management-roster">{[...currentMembers, ...(roster?.historical || []), ...retiredMembers].map(member => <li key={member.id}>
    <button type="button" className="tt-act" onClick={() => inspectMember(member.id)}>{member.name}</button><State state={member.state} />
    {member.registered && <button type="button" className="tt-act" disabled={!canManageMember(member) || disableRetire(member)} onClick={() => transition(member)}>{t(member.state === 'retired' ? 'swarm.member.restore' : 'swarm.workspace.retire')}</button>}
  </li>)}</ul>
  const panelTitle = t(panel === 'add' ? 'swarm.settings.addMember' : panel === 'memory' ? 'swarm.managed.memory' : 'swarm.settings.title')
  const management = panel === 'member' && memberDetail ? (memberDetail === 'main' || inspectedMember) ? <SwarmMemberDetails
    key={panelKey + ':' + memberDetail} data={data} member={inspectedMember} onClose={closePanel} onSession={openTerm} onChanged={() => void refresh()}
    settings={<><SwarmTeamSettings data={inspectedMember?.state === 'retired' ? { ...data, archived: true } : data} members={inspectedMember ? [inspectedMember] : []} refresh={refresh} section="models" main={memberDetail === 'main'} />{scopeActions}</>} /> : null
    : panel && <section className="swarm-management-panel">
      <header className="swarm-workspace-head swarm-member-head">
        {phone && <BackButton onClick={closePanel} />}
        <div className="swarm-head-title"><strong>{panelTitle}</strong></div>
        {panel === 'settings' && <nav className="swarm-tabs" aria-label={panelTitle}>
          <button type="button" aria-pressed={!rosterOpen} onClick={() => setRosterOpen(false)}>{t('swarm.workspace.tab.settings')}</button>
          <button type="button" aria-pressed={rosterOpen} onClick={() => setRosterOpen(true)}>{t('swarm.conversation.members')}</button>
        </nav>}
        {!phone && <button type="button" className="tt-act swarm-icon-action" aria-label={t('common.close')} onClick={closePanel}><CloseIcon /></button>}
      </header>
      {panel === 'memory' ? <TeamMemory data={data} onReload={refresh} onSaved={async () => { await refresh(); closePanel() }} /> :
        <div className="swarm-management-body">
          {panel === 'add' ? <SwarmAddMember data={data} refresh={refresh} scope={panelScope} onAdded={inspectMember} /> :
            rosterOpen ? rosterList : <SwarmTeamSettings data={data} members={[]} refresh={refresh} section="profile">{workControl}</SwarmTeamSettings>}
        </div>}
    </section>

  const activeMemberCount = currentMembers.filter(member => ['running', 'preparing', 'queued', 'verifying'].includes(member.state)).length
  return <RestrictedMarkdown.Provider value={true}><div className="swarm-managed" data-embedded={embedded}>
    {!embedded && <header className="tt-pagehead"><div className="swarm-page-identity">
      {!phone && <BackButton onClick={onBack} />}<SwarmMark name={data.name} logo={data.logo} /><h2>{data.name}</h2>
    </div></header>}
    {error && <div className="swarm-stream-error" role="status">{t('swarm.managed.reconnecting')}</div>}
    {roster?.unavailable && <div className="tt-data-error" role="status">{t('swarm.member.registryUnavailable')} <button type="button" className="tt-act" onClick={() => void refresh()}>{t('agent.retry')}</button></div>}
    <div ref={workspaceHost} className="swarm-conversation-workspace" data-scene={!phone && workspaceVisible} style={{ '--swarm-workspace-fraction': workspaceSize.fraction } as CSSProperties}>
      {!phone && <aside className="swarm-directory-pane"><header className="swarm-workspace-head"><div className="swarm-head-title"><strong>{t('swarm.conversation.chat')}</strong></div><div className="swarm-head-actions">{teamButtons}</div></header>{directory}</aside>}
      <section className="swarm-conversation-pane" data-recipient={recipient} aria-label={t('swarm.conversation.chat')}>
        <header className="swarm-workspace-head swarm-conversation-head">
          <div className="swarm-head-title">
            <strong>{recipient === 'main' ? t('swarm.conversation.main') : recipient === 'group' ? t('swarm.managed.tab.chat') : currentMember?.name || t('swarm.member.recipientUnavailable')}</strong>
            {recipient === 'group' && currentMembers.length > 0 && <small>{activeMemberCount > 0
              ? t('swarm.chat.groupMembersActive', { count: currentMembers.length, active: activeMemberCount })
              : t('swarm.chat.groupMembers', { count: currentMembers.length })}</small>}
          </div>
          <div className="swarm-head-actions">
            {phone && <button type="button" className="tt-act swarm-icon-action" aria-label={t('swarm.conversation.list')} onClick={() => setTeamOpen(true)}><UserIcon /></button>}
            {(phone || collapsed) && workspaceButton}{phone && teamButtons}
            {recipient !== 'group' && (phone ? <details className="swarm-controls"><summary className="swarm-icon-action" aria-label={t('common.more')}><MoreIcon /></summary><div className="swarm-control-menu" ref={setChatActions} /></details> : <div className="swarm-inline-chat-actions" ref={setChatActions} />)}
          </div>
        </header>
        {data.archived && <p className="swarm-note" role="status">{t('swarm.managed.archived')}</p>}
        {data.workPause && recipient !== 'group' && <p className="swarm-work-status" role="status">{dispatchStatus}</p>}
        {retryAt && (recipient === 'main' || recipient === 'group') && <div className="swarm-work-status" role="status">{t('swarm.chat.mainModelWait', { time: new Intl.DateTimeFormat(locale, { hour: 'numeric', minute: '2-digit', second: '2-digit' }).format(retryAt) })}</div>}
        {recipient === 'main' ? data.mainConversationId ? renderMain ? renderMain(data.mainConversationId, chatActions, Boolean(data.workPause), data.archived ? undefined : { swarmId: data.id, onRecovered: refresh }) :
          <SwarmMainChat key={nodeApi('/agent/conversations/' + data.mainConversationId)} conversationId={data.mainConversationId} projectId={data.target?.projectId} identityKind={identityKind} workPaused={Boolean(data.workPause)} onSent={refresh} /> :
          <p role="alert" className="swarm-note">{t('swarm.relations.mainUnavailable')}</p> :
          currentMember?.registered ? <SwarmMemberChat key={panelKey + ':' + currentMember.id} data={data} member={currentMember} onMain={() => openChat('main')} onGroup={() => openChat('group')} onSession={openTerm} onChanged={refresh} actionsContainer={chatActions} /> :
          <SwarmChat members={members} currentMembers={[...currentMembers, ...registeredUnassigned]} key={panelKey + ':' + recipient} data={data} recipient={recipient} legacySharedDelivery={!embedded} selected={selected} onSelect={openChat} onWork={openWork} onSession={openTerm} onSent={refresh} />}
      </section>
      {!phone && workspaceVisible && <SwarmWorkspaceDivider key={panelKey} width={workspaceSize.width || 0} min={workspaceSize.min} max={workspaceSize.max} onResize={workspaceSize.resize} />}
      {!phone && workspaceVisible && <aside className="swarm-collaboration-pane" aria-label={t('swarm.workspace.open')}>{panel ? management : workspace}</aside>}
    </div>
    {phone && workspaceVisible && <MobileSubPage keepBottomNav onBack={() => showWorkspace(false)}>{workspace}</MobileSubPage>}
    {phone && teamOpen && !panel && <MobileSubPage onBack={() => setTeamOpen(false)}>
      <header className="swarm-workspace-head"><BackButton onClick={() => setTeamOpen(false)} /><div className="swarm-head-title"><strong>{t('swarm.conversation.list')}</strong></div><div className="swarm-head-actions">{teamButtons}</div></header>
      {directory}
    </MobileSubPage>}
    {phone && panel && (panel === 'member' ? management : <MobileSubPage onBack={closePanel}>{management}</MobileSubPage>)}
    {phone && work && !panel && !teamOpen && <MobileSubPage title={work.title} search={false} onBack={taskViewBack}>{view}</MobileSubPage>}
    {phone && pulseOpen && <MobileSubPage title={t('swarm.pulse.title')} search={false} keepBottomNav onBack={() => setPulseOpen(false)}>{pulsePanel}</MobileSubPage>}
  </div></RestrictedMarkdown.Provider>
}

type SendKey = { key: string; payload: string; body?: { text: string; workId?: string; taskRevision?: number | null; recipientMemberId?: string } }
const emptySendKey = (): SendKey => ({ key: crypto.randomUUID(), payload: '' })

function loadThread(storageKey: string, legacyKey: string, recipient: string, members: SwarmTeamMember[]) {
  try {
    const value = JSON.parse(readPersisted(storageKey) || 'null') as { draft?: string; pending?: SendKey } | null
    if (value) return { draft: value.draft || '', pending: value.pending || emptySendKey() }
    const legacy = JSON.parse(readPersisted(legacyKey) || '{}') as { draft?: string; pending?: SendKey; scope?: string; recipient?: string }
    const previous = legacy.scope || legacy.recipient || 'group'
    const destination = previous === 'main' ? 'group' : swarmMember(members, previous)?.id || previous
    return destination === recipient ? { draft: legacy.draft || '', pending: legacy.pending || emptySendKey() } : { draft: '', pending: emptySendKey() }
  } catch { return { draft: '', pending: emptySendKey() } }
}

function redactInternalIds(text: string, token: string) {
  const escaped = token.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  return text
    .replace(/sw-[0-9a-f]{32}/gi, token)
    .replace(/\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi, token)
    .replace(/\b[0-9a-f]{16,}\b/gi, token)
    .replace(/\b[0-9a-f]{8,}(?:\.\.\.|…)/gi, token)
    .replace(new RegExp(escaped + '\\s*[0-9a-f]{6,8}\\b', 'gi'), token)
}

function SwarmChat({ data, members, currentMembers, recipient, selected, legacySharedDelivery, onSelect, onWork, onSession, onSent }: { data: SwarmSnapshot; members: SwarmTeamMember[]; currentMembers: SwarmTeamMember[]; recipient: string; selected: string; legacySharedDelivery: boolean; onSelect: (id: string) => void; onWork: (item: SwarmWork) => void; onSession: (id: string) => void; onSent: () => Promise<void> }) {
  const { t, locale } = useI18n(), { phone } = useLayout(), { message } = App.useApp()
  const sessions = useSessionOverview(!data.archived)
  const latestSessions = useRef(sessions); latestSessions.current = sessions
  const legacyKey = 'roami.swarm.draft:' + nodeApi('/agent/swarms/' + data.id)
  const storageKey = legacyKey + ':thread:' + recipient
  const node = useCurrentNodeId()
  const store = useWorkspaceStateStore()
  const threadScope = useMemo(() => store.node(node).child('page', nodeApi('/agent/swarms/' + data.id)).child('chat', recipient), [store, node, data.id, recipient])
  const [threadState, setThreadState] = useViewState<{ draft: string; pending: SendKey }>('thread', () => loadThread(storageKey, legacyKey, recipient, members), { scope: threadScope, policy: value => value.draft || value.pending.payload ? 'draft' : 'view' })
  const draft = threadState.draft
  const pendingRef = useRef(threadState.pending); pendingRef.current = threadState.pending
  const setPending = (next: SendKey) => setThreadState(current => ({ ...current, pending: next }))
  const editDraft = (text: string) => setThreadState(current => ({ ...current, draft: text }))
  const scope = recipient
  const [opening, setOpening] = useState(false), [sending, setSending] = useState(false)
  const sendingRef = useRef(false)
  const alive = useRef(true), openingRef = useRef(false), latestScope = useRef(scope); latestScope.current = scope
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  useEffect(() => { writePersisted(storageKey, JSON.stringify({ draft, scope, pending: pendingRef.current })) }, [draft, scope, sending, storageKey])
  const chooseRecipient = (id: string) => onSelect(swarmMember(members, id)?.id || id)

  const [olderPosts, setOlderPosts] = useViewState<SwarmPost[]>('earlier', [], { scope: threadScope, policy: 'cache' })
  const [localPosts, setLocalPosts] = useState<Array<{ key: string; afterPostId: number; post: SwarmPost }>>([])
  const [hasEarlier, setHasEarlier] = useState(data.posts.length >= 100)
  const [earlierBusy, setEarlierBusy] = useState(false), [earlierFailed, setEarlierFailed] = useState(false)
  const previousPosts = useRef(data.posts), earlierExhausted = useRef(false)
  // A live snapshot only carries the latest 100 posts. Keep the posts that slide out so paging has no gap.
  useEffect(() => {
    if (!earlierExhausted.current && data.posts.length >= 100) setHasEarlier(true)
    const current = data.posts, ids = new Set(current.map(post => post.id))
    const oldest = current.reduce((min, post) => Math.min(min, post.id), Infinity)
    const dropped = previousPosts.current.filter(post => !ids.has(post.id) && post.id < oldest)
    if (dropped.length) setOlderPosts(prior => {
      const known = new Set(prior.map(post => post.id))
      return [...prior, ...dropped.filter(post => !known.has(post.id))].sort((a, b) => a.id - b.id)
    })
    previousPosts.current = current
  }, [data.posts])
  const allPosts = useMemo(() => {
    const merged = new Map<number, SwarmPost>()
    for (const post of [...olderPosts, ...data.posts]) if (post.audience !== 'member') merged.set(post.id, post)
    return [...merged.values()].sort((a, b) => a.id - b.id)
  }, [olderPosts, data.posts])
  const pendingLocalPosts = useMemo(() => {
    const consumed = new Set<number>()
    return localPosts.filter(entry => {
      const match = allPosts.find(post => {
        if (consumed.has(post.id)) return false
        if (entry.post.mainTurn?.id) return post.mainTurn?.id === entry.post.mainTurn.id
        return post.id > entry.afterPostId &&
          (post.author === 'human' || post.authorKind === 'human') &&
          post.text === entry.post.text
      })
      if (match) { consumed.add(match.id); return false }
      return true
    })
  }, [localPosts, allPosts])
  useEffect(() => {
    if (pendingLocalPosts.length !== localPosts.length) setLocalPosts(pendingLocalPosts)
  }, [pendingLocalPosts, localPosts.length])
  const latestTime = useMemo(() => allPosts.reduce((max, post) => Math.max(max, post.createdMs), 0), [allPosts])
  const messages = useMemo(() => {
    const posts = [...allPosts.map(post => ({ key: 'post:' + post.id, post })), ...pendingLocalPosts.map(entry => ({ key: 'local:' + entry.key, post: entry.post }))].map(({ key, post }) => {
      const work = post.taskId ? data.work.find(item => item.task_id === post.taskId) : undefined
      return {
        id: key, taskId: post.taskId, author: post.author, authorKind: post.authorKind,
        text: post.text, time: post.createdMs, pending: post.deliveryState === 'pending',
        mainTurn: post.mainTurn?.conversationId === data.mainConversationId ? post.mainTurn : undefined, work,
        kind: post.kind, replyTo: post.replyTo, recipientMemberId: post.recipientMemberId,
        sourceRevision: post.sourceRevision, sourceRunId: post.sourceRunId, result: false, mainOnly: false,
      }
    })
    // The CLI streams a member's final report after its task finishes; the web group does the same.
    const reports = data.work.filter(work => work.attempt?.summary).map(work => ({
      id: 'result:' + work.id + ':' + work.attempt!.runId, taskId: work.task_id, author: work.member_name, authorKind: 'member' as const,
      text: work.attempt!.summary!, time: work.attempt?.finishedMs || latestTime + 1, pending: false, mainTurn: undefined, work,
      kind: undefined, replyTo: undefined, recipientMemberId: undefined, sourceRevision: work.revision, sourceRunId: work.attempt!.runId, result: true, mainOnly: false,
    }))
    // Private Main replies stay out of the shared group; group posts are the routed record.
    const main = data.mainMessages.filter(item => item.text).map(item => ({
      id: item.id, taskId: undefined as string | null | undefined, author: 'Roami Main', authorKind: 'main' as const,
      text: item.text, time: item.createdMs, pending: false, mainTurn: undefined, work: undefined as SwarmWork | undefined,
      kind: undefined, replyTo: undefined, recipientMemberId: undefined, sourceRevision: undefined, sourceRunId: undefined, result: false, mainOnly: true,
    }))
    return [...posts, ...reports, ...main].sort((a, b) => a.time - b.time)
  }, [allPosts, pendingLocalPosts, data.work, data.mainConversationId, data.mainMessages, latestTime])
  const postsById = useMemo(() => new Map(allPosts.map(post => [post.id, post])), [allPosts])
  const currentMember = swarmMember(members, scope)
  const currentWork = currentMember?.work?.task_id ? currentMember.work : undefined
  const latestMember = useRef(currentMember); latestMember.current = currentMember
  const latestProject = useRef(data.target?.projectId); latestProject.current = data.target?.projectId
  const latestMain = useRef(data.mainConversationId); latestMain.current = data.mainConversationId
  const missingRecipient = scope !== 'group' && scope !== 'main' && !currentMember
  const unavailableRecipient = missingRecipient || Boolean(currentMember?.registered?.workId && !currentMember.work)
  const unavailableSession = Boolean(currentMember?.registered?.instance && ['closed', 'closing', 'unknown'].includes(currentMember.registered.instance.state))
  const latestWork = useRef(currentWork); latestWork.current = currentWork
  const thread = currentMember?.id || scope
  const visibleMessages = messages.filter(item => thread === 'group' ? !item.mainOnly : thread === 'main' ? !item.taskId : Boolean(currentWork && item.taskId === currentWork.task_id))
  const savedPosition = useMemo(() => threadScope.get<{ top: number; follow: boolean }>('scroll'), [threadScope])
  const chatLog = useRef<HTMLDivElement>(null), chatSection = useRef<HTMLElement>(null)
  const followLatest = useRef(savedPosition?.follow ?? true), restoredPosition = useRef(false), pendingScroll = useRef<number | null>(null)
  const lastMessage = visibleMessages[visibleMessages.length - 1]
  const latestMessage = lastMessage ? lastMessage.id + ':' + (lastMessage.mainTurn?.state || '') : ''
  useLayoutEffect(() => {
    const pane = chatLog.current
    if (!pane) return
    if (!restoredPosition.current && savedPosition && !savedPosition.follow) pane.scrollTop = savedPosition.top
    else if (followLatest.current) pane.scrollTop = pane.scrollHeight
    restoredPosition.current = true
  }, [latestMessage, savedPosition])
  useLayoutEffect(() => {
    const pane = chatLog.current
    return () => { if (pane) threadScope.set('scroll', { top: pane.scrollTop, follow: followLatest.current }, 'view') }
  }, [threadScope])
  useLayoutEffect(() => {
    if (pendingScroll.current == null || !chatLog.current) return
    chatLog.current.scrollTop = chatLog.current.scrollHeight - pendingScroll.current
    pendingScroll.current = null
  }, [olderPosts])
  const loadEarlier = async () => {
    if (earlierBusy || !allPosts.length) return
    const offset = chatLog.current ? chatLog.current.scrollHeight - chatLog.current.scrollTop : 0
    setEarlierBusy(true); setEarlierFailed(false)
    try {
      const response = await api('GET', `/agent/swarms/${encodeURIComponent(data.id)}/posts?before=${allPosts[0].id}&limit=50`)
      const page = (response.data || {}) as SwarmPostPage
      setOlderPosts(current => [...(page.posts || []), ...current])
      setHasEarlier(Boolean(page.hasMore)); earlierExhausted.current = !page.hasMore
      pendingScroll.current = offset
    } catch { setEarlierFailed(true) }
    finally { setEarlierBusy(false) }
  }
  const memberFor = (id?: string | null) => id ? swarmMember(members, id) : undefined
  const recipientName = (id?: string | null) => memberFor(id)?.name || t('swarm.conversation.members')
  const identity = (item: (typeof messages)[number]) => {
    if (item.authorKind === 'human' || item.author === 'human') return { name: t('swarm.chat.you'), kind: 'human', role: '' }
    if (item.authorKind === 'main' || item.author === 'main') return { name: t('swarm.chat.mainAuthor'), kind: 'main', role: t('swarm.conversation.mainRole') }
    const member = members.find(entry => entry.name === item.author || entry.registered?.name === item.author)
    return { name: member?.name || item.author, kind: 'member', role: member?.executor || '' }
  }
  const kindLabel = (item: (typeof messages)[number]) => item.result ? t('swarm.chat.sourceRun') : item.kind && item.kind !== 'progress' ? t(`swarm.chat.kind.${item.kind}`) : null
  const redact = (text: string) => redactInternalIds(text, t('swarm.chat.internalId'))
  const quote = (replyTo?: number | null) => {
    const original = replyTo != null ? postsById.get(replyTo) : undefined
    if (!original) return t('swarm.chat.replyUnavailable')
    return redact(original.text).slice(0, 160)
  }
  const enterConversation = async () => {
    if (!currentWork?.task_id || openingRef.current) return
    openingRef.current = true; setOpening(true)
    const taskId = currentWork.task_id, requestedScope = scope, requestedRevision = currentWork.revision, requestedRun = currentWork.attempt?.runId, requestedMember = currentMember!.id, requestedInstance = currentMember?.registered?.instance ? { ...currentMember.registered.instance } : undefined, requestedExecutor = currentMember?.executor, requestedNode = nodeApi('/agent/swarms/' + data.id), requestedProject = data.target?.projectId, requestedMain = data.mainConversationId
    const fallback = () => {
      if (!alive.current || latestScope.current !== requestedScope || nodeApi('/agent/swarms/' + data.id) !== requestedNode || latestMember.current?.id !== requestedMember) return
      if (latestWork.current?.task_id) openAgentPage('tasks', latestWork.current.task_id)
    }
    try {
      const response = await api('GET', '/agent/tasks/' + encodeURIComponent(taskId))
      const detail: TaskDetail = response.data
      if (!alive.current || latestScope.current !== requestedScope || nodeApi('/agent/swarms/' + data.id) !== requestedNode) return
      const observed = latestWork.current
      if (!observed || latestMember.current?.id !== requestedMember || latestMember.current?.executor !== requestedExecutor) return
      const instance = latestMember.current.registered?.instance
      if (instance?.id !== requestedInstance?.id || instance?.conversationId !== requestedInstance?.conversationId || instance?.branchId !== requestedInstance?.branchId || instance?.nativeSessionId !== requestedInstance?.nativeSessionId || instance && instance.state !== 'assigned') { fallback(); return }
      if (observed.task_id !== taskId || observed.revision !== requestedRevision || observed.attempt?.runId !== requestedRun) { if (observed.task_id) openAgentPage('tasks', observed.task_id); return }
      if (latestProject.current !== requestedProject || latestMain.current !== requestedMain) { fallback(); return }
      const attempt = detail.attempts[0]
      const sessions = latestSessions.current.failed ? [] : latestSessions.current.value.filter(session => session.name === attempt?.sessionId)
      const session = sessions.length === 1 && !sessions[0].dormant && sessions[0].agent === requestedExecutor ? sessions[0] : undefined
      // Legacy session targets can omit projectId; use the host's persistent home identity.
      const projectMatches = !requestedProject || (detail.task.projectId === requestedProject || detail.task.projectId == null && !detail.task.nativeSession && detail.task.origin_conversation_id === requestedMain && session?.projectKey === requestedProject) && (!session?.projectKey || session.projectKey === requestedProject)
      if (detail.task.id !== taskId || detail.task.revision !== currentWork.revision || !attempt || attempt.revision !== detail.task.revision || attempt.id !== currentWork.attempt?.runId || ['closing', 'closed', 'unknown'].includes(detail.sessionClosure?.state || '') || taskExecutor(detail.task) !== currentMember?.executor || !projectMatches) { fallback(); return }
      if (detail.task.nativeSession) {
        if (instance && (instance.conversationId !== detail.task.nativeSession.conversationId || instance.nativeSessionId !== detail.task.nativeSession.id)) { fallback(); return }
        openAgentPage('session', detail.task.nativeSession.id)
      }
      else if (session) onSession(session.name)
      else fallback()
    } catch { if (alive.current && latestScope.current === requestedScope) fallback() }
    finally { openingRef.current = false; if (alive.current) setOpening(false) }
  }
  const matchMention = (input: string, pool: SwarmTeamMember[]) => {
    const trimmed = input.trimStart()
    if (!trimmed.startsWith('@')) return null
    const rest = trimmed.slice(1)
    const token = /^([^\s]+)(?:\s+|$)/.exec(rest)?.[1]
    if (token && ['leader', 'main'].includes(token.toLowerCase())) {
      return { addressedMain: true, matches: [] as SwarmTeamMember[] }
    }
    const candidates = new Map<string, SwarmTeamMember[]>()
    for (const entry of pool) {
      for (const alias of [entry.name, entry.registered?.name]) {
        if (!alias) continue
        const list = candidates.get(alias) || []
        if (!list.includes(entry)) list.push(entry)
        candidates.set(alias, list)
      }
    }
    const ordered = [...candidates.entries()].sort((a, b) => b[0].length - a[0].length)
    for (const [alias, matched] of ordered) {
      if (rest.startsWith(alias) && (rest.length === alias.length || /\s/.test(rest[alias.length]))) {
        return { addressedMain: false, matches: matched }
      }
    }
    if (token) return { addressedMain: false, matches: [] as SwarmTeamMember[] }
    return null
  }
  const legacyDirect = !legacySharedDelivery && scope !== 'group' && scope !== 'main'
  const send = async () => {
    if (!draft.trim() || sendingRef.current || legacyDirect || data.archived || Boolean(data.workPause)) return
    const target = thread === 'group' ? 'main' : thread
    const primaryPool = scope === 'group' ? currentMembers : members
    const parsed = matchMention(draft, primaryPool)
    const addressedMain = Boolean(parsed?.addressedMain)
    const matches = parsed?.matches || []
    if (parsed && !addressedMain && matches.length !== 1) { message.error(t('swarm.member.recipientUnavailable')); return }
    const destination = scope === 'group' ? addressedMain || !parsed ? target : matches[0].id : scope
    const member = swarmMember(members, destination)
    const work = member?.work
    if (scope !== 'group' && parsed && (addressedMain || matches[0]?.id !== currentMember?.id)) { message.error(t('swarm.conversation.recipientConflict')); return }
    const canStartUnassigned = Boolean(scope === 'group' && member?.registered && member.state !== 'retired' && !member.registered.retiredAtMs && (!member.registered.workId || (member.work && !member.work.task_id && !member.work.dependencies.length)))
    const closedInstance = Boolean(member?.registered?.instance && ['closed', 'closing', 'unknown'].includes(member.registered.instance.state))
    if (destination !== 'main' && (closedInstance || (!canStartUnassigned && (!work?.task_id || !work.revision)))) { message.error(t('swarm.member.recipientUnavailable')); return }
    let body: { text: string; workId?: string; taskRevision?: number | null; recipientMemberId?: string } = {
      text: draft.trim(),
      ...(work?.task_id ? { workId: work.id, taskRevision: work.revision } : {}),
      ...(destination !== 'main' && member?.registered ? { recipientMemberId: member.id } : {}),
    }
    const payload = JSON.stringify({ text: body.text, workId: body.workId, recipientMemberId: body.recipientMemberId })
    let sendKey = pendingRef.current
    if (sendKey.payload && payload !== sendKey.payload) sendKey = emptySendKey()
    if (sendKey.payload === payload && sendKey.body) body = sendKey.body
    else sendKey = { ...sendKey, body }
    sendKey = { ...sendKey, payload }
    const submitted = draft
    pendingRef.current = sendKey
    setPending(sendKey); sendingRef.current = true; setSending(true)
    const requestedNode = nodeApi('/agent/swarms/' + data.id)
    const afterPostId = allPosts.reduce((max, post) => Math.max(max, post.id), 0)
    try {
      const response = await api('POST', `/agent/swarms/${encodeURIComponent(data.id)}/messages`, { ...body, commandKey: sendKey.key })
      if (nodeApi('/agent/swarms/' + data.id) !== requestedNode) return
      const next = emptySendKey()
      setThreadState(current => {
        if (current.pending.key !== sendKey.key) return current
        const draft = current.draft === submitted ? '' : current.draft
        writePersisted(storageKey, JSON.stringify({ draft, scope, pending: next }))
        return { draft, pending: next }
      })
      if (alive.current) {
        const result = (response?.data || {}) as { kind?: string; turnId?: string; taskId?: string; operationId?: string }
        const persistedPost = result.kind === 'message' || result.kind === 'assigned' || (!result.kind && Boolean(result.operationId || result.taskId))
        if (persistedPost) {
          const createdMs = Math.max(Date.now(), latestTime)
          setLocalPosts(current => current.some(entry => entry.key === sendKey.key) ? current : [...current, {
            key: sendKey.key,
            afterPostId,
            post: {
              id: -(createdMs * 100 + current.length + 1),
              author: 'human',
              authorKind: 'human',
              text: body.text,
              taskId: result.taskId || work?.task_id || null,
              createdMs,
              deliveryState: 'accepted',
              recipientMemberId: body.recipientMemberId || null,
              ...(result.kind === 'message' && result.turnId && data.mainConversationId ? { mainTurn: { id: result.turnId, conversationId: data.mainConversationId, state: 'queued' } } : {}),
            },
          }])
        }
        followLatest.current = true
        void onSent()
      }
    } catch (cause) {
      if (alive.current && nodeApi('/agent/swarms/' + data.id) === requestedNode) {
        const error = cause as { status?: number; apiError?: { code?: string } }
        if (error.status === 409) setPending(emptySendKey())
        const code = error.apiError?.code
        message.error(t(code === 'SWARM_MEMBER_INTAKE_PAUSED' ? 'swarm.workspace.intakePaused' : (swarmActionErrorKey(code) ?? 'swarm.managed.sendFailed')))
      }
    } finally {
      sendingRef.current = false
      if (alive.current && nodeApi('/agent/swarms/' + data.id) === requestedNode) setSending(false)
    }
  }
  return <section className="swarm-chat" ref={chatSection} aria-label={t('swarm.managed.tab.chat')}>
    {(unavailableRecipient || unavailableSession || currentMember) && <div className="swarm-chat-context">{(unavailableRecipient || unavailableSession || currentMember && !currentWork) && <span>{t(unavailableRecipient ? 'swarm.member.recipientUnavailable' : unavailableSession ? 'swarm.member.sessionUnavailable' : 'swarm.member.unassigned')}</span>}{(unavailableRecipient || unavailableSession || currentMember && !currentWork) && <button type="button" className="tt-act" onClick={() => chooseRecipient('main')}>{t('swarm.relations.adjustMain')}</button>}{currentWork && <div className="swarm-detail-actions"><button type="button" className="tt-act" onClick={() => openAgentPage('tasks', currentWork.task_id!)}>{t('swarm.relations.openWork')}</button><button type="button" className="tt-act" disabled={opening || unavailableSession} onClick={() => void enterConversation()}>{t('swarm.managed.openSession')}</button></div>}</div>}
    <div className="swarm-chat-log" ref={chatLog} onScroll={event => { const pane = event.currentTarget; followLatest.current = pane.scrollHeight - pane.scrollTop - pane.clientHeight < pane.clientHeight * .1 }} role="log" aria-label={t('swarm.managed.messages')}>
    {scope === 'group' && (hasEarlier || olderPosts.length > 0) && <div className="swarm-chat-earlier">
      {hasEarlier ? <button type="button" className="tt-act" disabled={earlierBusy} onClick={() => void loadEarlier()}>{t('swarm.chat.earlier')}</button> : <span className="swarm-note">{t('swarm.chat.noEarlier')}</span>}
      {earlierFailed && <span role="alert">{t('swarm.chat.earlierFailed')}</span>}
    </div>}
    {!visibleMessages.length && <p className="swarm-note">{t('swarm.managed.chatEmpty')}</p>}
    {visibleMessages.map(item => {
      const author = identity(item), kind = kindLabel(item)
      const activeMember = item.work ? currentMembers.find(member => member.work?.id === item.work?.id) : undefined
      const sourceMeta = [
        item.sourceRevision != null && t('swarm.chat.sourceRevision', { revision: item.sourceRevision }),
        !item.result && item.sourceRunId && t('swarm.chat.sourceRun'),
      ].filter(Boolean)
      const insertMention = (handle: string) => {
        const prefix = draft && !/\s$/.test(draft) ? draft + ' ' : draft
        editDraft(prefix + '@' + handle + ' ')
        chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')?.focus()
      }
      return <article className="swarm-chat-message" key={item.id} data-selected={item.work?.id === selected} data-author-kind={author.kind} data-kind={item.kind}>
        <header>
          <span className="swarm-chat-identity">
            <span className="swarm-chat-avatar" data-kind={author.kind} aria-hidden="true">{Array.from(author.name.trim())[0] || ''}</span>
            {author.kind === 'human'
              ? <strong className="swarm-chat-author-label">{author.name}</strong>
              : <button type="button" className="swarm-chat-author" onClick={() => item.work ? chooseRecipient(swarmMember(members, item.work.id)?.id || item.work.id) : chooseRecipient('main')}>{author.name}</button>}
            {author.role && <small>{author.role}</small>}
            {kind && <span className="swarm-chat-kind" data-kind={item.result ? 'report' : item.kind}>{kind}</span>}
          </span>
          {item.time > 0 && <time>{new Intl.DateTimeFormat(locale, { hour: 'numeric', minute: '2-digit' }).format(item.time)}</time>}
        </header>
        <div className="swarm-chat-body">
          {(item.recipientMemberId || sourceMeta.length > 0) && <div className="swarm-chat-meta-row">
            {item.recipientMemberId && <span className="swarm-chat-meta">{t('swarm.chat.toMember', { name: recipientName(item.recipientMemberId) })}</span>}
            {sourceMeta.length > 0 && <span className="swarm-chat-meta">{sourceMeta.join(' · ')}</span>}
          </div>}
          {item.replyTo != null && <blockquote className="swarm-chat-quote">{quote(item.replyTo)}</blockquote>}
          {item.pending && <span className="swarm-note">{t('swarm.managed.deliveryPending')}</span>}
          {item.result && item.text === 'SESSION_TARGET_NOT_FOUND' && <p role="status">{t('swarm.chat.sessionMissing')}</p>}
          {item.result ? <details className="swarm-chat-report"><summary>{t('swarm.managed.report')}</summary><Markdown>{redact(item.text)}</Markdown></details> : <Markdown>{redact(item.text)}</Markdown>}
          {scope === 'group' && item.mainTurn?.state === 'failed' && <SwarmSessionRecovery inline status="swarm.chat.mainReplyFailed"
            swarmId={data.archived ? undefined : data.id} refresh={data.archived ? undefined : onSent}>
            <button type="button" className="tt-act" onClick={() => chooseRecipient('main')}>{t('swarm.chat.viewMain')}</button>
          </SwarmSessionRecovery>}
          {scope === 'group' && item.work && <div className="swarm-chat-task-actions">
            <button type="button" className="swarm-chat-action" onClick={() => onWork(item.work!)}>{t('swarm.managed.openTask')}</button>
            {activeMember && <button type="button" className="swarm-chat-action" onClick={() => chooseRecipient(item.work!.id)}>{t('swarm.managed.replyMember')}</button>}
            {activeMember && !data.archived && <button type="button" className="swarm-chat-action" onClick={() => insertMention(activeMember.name)}>{t('swarm.chat.mentionMember')}</button>}
          </div>}
        </div>
      </article>
    })}
  </div>{scope === 'group' && !data.archived && !data.workPause && (() => {
    const mainReplying = ['queued', 'running'].includes(data.mainState || '') || visibleMessages.some(item => item.mainTurn && ['queued', 'running'].includes(item.mainTurn.state))
    const working = currentMembers.filter(member => ['running', 'preparing'].includes(member.state)).map(member => member.name)
    if (!mainReplying && !working.length) return null
    const statusParts = [
      mainReplying && t('swarm.chat.mainReplying'),
      working.length > 0 && t('swarm.chat.membersWorking', { names: new Intl.ListFormat(locale, { style: 'short', type: 'conjunction' }).format(working.slice(0, 3)) }),
    ].filter(Boolean)
    return <div className="swarm-chat-live" role="status"><span className="swarm-chat-live-dot" aria-hidden="true" /><span>{statusParts.join(' · ')}</span></div>
  })()}{scope === 'group' && data.workPause && <p className="swarm-work-status">{t('swarm.work.groupPaused')}</p>}{legacyDirect && <p role="status" className="swarm-work-status">{t('swarm.workspace.privateUnavailable')}</p>}<ConversationComposer className="swarm-chat-composer" value={draft} onChange={editDraft} label={t('swarm.managed.messages')} placeholder={scope === 'group' ? t('swarm.conversation.groupPlaceholder') : t('chat.sendTo', { name: currentMember?.name || '' })} disabled={data.archived || Boolean(data.workPause)} maxLength={8000}
    send={{ label: t('common.send'), pending: sending, disabled: legacyDirect || Boolean(data.workPause) || unavailableRecipient || unavailableSession || Boolean(currentMember && !currentWork), onClick: () => void send() }}
    suggestions={scope === 'group' && (() => {
      const match = /(?:^|\s)@([^\s@]*)$/.exec(draft)
      if (!match) return false
      const query = match[1].toLowerCase()
      const options = [{ name: 'leader', id: 'main', aliases: ['leader', 'main'] }, ...currentMembers.map(member => ({ name: member.name, id: member.id, aliases: [member.name, member.registered?.name || ''] }))]
        .filter(member => !query || member.aliases.some(alias => alias.toLowerCase().includes(query)))
      const tokenStart = draft.length - match[1].length - 1
      return options.length > 0 && <div className="swarm-chat-mentions">{options.map(member => <button type="button" key={member.id} className="tt-act" onClick={() => { editDraft(draft.slice(0, tokenStart) + '@' + member.name + ' '); chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')?.focus() }}>{'@' + member.name}</button>)}</div>
    })()} />
  </section>
}
