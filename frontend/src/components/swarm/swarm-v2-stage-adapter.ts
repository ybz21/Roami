import type {
  SwarmV2Executor,
  SwarmV2MemberRole,
  SwarmV2Message,
  SwarmV2RuntimeState,
  SwarmV2Snapshot,
} from './swarm-v2-api'
import type { StudioNode, StudioTraffic } from './swarm-protocol'
import { artifactBaseName, parseSwarmV2Reply, stripInlineMarkdown } from './swarm-v2-message-format'

export type SwarmV2StageTrafficKind = 'group' | 'dm' | 'artifact' | 'tick'

export type SwarmV2StageNode = {
  id: string
  name: string
  role: SwarmV2MemberRole
  executor: SwarmV2Executor
  model: string
  state: SwarmV2RuntimeState
  paused: boolean
  hasError: boolean
}

export type SwarmV2StageFlow = {
  id: string
  kind: SwarmV2StageTrafficKind
  fromId: string | null
  fromName: string
  toIds: string[]
  toLabel: string
  text: string
  createdMs: number
  messageId?: number
  artifactId?: string
  openDMAudit?: boolean
}

export type SwarmV2StageArc = {
  id: string
  fromId: string
  toId: string
  kind: Exclude<SwarmV2StageTrafficKind, 'tick'>
  createdMs: number
  messageId?: number
  artifactId?: string
}

export type SwarmV2StageBubble = {
  nodeId: string
  fromName: string
  toLabel: string
  text: string
  kind: SwarmV2StageTrafficKind
  createdMs: number
  messageId?: number
  artifactId?: string
}

export type SwarmV2StageModel = {
  nodes: SwarmV2StageNode[]
  flows: SwarmV2StageFlow[]
  arcs: SwarmV2StageArc[]
  bubbles: Record<string, SwarmV2StageBubble>
  latestTickMs: number
  onlineCount: number
  workingCount: number
}

export type SwarmV2StageLabels = {
  you: string
  system: string
  everyone: string
  group: string
  tick: string
}

const ALL_ALIASES = new Set(['all', 'everyone', '所有人', '大家', '全体', '全体成员'])

function truncate(text: string, max = 80): string {
  const single = stripInlineMarkdown(text)
  if (single.length <= max) return single
  return single.slice(0, max - 1).trimEnd() + '…'
}

function extractBodyMentionIds(
  body: string,
  members: SwarmV2StageNode[],
): { ids: string[]; all: boolean } {
  if (!body || !body.includes('@')) return { ids: [], all: false }
  const ids: string[] = []
  const seen = new Set<string>()
  let all = false
  const regex = /(?:^|[\s，。！？、；：,.!?;:([（【])@([^\s@，。！？、；：,.!?;:)\]）】]+)/g
  let match: RegExpExecArray | null
  while ((match = regex.exec(body)) !== null) {
    const token = match[1].toLowerCase()
    if (ALL_ALIASES.has(token)) {
      all = true
      for (const member of members) {
        if (!seen.has(member.id)) {
          seen.add(member.id)
          ids.push(member.id)
        }
      }
      continue
    }
    const found = members.find(member =>
      member.name.toLowerCase() === token
      || (token === 'main' && member.role === 'main'),
    )
    if (found && !seen.has(found.id)) {
      seen.add(found.id)
      ids.push(found.id)
    }
  }
  return { ids, all }
}

