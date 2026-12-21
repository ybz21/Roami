import { useAgentKinds, type AgentKind } from '../agent-kind'
import { memo, useCallback, useMemo } from 'react'
import { ICONS } from '../components/nav-icons'
import { useKeybindings } from '../components/shell/keybindings'
import TerminalPane from '../components/terminal/TerminalPane'
import { useI18n } from '../i18n'
import { CloudIcon } from '../icons'
import { TASK_ROUTE } from '../route-hash'

import { NAV } from './navigation'
import type { AppRoute } from './useAppRoute'
import type { usePageTabs } from './usePageTabs'
import type { useTabInspector } from './useTabInspector'
import type { TaskWorkspace } from './useTaskWorkspace'
import type { useTerminalRuntime } from './useTerminalRuntime'

type TerminalActions = {
  openTerm: TaskWorkspace['openTerm']
  closeTerm: (name: string) => void
  renameOpenTerm: (oldName: string, newName: string) => void
  newTerminalInTask: (kind: 'shell' | AgentKind) => Promise<void>
}
type WorkspaceTerminalsProps = {
  workspace: TaskWorkspace
  runtime: ReturnType<typeof useTerminalRuntime>
  inspector: ReturnType<typeof useTabInspector>
  pages: ReturnType<typeof usePageTabs>
  routing: AppRoute
  hasSider: boolean
  sessionVisible: boolean
  agentKinds: ReturnType<typeof useAgentKinds>
  antigravityChat?: Record<string, string>
  mcodeChat?: Record<string, string>
  activeTaskLabel: string
  taskDir: string
  actions: TerminalActions
}
function WorkspaceTerminals({ workspace, runtime, inspector, pages, routing, hasSider, sessionVisible, agentKinds, antigravityChat, mcodeChat, activeTaskLabel, taskDir, actions }: WorkspaceTerminalsProps) {
  const { t } = useI18n()
  const keys = useKeybindings()
  const { terms, active, taskView, space, activateSession, setOverlay, fileTabs, curFile, closeFileTab, pinFileTab, setFileMode, reveal, openFileTab, reorderTerm } = workspace
  const { fontSize, setFontSize, statusMap, setStatus, activityMap, termRefs, claudeMap, codexMap, openCodeMap } = runtime
  const { pageTabs, closePageTab, closePageTabs, tabBarHost, selectPage } = pages
  const { openTerm, closeTerm, renameOpenTerm, newTerminalInTask } = actions
  const { toggleInspector, showInspector } = inspector
  const { tab, go } = routing
  const sendKey = useCallback((seq: string) => active && termRefs.current[active]?.send(seq), [active, termRefs])
  const onNew = useMemo(() => taskView ? { terminal: () => { void newTerminalInTask('shell') }, agent: (kind: AgentKind) => { void newTerminalInTask(kind) }, taskLabel: activeTaskLabel } : undefined, [taskView, newTerminalInTask, activeTaskLabel])
  const terminalInspector = useMemo(() => taskView ? { open: !space.inspectorCollapsed, toggle: toggleInspector } : undefined, [taskView, space.inspectorCollapsed, toggleInspector])
  const focus = useMemo(() => !hasSider || taskView ? undefined : { on: space.focus !== 'none', toggle: space.toggleFocus, hint: keys.focus.label }, [hasSider, taskView, space.focus, space.toggleFocus, keys.focus.label])
  const setTerminalActive = useCallback((n: string) => { activateSession(n); if (hasSider) go(TASK_ROUTE) }, [activateSession, hasSider, go])
  const openSession = useCallback((n: string) => openTerm(n), [openTerm])
  const openFile = useCallback((path: string, line?: number) => openFileTab(path, line), [openFileTab])
  const openGit = useCallback(() => showInspector('git'), [showInspector])
  const collapse = useCallback(() => { setOverlay(false); space.setDockOpen(false) }, [setOverlay, space.setDockOpen])
  const onFileTab = useCallback((path: string, session?: string) => { workspace.activateFile(path, session); if (hasSider) go(TASK_ROUTE) }, [workspace.activateFile, hasSider, go])
  return (
    <TerminalPane
      terms={terms} active={active} setActive={setTerminalActive} closeTerm={closeTerm}
      pageTabs={hasSider ? pageTabs.map((key) => ({ key, label: t(key === 'hub' ? 'hub.title' : NAV.find((n) => n.key === key)?.labelKey || `nav.${key}`), icon: key === 'hub' ? <CloudIcon size={16} /> : ICONS[key] })) : undefined}
      activePage={hasSider && !taskView ? tab : undefined}
      onPageTab={selectPage} onClosePage={closePageTab} onClosePages={closePageTabs} tabBarHost={hasSider ? tabBarHost : null}
      fontSize={fontSize} setFontSize={setFontSize} statusMap={statusMap} setStatus={setStatus}
      activityMap={activityMap}
      termRefs={termRefs} sendKey={sendKey}
      claudeMap={claudeMap} codexMap={codexMap} openCodeMap={openCodeMap}
      agentKinds={agentKinds} antigravityChat={antigravityChat} mcodeChat={mcodeChat}
      onRename={renameOpenTerm}
      onCollapse={hasSider ? undefined : collapse}
      onReorder={reorderTerm}
      sessionVisible={sessionVisible}
      onOpenSession={openSession}
      onNew={onNew}
      onOpenFile={taskView || !hasSider ? openFile : undefined}
      onOpenGit={taskView ? openGit : undefined}
      inspector={terminalInspector}
      fileTabs={fileTabs} activeFile={curFile} sessionTask={workspace.keyOf}
      onReturnToSession={curFile && workspace.fileSession(curFile) ? workspace.returnToFileSession : undefined}
      taskDir={taskDir}
      onFileTab={onFileTab} onCloseFile={closeFileTab} onPinFile={pinFileTab} onFileMode={setFileMode} reveal={reveal}
      focus={focus}
    />
  )
}
function sameTerminalInputs(a: WorkspaceTerminalsProps, b: WorkspaceTerminalsProps) {
  const aw = a.workspace, bw = b.workspace
  const ar = a.runtime, br = b.runtime
  const ap = a.pages, bp = b.pages
  const as = aw.space, bs = bw.space
  return aw.terms === bw.terms && aw.active === bw.active && aw.taskView === bw.taskView && aw.fileTabs === bw.fileTabs && aw.curFile === bw.curFile && aw.reveal === bw.reveal && aw.projTable === bw.projTable &&
    aw.activateSession === bw.activateSession && aw.setOverlay === bw.setOverlay && aw.closeFileTab === bw.closeFileTab && aw.pinFileTab === bw.pinFileTab && aw.setFileMode === bw.setFileMode && aw.openFileTab === bw.openFileTab && aw.reorderTerm === bw.reorderTerm && aw.activateFile === bw.activateFile && aw.returnToFileSession === bw.returnToFileSession &&
    as.mode === bs.mode && as.focus === bs.focus && as.inspectorCollapsed === bs.inspectorCollapsed && as.large === bs.large &&
    ar.fontSize === br.fontSize && ar.statusMap === br.statusMap && ar.activityMap === br.activityMap && ar.termRefs === br.termRefs && ar.claudeMap === br.claudeMap && ar.codexMap === br.codexMap && ar.openCodeMap === br.openCodeMap &&
    a.inspector.toggleInspector === b.inspector.toggleInspector && a.inspector.showInspector === b.inspector.showInspector &&
    ap.pageTabs === bp.pageTabs && ap.tabBarHost === bp.tabBarHost && ap.selectPage === bp.selectPage && ap.closePageTab === bp.closePageTab && ap.closePageTabs === bp.closePageTabs &&
    a.routing.route === b.routing.route && a.routing.tab === b.routing.tab && a.routing.go === b.routing.go &&
    a.hasSider === b.hasSider && a.sessionVisible === b.sessionVisible && a.agentKinds === b.agentKinds && a.antigravityChat === b.antigravityChat && a.mcodeChat === b.mcodeChat && a.activeTaskLabel === b.activeTaskLabel && a.taskDir === b.taskDir &&
    a.actions === b.actions
}
export default memo(WorkspaceTerminals, sameTerminalInputs)
