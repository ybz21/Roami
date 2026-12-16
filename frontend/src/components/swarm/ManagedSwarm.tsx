import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { App, Spin, Switch } from 'antd'
import { api } from '../../api'
import { useLayout } from '../../layout'
import { useI18n } from '../../i18n'
import { useViewState, useWorkspaceStateStore } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'
import { AgentLogo, CloseIcon, FileTextIcon, GearIcon, HashIcon, MoreIcon, PanelRightIcon, UserIcon } from '../../icons'
import { agentName, isAgentKind } from '../../agent-kind'
import BackButton from '../BackButton'
import MobileSubPage from '../MobileSubPage'
import Markdown from '../markdown/Markdown'
import { RestrictedMarkdown } from '../markdown/markdown-resource-policy'
import { currentNodeId, nodeApi, useCurrentNodeId } from '../cluster/node-url'
import { openAgentPage } from '../agent/workspace/agent-page-route'
import { artifactPreviewHref } from '../agent/tasks/artifact-preview-route'
import { useSwarmSnapshot } from './useSwarmSnapshot'
import { swarmActionErrorKey } from './swarm-action-error'
import SwarmWorkspaceDivider, { useSwarmWorkspaceWidth } from './SwarmWorkspaceDivider'
import SwarmConversations from './SwarmConversations'
import SwarmGroupChat from './SwarmGroupChat'
import SwarmMainChat from './SwarmMainChat'
import SwarmMemberChat from './SwarmMemberChat'
import SwarmScheduleSection from './SwarmScheduleSection'
import SwarmStudio from './SwarmStudio'
import SwarmActivityFeed from './SwarmActivityFeed'
import { useSwarmConversationSelection } from './swarm-conversation-selection'
import { matchesSwarmTaskFilter, swarmTaskFilters, type SwarmTaskFilter } from './swarm-task-filter'
import SwarmMark from './SwarmMark'
import SwarmTeamSettings, { SwarmAddMember } from './SwarmTeamSettings'
import { deriveMemberChatState, retiredSwarmMembers, swarmMember, swarmRoleMembers, type SwarmRoleBinding, type SwarmTeamMember } from './swarm-members'
import { cleanMemberName, collectSwarmDeliverables, mainChatState, shortModelName } from './swarm-chat-model'
import TeamMemory from './TeamMemory'
import ExternalAcceptance from './ExternalAcceptance'
import { matchesSwarmProject, swarmStateToken, type SwarmWork } from './swarm-protocol'
import './swarm.css'

function State({ state }: { state: string }) {
  const { t } = useI18n()
  return <span className="swarm-state" style={{ color: `var(${swarmStateToken(state)})` }}>{t(`swarm.managed.state.${state}`)}</span>
}

