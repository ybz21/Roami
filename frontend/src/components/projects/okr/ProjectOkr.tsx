import { usePageEffect } from '../../../page-activity'
import BackButton from '../../BackButton'
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button, Spin, Tabs } from 'antd'
import { api } from '../../../api'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import { pollWhileVisible } from '../../../visible-poll'
import { BotIcon, PencilIcon } from '../../../icons'
import MobileSubPage from '../../MobileSubPage'
import { clearOkrMessageReference, readOkrMessageReference } from './okr-agent-plugins'
import { getHashParams } from '../../../route-hash'
import { useViewScope, useViewState } from '../../../view-state'
import { loadSwarmDirectory, SWARM_PROFILE_CHANGED } from '../../swarm/swarm-directory'
import { listSwarmsV2, probeSwarmV2 } from '../../swarm/swarm-v2-api'
import OkrConfiguration, { type SwarmOption } from './OkrConfiguration'
import { configurationOf, emptyConfiguration, projectPath, workspaceUpdated, type Configuration, type Workspace } from './okr-workspace'
import OkrDashboard from './OkrDashboard'
import OkrGoalMap from './OkrGoalMap'
import { lazyRetry } from '../../lazy-retry'
import './project-okr.css'
import './okr-dashboard.css'
const Swarm = lazyRetry(() => import('../../swarm/Swarm'))
const SwarmV2Workspace = lazyRetry(() => import('../../swarm/SwarmV2Workspace'))
const OkrMainChat = lazyRetry(() => import('./OkrMainChat'))
const OkrBuildWorkspace = lazyRetry(() => import('./OkrBuildWorkspace'))
const OkrProjectFiles = lazyRetry(() => import('./OkrProjectFiles'))

function navigate(path: string) {
  const query = getHashParams().toString()
  location.hash = '#/' + path + (query ? '?' + query : '')
}

