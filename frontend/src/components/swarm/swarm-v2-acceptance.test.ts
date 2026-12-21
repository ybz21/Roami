import { describe, expect, it } from 'vitest'
import {
  dedupeArtifactsByPath,
  deriveArtifactAcceptance,
  deriveWaitingReplies,
  formatLatestGroupPreview,
  partitionArtifactsByRecency,
} from './swarm-v2-acceptance'
import { stripInlineMarkdown } from './swarm-v2-message-format'
import type { SwarmV2Artifact, SwarmV2Member, SwarmV2Message, SwarmV2Task } from './swarm-v2-api'
import {
  buildModelTitleLookup,
  filterGatewayModelsForExecutor,
  formatMemberRuntimeLabel,
  getSwarmV2Executors,
  resolveFriendlyModelName,
} from './swarm-v2-models'
import type { ModelDirectoryEntry } from '../capabilities/models/model-hub-api'

const members: SwarmV2Member[] = [
  {
    id: 'mem-main',
    name: 'Main',
    role: 'main',
    mission: 'Coordinate team',
    missionVersion: 1,
    executor: 'claude',
    model: '8262b57d-14d7-4f8c-9e01-123456789abc',
    sessionId: 'swv2-main',
    paused: false,
    retired: false,
    lastError: '',
    state: 'idle',
    createdMs: 1000,
    updatedMs: 1000,
  },
  {
    id: 'mem-x',
    name: 'XOps',
    role: 'member',
    mission: 'Write posts',
    missionVersion: 1,
    executor: 'codex',
    model: 'gpt-5.4',
    sessionId: 'swv2-x',
    paused: false,
    retired: false,
    lastError: '',
    state: 'working',
    createdMs: 2000,
    updatedMs: 2000,
  },
]

const memberById = new Map(members.map(m => [m.id, m]))

