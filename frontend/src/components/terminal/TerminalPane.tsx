import { PageActivityProvider, usePageEffect } from '../../page-activity'
import { TBtn, TI } from './terminal-toolbar'
import { useSessionLifecycle, blockingLifecycle, lifecycleStartupPrompt } from '../sessions/session-lifecycle'
import { PendingSessionLifecycle, SessionInitialTaskBanner, SessionLifecycleDraftNotice } from '../sessions/SessionLifecyclePanel'
import SessionReviewStatus from '../sessions/SessionReviewStatus'
import { SessionMemoryBanner } from '../sessions/SessionMemoryControl'
import { atPath, atPaths } from '../../agent-paths'
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { ReactNode } from 'react'
import { refreshSessionLists } from '../sessions/native-session-list'
import { stopSession, sendSessionPrompt, sessionActionError } from '../sessions/session-actions'
import AgentViewToggle from './AgentViewToggle'
import { FileView } from '../files/fileview'
import { FileTypeIcon } from '../files/file-icons'
import { ChangesView, FileModeButtons, FilePathBar, type FileTabMode } from '../files/FilePathBar'
import type { FileTab } from './term-tabs-store'
import MobileSubPage from '../MobileSubPage'
import { PaneCloseConfirm, type PaneCloseTarget } from './PaneCloseConfirm'
import { TabContextMenu } from './TabContextMenu'
import SessionContentTabs from './SessionContentTabs'
import { useTabStripScroll } from './use-tab-strip-scroll'
import { taskKeyOf } from '../sessions/task-key'
import Term, { type TermHandle, type TermStatus } from './Terminal'
import NativeSplitWorkspace, { type NativeSplitWorkspaceHandle } from './NativeSplitWorkspace'
import { api, makeClipboardImageFile, upload, uploadedPathOf } from '../../api'
import { VoiceInput } from '../chat/VoiceInput'
import { copyText } from '../chat/blocks'
import { type ClaudeInfo } from './claude-info'
import { buildTerminalContextMenu, buildTerminalLayoutMenu, parseTerminalLayoutMenuKey, type SessionWindowsState, type TerminalLayoutAction } from './terminal-layout-menu'
import { codexReconnectFailed, codexResumeCommand } from './codex-recovery'
import { useI18n } from '../../i18n'
import { SESSION_MIME, buildIntro, canDrop, readDrag } from '../shell/session-drop'
import { currentNodeId, useCurrentNodeId } from '../cluster/node-url'
import { useLayout } from '../../layout'
import { savePreferences, saveWorkspace, usePreferences } from '../../preferences'
import { PromptDialog } from '../prompt'
import { readSessionScreen, useSessionScreen } from './session-screen'
import { TabName, sessionDisplay, sessionLabel, sessionNativeId, useSessionLabel, useSessionLabelRevision } from '../sessions/session-label'
import { sessionProject, useSessionProject } from '../sessions/session-project'
import AdaptivePanel from '../shell/AdaptivePanel'
import { useEdgeSwipe } from '../shell/edge-swipe'
import { DPad } from '../shell/DPad'
import { MobileSheet, SheetRow, SheetSection } from '../shell/MobileSheet'
import { MobileSessionSwitch } from '../mobile/MobileSessionSwitch'
import { tabCloseTargets, type TabCloseScope } from '../shell/tab-actions'
import { Button, Dropdown, Input, Modal, Spin, Tooltip, App as AntApp } from 'antd'
import { AgentLogo, ChevronDown, ChevronLeft, ChevronRight, ChevronUp, CopyIcon, PlusIcon, RoamiLogo, StopIcon, TabsIcon, TerminalIcon, PanelRightIcon } from '../../icons'
import { useRegisteredAgents } from '../../agent-registry'
import { agentName, type AgentKind } from '../../agent-kind'
import { useSessionViewMode } from '../chat/session-view-mode'
import { useViewState, useWorkspaceStateStore } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'

const SessionProcesses = lazy(() => import('../sessions/SessionProcesses').then(m => ({ default: m.SessionProcesses })))
const NativeSession = lazy(() => import('../agent/native/NativeSession'))
const ClaudeChat = lazy(() => import('../chat/ClaudeChat'))
const CodexChat = lazy(() => import('../chat/CodexChat'))
const MCodeChat = lazy(() => import('../chat/MCodeChat'))
const OpenCodeChat = lazy(() => import('../chat/OpenCodeChat'))
const PiChat = lazy(() => import('../chat/PiChat'))
const AntigravityChat = lazy(() => import('../chat/AntigravityChat'))
const FileBrowser = lazy(() => import('../files/FileBrowser'))
const GitPanel = lazy(() => import('../git/GitPanel'))
const RenameSessionModal = lazy(() => import('../sessions/RenameSessionModal'))

const CHAT_AGENTS = ['claude', 'codex', 'opencode', 'pi', 'antigravity', 'mcode'] as const
type ChatAgent = typeof CHAT_AGENTS[number]
type SessionView = ChatAgent | 'terminal'

export const MAX_DESKTOP_RETAINED_TABS = 3
export const MAX_MOBILE_RETAINED_TABS = 3
export const BACKGROUND_TAB_IDLE_MS = 60_000

function sameWindowsLayout(a: SessionWindowsState | null | undefined, b: SessionWindowsState | null | undefined): boolean {
  if (a === b) return true
  if (!a || !b) return false
  return JSON.stringify(a) === JSON.stringify(b)
}

const sessionViewKey = (node: string | null, session: string) => 'roami.session.view:' + JSON.stringify([node, session])

