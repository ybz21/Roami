export function swarmActionErrorKey(code: string | undefined): string | undefined {
  switch (code) {
    case 'SWARM_MEMBER_DELEGATION_ACTIVE': return 'swarm.error.delegationActive'
    case 'SWARM_MEMBER_STOP_REQUIRED': return 'swarm.error.memberStopRequired'
    case 'SWARM_MEMBER_STOP_UNCONFIRMED': return 'swarm.error.memberStopUnconfirmed'
    case 'SWARM_MEMBER_RETIRED': return 'swarm.error.memberRetired'
    case 'SWARM_MEMBER_INTAKE_PAUSED': return 'swarm.error.memberIntakePaused'
    case 'SWARM_MEMBER_NAME_CONFLICT': return 'swarm.error.memberNameConflict'
    case 'SWARM_MEMBER_MODEL_SELECTION_PENDING': return 'swarm.settings.modelPending'
    case 'SWARM_MEMBER_TASK_REQUIRED': return 'swarm.member.recipientUnavailable'
    case 'SWARM_RECIPIENT_CONFLICT': return 'swarm.conversation.recipientConflict'
    case 'SWARM_MEMBER_BINDING_CONFLICT':
    case 'SWARM_MEMBER_NOT_FOUND': return 'swarm.error.memberUnavailable'
    case 'SWARM_PLAN_CHANGED':
    case 'SWARM_REVISION_CONFLICT': return 'swarm.error.revisionConflict'
    case 'TASK_REVISION_CHANGED': return 'agent.task.changed'
    case 'SWARM_ARCHIVED': return 'swarm.managed.archived'
    case 'SWARM_PAUSED':
    case 'SWARM_WORK_PAUSED': return 'swarm.work.paused'
    case 'SWARM_MEMBER_RETRY_UNAVAILABLE': return 'swarm.member.sessionUnavailable'
    case 'SWARM_WORK_ALREADY_PAUSED': return 'swarm.error.workAlreadyPaused'
    case 'SWARM_WORK_NOT_PAUSED': return 'swarm.error.workNotPaused'
    case 'TASK_CHILDREN_NOT_STOPPED':
    case 'TASK_EXECUTION_NOT_STOPPED':
    case 'SWARM_WORK_STOPPING': return 'swarm.work.stoppingHint'
    case 'TASK_OUTCOME_UNRESOLVED': return 'agent.task.reconcile'
    case 'TASK_RESOURCE_NOT_RELEASED': return 'agent.task.waitForControl'
    case 'TASK_SOURCE_FORGOTTEN': return 'agent.task.forgotten'
  }
}
