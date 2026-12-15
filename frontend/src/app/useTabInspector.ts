import { useLayoutEffect, useRef, useState } from 'react'
import { type InspectorPanelKind } from '../components/shell/InspectorPanels'
import { nextInspector, recallTabInspector, rememberTabInspector, tabKey } from '../components/shell/tab-inspector-memory'
import type { WorkspaceLayout } from '../components/shell/useWorkspaceLayout'

import type { SessionDirectory } from './useSessionDirectory'

export type TabInspectorWorkspace = {
  active: string | null
  activeFile: string
  taskView: boolean
  space: Pick<WorkspaceLayout, 'large' | 'inspectorCollapsed' | 'setInspectorCollapsed'>
}

export function useTabInspector(workspace: TabInspectorWorkspace, sessIds: SessionDirectory['sessIds']) {
  const { active, activeFile, taskView, space } = workspace
  const [searchNonce, setSearchNonce] = useState(0)
  const [panel, setPanelLocal] = useState<InspectorPanelKind>(() => {
    try { const v = localStorage.getItem('roam.inspectorPanel'); return v === 'git' || v === 'worktree' ? v : 'files' } catch { return 'files' }
  })
  const setPanel = (p: InspectorPanelKind) => { setPanelLocal(p); try { localStorage.setItem('roam.inspectorPanel', p) } catch { /* 记不住而已 */ } }
  const insTab = tabKey({ active: (active && sessIds?.byName[active]) || active || '', activeFile })
  const stateRef = useRef({ collapsed: space.inspectorCollapsed, panel })
  stateRef.current = { collapsed: space.inspectorCollapsed, panel }
  const rememberIns = (rec: { collapsed: boolean; panel: InspectorPanelKind }) => {
    if (taskView && space.large) rememberTabInspector(insTab, rec)
  }
  const toggleInspector = () => {
    const collapsed = !space.inspectorCollapsed
    space.setInspectorCollapsed(collapsed)
    rememberIns({ collapsed, panel })
  }
  /** 展开右栏（可顺带切面板）：⌘⇧E/G/F、对话工具行的 Git 都走这里 */
  const showInspector = (p?: InspectorPanelKind) => {
    if (p) setPanel(p)
    space.setInspectorCollapsed(false)
    rememberIns({ collapsed: false, panel: p || panel })
  }
  const pickPanel = (p: InspectorPanelKind) => {
    setPanel(p)
    rememberIns({ collapsed: space.inspectorCollapsed, panel: p })
  }
  const insTabRef = useRef('')
  // Sync before paint so opening or switching to a new session never flashes the right panel open.
  useLayoutEffect(() => {
    const prev = insTabRef.current
    if (!taskView) {
      if (prev && space.large) rememberTabInspector(prev, stateRef.current)
      insTabRef.current = ''
      return
    }
    if (!space.large) {
      if (prev === insTab) return
      insTabRef.current = insTab
      if (insTab.startsWith('s:')) {
        if (!stateRef.current.collapsed) space.setInspectorCollapsed(true)
        else space.setInspectorCollapsed(true, { persist: false })
      }
      return
    }
    if (prev === insTab) return
    insTabRef.current = insTab
    if (prev) rememberTabInspector(prev, stateRef.current)
    if (!insTab) return
    const next = nextInspector(recallTabInspector(insTab), stateRef.current, insTab)
    if (next.collapsed !== stateRef.current.collapsed) space.setInspectorCollapsed(next.collapsed)
    else space.setInspectorCollapsed(next.collapsed, { persist: false })
    if (next.panel !== stateRef.current.panel) setPanel(next.panel)
  }, [insTab, taskView, space.large, space.setInspectorCollapsed])
  const search = () => { showInspector('files'); setSearchNonce(n => n + 1) }
  return { panel, pickPanel, toggleInspector, showInspector, searchNonce, search }
}
