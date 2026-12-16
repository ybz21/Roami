import { describe, expect, it } from 'vitest'
import { buildStudioModel, filterStudioFlows } from './studio-activity'
import type { SwarmTeamMember } from '../swarm-members'
import type { SwarmSnapshot } from '../swarm-protocol'

const labels = {
  main: 'Main',
  group: 'Group',
  human: 'You',
  everyone: 'Everyone',
  working: 'Working',
  idle: 'Idle',
  offline: 'Offline',
}

describe('buildStudioModel', () => {
  it('projects member activities, internal DMs, and group @mentions into 3D traffic and bubbles', () => {
    const members: SwarmTeamMember[] = [
      {
        id: 'm-writer',
        name: 'Writer',
        executor: 'codex',
        duty: 'Write posts',
        state: 'running',
        chatState: 'working',
        model: 'gpt-5.4',
        work: {
          id: 'w-writer',
          member_name: 'Writer',
          executor: 'codex',
          title: 'Draft launch post',
          goal: 'Draft launch post',
          acceptance: 'Clean copy',
          integration: 0,
          task_id: 't-writer',
          revision: 1,
          state: 'running',
          dispatch_error: null,
          dependencies: [],
          attempt: null,
          memberId: 'm-writer',
        },
        registered: {
          id: 'm-writer',
          swarm_id: 'sw-1',
          name: 'Writer',
          executor: 'codex',
          dutyPreview: 'Write posts',
          workId: 'w-writer',
          taskId: 't-writer',
          taskRevision: 1,
          state: 'running',
          memoryPath: '',
          roundCount: 1,
          chatState: 'working',
        },
        roundCount: 1,
      },
      {
        id: 'm-editor',
        name: 'Editor',
        executor: 'claude',
        duty: 'Review copy',
        state: 'idle',
        chatState: 'idle',
        model: 'claude-sonnet-4-6',
        registered: {
          id: 'm-editor',
          swarm_id: 'sw-1',
          name: 'Editor',
          executor: 'claude',
          dutyPreview: 'Review copy',
          workId: null,
          taskId: null,
          taskRevision: null,
          state: 'idle',
          memoryPath: '',
          roundCount: 0,
          chatState: 'idle',
        },
        roundCount: 0,
      },
    ]

    const data: SwarmSnapshot = {
      id: 'sw-1',
      name: 'Launch',
      goal: 'Ship announcement',
      mainConversationId: 'c-main',
      revision: 2,
      sequence: 10,
      mainState: 'idle',
      paused: false,
      archived: false,
      state: 'running',
      target: { kind: 'general' },
      work: [],
      posts: [
        {
          id: 20,
          author: 'human',
          authorKind: 'human',
          text: '都干啥了',
          createdMs: 1000,
        },
        {
          id: 21,
          author: 'Writer',
          authorKind: 'member',
          taskId: 't-writer',
          text: '初稿写好了，请 @Editor 帮看下',
          createdMs: 2000,
        },
      ],
      recentDirectMessages: [
        {
          id: 22,
          author: 'Writer',
          authorKind: 'member',
          authorMemberId: 'm-writer',
          recipientMemberId: 'm-editor',
          recipientName: 'Editor',
          text: '私下先对齐一下标题风格',
          createdMs: 3000,
        },
      ],
      mainMessages: [],
    }

    const model = buildStudioModel(data, members, labels)

    // 1. "Who is working" nodes
    expect(model.nodes.map(n => [n.id, n.chatState, n.activity])).toEqual([
      ['main', 'idle', 'Ship announcement'],
      ['m-writer', 'working', 'Draft launch post'],
      ['m-editor', 'idle', 'Review copy'],
    ])

    // 2. "Who said what" flows sorted newest first (DM before agent group mention before human post)
    expect(model.flows).toHaveLength(3)
    expect(model.flows[0]).toMatchObject({
      id: 'dm:22',
      fromId: 'm-writer',
      toIds: ['m-editor'],
      audience: 'member',
      isAgent: true,
      toLabel: 'Editor',
    })
    expect(model.flows[1]).toMatchObject({
      id: 'post:21',
      fromId: 'm-writer',
      toIds: ['m-editor'],
      audience: 'group',
      isAgent: true,
      toLabel: 'Editor',
    })
    expect(model.flows[2]).toMatchObject({
      id: 'post:20',
      fromId: null,
      audience: 'group',
      isAgent: false,
    })

    // 2b. Feed filter modes: agent (default), dm, all
    expect(filterStudioFlows(model.flows, 'agent').map(flow => flow.id)).toEqual(['dm:22', 'post:21'])
    expect(filterStudioFlows(model.flows, 'dm').map(flow => flow.id)).toEqual(['dm:22'])
    expect(filterStudioFlows(model.flows, 'all').map(flow => flow.id)).toEqual(['dm:22', 'post:21', 'post:20'])

    // 3. 3D traffic preserves separate group and DM arcs between the same two robots
    expect(model.traffic).toEqual([
      { id: 'dm:22', fromId: 'm-writer', toId: 'm-editor', audience: 'member', createdMs: 3000 },
      { id: 'post:21', fromId: 'm-writer', toId: 'm-editor', audience: 'group', createdMs: 2000 },
    ])

    // 4. Floating speech bubble appears above latest speaker
    expect(model.bubbles['m-writer']).toMatchObject({
      audience: 'member',
      label: 'Editor',
    })
  })
})
