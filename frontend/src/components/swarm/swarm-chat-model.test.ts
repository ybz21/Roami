import { describe, expect, it } from 'vitest'
import {
  activeMentionAtCursor,
  cleanMemberName,
  cleanSwarmMessageText,
  collectSwarmDeliverables,
  matchMentionInText,
  shortModelName,
  shouldGroupWithPrevious,
} from './swarm-chat-model'
import type { SwarmTeamMember } from './swarm-members'

describe('swarm-chat-model', () => {
  it('shortens model names cleanly and filters UUIDs or long hex IDs', () => {
    expect(shortModelName('anthropic/claude-sonnet-4-5-20250929')).toBe('claude-sonnet-4-5')
    expect(shortModelName('openai/gpt-5.4')).toBe('gpt-5.4')
    expect(shortModelName('8262b57d-14d7-46c6-a394-97ecdd0c0d21')).toBe('')
    expect(shortModelName('provider/8262b57d-14d7-46c6-a394-97ecdd0c0d21')).toBe('')
    expect(shortModelName('0123456789abcdef0123456789abcdef')).toBe('')
    expect(shortModelName('sw-0123456789abcdef0123456789abcdef')).toBe('')
    expect(shortModelName('8262b57d-14d7-46c6-a394')).toBe('')
    expect(shortModelName('  ')).toBe('')
    expect(shortModelName(null)).toBe('')
  })

  it('strips derived -r suffixes from display names', () => {
    expect(cleanMemberName('x-content-r2')).toBe('x-content')
    expect(cleanMemberName('analyst')).toBe('analyst')
  })

  it('cleans execution report prefixes and redacts internal IDs', () => {
    expect(cleanSwarmMessageText('执行回报：完成 sw-0123456789abcdef0123456789abcdef', '[ID]')).toBe('完成 [ID]')
    expect(cleanSwarmMessageText('执行器报告：已同步完成', '[ID]')).toBe('已同步完成')
    expect(cleanSwarmMessageText('[Execution report] All checks passed', '[ID]')).toBe('All checks passed')
    expect(cleanSwarmMessageText('Executor report: Ready', '[ID]')).toBe('Ready')
  })

  it('groups consecutive same-author messages within 3 minutes', () => {
    const base = { authorKind: 'member', authorName: 'analyst', time: 100_000 }
    expect(shouldGroupWithPrevious(base, { ...base, time: 280_000 })).toBe(true)
    expect(shouldGroupWithPrevious(base, { ...base, time: 280_001 })).toBe(false)
    expect(shouldGroupWithPrevious(base, { ...base, authorName: 'writer', time: 110_000 })).toBe(false)
    expect(shouldGroupWithPrevious(base, { ...base, time: 110_000, replyTo: 1 })).toBe(false)
  })

  it('detects mid-sentence @mention at any cursor position', () => {
    expect(activeMentionAtCursor('请 @ana 看一下', 6)).toEqual({ start: 2, end: 6, query: 'ana' })
    expect(activeMentionAtCursor('test@example.com', 16)).toBeNull()
    expect(activeMentionAtCursor('hello，@le', 9)).toEqual({ start: 6, end: 9, query: 'le' })
  })

  it('matches mid-sentence and start-of-line member mentions', () => {
    const members: SwarmTeamMember[] = [
      { id: 'm1', name: '数据分析', executor: 'claude', duty: 'Analyze', state: 'idle' },
      { id: 'm2', name: '运营', executor: 'claude', duty: 'Ops', state: 'idle' },
    ]
    expect(matchMentionInText('帮我请 @数据分析 看下数据', members)?.matches.map(m => m.id)).toEqual(['m1'])
    expect(matchMentionInText('@leader 总结一下', members)?.addressedMain).toBe(true)
    expect(matchMentionInText('@所有人 大家都在干啥', members)).toMatchObject({ addressedMain: true, addressedAll: true })
    expect(matchMentionInText('@all status?', members)).toMatchObject({ addressedMain: true, addressedAll: true })
    const multi = matchMentionInText('@数据分析 @运营 同步一下', members)
    expect(multi?.multi).toBe(true)
    expect(multi?.matches.map(m => m.id)).toEqual(['m1', 'm2'])
  })

  it('collects deduplicated deliverables across tasks', () => {
    const items = collectSwarmDeliverables([
      {
        id: 'w1', member_name: 'analyst-r2', executor: 'claude', title: 'Report', goal: '', acceptance: '', integration: 0,
        task_id: 't1', revision: 1, state: 'succeeded', dispatch_error: null, dependencies: [], attempt: null,
        evidence: {
          artifacts: [
            { id: 'a1', name: 'summary.md', mimeType: 'text/markdown', sizeBytes: 10, sha256: 'x', downloadUrl: '/a1' },
            { id: 'a1', name: 'summary.md', mimeType: 'text/markdown', sizeBytes: 10, sha256: 'x', downloadUrl: '/a1' },
          ],
          verification: null,
        },
      },
    ])
    expect(items).toHaveLength(1)
    expect(items[0].name).toBe('summary.md')
  })
})
