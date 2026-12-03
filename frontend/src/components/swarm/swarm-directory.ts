import { api } from '../../api'
import { nodeApi } from '../cluster/node-url'
import type { SwarmSnapshot } from './swarm-protocol'

export const SWARM_PROFILE_CHANGED = 'roami:swarm-profile-changed'

const pending = new Map<string, Promise<SwarmSnapshot[]>>()
export function standaloneSwarms(swarms: SwarmSnapshot[], archived = false) {
  return swarms.filter(swarm => !swarm.target.projectId && swarm.archived === archived)
}

export function loadSwarmDirectory(): Promise<SwarmSnapshot[]> {
  const scope = nodeApi('/agent/swarms')
  let request = pending.get(scope)
  if (!request) {
    const abort = new AbortController(), timeout = setTimeout(() => abort.abort(), 15000)
    request = api('GET', '/agent/swarms', undefined, { signal: abort.signal })
      .then(value => {
        if (!Array.isArray(value?.data)) throw new Error('SWARM_DIRECTORY_UNAVAILABLE')
        return value.data as SwarmSnapshot[]
      })
      .finally(() => { clearTimeout(timeout); pending.delete(scope) })
    pending.set(scope, request)
  }
  return request
}
