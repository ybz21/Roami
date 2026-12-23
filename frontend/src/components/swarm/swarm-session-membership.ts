import { useState } from 'react'
import { usePageEffect } from '../../page-activity'
import { pollWhileVisible } from '../../visible-poll'
import { useCurrentNodeId } from '../cluster/node-url'
import { loadSwarmDirectory } from './swarm-directory'
import type { SwarmSnapshot } from './swarm-protocol'

type SwarmSession = { swarm: string; label: string }
type Membership = { sessions: Record<string, SwarmSession>; pending: Record<string, number> }
const emptyMembership: Membership = { sessions: {}, pending: {} }

export function swarmSessionMembership(groups: SwarmSnapshot[]): Membership {
  const { sessions, pending }: Membership = { sessions: {}, pending: {} }
  for (const group of groups) {
    if (group.archived) continue
    const current = group.currentWorkIds === undefined ? undefined : new Set(group.currentWorkIds)
    pending[group.id] = group.work.filter(work => (!current || current.has(work.id)) && ['queued', 'blocked'].includes(work.state)).length
    for (const session of navigationSessionIds(group)) sessions[session] = { swarm: group.id, label: group.name }
  }
  return { sessions, pending }
}

const SWARM_V2_LEGACY_SESSION_RE = /^swarm-sw-[a-z0-9-]+$/i
const SWARM_V2_SLUG_SESSION_RE = /^sw-[a-z0-9-]+-[a-z0-9-]+-[0-9a-f]{4}$/i

export function isSwarmV2SessionId(sessionId: string | null | undefined): boolean {
  const id = sessionId?.trim()
  return !!id && (SWARM_V2_LEGACY_SESSION_RE.test(id) || SWARM_V2_SLUG_SESSION_RE.test(id))
}

export function isManagedSwarmSession(sessionId: string | null | undefined, managed?: ReadonlySet<string>): boolean {
  return !!sessionId && (isSwarmV2SessionId(sessionId) || !!managed?.has(sessionId))
}

export function navigationSessionIds(group: SwarmSnapshot): string[] {
  return group.sessionIds ?? (group.work ?? []).flatMap(work => work.attempt?.sessionId ? [work.attempt.sessionId] : [])
}

export function managedSessionLabelMap(groups: SwarmSnapshot[]): Record<string, string> {
  const labels: Record<string, string> = {}
  for (const group of groups) {
    const teamName = group.name?.trim()
    const formatRole = (role: string) => (teamName ? `${teamName} · ${role}` : role)
    for (const [sid, owner] of Object.entries(group.sessionOwners || {})) {
      if (owner.role === 'main') {
        labels[sid] = formatRole('Main')
      } else if (owner.role === 'member' && owner.memberName) {
        labels[sid] = formatRole(owner.memberName)
      }
    }
    for (const member of [...(group.members || []), ...(group.retiredMembers || [])]) {
      const sid = member.provider?.sessionId
      if (sid && !labels[sid]) {
        labels[sid] = formatRole(member.name)
      }
    }
    for (const work of group.work || []) {
      const sid = work.attempt?.sessionId
      if (sid && !labels[sid]) {
        labels[sid] = formatRole(work.member_name)
      }
    }
  }
  return labels
}

export function useSwarmSessionMembership() {
  const node = useCurrentNodeId()
  const [snapshot, setSnapshot] = useState<{ node: typeof node; membership: Membership }>()
  usePageEffect(() => pollWhileVisible(async signal => {
    const groups = await loadSwarmDirectory()
    if (!signal.aborted) setSnapshot({ node, membership: swarmSessionMembership(groups) })
  }, 10000).stop, [node])
  return snapshot && snapshot.node === node ? snapshot.membership : emptyMembership
}
