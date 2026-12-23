import {
  App as AntApp,
  Input,
  Modal
} from 'antd'
import { useEffect, useMemo, useRef, useState } from 'react'
import { submitLifecycle, lifecycleLaunchIntent } from '../components/sessions/session-lifecycle'
import { sessionCreateError } from '../components/sessions/native-session-create'
import { useAgentKinds, type AgentKind } from '../agent-kind'
import { api } from '../api'
import { nativeSessionId } from '../components/sessions/session-record'
import { NewProjectModal } from '../components/projects/Projects'
import MobileSubPage from '../components/MobileSubPage'
import RenameSessionModal from '../components/sessions/RenameSessionModal'
import ProjectCreateForm from './ProjectCreateForm'
import { useSessionCloser } from '../components/sessions/session-closer'
import { sessionLabel } from '../components/sessions/session-label'
import { projectIdForDir, sessionProject } from '../components/sessions/session-project'
import { isLooseTask, looseSessionOf, type TaskKey } from '../components/sessions/task-key'
import { firstSessionOf, taskPathOf } from '../components/shell/ProjectTree'
import { deleteSwarmV2 } from '../components/swarm/swarm-api'
import { SWARM_PROFILE_CHANGED } from '../components/swarm/swarm-directory'
import { lastTabOf } from '../components/shell/task-last-tab'
import { buildTaskTree, type TreeTask } from '../components/shell/task-tree'
import { type TreeSrc } from '../components/shell/task-tree-snapshot'
import { useI18n } from '../i18n'
import { savePreferences, usePreferences } from '../preferences'
import { TASK_ROUTE, getHashParams } from '../route-hash'

import type { ProjectDirectory } from './useProjectDirectory'
import type { SessionDirectory } from './useSessionDirectory'
import type { TaskWorkspace } from './useTaskWorkspace'
import type { useTerminalRuntime } from './useTerminalRuntime'
import './project-task-form.css'

