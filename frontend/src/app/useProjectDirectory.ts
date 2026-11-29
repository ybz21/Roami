import { useEffect, useRef, useState } from 'react'
import { useNativeSessionList } from '../components/sessions/native-session-list'
import { api } from '../api'
import { useCurrentNodeId } from '../components/cluster/node-url'
import { loadOkrDirectory, projectSwarmDirectory, SWARM_PROFILE_CHANGED, type ProjectSwarm } from '../components/projects/okr/okr-directory'
import { loadSwarmDirectory, standaloneSwarms } from '../components/swarm/swarm-directory'
import { navigationSessionIds } from '../components/swarm/swarm-session-membership'
import type { SwarmSnapshot } from '../components/swarm/swarm-protocol'
import { buildSessionProjects, setSessionProjects } from '../components/sessions/session-project'
import { loadTreeSrc, saveTreeSrc, type TreeSrc } from '../components/shell/task-tree-snapshot'

export function useProjectDirectory(hasSider: boolean, gitDir: string) {
  const node = useCurrentNodeId()
  const native = useNativeSessionList()
  const nativeRef = useRef(native.value), annotations = useRef<Record<string, any>>({})
  nativeRef.current = native.value
  const [treeSrc, setTreeSrc] = useState<TreeSrc>(() => {
    const s = loadTreeSrc()
    if (s.placement && Object.keys(s.placement).length) setSessionProjects(s.placement)
    return s
  })
  useEffect(() => { setSessionProjects(buildSessionProjects(treeSrc.projects, annotations.current, native.value)) }, [treeSrc.projects, native.value])
  const treeSrcRef = useRef(treeSrc)
  const [projectsLoaded, setProjectsLoaded] = useState(treeSrc.projects.length > 0)
  const [projectsError, setProjectsError] = useState(false)
  treeSrcRef.current = treeSrc
  const treeReload = useRef<(() => void) | null>(null)
  const [unfinished, setUnfinished] = useState(0)
  const [swarmCount, setSwarmCount] = useState(0)
  const [swarmIndex, setSwarmIndex] = useState<{ node: string | null; teams: ProjectSwarm[] | 'failed' }>()
  const [sessionIndex, setSessionIndex] = useState<{ node: string | null; ids: ReadonlySet<string> }>()
  const managedSwarmSessions = sessionIndex?.node === node ? sessionIndex.ids : undefined
  const teams = swarmIndex?.node === node ? swarmIndex.teams : undefined
  const projectSwarms = Array.isArray(teams) ? teams : null
  const projectSwarmsError = teams === 'failed'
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
      setGit(d?.repo ? {
        branch: d.branch || '', ahead: d.ahead || 0, behind: d.behind || 0,
        files: len(d.files), state: d.state || '', conflicts: len(d.conflicts),
      } : null)
    } catch { /* 轮询失败保持上一轮，不清空 */ }
  }
  useEffect(() => { void loadGit() }, [gitDir])
  useEffect(() => {
    let stop = false
    const load = async () => {
      if (stop || document.hidden) return
      try {
        const prP = api('GET', '/projects')
        const anP = api('GET', '/sessions/annotations').catch(() => null)
        const swP = loadSwarmDirectory().catch((): SwarmSnapshot[] | null => null)
        void swP.then(sw => {
          if (stop || !sw) return
          setSwarmCount(standaloneSwarms(sw).length)
          const ids = new Set(sw.filter(group => !group.archived).flatMap(navigationSessionIds))
          setSessionIndex(prior => prior?.node === node && prior.ids.size === ids.size && [...ids].every(id => prior.ids.has(id)) ? prior : { node, ids })
        })
        void Promise.all([swP, loadOkrDirectory().catch(() => null)]).then(([sw, okrs]) => {
          if (stop) return
          const linked = sw && okrs ? projectSwarmDirectory(okrs, sw) : null
          setSwarmIndex(prior => {
            if (prior?.node === node && (!linked || JSON.stringify(prior.teams) === JSON.stringify(linked))) return prior
            return { node, teams: linked ?? 'failed' }
          })
        })
        void anP.then((an) => {
          if (stop || !an?.data) return
          const known = treeSrcRef.current.projects
          annotations.current = an.data
          if (known.length) setSessionProjects(buildSessionProjects(known, an.data, nativeRef.current))
        })
        const [pr, an] = await Promise.all([prP, anP])
        if (stop) return
        const projects = pr?.data?.projects || []
        setProjectsLoaded(true)
        setProjectsError(false)
        setUnfinished(projects.reduce((n: number, p: any) => n + (p.unfinished || 0), 0))
        annotations.current = an?.data || {}
        const placement = buildSessionProjects(projects, annotations.current, nativeRef.current)
        setSessionProjects(placement)
        void loadGit()
        setTreeSrc((cur) => ({ ...cur, projects }))
        // Worktree scans are expensive: serialize them and keep the slower cadence.
        if (hasSider && Date.now() - wtAt > 60000) {
          wtAt = Date.now()
          const worktrees: Record<string, any[]> = {}
          for (const p of projects.filter((x: any) => x.git)) {
            if (stop) return
            try { worktrees[p.key] = (await api('GET', `/git/worktrees?dir=${encodeURIComponent(p.dir)}`))?.data || [] }
            catch { worktrees[p.key] = [] }
            if (stop) return
            setTreeSrc((cur) => ({ projects, worktrees: { ...cur.worktrees, [p.key]: worktrees[p.key] } }))
          }
          if (stop) return
          setTreeSrc({ projects, worktrees })
          saveTreeSrc({ projects, worktrees, placement })
        }
      } catch { if (!stop) setProjectsError(true) }
    }
    let wtAt = 0
    treeReload.current = () => { wtAt = 0; void load() }
    load()
    const reloadProfile = () => { void load() }
    window.addEventListener(SWARM_PROFILE_CHANGED, reloadProfile)
    const i = setInterval(load, 15000)
    return () => { stop = true; clearInterval(i); window.removeEventListener(SWARM_PROFILE_CHANGED, reloadProfile); treeReload.current = null }
  }, [hasSider, node])

  return { treeSrc, setTreeSrc, treeSrcRef, projectsLoaded, projectsError, unfinished, swarmCount, projectSwarms, projectSwarmsError, managedSwarmSessions, git, refresh: () => treeReload.current?.() }
}
export type ProjectDirectory = ReturnType<typeof useProjectDirectory>
