// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { App } from 'antd'
import { afterEach, expect, it, vi } from 'vitest'
import { api } from '../../../api'
import type { AgentMessage } from '../workspace/agent-protocol'
import AgentConversationDialogs from './AgentConversationDialogs'

vi.mock('../../../api', () => ({ api: vi.fn() }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: 'en-US' }) }))
vi.mock('../../MobileSubPage', () => ({
  default: ({ title, onBack, children }: { title: string; onBack: () => void; children: React.ReactNode }) => (
    <div data-testid="mobile-sub-page">
      <button type="button" onClick={onBack}>{title}</button>
      {children}
    </div>
  ),
}))
vi.mock('../tasks/AgentTasks', () => ({ default: () => <div data-testid="agent-tasks-panel" /> }))
vi.mock('../memory/AgentMemory', () => ({ default: () => <div data-testid="agent-memory-panel" /> }))
vi.mock('./AgentContextDetails', () => ({
  default: ({ children }: { children?: React.ReactNode }) => <div data-testid="agent-context-panel">{children}</div>,
}))

afterEach(() => { cleanup(); vi.resetAllMocks() })

const baseProps = {
  cid: 'main',
  branch: 'b1',
  node: null,
  phone: false,
  projects: [],
  panel: null as 'tasks' | 'memory' | 'context' | null,
  onClosePanel: vi.fn(),
  workspaceTask: '',
  onSelectWorkspaceTask: vi.fn(),
  compaction: null,
  running: false,
  readOnly: false,
  onSession: vi.fn(),
  onChanged: vi.fn(),
  onSelectConversation: vi.fn(),
  onMemoryError: vi.fn(),
  onCompact: vi.fn(),
  onCancelCompaction: vi.fn(),
  onInsertCommand: vi.fn(),
  memorySource: null as AgentMessage | null,
  onCloseMemory: vi.fn(),
}

it('seeds and saves a memory from a source message', async () => {
  vi.mocked(api).mockResolvedValue({ data: { id: 'mem-1' } })
  const onCloseMemory = vi.fn()
  const longText = 'A'.repeat(100)
  const source: AgentMessage = {
    id: 'msg-1',
    branch_id: 'b1',
    seq: 1,
    role: 'assistant',
    status: 'completed',
    created_ms: 1,
    content: { text: longText },
  }
  render(
    <App>
      <AgentConversationDialogs {...baseProps} memorySource={source} onCloseMemory={onCloseMemory} />
    </App>,
  )
  const titleInput = screen.getByLabelText('agent.memoryTitle') as HTMLInputElement
  const bodyInput = screen.getByLabelText('agent.memoryBody') as HTMLTextAreaElement
  expect(titleInput.value).toBe(longText.slice(0, 80))
  expect(bodyInput.value).toBe(longText)

  fireEvent.click(screen.getByRole('button', { name: 'agent.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/agent/memories', {
    title: longText.slice(0, 80),
    body: longText,
    sourceMessageId: 'msg-1',
    conversationId: 'main',
  }))
  expect(onCloseMemory).toHaveBeenCalledOnce()
})

it('renders context command shortcuts inside MobileSubPage on phone and inserts commands', () => {
  const onInsertCommand = vi.fn()
  const onClosePanel = vi.fn()
  render(
    <App>
      <AgentConversationDialogs
        {...baseProps}
        phone
        panel="context"
        onInsertCommand={onInsertCommand}
        onClosePanel={onClosePanel}
      />
    </App>,
  )
  expect(screen.getByTestId('mobile-sub-page')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: /\/compact/ }))
  expect(onInsertCommand).toHaveBeenCalledWith('/compact ')
  expect(onClosePanel).toHaveBeenCalledOnce()
})
