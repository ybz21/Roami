import { nodeApi } from '../cluster/node-url'
import { readPersisted, writePersisted } from '../../workspace-state'
import { sessionDraftKey } from '../chat/session-draft'
import type { SwarmTeamMember } from './swarm-members'

export function memberDraft(swarmId: string, member: SwarmTeamMember) {
  const base = 'roami.swarm.draft:' + nodeApi('/agent/swarms/' + swarmId)
  try {
    for (const key of [base + ':thread:' + member.id, base]) {
      const raw = readPersisted(key)
      if (!raw) continue
      const saved = JSON.parse(raw), scope = saved.scope || saved.recipient || 'group'
      if (key === base && ![member.id, member.work?.id].includes(scope)) continue
      return { key, raw, saved }
    }
  } catch { /* An unreadable old draft cannot establish a recipient. */ }
  return null
}

export function transferMemberDraft(swarmId: string, member: SwarmTeamMember, sessionId: string) {
  try {
    const legacy = memberDraft(swarmId, member), destination = sessionDraftKey(sessionId)
    if (!legacy || typeof legacy.saved.draft !== 'string' || !legacy.saved.draft || readPersisted(destination)) return
    const marker = legacy.key + ':native-chat-migration'
    if (readPersisted(marker) === legacy.raw) return
    writePersisted(destination, legacy.saved.draft)
    writePersisted(marker, legacy.raw)
  } catch { /* Preserve the original draft if storage is unavailable. */ }
}
