import { useEffect, useMemo, useRef, useState } from 'react'
import { useNativeSessionList } from '../components/sessions/native-session-list'
import { api } from '../api'
import { useCurrentNodeId } from '../components/cluster/node-url'
import { loadOkrDirectory, projectSwarmDirectory, type ProjectSwarm } from '../components/projects/okr/okr-directory'
import { type OkrOverview } from '../components/projects/okr/okr-workspace'
import { loadSwarmDirectory, standaloneSwarms, SWARM_PROFILE_CHANGED } from '../components/swarm/swarm-directory'
import { listSwarmsV2, type SwarmV2Summary } from '../components/swarm/swarm-api'
import { isSwarmSessionId, managedSessionLabelMap, navigationSessionIds } from '../components/swarm/swarm-session-membership'
import { setManagedSessionLabels } from '../components/sessions/session-label'
import { pollWhileVisible } from '../visible-poll'
import { matchesSwarmProject, type SwarmSnapshot } from '../components/swarm/swarm-protocol'
import { buildSessionProjects, setSessionProjects, type SessionProject } from '../components/sessions/session-project'
import { loadTreeSrc, saveTreeSrc, type TreeSessionSnapshot, type TreeSrc } from '../components/shell/task-tree-snapshot'

type SessionAttributionInput = TreeSessionSnapshot & { lifecycle?: string }

function sameJson(a: unknown, b: unknown): boolean {
  if (a === b) return true
  try { return JSON.stringify(a) === JSON.stringify(b) } catch { return false }
}

function toSessionSnapshots(sessions: SessionAttributionInput[]): TreeSessionSnapshot[] {
  return sessions
    .filter(s => s.lifecycle !== 'preparing' && s.lifecycle !== 'closing')
    .map(({ name, label, lastActivity, agent, parent, createdBy, projectKey, cwd, worktree, branch, review }) => ({
      name,
      ...(label ? { label } : {}),
      ...(lastActivity ? { lastActivity } : {}),
      ...(agent ? { agent } : {}),
      ...(parent ? { parent } : {}),
      ...(createdBy ? { createdBy } : {}),
      ...(projectKey ? { projectKey } : {}),
      ...(cwd ? { cwd } : {}),
      ...(worktree ? { worktree } : {}),
      ...(branch ? { branch } : {}),
      ...(review ? { review } : {}),
    }))
}

function mergeCatalogProjects(current: any[], catalog: any[], replace: boolean): any[] {
  const byKey = new Map(current.map(p => [p.key, p]))
  const merged = catalog.map(item => {
    const prev = byKey.get(item.key)
    return prev ? { ...prev, ...item } : item
  })
  if (replace) return merged
  const seen = new Set(catalog.map(item => item.key))
  for (const prev of current) {
    if (!seen.has(prev.key)) merged.push(prev)
  }
  return merged
}

