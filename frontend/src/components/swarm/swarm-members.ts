import type { SwarmMember, SwarmMemberChatState, SwarmSnapshot, SwarmWork } from './swarm-protocol'

export type SwarmTeamMember = {
  id: string; name: string; executor: string; duty: string; state: string; chatState?: SwarmMemberChatState; model?: string | null; work?: SwarmWork; roundCount?: number; registered?: SwarmMember
}

export function deriveMemberChatState(state: string, member?: SwarmMember): SwarmMemberChatState {
  if (member?.chatState && ['idle', 'working', 'offline', 'retired'].includes(member.chatState)) return member.chatState
  if (state === 'retired' || member?.retiredAtMs) return 'retired'
  if (['running', 'preparing', 'queued', 'verifying', 'cancelling'].includes(state)) return 'working'
  if (['closed', 'closing', 'failed', 'blocked', 'unknown', 'interrupted', 'cancelled'].includes(state)
    || (member?.instance && ['closed', 'closing', 'unknown'].includes(member.instance.state))) return 'offline'
  return 'idle'
}

export function swarmMembers(data: SwarmSnapshot): SwarmTeamMember[] {
  if (data.memberProtocol !== undefined && ![0, 1].includes(data.memberProtocol)) return []
  if (!data.members) return data.memberProtocol === 1 ? [] : data.work.map(work => ({ id: work.id, name: work.member_name, executor: work.executor, duty: work.title, state: work.state, chatState: deriveMemberChatState(work.state), work }))
  return data.members.filter(member => member.swarm_id === data.id).map(member => {
    const candidate = data.work.find(work => work.id === member.workId)
    const bound = candidate && candidate.executor === member.executor
      && (!candidate.memberId || candidate.memberId === member.id)
      && candidate.task_id === member.taskId && candidate.revision === member.taskRevision
      && (!member.instance?.taskId || member.instance.taskId === candidate.task_id)
    const work = bound ? candidate : undefined
    const unavailable = Boolean(member.workId && !work)
    const state = unavailable ? 'unknown' : member.instance && ['closed', 'closing', 'unknown'].includes(member.instance.state) ? member.instance.state : member.state
    return {
      id: member.id, name: member.name, executor: member.executor, duty: member.dutyPreview,
      state, chatState: deriveMemberChatState(state, member), model: member.model || member.provider?.model || null,
      work, roundCount: member.roundCount, registered: member,
    }
  })
}

export function retiredSwarmMembers(data: SwarmSnapshot): SwarmTeamMember[] {
  return (data.retiredMembers || []).map(member => ({
    id: member.id, name: member.name, executor: member.executor,
    duty: member.dutyPreview, state: 'retired', chatState: 'retired', model: member.model || member.provider?.model || null,
    roundCount: member.roundCount, registered: member,
  }))
}

export function swarmDuplicateIndex(members: SwarmTeamMember[], member: SwarmTeamMember) {
  const sameName = members.filter(item => item.name === member.name)
  return sameName.length > 1 ? sameName.findIndex(item => item.id === member.id) + 1 : 0
}

export function swarmMember(members: SwarmTeamMember[], selection: string) {
  // Old drafts may use the current work ID; only an exact binding can migrate them.
  return members.find(member => member.id === selection) || members.find(member => member.work?.id === selection)
}

export type SwarmRoleBinding = { id: string; name: string; executor: string; duty: string; memberId?: string }

export function swarmRoleMembers(data: SwarmSnapshot, roles?: SwarmRoleBinding[], projectId?: string) {
  const members = swarmMembers(data)
  const targetProject = data.target.projectId
  const validProject = targetProject && (!projectId || projectId === targetProject) && data.memberProtocol === 1
  const currentIds = validProject ? data.currentMemberIds : undefined
  const configured = currentIds !== undefined || Boolean(roles?.some(role => role.memberId))
  if (!configured) return { members, current: members, historical: [], unbound: [], configured, unavailable: false }
  if (currentIds === null) return { members: [], current: [], historical: [], unbound: [], configured, unavailable: true }
  const confirmed = currentIds && new Set(currentIds)
  const bound = new Map<string, SwarmRoleBinding>()
  const unbound: SwarmRoleBinding[] = []
  for (const role of roles || []) {
    const member = members.find(member => member.id === role.memberId && member.registered)
    if (!validProject || !member || member.executor !== role.executor || (confirmed && !confirmed.has(member.id)) || roles!.filter(other => other.memberId === role.memberId).length !== 1) unbound.push(role)
    else bound.set(member.id, role)
  }
  const named = members.map(member => { const role = bound.get(member.id); return role ? { ...member, name: role.name, duty: role.duty } : member })
  const current = confirmed ?? bound
  return { members: named, current: named.filter(member => current.has(member.id)), historical: named.filter(member => !current.has(member.id)), unbound, configured, unavailable: false }
}