describe('swarm-v2-acceptance', () => {
  const artifact: SwarmV2Artifact = {
    id: 'art-1',
    taskId: 'task-1',
    memberId: 'mem-x',
    memberName: 'XOps',
    path: 'materials/launch-post.md',
    summary: 'Launch post',
    sha256: 'abc',
    bytes: 512,
    createdMs: 1000,
  }

  it('derives acceptance purely from chat history and handles change requests', () => {
    const submittedMsg: SwarmV2Message = {
      id: 1,
      kind: 'group',
      authorKind: 'member',
      authorMemberId: 'mem-x',
      authorName: 'XOps',
      recipientMemberId: '',
      body: 'Submitted materials/launch-post.md for review',
      mentions: [],
      hopCount: 0,
      createdMs: 1100,
    }
    expect(deriveArtifactAcceptance(artifact, [submittedMsg], memberById, '你').verified).toBe(false)

    const approvedMsg: SwarmV2Message = {
      id: 2,
      kind: 'group',
      authorKind: 'human',
      authorMemberId: '',
      authorName: 'Human',
      recipientMemberId: '',
      body: '@XOps launch-post.md 可以，通过。',
      mentions: ['mem-x'],
      hopCount: 0,
      createdMs: 1200,
    }
    const rec = deriveArtifactAcceptance(artifact, [submittedMsg, approvedMsg], memberById, '你')
    expect(rec.verified).toBe(true)
    expect(rec.confirmedBy).toBe('你')
    expect(rec.confirmedMs).toBe(1200)

    const changeRequestMsg: SwarmV2Message = {
      id: 3,
      kind: 'group',
      authorKind: 'human',
      authorMemberId: '',
      authorName: 'Human',
      recipientMemberId: '',
      body: '关于 launch-post.md 的修改意见：请补充链接',
      mentions: [],
      hopCount: 0,
      createdMs: 1300,
    }
    expect(deriveArtifactAcceptance(artifact, [submittedMsg, approvedMsg, changeRequestMsg], memberById, '你').verified).toBe(false)
  })

  it('derives waiting replies from needHuman tasks and unanswered @human messages', () => {
    const tasks: SwarmV2Task[] = [
      {
        id: 't1',
        title: 'Approve domain',
        description: 'Confirm URL',
        assigneeMemberId: 'mem-x',
        status: 'doing',
        needHuman: true,
        version: 1,
        createdBy: 'mem-x',
        createdMs: 1000,
        updatedMs: 1500,
      },
      {
        id: 't2',
        title: 'Done task',
        description: '',
        assigneeMemberId: 'mem-x',
        status: 'done',
        needHuman: true,
        version: 1,
        createdBy: 'mem-x',
        createdMs: 1000,
        updatedMs: 1600,
      },
    ]
    const msgs: SwarmV2Message[] = [
      {
        id: 10,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        recipientMemberId: '',
        body: '@human should we publish tonight?',
        mentions: ['human'],
        hopCount: 0,
        createdMs: 2000,
      },
    ]
    const waiting = deriveWaitingReplies(tasks, msgs, memberById, 'System')
    expect(waiting).toHaveLength(2)
    expect(waiting[0].kind).toBe('message')
    expect(waiting[1].kind).toBe('task')

    // Once human replies after msg 10, the @human ask is resolved
    const afterReply = deriveWaitingReplies(tasks, [
      ...msgs,
      {
        id: 11,
        kind: 'group',
        authorKind: 'human',
        authorMemberId: '',
        authorName: 'Human',
        recipientMemberId: '',
        body: 'Yes, publish tonight',
        mentions: [],
        hopCount: 0,
        createdMs: 2100,
      },
    ], memberById, 'System')
    expect(afterReply).toHaveLength(1)
    expect(afterReply[0].kind).toBe('task')
  })

  it('deduplicates unanswered @human/@你 messages per member and includes blocked tasks', () => {
    const tasks: SwarmV2Task[] = [
      {
        id: 't-blocked',
        title: 'Waiting on API key',
        description: 'Need prod token',
        assigneeMemberId: 'mem-x',
        status: 'blocked',
        needHuman: false,
        version: 1,
        createdBy: 'mem-x',
        createdMs: 1000,
        updatedMs: 1200,
      },
    ]
    const msgs: SwarmV2Message[] = [
      {
        id: 10,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        recipientMemberId: '',
        body: '@human first question',
        mentions: ['human'],
        hopCount: 0,
        createdMs: 2000,
      },
      {
        id: 12,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        recipientMemberId: '',
        body: '@你 latest question',
        mentions: ['你'],
        hopCount: 0,
        createdMs: 3000,
      },
      {
        id: 13,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-x',
        authorName: 'XOps',
        recipientMemberId: '',
        body: '@human need copy signoff',
        mentions: ['human'],
        hopCount: 0,
        createdMs: 2500,
      },
    ]
    const waiting = deriveWaitingReplies(tasks, msgs, memberById, 'System')
    expect(waiting.map(item => item.id)).toEqual(['msg:12', 'msg:13', 'task:t-blocked'])
    expect(waiting[0].text).toBe('@你 latest question')
  })

  it('deduplicates artifacts by (taskId, normalizedPath) keeping newest per task and preserving cross-task duplicates', () => {
    const now = new Date(2026, 11, 18, 15, 0, 0).getTime()
    const todayMorning = new Date(2026, 11, 18, 9, 30, 0).getTime()
    const yesterday = new Date(2026, 11, 17, 22, 0, 0).getTime()
    const list: SwarmV2Artifact[] = [
      { ...artifact, id: 'a-old', taskId: 'task-1', path: '/workspace/proj/materials/launch-post.md', createdMs: yesterday },
      { ...artifact, id: 'a-new', taskId: 'task-1', path: 'materials/launch-post.md', createdMs: todayMorning },
      { ...artifact, id: 'a-other-task', taskId: 'task-2', path: 'materials/launch-post.md', createdMs: todayMorning - 1000 },
      { ...artifact, id: 'a-slash', taskId: '', path: '/docs/report.md/', createdMs: yesterday },
      { ...artifact, id: 'a-slash-dup', taskId: '', path: 'docs/report.md', createdMs: yesterday - 1000 },
    ]
    const deduped = dedupeArtifactsByPath(list, '/workspace/proj')
    expect(deduped.map(a => a.id)).toEqual(['a-new', 'a-other-task', 'a-slash'])

    const { today, earlier } = partitionArtifactsByRecency(deduped, now)
    expect(today.map(a => a.id)).toEqual(['a-new', 'a-other-task'])
    expect(earlier.map(a => a.id)).toEqual(['a-slash'])
  })

  it('formats latest group chat preview ignoring direct and tick messages', () => {
    const msgs: SwarmV2Message[] = [
      {
        id: 1,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        recipientMemberId: '',
        body: 'Ready to launch **v2**',
        mentions: [],
        hopCount: 0,
        createdMs: 1000,
      },
      {
        id: 2,
        kind: 'direct',
        authorKind: 'member',
        authorMemberId: 'mem-x',
        authorName: 'XOps',
        recipientMemberId: 'mem-main',
        body: 'Private DM',
        mentions: [],
        hopCount: 0,
        createdMs: 2000,
      },
    ]
    const preview = formatLatestGroupPreview(msgs, memberById, '你', '系统')
    expect(preview).toEqual({ text: 'Main: Ready to launch v2', createdMs: 1000 })
  })
})

