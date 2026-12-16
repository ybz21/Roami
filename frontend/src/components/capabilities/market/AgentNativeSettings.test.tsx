// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import { message } from 'antd'
import AgentNativeSettings from './AgentNativeSettings'
import {
  agentGatewayInject,
  agentSettings,
  previewAgentGatewayInject,
  runAgentGatewayInject,
  saveAgentGatewayInject,
  saveAgentSettings,
} from '../../../agent-registry'

vi.mock('../../../agent-registry', async importOriginal => ({
  ...(await importOriginal<typeof import('../../../agent-registry')>()),
  agentSettings: vi.fn(),
  saveAgentSettings: vi.fn(),
  agentGatewayInject: vi.fn(),
  saveAgentGatewayInject: vi.fn(),
  previewAgentGatewayInject: vi.fn(),
  runAgentGatewayInject: vi.fn(),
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
    files: [{ name: 'config', path: '~/.minimax/config.yaml', format: 'yaml', content: 'logLevel: info\n', exists: true }],
  })
  vi.mocked(saveAgentSettings).mockResolvedValue({
    kind: 'mcode',
    revision: 'rev-2',
    files: [{ name: 'config', path: '~/.minimax/config.yaml', format: 'yaml', content: 'logLevel: debug\n', exists: true }],
  })
  const changed = vi.fn()
  window.addEventListener('roam:agent-models-changed', changed)
  try {
    render(<AgentNativeSettings kind="mcode" />)
    const editor = await screen.findByRole('textbox', { name: 'capabilities.settings.editorLabel' }) as HTMLTextAreaElement
    expect(editor.value).toBe('logLevel: info\n')
    expect(screen.getByText('~/.minimax/config.yaml')).toBeTruthy()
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
      { name: 'settings', path: '~/.pi/agent/settings.json', format: 'json', content: '{"a":1}', exists: true },
      { name: 'models', path: '~/.pi/agent/models.json', format: 'json', content: '{"providers":{}}', exists: false },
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
    files: [{ name: 'settings', path: '~/.claude/settings.json', format: 'json', content: '{}\n', exists: true }],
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
    files: [{ name: 'settings', path: '~/.claude/settings.json', format: 'json', content: '{"updated":true}\n', exists: true }],
  })
  fireEvent.click(screen.getByRole('button', { name: 'capabilities.save' }))
  const reload = await screen.findByRole('button', { name: 'capabilities.models.reread' })
  fireEvent.click(reload)
  await waitFor(() => expect(editor.value).toBe('{"updated":true}\n'))
})

it('switches to gateway inject script tab, previews diff, runs inject, and saves custom script', async () => {
  vi.mocked(agentSettings).mockResolvedValue({
    kind: 'mcode',
    revision: 'rev-1',
    files: [{ name: 'config', path: '~/.minimax/config.yaml', format: 'yaml', content: 'permissionMode: off\n', exists: true }],
  })
  vi.mocked(agentGatewayInject).mockResolvedValue({
    kind: 'mcode',
    script: '#!/usr/bin/env bash\necho default\n',
    isDefault: true,
    enabled: true,
    autoSync: true,
    autoOnLaunch: true,
    revision: 's-1',
    targetPaths: ['~/.minimax/config.yaml'],
    gatewayReady: true,
    gatewayConnected: true,
    gatewayBaseUrl: 'http://127.0.0.1:41155/v1',
    gatewayModelsUrl: 'http://127.0.0.1:41155/v1/models',
    defaultModel: 'roami-default',
    providerId: 'roami_demo',
    keyDisabled: false,
  })
  vi.mocked(previewAgentGatewayInject).mockResolvedValue({
    kind: 'mcode',
    dryRun: true,
    applied: false,
    changed: true,
    exitCode: 0,
    durationMs: 42,
    stdout: 'mcode: injected 2 live models',
    stderr: '',
    files: [{
      name: 'config',
      path: '~/.minimax/config.yaml',
      format: 'yaml',
      changed: true,
      diff: '--- ~/.minimax/config.yaml\n+++ ~/.minimax/config.yaml\n@@ -1,1 +1,2 @@\n permissionMode: off\n+defaultModel: custom_provider:roami_demo/roami-default',
    }],
  })
  vi.mocked(runAgentGatewayInject).mockResolvedValue({
    kind: 'mcode',
    dryRun: false,
    applied: true,
    changed: true,
    exitCode: 0,
    durationMs: 55,
    stdout: 'mcode: injected 2 live models',
    stderr: '',
    files: [],
  })
  vi.mocked(saveAgentGatewayInject).mockResolvedValue({
    kind: 'mcode',
    script: '#!/usr/bin/env bash\necho custom\n',
    isDefault: false,
    enabled: true,
    autoSync: true,
    autoOnLaunch: true,
    revision: 's-2',
    targetPaths: ['~/.minimax/config.yaml'],
    gatewayReady: true,
    gatewayConnected: true,
    gatewayBaseUrl: 'http://127.0.0.1:41155/v1',
    gatewayModelsUrl: 'http://127.0.0.1:41155/v1/models',
    defaultModel: 'roami-default',
    providerId: 'roami_demo',
    keyDisabled: false,
  })

  const changed = vi.fn()
  window.addEventListener('roam:agent-models-changed', changed)
  try {
    render(<AgentNativeSettings kind="mcode" />)
    await screen.findByText('~/.minimax/config.yaml')

    fireEvent.click(screen.getByText('capabilities.settings.tabInject'))
    const scriptEditor = await screen.findByRole('textbox', { name: 'capabilities.settings.inject.editorLabel' }) as HTMLTextAreaElement
    expect(scriptEditor.value).toContain('echo default')

    fireEvent.change(scriptEditor, { target: { value: '#!/usr/bin/env bash\necho custom\n' } })
    fireEvent.click(screen.getByRole('button', { name: 'capabilities.settings.inject.preview' }))
    await waitFor(() => expect(previewAgentGatewayInject).toHaveBeenCalledWith('mcode', '#!/usr/bin/env bash\necho custom\n'))
    expect(await screen.findByText('capabilities.settings.inject.previewTitle')).toBeTruthy()
    expect(screen.getByText('mcode: injected 2 live models')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'capabilities.settings.inject.run' }))
    await waitFor(() => expect(runAgentGatewayInject).toHaveBeenCalledWith('mcode', '#!/usr/bin/env bash\necho custom\n'))
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1))

    fireEvent.click(screen.getByRole('button', { name: 'capabilities.save' }))
    await waitFor(() => expect(saveAgentGatewayInject).toHaveBeenCalledWith('mcode', { script: '#!/usr/bin/env bash\necho custom\n' }))
    expect(await screen.findByRole('button', { name: 'capabilities.settings.inject.reset' })).toBeTruthy()
  } finally {
    window.removeEventListener('roam:agent-models-changed', changed)
  }
})
