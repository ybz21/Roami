import { ChatIcon, ClockIcon } from '../icons'
import { Layout } from 'antd'
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react'
import { useAgentKindInventory } from '../agent-kind'
import '../components/agent/chat/agent-chat.css'
import { openAgentPage } from '../components/agent/workspace/agent-page-route'
import { useAgentInbox } from '../components/agent/workspace/useAgentInbox'
import { hubReasonText } from '../components/cluster/hub-health'
import { useCurrentNodeId } from '../components/cluster/node-url'
import { NodeMark, nodeDotColor } from '../components/cluster/NodeMark'
import { projectOkrBuildPath, projectPath, projectSwarmPath } from '../components/projects/okr/okr-workspace'
import '../components/projects/okr/okr-agent-plugins'
import MobilePullRefresh from '../components/mobile/MobilePullRefresh'
import { ICONS } from '../components/nav-icons'
import { sessionDisplay, sessionLabel } from '../components/sessions/session-label'
import { SessionMemoryAlerts } from '../components/sessions/SessionMemoryControl'
import { useSessionProject } from '../components/sessions/session-project'
import { isLooseTask } from '../components/sessions/task-key'
import { Navigation } from '../components/shell/Navigation'
import { GlobalSearch, openPalette, type PaletteActions, type PaletteItem } from '../components/shell/palette'
import { ProjectTree } from '../components/shell/ProjectTree'
import type { StatusAction } from '../components/shell/status-cells'
import { systemCells } from '../components/shell/status-system'
import { NAV_RAIL, NAV_WIDTH } from '../components/shell/useWorkspaceLayout'
import { SessionCapsule, Workspace } from '../components/shell/Workspace'
import { WorkspaceStatusBar } from '../components/shell/WorkspaceStatusBar'
import UpdateBanner from '../components/UpdateBanner'
import { useI18n } from '../i18n'
import { OPEN_FILE_INTENT, requestIntent } from '../intents'
import { useLayout } from '../layout'
import { startControlLink, stopControlLink } from '../p2p/transport'
import { useLinkStatus } from '../p2p/use-link-status'
import { usePreferences } from '../preferences'
import { cronRoute } from '../route-hash'
import { useThemeMode } from '../theme'

import { WorkspaceStateProvider } from '../view-state'
import AppRoutes from './AppRoutes'
import { MobileBottomBar, MobileTopBar } from './MobileNavigation'
import { CQ_PAGES, NAV, NAV_TOOLS, NAV_WORKSPACE } from './navigation'
import type { AppRoute } from './useAppRoute'
import { useBrowserEnvironment } from './useBrowserEnvironment'
import { useCanvasScroll } from './useCanvasScroll'
import { useClusterNavigation } from './useClusterNavigation'
import { usePageTabs } from './usePageTabs'
import { useProjectActions } from './useProjectActions'
import { useProjectDirectory } from './useProjectDirectory'
import { useSessionDirectory } from './useSessionDirectory'
import { useTabInspector } from './useTabInspector'
import { useTaskWorkspace } from './useTaskWorkspace'
import { useTerminalRuntime } from './useTerminalRuntime'
import { useWorkspaceShortcuts } from './useWorkspaceShortcuts'
import WorkspaceTerminals from './WorkspaceTerminals'

const { Sider, Content } = Layout
const AgentNotifications = lazy(() => import('../components/agent/workspace/AgentNotifications'))
const InspectorPanels = lazy(() => import('../components/shell/InspectorPanels').then(m => ({ default: m.InspectorPanels })))

