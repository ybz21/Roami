import BackButton from '../BackButton'
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { nodeApi, useCurrentNodeId } from '../cluster/node-url'
import { App, Button, Modal, Spin } from 'antd'
import { api } from '../../api'
import { useSessionOverview } from '../../session-overview'
import { useAgentThread } from '../agent/chat/useAgentThread'
import { useLayout } from '../../layout'
import { useI18n } from '../../i18n'
import { useViewState, useWorkspaceStateStore } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'
import { CloseIcon, GearIcon, MoreIcon, PanelRightIcon, PauseIcon, PlayIcon, UserIcon } from '../../icons'
import MobileSubPage from '../MobileSubPage'
import Markdown from '../markdown/Markdown'
import { RestrictedMarkdown } from '../markdown/markdown-resource-policy'
import { taskExecutor, type TaskDetail } from '../agent/tasks/agent-task-protocol'
import { openAgentPage } from '../agent/workspace/agent-page-route'
import { useSwarmSnapshot } from './useSwarmSnapshot'
import SwarmStudio from './SwarmStudio'
import SwarmPulsePanel, { SwarmPulseSummary } from './SwarmPulsePanel'
import SwarmWorkspaceDivider, { useSwarmWorkspaceWidth } from './SwarmWorkspaceDivider'
import SwarmConversations from './SwarmConversations'
import SwarmMainChat from './SwarmMainChat'
import SwarmMemberChat from './SwarmMemberChat'
import { useSwarmConversationSelection } from './swarm-conversation-selection'
import { matchesSwarmTaskFilter, swarmTaskFilters, type SwarmTaskFilter } from './swarm-task-filter'
import ConversationComposer from '../chat/ConversationComposer'
import SwarmMemberDetails from './SwarmMemberDetails'
import SwarmMark from './SwarmMark'
import SwarmTeamSettings from './SwarmTeamSettings'
import { swarmRoleMembers, swarmMember, retiredSwarmMembers, type SwarmRoleBinding, type SwarmTeamMember } from './swarm-members'
import TeamMemory from './TeamMemory'
import LegacySwarmHistory from './LegacySwarmHistory'
import ExternalAcceptance from './ExternalAcceptance'
import { artifactPreviewHref } from '../agent/tasks/artifact-preview-route'
import { matchesSwarmProject, swarmStateToken, type SwarmPost, type SwarmPostPage, type SwarmSnapshot, type SwarmWork } from './swarm-protocol'
import './swarm.css'

