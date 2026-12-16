import { cleanMemberName, cleanSwarmMessageText } from '../swarm-chat-model'
import { deriveMemberChatState, type SwarmTeamMember } from '../swarm-members'
import type { StudioNode, StudioTraffic, SwarmMemberChatState, SwarmPost, SwarmSnapshot } from '../swarm-protocol'

export type StudioMessageFlow = {
  id: string
  fromId: string | null
  fromName: string
  toIds: string[]
  toLabel: string
  audience: 'member' | 'group'
  isAgent: boolean
  text: string
  createdMs: number
  targetRecipient: string
}

export type StudioFeedFilter = 'agent' | 'dm' | 'all'

export function filterStudioFlows(flows: StudioMessageFlow[], filter: StudioFeedFilter): StudioMessageFlow[] {
  if (filter === 'dm') return flows.filter(flow => flow.audience === 'member')
  if (filter === 'agent') return flows.filter(flow => flow.isAgent)
  return flows
}

export type StudioActivitySummary = {
  nodes: StudioNode[]
  flows: StudioMessageFlow[]
  traffic: StudioTraffic[]
  bubbles: Record<string, { label: string; text: string; audience: 'member' | 'group' }>
}

export type StudioLabels = {
  main: string
  group: string
  human: string
  everyone: string
  working: string
  idle: string
  offline: string
}

const ALL_ALIASES = new Set(['all', 'everyone', '所有人', '大家', '全体', '全体成员'])
const MAIN_ALIASES = new Set(['main', 'leader'])
const BOUNDARY_RE = /[\s,.;:!?，。；：！？)）\]】》>、/'"@]/

function truncate(text: string, max = 72) {
  const single = text.replace(/\s+/g, ' ').trim()
  if (single.length <= max) return single
  return single.slice(0, max - 1).trimEnd() + '…'
}

function cleanText(text: string): string {
  return cleanSwarmMessageText(text, '')
}

function summarizeWork(member: SwarmTeamMember, labels: StudioLabels, chatState: SwarmMemberChatState): string {
  const summary = member.work?.attempt?.summary ? cleanText(member.work.attempt.summary) : ''
  if (chatState === 'working') {
    const title = member.work?.title?.trim()
    const goal = member.work?.goal?.trim()
    if (title && title !== member.name) return truncate(title, 44)
    if (goal) return truncate(goal.split('\n')[0] || goal, 44)
    return labels.working
  }
  if (chatState === 'offline') return labels.offline
  if (summary) return truncate(summary, 44)
  if (member.registered?.dutyPreview) return truncate(member.registered.dutyPreview, 44)
  return labels.idle
}

