// @vitest-environment jsdom
import { App as AntApp } from 'antd'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { RaceCreateModal } from './Race'

vi.mock('../../agent-registry', () => ({
  useRegisteredAgents: () => [
    { kind: 'claude', displayName: 'Claude Code' },
    { kind: 'opencode', displayName: 'OpenCode' },
    { kind: 'mcode', displayName: 'MiniMax Code' },
  ],
  agentDefinition: () => undefined,
}))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: false }) }))
vi.mock('../../preferences', () => ({ usePreferences: () => [{}] }))
vi.mock('../sessions/DirPicker', () => ({ recentDirs: () => [] }))
vi.mock('../files/DiffView', () => ({ default: () => null }))

afterEach(() => { cleanup(); vi.unstubAllGlobals(); localStorage.clear() })

it('keeps MiniMax Code out of the Race contestant picker', async () => {
  localStorage.setItem('ttmux-locale', 'en-US')
  vi.stubGlobal('matchMedia', () => ({ matches: false, addListener() {}, removeListener() {} }))
  render(<I18nProvider><AntApp><RaceCreateModal open onClose={vi.fn()} onDone={vi.fn()} /></AntApp></I18nProvider>)

  fireEvent.click(screen.getByRole('button', { name: /add contestant/i }))
  const other = await screen.findByRole('menuitem', { name: 'OpenCode' })
  expect(screen.queryByRole('menuitem', { name: 'MiniMax Code' })).toBeNull()
  fireEvent.click(other)
  expect(await screen.findByText('OpenCode', { selector: '.race-contestant span' })).toBeTruthy()
})
