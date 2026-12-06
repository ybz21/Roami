// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { groupClaudeLocalRecords } from './claude-local-records'
import { ChatMessage } from './Message'
import type { Msg } from './types'

vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
afterEach(cleanup)

const entry = (id: string, text: string, source?: Msg['source']): Msg => ({
  id, source, sourcePromptId: 'same-prompt', role: 'user', blocks: [{ kind: 'text', text }],
})

it('groups only trusted local records and keeps identical unclassified text in chat', () => {
  const caveat = '<local-command-caveat>Keep this literal</local-command-caveat>'
  const messages = [
    entry('a', '<command-name>/model</command-name>', 'claude_local_command'),
    entry('b', caveat),
    entry('c', 'Current model is Free', 'claude_local_output'),
    entry('d', caveat, 'claude_local_notice'),
  ]
  const grouped = groupClaudeLocalRecords(messages)
  expect(grouped[0].localRelated?.map(item => item.id)).toEqual(['c', 'd'])
  expect(grouped[1]).toBe(messages[1])
  render(<>{grouped.map(message => <ChatMessage key={message.id} m={message} side="claude" results={{}} />)}</>)
  const record = screen.getByText('/model').closest('details')!
  expect(record.open).toBe(false)
  expect(record.textContent).toContain('Current model is Free')
  expect(screen.getAllByText(caveat).some(node => !node.closest('details'))).toBe(true)
})

it('does not attach records when the trusted prompt has two possible commands', () => {
  const messages = [
    entry('a', '/model', 'claude_local_command'),
    entry('b', '/status', 'claude_local_command'),
    entry('c', 'output', 'claude_local_output'),
  ]
  expect(groupClaudeLocalRecords(messages)).toEqual(messages)
})