type AppShellProps = { routing: AppRoute; logout: () => void }
export default function AppShell(props: AppShellProps) {
  return <WorkspaceStateProvider><AppShellContent {...props} /></WorkspaceStateProvider>
}
function AppShellContent({ routing, logout }: AppShellProps) {
  const { setRoute, tab, go, selectAgent, inboxSub } = routing
  const inventory = useAgentKindInventory()
  const agentKinds = inventory.value.kinds
  const [agentInboxOpen, setAgentInboxOpen] = useState(false)
  const notifications = () => { agentInbox.refresh(); if (isMobile) openAgentPage('notifications'); else setAgentInboxOpen(true) }
  const { mode } = useThemeMode()
  const { t } = useI18n()
  const [prefs] = usePreferences()
  const { phone: isMobile, desktop: hasSider } = useLayout()
  const curNodeId = useCurrentNodeId()
  const agentInbox = useAgentInbox(true, curNodeId, tab === 'home' && !routing.agentPage && !routing.agentBranch)
  const data = useSessionDirectory()
  const workspace = useTaskWorkspace({ directory: data, nodeId: curNodeId, desktop: hasSider, mobile: isMobile, page: tab, navigate: go })
  const { terms, active, curFile, activeTask, space, taskView, overlay, openFileTab } = workspace
  const cluster = useClusterNavigation(go)
  const { clusterNodes, curNode, hubHealth, nodeItems } = cluster
  const activeProject = useSessionProject(active)
  const directory = useProjectDirectory(hasSider, activeProject?.worktree || activeProject?.dir || '', data.sessList, data.sessListLoaded)
  const { treeSrc, unfinished, swarmCount, git } = directory
  const sessionVisible = (isMobile ? overlay : space.mode !== 'page') && !curFile
  const runtime = useTerminalRuntime(sessionVisible ? active : null, inventory)
  const { activityMap } = runtime
  const inspector = useTabInspector(workspace, data.sessIds)
  const { panel, pickPanel, toggleInspector, searchNonce } = inspector
  const pageTabsState = usePageTabs(routing.route, terms, go, curNodeId)
  const { setTabBarHost, selectPage } = pageTabsState
  const { online, offline, roamVersion, isFs, fsSupported, toggleFs } = useBrowserEnvironment()
  const canvasRef = useCanvasScroll(hasSider, space.mode)
  const [mobileSearchNonce, setMobileSearchNonce] = useState(0)
  const [mobileActionsHost, setMobileActionsHost] = useState<HTMLSpanElement | null>(null)
  const openTermRef = useRef<((n: string) => void) | null>(null)
  useEffect(() => {
    if (!inboxSub) return
    const name = inboxSub
    const qi = location.hash.indexOf('?')
    history.replaceState(history.state, '', '#/projects' + (qi >= 0 ? location.hash.slice(qi) : ''))
    setRoute('projects')
    setTimeout(() => openTermRef.current?.(name), 60)
  }, [inboxSub]) // eslint-disable-line react-hooks/exhaustive-deps

  const [mobileProject, setMobileProject] = useState<{ name: string; dir: string; at: number } | null>(null)
  const link = useLinkStatus()
  useEffect(() => {
    if (prefs.p2pEnabled) startControlLink()
    else stopControlLink()
    return stopControlLink
  }, [prefs.p2pEnabled])

  const projectActions = useProjectActions({ data, directory, workspace, runtime, isMobile, agentKinds, go })
  const { tree, openTerm, closeTerm, renameOpenTerm, onTreeProject, newTerminalInTask, newTerminalAt, activeTaskLabel } = projectActions
  const terminalActionRef = useRef(projectActions)
  terminalActionRef.current = projectActions
  const terminalActions = useMemo(() => ({
    openTerm: (...args: Parameters<typeof openTerm>) => terminalActionRef.current.openTerm(...args),
    closeTerm: (name: string) => terminalActionRef.current.closeTerm(name),
    renameOpenTerm: (oldName: string, newName: string) => terminalActionRef.current.renameOpenTerm(oldName, newName),
    newTerminalInTask: (...args: Parameters<typeof newTerminalInTask>) => terminalActionRef.current.newTerminalInTask(...args),
  }), [])
  const keys = useWorkspaceShortcuts({ hasSider, workspace, inspector, tree, activeProject, newTerminalInTask, closeTerm, setNewTaskDir: projectActions.setNewTaskDir })
  const termPane = <WorkspaceTerminals workspace={workspace} runtime={runtime} inspector={inspector} pages={pageTabsState}
    routing={routing} hasSider={hasSider} sessionVisible={sessionVisible} agentKinds={agentKinds} antigravityChat={inventory.value.antigravityChat} mcodeChat={inventory.value.mcodeChat} activeTaskLabel={activeTaskLabel}
    taskDir={activeTask && !isLooseTask(activeTask) ? activeTask : (activeProject?.dir || '')}
    actions={terminalActions} />
  openTermRef.current = (n) => openTerm(n)
  const page = <AppRoutes visible={workspace.pageVisible} openPages={pageTabsState.pageTabs} hasDock={terms.length > 0} routing={routing} isMobile={isMobile} active={active} projects={treeSrc.projects}
    projectDirectory={{ loaded: directory.projectsLoaded, error: directory.projectsError, retry: directory.refresh,
      projectSwarms: directory.projectSwarms, projectSwarmsError: directory.projectSwarmsError, projectOkrIds: directory.projectOkrIds, projectV2Swarms: directory.projectV2Swarms, managedSwarmSessions: directory.managedSwarmSessions }}
    actions={{ openTerm, closeTerm, newTerminalAt, logout, newTask: projectActions.newTask, openProject: (p) => { const project = treeSrc.projects.find(item => item.dir === p.dir); if (project) { setMobileProject(null); go(projectPath(project.key)) } else { setMobileProject({ ...p, at: Date.now() }); go('projects') } } }}
    mobileProject={mobileProject} mobileSearchNonce={mobileSearchNonce} mobileActionsHost={mobileActionsHost}
    fullscreen={isMobile && fsSupported ? { active: isFs, toggle: toggleFs } : undefined}
    agent={{ node: curNodeId, inbox: agentInbox, open: agentInboxOpen, notifications }} />
  const pageNode = page
  const paletteItems: PaletteItem[] = [
    ...NAV.map((n) => ({
      key: `page:${n.key}`, group: t('workspace.groupPages'), title: t(n.labelKey),
      keywords: n.key, icon: ICONS[n.key], run: () => selectPage(n.key),
    })),
    { key: 'page:cron', group: t('workspace.groupPages'), title: t('capabilities.tab.cron'), keywords: 'cron roam.cron',
      icon: <ClockIcon size={18} />, run: () => go(cronRoute) },
    { key: 'page:im', group: t('workspace.groupPages'), title: t('plugins.connector.openWorkspace'), keywords: 'im feishu dingtalk email slack roam.im-bridge',
      icon: <ChatIcon size={18} />, run: () => go('capabilities/plugins/roam.im-bridge') },
    ...terms.map((name) => ({
      key: `term:${name}`, group: t('workspace.groupSessions'),
      title: sessionDisplay(name), desc: name === active ? t('workspace.current') : undefined,
      run: () => openTerm(name),
    })),
  ]

  const paletteActions: PaletteActions = {
    openRoute: (hash: string) => { location.hash = hash },
    openSession: (name: string) => openTerm(name),
    openFile: (path: string) => { if (taskView) openFileTab(path); else { go('files'); requestIntent(OPEN_FILE_INTENT, { path }) } },
  }

  const canvasNode = (
    <Content ref={canvasRef} className="tt-canvas" data-cq={CQ_PAGES.has(tab) ? 'on' : undefined} style={{
      flex: 1, minWidth: 0, minHeight: 0, height: '100%', padding: 0,
      overflow: 'hidden',
    }}>{pageNode}</Content>
  )
  const dockNode = (
    <div onTransitionEnd={() => window.dispatchEvent(new Event('resize'))}
      style={{ display: 'flex', flexDirection: 'column', height: '100%', minHeight: 0 }}>{termPane}</div>
  )

  const navGroups = [
    { label: '', items: [...NAV_WORKSPACE, ...NAV_TOOLS] },
  ].map((g) => ({
    label: g.label,
    items: g.items.map((key) => {
      const n = NAV.find((x) => x.key === key)!
      return {
        key: n.key, label: t(n.labelKey), icon: ICONS[n.key],
        badge: n.key === 'home' ? agentInbox.unread : n.key === 'projects' ? unfinished : undefined,
        badgeTone: n.key === 'home' ? 'danger' : undefined,
        badgeTitle: n.key === 'projects' ? t('overview.unfinishedN', { count: unfinished }) : undefined,
      }
    }),
  }))

  const navRail = space.navCollapsed || (space.mode === 'focus' && !taskView)

  const statusCells = systemCells({
    online,
    node: curNode ? { name: curNode.name, online: curNode.online, latencyMs: curNode.latencyMs } : null,
    hubAlarm: hubHealth.level === 'ok' ? undefined : hubReasonText(hubHealth, t),
    clustered: clusterNodes.length > 0,
    sessions: terms.length,
    waiting: terms.filter(name => activityMap[name]?.waiting).length,
    unfinished,
    agents: terms.filter(name => agentKinds[name]).length,
    version: roamVersion,
    git,
    projectKey: activeProject?.key || '',
    swarms: swarmCount,
    link,
    t,
  })
  const onStatusAction = (a: StatusAction) => {
    if (a.kind === 'route') location.hash = a.id
    else if (a.kind === 'pluginView') go('capabilities/plugins/' + encodeURIComponent(a.id))
  }

  return (
    <div style={{ height: '100dvh', display: 'flex', flexDirection: 'column', overflow: 'hidden', background: 'var(--bg-base)' }}>
      <SessionMemoryAlerts onOpen={openTerm} visibleSession={(isMobile ? overlay : space.mode !== 'page') && !curFile ? active || undefined : undefined} />

      {isMobile && <MobileTopBar tab={tab} route={routing.route} go={go} unread={agentInbox.unread} notifications={notifications}
        openSession={openTerm} newTask={projectActions.newTask}
        search={() => setMobileSearchNonce(n => n + 1)} actionsHost={setMobileActionsHost} />}
      {/* clip prevents focus inside the hidden dock from scrolling the shell. */}
      <Layout style={{ flex: 1, minHeight: 0, overflow: 'clip', background: 'var(--bg-base)' }}>
        <UpdateBanner />

        {hasSider && (
          <Sider className="tt-sider" collapsible trigger={null} collapsedWidth={NAV_RAIL} width={NAV_WIDTH} theme={mode}
            collapsed={navRail}
            style={{ height: '100%', background: 'var(--bg-base)', borderRight: '1px solid var(--border-subtle)' }}>
            <Navigation
              rail={navRail} active={tab === 'okr' ? 'projects' : tab} groups={navGroups} onGo={selectPage}
              settings={{ key: 'settings', label: t('nav.env'), icon: ICONS.settings }}
              nodeMenu={nodeItems}
              onSearch={openPalette}
              searchHint={keys.search.label}
              tree={<ProjectTree tree={tree} activeTask={space.mode === 'page' ? null : activeTask} activeSession={space.mode === 'page' ? null : active}
                projectSwarms={directory.projectSwarms} projectOkrIds={directory.projectOkrIds} projectV2Swarms={directory.projectV2Swarms} managedSwarmSessions={directory.managedSwarmSessions}
                activeSwarmProject={routing.projectSwarm ? routing.projectSub : undefined}
                activeSwarmId={tab === 'swarm' ? routing.swarmSub : undefined}
                activeOkrProject={tab === 'projects' && routing.projectView === 'okr' && !routing.projectSwarm ? routing.projectSub : undefined}
                onSwarm={project => go(projectSwarmPath(project))}
                onOpenSwarm={swarmId => go('swarm/' + encodeURIComponent(swarmId))}
                onDeleteSwarm={team => projectActions.deleteSwarm(team, tab === 'swarm' && routing.swarmSub === team.id)}
                onOpenOkr={(project, build) => go(build ? projectOkrBuildPath(project) : projectPath(project, true))}
                onProject={onTreeProject} onSession={(key, name) => openTerm(name, key)}
                onAddProject={projectActions.addProject}
                onRename={projectActions.renameSession}
                onNewTask={projectActions.newTask} onKill={projectActions.kill}
                onNewInTask={(key, kind, parent) => { void newTerminalInTask(kind, key, parent) }}
                onRemoveProject={projectActions.removeProject} />}
              hubAlarm={hubHealth.level === 'ok' ? undefined : hubReasonText(hubHealth, t)}
              node={curNode ? {
                name: curNode.name,
                mark: <NodeMark name={curNode.name} size="sm" />,
                dot: nodeDotColor(curNode),
                latency: curNode.online ? t('node.latencyMs', { ms: curNode.latencyMs }) : t('node.offline'),
              } : null}
              onToggleRail={() => space.setNavCollapsed(!space.navCollapsed)}
              fullscreen={fsSupported ? { active: isFs, toggle: toggleFs } : undefined}
            />
            {projectActions.desktopDialogs}
          </Sider>
        )}

        {projectActions.dialogs}

        <Layout style={{ background: 'var(--bg-base)', minWidth: 0 }}>
          {hasSider && <div className="tt-global-tabs" ref={setTabBarHost} />}

          {hasSider ? (
            <Workspace
              mode={space.mode} canvas={canvasNode} dock={dockNode}
              onDismiss={() => space.setDockOpen(false)}
              inspectorCollapsed={space.inspectorCollapsed}
              onToggleInspector={toggleInspector}
              inspectorWidth={space.inspectorWidth} inspectorBounds={space.inspectorBounds}
              inspectorOverlay={!space.large} canvasFitsInspector={space.canvasFitsInspector}
              onInspectorResize={space.setInspectorWidth} onInspectorReset={space.resetInspectorWidth}
              capsule={space.overlayCapable && space.mode === 'page' ? (
                <SessionCapsule
                  label={sessionLabel(active) || active} count={terms.length}
                  onOpen={() => { space.setFocus('none'); space.setDockOpen(true) }}
                  title={`${sessionDisplay(active)} · ${t('terminal.expandTitle')} (${keys.toggleInspector.label})`}
                />
              ) : null}
            />
          ) : (
            <div style={{ position: 'relative', display: 'flex', flex: 1, minHeight: 0 }}>
              {canvasNode}

            </div>
          )}
        </Layout>
        <MobilePullRefresh enabled={isMobile && (['home', 'projects', 'sessions', 'tools', 'settings', 'install'].includes(tab) ||
          routing.route === cronRoute || routing.route.startsWith(cronRoute + '/runs/'))} />

        {hasSider && (() => {
          const loose = activeTask ? isLooseTask(activeTask) : false
          const owner = activeTask && !loose ? tree.projects.find((p) => p.tasks.some((x) => x.key === activeTask)) : undefined
          const task = owner?.tasks.find((x) => x.key === activeTask)
          const dir = activeTask && !loose ? activeTask : (activeProject?.dir || '')
          const scope = owner && task ? `${owner.name} · ${task.name}` : (active ? sessionLabel(active) || active : '')
          return (
            taskView && (space.large || !space.inspectorCollapsed) ? <Suspense fallback={null}><InspectorPanels open panel={panel} onPanel={pickPanel} dir={dir} scope={scope} sessionId={active || undefined}
              openTerm={openTerm}
              onOpenFile={(p) => openFileTab(p)} selectedPath={curFile}
              searchNonce={searchNonce} onOpenLine={(p, line) => openFileTab(p, line)}
              onClose={() => { if (!space.inspectorCollapsed) toggleInspector() }} /></Suspense> : null
          )
        })()}

        {isMobile && <MobileBottomBar tab={tab} route={routing.route} go={selectPage} offline={offline} />}

        {agentInboxOpen && <Suspense fallback={null}><AgentNotifications node={curNodeId} open={agentInboxOpen} close={() => setAgentInboxOpen(false)} inbox={agentInbox} select={selectAgent} /></Suspense>}
        <GlobalSearch items={paletteItems} actions={paletteActions} dir={activeProject?.worktree || activeProject?.dir} />

        {isMobile && overlay && (
          <div style={{ position: 'fixed', inset: 0, zIndex: 'var(--z-session)' as unknown as number, background: 'var(--bg-term)', display: 'flex', flexDirection: 'column' }}>
            {termPane}
          </div>
        )}
      </Layout>

      {hasSider && <WorkspaceStatusBar system={statusCells} onAction={onStatusAction} />}
    </div>
  )

}