function extractMentionedNodes(
  text: string,
  members: { id: string; name: string; cleanName: string }[],
): { targets: string[]; main: boolean; all: boolean } {
  if (!text || !text.includes('@')) return { targets: [], main: false, all: false }
  const sorted = [...members].sort((a, b) => Math.max(b.name.length, b.cleanName.length) - Math.max(a.name.length, a.cleanName.length))
  const seen = new Set<string>()
  const targets: string[] = []
  let main = false
  let all = false

  for (let i = 0; i < text.length; i++) {
    if (text[i] !== '@') continue
    if (i > 0 && /[A-Za-z0-9_.]/.test(text[i - 1])) continue
    const after = text.slice(i + 1)
    if (!after || /\s/.test(after[0])) continue
    const token = after.match(/^([^\s,.;:!?，。；：！？)）\]】》>、/'"@]+)/)?.[1]
    if (token) {
      const lowered = token.toLowerCase()
      const end = i + 1 + token.length
      const atBoundary = end >= text.length || BOUNDARY_RE.test(text[end])
      if (atBoundary && ALL_ALIASES.has(lowered)) {
        main = true
        all = true
        for (const m of members) {
          if (!seen.has(m.id)) {
            seen.add(m.id)
            targets.push(m.id)
          }
        }
        i = end - 1
        continue
      }
      if (atBoundary && MAIN_ALIASES.has(lowered)) {
        main = true
        i = end - 1
        continue
      }
    }
    const afterFold = after.toLowerCase()
    for (const m of sorted) {
      const candidates = m.cleanName !== m.name ? [m.name, m.cleanName] : [m.name]
      let matchedLen = 0
      for (const candidate of candidates) {
        if (!candidate) continue
        if (afterFold.startsWith(candidate.toLowerCase())) {
          const end = i + 1 + candidate.length
          if (end >= text.length || BOUNDARY_RE.test(text[end])) {
            matchedLen = candidate.length
            break
          }
        }
      }
      if (matchedLen > 0) {
        if (!seen.has(m.id)) {
          seen.add(m.id)
          targets.push(m.id)
        }
        i += matchedLen
        break
      }
    }
  }
  return { targets, main, all }
}

function resolveAuthor(
  post: SwarmPost,
  members: { id: string; name: string; cleanName: string; taskId: string | null }[],
  labels: StudioLabels,
): { id: string | null; name: string } {
  if (post.authorKind === 'human' || post.author === 'human') {
    return { id: null, name: labels.human }
  }
  if (post.authorKind === 'main' || post.author === 'main') {
    return { id: 'main', name: labels.main }
  }
  if (post.taskId) {
    const byTask = members.find(m => m.taskId === post.taskId)
    if (byTask) return { id: byTask.id, name: byTask.cleanName }
  }
  const cleanAuthor = cleanMemberName(post.author)
  const byName = members.find(m => m.name === post.author || m.cleanName === cleanAuthor)
  if (byName) return { id: byName.id, name: byName.cleanName }
  return { id: null, name: cleanAuthor || post.author }
}

export function buildStudioModel(
  data: SwarmSnapshot,
  activeMembers: SwarmTeamMember[],
  labels: StudioLabels,
): StudioActivitySummary {
  const mainWorking = data.mainState === 'running' || data.mainState === 'queued'
  const mainChatState: SwarmMemberChatState = mainWorking ? 'working' : 'idle'
  const latestMainMsg = data.mainMessages[data.mainMessages.length - 1]
  const mainActivity = mainWorking
    ? labels.working
    : latestMainMsg?.text
      ? truncate(cleanText(latestMainMsg.text), 44)
      : data.goal
        ? truncate(data.goal, 44)
        : labels.idle

  const nodes: StudioNode[] = [
    {
      id: 'main',
      name: labels.main,
      executor: 'native',
      state: data.mainState || 'idle',
      chatState: mainChatState,
      activity: mainActivity,
      main: true,
    },
    ...activeMembers.slice(0, 23).map(member => {
      const chatState = member.chatState ?? deriveMemberChatState(member.state, member.registered)
      const visualState = chatState === 'working' ? 'running' : chatState === 'offline' ? 'failed' : member.state || 'idle'
      return {
        id: member.id,
        name: cleanMemberName(member.name),
        executor: member.executor,
        state: visualState,
        chatState,
        activity: summarizeWork(member, labels, chatState),
      }
    }),
  ]

  const nodeIds = new Set(nodes.map(n => n.id))
  const nameById = new Map(nodes.map(n => [n.id, n.name]))
  const memberRefs = activeMembers.map(m => ({
    id: m.id,
    name: m.name,
    cleanName: cleanMemberName(m.name),
    taskId: m.work?.task_id ?? m.registered?.taskId ?? null,
  }))

  const flows: StudioMessageFlow[] = []

  // 1. Agent-to-agent / Agent-to-Main internal direct messages
  for (const dm of data.recentDirectMessages ?? []) {
    const cleaned = cleanText(dm.text)
    if (!cleaned) continue
    const fromId = dm.authorKind === 'main' ? 'main' : dm.authorMemberId
    const fromName = dm.authorKind === 'main' ? labels.main : (fromId && nameById.get(fromId)) || cleanMemberName(dm.author)
    const toId = dm.recipientMemberId
    const toName = toId === 'main' ? labels.main : nameById.get(toId) || cleanMemberName(dm.recipientName)
    flows.push({
      id: `dm:${dm.id}`,
      fromId: fromId && nodeIds.has(fromId) ? fromId : null,
      fromName,
      toIds: nodeIds.has(toId) ? [toId] : [],
      toLabel: toName,
      audience: 'member',
      isAgent: true,
      text: truncate(cleaned, 110),
      createdMs: dm.createdMs,
      targetRecipient: toId === 'main' ? (fromId || 'main') : toId,
    })
  }

  // 2. Group chat posts (mentions, @all, explicit recipient, or agent updates)
  for (const post of data.posts.slice(-40)) {
    if (post.audience === 'member') continue
    const cleaned = cleanText(post.text)
    if (!cleaned) continue
    const author = resolveAuthor(post, memberRefs, labels)
    const mentions = extractMentionedNodes(post.text, memberRefs)
    const toIds: string[] = []
    if (post.recipientMemberId && nodeIds.has(post.recipientMemberId) && post.recipientMemberId !== author.id) {
      toIds.push(post.recipientMemberId)
    }
    for (const id of mentions.targets) {
      if (id !== author.id && nodeIds.has(id) && !toIds.includes(id)) toIds.push(id)
    }
    if (mentions.main && author.id !== 'main') {
      toIds.push('main')
    }
    // Member post without explicit mention flows toward Main coordinator on stage
    if (!toIds.length && author.id && author.id !== 'main') {
      toIds.push('main')
    }
    const toLabel = mentions.all
      ? labels.everyone
      : toIds.length > 0
        ? toIds.map(id => nameById.get(id) || id).join(', ')
        : labels.group
    const isHuman = post.authorKind === 'human' || post.author === 'human'
    flows.push({
      id: `post:${post.id}`,
      fromId: author.id && nodeIds.has(author.id) ? author.id : null,
      fromName: author.name,
      toIds,
      toLabel,
      audience: 'group',
      isAgent: !isHuman,
      text: truncate(cleaned, 110),
      createdMs: post.createdMs,
      targetRecipient: 'group',
    })
  }

  flows.sort((a, b) => b.createdMs - a.createdMs)
  const recentFlows = flows.slice(0, 20)

  // Build active 3D traffic arcs (up to 6 most recent node-to-node links)
  const traffic: StudioTraffic[] = []
  const seenEdges = new Set<string>()
  for (const flow of recentFlows) {
    if (!flow.fromId) continue
    for (const toId of flow.toIds) {
      if (toId === flow.fromId) continue
      const edgeKey = `${flow.fromId}->${toId}:${flow.audience}`
      if (seenEdges.has(edgeKey)) continue
      seenEdges.add(edgeKey)
      traffic.push({
        id: flow.id,
        fromId: flow.fromId,
        toId,
        audience: flow.audience,
        createdMs: flow.createdMs,
      })
      if (traffic.length >= 6) break
    }
    if (traffic.length >= 6) break
  }

  // Latest speech bubble per speaking node (most recent 2 active speakers)
  const bubbles: StudioActivitySummary['bubbles'] = {}
  let bubbleCount = 0
  for (const flow of recentFlows) {
    if (!flow.fromId || bubbles[flow.fromId]) continue
    bubbles[flow.fromId] = {
      label: flow.toLabel,
      text: truncate(flow.text, 34),
      audience: flow.audience,
    }
    bubbleCount++
    if (bubbleCount >= 2) break
  }

  return { nodes, flows: recentFlows, traffic, bubbles }
}
