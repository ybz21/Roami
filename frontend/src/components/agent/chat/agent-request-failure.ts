import { taskFailureKey } from '../tasks/task-failure'

export type AgentFailureMapper = (error: any, t: (key: string) => string) => string | undefined

const mappers = new Set<AgentFailureMapper>()

export function registerAgentFailureMapper(mapper: AgentFailureMapper) {
  mappers.add(mapper)
  return () => { mappers.delete(mapper) }
}

export function agentFailure(error: any, t: (key: string) => string) {
  for (const mapper of mappers) {
    const mapped = mapper(error, t)
    if (mapped) return mapped
  }
  const code = error?.apiError?.code || error?.message
  const reason = typeof code === 'string' ? taskFailureKey(code) : undefined
  if (reason) return t(reason)
  if (code === 'MESSAGE_HAS_ACTIVE_TASK') return t('agent.deleteMessageActiveTask')
  return t(code === 'MODEL_NOT_CONFIGURED' ? 'agent.modelMissing' : code === 'BRANCH_BUSY' || code === 'COMPACTION_IN_PROGRESS' ? 'agent.busy' : code === 'NOT_ENOUGH_HISTORY' ? 'agent.compactSkipped' : 'agent.requestFailed')
}