describe('swarm-v2-models', () => {
  const entries: ModelDirectoryEntry[] = [
    {
      id: '8262b57d-14d7-4f8c-9e01-123456789abc',
      name: 'Claude Opus 4.6',
      gatewayModelId: 'roami/opus-4.6',
      kind: 'single',
      protocol: 'anthropic-messages',
      configured: true,
      enabled: true,
      freeOnly: false,
      capabilities: {},
    },
    {
      id: 'gw-codex-54',
      name: 'GPT-5.4',
      gatewayModelId: 'roami/gpt-5.4',
      kind: 'single',
      protocol: 'openai-responses',
      configured: true,
      enabled: true,
      freeOnly: false,
      capabilities: {},
    },
  ]

  it('supports all 7 executors and filters gateway models by executor capability', () => {
    const executors = getSwarmV2Executors()
    expect(executors.map(e => e.id)).toEqual([
      'claude',
      'codex',
      'mcode',
      'opencode',
      'pi',
      'antigravity',
      'native',
    ])

    expect(filterGatewayModelsForExecutor(entries, 'claude').map(e => e.id)).toEqual([
      '8262b57d-14d7-4f8c-9e01-123456789abc',
    ])
    expect(filterGatewayModelsForExecutor(entries, 'codex').map(e => e.id)).toEqual([
      'gw-codex-54',
    ])
    expect(filterGatewayModelsForExecutor(entries, 'native')).toHaveLength(2)
  })

  it('resolves catalog UUIDs to friendly display names and never leaks raw UUIDs', () => {
    const lookup = buildModelTitleLookup(null, entries)
    expect(resolveFriendlyModelName('8262b57d-14d7-4f8c-9e01-123456789abc', lookup)).toBe('Claude Opus 4.6')
    expect(resolveFriendlyModelName('aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee', lookup)).toBe('')
    expect(formatMemberRuntimeLabel('claude', 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee', lookup)).toBe('Claude')
    expect(formatMemberRuntimeLabel('claude', '8262b57d-14d7-4f8c-9e01-123456789abc', lookup)).toBe('Claude · Claude Opus 4.6')
  })

  it('strips inline markdown cleanly while preserving readable text and identifiers', () => {
    expect(stripInlineMarkdown('# Title\n> Check **launch-post.md** and __copy__ in `materials/a_b.md` via [Docs](https://roami.dev)'))
      .toBe('Title Check launch-post.md and copy in materials/a_b.md via Docs')
    expect(stripInlineMarkdown('snake_case_id and 2 * 3 = 6')).toBe('snake_case_id and 2 * 3 = 6')
  })
})