type ProjectActionOptions = {
  data: SessionDirectory
  directory: ProjectDirectory
  workspace: TaskWorkspace
  runtime: ReturnType<typeof useTerminalRuntime>
  isMobile: boolean
  agentKinds: ReturnType<typeof useAgentKinds>
  go: (route: string) => void
}
export function useProjectActions({ data, directory, workspace, runtime, isMobile, agentKinds, go }: ProjectActionOptions) {
  const { terms, active, activeTask, activeTaskRef, projTable, keyOf, space, returnToTask } = workspace
  const { sessIds, sessList, sessListLoaded, nativeSessionsLoaded, overviewLoaded } = data
  const { treeSrc, treeSrcRef, setTreeSrc } = directory
  const { termRefs } = runtime
  const [prefs] = usePreferences()
  const { t } = useI18n()
  const openTerm = (name: string, task?: TaskKey) => {
    if (nativeSessionId(name)) { workspace.openTerm(name, task); return }
    if (!sessList.some(s => s.name === name.replace(/[.:]/g, '_'))) directory.refresh()
    workspace.openTerm(name, task)
  }
  const closer = useSessionCloser(closeTerm, () => { data.refresh(); directory.refresh() })
  const [renameInTree, setRenameInTree] = useState<string | null>(null)
  const [renameTask, setRenameTask] = useState<{ key: TaskKey; name: string } | null>(null)
  const [renameTaskVal, setRenameTaskVal] = useState('')
  const [newTaskDir, setNewTaskDir] = useState<string | null>(null)
  const quickTaskOpening = useRef(false)
  const [newProjectOpen, setNewProjectOpen] = useState(false)
  const { message: antMessage, modal: antModal } = AntApp.useApp()
  useEffect(() => {
    if (!isMobile) return
    const openQuickTask = () => {
      if (location.hash.split('?')[0] !== '#/projects' || getHashParams().get('compose') !== '1' || quickTaskOpening.current) return
      quickTaskOpening.current = true
      const open = (projects: TreeSrc['projects']) => {
        const params = getHashParams()
        params.delete('compose')
        const query = params.toString()
        history.replaceState(history.state, '', '#/projects' + (query ? '?' + query : ''))
        const dir = projects[0]?.dir
        if (dir) setNewTaskDir(dir)
        else setNewProjectOpen(true)
        quickTaskOpening.current = false
      }
      const known = treeSrcRef.current.projects
      if (known.length) { open(known); return }
      api('GET', '/projects').then((r) => {
        const projects = (r?.data?.projects || []) as TreeSrc['projects']
        setTreeSrc((cur) => ({ ...cur, projects }))
        open(projects)
      }).catch((e: Error) => { quickTaskOpening.current = false; antMessage.error(e.message) })
    }
    openQuickTask()
    window.addEventListener('hashchange', openQuickTask)
    return () => window.removeEventListener('hashchange', openQuickTask)
  }, [isMobile, antMessage])
  const effectiveSessions = useMemo(() => {
    const cached = treeSrc.sessions
    if (!sessListLoaded) return cached?.length ? cached : sessList
    if (!cached?.length || (nativeSessionsLoaded && overviewLoaded)) return sessList
    const cachedByName = new Map(cached.map(s => [s.name, s]))
    const merged = overviewLoaded
      ? sessList
      : sessList.map(s => (s.agent ? s : { ...s, agent: cachedByName.get(s.name)?.agent }))
    if (nativeSessionsLoaded) return merged
    const existing = new Set(merged.map(s => s.name))
    const cachedNative = cached.filter(s => nativeSessionId(s.name) && !existing.has(s.name))
    return cachedNative.length ? [...merged, ...cachedNative] : merged
  }, [sessList, sessListLoaded, nativeSessionsLoaded, overviewLoaded, treeSrc.sessions])
  const tree = useMemo(() => buildTaskTree({
    projects: treeSrc.projects, worktrees: treeSrc.worktrees, sessions: effectiveSessions, placement: projTable,
    nameOf: (p) => prefs.taskNames?.[p] || undefined,
    agentOf: (n) => agentKinds[n],
    sessionsLoaded: sessListLoaded || !!treeSrc.sessions?.length,
    projectsLoaded: directory.projectsLoaded || directory.projectsError,
    nameOfId: (id) => sessIds?.byId[id],
    closingNames: data.closingNames,
  }), [treeSrc, effectiveSessions, agentKinds, projTable, prefs.taskNames, sessIds, sessListLoaded, directory.projectsLoaded, directory.projectsError, data.closingNames])

  const onTreeTask = (key: TaskKey) => {
    const open = terms.filter((n) => keyOf(n) === key)
    if (open.length) {
      const last = lastTabOf(key)
      returnToTask(key, active && open.includes(active) ? active : last?.session && open.includes(last.session) ? last.session : open[open.length - 1])
      return
    }
    else {
      const first = firstSessionOf(tree, key)
      if (first) { openTerm(first, key); return }
    }
    go(TASK_ROUTE)
    space.setDockOpen(true); space.setFocus('none')
  }
  const activeTaskLabel = activeTask
    ? (isLooseTask(activeTask) ? sessionLabel(looseSessionOf(activeTask)) : tree.projects.flatMap((p) => p.tasks).find((x) => x.key === activeTask)?.name || activeTask.split('/').pop() || '')
    : ''
  const onTreeProject = (key: string) => go('projects/' + encodeURIComponent(key))
  const canDerive = (name: string) => !sessList.some(session => session.name === name &&
    (('state' in session && (session.state === 'exited' || session.state === 'dormant' || session.state === 'unknown')) ||
      ('lifecycle' in session && session.lifecycle === 'closing')))
  const firstParent = (task?: TreeTask) => task?.sessions.find(session => !session.dormant && canDerive(session.name))?.name
  async function newTerminalInTask(kind: 'shell' | AgentKind = 'shell', keyArg?: TaskKey, parentArg?: string) {
    const key = keyArg ?? activeTaskRef.current
    const dir = key ? (taskPathOf(tree, key) || sessionProject(looseSessionOf(key))?.dir || '') : ''
    const available = firstParent(tree.projects.flatMap(project => project.tasks).find(task => task.key === key))
    const loose = key && isLooseTask(key) ? looseSessionOf(key) : null
    const parent = parentArg || (active && keyOf(active) === key && canDerive(active) ? active : available || (loose && canDerive(loose) ? loose : null))
    await newTerminalAt(kind, dir, key || undefined, parent || undefined)
  }
  const newTerminalAt = async (kind: 'shell' | AgentKind, dir: string, key?: TaskKey, parentArg?: string) => {
    try {
      const matchedTask = tree.projects.flatMap(project => project.tasks).find(task => task.path === dir)
      const candidate = parentArg || firstParent(matchedTask)
      const parent = candidate || undefined
      const projectId = projectIdForDir(treeSrcRef.current.projects, dir) || (parent ? sessionProject(parent)?.key : undefined)
      const op = await submitLifecycle('create', {
        ...(kind === 'native' ? { name: dir.split('/').filter(Boolean).pop() || 'Roami' } : {}),
        dir, ...(projectId ? { projectId } : {}), parent,
        ...(kind === 'native' && matchedTask?.branch ? { branch: matchedTask.branch } : {}),
        launch: lifecycleLaunchIntent(kind === 'shell' ? 'none' : kind, prefs, '', kind === 'native' && matchedTask?.branch ? 'repo' : 'plain', false, t),
      })
      const actual = op.resourceId
      openTerm(actual, key)
    } catch (e: any) { antMessage.error(sessionCreateError(e, t)) }
  }
  const renameOpenTerm = (oldName: string, newName: string) => { workspace.renameOpenTerm(oldName, newName); runtime.rename(oldName, newName) }
  function closeTerm(name: string) { workspace.closeTerm(name); delete termRefs.current[name] }
  const finishTask = (task: TreeTask) => {
    const [first, ...rest] = task.sessions.map((s) => s.name)
    if (!first) return
    if (!rest.length) { void closer.beginClose(first); return }
    antModal.confirm({
      title: t('tree.finishTaskConfirm', { name: task.name, n: task.sessions.length }),
      okText: t('common.confirm'), okButtonProps: { danger: true }, cancelText: t('common.cancel'),
      onOk: async () => { for (const n of rest) await closer.kill(n); await closer.beginClose(first) },
    })
  }
  const removeProject = (key: string) => antModal.confirm({
    title: t('project.removeConfirm'), okText: t('project.remove'), okButtonProps: { danger: true }, cancelText: t('common.cancel'),
    onOk: async () => { try { await api('DELETE', `/projects/${encodeURIComponent(key)}`); antMessage.success(t('project.removed')); directory.refresh() } catch (e: any) { antMessage.error(e.message) } },
  })
  const deleteSwarm = (team: { id: string; name: string }, isActive = false) => antModal.confirm({
    title: t('swarm.deleteTeamConfirm', { name: team.name }),
    content: t('swarm.deleteTeamDesc'),
    okText: t('swarm.deleteTeam'),
    okButtonProps: { danger: true },
    cancelText: t('common.cancel'),
    onOk: async () => {
      try {
        await deleteSwarmV2(team.id)
        antMessage.success(t('swarm.teamDeleted'))
        window.dispatchEvent(new Event(SWARM_PROFILE_CHANGED))
        directory.refresh()
        if (isActive) go('projects')
      } catch (e: any) {
        antMessage.error(e.message)
      }
    },
  })
  const newTask = (dir?: string) => {
    const current = dir || treeSrcRef.current.projects[0]?.dir
    if (current) { setNewTaskDir(current); return }
    if (directory.projectsLoaded && !directory.projectsError) { setNewProjectOpen(true); return }
    void api('GET', '/projects').then(response => {
      const projects = response.data?.projects || []
      setTreeSrc(cur => ({ ...cur, projects }))
      if (projects.length) setNewTaskDir(projects[0].dir)
      else setNewProjectOpen(true)
    }).catch((error: Error) => antMessage.error(error.message))
  }
  const desktopDialogs = <>
    <RenameSessionModal session={renameInTree} onClose={() => setRenameInTree(null)} onDone={renameOpenTerm} />
    {closer.node}
    <Modal open={!!renameTask} title={t('tree.renameTask')} okText={t('common.confirm')} cancelText={t('common.cancel')} destroyOnClose
      onCancel={() => setRenameTask(null)}
      onOk={() => {
        if (!renameTask) return
        const v = renameTaskVal.trim()
        const next = { ...(prefs.taskNames || {}) }
        if (v) next[renameTask.key] = v; else delete next[renameTask.key]
        savePreferences({ taskNames: next })
        setRenameTask(null)
      }}>
      <Input autoFocus value={renameTaskVal} onChange={(e) => setRenameTaskVal(e.target.value)} placeholder={renameTask?.name}
        onPressEnter={() => document.querySelector<HTMLButtonElement>('.ant-modal .ant-btn-primary')?.click()} />
      <div style={{ marginTop: 'var(--sp-2)', color: 'var(--text-dimmer)', fontSize: 'var(--fs-meta)' }}>{t('tree.taskNameHint')}</div>
    </Modal>
  </>
  const closeTaskForm = () => setNewTaskDir(null)
  const taskFormTitle = t('tree.menu.createInProject')
  const taskForm = newTaskDir && (
    <ProjectCreateForm
      projects={treeSrc.projects}
      dir={newTaskDir}
      onChangeDir={setNewTaskDir}
      projectOkrIds={directory.projectOkrIds}
      isMobile={isMobile}
      openTerm={workspace.openTerm}
      onRefreshDirectory={directory.refresh}
      onNavigate={go}
      onClose={closeTaskForm}
    />
  )
  const dialogs = <>
    {isMobile ? taskForm && <MobileSubPage title={taskFormTitle} dialogLabel={taskFormTitle} onBack={closeTaskForm} search={false}>
      <div className="tt-project-task-page">{taskForm}</div>
    </MobileSubPage> : <Modal open={!!taskForm} footer={null} width={900} destroyOnClose onCancel={closeTaskForm} title={taskFormTitle}>
      {taskForm}
    </Modal>}
    {/* 建完立刻刷树：项目列表 15s 一轮、worktree 60s 一轮，不刷就得等 */}
    <NewProjectModal open={newProjectOpen} onClose={() => setNewProjectOpen(false)} onCreated={() => directory.refresh()} />

  </>
  return {
    tree, openTerm, closeTerm, renameOpenTerm, onTreeTask, onTreeProject, newTerminalInTask, newTerminalAt, activeTaskLabel, finishTask, removeProject, deleteSwarm,
    newTask,
    setNewTaskDir, addProject: () => setNewProjectOpen(true), renameSession: setRenameInTree,
    renameTask: (key: TaskKey, name: string) => { setRenameTask({ key, name }); setRenameTaskVal(prefs.taskNames?.[key] || name) },
    kill: (name: string) => { void closer.beginClose(name) }, desktopDialogs, dialogs
  }
}
export type ProjectActions = ReturnType<typeof useProjectActions>
