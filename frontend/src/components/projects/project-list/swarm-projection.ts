import { usePageEffect } from '../../../page-activity'
import { useState } from 'react'
import { nodeApi } from '../../cluster/node-url'
import { pollWhileVisible } from '../../../visible-poll'
import { loadSwarmDirectory } from '../../swarm/swarm-directory'
import type { SwarmSnapshot } from '../../swarm/swarm-protocol'
import type { ProjectSwarm } from '../okr/okr-directory'
import type { Proj, ProjSwarm } from './project-model'

export function swarmWorkCounts(group: Pick<SwarmSnapshot, 'work' | 'currentWorkIds'>) {
  const ids = group.currentWorkIds === undefined ? undefined : new Set(group.currentWorkIds)
  const work = ids ? group.work.filter(item => ids.has(item.id)) : group.work
  return { total: work.length, inProj: work.length, pending: work.filter(item => ['blocked', 'waiting_user', 'failed', 'unknown'].includes(item.state)).length }
}
export function useSwarmProjection(projects: Proj[], projectTeams: ReadonlyMap<string, ProjectSwarm>): ProjSwarm[] {
  const [swarms, setSwarms] = useState<ProjSwarm[]>([])
  const scope = nodeApi('/agent/swarms'), projectsKey = projects.map(project => `${project.key}\t${project.name}`).join('\n')
  usePageEffect(() => pollWhileVisible(async signal => {
    const groups = await loadSwarmDirectory()
    const result = groups.filter(group => !group.archived).flatMap(group => {
      const project = projects.find(item => item.key === group.target.projectId)
      if (!project) return []
      const linked = projectTeams.get(project.key)
      return !linked || linked.id === group.id ? [{ name: group.id, label: group.name, projKey: project.key, projName: project.name, state: group.state, ...swarmWorkCounts(group) }] : []
    })
    if (!signal.aborted) setSwarms(result)
  }, 10000).stop, [projectsKey, scope, projectTeams])
  return swarms
}