const TERMINAL_KEYS: [string, string][] = [
  ['Esc', '\x1b'], ['Tab', '\t'], ['↑', '\x1b[A'], ['↓', '\x1b[B'], ['←', '\x1b[D'], ['→', '\x1b[C'],
  ['^C', '\x03'], ['^D', '\x04'], ['Space', ' '], ['y', 'y'], ['n', 'n'], ['/', '/'], ['q', 'q'],
]
// ── 终端面板（多标签 + 工具栏 + 快捷键栏），桌面右栏与手机覆盖层共用 ──
export default function TerminalPane(props: {
  terms: string[]; active: string | null; setActive: (n: string) => void; closeTerm: (n: string) => void
  pageTabs?: { key: string; label: string; icon: ReactNode }[]
  activePage?: string
  onPageTab?: (key: string) => void
  onClosePage?: (key: string) => void
  onClosePages?: (keys: string[]) => void
  tabBarHost?: HTMLElement | null
  tabLead?: ReactNode
  tabEnd?: ReactNode
  fontSize: number; setFontSize: (n: number) => void
  statusMap: Record<string, TermStatus>; setStatus: (n: string, s: TermStatus) => void
  activityMap?: Record<string, { running: boolean; waiting: boolean; identity?: string }>
  termRefs: React.MutableRefObject<Record<string, TermHandle | null>>
  sendKey: (seq: string) => void; onCollapse?: () => void
  claudeMap: Record<string, ClaudeInfo>; codexMap: Record<string, ClaudeInfo>; openCodeMap: Record<string, ClaudeInfo>
  agentKinds: Record<string, AgentKind>
  antigravityChat?: Record<string, string>
  mcodeChat?: Record<string, string>
  onRename: (oldName: string, newName: string) => void
  /** 标签拖拽排序；不传就不可拖（独立单终端页没有多标签） */
  onReorder?: (name: string, to: number) => void
  sessionVisible?: boolean
  /** 终端 Focus：传了才渲染工具条右侧那枚按钮（手机没有这个概念） */
  focus?: { on: boolean; toggle: () => void; hint: string }
  /** 标签条右端「新建 ▾」：在当前任务里开终端 / 去项目页开新任务。不传就不画 */
  /** 标签条「新建」：三样都在当前任务的 worktree 里派生；taskLabel 写在菜单顶上说明白 */
  onNew?: { terminal: () => void; agent: (kind: AgentKind) => void; taskLabel?: string }
  /** 手机切换单里点了一个还没打开的会话 */
  onOpenSession?: (name: string) => void
  /** 右栏开关（任务视图）：亮着 = 开着 */
  inspector?: { open: boolean; toggle: () => void }
  /** 对话里点 Read/Edit 的路径 → 右栏文件面板打开（22 设计 §3.4）；不传就退回今天的路（文件页） */
  onOpenFile?: (path: string, line?: number) => void
  /** 对话里点「Git」→ 右栏切到 Git 面板 */
  onOpenGit?: () => void
  /** 全局文件标签，按任务显示在对应会话中。 */
  fileTabs?: FileTab[]
  /** 当前标签是哪个文件；空 = 当前标签是会话 */
  activeFile?: string
  /** 当前任务的 worktree 根：路径条面包屑与「改动」都从它算 */
  taskDir?: string
  sessionTask?: (session: string) => string
  onReturnToSession?: () => void
  onFileTab?: (path: string, session?: string) => void
  onCloseFile?: (path: string) => void
  onPinFile?: (path: string) => void
  onFileMode?: (path: string, mode: FileTabMode) => void
  /** 从对话里点「path:line」跳过来要定位到那一行；nonce 让同一处点第二次也响 */
  reveal?: { path: string; line: number; nonce: number }
}) {
  const registeredAgents = useRegisteredAgents()
  const node = useCurrentNodeId()
  const { terms, active, setActive, closeTerm, pageTabs, activePage, onPageTab, onClosePage, onClosePages, tabBarHost, tabLead, tabEnd, fontSize, setFontSize, statusMap, setStatus, activityMap, termRefs, sendKey, onCollapse, claudeMap, codexMap, openCodeMap, agentKinds, antigravityChat, mcodeChat, onRename, onReorder, sessionVisible = true, focus, onNew, onOpenSession, inspector, onOpenFile, onOpenGit, fileTabs, activeFile, taskDir, sessionTask, onReturnToSession, onFileTab, onCloseFile, onPinFile, onFileMode, reveal } = props
  const activeProject = useSessionProject(active)
  const activeLabel = useSessionLabel(active)
  const opaqueLabel = !!activeProject && (activeLabel === active || /^\d{4}-\d{4}-\d{4}-\d{4}(?:-[a-z0-9]+)?$/i.test(activeLabel))
  const islandTitle = opaqueLabel ? activeProject.name : activeLabel
  const islandDetail = opaqueLabel ? activeLabel.match(/\d{4}(?:-[a-z0-9]+)?$/i)?.[0] : activeProject?.name
  const tabs = terms
  const curFile = activeFile || ''
  const taskOf = (name: string) => sessionTask?.(name) || taskKeyOf(name, sessionProject(name)?.worktree)
  const sessionTasks = new Set(terms.map(taskOf))
  const currentFile = fileTabs?.find(file => file.path === curFile)
  const contentSession = active && terms.includes(active) && (!currentFile || currentFile.task === taskOf(active))
    ? active : currentFile && terms.find(name => currentFile.task === taskOf(name))
  const contentFiles = contentSession ? (fileTabs || []).filter(file => file.task === taskOf(contentSession)) : []
  const ungroupedFiles = (fileTabs || []).filter(file => !sessionTasks.has(file.task))
  // 文件标签的脏标记：FileView 报上来，关标签前问一句（FileWorkspace 同款）
  const [dirtyFiles, setDirtyFiles] = useState<Set<string>>(() => new Set())
  const setFileDirty = (p: string, dirty: boolean) => setDirtyFiles((prev) => {
    if (prev.has(p) === dirty) return prev
    const n = new Set(prev); dirty ? n.add(p) : n.delete(p); return n
  })
  const { message, modal } = AntApp.useApp()
  const { t } = useI18n()
  const lifecycle = useSessionLifecycle()
  const preparingSession = (name: string) => !!blockingLifecycle(lifecycle.value, name)
  const startupPrompt = (name: string) => lifecycleStartupPrompt(blockingLifecycle(lifecycle.value, name))
  const closeFile = (p: string) => {
    if (!onCloseFile) return
    if (dirtyFiles.has(p)) {
      modal.confirm({
        title: t('file.closeUnsavedTitle'), content: p.split('/').pop() || p,
        okText: t('file.closeWithoutSaving'), cancelText: t('common.cancel'),
        okButtonProps: { danger: true }, onOk: () => { setFileDirty(p, false); onCloseFile(p) },
      })
    } else onCloseFile(p)
  }
  const [pinnedTabIds, setPinnedTabIds] = useState<Set<string>>(() => {
    try { return new Set(JSON.parse(localStorage.getItem('roam.workspace.pinnedTabs') || '[]')) } catch { return new Set() }
  })
  useEffect(() => {
    try { localStorage.setItem('roam.workspace.pinnedTabs', JSON.stringify([...pinnedTabIds])) } catch { /* 当前页仍可固定 */ }
  }, [pinnedTabIds])
  const orderedTabIds = (ids: string[]) => [...ids.filter(id => pinnedTabIds.has(id)), ...ids.filter(id => !pinnedTabIds.has(id))]
  const topTabIds = orderedTabIds([
    ...(pageTabs || []).map((p) => `page:${p.key}`),
    ...terms.map((n) => `term:${n}`),
    ...ungroupedFiles.map((f) => `file:${f.path}`),
  ])
  const contentFileIds = orderedTabIds(contentFiles.map(file => `file:${file.path}`))
  const togglePin = (id: string) => setPinnedTabIds((current) => {
    const next = new Set(current)
    if (next.has(id)) next.delete(id); else next.add(id)
    return next
  })
  const closeTabIds = (ids: string[]) => {
    const pages = ids.filter((id) => id.startsWith('page:')).map((id) => id.slice(5))
    if (pages.length && onClosePages) onClosePages(pages)
    else pages.forEach((key) => onClosePage?.(key))
    ids.filter((id) => id.startsWith('term:')).forEach((id) => closeTerm(id.slice(5)))
    ids.filter((id) => id.startsWith('file:')).forEach((id) => closeFile(id.slice(5)))
  }
  const tabMenu = (id: string, closeOne: () => void, ids = topTabIds) => {
    const targets = (scope: TabCloseScope) => tabCloseTargets(ids, pinnedTabIds, id, scope)
    return { onClick: ({ domEvent }: { domEvent: { stopPropagation: () => void } }) => domEvent.stopPropagation(), items: [
      { key: 'pin', label: t(pinnedTabIds.has(id) ? 'tabs.unpin' : 'tabs.pin'), onClick: () => togglePin(id) },
      { type: 'divider' as const },
      { key: 'close', label: t('common.close'), onClick: closeOne },
      { key: 'others', label: t('tabs.closeOthers'), disabled: !targets('others').length, onClick: () => closeTabIds(targets('others')) },
      { key: 'right', label: t('tabs.closeRight'), disabled: !targets('right').length, onClick: () => closeTabIds(targets('right')) },
      { key: 'left', label: t('tabs.closeLeft'), disabled: !targets('left').length, onClick: () => closeTabIds(targets('left')) },
    ] }
  }
  const st = active ? statusMap[active] : undefined
  // 危险操作目标可视化 / 就地确认：关闭 pane 前先定位目标（几何+cwd+前台进程），
  // confirm 走结构化后端接口，不再盲发快捷键字节。
  const [paneCloseTarget, setPaneCloseTarget] = useState<PaneCloseTarget | null>(null)
  const [paneCloseBusy, setPaneCloseBusy] = useState(false)
  const [paneCloseError, setPaneCloseError] = useState<string>()
  const splitRefs = useRef<Record<string, NativeSplitWorkspaceHandle | null>>({})
  const [layoutNode, setLayoutNode] = useState(node)
  const [sessionLayouts, setSessionLayouts] = useState<Record<string, SessionWindowsState | null>>({})
  const layoutPendingRef = useRef<Set<string>>(new Set())
  if (layoutNode !== node) {
    setLayoutNode(node)
    setSessionLayouts({})
    layoutPendingRef.current.clear()
  }
  const labelRevision = useSessionLabelRevision()
  const nativeIdOf = useCallback((name?: string | null): string | null => {
    if (!name) return null
    const known = sessionNativeId(name)
    if (known) return known
    const created = lifecycle.value.find(op => op.kind === 'create' && op.resourceId === name)
    const uuid = created?.receipts.launch?.result?.agentUuid || created?.receipts.session?.result?.agentUuid
    return typeof uuid === 'string' && uuid ? uuid : null
  }, [lifecycle.value, labelRevision])
  const layoutMenuState = active ? sessionLayouts[active] ?? null : null
  const refreshLayoutMenuState = useCallback(async (sessionName?: string) => {
    const target = sessionName || active
    if (!target || nativeIdOf(target) || preparingSession(target)) return
    const reqKey = `${node || 'local'}:${target}`
    if (layoutPendingRef.current.has(reqKey)) return
    layoutPendingRef.current.add(reqKey)
    try {
      const r = await api('GET', `/sessions/${encodeURIComponent(target)}/windows`)
      if (currentNodeId() !== node) return
      const next: SessionWindowsState | null = r?.data?.backend === 'native' && Array.isArray(r.data.windows) && r.data.windows.length > 0 ? r.data : null
      setSessionLayouts((prev) => {
        if (target in prev && sameWindowsLayout(prev[target], next)) return prev
        return { ...prev, [target]: next }
      })
    } catch {
      if (currentNodeId() !== node) return
      // Mark non-native / dormant sessions as resolved(null) so fallback Term can handle lazy revive.
      setSessionLayouts((prev) => (target in prev ? prev : { ...prev, [target]: null }))
    } finally {
      layoutPendingRef.current.delete(reqKey)
    }
  }, [active, node, lifecycle.value, nativeIdOf])

  const { coarse: isTouch, phone: isPhone } = useLayout()
  const maxRetainedTabs = isPhone ? MAX_MOBILE_RETAINED_TABS : MAX_DESKTOP_RETAINED_TABS
  const [retainedTerms, setRetainedTerms] = useState<string[]>(() => (active ? [active] : []))
  const tabHiddenAtRef = useRef<Record<string, number>>({})
  useEffect(() => {
    const now = Date.now()
    setRetainedTerms((prev) => {
      const kept = prev.filter((name) => terms.includes(name) && name !== active)
      const next = active && terms.includes(active) ? [active, ...kept].slice(0, maxRetainedTabs) : kept.slice(0, maxRetainedTabs)
      for (const name of next) {
        if (name === active) delete tabHiddenAtRef.current[name]
        else if (tabHiddenAtRef.current[name] === undefined) tabHiddenAtRef.current[name] = now
      }
      for (const name of Object.keys(tabHiddenAtRef.current)) {
        if (!next.includes(name)) delete tabHiddenAtRef.current[name]
      }
      if (next.length === prev.length && next.every((v, i) => v === prev[i])) return prev
      return next
    })
  }, [active, terms, maxRetainedTabs])

  // Evict background retained tabs after BACKGROUND_TAB_IDLE_MS to reclaim xterm buffers & DOM.
  useEffect(() => {
    const background = retainedTerms.filter((name) => name !== active)
    if (!background.length) return
    const now = Date.now()
    let nextDelay = BACKGROUND_TAB_IDLE_MS
    for (const name of background) {
      const hiddenAt = tabHiddenAtRef.current[name] ?? now
      tabHiddenAtRef.current[name] = hiddenAt
      const remaining = BACKGROUND_TAB_IDLE_MS - (now - hiddenAt)
      if (remaining < nextDelay) nextDelay = remaining
    }
    const timer = setTimeout(() => {
      const cutoff = Date.now() - BACKGROUND_TAB_IDLE_MS
      setRetainedTerms((prev) => {
        const next = prev.filter((name) => name === active || (tabHiddenAtRef.current[name] ?? Date.now()) > cutoff)
        return next.length === prev.length ? prev : next
      })
    }, Math.max(0, nextDelay))
    return () => clearTimeout(timer)
  }, [retainedTerms, active])

  const mountedTerms = useMemo(
    () => terms.filter((name) => name === active || retainedTerms.includes(name)),
    [terms, active, retainedTerms],
  )
  const mountedTermSet = useMemo(() => new Set(mountedTerms), [mountedTerms])

  // Prefetch window layouts only for mounted session tabs (active + bounded LRU) so 25+ open
  // tabs do not trigger an upfront layout request storm or mount unnecessary terminals.
  useEffect(() => {
    for (const termName of mountedTerms) {
      if (nativeIdOf(termName) || preparingSession(termName)) continue
      if (!(termName in sessionLayouts)) void refreshLayoutMenuState(termName)
    }
    setSessionLayouts((prev) => {
      const keys = Object.keys(prev)
      if (keys.every((k) => terms.includes(k))) return prev
      const next: Record<string, SessionWindowsState | null> = {}
      for (const k of keys) if (terms.includes(k)) next[k] = prev[k]
      return next
    })
  }, [mountedTerms, terms, node, lifecycle.value, sessionLayouts, refreshLayoutMenuState, nativeIdOf])

  useEffect(() => {
    if (!active || nativeIdOf(active) || preparingSession(active)) return
    void refreshLayoutMenuState(active)
  }, [active, node, refreshLayoutMenuState, nativeIdOf])
  const openPaneCloseConfirm = async (targetPaneId?: string) => {
    if (!active) return
    try {
      const grid = termRefs.current[active]?.gridSize()
      const qs = grid ? `?cols=${grid.cols}&rows=${grid.rows}` : ''
      const r = await api('GET', `/sessions/${encodeURIComponent(active)}/panes/active${qs}`)
      const p = r.data
      const paneId = targetPaneId || p.paneId
      const rect = splitRefs.current[active]?.paneContainerRect(paneId) || termRefs.current[active]?.paneScreenRect(p)
      if (!rect) { message.error(t('pane.close.locateFailed')); return }
      setPaneCloseError(undefined)
      setPaneCloseTarget({ session: active, paneId, cwd: p.cwd, cmd: p.cmd, panesInWindow: p.panesInWindow, rect })
    } catch {
      message.error(t('pane.close.locateFailed'))
    }
  }
  const runTerminalAction = async (sessionName: string, action: TerminalLayoutAction) => {
    if (action.action === 'close-pane') {
      await openPaneCloseConfirm(action.paneId)
      return
    }
    try {
      const r = await api('POST', `/sessions/${encodeURIComponent(sessionName)}/terminal-action`, action)
      if (r?.data?.windows) {
        setSessionLayouts((prev) => ({ ...prev, [sessionName]: r.data }))
      }
    } catch (e: any) {
      message.error(e.message)
    }
  }
  const confirmPaneClose = async () => {
    if (!paneCloseTarget) return
    setPaneCloseBusy(true)
    try {
      const r = await api('POST', `/sessions/${encodeURIComponent(paneCloseTarget.session)}/panes/${encodeURIComponent(paneCloseTarget.paneId)}/close`, {})
      const closedSession = paneCloseTarget.session
      setPaneCloseTarget(null)
      if (r?.data?.layout?.windows) {
        setSessionLayouts((prev) => ({ ...prev, [closedSession]: r.data.layout }))
      } else {
        void refreshLayoutMenuState(closedSession)
      }
    } catch (e: any) {
      setPaneCloseError(e?.message || t('pane.close.failed'))
    } finally {
      setPaneCloseBusy(false)
    }
  }
  const activeNeedsInput = !!(active && activityMap?.[active]?.waiting)
  const dotOf = (name: string) => {
    if (statusMap[name] === 'exited') return 'var(--text-dimmer)'
    if (activityMap?.[name]?.waiting) return 'var(--warn)'
    if (activityMap?.[name]?.running) return 'var(--ok)'
    if (nativeIdOf(name) || statusMap[name] === 'connected' || agentKinds[name] || claudeMap[name]?.running || codexMap[name]?.running) return 'var(--text-dimmer)'
    // Unmounted background tab that is still live in the shared session overview.
    if (!mountedTermSet.has(name) && activityMap && name in activityMap) return 'var(--text-dimmer)'
    return statusMap[name] === 'connecting' ? 'var(--warn)' : 'var(--danger)'
  }
  const dot = active ? dotOf(active) : 'var(--danger)'
  const visibleSession = sessionVisible && !curFile && active && !preparingSession(active) ? active : null
  const activeIdentity = active ? activityMap?.[active]?.identity : undefined
  const recoveryScreenSnapshot = useSessionScreen(isPhone ? visibleSession : null, { identity: activeIdentity })
  const reconnectFailure = !!visibleSession && codexReconnectFailed(recoveryScreenSnapshot.raw)
  const workspaceState = useWorkspaceStateStore()
  const viewScope = useMemo(() => workspaceState.node(node).child('page', 'terminal'), [workspaceState, node])
  const [globalViewMode, setGlobalViewMode] = useSessionViewMode()
  const [sessionViews, setSessionViews] = useViewState<Partial<Record<string, SessionView>>>('session-views', {}, { scope: viewScope })
  const savedViews = useMemo(() => Object.fromEntries(terms.map(name => [name, readPersisted(sessionViewKey(node, name))])), [node, terms])
  const canShowAntigravity = (name: string) => agentKinds[name] === 'antigravity' && !!antigravityChat?.[name] && !preparingSession(name)
  const chatProbes = { claude: claudeMap, codex: codexMap, opencode: openCodeMap }
  const canShowChat = (name: string, agent: ChatAgent) => {
    if (agent === 'antigravity') return canShowAntigravity(name)
    if (agent === 'mcode') return !!mcodeChat?.[name]
    if (agent === 'pi') return agentKinds[name] === agent
    return chatProbes[agent][name]?.running ?? (isPhone && agentKinds[name] === agent)
  }
  const chatAgentsFor = (name: string) => nativeIdOf(name) || preparingSession(name)
    ? [] : CHAT_AGENTS.filter(agent => canShowChat(name, agent))
  const pickRenderedAgent = (name: string, agents: ChatAgent[], preferred?: string) => {
    if (preferred && CHAT_AGENTS.some(agent => agent === preferred)) {
      const matched = agents.find(agent => agent === preferred)
      if (matched) return matched
    }
    return agents.find(agent => agent === agentKinds[name]) ?? agents[0]
  }
  const selectedChat = (name: string, agents: ChatAgent[]) => {
    if (!agents.length) return undefined
    // 通用渲染模式记忆优先：任一会话切换渲染/终端后，所有会话自动遵循同一偏好，不再逐个开关。
    if (globalViewMode === 'terminal') return undefined
    if (globalViewMode === 'chat') return pickRenderedAgent(name, agents, sessionViews[name] ?? savedViews[name])
    const view = sessionViews[name] ?? savedViews[name]
    if (view === 'terminal') return undefined
    if (CHAT_AGENTS.some(agent => agent === view)) return agents.find(agent => agent === view)
    return isPhone ? pickRenderedAgent(name, agents) : undefined
  }
  const activeChatAgents = active ? chatAgentsFor(active) : []
  const activeChat = active ? selectedChat(active, activeChatAgents) : undefined
  const inChat = !!active && !!(nativeIdOf(active) || activeChat)
  const activeChatViews = active ? activeChatAgents.map(agent => ({
    agent,
    chat: activeChat === agent,
    toggle: () => {
      const view = activeChat === agent ? 'terminal' : agent
      setGlobalViewMode(view === 'terminal' ? 'terminal' : 'chat')
      writePersisted(sessionViewKey(node, active), view)
      setSessionViews(views => ({ ...views, [active]: view }))
    },
  })) : []
  const sendRaw = (s: string) => { if (active) termRefs.current[active]?.send(s, true) } // keepFocus：不抢 xterm 焦点 → 软键盘不收起
  // 滚上去看历史后，输入前需先回到底部。
  // 发送前先回到底部退出 copy-mode，省去手动按「底」。
  const exitCopyMode = () => { if (active) termRefs.current[active]?.toBottom() }
  const tapKey = (seq: string) => { if (isTouch) sendRaw(seq); else sendKey(seq) }

  /**
   * 中断当前会话（^C）。
   *
   * 走 HTTP 注入而不是终端 ws：真要按停的时候人常常不在终端画布上（在对话视图、
   * 或刚从别处切回来 ws 还在重连），ws 那条路那一下就静悄悄地丢了。
   * 只发一次——Claude Code 里短时间连按两次 Ctrl+C 是退出整个 TUI，不是中断。
   */
  const interruptSession = async (name: string) => {
    try {
      await api('POST', `/sessions/${encodeURIComponent(name)}/keys`, { keys: ['C-c'] })
      message.success(t('terminal.interruptSent'))
      return true
    } catch (e: any) { message.error(e.message); return false }
  }
  const interruptActive = () => active && interruptSession(active)
  const noBlur = isTouch ? (e: React.MouseEvent) => e.preventDefault() : undefined        // 点按钮不夺走输入框焦点（软键盘保持）

  // 弹框提醒全局开关
  const [prefsData] = usePreferences()
  const promptOff = !!prefsData.promptPopupOff
  const togglePromptOff = () => savePreferences({ promptPopupOff: !promptOff })

  // 语音开关不再在桌面工具条上（22 设计 §3.3 语音归 composer）；手机「⋯」sheet 里那一行与设置页仍能关掉
  const showVoice = prefsData.showVoiceButton !== false
  const setShowVoice = (v: boolean | ((prev: boolean) => boolean)) => {
    const next = typeof v === 'function' ? v(showVoice) : v
    savePreferences({ showVoiceButton: next })
  }

  // 手机与无右栏时的文件 / Git 二级页开关
  const [showFiles, setShowFiles] = useState(false)
  const [showGit, setShowGit] = useState(false)
  const [cwd, setCwd] = useState('')
  const toggleFiles = () => setShowFiles((s) => !s)
  const toggleGit = () => setShowGit((s) => !s)
  // 稳定引用：这两个回调经 ChatShell 的 context 送到每一条工具行，引用一变整卷对话的 memo 全失效
  const openGitRef = useRef(() => {})
  openGitRef.current = () => { if (onOpenGit) onOpenGit(); else setShowGit(true) }
  const openGitFromChat = useCallback(() => openGitRef.current(), [])
  // 对话页里点工具行的文件路径 → 在文件面板打开（带行号就跳到那一行）。
  // 左侧停靠时 <FileWorkspace> 已挂载在同一页，直接发意图即可开成对话旁边的标签页；
  // 否则先切到文件页再发，跟 ⌘K 搜索结果打开文件是同一条路（见 intents.ts）。
  // 从对话里点 Read/Edit 的文件名。两种停靠各走各的路，**都不离开会话页**：
  //   左停靠：FileWorkspace 分栏 → 开到右栏（side），对话留在左栏
  //   右停靠：右侧「文件管理」抽屉 → 打开抽屉并在里面预览这个文件
  // 之前右停靠走的是 `location.hash = '#/files'`，直接把人跳去文件页——
  // 那正是「点了跑到左边栏去」的由来。
  // 手机同样走右停靠这条：AdaptivePanel 在手机档换成 MobileSubPage（覆盖在会话之上的
  // 全屏二级页，带 ← 和物理返回键），返回就回到原会话原滚动位置——**不是**跳走。
  // 早先这里按 isPhone 把 onOpenFile 置空，结果手机上工具行里的路径根本点不动。
  const [dockFileReq, setDockFileReq] = useState<{ path: string; nonce: number } | null>(null)
  // 请求是一次性的：抽屉一关 <FileBrowser> 就整个卸载，下次点「文件」是全新挂载，
  // 留着的旧请求会被当成新请求重放一遍——于是点「文件」总把上次点开的那个文件又开出来，
  // 换了会话也照开（那是上个会话工作目录里的文件）。开完就丢，关抽屉/换会话时清干净。
  useEffect(() => { if (!showFiles) setDockFileReq(null) }, [showFiles])
  useEffect(() => { setDockFileReq(null) }, [active])
  const openFileRef = useRef<(path: string, line?: number) => void>(() => {})
  openFileRef.current = (path, line) => {
    if (onOpenFile) { onOpenFile(path, line); return }
    setShowFiles(true)
    setDockFileReq((prev) => ({ path, nonce: (prev?.nonce || 0) + 1 }))
  }
  const openFileFromChat = useCallback((path: string, line?: number) => openFileRef.current(path, line), [])


  const activeTabRef = useRef<HTMLSpanElement | null>(null)
  const {
    ref: tabScrollRef,
    fadeL,
    fadeR,
    syncFade,
    scrollTabs,
    onWheel: onTabWheel,
  } = useTabStripScroll({
    activeKey: `${activePage || ''}:${activeFile || ''}:${active || ''}`,
    activeRef: activeTabRef,
    syncKey: `${terms.length}:${pageTabs?.length || 0}:${ungroupedFiles.length}:${tabBarHost ? 1 : 0}`,
  })

  // 标签拖拽排序（14 §7.1）：dragTab / dropAt 只用来画反馈（半透明 + 插入线），
  // 落点判定全部走事件本身，见下面两个 helper。
  // 手机：左边缘右滑收起会话页，右边缘左滑翻到「改动」面（24 稿 §5 会话页两面）
  const phoneRootRef = useRef<HTMLDivElement>(null)
  useEdgeSwipe(phoneRootRef, { enabled: isPhone, onBack: onCollapse, onForward: () => openGitRef.current?.() })
  const ws = prefsData.workspace
  const [typing, setTyping] = useState(false)
  // 快捷键条的两侧渐隐：和标签条同一套做法（溢出时才提示"这边还有"）
  const keyRowRef = useRef<HTMLDivElement>(null)
  const [keyFadeL, setKeyFadeL] = useState(false)
  const [keyFadeR, setKeyFadeR] = useState(false)
  const syncKeyFade = useCallback(() => {
    const el = keyRowRef.current
    if (!el) return
    setKeyFadeL(el.scrollLeft > 2)
    setKeyFadeR(el.scrollLeft + el.clientWidth < el.scrollWidth - 2)
  }, [])
  const [switchOpen, setSwitchOpen] = useState(false)
  const [moreSheet, setMoreSheet] = useState(false)
  const [processSession, setProcessSession] = useState<string | null>(null)
  const [recoveryOpen, setRecoveryOpen] = useState(false)
  const [recoverySession, setRecoverySession] = useState('')
  const [recoveryScreen, setRecoveryScreen] = useState('')
  const [recoveryCommand, setRecoveryCommand] = useState('codex resume --last')
  const [recoveryCopied, setRecoveryCopied] = useState(false)
  const [recoveryCopyFailed, setRecoveryCopyFailed] = useState(false)
  const [recoveryInterrupted, setRecoveryInterrupted] = useState(false)
  const recoveryActionBusy = useRef(false)
  const recoveryCaptureSeq = useRef(0)
  useEffect(() => { recoveryCaptureSeq.current++; setRecoveryOpen(false) }, [active, activeIdentity, node])
  const openRecovery = async () => {
    if (!active) return
    const name = active
    const seq = ++recoveryCaptureSeq.current
    setMoreSheet(false)
    setRecoveryOpen(true)
    setRecoverySession(name)
    setRecoveryScreen('')
    setRecoveryCommand(codexResumeCommand(codexMap[name]?.file))
    setRecoveryCopied(false)
    setRecoveryCopyFailed(false)
    setRecoveryInterrupted(false)
    const [screen, codex] = await Promise.allSettled([
      readSessionScreen(name, node, activeIdentity),
      api('GET', `/sessions/${encodeURIComponent(name)}/codex`),
    ])
    if (seq !== recoveryCaptureSeq.current || currentNodeId() !== node) return
    if (screen.status === 'fulfilled') setRecoveryScreen(screen.value || '')
    else { setRecoveryCopyFailed(true); message.error(screen.reason.message) }
    if (codex.status === 'fulfilled') setRecoveryCommand(codexResumeCommand(codex.value.data?.file || codexMap[name]?.file))
  }
  const copyRecoveryScreen = async () => {
    if (!recoveryScreen) { message.error(t('terminal.recoveryCaptureFailed')); return }
    try {
      await navigator.clipboard.writeText(recoveryScreen)
      setRecoveryCopied(true)
      message.success(t('terminal.recoveryCopied'))
    } catch { setRecoveryCopyFailed(true); message.error(t('terminal.recoveryCopyFailed')) }
  }
  const interruptRecovery = async () => {
    if (!recoveryCopied) { message.warning(t('terminal.recoveryBackupFirst')); return }
    if (!recoverySession || recoveryInterrupted || recoveryActionBusy.current) return
    recoveryActionBusy.current = true
    try {
      if (await interruptSession(recoverySession)) setRecoveryInterrupted(true)
    } finally { recoveryActionBusy.current = false }
  }
  const resumeCodex = async () => {
    if (!recoverySession || recoveryActionBusy.current) return
    recoveryActionBusy.current = true
    try {
      const r = await api('GET', '/sessions/agents')
      if (r.data?.[recoverySession]) { message.warning(t('terminal.recoveryStillRunning')); return }
      await api('POST', `/sessions/${encodeURIComponent(recoverySession)}/type`, { text: recoveryCommand })
      await api('POST', `/sessions/${encodeURIComponent(recoverySession)}/keys`, { keys: ['Enter'] })
      setRecoveryOpen(false)
      message.success(t('terminal.recoveryResuming'))
    } catch (e: any) { message.error(e.message) }
    finally { recoveryActionBusy.current = false }
  }
  const [dragTab, setDragTab] = useState<string | null>(null)
  const [dropAt, setDropAt] = useState<number | null>(null)
  // 自定义 MIME：文件区/终端的拖放判定按 type 分流，共用 text/plain 会被它们当路径接走
  const isTabDrag = (e: React.DragEvent) => e.dataTransfer.types.includes('application/x-tt-tab')
  // 会话拖到标签上（21 设计）：不建链路、不留台账，只往**这个**会话里注一段话，
  // 告诉它旁边那个是谁、怎么用 roami session send 跟它说话。剩下的交给大模型自己安排。
  const isSessionDrag = (e: React.DragEvent) => e.dataTransfer.types.includes(SESSION_MIME)
  const [dropPeer, setDropPeer] = useState('')
  const introduce = async (e: React.DragEvent, target: string) => {
    const src = readDrag(e.dataTransfer)
    const v = canDrop(src, {
      id: target, node: currentNodeId() || '',
      hasAgent: !!(nativeIdOf(target) || agentKinds[target] || claudeMap[target]?.running || codexMap[target]?.running),
    })
    if (!src) return
    if (!v.ok) {
      // 跨机说清楚原因：roami session send 走本机终端宿主，静默失败会让 Agent 拿到
      // 一句「会话不存在」然后开始瞎猜
      if (v.why === 'cross') message.warning(t('pair.crossNode', { name: src.label || src.id }))
      // 落进普通 shell 会把介绍词的每一行当命令跑掉（真机撞出来的）
      if (v.why === 'noagent') message.warning(t('pair.noAgent', { name: sessionDisplay(target) }))
      return
    }
    try {
      await sendSessionPrompt(target, buildIntro(src, target, t, location.origin))
      message.success(t('pair.sent', { name: sessionDisplay(target), peer: src.label || src.id }))
    } catch (err: any) { message.error(err.message) }
  }
  /** 落在标签右半边 = 插到它后面 */
  const dropIndexAt = (e: React.DragEvent, i: number) => {
    const b = e.currentTarget.getBoundingClientRect()
    return e.clientX > b.left + b.width / 2 ? i + 1 : i
  }

  // 从文件/Git 面板把文件拖到终端 → 插入为 @绝对路径。
  const [dragOver, setDragOver] = useState(false)
  usePageEffect(() => {
    const clear = () => setDragOver(false)
    document.addEventListener('dragend', clear)
    document.addEventListener('drop', clear, true)
    return () => { document.removeEventListener('dragend', clear); document.removeEventListener('drop', clear, true) }
  }, [])
  // 拖拽载荷就是文件绝对路径，原样作为 @mention（不转相对路径）。
  const toMention = (raw: string) => {
    const p = raw.trim()
    return atPath(p)
  }
  const readDropPath = (e: React.DragEvent) =>
    e.dataTransfer.getData('application/x-ttmux-path') || e.dataTransfer.getData('text/plain') || ''
  const isPathDrag = (e: React.DragEvent) => e.dataTransfer.types.includes('application/x-ttmux-path')
  // 系统文件拖入（非内部路径拖拽）：types 含 'Files'。不接住的话浏览器会把文件当新标签打开。
  const isFileDrag = (e: React.DragEvent) => e.dataTransfer.types.includes('Files')
  const allowPathDrop = (e: React.DragEvent) => {
    if (!isPathDrag(e)) return
    e.preventDefault()
    e.dataTransfer.dropEffect = 'copy'
  }
  // 落点是否在终端区右半 → 让给 FileWorkspace 做分栏（VSCode 式：右半区拆栏，左/中区注入@）。
  const inTermSplitZone = (e: React.DragEvent) => {
    const r = e.currentTarget.getBoundingClientRect()
    return e.clientX > r.left + r.width / 2
  }
  // 从系统拖入真实文件：上传后把绝对路径以 @ 注入当前会话（等同 Ctrl+V 粘图）。
  // 图片走 /tmp（不污染工作目录），其余文件走会话工作目录。
  const onTermFileDrop = async (e: React.DragEvent) => {
    const files = Array.from(e.dataTransfer.files || [])
    if (!files.length || !active) return
    const imgs = files.filter((f) => f.type.startsWith('image/'))
    const rest = files.filter((f) => !f.type.startsWith('image/'))
    const saved: string[] = []
    try {
      if (imgs.length) saved.push(...(await upload('/tmp', imgs)).saved)
      if (rest.length) {
        if (!cwd) { message.error(t('chat.cwdMissing')) }
        else saved.push(...(await upload(cwd, rest)).saved)
      }
    } catch (err: any) { message.error(t('terminal.imageUploadFailed', { message: err.message })); return }
    if (!saved.length) return
    exitCopyMode()
    termRefs.current[active]?.send(atPaths(saved), true)
  }
  // 拖到终端区：直接把 @路径 送进当前会话（claude/codex TUI 或 shell 提示符的光标处）。
  const onTermDrop = (e: React.DragEvent) => {
    if (isSessionDrag(e)) { // 拖到画面上 = 说给当前会话听
      e.preventDefault(); e.stopPropagation(); setDragOver(false)
      if (active) void introduce(e, active)
      return
    }
    if (isFileDrag(e) && e.dataTransfer.files?.length) { // 系统文件：上传并注入（无视左右半区，不做分栏）
      e.preventDefault(); e.stopPropagation(); setDragOver(false)
      onTermFileDrop(e)
      return
    }
    if (!isPathDrag(e)) return
    if (inTermSplitZone(e)) { setDragOver(false); return } // 右半区：不拦截，冒泡给 FileWorkspace 分栏
    e.preventDefault()
    e.stopPropagation() // 左/中区：拖到终端=注入@，不冒泡到分栏
    setDragOver(false)
    const mention = toMention(readDropPath(e))
    if (!mention || !active) return
    const dropPaneId = (e.target as HTMLElement | null)?.closest?.('[data-pane-id]')?.getAttribute('data-pane-id') || undefined
    if (dropPaneId && splitRefs.current[active]?.sendToPane(dropPaneId, mention + ' ', true)) {
      return
    }
    // 分窗(split pane)时：先按落点坐标激活对应 pane，@路径才会注入到拖放的那个窗格。
    termRefs.current[active]?.selectPaneAt(e.clientX, e.clientY)
    exitCopyMode()
    termRefs.current[active]?.send(mention + ' ', true)
  }
  const [ctx, setCtx] = useState<{ x: number; y: number; session: string; selection: string; paneId?: string } | null>(null)
  const [pasteOpen, setPasteOpen] = useState(false)
  const [pasteSession, setPasteSession] = useState('')
  const [pasteText, setPasteText] = useState('')
  const [renameSession, setRenameSession] = useState<string | null>(null)
  const knownDirectory = visibleSession ? claudeMap[visibleSession]?.dir || codexMap[visibleSession]?.dir || openCodeMap[visibleSession]?.dir : undefined
  const visiblePreparing = !!visibleSession && preparingSession(visibleSession)
  usePageEffect(() => {
    if (!visibleSession || visiblePreparing) return
    if (knownDirectory) { setCwd(knownDirectory); return }
    setCwd('')
    const controller = new AbortController()
    const nativeId = nativeIdOf(visibleSession)
    api('GET', nativeId ? `/agent/native-sessions/${encodeURIComponent(nativeId)}` : `/sessions/${encodeURIComponent(visibleSession)}/cwd`, undefined, { signal: controller.signal })
      .then(r => { if (!controller.signal.aborted) setCwd(r.data?.directory || r.data?.dir || '') }).catch(() => {})
    return () => controller.abort()
  }, [visibleSession, visiblePreparing, knownDirectory, node])

  useEffect(() => {
    syncKeyFade()
    const el = keyRowRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(syncKeyFade)
    ro.observe(el)
    return () => ro.disconnect()
  }, [syncKeyFade, typing, inChat])

  // 软键盘开合会改可视高度，但 xterm 不会自己重算行数——不重新 fit 就会出现
  // 「PTY 以为还有 25 行、实际只画得下 7 行」的错位，表现为花屏。等一帧让布局落定再量。
  const kb = useLayout().keyboard
  useEffect(() => {
    if (!active) return
    const id = requestAnimationFrame(() => termRefs.current[active]?.fit())
    return () => cancelAnimationFrame(id)
  }, [kb, active, typing])

  const sendPaste = (session: string, text: string) => {
    if (!text) return
    termRefs.current[session]?.send(text.replace(/\r\n/g, '\n'), true)
  }
  const openManualPaste = (session: string) => {
    setPasteSession(session)
    setPasteText('')
    setPasteOpen(true)
  }
  /**
   * 粘贴图片：**先把 @路径 敲进去，再后台上传**。
   *
   * 反过来（await upload 之后再敲）会吞掉用户的输入：上传要几百毫秒到几秒，
   * 而用户按完 Ctrl+V 就以为贴好了、立刻接着打字——那些字符实时进了 pty，
   * 等上传回来，@路径 插在**光标当前位置**，正好戳进已经打了一半的句子中间。
   * 用户看到的就是「后半段文字被淹没」。
   *
   * 路径能提前算出来，靠的是文件名里那截随机串（见 makeClipboardImageFile）：
   * 后端 uniquePath 只在重名时才改名，不重名就原样落盘。
   * 万一真撞了名，下面会拿实际路径和预敲的比一次，不一致就明说。
   */
  const pasteImage = async (session: string, rawFiles: File[]) => {
    const files = rawFiles.map((f, i) => makeClipboardImageFile(f, f.type, i))
    const expected = files.map((f) => uploadedPathOf('/tmp', f))
    // 末尾补一个空格：紧接着打字时不会和路径粘成一坨。
    sendPaste(session, atPaths(expected))
    message.loading({ content: t('terminal.imageUploading'), key: 'img-paste', duration: 0 })
    try {
      const res = await upload('/tmp', files)
      const saved: string[] = res.saved || []
      const drifted = saved.filter((p, i) => p !== expected[i])
      if (drifted.length) {
        // 极罕见（撞名了）。不去改终端里已经敲下的字——那要靠退格删，
        // 而用户这会儿多半已经在上面接着打了。老实报出真实路径，让用户自己改。
        message.warning({
          content: t('terminal.imagePathDrifted', { paths: drifted.join(' ') }),
          key: 'img-paste', duration: 8,
        })
        return
      }
      message.success({ content: t('terminal.imagePasted', { count: files.length }), key: 'img-paste' })
    } catch (e: any) {
      // 路径已经敲进去了但文件没上去，必须说清楚，否则用户会对着一个不存在的
      // 路径按回车，然后困惑于 agent 说找不到文件。
      message.error({ content: t('terminal.imageUploadFailed', { message: e.message }), key: 'img-paste', duration: 8 })
    }
  }
  const pasteClipboard = async (session: string) => {
    try {
      if (navigator.clipboard?.read) {
        try {
          const items = await navigator.clipboard.read()
          const imageFiles: File[] = []
          let text = ''
          for (const item of items) {
            for (const type of item.types) {
              if (type.startsWith('image/')) {
                // 同一张图多种 MIME 只取一张，避免重复上传出现两次 @路径
                if (!imageFiles.length) { const blob = await item.getType(type); imageFiles.push(new File([blob], 'image', { type })) }
              } else if (type === 'text/plain') {
                text = await (await item.getType(type)).text()
              }
            }
          }
          if (imageFiles.length > 0) { pasteImage(session, imageFiles); return }
          if (text) { sendPaste(session, text); return }
        } catch { /* clipboard.read() failed — fall through to readText */ }
      }
      const text = await navigator.clipboard.readText()
      if (text) sendPaste(session, text)
      else openManualPaste(session)
    } catch {
      openManualPaste(session)
    }
  }
  const selText = ctx?.selection?.trim() || ''
  const selPreview = selText.replace(/\s+/g, ' ').slice(0, 28)
  const copyLabel = selText ? (
    <span style={{ display: 'inline-flex', alignItems: 'baseline', gap: 8 }}>
      <span style={{ fontWeight: 600 }}>{t('terminal.copySelected')}</span>
      <span style={{ color: 'var(--text-dimmer)', fontSize: 12, maxWidth: 180, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
        “{selPreview}{selText.length > selPreview.length ? '…' : ''}”
      </span>
    </span>
  ) : undefined
  const ctxItems = ctx ? buildTerminalContextMenu(t, { copyLabel }) : []
  const onCtxClick = ({ key }: { key: string }) => {
    if (!ctx) return
    const h = termRefs.current[ctx.session]
    if (key === 'copy') { copyText(ctx.selection); message.success(t('common.copied')); h?.clearSelection() }
    else if (key === 'select-all') h?.selectAll()
    else if (key === 'paste') pasteClipboard(ctx.session)
    else if (key === 'redraw') h?.redraw()
    else if (key === 'reconnect') h?.reconnect()
    else {
      const action = parseTerminalLayoutMenuKey(key)
      if (action) {
        if (ctx.paneId && (action.action === 'split-right' || action.action === 'split-down' || action.action === 'close-pane')) {
          void runTerminalAction(ctx.session, { ...action, paneId: ctx.paneId })
        } else {
          void runTerminalAction(ctx.session, action)
        }
      }
    }
    setCtx(null)
  }
  if (terms.length === 0 && !pageTabs?.length && !fileTabs?.length) {
    return (
      <div style={{ flex: 1, display: 'grid', placeItems: 'center', color: 'var(--text-dim)' }}>
        <div style={{ textAlign: 'center' }}>
          <div style={{ display: 'flex', justifyContent: 'center', color: 'var(--text-dimmer)' }}><TerminalIcon size={40} /></div>
          <div>{t('terminal.openHint', { terminal: t('common.terminal') })}</div>
        </div>
      </div>
    )
  }

  // ── 会话（终端）各部件抽成局部 JSX：左侧停靠走 <FileWorkspace> 的槽位，右侧抽屉走原地布局，二者共用同一份 ──
  // 标签条是单行横向滑动：窄栏/手机上开的会话一多，当前标签就滑出视口了 → 切换后把它带回来。
  // Agent 正在工作时仍可通过聊天继续交互；此时终端 WS 断开不代表会话不可用。
  const statusDot = (color: string, size = 7) => (
    <i style={{ width: size, height: size, borderRadius: '50%', flex: `0 0 ${size}px`, background: color, boxShadow: `0 0 0 3px ${color}26` }} />
  )
  // 标签内的会话标记：官方品牌标，跟状态点同一行且同一光学尺寸（颜色由标自己带，见 AgentLogo）
  const agentMarks = (name: string, fallback = <TerminalIcon size={13} />) => {
    const kind = nativeIdOf(name) ? 'native' : agentKinds[name] || (claudeMap[name]?.running ? 'claude' : codexMap[name]?.running ? 'codex' : undefined)
    return kind ? <span title={agentName(kind)} style={{ display: 'inline-flex' }}><AgentLogo kind={kind} /></span> : fallback
  }
  const fileName = (path: string) => path.split('/').pop() || path
  const renderFileTab = (file: FileTab, selected: boolean, owner?: string) => {
    const id = `file:${file.path}`
    const name = fileName(file.path)
    const siblings = owner ? contentFiles : ungroupedFiles
    const duplicateName = siblings.some(other => other.path !== file.path && fileName(other.path) === name)
    const pinned = pinnedTabIds.has(id)
    const dirty = dirtyFiles.has(file.path)
    return <TabContextMenu key={id} menu={tabMenu(id, () => closeFile(file.path), owner ? contentFileIds : topTabIds)}>
      <span ref={!owner && selected ? activeTabRef : undefined}
        style={{ order: pinned ? 0 : 1 }}
        className={`tt-tab tt-tab-file tt-tab-page${selected ? ' on' : ''}${pinned ? ' pinned' : ''}${file.preview ? ' prev' : ''}`}>
        <button type="button" className="tt-tab-page-open" aria-current={selected ? 'page' : undefined}
          aria-label={duplicateName ? file.path : name} title={file.path}
          onClick={() => onFileTab?.(file.path, owner)} onDoubleClick={() => onPinFile?.(file.path)}>
          <span className="tt-tab-fi"><FileTypeIcon name={name} /></span>
          <span className="tt-tab-nm">{name}{duplicateName && <span className="tt-file-tab-directory"> {file.path.slice(0, -(name.length + 1))}</span>}</span>
        </button>
        <button type="button" className="tt-x" aria-label={t('tabs.closeFile', { name: duplicateName ? file.path : name })}
          title={dirty ? t('file.unsaved') : t('tabs.closeFile', { name })} onClick={() => closeFile(file.path)}>
          {dirty ? <span className="tt-tab-dirty" role="img" aria-label={t('file.unsaved')} /> : TI.close}
        </button>
      </span>
    </TabContextMenu>
  }
  const changeFileMode = (mode: FileTabMode) => onFileMode?.(curFile, mode)
  const contentSessionKindLabel = contentSession
    ? t(nativeIdOf(contentSession) || agentKinds[contentSession] || claudeMap[contentSession]?.running || codexMap[contentSession]?.running || openCodeMap[contentSession]?.running
      ? 'tabs.conversation' : 'tabs.session')
    : ''
  const contentTabs = contentSession && contentFiles.length > 0 && (
    <SessionContentTabs name={sessionLabel(contentSession) || contentSession} selected={curFile}
      count={contentFiles.length + 1}
      overflowMenu={{
        selectedKeys: [curFile ? 'file:' + curFile : 'session:' + contentSession],
        items: [
          {
            key: 'session:' + contentSession,
            icon: agentMarks(contentSession, <RoamiLogo />),
            label: contentSessionKindLabel,
            onClick: () => setActive(contentSession),
          },
          {
            type: 'group' as const,
            key: 'g-content-file',
            label: t('tabs.allFiles'),
            children: contentFiles.map((f) => {
              const nm = fileName(f.path)
              const duplicate = contentFiles.some(other => other.path !== f.path && fileName(other.path) === nm)
              return {
                key: 'file:' + f.path,
                icon: <FileTypeIcon name={nm} />,
                label: <span className="tt-tabmenu-row" title={f.path}>
                  <span className="nm">{nm}{duplicate && <span className="tt-file-tab-directory"> {f.path.slice(0, -(nm.length + 1))}</span>}</span>
                  <button type="button" className="tt-x" aria-label={t('tabs.closeFile', { name: duplicate ? f.path : nm })} title={t('tabs.closeFile', { name: nm })}
                    onClick={(e) => { e.stopPropagation(); closeFile(f.path) }}>{TI.close}</button>
                </span>,
                onClick: () => onFileTab?.(f.path, contentSession),
              }
            }),
          },
        ],
      }}
      actions={currentFile && <FileModeButtons path={curFile} mode={currentFile.mode} onMode={changeFileMode} />}>
      <span className={`tt-tab tt-tab-page tt-content-session${curFile ? '' : ' on'}`}>
        <button type="button" className="tt-tab-page-open" aria-current={curFile ? undefined : 'page'}
          onClick={() => setActive(contentSession)}>
          {agentMarks(contentSession, <RoamiLogo />)}
          {contentSessionKindLabel}
        </button>
      </span>
      {contentFiles.map(file => renderFileTab(file, file.path === curFile, contentSession))}
    </SessionContentTabs>
  )
  // 标签条：左侧「收起」固定不滚，标签区独立横滚（14 §7.1）。
  // 收起按钮原来跟着标签一起滚，会话一多它就滑出视口——那是常驻动作，不该跟着内容跑。
  const tabStrip = (
    <div className="tt-tabs-wrap">
      {tabLead}
      {onCollapse && (
        <div className="tt-tabs-lead">
          <TBtn icon={TI.collapse} label={t('common.collapse')} onClick={onCollapse} />
          <span className="tt-sep" />
        </div>
      )}
      {fadeL && (
        <button type="button" className="tt-tabs-nav" aria-label={t('tabs.scrollLeft')} title={t('tabs.scrollLeft')}
          onClick={() => scrollTabs(-1)}><ChevronLeft size={15} /></button>
      )}
      <div className="tt-tabs" ref={tabScrollRef} data-l={fadeL ? '1' : undefined} data-r={fadeR ? '1' : undefined}
        onScroll={syncFade} onWheel={onTabWheel}>
        {(pageTabs || []).map((page) => (
          <TabContextMenu key={'page:' + page.key}
            menu={tabMenu(`page:${page.key}`, () => onClosePage?.(page.key))}>
          <span ref={activePage === page.key ? activeTabRef : undefined}
            style={{ order: pinnedTabIds.has(`page:${page.key}`) ? 0 : 1 }}
            className={`tt-tab tt-tab-page${activePage === page.key ? ' on' : ''}${pinnedTabIds.has(`page:${page.key}`) ? ' pinned' : ''}`}>
            <button type="button" className="tt-tab-page-open" onClick={() => onPageTab?.(page.key)}
              aria-current={activePage === page.key ? 'page' : undefined} title={page.label}>
              <span className="tt-tab-page-icon">{page.icon}</span><span className="tt-tab-nm">{page.label}</span>
            </button>
            <button type="button" className="tt-x" aria-label={t('common.close')} title={t('common.close')}
              onClick={() => onClosePage?.(page.key)}>{TI.close}</button>
          </span></TabContextMenu>
        ))}
        {tabs.map((termName, i) => {
          const on = !activePage && (curFile ? termName === contentSession : termName === active)
          const waiting = activityMap?.[termName]?.waiting
          const proj = sessionProject(termName)
          // 分支进 Tooltip，不占标签宽度（14 §6.3.2）
          const tip = [proj && proj.name, sessionDisplay(termName), proj?.branch]
            .filter(Boolean).join(' · ')
          const tab = (
            <span key={termName} ref={on ? activeTabRef : undefined}
              className={`tt-tab tt-tab-session${on ? ' on' : ''}${pinnedTabIds.has(`term:${termName}`) ? ' pinned' : ''}${dragTab === termName ? ' dragging' : ''}${dropAt === i ? ' dropL' : ''}${dropPeer === termName ? ' dropPeer' : ''}`}
              style={{ order: pinnedTabIds.has(`term:${termName}`) ? 0 : 1 }}
              title={tip}
              draggable={!!onReorder}
              onDragStart={(e) => {
                // 自定义 MIME：文件区/终端的拖放判定按 type 分流，用通用 text/plain
                // 会被它们当成路径拖拽接走（见 isPathDrag）
                e.dataTransfer.setData('application/x-tt-tab', String(i))
                e.dataTransfer.effectAllowed = 'move'
                setDragTab(termName)
              }}
              onDragOver={(e) => {
                if (isSessionDrag(e)) {
                  // dragover 里读不到 dataTransfer 的内容（浏览器只在 drop 时给），
                  // 所以这里只按「目标有没有 Agent」决定亮不亮；剩下的判定落在 drop
                  const ok = !!(agentKinds[termName] || claudeMap[termName]?.running || codexMap[termName]?.running)
                  e.preventDefault(); e.stopPropagation()
                  // **一律 copy**：dropEffect='none' 会让浏览器干脆不投递 drop 事件，
                  // 于是「不接」变成静默失败，人连原因都看不到。接住再解释。
                  e.dataTransfer.dropEffect = 'copy'
                  setDropPeer(ok ? termName : '') // 高亮只给接得住的
                  return
                }
                if (!isTabDrag(e)) return
                e.preventDefault(); e.stopPropagation()
                e.dataTransfer.dropEffect = 'move'
                setDropAt(dropIndexAt(e, i))
              }}
              onDragLeave={() => setDropPeer((cur) => (cur === termName ? '' : cur))}
              onDrop={(e) => {
                if (isSessionDrag(e)) {
                  e.preventDefault(); e.stopPropagation()
                  setDropPeer('')
                  void introduce(e, termName)
                  return
                }
                if (!isTabDrag(e)) return
                e.preventDefault(); e.stopPropagation()
                // 源标签从 dataTransfer 读，不从 dragTab 状态读：状态只用来画拖拽反馈，
                // 落点判定必须只依赖事件本身，否则 setState 还没刷新时这一拖就静默丢了
                const from = Number(e.dataTransfer.getData('application/x-tt-tab'))
                const name = tabs[from]
                if (name) onReorder?.(name, dropIndexAt(e, i))
                setDragTab(null); setDropAt(null)
              }}
              onDragEnd={() => { setDragTab(null); setDropAt(null); setDropPeer('') }}>
              <button type="button" className="tt-tab-session-open"
                aria-label={t('tabs.openSession', { name: sessionLabel(termName) || termName })}
                aria-current={on ? 'page' : undefined} onClick={() => setActive(termName)}>
                {statusDot(dotOf(termName))}
                {waiting && <span className="tt-wait" title={t('prompt.confirmRequired')}>{t('session.waiting')}</span>}
                {agentMarks(termName)}<TabName name={termName} />
              </button>
              <button type="button" className="tt-x" aria-label={t('common.close')} title={t('common.close')}
                onClick={(e) => { e.stopPropagation(); closeTerm(termName) }}>{TI.close}</button>
            </span>
          )
          // 右键菜单：标签是跨页常驻的，「这个会话是哪来的」得有个地方能问（14 §6.3.4）
          return (
            <TabContextMenu key={termName} menu={{ onClick: ({ domEvent }) => domEvent.stopPropagation(), items: [
              ...(proj ? [{ key: 'proj', label: t('terminal.openOwnerProject', { name: proj.name }),
                onClick: () => { location.hash = '#/projects/' + encodeURIComponent(proj.key) } }] : []),
              { key: 'newtab', label: t('terminal.openInNewTabTitle'),
                onClick: () => window.open(`/#/term/${encodeURIComponent(termName)}`, '_blank') },
              { type: 'divider' as const },
              ...tabMenu(`term:${termName}`, () => closeTerm(termName)).items,
            ] }}>{tab}</TabContextMenu>
          )
        })}
        {/* 没有可见会话的文件保留独立入口，避免收起最后一个会话后文件失联。 */}
        {ungroupedFiles.map(file => renderFileTab(file, !activePage && curFile === file.path))}
        {/* 拖到最右侧：最后一个标签的右半边已经给出 i+1，这里只补"空白区也能落" */}
        {dragTab && (
          <span className="tt-tab-tail" style={{ order: 2 }}
            onDragOver={(e) => { if (!isTabDrag(e)) return; e.preventDefault(); setDropAt(tabs.length) }}
            onDrop={(e) => {
              if (!isTabDrag(e)) return
              e.preventDefault()
              const name = tabs[Number(e.dataTransfer.getData('application/x-tt-tab'))]
              if (name) onReorder?.(name, tabs.length)
              setDragTab(null); setDropAt(null)
            }} />
        )}
      </div>
      {fadeR && (
        <button type="button" className="tt-tabs-nav" aria-label={t('tabs.scrollRight')} title={t('tabs.scrollRight')}
          onClick={() => scrollTabs(1)}><ChevronRight size={15} /></button>
      )}
      {/* 开得多到一条装不下时，给一份清单：翻页钮是「往那边看看」，清单是「直接去那一个」。
          一屏 8–10 行，比横着翻快一个数量级——标签条本身再怎么滑，也只能同时露出两三枚。 */}
      {(fadeL || fadeR) && (
        <Dropdown trigger={['click']} placement="bottomRight" menu={{
          selectedKeys: [activePage ? 'page:' + activePage : curFile && !contentSession ? 'file:' + curFile : 'term:' + (contentSession || active)],
          items: [
            ...((pageTabs || []).length ? [{ type: 'group' as const, key: 'g-page', label: t('workspace.groupPages'),
              children: (pageTabs || []).map((page) => ({
                key: 'page:' + page.key, icon: page.icon, label: page.label,
                onClick: () => onPageTab?.(page.key),
              })) }] : []),
            ...(tabs.length ? [{ type: 'group' as const, key: 'g-term', label: t('tabs.allSessions'),
              children: tabs.map((n) => ({
                key: 'term:' + n,
                icon: nativeIdOf(n) ? <AgentLogo kind="native" size={13} /> : agentKinds[n] ? <AgentLogo kind={agentKinds[n]} size={13} /> : claudeMap[n]?.running ? <AgentLogo kind="claude" size={13} /> : codexMap[n]?.running ? <AgentLogo kind="codex" size={13} /> : <TerminalIcon size={13} />,
                label: <span className="tt-tabmenu-row"><span className="nm">{sessionDisplay(n) || n}</span>
                  <button type="button" className="tt-x" aria-label={t('common.close')} title={t('common.close')} onClick={(e) => { e.stopPropagation(); closeTerm(n) }}>{TI.close}</button></span>,
                onClick: () => setActive(n),
              })) }] : []),
            ...(ungroupedFiles.length ? [{ type: 'group' as const, key: 'g-file', label: t('tabs.allFiles'),
              children: ungroupedFiles.map((f) => ({
                key: 'file:' + f.path,
                icon: <FileTypeIcon name={f.path.split('/').pop() || f.path} />,
                label: <span className="tt-tabmenu-row" title={f.path}><span className="nm">{f.path.split('/').pop() || f.path}</span>
                  <button type="button" className="tt-x" aria-label={t('common.close')} title={t('common.close')} onClick={(e) => { e.stopPropagation(); closeFile(f.path) }}>{TI.close}</button></span>,
                onClick: () => onFileTab?.(f.path),
              })) }] : []),
          ],
        }}>
          <button type="button" className="tt-tabs-nav wide" aria-label={t('tabs.all')} title={t('tabs.all')}>
            <TabsIcon size={15} /><b>{topTabIds.length}</b>
          </button>
        </Dropdown>
      )}
      {(onNew || tabEnd || inspector) && (
        <div className="tt-tabs-end">
          {onNew && (
            <Dropdown trigger={['click']} placement="bottomRight" menu={{ items: [{
              type: 'group' as const, label: onNew.taskLabel ? t('tabs.newInTask', { task: onNew.taskLabel }) : t('tabs.newHere'),
              children: [
                { key: 'terminal', icon: <TerminalIcon size={14} />, label: t('tabs.newTerminal'), onClick: onNew.terminal },
                ...registeredAgents.map(agent => ({ key: agent.kind, icon: <AgentLogo kind={agent.kind} size={14} />, label: agent.interactive ? agent.displayName : t('capabilities.agents.taskOnly', { name: agent.displayName }), disabled: !agent.interactive, onClick: () => onNew.agent(agent.kind) })),
              ],
            }] }}>
              <button type="button" className="tt-tbtn" title={t('tabs.new')}>
                <PlusIcon size={13} /><span>{t('tabs.new')}</span>
                <span style={{ color: 'var(--text-dimmer)', display: 'inline-flex' }}><ChevronDown size={11} /></span>
              </button>
            </Dropdown>
          )}
          {tabEnd}
          {inspector && (
            <button type="button" className={`tt-tbtn ico${inspector.open ? ' on' : ''}`} onClick={inspector.toggle}
              aria-label={t('inspector.toggle')} title={t('inspector.toggle')} aria-pressed={inspector.open}>
              <PanelRightIcon size={15} />
            </button>
          )}
        </div>
      )}
    </div>
  )
  // 切换对话、终端或文件时保持同一条手机顶栏。
  const phoneChrome = isPhone ? (
    <>
      <div className="tt-sesshead">
        <button type="button" className="ic" aria-label={t(curFile && onReturnToSession ? 'tabs.returnToSession' : 'common.collapse')} onClick={curFile && onReturnToSession ? onReturnToSession : onCollapse}>
          {TI.back}
        </button>
        <div className="tt-mobile-session-group">
          <button type="button" className="tt-mobile-session-open"
            disabled={!active} aria-label={t('tabs.openSession', { name: islandTitle || '' })} onClick={() => active && setActive(active)}>
            {active && agentMarks(active)}
            <span className="tt-island-label"><span className="island-title">{islandTitle || curFile.split('/').pop()}</span>
              {(islandDetail || activeNeedsInput) && <span className="project-row">{islandDetail && <span className="project-name">{islandDetail}</span>}{activeNeedsInput && <span className="island-status">{t('session.waiting')}</span>}</span>}
            </span>
          </button>
        </div>
        <div className="actions">
          <button type="button" className="ic" aria-label={t('mobile.switchSession')} onClick={() => setSwitchOpen(true)}><TabsIcon size={18} /></button>
          <button type="button" className="ic" aria-label={t('common.more')} onClick={() => setMoreSheet(true)}>
            {TI.dots}
          </button>
        </div>
      </div>
      <MobileSessionSwitch terms={terms} open={switchOpen} onClose={() => setSwitchOpen(false)} active={active}
        onPick={(n) => (onOpenSession ? onOpenSession(n) : setActive(n))}
        onAll={() => { onCollapse?.(); location.hash = '#/sessions' }} />
      <MobileSheet open={moreSheet} title={t('common.more')} onClose={() => setMoreSheet(false)}>
        <SheetSection>{t('mobile.groupSession')}</SheetSection>
        {activeChatViews.map(({ agent, chat, toggle }) => (
          <SheetRow key={agent} icon={<AgentLogo kind={agent} size={20} />} title={agentName(agent)}
            desc={t(chat ? 'chat.switchToTerminal' : 'chat.switchToRendered', { name: agentName(agent) })}
            onClick={() => { setMoreSheet(false); toggle() }} />
        ))}
        {active && !nativeIdOf(active) && <SheetRow icon={TI.terminal} title={t('session.process.title')} onClick={() => { setMoreSheet(false); setProcessSession(active) }} />}
        <SheetRow icon={TI.rename} title={t('session.rename')} onClick={() => { setMoreSheet(false); active && setRenameSession(active) }} />
        <SheetRow icon={TI.newTab} title={t('terminal.newTab')}
          onClick={() => { setMoreSheet(false); active && window.open(`/#/term/${encodeURIComponent(active)}`, '_blank') }} />
        {active && (agentKinds[active] === 'codex' || codexMap[active]?.running || reconnectFailure) &&
          <SheetRow icon={TI.reconnect} title={t('terminal.recoveryTitle')}
            desc={t('terminal.recoveryEntry')} onClick={() => { void openRecovery() }} />}
        {/* 「中断」得在这儿常驻：带 ^C 的快捷键条只在打字时才升起来，而 agent 跑飞了要停它的
            那一刻，手根本不在输入框上。danger 是给这一下的分量做的记号。 */}
        <SheetRow icon={<StopIcon size={20} />} danger title={t('terminal.interrupt')} desc={t('terminal.interruptDesc')}
          onClick={() => { setMoreSheet(false); void (active && nativeIdOf(active) ? stopSession(active).catch((error: Error) => message.error(sessionActionError(error, t))) : interruptActive()) }} />
        <SheetSection>{t('mobile.groupPanels')}</SheetSection>
        <SheetRow icon={TI.folder} title={t('chat.files')} onClick={() => { setMoreSheet(false); toggleFiles() }} />
        <SheetRow icon={TI.git} title={t('git.title')} onClick={() => { setMoreSheet(false); toggleGit() }} />
        <SheetRow icon={TI.mic} title={t('voice.input')} onClick={() => { setMoreSheet(false); setShowVoice((v) => !v) }} />
        {!inChat && <SheetRow icon={promptOff ? TI.bellOff : TI.bellOn} title={t('prompt.popup')}
          desc={promptOff ? t('prompt.popupOff') : t('prompt.popupOn')} onClick={togglePromptOff} />}
        {!inChat && <SheetRow icon={TI.dpad} title={t('mobile.dpadOn')} desc={ws.dpadOn ? t('common.on') : t('common.off')}
          onClick={() => saveWorkspace({ dpadOn: !ws.dpadOn })} />}
        {!inChat && ws.dpadOn && (
          <SheetRow icon={TI.dpad} title={t('mobile.dpadSide')} desc={ws.dpadSide === 'left' ? t('common.on') : t('common.off')}
            onClick={() => saveWorkspace({ dpadSide: ws.dpadSide === 'left' ? 'right' : 'left' })} />
        )}
        {/* 画面工具只对终端画布有意义：对话视图有自己的滚动与排版 */}
        {!inChat && <SheetSection>{t('mobile.groupScreen')}</SheetSection>}
        {!inChat && <div className="tt-sheet-grid">
          <button type="button" onClick={() => setFontSize(Math.max(10, fontSize - 1))}>A−</button>
          <button type="button" onClick={() => setFontSize(Math.min(22, fontSize + 1))}>A+</button>
          <button type="button" onClick={() => active && termRefs.current[active]?.scroll(-12)}>{TI.scrollUp}</button>
          <button type="button" onClick={() => active && termRefs.current[active]?.toBottom()}>{TI.toBottom}</button>
          <button type="button" onClick={() => active && termRefs.current[active]?.redraw()}>{TI.redraw}</button>
          <button type="button" onClick={() => active && termRefs.current[active]?.reconnect()}>{TI.reconnect}</button>
        </div>}
      </MobileSheet>
      <MobileSheet open={recoveryOpen} title={t('terminal.recoveryTitle')} onClose={() => setRecoveryOpen(false)}>
        <p className="tt-recovery-help">{t('terminal.recoveryHelp')}</p>
        <SheetSection>{t('terminal.recoveryStepBackup')}</SheetSection>
        <SheetRow icon={<CopyIcon size={20} />} title={t('terminal.recoveryCopyScreen')}
          desc={recoveryCopied ? t('terminal.recoveryCopied') : t('terminal.recoveryCopyDesc')}
          onClick={() => { void copyRecoveryScreen() }} />
        {recoveryCopyFailed && <>
          {recoveryScreen ? <Input.TextArea className="tt-recovery-text" readOnly value={recoveryScreen} autoSize={{ minRows: 3, maxRows: 6 }} />
            : <p className="tt-recovery-help">{t('terminal.recoveryCaptureFailed')}</p>}
          <SheetRow title={t('terminal.recoverySavedManually')} onClick={() => setRecoveryCopied(true)} />
        </>}
        <SheetSection>{t('terminal.recoveryStepExit')}</SheetSection>
        <SheetRow icon={<StopIcon size={20} />} danger title={t('terminal.recoveryInterrupt')}
          desc={recoveryInterrupted ? t('terminal.interruptSent') : t('terminal.recoveryInterruptDesc')}
          onClick={() => { void interruptRecovery() }} />
        <SheetSection>{t('terminal.recoveryStepResume')}</SheetSection>
        <SheetRow icon={TI.reconnect} title={t('terminal.recoveryResume')}
          desc={t(recoveryCommand.endsWith('--last') ? 'terminal.recoveryResumeLatest' : 'terminal.recoveryResumeExact')}
          onClick={() => { void resumeCodex() }} />
      </MobileSheet>
    </>
  ) : null

  // 工具条分三段：左=会话身份与动作，中=面板开关，右（分段组）=只读的画面控制
  const activeNative = !!(active && nativeIdOf(active))
  const connLabel = activeNative
    ? (activeNeedsInput ? t('session.waiting') : active && activityMap?.[active]?.running ? t('mobile.st.running') : t('terminal.status.connected'))
    : st === 'exited' ? t('terminal.status.exited') : activeNeedsInput ? t('session.waiting') : st === 'connected' ? t('terminal.status.connected') : st === 'connecting' ? t('terminal.status.connecting') : t('terminal.status.disconnected')
  const sessionLead = (
    <>
      <span className="tt-status">{statusDot(dot, 7)}{connLabel}</span>
      {activeNative
        ? <span className="tt-tbtn agent-view-toggle is-static"><AgentLogo kind="native" size={14} /><span>{agentName('native')}</span></span>
        : activeChatViews.map(({ agent, chat, toggle }) => <AgentViewToggle key={agent} agent={agent} chat={chat} onToggle={toggle} />)}
    </>
  )
  const sessionToolbar = active && preparingSession(active) ? null : (
    <div className="tt-tbar tt-session-toolbar">
      {sessionLead}<span className="tt-sep" />
      {!activeNative && (
        <Dropdown
          trigger={['click']}
          onOpenChange={(open) => { if (open && active) void refreshLayoutMenuState(active) }}
          menu={{
            items: buildTerminalLayoutMenu(t, layoutMenuState) as any,
            onClick: ({ key }) => {
              if (!active) return
              const action = parseTerminalLayoutMenuKey(key)
              if (action) void runTerminalAction(active, action)
            },
          }}
          placement="bottomLeft"
        >
          <button type="button" className="tt-tbtn">{TI.terminal}<span>{t('terminal.layoutMenu')}</span><span style={{ color: 'var(--text-dimmer)', display: 'inline-flex' }}><ChevronDown size={11} /></span></button>
        </Dropdown>
      )}
      {/* 「新标签」进了标签右键菜单（标签条上已有「新建」）；文件 / Git 归右栏活动条；
          语音归 composer——22 设计 §3.3 去掉的四枚。独立页（左停靠）没有右栏，文件 / Git 仍在这 */}
      {active && !activeNative && <TBtn icon={TI.terminal} label={t('session.process.title')} onClick={() => setProcessSession(active)} />}
      {active && <TBtn icon={TI.rename} label={t('session.rename')} title={t('session.renameTitle')} onClick={() => setRenameSession(active)} />}
      {/* 终端视图的话筒：识别结果填到命令行上，回车才发（同 /type 的约定）。对话视图的话筒在 composer 里，不重复。
          不看 showVoiceButton：那个开关管的是手机上的悬浮圆钮；工具条这枚和 composer 里那枚一样常在 */}
      {active && !inChat && !isPhone && (
        <VoiceInput toolbar hotkey accent="var(--accent)" onResult={(text) => { api('POST', `/sessions/${encodeURIComponent(active)}/type`, { text }).catch((e: any) => message.error(e.message)) }} />
      )}
      <span className="tt-sep" />
      <TBtn icon={promptOff ? TI.bellOff : TI.bellOn} label={t('prompt.popup')} on={!promptOff}
        title={promptOff ? t('prompt.popupOff') : t('prompt.popupOn')} onClick={togglePromptOff} />
      <span className="tt-spacer" />
      {!activeNative && (
        <>
          <span className="tt-tgroup">
            <TBtn icon={TI.scrollUp} title={t('terminal.scrollHistory')} onClick={() => active && termRefs.current[active]?.scroll(-12)} />
            <TBtn icon={TI.toBottom} title={t('terminal.toBottom')} onClick={() => active && termRefs.current[active]?.toBottom()} />
          </span>
          <span className="tt-tgroup" style={{ marginLeft: 6 }}>
            <TBtn label={<span style={{ fontWeight: 600 }}>A−</span>} title={t('terminal.decreaseFont')} onClick={() => setFontSize(Math.max(10, fontSize - 1))} />
            <TBtn label={<span style={{ fontWeight: 600 }}>A+</span>} title={t('terminal.increaseFont')} onClick={() => setFontSize(Math.min(22, fontSize + 1))} />
          </span>
          <span className="tt-tgroup" style={{ marginLeft: 6 }}>
            <TBtn icon={TI.redraw} title={t('terminal.redraw')} onClick={() => active && termRefs.current[active]?.redraw()} />
            <TBtn icon={TI.reconnect} title={t('terminal.reconnect')} onClick={() => active && termRefs.current[active]?.reconnect()} />
          </span>
        </>
      )}
      {/* Focus 与「返回分栏」是同一枚按钮的两态（14 §7.2）：不额外插一条只在
          Focus 时出现的横条——那种横条会让 Focus 前后的工具条高度跳一下。 */}
      {focus && (
        <TBtn icon={focus.on ? TI.unfocus : TI.focus} label={focus.on ? t('workspace.exitFocus') : t('workspace.focusDock')}
          on={focus.on} title={`${focus.on ? t('workspace.exitFocus') : t('workspace.focusDock')} (${focus.hint})`}
          onClick={focus.toggle} />
      )}
    </div>
  )
  // 方向簇（13 §5.3）：贴在终端画布上，不吃终端高度。
  //
  // **只在 TUI 里出现**——Claude/Codex 在跑的时候。它存在的全部理由是「在选项列表里选一项
  // 时不必弹软键盘」；普通 shell 下你本来就要打字，键盘总要弹，一个没有标签的十字浮在那儿
  // 只会让人问「这是干嘛的」（用户原话）。对话视图有自己的输入框，同样不挂。
  const agentRunning = !!(active && (agentKinds[active] || claudeMap[active]?.running || codexMap[active]?.running))
  const dpad = isPhone && !inChat && agentRunning && ws.dpadOn ? (
    <>
      <DPad side={ws.dpadSide} onSend={(seq) => tapKey(seq)} onHide={() => saveWorkspace({ dpadOn: false })} />
      {/* 一次性说明：一个没有标签的十字自己解释不了自己 */}
      {!ws.dpadHintSeen && (
        <div className="tt-dpad-hint">
          <span className="tx">
            <b>{t('mobile.dpadHintTitle')}</b>
            {t('mobile.dpadHintBody')}
          </span>
          <button type="button" onClick={() => saveWorkspace({ dpadHintSeen: true })}>{t('mobile.dpadHintOk')}</button>
        </div>
      )}
    </>
  ) : null

  const terminalArea = (
    <div className={dpad ? 'tt-has-dpad' : undefined}
      style={{ flex: 1, minHeight: 0, display: 'flex', position: 'relative' }}
      onFocusCapture={isPhone ? (e) => { if ((e.target as HTMLElement).classList.contains('xterm-helper-textarea')) setTyping(true) } : undefined}
      onBlurCapture={isPhone ? (e) => { if ((e.target as HTMLElement).classList.contains('xterm-helper-textarea')) setTimeout(() => setTyping(false), 180) } : undefined}
      onDragOver={(e) => {
        // 会话拖到画面上 = 说给**当前**会话听。自定义 MIME 与路径拖拽
        // (application/x-ttmux-path) 天然分得开，两条路互不干扰
        if (isSessionDrag(e)) {
          e.preventDefault(); e.stopPropagation()
          e.dataTransfer.dropEffect = 'copy' // 见标签那处：none 会让 drop 根本不投递
          setDragOver(agentRunning)
          return
        }
        if (isFileDrag(e)) { e.preventDefault(); e.stopPropagation(); e.dataTransfer.dropEffect = 'copy'; setDragOver(true); return } // 系统文件：允许放下并上传
        if (!isPathDrag(e)) return
        if (inTermSplitZone(e)) { setDragOver(false); return } // 右半区：让事件冒泡给 FileWorkspace 显示分栏提示
        e.stopPropagation(); allowPathDrop(e); setDragOver(true)
      }}
      onDragLeave={(e) => { if (e.currentTarget === e.target) setDragOver(false) }}
      onDrop={onTermDrop}>
      {dpad}
      {dragOver && (
        <div style={{
          position: 'absolute', inset: 0, zIndex: 5, pointerEvents: 'none',
          border: '2px dashed var(--accent)', borderRadius: 'var(--r-sm)', background: 'rgba(88,166,255,.08)',
          display: 'grid', placeItems: 'center', color: 'var(--accent)', fontSize: 14, fontWeight: 600,
        }}>{t('terminal.dropToMention')}</div>
      )}
      <div style={{ flex: 1, minWidth: 0, position: 'relative' }}>
        {!active && !curFile && onNew && (
          <div className="tt-tabs-empty">{t('tabs.empty')}<small>{t('tabs.emptyHint')}</small></div>
        )}
        {mountedTerms.map((termName) => {
          const prompt = startupPrompt(termName)
          const renderedChat = termName === active ? activeChat : selectedChat(termName, chatAgentsFor(termName))
          const hasLayoutEntry = termName in sessionLayouts
          const layoutEntry = sessionLayouts[termName]
          const termNativeId = nativeIdOf(termName)
          const padding = termNativeId || !hasLayoutEntry || layoutEntry?.backend === 'native' ? 0 : 6
          const isVisibleTab = termName === active && !curFile
          // 非当前终端不能用 display:none：xterm 会暂停渲染且容器尺寸归零，切换或关闭当前标签时
          // 下一张 WebGL 画布要经过“重新量尺寸 → 清画布 → 重画”，中间会露出 1~2 帧黑屏。
          // visibility:hidden 保留真实尺寸并让后台画布保持就绪；pointerEvents/zIndex 隔离交互与层叠。
          // 单会话通知条放在各会话独立 flex 列内，避免切换不同会话时改变兄弟终端高度触发 SIGWINCH。
          return <div key={termName} aria-hidden={!isVisibleTab} style={{
            position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column',
            background: 'var(--bg-term)',
            visibility: isVisibleTab ? 'inherit' : 'hidden',
            pointerEvents: isVisibleTab ? 'inherit' : 'none',
            zIndex: isVisibleTab ? 1 : 0,
          }}>
            {!curFile && (
              <>
                <SessionReviewStatus name={termName} open={onOpenSession} />
                <SessionMemoryBanner name={termName} />
                <SessionInitialTaskBanner name={termName} />
                {!renderedChat && !preparingSession(termName) && agentKinds[termName] === 'antigravity' && !canShowAntigravity(termName) && (
                  <div className="tt-terminal-only tt-terminal-only-bar" role={isVisibleTab ? 'status' : undefined}>
                    {t('chat.antigravityTerminalOnly')}
                  </div>
                )}
                {isPhone && termName === active && reconnectFailure && (
                  <button type="button" className="tt-recovery-alert" onClick={() => { void openRecovery() }}>
                    <span>{t('terminal.recoveryAlert')}</span><strong>{t('terminal.recoveryAction')}</strong>
                  </button>
                )}
              </>
            )}
            <div style={{ flex: 1, minHeight: 0, position: 'relative', paddingTop: padding, paddingInline: padding }}>
            {prompt ? <div className="tt-lifecycle-authorization">
              <span role="status">{t(prompt)}</span>
              <div className="tt-lifecycle-authorization-terminal">
                <Term key={prompt} ref={h => { termRefs.current[termName] = h }} name={termName} fontSize={fontSize} active={isVisibleTab} preferWebgl={false} restore={false} startupAuthorization />
              </div>
              {prompt === 'session.lifecycle.antigravityTrust' && <div className="tt-lifecycle-actions tt-lifecycle-startup-keys">
                <Button icon={<ChevronUp />} aria-label={t('prompt.up')} onClick={() => termRefs.current[termName]?.send('\x1b[A', true)} />
                <Button icon={<ChevronDown />} aria-label={t('prompt.down')} onClick={() => termRefs.current[termName]?.send('\x1b[B', true)} />
                <Button onClick={() => termRefs.current[termName]?.send('\r', true)}>{t('mobile.dpadEnter')}</Button>
              </div>}
            </div> : preparingSession(termName) ? <PendingSessionLifecycle name={termName} onOpen={onOpenSession} /> : termNativeId ? (
              <PageActivityProvider active={termName === visibleSession}>
                <Suspense fallback={null}><NativeSession embedded id={termNativeId} sessionName={termName} node={node} projects={[]} onChanged={refreshSessionLists} onSession={onOpenSession} onOpenFile={openFileFromChat} onOpenGit={openGitFromChat} /></Suspense>
              </PageActivityProvider>
            ) : renderedChat ? null : <NativeSplitWorkspace
              ref={(h) => { termRefs.current[termName] = h; splitRefs.current[termName] = h }}
              name={termName}
              fontSize={fontSize}
              active={isVisibleTab}
              viewportActive={termName === visibleSession}
              layoutState={layoutEntry ?? null}
              layoutLoading={!hasLayoutEntry}
              onLayoutRefresh={() => { void refreshLayoutMenuState(termName) }}
              onFocusPane={(windowId, paneId) => { void runTerminalAction(termName, { action: 'focus-pane', windowId, paneId }) }}
              onResizeSplit={(windowId, nodeId, ratio, expectedVersion) => { void runTerminalAction(termName, { action: 'resize-split', windowId, nodeId, ratio, expectedVersion }) }}
              onSelectWindow={(windowId) => { void runTerminalAction(termName, { action: 'select-window', windowId }) }}
              onNewWindow={() => { void runTerminalAction(termName, { action: 'new-window' }) }}
              onStatus={(s) => setStatus(termName, s)}
              onRevived={onRename}
              onContextMenu={({ x, y, selection, paneId }) => { setActive(termName); setCtx({ x, y, session: termName, selection, paneId }) }}
              onSelectionMenu={({ selection }) => { setActive(termName); setCtx(null); if (selection.trim()) { copyText(selection); message.success(t('common.copied')) } }}
              onPaste={() => { setActive(termName); pasteClipboard(termName) }}
              onImagePaste={(files) => { setActive(termName); pasteImage(termName, files) }} />}
            {!preparingSession(termName) && <SessionLifecycleDraftNotice name={termName} />}
            {renderedChat === 'claude' && (
              <div className="tt-chat-overlay">
                <Suspense fallback={null}>
                <ClaudeChat key={JSON.stringify([node, activityMap?.[termName]?.identity])} name={termName} sessionIdentity={activityMap?.[termName]?.identity} file={claudeMap[termName]?.file} onOpenFile={openFileFromChat} onOpenGit={openGitFromChat} active={termName === visibleSession} />
                </Suspense>
              </div>
            )}
            {renderedChat === 'codex' && (
              <div className="tt-chat-overlay">
                <Suspense fallback={null}>
                <CodexChat key={JSON.stringify([node, activityMap?.[termName]?.identity])} name={termName} sessionIdentity={activityMap?.[termName]?.identity} file={codexMap[termName]?.file} onOpenFile={openFileFromChat} onOpenGit={openGitFromChat} active={termName === visibleSession} />
                </Suspense>
              </div>
            )}
            {renderedChat === 'mcode' && (
              <div className="tt-chat-overlay">
                <Suspense fallback={null}>
                <MCodeChat key={JSON.stringify([node, mcodeChat?.[termName]])} name={termName} sessionIdentity={activityMap?.[termName]?.identity} onOpenFile={openFileFromChat} onOpenGit={openGitFromChat} active={termName === visibleSession} />
                </Suspense>
              </div>
            )}
            {renderedChat === 'opencode' && (
              <div className="tt-chat-overlay">
                <Suspense fallback={null}>
                <OpenCodeChat key={JSON.stringify([node, activityMap?.[termName]?.identity])} name={termName} sessionIdentity={activityMap?.[termName]?.identity} file={openCodeMap[termName]?.file} onOpenFile={openFileFromChat} onOpenGit={openGitFromChat} active={termName === visibleSession} />
                </Suspense>
              </div>
            )}
            {renderedChat === 'pi' && <div className="tt-chat-overlay">
              <Suspense fallback={null}>
              <PiChat key={JSON.stringify([node, activityMap?.[termName]?.identity])} name={termName} sessionIdentity={activityMap?.[termName]?.identity} onOpenFile={openFileFromChat} onOpenGit={openGitFromChat} active={termName === visibleSession} />
              </Suspense>
            </div>}
            {renderedChat === 'antigravity' && <div className="tt-chat-overlay">
              <Suspense fallback={null}>
              <AntigravityChat key={JSON.stringify([node, antigravityChat![termName]])} name={termName} identity={antigravityChat![termName]} sessionIdentity={activityMap?.[termName]?.identity} onOpenFile={openFileFromChat} onOpenGit={openGitFromChat} active={termName === visibleSession} />
              </Suspense>
            </div>}
            {/* 悬浮话筒只留给手机：桌面的在工具条上（重命名旁边） */}
            {!prompt && !termNativeId && showVoice && isPhone && !renderedChat && (
              <VoiceInput accent="var(--accent)" onResult={(text) => { api('POST', `/sessions/${encodeURIComponent(termName)}/type`, { text }).catch((e: any) => message.error(e.message)) }} />
            )}
            </div>
          </div>
        })}
        {/* 文件层（22 设计 §3.3）：每个文件标签一层，只有当前那层显示；FileView 的 active 只给当前，
            其余的 Monaco 不渲染、draft 留着——二十个标签只有一个编辑器实例 */}
        {(fileTabs || []).map((f) => {
          const on = curFile === f.path
          return (
            <div key={'file:' + f.path} style={{ position: 'absolute', inset: 0, zIndex: on ? 7 : 0, display: on ? 'block' : 'none', background: 'var(--bg-base)' }}>
              {f.mode === 'changes'
                ? (on && <ChangesView path={f.path} root={taskDir || ''} />)
                : (
                  <FileView path={f.path} accent="var(--accent)" inline tabbed forcePreview={f.mode === 'preview'} active={on}
                    onClose={() => closeFile(f.path)} onOpenPath={(p) => openFileFromChat(p)}
                    onDirtyChange={(p, d) => { setFileDirty(p, d); if (d) onPinFile?.(p) }}
                    revealLine={reveal?.path === f.path ? { line: reveal.line, nonce: reveal.nonce } : undefined} />
                )}
            </div>
          )
        })}
      </div>
    </div>
  )
  const sessionBottom = (
    <>
      {/* 快捷键条只在输入态出现（13 §5.2）：它常驻 49px，而不打字时一个键也用不上——
          手机上这 49px 直接等于终端少 3 行。桌面不受影响。
          `tt-keyrow` 给两侧渐隐 + 滚轮横移：这一条 15 个按钮宽 913，窄栏里只露得出 605，
          而原来既没有渐隐也没有滚动条，右边缘正好把某个键切成一半——看着就是"没显示全"。 */}
      {!inChat && isPhone && typing && (
        <div className="tt-keyrow" ref={keyRowRef}
          onScroll={syncKeyFade}
          onWheel={(e) => {
            const el = keyRowRef.current
            if (!el || Math.abs(e.deltaY) <= Math.abs(e.deltaX)) return
            el.scrollLeft += e.deltaY
          }}
          data-l={keyFadeL ? '1' : undefined} data-r={keyFadeR ? '1' : undefined}
          style={{ display: 'flex', gap: 'var(--sp-2)', padding: 8, borderTop: '1px solid var(--border)', overflowX: 'auto' }}>
          <Button type="primary" onMouseDown={noBlur} style={{ flex: '0 0 auto' }}
            onClick={() => tapKey('\r')}>Enter</Button>
          {/* 触屏没有 Ctrl+Shift+V / 右键菜单在长按选词后也不再弹出，丝带上补一个直达粘贴 */}
          {isTouch && <Button onMouseDown={noBlur} onClick={() => active && pasteClipboard(active)} style={{ flex: '0 0 auto' }}>{t('terminal.pasteAction')}</Button>}
          {(prefsData.quickCommands || []).map((cmd) => (
            <Button key={cmd} onMouseDown={noBlur} onClick={() => sendRaw(cmd)} style={{ flex: '0 0 auto' }}>{cmd}</Button>
          ))}
          {TERMINAL_KEYS.map(([label, seq]) => (
            <Button key={label} onMouseDown={noBlur} onClick={() => tapKey(seq)} style={{ flex: '0 0 auto' }}>{label}</Button>
          ))}
          <Button onMouseDown={noBlur} style={{ flex: '0 0 auto', borderStyle: 'dashed' }} onClick={() => {
            let val = ''
            modal.confirm({
              title: t('settings.quickCommands'),
              content: <Input placeholder={t('settings.quickCommandPlaceholder')} onChange={(e) => (val = e.target.value)} autoFocus />,
              okText: t('quickCmd.addOk'),
              onOk: () => {
                const v = val.trim()
                if (!v) return
                if ((prefsData.quickCommands || []).includes(v)) return
                savePreferences({ quickCommands: [...(prefsData.quickCommands || []), v] })
              },
            })
          }}>{t('quickCmd.add')}</Button>
        </div>
      )}
    </>
  )

  return (
    // 软键盘悬浮覆盖时(见 main.tsx/index.html)，
    // 把整块内容抬到键盘之上，让终端和快捷键栏不被遮住。桌面无虚拟键盘 → 0，无影响。
    <div style={{ flex: 1, display: 'flex', flexDirection: 'column', minHeight: 0, paddingBottom: 'max(var(--kb), env(keyboard-inset-height, 0px))', transition: 'padding-bottom .15s ease-out' }}>
      {active && <PromptDialog name={active} sessionIdentity={activeIdentity} accent="var(--accent)" enabled={active === visibleSession && !inChat && !promptOff} />}
      <Modal
        open={pasteOpen}
        title={t('terminal.pasteTitle')}
        okText={t('terminal.pasteAction')}
        cancelText={t('common.cancel')}
        destroyOnClose
        onCancel={() => setPasteOpen(false)}
        onOk={() => {
          sendPaste(pasteSession, pasteText)
          setPasteOpen(false)
          message.success(t('terminal.pasted'))
        }}
      >
        <Input.TextArea
          autoFocus
          value={pasteText}
          onChange={(e) => setPasteText(e.target.value)}
          autoSize={{ minRows: 6, maxRows: 12 }}
          placeholder={t('terminal.pastePlaceholder')}
        />
        <div style={{ color: 'var(--text-dim)', fontSize: 12, marginTop: 8 }}>
          {t('terminal.pasteHelp')}
        </div>
      </Modal>
      {processSession && <Suspense fallback={null}><SessionProcesses key={processSession} name={processSession} onClose={() => setProcessSession(null)} /></Suspense>}
      {renameSession && <Suspense fallback={null}><RenameSessionModal session={renameSession} onClose={() => setRenameSession(null)} onDone={onRename} /></Suspense>}
      <Dropdown
        open={!!ctx}
        trigger={[]}
        menu={{ items: ctxItems as any, onClick: onCtxClick }}
        onOpenChange={(open) => { if (!open) setCtx(null) }}
        placement="bottomLeft"
      >
        <span style={{ position: 'fixed', left: ctx?.x ?? -1000, top: ctx?.y ?? -1000, width: 1, height: 1, pointerEvents: 'none' }} />
      </Dropdown>
      <div ref={phoneRootRef} style={{ flex: 1, minHeight: 0, display: 'flex' }}>
        <div style={{ flex: 1, minWidth: 0, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
          {phoneChrome || (tabBarHost ? createPortal(tabStrip, tabBarHost) : tabStrip)}
          {contentTabs}
          {curFile && !contentTabs && <FilePathBar path={curFile} root={taskDir || ''} mode={currentFile?.mode || 'source'} onMode={changeFileMode}
            onBack={isPhone ? undefined : onReturnToSession} onClose={() => closeFile(curFile)} />}
          {!curFile && !phoneChrome && sessionToolbar}
          {terminalArea}
          {!curFile && sessionBottom}
        </div>
      </div>
      {/* 手机和无右栏场景下的文件 / Git 二级页；桌面端由右栏 InspectorPanels 承接。 */}
      {(!onOpenFile || isPhone) && (
        <AdaptivePanel open={showFiles} layer="session" title={t('nav.files')}
          onClose={() => setShowFiles(false)}>
          <Suspense fallback={null}><FileBrowser dir={cwd} accent="var(--accent)" layout="dock" onClose={() => setShowFiles(false)}
            onOpenFile={onOpenFile ? path => { setShowFiles(false); openFileFromChat(path) } : undefined}
            onOpenLine={onOpenFile ? (path, line) => { setShowFiles(false); openFileFromChat(path, line) } : undefined}
            openRequest={dockFileReq || undefined} /></Suspense>
        </AdaptivePanel>
      )}
      <AdaptivePanel open={showGit && !onOpenGit} layer="session" title={t('git.title')}
        onClose={() => setShowGit(false)}>
        <Suspense fallback={<div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%' }}><Spin /></div>}>
          <GitPanel dir={cwd} accent="var(--accent)" onClose={() => setShowGit(false)} />
        </Suspense>
      </AdaptivePanel>
      {paneCloseTarget && (
        <PaneCloseConfirm
          target={paneCloseTarget} busy={paneCloseBusy} error={paneCloseError}
          onConfirm={confirmPaneClose} onCancel={() => setPaneCloseTarget(null)}
        />
      )}
    </div>
  )
}
