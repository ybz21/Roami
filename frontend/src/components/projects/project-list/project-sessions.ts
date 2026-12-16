import type { Proj } from './project-model'
import { nativeSessionName, nativeSessionRecord, type NativeSessionRecord } from '../../sessions/session-record'
import type { OverviewItem } from '../../../session-overview'

export function independentProjectSessions(project: Proj, managed: ReadonlySet<string>, overview: OverviewItem[] | null): Proj {
  if (!managed.size) return project
  const known = new Map((project.top || []).map(session => [session.name, session]))
  for (const item of overview || []) {
    if (item.projectKey !== project.key || known.has(item.name)) continue
    known.set(item.name, { ...item, attached: false, agent: item.agent || undefined, state: item.dormant ? 'dormant' : 'live' })
  }
  const all = [...known.values()]
  const visible = all.filter(session => !managed.has(session.name))
  const excluded = all.filter(session => managed.has(session.name))
  return {
    ...project,
    sessions: Math.max(visible.length, project.sessions - excluded.length),
    top: visible.sort((a, b) => b.lastActivity - a.lastActivity || a.name.localeCompare(b.name)).slice(0, 3),
    needs: project.needs?.filter(session => !managed.has(session.name)) ?? project.needs,
    running: project.running === undefined ? undefined : Math.max(0, project.running - excluded.filter(session => session.running).length),
    waiting: project.waiting === undefined ? undefined : Math.max(0, project.waiting - excluded.filter(session => session.waiting).length),
  }
}

export function mergeProjectSessions(projects: Proj[], sessions: NativeSessionRecord[]): Proj[] {
  return projects.map(project => {
    const owned = sessions.filter(session => session.projectId === project.key).map(nativeSessionRecord)
    if (!owned.length) return project
    const top = [...(project.top || []), ...owned.map(session => ({ ...session, attached: false }))]
      .sort((a, b) => b.lastActivity - a.lastActivity || a.name.localeCompare(b.name)).slice(0, 3)
    const waitingOwned = owned.filter(session => session.waiting).map(session => ({ ...session, attached: false }))
    const needs = [...(project.needs || []), ...waitingOwned]
    return {
      ...project,
      sessions: project.sessions + owned.length,
      running: (project.running || 0) + owned.filter(session => session.running).length,
      waiting: (project.waiting || 0) + waitingOwned.length,
      needs: needs.length ? needs : project.needs,
      lastActivity: Math.max(project.lastActivity, ...owned.map(session => session.lastActivity)),
      top,
    }
  })
}


export function mergeWorktreeSessions<T extends { path: string; sessions?: { session: string }[] | null }>(worktrees: T[], native: NativeSessionRecord[]): T[] {
  return worktrees.map(worktree => {
    const owned = native.filter(session => session.directory === worktree.path)
    if (!owned.length) return worktree
    const sessions = [...worktree.sessions || []]
    for (const record of owned) {
      const name = nativeSessionName(record.nativeSessionId)
      if (!sessions.some(session => session.session === name)) sessions.push({ session: name })
    }
    return { ...worktree, sessions }
  })
}