export function buildSwarmV2StageModel(
  snapshot: SwarmV2Snapshot,
  labels: SwarmV2StageLabels,
  auditMessages: SwarmV2Message[] = [],
): SwarmV2StageModel {
  const activeMembers = snapshot.members
    .filter(member => !member.retired)
    .sort((a, b) => {
      if (a.role !== b.role) return a.role === 'main' ? -1 : 1
      return a.createdMs - b.createdMs
    })

  const nodes: SwarmV2StageNode[] = activeMembers.map(member => ({
    id: member.id,
    name: member.name,
    role: member.role,
    executor: member.executor,
    model: member.model,
    state: member.state,
    paused: member.paused,
    hasError: Boolean(member.lastError),
  }))

  const nodeById = new Map(nodes.map(node => [node.id, node]))
  const mainNode = nodes.find(node => node.role === 'main') || nodes[0] || null
  const flows: SwarmV2StageFlow[] = []
  let latestTickMs = 0

  // 1. Recent messages (group + audit direct/tick/cron merged by id)
  const mergedMap = new Map<number, SwarmV2Message>()
  for (const msg of snapshot.messages) mergedMap.set(msg.id, msg)
  for (const msg of auditMessages) mergedMap.set(msg.id, msg)
  const combinedMessages = [...mergedMap.values()].sort((a, b) => a.id - b.id)

  for (const msg of combinedMessages.slice(-40)) {
    const { content } = parseSwarmV2Reply(msg.body)
    const text = truncate(content || msg.body, 96)
    if (!text) continue

    if (msg.kind === 'tick' || msg.kind === 'cron') {
      if (msg.createdMs > latestTickMs) latestTickMs = msg.createdMs
      const recipientNode = msg.recipientMemberId ? nodeById.get(msg.recipientMemberId) : null
      flows.push({
        id: `tick:${msg.id}`,
        kind: 'tick',
        fromId: mainNode?.id || null,
        fromName: mainNode?.name || labels.system,
        toIds: recipientNode ? [recipientNode.id] : nodes.filter(n => n.id !== mainNode?.id).map(n => n.id),
        toLabel: recipientNode?.name || labels.everyone,
        text,
        createdMs: msg.createdMs,
        messageId: msg.id,
        openDMAudit: true,
      })
      continue
    }

    if (msg.kind === 'system') continue

    const authorNode = msg.authorMemberId ? nodeById.get(msg.authorMemberId) : null
    const fromId = authorNode ? authorNode.id : null
    const fromName = msg.authorKind === 'human'
      ? labels.you
      : authorNode?.name || msg.authorName || labels.system

    if (msg.kind === 'direct' || msg.recipientMemberId) {
      const recipientNode = msg.recipientMemberId ? nodeById.get(msg.recipientMemberId) : null
      const toIds = recipientNode && recipientNode.id !== fromId ? [recipientNode.id] : []
      flows.push({
        id: `dm:${msg.id}`,
        kind: 'dm',
        fromId,
        fromName,
        toIds,
        toLabel: recipientNode?.name || msg.recipientMemberId || labels.system,
        text,
        createdMs: msg.createdMs,
        messageId: msg.id,
        openDMAudit: true,
      })
      continue
    }

    // Group message: resolve explicit mentions or body @mentions
    const toIds: string[] = []
    for (const mentionId of msg.mentions) {
      if (nodeById.has(mentionId) && mentionId !== fromId && !toIds.includes(mentionId)) {
        toIds.push(mentionId)
      }
    }
    const bodyMentions = extractBodyMentionIds(content || msg.body, nodes)
    for (const id of bodyMentions.ids) {
      if (id !== fromId && !toIds.includes(id)) toIds.push(id)
    }
    if (!toIds.length && fromId && mainNode && fromId !== mainNode.id) {
      toIds.push(mainNode.id)
    }
    const toLabel = bodyMentions.all
      ? labels.everyone
      : toIds.length > 0
        ? toIds.map(id => nodeById.get(id)?.name || id).join(', ')
        : labels.group

    flows.push({
      id: `msg:${msg.id}`,
      kind: 'group',
      fromId,
      fromName,
      toIds,
      toLabel,
      text,
      createdMs: msg.createdMs,
      messageId: msg.id,
    })
  }

  // 2. Recent submitted artifacts (routed to Main for review)
  for (const artifact of snapshot.artifacts.slice(0, 10)) {
    const authorNode = artifact.memberId ? nodeById.get(artifact.memberId) : null
    const fromId = authorNode?.id || null
    const fromName = authorNode?.name || artifact.memberName || labels.system
    const toIds = mainNode && mainNode.id !== fromId ? [mainNode.id] : []
    const toLabel = mainNode && mainNode.id !== fromId ? mainNode.name : labels.group
    const labelText = artifact.summary
      ? `${artifactBaseName(artifact.path)} · ${artifact.summary}`
      : artifact.path

    flows.push({
      id: `art:${artifact.id}`,
      kind: 'artifact',
      fromId,
      fromName,
      toIds,
      toLabel,
      text: truncate(labelText, 96),
      createdMs: artifact.createdMs,
      artifactId: artifact.id,
    })
  }

  flows.sort((a, b) => b.createdMs - a.createdMs)
  const recentFlows = flows.slice(0, 20)

  // Deduplicated active traffic arcs (up to 6 most recent node-to-node links)
  const arcs: SwarmV2StageArc[] = []
  const seenEdges = new Set<string>()
  for (const flow of recentFlows) {
    if (flow.kind === 'tick' || !flow.fromId) continue
    for (const toId of flow.toIds) {
      if (toId === flow.fromId) continue
      const key = `${flow.fromId}->${toId}:${flow.kind}`
      if (seenEdges.has(key)) continue
      seenEdges.add(key)
      arcs.push({
        id: `${flow.id}:${toId}`,
        fromId: flow.fromId,
        toId,
        kind: flow.kind,
        createdMs: flow.createdMs,
        messageId: flow.messageId,
        artifactId: flow.artifactId,
      })
      if (arcs.length >= 6) break
    }
    if (arcs.length >= 6) break
  }

  // Latest active speech bubble (up to 2 distinct speaking members)
  const bubbles: Record<string, SwarmV2StageBubble> = {}
  let count = 0
  for (const flow of recentFlows) {
    if (!flow.fromId || bubbles[flow.fromId]) continue
    bubbles[flow.fromId] = {
      nodeId: flow.fromId,
      fromName: flow.fromName,
      toLabel: flow.toLabel,
      text: truncate(flow.text, 44),
      kind: flow.kind,
      createdMs: flow.createdMs,
      messageId: flow.messageId,
      artifactId: flow.artifactId,
    }
    count++
    if (count >= 2) break
  }

  const onlineCount = nodes.filter(node => node.state !== 'offline').length
  const workingCount = nodes.filter(node => node.state === 'working').length

  return {
    nodes,
    flows: recentFlows,
    arcs,
    bubbles,
    latestTickMs,
    onlineCount,
    workingCount,
  }
}

export function toThreeStudioNodes(nodes: SwarmV2StageNode[]): StudioNode[] {
  return nodes.map(node => {
    const studioState = node.state === 'working'
      ? 'running'
      : node.state === 'switching'
        ? 'preparing'
        : node.state === 'idle'
          ? 'healthy'
          : 'unknown'
    const chatState = node.state === 'switching' ? 'working' : node.state
    return {
      id: node.id,
      name: node.name,
      executor: node.executor,
      state: studioState,
      chatState,
      main: node.role === 'main',
    }
  })
}

export function toThreeStudioTraffic(arcs: SwarmV2StageArc[]): StudioTraffic[] {
  return arcs.map(arc => ({
    id: arc.id,
    fromId: arc.fromId,
    toId: arc.toId,
    audience: arc.kind === 'dm' ? 'member' : 'group',
    createdMs: arc.createdMs,
  }))
}
