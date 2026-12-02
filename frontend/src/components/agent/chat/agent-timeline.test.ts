import { expect, it } from 'vitest'
import { agentTimeline, groupAgentTimeline } from './agent-timeline'
import { modelLabel } from './agent-models'
import type { AgentActivityItem, AgentMessage } from '../workspace/agent-protocol'
const message = (id: string, created_ms: number, text = id): AgentMessage => ({ id, branch_id: 'b', role: 'assistant', seq: created_ms, created_ms, status: 'completed', content: { text } })
const step = (id: string, startedMs: number): AgentActivityItem => ({ id, kind: 'tool', name: 'shell', state: 'running', anchorMessageId: 'empty', startedMs, updatedMs: startedMs })
it('keeps reply review and delivery plumbing out of chat while preserving turn failures and task progress', () => {
  const preview = { ...message('draft', 2, ''), content: { replyPreview: { text: 'Queued research', state: 'checking' as const, clipped: false } } }
  const tools = ['reply', 'task_reply', 'task_queue_reply', 'ask_user'].flatMap(name => ['running', 'succeeded', 'failed', 'unknown'].map(state => ({ ...step(name + state, 3), name, state })))
  const failure = { ...step('failure', 4), kind: 'turn' as const, name: 'reply', state: 'failed' }
  const task = { ...step('task', 1), kind: 'task' as const, name: 'claude' }
  expect(agentTimeline([preview], [...tools, failure, task]).map(entry => entry.id)).toEqual(['task', 'draft', 'failure'])
  expect(agentTimeline([message('answer', 5)], tools).map(entry => entry.id)).toEqual(['answer'])
})
it('keeps actions between replies and later background actions after subsequent messages', () => {
  expect(agentTimeline([message('first', 1), message('empty', 2, ''), message('reply', 5)], [step('later-child', 8), step('command', 3)]).map(e => e.id)).toEqual(['first', 'command', 'reply', 'later-child'])
})
it.each(['running', 'succeeded', 'failed', 'unknown', 'blocked'])('keeps %s delegated tools in records while chat retains Main calls, task status and results', state => {
  const main = { ...step('main-delegate', 1), name: 'delegate', state }
  const task = { ...step('task', 2), kind: 'task' as const, taskId: 'task', state }
  const child = { ...step('child', 3), taskId: 'task', state }
  const nested = { ...step('nested', 4), taskId: 'child-task', parentTaskId: 'task', state }
  const parentOnly = { ...step('parent-only', 5), parentTaskId: 'task', state }
  const activities = [main, task, child, nested, parentOnly]
  const original = structuredClone(activities)
  const entries = groupAgentTimeline(agentTimeline([message('result', 6)], activities))
  expect(entries.map(entry => entry.id)).toEqual(['main-delegate', 'result'])
  expect(entries[0].activities).toEqual([main, task])
  expect(activities).toEqual(original)
})
it('renders legacy history without timestamps using the original tool-call anchor', () => {
  const messages = [message('first', 1), message('empty', 2, ''), message('reply', 5)].map(({ created_ms: _time, ...m }) => m)
  expect(agentTimeline(messages, [step('command', 3)]).map(e => e.id)).toEqual(['first', 'command', 'reply'])
})
it('uses one Unicode-safe middle ellipsis rule for model labels and keeps short names complete', () => {
  expect(modelLabel('deepseek-4.1-flash')).toBe('deepseek…1-flash')
  expect(modelLabel('blade-35b')).toBe('blade-35b')
  expect(modelLabel('provider/a-very-long-model-name-1234567')).toBe('provider…1234567')
})


it('groups consecutive activities without moving them past user or assistant messages', () => {
  const first = { id: 'a', kind: 'tool', name: 'read', state: 'succeeded', startedMs: 1, updatedMs: 1, anchorMessageId: 'm' } as const
  const message = { id: 'reply', branch_id: 'b', role: 'assistant', status: 'completed', seq: 1, content: { text: 'Reply' } }
  const grouped = groupAgentTimeline([{ id: 'a', activity: first }, { id: 'b', activity: { ...first, id: 'b' } }, { id: 'reply', message }, { id: 'c', activity: { ...first, id: 'c' } }])
  expect(grouped.map(group => group.id)).toEqual(['a', 'reply', 'c'])
  expect(grouped[0].activities?.map(item => item.id)).toEqual(['a', 'b'])
  expect(grouped[1].message).toBe(message)
})
