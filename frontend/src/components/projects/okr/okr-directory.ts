import { api } from '../../../api'
import { nodeApi } from '../../cluster/node-url'
import { matchesSwarmProject, type SwarmLogo, type SwarmSnapshot, type SwarmState } from '../../swarm/swarm-protocol'
import { SWARM_PROFILE_CHANGED as profileChanged } from '../../swarm/swarm-directory'
import type { SwarmV2Summary } from '../../swarm/swarm-v2-api'
import type { OkrOverview } from './okr-workspace'
export { profileChanged as SWARM_PROFILE_CHANGED }

export type ProjectSwarm = { projectId: string; id: string; name: string; logo?: SwarmLogo; state: SwarmState; pending: number }

const pending = new Map<string, Promise<OkrOverview[]>>()
export function loadOkrDirectory(): Promise<OkrOverview[]> {
  const scope = nodeApi('/okr')
  let request = pending.get(scope)
  if (!request) {
    const abort = new AbortController(), timeout = setTimeout(() => abort.abort(), 15000)
    request = api('GET', '/okr', undefined, { signal: abort.signal })
      .then(value => {
        if (!Array.isArray(value?.data)) throw new Error('OKR_DIRECTORY_UNAVAILABLE')
        return value.data as OkrOverview[]
      })
      .finally(() => { clearTimeout(timeout); pending.delete(scope) })
    pending.set(scope, request)
  }
  return request
}

export function projectSwarmDirectory(okrs: OkrOverview[], swarms: SwarmSnapshot[], v2Swarms: SwarmV2Summary[] = []): ProjectSwarm[] {
  const teams = new Map(swarms.filter(team => !team.archived).map(team => [team.id, team]))
  const v2Teams = new Map(v2Swarms.filter(team => !team.archived).map(team => [team.id, team]))
  return okrs.flatMap<ProjectSwarm>(okr => {
    if (!okr.swarm) return []
    const v2 = v2Teams.get(okr.swarm)
    if (v2 && (!v2.projectId || v2.projectId === okr.projectId)) {
      const state: SwarmState = v2.paused ? 'interrupted' : 'running'
      return [{ projectId: okr.projectId, id: v2.id, name: v2.name, state, pending: 0 }]
    }
    const team = teams.get(okr.swarm)
    if (!team || !matchesSwarmProject(team, okr.projectId)) return []
    const current = team.currentWorkIds === undefined ? undefined : new Set(team.currentWorkIds)
    const pending = team.work.filter(item =>
      (!current || current.has(item.id)) && ['blocked', 'waiting_user', 'failed', 'unknown'].includes(item.state),
    ).length
    return [{ projectId: okr.projectId, id: team.id, name: team.name, logo: team.logo, state: team.state, pending }]
  })
}
