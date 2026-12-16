import { useEffect, useMemo, useRef, useState, type SetStateAction } from 'react'
import type { FileTabMode } from '../components/files/FilePathBar'
import { useSessionProjects } from '../components/sessions/session-project'
import { isLooseTask, taskKeyOf, type TaskKey } from '../components/sessions/task-key'
import { pruneTabInspector } from '../components/shell/tab-inspector-memory'
import { reorderTabs } from '../components/shell/tabs'
import { lastTabOf, rememberLastTab } from '../components/shell/task-last-tab'
import { useBackDismiss } from '../components/shell/useBackDismiss'
import { useWorkspaceLayout } from '../components/shell/useWorkspaceLayout'
import { dropDeadTokens, type FileTab } from '../components/terminal/term-tabs-store'
import { nativeSessionId } from '../components/sessions/session-record'
import { TASK_ROUTE } from '../route-hash'
import { useWorkspaceState } from './useWorkspaceState'

import type { SessionDirectory } from './useSessionDirectory'
type TaskWorkspaceOptions = {
  directory: SessionDirectory
  nodeId: string | null
  desktop: boolean
  mobile: boolean
  page: string
  navigate: (route: string) => void
}

export function useTaskWorkspace({ directory: data, nodeId: curNodeId, desktop: hasSider, mobile: isMobile, page: tab, navigate: go }: TaskWorkspaceOptions) {
  const { sessIds, sessList, cliIds, nativeIds, closingNames } = data
  const saved = useWorkspaceState(curNodeId, data)
  const openingTerms = useMemo(() => new Set<string>(), [curNodeId])
  useEffect(() => {
    if (!sessIds || !data.sessListLoaded || !saved.loaded) return
    saved.update(state => {
      // A lifecycle receipt can precede the terminal or native roster, including its next refresh.
      for (const id of openingTerms) {
        if (cliIds?.byId[id] || nativeIds.has(id) || closingNames.has(id) || !state.terms.includes(id)) openingTerms.delete(id)
      }
      const terms = [...new Set(dropDeadTokens(state.terms, sessIds.byId, openingTerms)
        .filter(id => !nativeSessionId(id) || !data.nativeSessionsLoaded || !!sessIds.byId[id] || openingTerms.has(id))
        .map(id => sessIds.byName[id] || id))]
      const selected = sessIds.byName[state.active] || state.active
      return { ...state, terms, active: terms.includes(selected) ? selected : terms[terms.length - 1] || '' }
    })
  }, [sessIds, cliIds, nativeIds, closingNames, openingTerms, data.sessListLoaded, data.nativeSessionsLoaded, saved.loaded, saved.update])
  const toName = (id: string) => sessIds?.byId[id] || id
  const toId = (name: string) => sessIds?.byName[name] || name
  const terms = useMemo(() => saved.state.terms.map(id => sessIds?.byId[id] || id), [saved.state.terms, sessIds])
  const active = saved.state.active ? toName(saved.state.active) : null
  const valueOf = <T,>(action: SetStateAction<T>, value: T): T => typeof action === 'function' ? (action as (value: T) => T)(value) : action
  const setTerms = (action: SetStateAction<string[]>) => saved.update(state => ({ ...state, terms: valueOf(action, state.terms.map(toName)).map(toId) }))
  const setActive = (action: SetStateAction<string | null>) => saved.update(state => ({ ...state, active: toId(valueOf(action, state.active ? toName(state.active) : null) || '') }))
  const projTable = useSessionProjects()
  const taskHint = useRef<Record<string, TaskKey>>({})
  const keyOf = (n: string) => {
    const k = taskKeyOf(n, projTable[n]?.worktree)
    return isLooseTask(k) && taskHint.current[n] ? taskHint.current[n] : k
  }
  useEffect(() => {
    if (!saved.loaded) return
    saved.update(state => {
      const files = state.files.filter(file => !file.session || state.terms.includes(file.session)).map(file => {
        if (file.session) return file
        const owners = state.terms.filter(id => keyOf(toName(id)) === file.task)
        return owners.length === 1 ? { ...file, session: owners[0] } : file
      })
      return { ...state, files, activeFile: files.some(file => file.path === state.activeFile) ? state.activeFile : '' }
    })
  }, [saved.loaded, saved.state.terms, saved.state.files, sessIds, projTable, saved.update])
  const fileTabs = saved.state.files
  const setFileTabs = (action: SetStateAction<FileTab[]>) => saved.update(state => ({ ...state, files: valueOf(action, state.files) }))
  const fileTabsRef = useRef<FileTab[]>([])
  fileTabsRef.current = fileTabs
  const activeFile = saved.state.activeFile
  const setActiveFile = (action: SetStateAction<string>) => saved.update(state => ({ ...state, activeFile: valueOf(action, state.activeFile) }))
  const [reveal, setReveal] = useState<{ path: string; line: number; nonce: number } | undefined>()
  const curFile = activeFile
  const curFileTab = curFile ? fileTabs.find((f) => f.path === curFile) : undefined
  const activeTask: TaskKey | null = curFileTab ? (curFileTab.task || null) : active ? keyOf(active) : null
  const activeTaskRef = useRef<TaskKey | null>(null)
  activeTaskRef.current = activeTask
  useEffect(() => { if (activeTask) rememberLastTab(activeTask, { session: active || undefined, file: curFile || undefined }) }, [activeTask, active, curFile])
  /** 回到任务上次看的那个标签；文件标签还开着才回文件，否则退回会话 */
  const returnToTask = (key: TaskKey, session: string) => {
    const last = lastTabOf(key)
    const file = last?.session === session && last.file && fileTabsRef.current.some((f) => f.path === last.file) ? last.file : ''
    setActive(session); setActiveFile(file)
    go(TASK_ROUTE)
    space.setDockOpen(true); space.setFocus('none')
  }
  const isMd = (p: string) => /\.(md|markdown|mdx|html?)$/i.test(p)
  const openFileTab = (path: string, line?: number) => {
    const key = activeTaskRef.current || ''
    const existing = fileTabsRef.current.find(file => file.path === path)
    const session = active && keyOf(active) === (existing?.task || key) ? toId(active) : undefined
    saved.update(state => ({ ...state, files: state.files.some(file => file.path === path) ? state.files.map(file => file.path === path && session ? { ...file, session } : file) : [...state.files, { path, preview: false, mode: isMd(path) ? 'preview' : 'source', task: key, session }], activeFile: path }))
    if (line && line > 0) setReveal((prev) => ({ path, line, nonce: (prev?.nonce || 0) + 1 }))
  }
  const pinFileTab = (path: string) => setFileTabs((list) => list.map((f) => (f.path === path ? { ...f, preview: false } : f)))
  const setFileMode = (path: string, mode: FileTabMode) => setFileTabs((list) => list.map((f) => (f.path === path ? { ...f, mode, preview: false } : f)))
  const closeFileTab = (path: string) => saved.update(state => {
    const closing = state.files.find(file => file.path === path)
    const siblings = state.files.filter(file => file.task === closing?.task)
    const i = siblings.findIndex(file => file.path === path)
    const files = state.files.filter(file => file.path !== path)
    const remaining = siblings.filter(file => file.path !== path)
    const source = closing?.session
    const session = [state.active && toName(state.active), source && toName(source), ...terms].find(name => name && terms.includes(name) && keyOf(name) === closing?.task)
    return { ...state, files, ...(state.activeFile === path ? { activeFile: (remaining[i - 1] || remaining[i])?.path || '', active: session ? toId(session) : state.active } : {}) }
  })
  const activateSession = (n: string) => saved.update(state => ({ ...state, active: toId(n), activeFile: '' }))
  const fileSession = (path: string) => {
    const file = fileTabsRef.current.find(file => file.path === path)
    if (!file) return undefined
    const source = file.session
    return [source && toName(source), active, ...terms].find(name => !!name && terms.includes(name) && keyOf(name) === file.task) || undefined
  }
  const activateFile = (path: string, session?: string) => {
    const file = fileTabsRef.current.find(file => file.path === path)
    if (!file) return
    const target = session && terms.includes(session) && keyOf(session) === file.task ? session : fileSession(path)
    saved.update(state => ({ ...state, active: target ? toId(target) : '', activeFile: path }))
  }
  const returnToFileSession = () => { const target = curFile && fileSession(curFile); if (target) activateSession(target) }
  const [overlay, setOverlay] = useState(false) // 手机/平板全屏终端
  useBackDismiss(isMobile && overlay, () => setOverlay(false))
  const taskView = hasSider && tab === TASK_ROUTE
  const space = useWorkspaceLayout(terms.length > 0 || fileTabs.length > 0 || taskView, taskView)
  const pageVisible = isMobile ? !overlay : !taskView && space.mode !== 'focus'
  useEffect(() => { if (saved.loaded && !terms.length && !fileTabs.length) { setOverlay(false); space.setFocus('none') } }, [saved.loaded, terms.length, fileTabs.length])

  useEffect(() => {
    pruneTabInspector([...saved.state.terms.map(id => `s:${id}`), ...fileTabs.map(file => `f:${file.path}`)])
  }, [saved.state.terms, fileTabs])

  const openTerm = (rawName: string, task?: TaskKey) => {
    const name = nativeSessionId(rawName) ? rawName : rawName.replace(/[.:]/g, '_')
    const id = toId(name)
    if (nativeSessionId(id) ? !nativeIds.has(id) : !cliIds?.byId[id]) openingTerms.add(id)
    if (!sessList.some((s) => s.name === name)) { data.refresh() }
    if (task) taskHint.current[name] = task
    saved.update(state => ({ ...state, terms: state.terms.includes(id) ? state.terms : [...state.terms, id], active: id, activeFile: '' }))
    if (hasSider) {
      go(TASK_ROUTE)
      space.setDockOpen(true); space.setFocus('none')
    }
    else setOverlay(true)           // 手机/平板：全屏
  }
  const renameOpenTerm = (oldName: string, newName: string) => {
    if (oldName === newName) return
    // Stable IDs keep the same tab when its display name changes.
    data.rename(oldName, newName)
  }
  const closeTerm = (name: string) => {
    openingTerms.delete(toId(name))
    saved.update(state => {
      const next = state.terms.filter(id => id !== toId(name))
      const current = activeTaskRef.current
      const pool = current ? next.filter(id => keyOf(toName(id)) === current) : next
      const files = state.files.filter(file => file.session ? file.session !== toId(name) : file.task !== keyOf(name) || next.some(id => keyOf(toName(id)) === file.task))
      return { ...state, terms: next, files, activeFile: files.some(file => file.path === state.activeFile) ? state.activeFile : '', active: state.active === toId(name) ? pool[pool.length - 1] || next[next.length - 1] || '' : state.active }
    })
  }
  const reorderTerm = (name: string, to: number) => setTerms((ts) => {
    const cur = activeTaskRef.current
    if (!cur) return reorderTabs(ts, name, to)
    const inTask = (n: string) => keyOf(n) === cur
    const vis = reorderTabs(ts.filter(inTask), name, to)
    let i = 0
    return ts.map((n) => (inTask(n) ? vis[i++] : n))
  })

  return { terms, active, activeFile, fileTabs, curFile, activeTask, activeTaskRef, projTable, keyOf, space, taskView, pageVisible, overlay, setOverlay, openTerm, closeTerm, renameOpenTerm, returnToTask, activateSession, activateFile, fileSession, returnToFileSession, openFileTab, pinFileTab, closeFileTab, setFileMode, setActiveFile, reorderTerm, reveal }
}
export type TaskWorkspace = ReturnType<typeof useTaskWorkspace>
