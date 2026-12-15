// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import { message } from 'antd'
import AgentNativeSettings from './AgentNativeSettings'
import { agentSettings, saveAgentSettings } from '../../../agent-registry'

vi.mock('../../../agent-registry', async importOriginal => ({
  ...(await importOriginal<typeof import('../../../agent-registry')>()),
  agentSettings: vi.fn(),
  saveAgentSettings: vi.fn(),
}))
vi.mock('../../../i18n', () => ({
  useI18n: () => ({ locale: 'en-US', t: (key: string, vars?: unknown) => key + (vars ? JSON.stringify(vars) : '') }),
}))

beforeAll(() => {
  window.matchMedia = vi.fn().mockImplementation(() => ({
    matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn(),
  }))
})

beforeEach(() => {
  vi.clearAllMocks()
})

afterEach(() => {
  cleanup()
  act(() => message.destroy())
})

it('loads, edits, saves agent settings and notifies catalog listeners', async () => {
  vi.mocked(agentSettings).mockResolvedValue({
    kind: 'mcode',
    revision: 'rev-1',
    files: [{ name: 'config', path: '/home/ai/.minimax/config.yaml', format: 'yaml', content: 'logLevel: info\n', exists: true }],
  })
  vi.mocked(saveAgentSettings).mockResolvedValue({
    kind: 'mcode',
    revision: 'rev-2',
    files: [{ name: 'config', path: '/home/ai/.minimax/config.yaml', format: 'yaml', content: 'logLevel: debug\n', exists: true }],
  })
  const changed = vi.fn()
  window.addEventListener('roam:agent-models-changed', changed)
  try {
    render(<AgentNativeSettings kind="mcode" />)
    const editor = await screen.findByRole('textbox', { name: 'capabilities.settings.editorLabel' }) as HTMLTextAreaElement
    expect(editor.value).toBe('logLevel: info\n')
    expect(screen.getByText('/home/ai/.minimax/config.yaml')).toBeTruthy()
    expect(screen.getByText('YAML')).toBeTruthy()

    const save = screen.getByRole('button', { name: 'capabilities.save' }) as HTMLButtonElement
    expect(save.disabled).toBe(true)

    fireEvent.change(editor, { target: { value: 'logLevel: debug\n' } })
    expect(save.disabled).toBe(false)
    expect(screen.getByText('capabilities.settings.unsaved')).toBeTruthy()

    fireEvent.click(save)
    await waitFor(() => expect(saveAgentSettings).toHaveBeenCalledWith('mcode', {
      name: 'config', content: 'logLevel: debug\n', revision: 'rev-1',
    }))
    await screen.findByText('capabilities.settings.savedState')
    expect(changed).toHaveBeenCalledTimes(1)
  } finally {
    window.removeEventListener('roam:agent-models-changed', changed)
  }
})

it('preserves drafts across multi-file tabs and formats JSON settings', async () => {
  vi.mocked(agentSettings).mockResolvedValue({
    kind: 'pi',
    revision: 'rev-1',
    files: [
      { name: 'settings', path: '/home/ai/.pi/agent/settings.json', format: 'json', content: '{"a":1}', exists: true },
      { name: 'models', path: '/home/ai/.pi/agent/models.json', format: 'json', content: '{"providers":{}}', exists: false },
    ],
  })
  render(<AgentNativeSettings kind="pi" />)
  const editor = await screen.findByRole('textbox', { name: 'capabilities.settings.editorLabel' }) as HTMLTextAreaElement
  fireEvent.click(screen.getByRole('button', { name: 'capabilities.settings.formatJson' }))
  expect(editor.value).toBe('{\n  "a": 1\n}\n')

  fireEvent.click(screen.getByText('models.json'))
  expect(editor.value).toBe('{"providers":{}}')
  expect(screen.getByText('capabilities.settings.fileNotCreated')).toBeTruthy()

  fireEvent.click(screen.getByText('settings.json'))
  expect(editor.value).toBe('{\n  "a": 1\n}\n')

  fireEvent.click(screen.getByRole('button', { name: 'capabilities.settings.discard' }))
  expect(editor.value).toBe('{"a":1}')
})

it('shows syntax validation details and reload recovery on revision conflict', async () => {
  vi.mocked(agentSettings).mockResolvedValueOnce({
    kind: 'claude',
    revision: 'rev-1',
    files: [{ name: 'settings', path: '/home/ai/.claude/settings.json', format: 'json', content: '{}\n', exists: true }],
  })
  vi.mocked(saveAgentSettings).mockRejectedValueOnce(Object.assign(new Error('invalid'), {
    apiError: { code: 'AGENT_CONFIG_INVALID', message: 'unexpected end of JSON input' },
  }))
  render(<AgentNativeSettings kind="claude" />)
  const editor = await screen.findByRole('textbox', { name: 'capabilities.settings.editorLabel' }) as HTMLTextAreaElement
  fireEvent.change(editor, { target: { value: '{broken' } })
  fireEvent.click(screen.getByRole('button', { name: 'capabilities.save' }))
  expect(await screen.findByText('capabilities.models.error.invalidConfig (unexpected end of JSON input)')).toBeTruthy()

  vi.mocked(saveAgentSettings).mockRejectedValueOnce(Object.assign(new Error('changed'), {
    apiError: { code: 'AGENT_CONFIG_CHANGED' },
  }))
  vi.mocked(agentSettings).mockResolvedValueOnce({
    kind: 'claude',
    revision: 'rev-2',
    files: [{ name: 'settings', path: '/home/ai/.claude/settings.json', format: 'json', content: '{"updated":true}\n', exists: true }],
  })
  fireEvent.click(screen.getByRole('button', { name: 'capabilities.save' }))
  const reload = await screen.findByRole('button', { name: 'capabilities.models.reread' })
  fireEvent.click(reload)
  await waitFor(() => expect(editor.value).toBe('{"updated":true}\n'))
})
