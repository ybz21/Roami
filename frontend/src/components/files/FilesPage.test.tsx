// @vitest-environment jsdom
import { App as AntApp } from 'antd'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { api } from '../../api'
import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider } from '../../view-state'
import FilesPage from './FilesPage'

vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: false }) }))
vi.mock('../../preferences', () => ({ usePreferences: () => [{ agentCommands: { mcode: 'mcode --model fixture/model' } }] }))
vi.mock('./FileWorkspace', () => ({
  default: ({ onOpenAgent }: { onOpenAgent: (kind: string, path: string) => void }) => (
    <>
      <button type="button" onClick={() => onOpenAgent('native', '/project/notes.md')}>Open in Roami</button>
      <button type="button" onClick={() => onOpenAgent('mcode', '/project/notes.md')}>Open in MiniMax Code</button>
      <button type="button" onClick={() => onOpenAgent('antigravity', '/project/notes.md')}>Open in Antigravity CLI</button>
    </>
  ),
}))
vi.mock('./FileBrowser', () => ({ default: () => null }))
vi.mock('./fileview', () => ({ FileView: () => null }))
vi.mock('../sessions/native-session-list', () => ({ refreshSessionLists: vi.fn() }))

afterEach(() => { cleanup(); vi.clearAllMocks(); localStorage.clear() })

it('opens a file with MiniMax Code through scoped session creation', async () => {
  vi.mocked(api).mockResolvedValue({ data: { operationId: 'operation-1', resourceId: 'file-session' } })
  const openTerm = vi.fn()
  render(<WorkspaceStateProvider><I18nProvider><AntApp><FilesPage openTerm={openTerm} /></AntApp></I18nProvider></WorkspaceStateProvider>)

  fireEvent.click(screen.getByRole('button', { name: 'Open in MiniMax Code' }))
  await waitFor(() => expect(openTerm).toHaveBeenCalledWith('file-session'))
  expect(api).toHaveBeenCalledTimes(1)
  expect(api).toHaveBeenCalledWith('POST', '/session-lifecycle/operations', expect.objectContaining({
    kind: 'create',
    intent: expect.objectContaining({
      dir: '/project',
      launch: expect.objectContaining({
        agent: 'mcode',
        command: 'mcode --model fixture/model',
        task: expect.stringContaining('/project/notes.md'),
      }),
    }),
  }))
})

it('opens a file with Roami through native session creation', async () => {
  vi.mocked(api).mockResolvedValue({ data: { session: 'roami:file-session' } })
  const openTerm = vi.fn()
  render(<WorkspaceStateProvider><I18nProvider><AntApp><FilesPage openTerm={openTerm} /></AntApp></I18nProvider></WorkspaceStateProvider>)

  fireEvent.click(screen.getByRole('button', { name: 'Open in Roami' }))
  await waitFor(() => expect(openTerm).toHaveBeenCalledWith('roami:file-session'))
  expect(api).toHaveBeenCalledWith('POST', '/agent/native-sessions', expect.objectContaining({
    directory: '/project',
    task: expect.stringContaining('/project/notes.md'),
  }))
})

it('opens a file with Antigravity CLI through scoped session creation', async () => {
  vi.mocked(api).mockResolvedValue({ data: { operationId: 'operation-2', resourceId: 'agy-file-session' } })
  const openTerm = vi.fn()
  render(<WorkspaceStateProvider><I18nProvider><AntApp><FilesPage openTerm={openTerm} /></AntApp></I18nProvider></WorkspaceStateProvider>)

  fireEvent.click(screen.getByRole('button', { name: 'Open in Antigravity CLI' }))
  await waitFor(() => expect(openTerm).toHaveBeenCalledWith('agy-file-session'))
  expect(api).toHaveBeenCalledTimes(1)
  expect(api).toHaveBeenCalledWith('POST', '/session-lifecycle/operations', expect.objectContaining({
    kind: 'create',
    intent: expect.objectContaining({
      dir: '/project',
      launch: expect.objectContaining({
        agent: 'antigravity',
        nodeCommand: true,
        task: expect.stringContaining('/project/notes.md'),
      }),
    }),
  }))
})

it('opens a file with Roami through native session creation', async () => {
  vi.mocked(api).mockResolvedValue({ data: { session: 'roami:file-session' } })
  const openTerm = vi.fn()
  render(<WorkspaceStateProvider><I18nProvider><AntApp><FilesPage openTerm={openTerm} /></AntApp></I18nProvider></WorkspaceStateProvider>)

  fireEvent.click(screen.getByRole('button', { name: 'Open in Roami' }))
  await waitFor(() => expect(openTerm).toHaveBeenCalledWith('roami:file-session'))
  expect(api).toHaveBeenCalledWith('POST', '/agent/native-sessions', expect.objectContaining({
    directory: '/project',
    task: expect.stringContaining('/project/notes.md'),
  }))
})
