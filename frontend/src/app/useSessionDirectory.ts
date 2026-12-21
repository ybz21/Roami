import { useEffect, useMemo, useRef, useState } from 'react'
import { useNativeSessionList } from '../components/sessions/native-session-list'
import { nativeSessionName, nativeSessionRecord, unmanagedNativeSessions, type SessionAgent } from '../components/sessions/session-record'
import { isAgentKind } from '../agent-kind'
import { api } from '../api'
import { isInfraSession } from '../components/sessions/infra-session'
import { setSessionLabels } from '../components/sessions/session-label'
import { useSessionOverview } from '../session-overview'
import { pollWhileVisible } from '../visible-poll'

export function useSessionDirectory() {
  const [cliIds, setSessIds] = useState<{ byId: Record<string, string>; byName: Record<string, string> } | null>(null)
  const native = useNativeSessionList()
  const overview = useSessionOverview()
  const [cliSessions, setSessList] = useState<{ name: string; label?: string; lastActivity?: number; agent?: SessionAgent; nativeSessionId?: string; parent?: string; createdBy?: string; projectKey?: string; cwd?: string; state?: string }[]>([])
  const [sessListLoaded, setSessListLoaded] = useState(false)
  const sessReload = useRef<(() => void) | null>(null)
  const overviewNames = useRef<Set<string> | null>(null)
  useEffect(() => {
    let stop = false
    let inFlight: Promise<void> | null = null
    let queued = false
    const run = (): Promise<void> => {
      if (stop || document.hidden) return Promise.resolve()
      if (inFlight) {
        queued = true
        return inFlight
      }
      const req = api('GET', '/sessions').then((list) => {
        if (stop) return
        const byId: Record<string, string> = {}
        const byName: Record<string, string> = {}
        const names: typeof cliSessions = []
        for (const s of Array.isArray(list) ? list : []) {
          if (s?.name && isInfraSession(s.name)) continue
          if (s?.id && s?.name) { byId[s.id] = s.name; byName[s.name] = s.id }
          if (s?.name) names.push({
            name: s.name, label: s.label || undefined, lastActivity: Number(s.last_activity) || undefined,
            agent: s.agent === 'native' ? 'native' : isAgentKind(s.agent) ? s.agent : undefined,
            nativeSessionId: typeof s.nativeSessionId === 'string' && s.nativeSessionId ? s.nativeSessionId : undefined,
            parent: s.parent || undefined,
            createdBy: typeof s.created_by === 'string' && s.created_by ? s.created_by : undefined,
            projectKey: s.project_id || undefined, cwd: s.dir || undefined, state: s.state || undefined,
          })
        }
        const ids = Object.keys(byId)
        setSessIds(current => current && ids.length === Object.keys(current.byId).length && ids.every(id => current.byId[id] === byId[id]) ? current : { byId, byName })
        setSessListLoaded(true)
        setSessList((cur) => (cur.length === names.length && cur.every((x, i) => x.name === names[i].name && x.label === names[i].label && x.lastActivity === names[i].lastActivity && x.agent === names[i].agent && x.nativeSessionId === names[i].nativeSessionId && x.parent === names[i].parent && x.createdBy === names[i].createdBy && x.projectKey === names[i].projectKey && x.cwd === names[i].cwd && x.state === names[i].state) ? cur : names))
      }).catch(() => { if (!stop) setSessIds((m) => m || { byId: {}, byName: {} }) }) // 拉不到也要放行还原，别把标签卡在空白
        .finally(() => {
          inFlight = null
          if (queued && !stop && !document.hidden) {
            queued = false
            void run()
          }
        })
      inFlight = req
      return req
    }
    sessReload.current = () => { void run() }
    const onChanged = () => { void run() }
    window.addEventListener('roami:sessions-changed', onChanged)
    const poll = pollWhileVisible(async () => { await run() }, 30_000)
    return () => { stop = true; poll.stop(); window.removeEventListener('roami:sessions-changed', onChanged); sessReload.current = null }
  }, [])
  useEffect(() => {
    const current = new Set(overview.value.map(item => item.name))
    const introduced = overviewNames.current && [...current].some(name => !overviewNames.current?.has(name) && !cliIds?.byName[name])
    overviewNames.current = current
    if (introduced) sessReload.current?.()
  }, [overview.value, cliIds])

  const unmanagedNative = useMemo(() => unmanagedNativeSessions(native.value, [...cliSessions, ...overview.value]), [native.value, cliSessions, overview.value])
  const nativeNames = unmanagedNative.map(record => nativeSessionName(record.nativeSessionId)).sort().join('\n')
  const nativeIds = useMemo(() => new Set(nativeNames.split('\n').filter(Boolean)), [nativeNames])
  const sessIds = useMemo(() => {
    if (!cliIds) return null
    const byId = Object.fromEntries(Object.entries(cliIds.byId).filter(([, name]) => !overview.closingNames?.has(name)))
    const byName = Object.fromEntries(Object.entries(cliIds.byName).filter(([name]) => !overview.closingNames?.has(name)))
    for (const name of overview.value.map(item => item.name)) { byId[name] = name; byName[name] = name }
    for (const name of nativeIds) { byId[name] = name; byName[name] = name }
    return { byId, byName }
  }, [cliIds, nativeIds, overview.value, overview.closingNames])
  const sessList = useMemo(() => {
    const locations = new Map(overview.value.map(session => [session.name, session]))
    const pending = overview.value.filter(item => item.lifecycle && !cliSessions.some(session => session.name === item.name) && !nativeIds.has(item.name)).map(item => ({ ...item, agent: item.agent || undefined }))
    return [...pending, ...cliSessions.filter(session => !overview.closingNames?.has(session.name)).map(session => {
      const location = locations.get(session.name)
      return { ...session, nativeSessionId: session.nativeSessionId || location?.nativeSessionId, agent: session.agent || (location?.agent || undefined), parent: session.parent || location?.parent, createdBy: session.createdBy || location?.createdBy, projectKey: location?.projectKey || session.projectKey, cwd: location?.cwd || session.cwd, worktree: location?.worktree, branch: location?.branch, review: location?.review, lifecycle: location?.lifecycle }
    }), ...unmanagedNative.filter(record => !overview.closingNames?.has(nativeSessionName(record.nativeSessionId))).map(nativeSessionRecord)]
  }, [cliSessions, unmanagedNative, nativeIds, overview.value, overview.closingNames])
  useEffect(() => {
    setSessionLabels(
      Object.fromEntries(sessList.map(session => [session.name, session.label || session.name])),
      Object.fromEntries(sessList.map(session => [session.name, { name: session.name, createdBy: 'createdBy' in session ? session.createdBy : undefined, agent: session.agent, nativeSessionId: 'nativeSessionId' in session ? session.nativeSessionId : undefined }])),
    )
  }, [sessList])
  const rename = (oldName: string, newName: string) => setSessIds((m) => {
    const id = m?.byName[oldName]
    if (!m || !id) return m
    const { [oldName]: _drop, ...rest } = m.byName
    return { byId: { ...m.byId, [id]: newName }, byName: { ...rest, [newName]: id } }
  })
  return { sessIds, sessList, cliIds, nativeIds, closingNames: overview.closingNames, nativeSessionsLoaded: native.loaded, overviewLoaded: Boolean(overview.loaded), sessListLoaded, rename, refresh: () => sessReload.current?.() }
}
export type SessionDirectory = ReturnType<typeof useSessionDirectory>