export function useProjectDirectory(hasSider: boolean, gitDir: string, sessions: SessionAttributionInput[] = [], sessionsLoaded = false) {
  const node = useCurrentNodeId()
  const native = useNativeSessionList()
  const nativeRef = useRef(native.value)
  const sessionsRef = useRef(sessions)
  const sessionsLoadedRef = useRef(sessionsLoaded)
  const annotations = useRef<Record<string, any>>({})
  const annotationsLoaded = useRef(false)
  const seedPlacement = useRef<Record<string, SessionProject>>({})
  const placementRef = useRef<Record<string, SessionProject>>({})
  const worktreesReadyRef = useRef(false)
  nativeRef.current = native.value
  sessionsRef.current = sessions
  sessionsLoadedRef.current = sessionsLoaded
  const [treeSrc, setTreeSrc] = useState<TreeSrc>(() => {
    const s = loadTreeSrc()
    if (s.placement && Object.keys(s.placement).length) {
      seedPlacement.current = s.placement
      placementRef.current = s.placement
      setSessionProjects(s.placement)
    }
    if (Object.keys(s.worktrees).length > 0) worktreesReadyRef.current = true
    return s
  })
  const syncPlacement = (projects: any[], ann: Record<string, any>) => {
    const computed = buildSessionProjects(projects, ann, nativeRef.current, sessionsRef.current)
    const next = !annotationsLoaded.current && Object.keys(seedPlacement.current).length
      ? { ...seedPlacement.current, ...computed }
      : computed
    placementRef.current = next
    setSessionProjects(next)
    return next
  }
  useEffect(() => {
    syncPlacement(treeSrc.projects, annotations.current)
  }, [treeSrc.projects, native.value, sessions])
  const treeSrcRef = useRef(treeSrc)
  const [projectsLoaded, setProjectsLoaded] = useState(treeSrc.projects.length > 0)
  const [projectsError, setProjectsError] = useState(false)
  treeSrcRef.current = treeSrc
  const treeReload = useRef<(() => void) | null>(null)
  const [unfinished, setUnfinished] = useState(0)
  const [swarmCount, setSwarmCount] = useState(0)
  const [swarmIndex, setSwarmIndex] = useState<{ node: string | null; teams: ProjectSwarm[] | 'failed' } | undefined>(() =>
    treeSrc.projectSwarms ? { node, teams: treeSrc.projectSwarms } : undefined,
  )
  const [okrIndex, setOkrIndex] = useState<{ node: string | null; ids: ReadonlySet<string> } | undefined>(() =>
    treeSrc.projectOkrIds ? { node, ids: new Set(treeSrc.projectOkrIds) } : undefined,
  )
  const [v2SwarmIndex, setV2SwarmIndex] = useState<{ node: string | null; teams: SwarmV2Summary[] } | undefined>(() =>
    treeSrc.projectV2Swarms ? { node, teams: treeSrc.projectV2Swarms } : undefined,
  )
  const [sessionIndex, setSessionIndex] = useState<{ node: string | null; ids: ReadonlySet<string> } | undefined>(() =>
    treeSrc.managedSwarmSessions ? { node, ids: new Set(treeSrc.managedSwarmSessions) } : undefined,
  )
  const projectV2Swarms = v2SwarmIndex?.node === node ? v2SwarmIndex.teams : undefined
  const baseManagedSwarmSessions = sessionIndex?.node === node ? sessionIndex.ids : undefined
  const managedSwarmSessions = useMemo<ReadonlySet<string> | undefined>(() => {
    const swarmSessionIds: string[] = []
    for (const s of sessions) {
      if (isSwarmSessionId(s.name)) swarmSessionIds.push(s.name)
    }
    for (const team of projectV2Swarms ?? []) {
      for (const sid of team.sessionIds ?? []) {
        if (sid) swarmSessionIds.push(sid)
      }
    }
    if (swarmSessionIds.length === 0) return baseManagedSwarmSessions
    const merged = new Set(baseManagedSwarmSessions ?? [])
    for (const id of swarmSessionIds) merged.add(id)
    return merged
  }, [baseManagedSwarmSessions, sessions, projectV2Swarms])
  const teams = swarmIndex?.node === node ? swarmIndex.teams : undefined
  const projectSwarms = Array.isArray(teams) ? teams : null
  const projectSwarmsError = teams === 'failed'
  const projectOkrIds = okrIndex?.node === node ? okrIndex.ids : undefined
  const projectSwarmsRef = useRef(projectSwarms)
  const projectOkrIdsRef = useRef(projectOkrIds)
  const projectV2SwarmsRef = useRef(projectV2Swarms)
  const managedSwarmSessionsRef = useRef(managedSwarmSessions)
  projectSwarmsRef.current = projectSwarms
  projectOkrIdsRef.current = projectOkrIds
  projectV2SwarmsRef.current = projectV2Swarms
  managedSwarmSessionsRef.current = managedSwarmSessions
  const persistSnapshot = (projects: any[], worktrees: Record<string, any[]>, placement: Record<string, SessionProject>) => {
    saveTreeSrc({
      projects,
      worktrees,
      placement,
      sessions: sessionsLoadedRef.current ? toSessionSnapshots(sessionsRef.current) : treeSrcRef.current.sessions,
      projectSwarms: projectSwarmsRef.current ?? treeSrcRef.current.projectSwarms,
      projectOkrIds: projectOkrIdsRef.current ? [...projectOkrIdsRef.current] : treeSrcRef.current.projectOkrIds,
      projectV2Swarms: projectV2SwarmsRef.current ?? treeSrcRef.current.projectV2Swarms,
      managedSwarmSessions: managedSwarmSessionsRef.current ? [...managedSwarmSessionsRef.current] : treeSrcRef.current.managedSwarmSessions,
    })
  }
  useEffect(() => {
    if (!hasSider || !worktreesReadyRef.current || !sessionsLoaded || !treeSrc.projects.length) return
    persistSnapshot(treeSrc.projects, treeSrc.worktrees, placementRef.current)
  }, [hasSider, sessionsLoaded, sessions, projectSwarms, projectOkrIds, projectV2Swarms, managedSwarmSessions])
  const [git, setGit] = useState<{ branch: string; ahead: number; behind: number; files: number; state: string; conflicts: number } | null>(null)
  const gitDirRef = useRef(gitDir)
  gitDirRef.current = gitDir
  const loadGit = async () => {
    if (document.hidden) return
    const dir = gitDirRef.current
    if (!dir) { setGit(null); return }
    try {
      const d = (await api('GET', `/git/status?dir=${encodeURIComponent(dir)}`))?.data
      const len = (v: unknown) => (Array.isArray(v) ? v.length : Number(v) || 0)
      const next = d?.repo ? {
        branch: d.branch || '', ahead: d.ahead || 0, behind: d.behind || 0,
        files: len(d.files), state: d.state || '', conflicts: len(d.conflicts),
      } : null
      setGit(current => current && next && current.branch === next.branch && current.ahead === next.ahead && current.behind === next.behind && current.files === next.files && current.state === next.state && current.conflicts === next.conflicts ? current : next)
    } catch { /* 轮询失败保持上一轮，不清空 */ }
  }
  useEffect(() => { void loadGit() }, [gitDir])
  useEffect(() => {
    let stop = false
    annotationsLoaded.current = false
    let annInFlight: Promise<any> | null = null
    let annQueued = false
    const loadAnnotations = (queueOnBusy = false): Promise<any> => {
      if (stop || document.hidden) return Promise.resolve(null)
      if (annInFlight) {
        if (queueOnBusy) annQueued = true
        return annInFlight
      }
      const req = api('GET', '/sessions/annotations').then((an) => {
        if (stop || !an?.data) return null
        annotations.current = an.data
        annotationsLoaded.current = true
        seedPlacement.current = {}
        const known = treeSrcRef.current.projects
        if (known.length) syncPlacement(known, an.data)
        return an
      }).catch(() => null).finally(() => {
        annInFlight = null
        if (annQueued && !stop && !document.hidden) {
          annQueued = false
          void loadAnnotations()
        }
      })
      annInFlight = req
      return req
    }
    const loadCatalog = (replace = false) => api('GET', '/projects/catalog').then((res) => {
      if (stop || !Array.isArray(res?.data?.projects)) return
      const catalog = res.data.projects
      if (catalog.length === 0 && !replace) return
      setProjectsLoaded(true)
      setProjectsError(false)
      setTreeSrc((cur) => {
        const merged = mergeCatalogProjects(cur.projects, catalog, replace)
        return sameJson(cur.projects, merged) ? cur : { ...cur, projects: merged }
      })
    }).catch(() => null)
    const load = async () => {
      if (stop || document.hidden) return
      try {
        const prP = api('GET', '/projects')
        const anP = loadAnnotations()
        const swP = loadSwarmDirectory().catch((): SwarmSnapshot[] | null => null)
        const v2P = listSwarmsV2().catch((): SwarmV2Summary[] | null => null)
        void swP.then(sw => {
          if (stop || !sw) return
          const count = standaloneSwarms(sw).length
          setSwarmCount(current => current === count ? current : count)
          setManagedSessionLabels(managedSessionLabelMap(sw))
          const ids = new Set(sw.filter(group => !group.archived).flatMap(navigationSessionIds))
          setSessionIndex(prior => prior?.node === node && prior.ids.size === ids.size && [...ids].every(id => prior.ids.has(id)) ? prior : { node, ids })
        })
        void v2P.then(v2 => {
          if (stop || !v2) return
          const activeV2 = v2
            .filter(item => !item.archived && Boolean(item.projectId))
            .sort((a, b) => (b.updatedMs || b.createdMs) - (a.updatedMs || a.createdMs))
          setV2SwarmIndex(prior => {
            if (prior?.node === node && sameJson(prior.teams, activeV2)) return prior
            return { node, teams: activeV2 }
          })
        })
        void Promise.all([swP, loadOkrDirectory().catch(() => null), v2P]).then(([sw, okrs, v2]) => {
          if (stop) return
          if (okrs) {
            const ids = new Set<string>(okrs.map(item => item.projectId).filter((id): id is string => Boolean(id)))
            setOkrIndex(prior => prior?.node === node && prior.ids.size === ids.size && [...ids].every(id => prior.ids.has(id)) ? prior : { node, ids })
          }
          if (!sw && !v2) {
            setSwarmIndex(prior => prior?.node === node && prior.teams === 'failed' ? prior : { node, teams: 'failed' })
            return
          }
          const legacyList = sw ?? []
          const v2List = v2 ?? []
          // OKR summaries are optional: a bound team still knows its project from its own snapshot.
          const rows = okrs ?? legacyList.flatMap(team => {
            const projectId = team.target.projectId
            return !team.archived && projectId && matchesSwarmProject(team, projectId) ? [{ projectId, swarm: team.id } as OkrOverview] : []
          })
          const linked = projectSwarmDirectory(rows, legacyList, v2List)
          setSwarmIndex(prior => {
            if (prior?.node === node && JSON.stringify(prior.teams) === JSON.stringify(linked)) return prior
            return { node, teams: linked }
          })
        })
        const [pr, an] = await Promise.all([prP, anP])
        if (stop) return
        const projects = pr?.data?.projects || []
        setProjectsLoaded(true)
        setProjectsError(false)
        const unfinishedCount = projects.reduce((n: number, p: any) => n + (p.unfinished || 0), 0)
        setUnfinished(current => current === unfinishedCount ? current : unfinishedCount)
        if (an?.data) {
          annotations.current = an.data
          annotationsLoaded.current = true
          seedPlacement.current = {}
        }
        const placement = syncPlacement(projects, annotations.current)
        void loadGit()
        setTreeSrc((cur) => (sameJson(cur.projects, projects) ? cur : { ...cur, projects }))
        // Worktree scans are expensive: serialize them, keep the slower 5m cadence (with
        // immediate rescan on session/worktree mutations), and commit once so refreshes do not
        // thrash the sidebar through N per-project re-renders.
        if (hasSider && Date.now() - wtAt > 300_000) {
          wtAt = Date.now()
          const worktrees: Record<string, any[]> = {}
          for (const p of projects.filter((x: any) => x.git)) {
            if (stop) return
            try { worktrees[p.key] = (await api('GET', `/git/worktrees?dir=${encodeURIComponent(p.dir)}`))?.data || [] }
            catch { worktrees[p.key] = treeSrcRef.current.worktrees[p.key] || [] }
            if (stop) return
          }
          if (stop) return
          worktreesReadyRef.current = true
          setTreeSrc((cur) => (sameJson(cur.projects, projects) && sameJson(cur.worktrees, worktrees) ? cur : { ...cur, projects, worktrees }))
          persistSnapshot(projects, worktrees, placement)
        }
      } catch { if (!stop) setProjectsError(true) }
    }
    let wtAt = 0
    treeReload.current = () => { wtAt = 0; void loadCatalog(true); void load() }
    void loadCatalog(false)
    void load()
    const reloadProfile = () => { void load() }
    const reloadOnSessionChange = () => { if (!stop && !document.hidden) { wtAt = 0; void loadAnnotations(true) } }
    window.addEventListener(SWARM_PROFILE_CHANGED, reloadProfile)
    window.addEventListener('roami:sessions-changed', reloadOnSessionChange)
    const poll = pollWhileVisible(async () => { await load() }, 30_000, () => true, { immediate: false })
    return () => {
      stop = true
      poll.stop()
      window.removeEventListener(SWARM_PROFILE_CHANGED, reloadProfile)
      window.removeEventListener('roami:sessions-changed', reloadOnSessionChange)
      treeReload.current = null
    }
  }, [hasSider, node])

  return { treeSrc, setTreeSrc, treeSrcRef, projectsLoaded, projectsError, unfinished, swarmCount, projectSwarms, projectSwarmsError, projectOkrIds, projectV2Swarms, managedSwarmSessions, git, refresh: () => treeReload.current?.() }
}
export type ProjectDirectory = ReturnType<typeof useProjectDirectory>