export default function ManagedSwarm({
  id,
  onBack,
  openTerm,
  embedded = false,
  projectId,
  identityKind,
  renderMain,
  mainRequest,
  onRecipientChange,
  roles,
}: {
  id: string
  onBack: () => void
  openTerm: (id: string) => void
  embedded?: boolean
  projectId?: string
  legacyPath?: string
  identityKind?: string
  onManage?: () => void
  renderMain?: (id: string, actions?: HTMLElement | null, workPaused?: boolean, recovery?: { swarmId: string; onRecovered: () => Promise<void> }) => ReactNode
  mainRequest?: string
  onRecipientChange?: (recipient: string) => void
  roles?: SwarmRoleBinding[]
}) {
  const { data, error, missing, refresh, pulse, pulseFailed, refreshPulse } = useSwarmSnapshot(id, true)
  const { t, locale } = useI18n()
  const { phone } = useLayout()
  const { message, modal } = App.useApp()

  const [panel, setPanel] = useState<'settings' | 'add' | 'memory' | 'member' | ''>('')
  const [resumeBlocked, setResumeBlocked] = useState(false)
  const [chatActions, setChatActions] = useState<HTMLDivElement | null>(null)
  const panelKey = 'roami.swarm.panel.v3:' + nodeApi('/agent/swarms/' + id)
  const store = useWorkspaceStateStore()
  const node = useCurrentNodeId()
  const panelScope = useMemo(() => store.node(node).child('page', panelKey), [store, node, panelKey])
  const [recipient, setRecipient] = useSwarmConversationSelection(panelKey + ':conversation', mainRequest)
  const [selected, setSelected] = useState(recipient)
  const [detail, setDetail] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  // Right drawer has 4 focused full-height tabs: 'studio' (3D Live Studio), 'feed' (Collaboration Feed), 'board' (Tasks & Outputs), and 'schedule' (Scheduled Cadence).
  const [tab, setTab] = useViewState<'studio' | 'feed' | 'board' | 'schedule'>('tab', () => {
    const saved = readPersisted(panelKey)
    if (saved === 'studio' || saved === 'feed' || saved === 'board' || saved === 'schedule') return saved
    return 'studio'
  }, { scope: panelScope })

  // Desktop opens the live 3D studio drawer by default (collapsible to 0px); phone stays collapsed until tapped.
  const drawerKey = panelKey + ':drawer.v2:' + (phone ? 'phone' : 'desktop')
  const [drawerOpen, setDrawerOpen] = useViewState(
    drawerKey,
    () => (phone ? readPersisted(drawerKey) === 'on' : readPersisted(drawerKey) !== 'off'),
    { scope: panelScope },
  )
  const taskList = useRef<HTMLUListElement>(null), taskScroll = useRef(0)
  const showWorkspace = (open: boolean) => {
    if (taskList.current) taskScroll.current = taskList.current.scrollTop
    setDrawerOpen(open)
    writePersisted(drawerKey, open ? 'on' : 'off')
  }

  const [memberDetail, setMemberDetail] = useState<string | null>(null)
  const projectMatches = !projectId || (data && matchesSwarmProject(data, projectId))
  const roster = useMemo(
    () => data && projectMatches ? swarmRoleMembers(data, roles, projectId) : null,
    [data?.members, data?.work, data?.memberProtocol, data?.currentMemberIds, data?.id, data?.target.projectId, projectMatches, roles, projectId],
  )
  const registryUnavailable = !projectMatches || (roster?.configured && data?.memberProtocol !== 1)
  const members = roster?.members || []
  const currentMembers = roster?.current || []
  const registeredUnassigned = roster?.historical.filter(member => member.registered && !member.registered.workId && !member.roundCount) || []
  const activeMembers = useMemo(() => [...currentMembers, ...registeredUnassigned], [currentMembers, registeredUnassigned])
  const retiredMembers = useMemo(() => data && projectMatches ? retiredSwarmMembers(data) : [], [data?.retiredMembers, projectMatches])
  const [includeHistory, setIncludeHistory] = useState(false)

  const filterKey = panelKey + ':tasks'
  const [taskFilter, setTaskFilter] = useViewState('tasks', () => {
    const saved = readPersisted(filterKey)
    return swarmTaskFilters.includes(saved as SwarmTaskFilter) ? saved as SwarmTaskFilter : 'active'
  }, { scope: panelScope })
  const filterTasks = (value: SwarmTaskFilter) => { setTaskFilter(value); writePersisted(filterKey, value); taskScroll.current = 0 }

  const boardWork = roster?.unavailable
    ? []
    : data?.work.filter(work => !roster?.configured || includeHistory || currentMembers.some(member => member.work?.id === work.id)) || []
  const filteredWork = boardWork.filter(work => matchesSwarmTaskFilter(work, taskFilter))
  const pinnedDeliverables = useMemo(() => collectSwarmDeliverables(boardWork), [boardWork])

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
  }, [mainRequest, recipient])

  const switchTab = (next: 'studio' | 'feed' | 'board' | 'schedule') => {
    if (taskList.current) taskScroll.current = taskList.current.scrollTop
    setTab(next)
    writePersisted(panelKey, next)
  }

  useLayoutEffect(() => { if (taskList.current) taskList.current.scrollTop = taskScroll.current }, [tab, detail, drawerOpen])

  const workspaceVisible = phone ? drawerOpen && !teamOpen && !detail && !panel : drawerOpen || Boolean(panel)
  const workspaceHost = useRef<HTMLDivElement>(null)
  const workspaceSize = useSwarmWorkspaceWidth(workspaceHost, panelKey, Boolean(data) && !phone && workspaceVisible)
  const retryAt = !data?.paused && !data?.archived ? data?.mainModelWait?.retryAtMs : undefined

  const control = async (action: string) => {
    if (!data || busy) return
    if (!controlKey.current || controlKey.current.action !== action || controlKey.current.revision !== data.revision) {
      controlKey.current = { action, revision: data.revision, key: crypto.randomUUID() }
    }
    setBusy(true)
    try {
      await api('POST', `/agent/swarms/${encodeURIComponent(id)}/control`, {
        action,
        expectedRevision: data.revision,
        commandKey: controlKey.current.key,
      })
      controlKey.current = null
      if (currentNodeId() === node) { setResumeBlocked(false); await refresh() }
    } catch (cause) {
      if (currentNodeId() !== node) return
      const err = cause as { status?: number; apiError?: { code?: string } }
      if (err.status === 409) controlKey.current = null
      if (action === 'resume_work' && err.apiError?.code === 'SWARM_MEMBER_INTAKE_PAUSED') setResumeBlocked(true)
      else message.error(t(swarmActionErrorKey(err.apiError?.code) ?? (action === 'resume_work' ? 'swarm.work.resumeFailed' : action === 'pause_work' ? 'swarm.work.pauseFailed' : 'swarm.managed.actionFailed')))
      await refresh()
    } finally { setBusy(false) }
  }

  const memberCommand = useRef<{ action: string; id: string; revision: number; key: string; removeFromDelegation?: boolean }>()
  const memberLifecycle = async (action: 'retire' | 'restore' | 'pause_intake' | 'resume_intake', memberId: string, options?: { removeFromDelegation?: boolean }) => {
    if (!data || busy) return
    setBusy(true)
    const prune = Boolean(options?.removeFromDelegation)
    if (
      !memberCommand.current
      || memberCommand.current.action !== action
      || memberCommand.current.id !== memberId
      || memberCommand.current.revision !== data.revision
      || Boolean(memberCommand.current.removeFromDelegation) !== prune
    ) {
      memberCommand.current = { action, id: memberId, revision: data.revision, key: crypto.randomUUID(), removeFromDelegation: prune }
    }
    try {
      await api('POST', `/agent/swarms/${encodeURIComponent(id)}/members/lifecycle`, {
        action,
        memberIds: [memberId],
        expectedRevision: data.revision,
        commandKey: memberCommand.current.key,
        ...(prune ? { removeFromDelegation: true } : {}),
      })
      memberCommand.current = undefined
      if (currentNodeId() === node) await refresh()
    } catch (cause) {
      if (currentNodeId() !== node) return
      const err = cause as { status?: number; apiError?: { code?: string } }
      if (err.status === 409) memberCommand.current = undefined
      const code = err.apiError?.code
      message.error(t(swarmActionErrorKey(code) ?? (action === 'restore' ? 'swarm.member.restoreFailed' : 'swarm.workspace.memberActionFailed')))
      await refresh()
    } finally { setBusy(false) }
  }

  if (!data) {
    return <div className="swarm-loading">{missing
      ? <><p role="alert">{t('swarm.managed.relinkTeam')}</p><button type="button" className="tt-act" onClick={onBack}>{t('swarm.managed.selectTeam')}</button></>
      : error
        ? <><p role="alert">{t('swarm.managed.unavailable')}</p><button type="button" className="tt-act" onClick={() => void refresh()}>{t('agent.retry')}</button></>
        : <Spin />}</div>
  }
  if (projectId && registryUnavailable) return <p role="alert" className="swarm-stream-error">{t('swarm.member.registryUnavailable')}</p>

  const directoryMembers = [...members, ...retiredMembers]
  const inspectedMember = directoryMembers.find(member => member.id === memberDetail)

  const closePanel = () => {
    setPanel('')
    setMemberDetail(null)
    if (memberDetail) requestAnimationFrame(() => {
      const trigger = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-member-settings]'))
        .find(element => element.dataset.memberSettings === memberDetail)
      trigger?.focus({ preventScroll: true })
    })
  }

  const work = roster?.unavailable ? undefined : data.work.find(item => item.id === detail)
  const openWork = (item: SwarmWork) => {
    setPanel('')
    setMemberDetail(null)
    setSelected(swarmMember(members, item.id)?.id || item.id)
    setDetail(item.id)
    switchTab('board')
    showWorkspace(true)
  }

  const openChat = (requested: string) => {
    const targetId = swarmMember(directoryMembers, requested)?.id || requested
    setSelected(targetId)
    setRecipient(targetId)
    setTeamOpen(false)
    onRecipientChange?.(targetId)
  }

  const inspectMember = (memberId: string) => {
    setTeamOpen(false)
    setMemberDetail(memberId)
    setPanel('member')
  }

  const currentMember = swarmMember(directoryMembers, recipient)
  const mainStatus = mainChatState(data.mainState)
  const activeMemberCount = (mainStatus === 'working' ? 1 : 0)
    + activeMembers.filter(member => (member.chatState ?? deriveMemberChatState(member.state, member.registered)) === 'working').length
  const totalMemberCount = activeMembers.length + 1

  const directory = <SwarmConversations
    members={activeMembers}
    retired={retiredMembers}
    selected={recipient}
    mainState={data.mainState}
    archived={data.archived}
    onSelect={openChat}
    onSettings={inspectMember}
    onTask={workId => { const item = data.work.find(entry => entry.id === workId); if (item) openWork(item) }}
    onAddMember={() => { setTeamOpen(false); setPanel('add') }}
  />

  const taskViewBack = () => {
    setDetail(null)
    setTimeout(() => {
      Array.from(taskList.current?.querySelectorAll<HTMLButtonElement>('[data-work-id]') || [])
        .find(button => button.dataset.workId === detail)?.focus({ preventScroll: true })
    })
  }

  const workDetailView = <div className="swarm-work-detail">
    {work && <>
      <State state={work.state} />
      {work.evidence?.verification?.state === 'missing' && <p role="status">{t('swarm.managed.evidenceMissing')}</p>}
      {Boolean(work.evidence?.artifacts.length) && <section>
        <h4>{t('swarm.managed.outputs')}</h4>
        <ul className="swarm-deliverable-list">
          {work.evidence!.artifacts.map(item => <li key={item.id}>
            <a className="swarm-deliverable-link" href={artifactPreviewHref(item.id)} target={phone ? undefined : '_blank'} rel="noopener noreferrer">
              <FileTextIcon size={14} />
              <span>{item.name}</span>
            </a>
          </li>)}
        </ul>
      </section>}
      {work.attempt?.summary && <details><summary>{t('swarm.managed.report')}</summary><Markdown>{work.attempt.summary}</Markdown></details>}
      {work.state === 'waiting_user' && work.deliverables?.some(item => item.kind === 'external_action') && <ExternalAcceptance key={work.id + ':' + work.revision} work={work} onAccepted={refresh} />}
      <details className="swarm-description">
        <summary>{t('swarm.managed.instructions')}</summary>
        <Markdown>{work.goal}</Markdown>
        <h4>{t('swarm.managed.acceptance')}</h4>
        <Markdown>{work.acceptance}</Markdown>
      </details>
      {work.dispatch_error && <p role="alert">{t(work.dispatch_error === 'SWARM_DEPENDENCY_NOT_VERIFIED' ? 'swarm.managed.dependencyBlocked' : 'swarm.managed.dispatchFailed')}</p>}
      {work.dependencies.length > 0 && <section>
        <h4>{t('swarm.managed.dependencies')}</h4>
        {work.dependencies.map(dep => <p key={dep.upstreamId}>{data.work.find(item => item.id === dep.upstreamId)?.title}</p>)}
      </section>}
      <div className="swarm-detail-actions">
        {work.task_id && <button type="button" className="tt-act" onClick={() => openAgentPage('tasks', work.task_id!)}>{t('swarm.managed.openTask')}</button>}
      </div>
    </>}
  </div>

  const scheduleTabContent = <div className="swarm-schedule-pane">
    {pulse?.schedule ? (
      <SwarmScheduleSection
        schedule={pulse.schedule}
        path={'/agent/swarms/' + encodeURIComponent(data.id)}
        disabled={data.archived}
        refresh={refreshPulse}
        draftScope={panelScope}
      />
    ) : (
      <p className="swarm-note" role="status">
        {t(pulseFailed ? 'swarm.schedule.unavailable' : 'swarm.schedule.loading')}
      </p>
    )}
  </div>

  const workspace = <div className="swarm-workbench">
    <header className="swarm-workspace-head swarm-workbench-head">
      {phone ? <BackButton onClick={() => showWorkspace(false)} /> : work && tab === 'board' && <BackButton label={t('swarm.workspace.backToTasks')} onClick={taskViewBack} />}
      <nav className="swarm-tabs" aria-label={t('swarm.managed.workspace')}>
        <button type="button" aria-pressed={tab === 'studio'} onClick={() => switchTab('studio')}>{t('swarm.studio.title')}</button>
        <button type="button" aria-pressed={tab === 'feed'} onClick={() => switchTab('feed')}>{t('swarm.feed.title')}</button>
        <button type="button" aria-pressed={tab === 'board'} onClick={() => switchTab('board')}>{t('swarm.drawer.tasksAndOutputs')}</button>
        <button type="button" aria-pressed={tab === 'schedule'} onClick={() => switchTab('schedule')}>{t('swarm.schedule.title')}</button>
      </nav>
      <div className="swarm-head-actions">
        {!phone && <button type="button" className="tt-act swarm-icon-action" aria-label={t('workspace.collapsePanel')} onClick={() => showWorkspace(false)}><CloseIcon /></button>}
      </div>
    </header>
    {tab === 'studio' ? (
      <SwarmStudio
        data={data}
        members={activeMembers}
        selected={selected}
        onSelect={memberId => { openChat(memberId); if (phone) showWorkspace(false) }}
        onOpenFeed={() => switchTab('feed')}
        active={drawerOpen && !panel}
      />
    ) : tab === 'feed' ? (
      <SwarmActivityFeed
        data={data}
        members={activeMembers}
        onSelect={memberId => { openChat(memberId); if (phone) showWorkspace(false) }}
        onOpenRecipient={targetRecipient => { openChat(targetRecipient); if (phone) showWorkspace(false) }}
      />
    ) : tab === 'schedule' ? scheduleTabContent : <>
      {(!work || phone) && pinnedDeliverables.length > 0 && <section className="swarm-pinned-outputs" aria-label={t('swarm.managed.outputs')}>
        <div className="swarm-section-label">{t('swarm.managed.outputs')}</div>
        <ul className="swarm-deliverable-list">
          {pinnedDeliverables.map(item => <li key={item.id}>
            <a className="swarm-deliverable-link" href={artifactPreviewHref(item.id)} target={phone ? undefined : '_blank'} rel="noopener noreferrer">
              <FileTextIcon size={14} />
              <span className="swarm-deliverable-name">{item.name}</span>
              <small>{cleanMemberName(item.memberName)}</small>
            </a>
          </li>)}
        </ul>
      </section>}
      {(!work || phone) && <div className="swarm-task-filters" role="group" aria-label={t('agent.task.filter.label')}>
        {swarmTaskFilters.map(value => <button type="button" key={value} aria-pressed={taskFilter === value} onClick={() => filterTasks(value)}>{t('agent.task.filter.' + value)}</button>)}
        {Boolean(roster?.historical.length || retiredMembers.length) && <button type="button" aria-pressed={includeHistory} onClick={() => setIncludeHistory(value => !value)}>{t('swarm.member.includeHistory')}</button>}
      </div>}
      {roster?.unavailable ? null : !phone && work ? workDetailView : !filteredWork.length ? (
        <p className="swarm-note" role="status">{t(taskFilter === 'all' && !boardWork.length ? 'swarm.managed.planning' : 'agent.task.filter.empty')}</p>
      ) : (
        <ul ref={taskList} className="swarm-task-list" aria-label={t('swarm.drawer.tasksAndOutputs')}>
          {filteredWork.map(item => <li key={item.id}>
            <button type="button" className="swarm-task-row" data-work-id={item.id} aria-pressed={detail === item.id} onClick={() => openWork(item)}>
              <strong>{item.title}</strong>
              <small>{cleanMemberName(swarmMember(members, item.id)?.name || item.member_name)}</small>
              <State state={item.state} />
            </button>
          </li>)}
        </ul>
      )}
    </>}
  </div>

  const transitionMember = (member: SwarmTeamMember) => {
    const restoring = member.state === 'retired'
    void memberLifecycle(restoring ? 'restore' : 'retire', member.id, restoring ? undefined : { removeFromDelegation: true })
  }
  const canManageMember = (member: SwarmTeamMember) => Boolean(member.registered) && !data.archived && !busy
  const disableRetire = (member: SwarmTeamMember) => member.state !== 'retired' && ['running', 'preparing', 'cancelling', 'queued', 'verifying', 'unknown'].includes(member.state)

  // Single unified auto-wake pause toggle replacing 3 conflicting pause buttons.
  const autoWakePaused = Boolean(data.autoWakePaused ?? (data.paused || Boolean(data.workPause)))
  const toggleAutoWake = (checked: boolean) => {
    if (checked) {
      void control('pause')
    } else {
      void control(data.workPause ? 'resume_work' : 'resume')
    }
  }

  const groupControls = <section className="swarm-team-controls">
    <div className="swarm-autowake-row">
      <div className="swarm-autowake-copy">
        <span className="swarm-autowake-label">{t('swarm.settings.pauseAutoWake')}</span>
        <small>{t('swarm.settings.pauseAutoWakeHint')}</small>
      </div>
      <Switch
        checked={autoWakePaused}
        loading={busy}
        disabled={data.archived || ['stopping', 'blocked'].includes(data.workPause?.state || '')}
        aria-label={t('swarm.settings.pauseAutoWake')}
        onChange={toggleAutoWake}
      />
    </div>
    {resumeBlocked && data.workPause && <div className="swarm-resume-blocked">
      <p role="alert">{t('swarm.workspace.resumeIntakeBlocked')}</p>
      <div className="swarm-detail-actions">
        {members.filter(member => member.registered?.intakePaused === true).map(member =>
          <button type="button" className="tt-act" key={member.id} onClick={() => inspectMember(member.id)}>{cleanMemberName(member.name)}</button>)}
      </div>
    </div>}
    <details className="swarm-more-settings">
      <summary>{t('common.more')}</summary>
      <div className="swarm-more-actions">
        <button type="button" className="tt-act" onClick={() => setPanel('memory')}>{t('swarm.managed.memory')}</button>
        <button
          type="button"
          className="tt-act danger"
          disabled={busy || data.archived}
          onClick={() => modal.confirm({ title: t('swarm.managed.stopTitle'), content: t('swarm.managed.stopHint'), onOk: () => control('stop') })}
        >{t('swarm.managed.stop')}</button>
        <button
          type="button"
          className="tt-act"
          disabled={busy || data.archived}
          onClick={() => modal.confirm({ title: t('swarm.archiveConfirmTitle', { name: data.name }), content: t('swarm.archiveConfirmContent'), onOk: () => control('archive') })}
        >{t('swarm.archive')}</button>
      </div>
    </details>
  </section>

  const memberSettingsDrawer = panel === 'member' && memberDetail && (memberDetail === 'main' || inspectedMember) ? (
    <section className="swarm-management-panel" aria-label={inspectedMember ? cleanMemberName(inspectedMember.name) : t('swarm.conversation.main')}>
      <header className="swarm-workspace-head swarm-member-head">
        {phone && <BackButton onClick={closePanel} />}
        <div className="swarm-head-title swarm-head-identity">
          <span className="tt-agentmark" aria-hidden="true">
            <AgentLogo kind={inspectedMember && isAgentKind(inspectedMember.executor) ? inspectedMember.executor : 'native'} size={16} />
          </span>
          <strong>{inspectedMember ? cleanMemberName(inspectedMember.name) : t('swarm.conversation.main')}</strong>
        </div>
        {!phone && <button type="button" className="tt-act swarm-icon-action" aria-label={t('common.close')} onClick={closePanel}><CloseIcon /></button>}
      </header>
      <div className="swarm-management-body">
        <SwarmTeamSettings
          key={panelKey + ':' + memberDetail}
          data={inspectedMember?.state === 'retired' ? { ...data, archived: true } : data}
          members={inspectedMember ? [inspectedMember] : []}
          refresh={refresh}
          section="models"
          main={memberDetail === 'main'}
        />
        {inspectedMember && <section className="swarm-settings-member-actions">
          <button
            type="button"
            className={inspectedMember.state === 'retired' ? 'tt-act ok' : 'tt-act danger'}
            disabled={!canManageMember(inspectedMember) || disableRetire(inspectedMember)}
            onClick={() => transitionMember(inspectedMember)}
          >
            {t(inspectedMember.state === 'retired' ? 'swarm.member.restore' : 'swarm.workspace.retire')}
          </button>
          {disableRetire(inspectedMember) && <div className="swarm-detail-actions">
            <p className="swarm-note">{t('swarm.workspace.retireBlocked')}</p>
            {inspectedMember.work?.task_id && <button type="button" className="tt-act" onClick={() => openAgentPage('tasks', inspectedMember.work!.task_id!)}>{t('swarm.managed.openTask')}</button>}
          </div>}
        </section>}
      </div>
    </section>
  ) : null

  const panelTitle = t(panel === 'add' ? 'swarm.settings.addMember' : panel === 'memory' ? 'swarm.managed.memory' : 'swarm.settings.title')
  const management = panel === 'member' ? memberSettingsDrawer : panel && <section className="swarm-management-panel">
    <header className="swarm-workspace-head swarm-member-head">
      {(phone || panel === 'memory') && <BackButton onClick={() => panel === 'memory' ? setPanel('settings') : closePanel()} />}
      <div className="swarm-head-title"><strong>{panelTitle}</strong></div>
      {!phone && <button type="button" className="tt-act swarm-icon-action" aria-label={t('common.close')} onClick={closePanel}><CloseIcon /></button>}
    </header>
    {panel === 'memory' ? <TeamMemory data={data} onReload={refresh} onSaved={async () => { await refresh(); closePanel() }} /> : (
      <div className="swarm-management-body">
        {panel === 'add'
          ? <SwarmAddMember data={data} refresh={refresh} scope={panelScope} onAdded={memberId => { closePanel(); openChat(memberId) }} />
          : <SwarmTeamSettings data={data} members={[]} refresh={refresh} section="profile">{groupControls}</SwarmTeamSettings>}
      </div>
    )}
  </section>

  // Chat top header identity & concise subtitle.
  const chatHeaderTitle = recipient === 'main'
    ? t('swarm.conversation.main')
    : recipient === 'group'
      ? t('swarm.managed.tab.chat')
      : currentMember ? cleanMemberName(currentMember.name) : t('swarm.member.recipientUnavailable')

  const chatHeaderSubtitle = recipient === 'group'
    ? (activeMemberCount > 0
      ? t('swarm.chat.groupMembersActive', { count: totalMemberCount, active: activeMemberCount })
      : t('swarm.chat.groupMembers', { count: totalMemberCount }))
    : recipient === 'main'
      ? `${t('swarm.conversation.mainRole')} · ${t(`swarm.chat.memberState.${mainStatus}`)}`
      : currentMember
        ? [
          shortModelName(currentMember.model ?? currentMember.registered?.model ?? currentMember.registered?.provider?.model)
            || (isAgentKind(currentMember.executor) ? agentName(currentMember.executor) : currentMember.duty),
          t(`swarm.chat.memberState.${currentMember.chatState ?? deriveMemberChatState(currentMember.state, currentMember.registered)}`),
        ].filter(Boolean).join(' · ')
        : ''

  const chatHeaderLogoKind = recipient === 'main'
    ? 'native'
    : currentMember && isAgentKind(currentMember.executor) ? currentMember.executor : 'native'

  const rightDrawerActive = drawerOpen && !panel
  const toggleRightDrawer = () => {
    if (rightDrawerActive) {
      showWorkspace(false)
    } else {
      closePanel()
      showWorkspace(true)
    }
  }
  const toggleGroupSettings = () => {
    if (panel === 'settings') closePanel()
    else { setTeamOpen(false); setPanel('settings') }
  }

  return <RestrictedMarkdown.Provider value={true}>
    <div className="swarm-managed" data-embedded={embedded}>
      {!embedded && <header className="tt-pagehead">
        <div className="swarm-page-identity">
          {!phone && <BackButton onClick={onBack} />}
          <SwarmMark name={data.name} logo={data.logo} />
          <h2>{data.name}</h2>
        </div>
      </header>}
      {error && <div className="swarm-stream-error" role="status">{t('swarm.managed.reconnecting')}</div>}
      {roster?.unavailable && <div className="tt-data-error" role="status">
        {t('swarm.member.registryUnavailable')}
        <button type="button" className="tt-act" onClick={() => void refresh()}>{t('agent.retry')}</button>
      </div>}

      <div
        ref={workspaceHost}
        className="swarm-conversation-workspace"
        data-scene={!phone && workspaceVisible}
        style={workspaceSize.customWidth ? ({ '--swarm-workspace-custom': workspaceSize.customWidth } as CSSProperties) : undefined}
      >
        {!phone && <aside className="swarm-directory-pane" aria-label={t('swarm.conversation.list')}>{directory}</aside>}

        <section className="swarm-conversation-pane" data-recipient={recipient} aria-label={t('swarm.conversation.chat')}>
          <header className="swarm-workspace-head swarm-conversation-head">
            <div className="swarm-head-title swarm-head-identity">
              {recipient === 'group'
                ? <span className="swarm-head-hash" aria-hidden="true"><HashIcon size={16} /></span>
                : <span className="tt-agentmark" aria-hidden="true"><AgentLogo kind={chatHeaderLogoKind} size={18} /></span>}
              <div className="swarm-head-text">
                <strong>{chatHeaderTitle}</strong>
                {chatHeaderSubtitle && <small>{chatHeaderSubtitle}</small>}
              </div>
            </div>
            <div className="swarm-head-actions">
              {phone && <button
                type="button"
                className="tt-act swarm-icon-action"
                aria-label={t('swarm.conversation.list')}
                onClick={() => setTeamOpen(true)}
              ><UserIcon size={16} /></button>}
              {recipient !== 'group' && (phone
                ? <details className="swarm-controls">
                  <summary className="swarm-icon-action" aria-label={t('common.more')}><MoreIcon /></summary>
                  <div className="swarm-control-menu" ref={setChatActions} />
                </details>
                : <div className="swarm-inline-chat-actions" ref={setChatActions} />)}
              <button
                type="button"
                className="tt-act swarm-icon-action"
                aria-label={t('swarm.workspace.open')}
                aria-expanded={rightDrawerActive}
                aria-pressed={rightDrawerActive}
                onClick={toggleRightDrawer}
              ><PanelRightIcon size={16} /></button>
              <button
                type="button"
                className="tt-act swarm-icon-action"
                aria-label={t('swarm.settings.title')}
                aria-pressed={panel === 'settings'}
                onClick={toggleGroupSettings}
              ><GearIcon size={15} /></button>
            </div>
          </header>

          {data.archived && <p className="swarm-note" role="status">{t('swarm.managed.archived')}</p>}
          {retryAt && (recipient === 'main' || recipient === 'group') && <div className="swarm-work-status" role="status">
            {t('swarm.chat.mainModelWait', { time: new Intl.DateTimeFormat(locale, { hour: 'numeric', minute: '2-digit', second: '2-digit' }).format(retryAt) })}
          </div>}

          {recipient === 'main' ? (
            data.mainConversationId ? (
              renderMain
                ? renderMain(data.mainConversationId, chatActions, false, data.archived ? undefined : { swarmId: data.id, onRecovered: refresh })
                : <SwarmMainChat key={nodeApi('/agent/conversations/' + data.mainConversationId)} conversationId={data.mainConversationId} projectId={data.target?.projectId} identityKind={identityKind} workPaused={false} onSent={refresh} />
            ) : <p role="alert" className="swarm-note">{t('swarm.relations.mainUnavailable')}</p>
          ) : currentMember?.registered ? (
            <SwarmMemberChat
              key={panelKey + ':' + currentMember.id}
              data={data}
              member={currentMember}
              onMain={() => openChat('main')}
              onGroup={() => openChat('group')}
              onSession={openTerm}
              onChanged={refresh}
              actionsContainer={chatActions}
            />
          ) : (
            <SwarmGroupChat
              members={members}
              currentMembers={activeMembers}
              key={panelKey + ':' + recipient}
              data={data}
              recipient={recipient}
              legacySharedDelivery={!embedded}
              selected={selected}
              onSelect={openChat}
              onWork={openWork}
              onSession={openTerm}
              onSent={refresh}
            />
          )}
        </section>

        {!phone && workspaceVisible && <SwarmWorkspaceDivider
          key={panelKey}
          width={workspaceSize.width || 0}
          min={workspaceSize.min}
          max={workspaceSize.max}
          onResize={workspaceSize.resize}
        />}
        {!phone && workspaceVisible && <aside className="swarm-collaboration-pane" aria-label={t('swarm.workspace.open')}>
          {panel ? management : workspace}
        </aside>}
      </div>

      {phone && workspaceVisible && <MobileSubPage keepBottomNav onBack={() => showWorkspace(false)}>{workspace}</MobileSubPage>}
      {phone && teamOpen && !panel && <MobileSubPage onBack={() => setTeamOpen(false)}>
        <header className="swarm-workspace-head">
          <BackButton onClick={() => setTeamOpen(false)} />
          <div className="swarm-head-title"><strong>{t('swarm.conversation.list')}</strong></div>
        </header>
        {directory}
      </MobileSubPage>}
      {phone && panel && <MobileSubPage onBack={closePanel}>{management}</MobileSubPage>}
      {phone && work && !panel && !teamOpen && <MobileSubPage title={work.title} search={false} onBack={taskViewBack}>{workDetailView}</MobileSubPage>}
    </div>
  </RestrictedMarkdown.Provider>
}