function State({ state }: { state: string }) {
  const { t } = useI18n()
  return <span className="swarm-state" style={{ color: `var(${swarmStateToken(state)})` }}>{t(`swarm.managed.state.${state}`)}</span>
}
export default function ManagedSwarm({ id, onBack, openTerm, embedded = false, projectId, legacyPath, identityKind, onManage, renderMain, mainRequest, onRecipientChange, roles }: { id: string; onBack: () => void; openTerm: (id: string) => void; embedded?: boolean; projectId?: string; legacyPath?: string; identityKind?: string; onManage?: () => void; renderMain?: (id: string) => ReactNode; mainRequest?: string; onRecipientChange?: (recipient: string) => void; roles?: SwarmRoleBinding[] }) {
  const { data, error, missing, refresh, pulse, pulseFailed, refreshPulse } = useSwarmSnapshot(id, true), { t, locale } = useI18n(), { phone } = useLayout(), { message, modal } = App.useApp()
  const [settingsOpen, setSettingsOpen] = useState(false)
  const panelKey = 'roami.swarm.panel.v2:' + nodeApi('/agent/swarms/' + id)
  const store = useWorkspaceStateStore()
  const node = useCurrentNodeId()
  const panelScope = useMemo(() => store.node(node).child('page', panelKey), [store, node, panelKey])
  const [recipient, setRecipient] = useSwarmConversationSelection(panelKey + ':conversation', mainRequest)
  const [selected, setSelected] = useState(recipient), [detail, setDetail] = useState<string | null>(null), [busy, setBusy] = useState(false)
  const [tab, setTab] = useViewState('tab', () => {
    const saved = readPersisted(panelKey)
    return saved === 'board' || saved === 'pulse' ? saved : 'chat'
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
  const retiredMembers = useMemo(() => data && projectMatches ? retiredSwarmMembers(data) : [], [data?.retiredMembers, projectMatches])
  const [includeHistory, setIncludeHistory] = useState(false)
  const filterKey = panelKey + ':tasks'
  const [taskFilter, setTaskFilter] = useViewState('tasks', () => { const saved = readPersisted(filterKey); return swarmTaskFilters.includes(saved as SwarmTaskFilter) ? saved as SwarmTaskFilter : 'active' }, { scope: panelScope })
  const filterTasks = (value: SwarmTaskFilter) => { setTaskFilter(value); writePersisted(filterKey, value); taskScroll.current = 0 }
  const boardWork = roster?.unavailable ? [] : data?.work.filter(work => !roster?.configured || includeHistory || currentMembers.some(member => member.work?.id === work.id)) || []
  const filteredWork = boardWork.filter(work => matchesSwarmTaskFilter(work, taskFilter))
  const [memoryOpen, setMemoryOpen] = useState(false), [teamOpen, setTeamOpen] = useState(false)
  const controlKey = useRef<{ action: string; revision: number; key: string } | null>(null)
  useEffect(() => { writePersisted(panelKey, tab) }, [tab, panelKey])
  useLayoutEffect(() => { if (mainRequest && recipient === 'main') { setSelected('main'); setMemberDetail(null); setDetail(null); setTeamOpen(false); setPulseOpen(false) } }, [mainRequest, recipient])
  const switchTab = (next: string) => {
    if (taskList.current) taskScroll.current = taskList.current.scrollTop
    setTab(next)
  }
  useLayoutEffect(() => { if (taskList.current) taskList.current.scrollTop = taskScroll.current }, [tab, detail, studioOpen])
  const workspaceVisible = studioOpen && !teamOpen && !(phone && detail)
  const workspaceHost = useRef<HTMLDivElement>(null)
  const workspaceSize = useSwarmWorkspaceWidth(workspaceHost, panelKey, Boolean(data) && !phone && workspaceVisible)
  const sceneVisible = (tab === 'chat' || phone && tab === 'pulse') && workspaceVisible
  const sceneActive = !registryUnavailable && !data?.archived && sceneVisible && !memoryOpen
  const mainThread = useAgentThread(sceneActive ? data?.mainConversationId || '' : '', '', node)
  const liveMain = mainThread.view?.turns.find(turn => ['queued', 'running'].includes(turn.state))
  const retryAt = !data?.paused && !data?.archived ? data?.mainModelWait?.retryAtMs : undefined
  const mainState = data?.paused && data.workPause?.state !== 'stopping' ? 'idle' : retryAt ? 'waiting_model' : liveMain?.state === 'queued' ? 'preparing' : liveMain?.state === 'running' ? 'running' : mainThread.view ? mainThread.view.turns[0]?.state === 'failed' ? 'failed' : 'idle' : 'unknown'
  const nodes = useMemo(() => data ? [{ id: 'main', name: t('swarm.conversation.main'), executor: 'roami', main: true, state: mainState }, ...currentMembers.map(member => ({ id: member.id, name: member.name, executor: member.executor, state: member.state }))] : [], [currentMembers, mainState, Boolean(data), t])
  const control = async (action: string) => {
    if (!data || busy) return
    if (!controlKey.current || controlKey.current.action !== action || controlKey.current.revision !== data.revision) controlKey.current = { action, revision: data.revision, key: crypto.randomUUID() }
    setBusy(true)
    try { await api('POST', `/agent/swarms/${encodeURIComponent(id)}/control`, { action, expectedRevision: data.revision, commandKey: controlKey.current.key }); controlKey.current = null; await refresh() }
    catch { message.error(t(action === 'resume_work' ? 'swarm.work.resumeFailed' : action === 'pause_work' ? 'swarm.work.pauseFailed' : 'swarm.managed.actionFailed')); await refresh() } finally { setBusy(false) }
  }
  const restoreMember = async (memberId: string) => {
    if (!data || busy) return
    setBusy(true)
    try { await api('POST', `/agent/swarms/${encodeURIComponent(id)}/members/lifecycle`, { action: 'restore', memberIds: [memberId], expectedRevision: data.revision, commandKey: crypto.randomUUID() }); await refresh() }
    catch { message.error(t('swarm.member.restoreFailed')); await refresh() } finally { setBusy(false) }
  }
  if (!data && missing && legacyPath) return <LegacySwarmHistory historyPath={legacyPath} onManage={onManage || onBack} />
  if (!data) return <div className="swarm-loading">{missing ? <><p role="alert">{t('swarm.managed.relinkTeam')}</p><button type="button" className="tt-act" onClick={onBack}>{t('swarm.managed.selectTeam')}</button></> : error ? <><p role="alert">{t('swarm.managed.unavailable')}</p><button type="button" className="tt-act" onClick={() => void refresh()}>{t('agent.retry')}</button></> : <Spin />}</div>
  if (projectId && registryUnavailable) return <p role="alert" className="swarm-stream-error">{t('swarm.member.registryUnavailable')}</p>
  const inspectedMember = members.find(member => member.id === memberDetail)
  const work = roster?.unavailable ? undefined : data.work.find(item => item.id === detail)
  const openWork = (item: SwarmWork) => { setMemberDetail(null); setSelected(swarmMember(members, item.id)?.id || item.id); setDetail(item.id); switchTab('board'); showWorkspace(true) }
  const openChat = (requested: string) => { const id = swarmMember(members, requested)?.id || requested; setMemberDetail(null); setSelected(id); setRecipient(id); setDetail(null); setTeamOpen(false); onRecipientChange?.(id) }
  const view = <div className="swarm-work-detail">
    {work && <>{!phone && <div className="swarm-panel-head"><h3>{work.title}</h3><button type="button" className="tt-act" aria-label={t('common.close')} onClick={() => setDetail(null)}><CloseIcon /></button></div>}<State state={work.state} />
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
  const inspectMember = (id: string) => { setMemberDetail(id); setDetail(null); setTeamOpen(false) }
  const selectMember = (id: string) => { if (id === 'main' || id === 'group') openChat(id); else if (swarmMember(members, id)) openChat(swarmMember(members, id)!.id); if (phone) showWorkspace(false) }
  const studio = <SwarmStudio compactHeader active={sceneActive} nodes={nodes} selected={selected} onSelect={selectMember} />
  const memberView = inspectedMember && <SwarmMemberDetails key={nodeApi('/agent/swarms/' + id) + ':' + inspectedMember.id} swarmId={id} member={inspectedMember} compact={phone} onClose={() => setMemberDetail(null)} />
  const currentMember = swarmMember(members, recipient)
  const directory = <SwarmConversations members={currentMembers} historical={roster?.historical} retired={retiredMembers} unbound={roster?.unbound} selected={recipient} onSelect={openChat} onRestore={id => void restoreMember(id)} />
  const workControl = <button type="button" className="tt-act swarm-work-control" disabled={busy || data.archived || data.workPause?.state === 'stopping'} aria-busy={busy} onClick={() => void control(data.workPause ? 'resume_work' : 'pause_work')}>{data.workPause ? <PlayIcon /> : <PauseIcon />}{t(data.workPause?.state === 'stopping' ? 'swarm.work.stopping' : data.workPause ? 'swarm.work.resume' : 'swarm.work.pause')}</button>
  const controls = <details className="swarm-controls"><summary aria-label={t('common.more')}><MoreIcon /></summary><div className="swarm-control-menu">{phone && currentMember?.registered && <button type="button" className="tt-act" onClick={() => inspectMember(currentMember.id)}>{t('swarm.member.details')}</button>}{tab === 'board' && Boolean(roster?.historical.length) && <button type="button" className="tt-act" aria-pressed={includeHistory} onClick={() => setIncludeHistory(value => !value)}>{t('swarm.member.includeHistory')}</button>}<button type="button" className="tt-act" disabled={busy || data.archived || Boolean(data.workPause)} onClick={() => void control(data.paused ? 'resume' : 'pause')}>{t(data.paused ? 'swarm.managed.resume' : 'swarm.managed.pause')}</button><button type="button" className="tt-act" onClick={() => { void refresh().then(() => { setDetail(null); setMemberDetail(null); setTeamOpen(false); setMemoryOpen(true) }) }}>{t('swarm.managed.memory')}</button><button type="button" className="tt-act danger" disabled={busy || data.archived || Boolean(data.workPause)} onClick={() => modal.confirm({ title: t('swarm.managed.stopTitle'), content: t('swarm.managed.stopHint'), onOk: () => control('stop') })}>{t('swarm.managed.stop')}</button><button type="button" className="tt-act" disabled={busy || data.archived || Boolean(data.workPause)} onClick={() => modal.confirm({ title: t('swarm.archiveConfirmTitle', { name: data.name }), content: t('swarm.archiveConfirmContent'), onOk: () => control('archive') })}>{t('swarm.archive')}</button></div></details>
  const pulsePanel = <SwarmPulsePanel key={nodeApi('/agent/swarms/' + id + '/pulse')} pulse={pulse} failed={pulseFailed} refresh={refreshPulse} draftScope={panelScope} />
  const workspace = <div className="swarm-workbench">
    <header className="swarm-workbench-head">
      <nav className="swarm-tabs" aria-label={t('swarm.managed.workspace')}>
        <button type="button" aria-pressed={tab === 'chat' || phone && tab === 'pulse'} onClick={() => switchTab('chat')}>{t('swarm.managed.tab.studio')}</button>
        <button type="button" aria-pressed={tab === 'board'} onClick={() => switchTab('board')}>{t('swarm.managed.tab.board')}</button>
        {!phone && <button type="button" aria-pressed={tab === 'pulse'} onClick={() => switchTab('pulse')}>{t('swarm.pulse.title')}</button>}
      </nav>
      <div className="swarm-workbench-actions">{embedded && controls}{!phone && <button type="button" className="tt-act" aria-label={t('workspace.collapsePanel')} onClick={() => showWorkspace(false)}><CloseIcon /></button>}</div>
    </header>
    {tab === 'board' && !work && <div className="swarm-task-filters" role="group" aria-label={t('agent.task.filter.label')}>{swarmTaskFilters.map(value => <button type="button" key={value} aria-pressed={taskFilter === value} onClick={() => filterTasks(value)}>{t('agent.task.filter.' + value)}</button>)}</div>}
    {tab === 'pulse' && !phone ? pulsePanel : tab !== 'board' ? studio : roster?.unavailable ? null : !phone && work ? view : !filteredWork.length ? <p className="swarm-note" role="status">{t(taskFilter === 'all' && !boardWork.length ? 'swarm.managed.planning' : 'agent.task.filter.empty')}</p> : <ul ref={taskList} className="swarm-task-list" aria-label={t('swarm.managed.tab.board')}>
      {filteredWork.map(item => <li key={item.id}><button type="button" className="swarm-task-row" aria-pressed={detail === item.id} onClick={() => openWork(item)}><strong>{item.title}</strong><small>{swarmMember(members, item.id)?.name || item.member_name}</small><State state={item.state} /></button></li>)}
    </ul>}
  </div>
  const settingsTitle = t('swarm.settings.title')
  const settings = settingsOpen && <SwarmTeamSettings data={data} members={members} refresh={refresh} />
  return <RestrictedMarkdown.Provider value={true}><div className="swarm-managed" data-embedded={embedded} data-team-open={teamOpen}>
    <header className={embedded ? 'swarm-team-head' : 'tt-pagehead'}>
      <div className="swarm-page-identity">
        {!embedded && !phone && <BackButton onClick={onBack} />}
        <SwarmMark name={data.name} logo={data.logo} compact={embedded} /><h2>{data.name}</h2>
        {!embedded && data.paused && !data.workPause && <span className="swarm-note">{t('swarm.managed.paused')}</span>}
      </div>
      <div className="acts">
        <button type="button" className="tt-act swarm-settings-trigger" onClick={() => setSettingsOpen(true)}><GearIcon />{settingsTitle}</button>
        {!embedded && <>{workControl}{controls}</>}
      </div>
    </header>
    {settings && (phone
      ? <MobileSubPage title={settingsTitle} search={false} onBack={() => setSettingsOpen(false)}>{settings}</MobileSubPage>
      : <Modal open className="swarm-settings-modal" title={settingsTitle} footer={null} onCancel={() => setSettingsOpen(false)}>{settings}</Modal>)}
    {(data.workPause || embedded && phone) && <div className="swarm-work-status">{data.workPause && <span role="status">{t(data.workPause.state === 'stopping' ? 'swarm.work.stoppingHint' : data.workPause.state === 'blocked' ? 'swarm.work.blockedHint' : 'swarm.work.paused')}</span>}{embedded && phone && workControl}</div>}
    {phone && <SwarmPulseSummary pulse={pulse} failed={pulseFailed} open={() => setPulseOpen(true)} />}
    {error && <div className="swarm-stream-error" role="status">{t('swarm.managed.reconnecting')}</div>}
    {roster?.unavailable && <div className="tt-data-error" role="status">{t('swarm.member.registryUnavailable')} <button type="button" className="tt-act" onClick={() => void refresh()}>{t('agent.retry')}</button></div>}
    {data.archived && <p className="swarm-note">{t('swarm.managed.archived')}</p>}

    {(!memoryOpen || phone) && <>
      <div ref={workspaceHost} className="swarm-conversation-workspace" data-scene={!phone && workspaceVisible} style={workspaceSize.width ? { '--swarm-workspace-width': `${workspaceSize.width}px` } as CSSProperties : undefined}>
        {!phone && directory}
        <section className="swarm-conversation-pane" data-recipient={recipient} aria-label={t('swarm.conversation.chat')}>
          <header className="swarm-conversation-head">
            {phone && <button type="button" className="tt-act" aria-label={t('swarm.conversation.list')} onClick={() => setTeamOpen(true)}><UserIcon />{t('swarm.conversation.chat')}</button>}
            <div><strong>{recipient === 'main' ? t('swarm.conversation.main') : recipient === 'group' ? t('swarm.managed.tab.chat') : currentMember?.name || t('swarm.member.recipientUnavailable')}</strong>{phone && <small>{recipient === 'main' ? t('swarm.conversation.mainRole') : currentMember ? <State state={currentMember.state} /> : null}</small>}</div>
            {embedded && !phone && workControl}
            {(phone || !workspaceVisible) && <button type="button" className="tt-act" aria-label={t('swarm.workspace.open')} aria-expanded={studioOpen} onClick={() => showWorkspace(!studioOpen)}><PanelRightIcon />{t('swarm.workspace.open')}</button>}{embedded && !workspaceVisible && controls}
            {currentMember && !phone && <div className="swarm-detail-actions"><State state={currentMember.state} />{currentMember.registered && <button type="button" className="tt-act" onClick={() => inspectMember(currentMember.id)}>{t('swarm.member.details')}</button>}</div>}
          </header>
          {retryAt && (recipient === 'main' || recipient === 'group') && <div className="swarm-work-status" role="status">{t('swarm.chat.mainModelWait', { time: new Intl.DateTimeFormat(locale, { hour: 'numeric', minute: '2-digit', second: '2-digit' }).format(retryAt) })}</div>}
          {memberView && !phone ? memberView : recipient === 'main' ? data.mainConversationId ? renderMain ? renderMain(data.mainConversationId) : <SwarmMainChat key={nodeApi('/agent/conversations/' + data.mainConversationId)} conversationId={data.mainConversationId} projectId={data.target?.projectId} identityKind={identityKind} onSent={refresh} /> : <p role="alert" className="swarm-note">{t('swarm.relations.mainUnavailable')}</p> : currentMember?.registered && (currentMember.registered.instance || currentMember.executor !== 'native') ? <SwarmMemberChat key={nodeApi('/agent/swarms/' + data.id) + ':' + currentMember.id} data={data} member={currentMember} onMain={() => openChat('main')} onSession={openTerm} onChanged={refresh} /> : <SwarmChat members={members} currentMembers={currentMembers} key={nodeApi('/agent/swarms/' + data.id) + ':' + recipient} data={data} recipient={recipient} selected={selected} onSelect={openChat} onWork={openWork} onSession={openTerm} onSent={refresh} />}
        </section>
        {!phone && workspaceVisible && <SwarmWorkspaceDivider key={panelKey} width={workspaceSize.width || 0} min={workspaceSize.min} max={workspaceSize.max} onResize={workspaceSize.resize} />}
        {!phone && workspaceVisible && <aside className="swarm-collaboration-pane" aria-label={t('swarm.workspace.open')}>{workspace}</aside>}
      </div>
    </>}

    {memoryOpen && (phone ? <MobileSubPage title={t('swarm.managed.memory')} onBack={() => setMemoryOpen(false)}><TeamMemory data={data} onReload={refresh} onSaved={async () => { await refresh(); setMemoryOpen(false) }} /></MobileSubPage> : <><div className="swarm-panel-head"><strong>{t('swarm.managed.memory')}</strong><button type="button" className="tt-act" aria-label={t('common.close')} onClick={() => setMemoryOpen(false)}><CloseIcon /></button></div><TeamMemory data={data} onReload={refresh} onSaved={async () => { await refresh(); setMemoryOpen(false) }} /></>)}
    {phone && pulseOpen && <MobileSubPage title={t('swarm.pulse.title')} search={false} keepBottomNav onBack={() => setPulseOpen(false)}>{pulsePanel}</MobileSubPage>}
    {phone && workspaceVisible && !memoryOpen && <MobileSubPage title={t('swarm.workspace.open')} onBack={() => showWorkspace(false)}>{workspace}</MobileSubPage>}
    {phone && teamOpen && <MobileSubPage title={t('swarm.conversation.list')} onBack={() => setTeamOpen(false)}>{directory}</MobileSubPage>}
    {phone && inspectedMember && <MobileSubPage title={inspectedMember.name} onBack={() => setMemberDetail(null)}>{memberView}</MobileSubPage>}
    {phone && work && <MobileSubPage title={work.title} onBack={() => setDetail(null)}>{view}</MobileSubPage>}
  </div></RestrictedMarkdown.Provider>
}

type SendKey = { key: string; payload: string; body?: { text: string; workId?: string; taskRevision?: number | null } }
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

function SwarmChat({ data, members, currentMembers, recipient, selected, onSelect, onWork, onSession, onSent }: { data: SwarmSnapshot; members: SwarmTeamMember[]; currentMembers: SwarmTeamMember[]; recipient: string; selected: string; onSelect: (id: string) => void; onWork: (item: SwarmWork) => void; onSession: (id: string) => void; onSent: () => Promise<void> }) {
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
  const alive = useRef(true), openingRef = useRef(false), latestScope = useRef(scope); latestScope.current = scope
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  useEffect(() => { writePersisted(storageKey, JSON.stringify({ draft, scope, pending: pendingRef.current })) }, [draft, scope, sending, storageKey])
  const chooseRecipient = (id: string) => onSelect(swarmMember(members, id)?.id || id)

  const [olderPosts, setOlderPosts] = useState<SwarmPost[]>([])
  const [hasEarlier, setHasEarlier] = useState(data.posts.length >= 100)
  const [earlierBusy, setEarlierBusy] = useState(false), [earlierFailed, setEarlierFailed] = useState(false)
  const previousPosts = useRef(data.posts), earlierExhausted = useRef(false)
  useEffect(() => { setOlderPosts([]); setHasEarlier(data.posts.length >= 100); setEarlierFailed(false); previousPosts.current = []; earlierExhausted.current = false }, [data.id])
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
    for (const post of [...olderPosts, ...data.posts]) merged.set(post.id, post)
    return [...merged.values()].sort((a, b) => a.id - b.id)
  }, [olderPosts, data.posts])
  const latestTime = useMemo(() => allPosts.reduce((max, post) => Math.max(max, post.createdMs), 0), [allPosts])
  const messages = useMemo(() => {
    const posts = allPosts.map(post => {
      const work = post.taskId ? data.work.find(item => item.task_id === post.taskId) : undefined
      return {
        id: 'post:' + post.id, taskId: post.taskId, author: post.author, authorKind: post.authorKind,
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
  }, [allPosts, data.work, data.mainConversationId, data.mainMessages, latestTime])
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
  const chatLog = useRef<HTMLDivElement>(null), chatSection = useRef<HTMLElement>(null), followLatest = useRef(true), lastThread = useRef(thread), pendingScroll = useRef<number | null>(null)
  const lastMessage = visibleMessages[visibleMessages.length - 1]
  const latestMessage = lastMessage ? lastMessage.id + ':' + (lastMessage.mainTurn?.state || '') : ''
  useLayoutEffect(() => {
    if (lastThread.current !== thread) { lastThread.current = thread; followLatest.current = true }
    if (followLatest.current && chatLog.current) chatLog.current.scrollTop = chatLog.current.scrollHeight
  }, [thread, latestMessage])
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
    if (item.authorKind === 'main' || item.author === 'main') return { name: t('swarm.conversation.main'), kind: 'main', role: t('swarm.conversation.mainRole') }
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
  const send = async () => {
    if (!draft.trim() || sending) return
    const mention = /^\s*@([^\s]+)(?:\s+|$)/.exec(draft)?.[1]
    const target = thread === 'group' ? 'main' : thread
    const addressedMain = ['leader', 'main'].includes(mention?.toLowerCase() || '')
    const matches = mention ? (scope === 'group' ? currentMembers : members).filter(member => member.name === mention || member.registered?.name === mention) : []
    if (mention && !addressedMain && matches.length !== 1) { message.error(t('swarm.member.recipientUnavailable')); return }
    const destination = scope === 'group' ? addressedMain || !mention ? target : matches[0].id : scope
    const member = swarmMember(members, destination)
    const work = member?.work
    if (scope !== 'group' && mention && (addressedMain || matches[0]?.id !== currentMember?.id)) { message.error(t('swarm.conversation.recipientConflict')); return }
    if (destination !== 'main' && (!work?.task_id || !work.revision || member?.registered?.instance && ['closed', 'closing', 'unknown'].includes(member.registered.instance.state))) { message.error(t('swarm.member.recipientUnavailable')); return }
    let body = { text: draft.trim(), ...(work ? { workId: work.id, taskRevision: work.revision } : {}) }
    const payload = JSON.stringify({ text: body.text, workId: body.workId })
    let sendKey = pendingRef.current
    if (sendKey.payload && payload !== sendKey.payload) sendKey = emptySendKey()
    if (sendKey.payload === payload && sendKey.body) body = sendKey.body
    else sendKey = { ...sendKey, body }
    sendKey = { ...sendKey, payload }
    setPending(sendKey); setSending(true)
    const requestedNode = nodeApi('/agent/swarms/' + data.id)
    try { await api('POST', `/agent/swarms/${data.id}/messages`, { ...body, commandKey: sendKey.key }); if (!alive.current || nodeApi('/agent/swarms/' + data.id) !== requestedNode) return; editDraft(''); setPending(emptySendKey()); await onSent() }
    catch { if (alive.current && nodeApi('/agent/swarms/' + data.id) === requestedNode) message.error(t('swarm.managed.sendFailed')) } finally { if (alive.current && nodeApi('/agent/swarms/' + data.id) === requestedNode) setSending(false) }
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
      return <article className="swarm-chat-message" key={item.id} data-selected={item.work?.id === selected} data-author-kind={author.kind} data-kind={item.kind}>
        <header><span className="swarm-chat-identity"><span className="swarm-chat-avatar" data-kind={author.kind} aria-hidden="true">{Array.from(author.name.trim())[0] || ''}</span><button type="button" className="tt-act" onClick={() => item.work ? chooseRecipient(swarmMember(members, item.work.id)?.id || item.work.id) : chooseRecipient('main')}>{author.name}</button>{author.role && <small>{author.role}</small>}</span>{kind && <span className="swarm-chat-kind" data-kind={item.result ? 'report' : item.kind}>{kind}</span>}{item.time > 0 && <time>{new Intl.DateTimeFormat(locale, { hour: 'numeric', minute: '2-digit' }).format(item.time)}</time>}</header>
        {item.recipientMemberId && <span className="swarm-chat-meta">{t('swarm.chat.toMember', { name: recipientName(item.recipientMemberId) })}</span>}
        {item.replyTo != null && <blockquote className="swarm-chat-quote">{quote(item.replyTo)}</blockquote>}
        {(item.sourceRevision != null || item.sourceRunId) && <span className="swarm-chat-meta">{[item.sourceRevision != null && t('swarm.chat.sourceRevision', { revision: item.sourceRevision }), item.sourceRunId && t('swarm.chat.sourceRun')].filter(Boolean).join(' · ')}</span>}
        {item.pending && <span className="swarm-note">{t('swarm.managed.deliveryPending')}</span>}
        {item.result && item.text === 'SESSION_TARGET_NOT_FOUND' && <p role="status">{t('swarm.chat.sessionMissing')}</p>}
        {item.result ? <details><summary>{t('swarm.managed.report')}</summary><Markdown>{redact(item.text)}</Markdown></details> : <Markdown>{redact(item.text)}</Markdown>}
        {scope === 'group' && item.mainTurn?.state === 'failed' && <div className="swarm-chat-delivery-failed" role="alert"><span>{t('swarm.chat.mainReplyFailed')}</span><button type="button" className="tt-act" onClick={() => chooseRecipient('main')}>{t('swarm.chat.viewMain')}</button></div>}
        {scope === 'group' && item.work && <div className="swarm-chat-task-actions"><button type="button" className="tt-act" onClick={() => onWork(item.work!)}>{t('swarm.managed.openTask')}</button>{currentMembers.some(member => member.work?.id === item.work?.id) && <button type="button" className="tt-act" onClick={() => chooseRecipient(item.work!.id)}>{t('swarm.managed.replyMember')}</button>}</div>}
      </article>
    })}
  </div><ConversationComposer className="swarm-chat-composer" value={draft} onChange={editDraft} label={t('swarm.managed.messages')} placeholder={scope === 'group' ? t('swarm.conversation.groupPlaceholder') : t('chat.sendTo', { name: currentMember?.name || '' })} disabled={data.archived} maxLength={8000}
    send={{ label: t('common.send'), pending: sending, disabled: unavailableRecipient || unavailableSession || Boolean(currentMember && !currentWork), onClick: () => void send() }}
    suggestions={scope === 'group' && /^\s*@[^\s]*$/.test(draft) && <div className="swarm-detail-actions">{[{ name: 'leader', id: 'main' }, ...currentMembers.map(member => ({ name: member.name, id: member.id }))].filter(member => member.name.toLowerCase().startsWith(draft.trim().slice(1).toLowerCase())).map(member => <button type="button" key={member.id} className="tt-act" onClick={() => { editDraft('@' + member.name + ' '); chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')?.focus() }}>{'@' + member.name}</button>)}</div>} />
  </section>
}