export default function ProjectOkr({ projectId, projectName, projectDir, fromOverview = false, openSwarm = false, onSession = () => {} }: { projectId: string; projectName?: string; projectDir?: string; fromOverview?: boolean; openSwarm?: boolean; onSession?: (id: string) => void }) {
  const { t, locale } = useI18n()
  const { phone, size } = useLayout()
  const [mainPanel, setMainPanel] = useViewState('okr.mainPanel:' + projectId, openSwarm ? 'activities' : 'okr', { policy: 'view' })
  const [draft, setDraft] = useViewState<Configuration>('okr.draft:' + projectId, emptyConfiguration, { policy: 'draft' })
  const [editing, setEditing] = useViewState('okr.editing:' + projectId, false, { policy: 'draft' })
  const viewScope = useViewScope()
  // A saved or closed editor is no longer a protected draft, so it must not arm the reload warning.
  useEffect(() => {
    if (editing) return
    viewScope.set('okr.draft:' + projectId, draft, 'view')
    viewScope.set('okr.editing:' + projectId, false, 'view')
  }, [draft, editing, projectId, viewScope])
  const [workspace, setWorkspace] = useState<Workspace | null>(null)
  const [loaded, setLoaded] = useState(false)
  const [building, setBuilding] = useState(() => getHashParams().get('build') === '1')
  const [buildSwarmId, setBuildSwarmId] = useState(() => getHashParams().get('build') === '1' ? (getHashParams().get('swarm') || '') : '')
  const [manual, setManual] = useState(false)
  const [fileRequest, setFileRequest] = useState<{ path: string; nonce: number }>()
  const reference = readOkrMessageReference()
  const [chatting, setChatting] = useState(!!reference)
  const [teamMainRequest, setTeamMainRequest] = useState('')
  useEffect(() => { if (openSwarm) setMainPanel('activities') }, [openSwarm, setMainPanel])
  useEffect(() => { if (reference) { if (mainPanel === 'activities') { setChatting(false); setTeamMainRequest(crypto.randomUUID()) } else setChatting(true) } }, [reference?.conversationId, reference?.messageId, mainPanel])
  const [incoming, setIncoming] = useState<Workspace | null>(null)
  const [busy, setBusy] = useState(false)
  const writing = useRef(false)
  const builderSeed = useRef('')
  const [error, setError] = useState('')
  const [errorDetail, setErrorDetail] = useState('')
  const [conflict, setConflict] = useState(false)
  const [swarms, setSwarms] = useState<SwarmOption[]>([])
  const [v2SwarmIds, setV2SwarmIds] = useState<Set<string>>(() => new Set())
  const [probedSwarm, setProbedSwarm] = useState<{ id: string; isV2: boolean } | null>(null)
  const [swarmError, setSwarmError] = useState(false)
  const rootPath = '/projects/' + encodeURIComponent(projectId) + '/okr'
  const hasDraft = editing
  const editorDraft = useMemo(() => editing ? draft : workspace ? configurationOf(workspace) : draft, [editing, draft, workspace])
  const live = useRef({ loaded, blocked: hasDraft || busy || conflict, workspace, emptyBuilder: false })
  live.current = { loaded, blocked: hasDraft || busy || conflict, workspace, emptyBuilder: !workspace && editing && builderSeed.current === JSON.stringify(configurationOf(draft)) }
  const workspaceRead = useRef<{ controller: AbortController; promise: Promise<{ data: Workspace | null }> } | null>(null)
  const initialPollSkipped = useRef(false)
  const readWorkspace = useCallback((signal?: AbortSignal) => {
    if (signal && workspaceRead.current && !workspaceRead.current.controller.signal.aborted) return workspaceRead.current.promise
    const controller = new AbortController()
    const abort = () => controller.abort()
    signal?.addEventListener('abort', abort, { once: true })
    if (signal?.aborted) controller.abort()
    const request = { controller, promise: null as Promise<{ data: Workspace | null }> | null }
    request.promise = api('GET', rootPath, undefined, { signal: controller.signal }).then(response => {
      if (controller.signal.aborted) throw new DOMException('Aborted', 'AbortError')
      return response
    }).finally(() => {
      signal?.removeEventListener('abort', abort)
      if (workspaceRead.current === request) workspaceRead.current = null
    })
    if (signal) workspaceRead.current = request
    return request.promise
  }, [rootPath])
  useEffect(() => () => workspaceRead.current?.controller.abort(), [readWorkspace])
  const loadSwarms = useCallback(async () => {
    const [legacyRes, v2Res] = await Promise.allSettled([
      loadSwarmDirectory(),
      listSwarmsV2({ projectId }),
    ])
    const v2Rows = v2Res.status === 'fulfilled' ? v2Res.value.filter(s => !s.archived) : []
    const nextV2Ids = new Set(v2Rows.map(s => s.id))
    const merged = new Map<string, SwarmOption>()
    for (const s of v2Rows) merged.set(s.id, { id: s.id, name: s.name })
    if (legacyRes.status === 'fulfilled') {
      for (const s of legacyRes.value) {
        if (!s.archived && s.target?.kind === 'project' && s.target.projectId === projectId && !merged.has(s.id)) {
          merged.set(s.id, { id: s.id, name: s.name })
        }
      }
    }
    setV2SwarmIds(nextV2Ids)
    setSwarms([...merged.values()])
    setSwarmError(legacyRes.status === 'rejected' && v2Res.status === 'rejected')
  }, [projectId])
  useEffect(() => { void loadSwarms() }, [loadSwarms])
  const activeSwarmId = workspace?.swarm || ''
  useEffect(() => {
    if ((mainPanel !== 'activities' && !building) || !activeSwarmId || v2SwarmIds.has(activeSwarmId)) return
    const controller = new AbortController()
    void probeSwarmV2(activeSwarmId, controller.signal).then(isV2 => {
      if (!controller.signal.aborted) setProbedSwarm({ id: activeSwarmId, isV2 })
    })
    return () => controller.abort()
  }, [mainPanel, building, activeSwarmId, v2SwarmIds])
  useEffect(() => {
    const controller = new AbortController()
    readWorkspace(controller.signal).then(response => {
      if (controller.signal.aborted) return
      setWorkspace(response.data)
      const initialDraft = response.data ? configurationOf(response.data) : emptyConfiguration(); builderSeed.current = JSON.stringify(initialDraft)
      if (!editing && !response.data) { setDraft(initialDraft); setEditing(true) }
      if (getHashParams().get('build') === '1') {
        const initialSwarm = getHashParams().get('swarm') || ''
        if (!response.data) {
          setBuilding(true)
          if (initialSwarm) setBuildSwarmId(initialSwarm)
        }
        const params = getHashParams()
        params.delete('build')
        params.delete('swarm')
        const [hashPath] = location.hash.split('?')
        const qs = params.toString()
        history.replaceState(history.state, '', hashPath + (qs ? '?' + qs : ''))
      }
      initialPollSkipped.current = !document.hidden
      setLoaded(true)
    }).catch(e => { if (!controller.signal.aborted) { setError('okr.loadFailed'); setErrorDetail(e.message) } })
    return () => controller.abort()
  }, [readWorkspace])
  usePageEffect(() => {
    if (!loaded) return
    // The initial read already covered this tick; every later activation polls immediately.
    let skip = initialPollSkipped.current
    initialPollSkipped.current = false
    const poll = pollWhileVisible(async signal => {
      if (skip) { skip = false; return }
      if (live.current.blocked || writing.current) return
      const response = await readWorkspace(signal)
      if (signal.aborted || live.current.blocked || writing.current) return
      const next = response.data
      if (workspaceUpdated(live.current.workspace, next)) setWorkspace(next)
    }, 30_000)
    return poll.stop
  }, [loaded, readWorkspace])

  const reload = async () => {
    if (writing.current) return
    setBusy(true)
    try {
      const response = await readWorkspace()
      setWorkspace(response.data)
      if (!loaded) { const initialDraft = response.data ? configurationOf(response.data) : emptyConfiguration(); builderSeed.current = JSON.stringify(initialDraft); if (!editing && !response.data) { setDraft(initialDraft); setEditing(true) } }
      setLoaded(true); setConflict(false); setError(''); setErrorDetail('')
    } catch (e) { setError('okr.loadFailed'); setErrorDetail((e as Error).message) }
    finally { setBusy(false) }
  }
  const mutate = async (method: string, suffix: string, body: object, success?: () => void) => {
    if (writing.current || conflict) return
    workspaceRead.current?.controller.abort()
    writing.current = true; setBusy(true); setError(''); setErrorDetail('')
    try {
      const response = await api(method, rootPath + suffix, { ...body, revision: workspace?.revision || 0 })
      setWorkspace(response.data)
      window.dispatchEvent(new Event(SWARM_PROFILE_CHANGED))
      success?.()
    } catch (e) {
      const err = e as Error & { status?: number; apiError?: { code?: string } }
      if (err.status === 409 && (err.message === 'OKR_FILES_PENDING' || err.apiError?.code === 'OKR_FILES_PENDING')) {
        setError('okr.filesPendingConflict')
        setWorkspace(current => current?.projectFiles ? { ...current, projectFiles: { ...current.projectFiles, pendingChanges: true } } : current)
      } else if (err.status === 409) { setConflict(true); setError('okr.conflict') }
      else setError(err.status === 502 ? 'okr.collectFailed' : err.status === 400 ? 'okr.invalidRequest' : 'okr.writeFailed')
      setErrorDetail(err.message)
    } finally { writing.current = false; setBusy(false) }
  }
  const day = (date: string) => new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).format(new Date(date + 'T00:00:00'))
  const save = () => {
    if (!draft.objective.trim() || !draft.metrics.length || !draft.keyResults.length || draft.startDate > draft.endDate || draft.metrics.some(m => !m.name.trim() || (m.source === 'github' && (!/^[\w.-]+\/[\w.-]+$/.test(m.repo || '') || !m.field))) || draft.keyResults.some(k => !k.title.trim() || !Number.isFinite(k.target) || !draft.metrics.some(m => m.id === k.metricId) || k.dueDate < draft.startDate || k.dueDate > draft.endDate) || (draft.initiatives || []).some(item => !item.title.trim() || !item.channel.trim() || item.keyResultIds.some(id => !draft.keyResults.some(kr => kr.id === id)))) {
      setError('okr.invalidConfiguration'); return
    }
    void mutate('PUT', '', configurationOf(draft), () => setEditing(false))
  }
  const back = () => {
    if (building) { setBuilding(false); return }
    navigate(fromOverview ? 'okr' : projectPath(workspace?.projectId || projectId))
  }
  const title = projectName ? t('okr.projectTitle', { name: projectName }) : t('okr.title')
  const applyDiscussion = (next: Workspace) => {
    setWorkspace(next); if (editing) setDraft(configurationOf(next)); setEditing(false); setIncoming(null); setConflict(false)
  }
  const refreshDiscussion = async () => {
    try {
      const { data: next } = await readWorkspace()
      if (!workspaceUpdated(live.current.workspace, next)) return
      const emptyBuilder = live.current.emptyBuilder
      if (live.current.blocked && !emptyBuilder) setIncoming(current => current && current.revision > next.revision ? current : next)
      else applyDiscussion(next)
    } catch (e) { setError('okr.loadFailed'); setErrorDetail((e as Error).message) }
  }
  const openProjectFile = (relative?: string) => {
    if (projectDir && workspace?.projectFiles && relative) setFileRequest({ path: projectDir.replace(/\/$/, '') + '/' + workspace.projectFiles.root + '/' + relative, nonce: Date.now() })
    setMainPanel('files')
  }
  const openSwarmArtifact = (artifactPath: string, swarmProjectDir: string) => {
    const baseDir = (projectDir || swarmProjectDir || '').replace(/\/$/, '')
    const cleanRel = artifactPath.replace(/^\/+/, '')
    if (baseDir && cleanRel) setFileRequest({ path: baseDir + '/' + cleanRel, nonce: Date.now() })
    setMainPanel('files')
  }
  const activeSwarmMode = !activeSwarmId
    ? 'none'
    : v2SwarmIds.has(activeSwarmId)
      ? 'v2'
      : probedSwarm?.id === activeSwarmId
        ? probedSwarm.isV2
          ? 'v2'
          : 'legacy'
        : 'probing'
  const configureTeam = () => {
    if (workspace && !editing) { setDraft(configurationOf(workspace)); setEditing(true) }
    setMainPanel('okr')
  }
  const openMain = () => {
    if (mainPanel === 'activities' && workspace?.swarm) { setChatting(false); setTeamMainRequest(crypto.randomUUID()) }
    else setChatting(true)
  }
  const selectPanel = (next: string) => {
    if (next === 'activities') setChatting(false)
    setMainPanel(next)
    if (next === 'data' && live.current.loaded && !live.current.blocked && !writing.current) {
      void refreshDiscussion()
    }
  }
  const builderLabel = t(workspace ? 'okr.builder.adjust' : 'okr.builder.create')
  const openBuilder = () => { setChatting(false); setBuilding(true) }
  const content = <div className="okr-detail-layout"><div className="okr-page okr-dashboard" data-view={mainPanel} data-dashboard={workspace?.dashboard?.html ? 'html' : 'widgets'} data-mobile-refresh-scroll>
    {!phone && <header className="tt-pagehead"><div className="okr-page-identity"><BackButton label={t(fromOverview ? 'okr.allObjectives' : 'okr.backProject')} onClick={back} /><h2>{title}</h2></div>{workspace && loaded && !building &&
      <div className="acts"><Button icon={<PencilIcon />} onClick={openBuilder}>{builderLabel}</Button></div>}</header>}
    {error && <div className="okr-error" role="alert">
      <p>{t(error)}</p>
      {(conflict || !loaded || error === 'okr.loadFailed') && <Button disabled={busy} onClick={() => void reload()}>{t(conflict ? 'okr.loadLatest' : 'inbox.retry')}</Button>}
      {error === 'okr.filesPendingConflict' && <div className="okr-actions"><Button disabled={busy} onClick={() => openProjectFile('okr.json')}>{t('okr.tab.files')}</Button><Button loading={busy} disabled={busy} onClick={() => void mutate('POST', '/sync', {})}>{t('okr.confirmFiles')}</Button></div>}
      {errorDetail && <details><summary>{t('okr.errorDetails')}</summary><p>{errorDetail}</p></details>}
    </div>}
    {!loaded && !error && <Spin />}
    {incoming && <div className="okr-update" role="status"><span>{t('okr.discussionUpdated')}</span><Button onClick={() => { void readWorkspace().then(response => { if (response.data) applyDiscussion(response.data) }).catch(() => setError('okr.loadFailed')) }}>{t('okr.adoptUpdate')}</Button></div>}
    {loaded && building && (
      <Suspense fallback={<Spin />}>
        <OkrBuildWorkspace
          projectId={projectId}
          projectName={projectName}
          projectDir={projectDir}
          initialSwarmId={buildSwarmId || undefined}
          workspace={workspace}
          draft={editorDraft}
          activeSwarmMode={activeSwarmMode}
          onSession={onSession}
          onUpdated={() => { void refreshDiscussion() }}
          onClose={() => setBuilding(false)}
          onSwarmCreated={() => {
            window.dispatchEvent(new Event(SWARM_PROFILE_CHANGED))
            void loadSwarms()
            void refreshDiscussion()
          }}
          onEnterTeam={() => {
            setBuilding(false)
            setMainPanel('activities')
          }}
          onManualCreate={() => {
            setBuilding(false)
            setManual(true)
            setMainPanel('okr')
          }}
        />
      </Suspense>
    )}
    {loaded && !building && <>
      {!workspace && <div className="okr-build-entry"><Button type="primary" onClick={openBuilder}>{builderLabel}</Button><Button onClick={() => setManual(value => !value)}>{t('okr.edit')}</Button></div>}
      <Tabs className="okr-work-tabs" tabBarExtraContent={workspace?.swarm ? undefined : { right: <Button type="primary" icon={<BotIcon />} aria-label={t('okr.chatOpen')} onClick={openMain}>{!phone && t('okr.chatOpen')}</Button> }} activeKey={mainPanel} onChange={selectPanel} items={[
        { key: 'okr', label: t('okr.tab.okr'), forceRender: true, children: editing && (workspace || manual) ? <section className="okr-section"><OkrConfiguration value={draft} onChange={setDraft} onSave={save} onCancel={workspace ? () => setEditing(false) : undefined} busy={busy || conflict} swarms={swarms} swarmError={swarmError} onLoadSwarms={() => void loadSwarms()} /></section> : workspace && <>
          <section className="okr-objective-head"><div><p className="okr-goal-meta">{t('okr.period', { start: day(workspace.startDate), end: day(workspace.endDate) })}</p></div><Button icon={<PencilIcon />} onClick={() => { setDraft(configurationOf(workspace)); setEditing(true) }}>{t('okr.edit')}</Button></section>
          <OkrGoalMap workspace={workspace} />
        </> },
        { key: 'data', label: t('okr.tab.dashboard'), children: workspace ? <OkrDashboard workspace={workspace} active={mainPanel === 'data' && (!chatting || (!phone && size === 'large'))} onRefresh={() => { void refreshDiscussion() }} /> : <p className="okr-muted">{t('okr.confirmBeforeData')}</p> },
        { key: 'activities', label: t('okr.tab.activities'), children: mainPanel === 'activities' ? workspace?.swarm ? <div className="okr-activities">{activeSwarmMode === 'probing' ? <Spin /> : activeSwarmMode === 'v2' ? <Suspense fallback={<Spin />}><SwarmV2Workspace key={workspace.swarm} swarmId={workspace.swarm} embedded openTerm={onSession} onOpenFile={openSwarmArtifact} /></Suspense> : <Suspense fallback={<Spin />}><Swarm key={workspace.swarm} roles={workspace.team?.roles} embedded initialSwarm={workspace.swarm} openTerm={onSession} onOpenFile={openSwarmArtifact} mainRequest={teamMainRequest} onRecipientChange={recipient => { if (recipient !== 'main' && reference) clearOkrMessageReference() }} renderMain={(cid, actions, workPaused, recovery) => <Suspense fallback={<Spin />}><OkrMainChat {...recovery} onSession={onSession} embedded expectedConversationId={cid} actionsContainer={actions} workPaused={workPaused} reference={reference} onClearReference={clearOkrMessageReference} projectId={projectId} projectDir={projectDir} workspace={workspace} draft={editorDraft} onUpdated={() => { void refreshDiscussion() }} onClose={() => {}} /></Suspense>} onNav={() => setMainPanel('okr')} legacyPath={rootPath + '/legacy-swarm'} identityKind="project_main" {...{ projectId: workspace.projectId, onManage: configureTeam }} /></Suspense>}</div> : <div className="okr-empty"><p>{t('okr.noSwarm')}</p><Button onClick={configureTeam}>{t('okr.edit')}</Button></div> : null },
        { key: 'memory', label: t('okr.teamMemory'), children: <Suspense fallback={<Spin />}><OkrProjectFiles key={(projectDir || '') + ':memory:' + (workspace?.projectFiles?.teamMemoryDir || '')} dir={projectDir ? projectDir.replace(/\/$/, '') + '/' + (workspace?.projectFiles?.teamMemoryDir?.replace(/^\/+/, '') || ((workspace?.projectFiles?.root || '.roami/okr') + '/memory')) : undefined} active={mainPanel === 'memory'} /></Suspense> },
        { key: 'files', label: t('okr.tab.files'), children: <Suspense fallback={<Spin />}><OkrProjectFiles key={projectDir} dir={projectDir} active={mainPanel === 'files'} openRequest={fileRequest} /></Suspense> },
      ]} />
    </>}
  </div>
    {chatting && loaded && <Suspense fallback={<Spin />}><OkrMainChat onSession={onSession} reference={reference} onClearReference={clearOkrMessageReference} projectId={projectId} projectDir={projectDir} workspace={workspace} draft={editorDraft} onUpdated={() => { void refreshDiscussion() }} onClose={() => { setChatting(false); clearOkrMessageReference(); void refreshDiscussion() }} /></Suspense>}
  </div>
  return phone ? <MobileSubPage title={title} onBack={back} manageHistory={false} keepBottomNav search={false}
    action={workspace && loaded && !building ? { label: builderLabel, icon: <PencilIcon />, onClick: openBuilder } : undefined}>{content}</MobileSubPage> : content
}
