import { describe, expect, it } from 'vitest'
import type { SwarmV2Snapshot } from './swarm-v2-api'
import { buildSwarmV2StageModel } from './swarm-v2-stage-adapter'
import { applySwarmV2Event } from './useSwarmV2'

const LABELS = {
  you: 'You',
  system: 'System',
  everyone: 'all',
  group: 'Group chat',
  tick: 'Idle check',
}

function createBaseSnapshot(): SwarmV2Snapshot {
  return {
    swarm: {
      id: 'sw-stage-1',
      name: 'Launch Squad',
      projectId: 'proj-1',
      projectDir: '/workspace/launch',
      paused: false,
      archived: false,
      createdMs: 1000,
      updatedMs: 2000,
    },
    members: [
      {
        id: 'mem-main',
        name: 'Main',
        role: 'main',
        mission: 'Coordinate team',
        missionVersion: 1,
        executor: 'claude',
        model: 'claude-opus-4-6',
        sessionId: 'sess-main',
        paused: false,
        retired: false,
        lastError: '',
        state: 'idle',
        createdMs: 1001,
        updatedMs: 1001,
      },
      {
        id: 'mem-ops',
        name: 'Ops',
        role: 'member',
        mission: 'Run campaign ops',
        missionVersion: 1,
        executor: 'codex',
        model: 'gpt-5.3-codex',
        sessionId: 'sess-ops',
        paused: false,
        retired: false,
        lastError: '',
        state: 'working',
        createdMs: 1002,
        updatedMs: 1002,
      },
      {
        id: 'mem-data',
        name: 'Analyst',
        role: 'member',
        mission: 'Track KPIs',
        missionVersion: 1,
        executor: 'mcode',
        model: 'qwen3-coder',
        sessionId: '',
        paused: false,
        retired: false,
        lastError: '',
        state: 'offline',
        createdMs: 1003,
        updatedMs: 1003,
      },
      {
        id: 'mem-retired',
        name: 'OldMember',
        role: 'member',
        mission: 'Retired',
        missionVersion: 1,
        executor: 'claude',
        model: '',
        sessionId: '',
        paused: false,
        retired: true,
        lastError: '',
        state: 'offline',
        createdMs: 1004,
        updatedMs: 1004,
      },
    ],
    tasks: [],
    artifacts: [],
    crons: [],
    messages: [],
    messagesLoaded: true,
  }
}

describe('buildSwarmV2StageModel', () => {
  it('excludes retired members, orders main first, and summarizes online/working counts', () => {
    const model = buildSwarmV2StageModel(createBaseSnapshot(), LABELS)
    expect(model.nodes.map(n => n.id)).toEqual(['mem-main', 'mem-ops', 'mem-data'])
    expect(model.onlineCount).toBe(2)
    expect(model.workingCount).toBe(1)
  })

  it('derives group, peer DM, artifact delivery arcs, speech bubbles, and tick wave from live SSE events', () => {
    let snap = createBaseSnapshot()

    // 1. Group @mention message from Main -> Ops
    snap = applySwarmV2Event(snap, {
      type: 'message.created',
      payload: {
        id: 11,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        recipientMemberId: '',
        body: '@Ops please prepare today’s campaign update',
        mentions: ['mem-ops'],
        hopCount: 0,
        createdMs: 5000,
      },
    })

    // 2. Peer DM from Ops -> Analyst
    snap = applySwarmV2Event(snap, {
      type: 'message.created',
      payload: {
        id: 12,
        kind: 'direct',
        authorKind: 'member',
        authorMemberId: 'mem-ops',
        authorName: 'Ops',
        recipientMemberId: 'mem-data',
        body: 'Can you share the latest conversion rate?',
        mentions: [],
        hopCount: 1,
        createdMs: 6000,
      },
    })

    // 3. Artifact submission by Ops -> routed to Main
    snap = applySwarmV2Event(snap, {
      type: 'artifact.created',
      payload: {
        id: 'art-42',
        taskId: 'task-1',
        memberId: 'mem-ops',
        memberName: 'Ops',
        path: 'reports/daily-metrics.md',
        summary: 'Daily KPI snapshot',
        sha256: 'abcdef123456',
        bytes: 1024,
        createdMs: 7000,
      },
    })

    // 4. Idle Tick event
    snap = applySwarmV2Event(snap, {
      type: 'message.created',
      payload: {
        id: 13,
        kind: 'tick',
        authorKind: 'system',
        authorMemberId: '',
        authorName: 'system',
        recipientMemberId: '',
        body: 'Idle check: 1 open task remaining',
        mentions: [],
        hopCount: 0,
        createdMs: 8000,
      },
    })

    const model = buildSwarmV2StageModel(snap, LABELS)

    expect(model.latestTickMs).toBe(8000)
    expect(model.flows[0].kind).toBe('tick')
    expect(model.arcs).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ fromId: 'mem-ops', toId: 'mem-main', kind: 'artifact', artifactId: 'art-42' }),
        expect.objectContaining({ fromId: 'mem-ops', toId: 'mem-data', kind: 'dm', messageId: 12 }),
        expect.objectContaining({ fromId: 'mem-main', toId: 'mem-ops', kind: 'group', messageId: 11 }),
      ]),
    )
    expect(model.bubbles['mem-main']).toBeTruthy()
    expect(model.bubbles['mem-ops']).toBeTruthy()
    expect(model.bubbles['mem-ops'].kind).toBe('artifact')
  })
})
