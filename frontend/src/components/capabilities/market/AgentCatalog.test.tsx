// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import { message } from 'antd'
import { AgentCatalog } from './AgentCatalog'
import { AgentBalance } from './AgentBalance'
import { checkAgent, discoverAgentCatalog, installAgent, readAntigravitySettings, saveAntigravitySettings, upgradeAgent, type RegisteredAgent } from '../../../agent-registry'
import { ViewStateProvider, WorkspaceStateProvider } from '../../../view-state'
import { WorkspaceStateStore } from '../../../workspace-state'
import { useBackDismiss } from '../../shell/useBackDismiss'

const state = vi.hoisted(() => ({
  prefs: { agentBalanceRefreshSeconds: 60, codexCommand: 'codex --model configured', claudeCommand: 'claude', piCommand: 'pi', opencodeCommand: 'opencode', mcodeCommand: 'mcode' },
  loaded: true, phone: false, save: vi.fn(), polls: [] as Array<(signal: AbortSignal) => Promise<unknown>>, intervals: [] as Array<number | (() => number)>, stop: vi.fn(),
}))
vi.mock('../models/AgentModels', () => ({ default: ({ setup }: { setup?: import('react').ReactNode }) => <div>{setup}</div> }))
vi.mock('./AgentNativeSettings', () => ({ default: ({ kind }: { kind: string }) => <div data-testid="agent-native-settings">{kind}</div> }))
vi.mock('../models/RoamiAgentModels', () => ({ default: ({ onMemory }: { onMemory?: () => void }) => <div>roami-models<button onClick={onMemory}>memory</button></div> }))
vi.mock('../models/RoamiAgentMemory', () => ({ default: ({ onBack }: { onBack: () => void }) => <button onClick={onBack}>memory-back</button> }))
vi.mock('../../../agent-registry', async importOriginal => ({ ...(await importOriginal<typeof import('../../../agent-registry')>()), discoverAgentCatalog: vi.fn(), installAgent: vi.fn(), checkAgent: vi.fn(), upgradeAgent: vi.fn(), readAntigravitySettings: vi.fn(), saveAntigravitySettings: vi.fn() }))
vi.mock('../../../preferences', () => ({ usePreferences: () => [state.prefs, state.save], preferencesLoaded: () => state.loaded }))
vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: state.phone }) }))
vi.mock('../../../visible-poll', () => ({ pollWhileVisible: (load: (signal: AbortSignal) => Promise<unknown>, interval: number | (() => number)) => {
  state.polls.push(load); state.intervals.push(interval); void load(new AbortController().signal).catch(() => {}); return { stop: state.stop }
} }))
vi.mock('../../shell/useBackDismiss', () => ({ useBackDismiss: vi.fn() }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ locale: 'en-US', t: (key: string, vars?: unknown) => key + (vars ? JSON.stringify(vars) : '') }) }))
const snapshot = { kind: 'codex', installed: true, binary: '/usr/bin/codex', authentication: 'unknown' as const, quota: { state: 'available' as const, windows: [
  { remainingPercent: 0, windowMinutes: 300, resetsAt: Math.floor(Date.now() / 1000) + 3600 },
  { remainingPercent: 75, windowMinutes: 10080, resetsAt: Math.floor(Date.now() / 1000) + 7200 },
] } }
beforeAll(() => {
  const style = window.getComputedStyle; window.getComputedStyle = element => style(element)
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
})
beforeEach(() => { vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [{ kind: 'claude', displayName: 'Claude Code', installed: false, quota: { state: 'unknown' } }, snapshot, { kind: 'opencode', installed: false, quota: { state: 'unknown' } }, { kind: 'pi', installed: false, quota: { state: 'unknown' } }] }); vi.mocked(readAntigravitySettings).mockResolvedValue({ altScreenMode: 'always', explicit: false }); vi.mocked(saveAntigravitySettings).mockImplementation(async mode => ({ altScreenMode: mode, explicit: true })); state.save.mockResolvedValue(true) })
afterEach(() => { cleanup(); act(() => message.destroy()); vi.clearAllMocks(); state.polls = []; state.intervals = []; state.loaded = true; state.phone = false; state.prefs = { agentBalanceRefreshSeconds: 60, codexCommand: 'codex --model configured', claudeCommand: 'claude', piCommand: 'pi', opencodeCommand: 'opencode', mcodeCommand: 'mcode' } })

it('keeps Roami model configuration separate from professional agent polling', () => {
  render(<AgentCatalog initialKind="roami" onSelect={vi.fn()} />)
  expect(screen.getByText('roami-models')).toBeTruthy()
  expect(discoverAgentCatalog).not.toHaveBeenCalled()
  expect(state.polls).toHaveLength(0)
})

it('opens unified memory under Roami and returns to Roami configuration', () => {
  const select = vi.fn()
  const view = render(<AgentCatalog initialKind="roami" onSelect={select} />)
  fireEvent.click(screen.getByRole('button', { name: 'memory' }))
  expect(select).toHaveBeenLastCalledWith('roami/memory')
  view.rerender(<AgentCatalog initialKind="roami" initialSection="memory" onSelect={select} />)
  fireEvent.click(screen.getByRole('button', { name: 'memory-back' }))
  expect(select).toHaveBeenLastCalledWith('roami')
  expect(discoverAgentCatalog).not.toHaveBeenCalled()
})

it('embeds the full agent catalog without hiding executors or existing controls', async () => {
  const select = vi.fn()
  render(<AgentCatalog embedded mainVerified={false} onSelect={select} />)
  const main = screen.getByRole('article', { name: 'hub.roamiModels' })
  expect(screen.getAllByRole('article')[0]).toBe(main)
  expect(main.querySelector('img')?.getAttribute('src')).toBe('/logo-mark.svg')
  expect(within(main).getByText('onboarding.pending')).toBeTruthy()
  await screen.findByRole('article', { name: 'Codex' })
  expect(screen.getAllByRole('article').map(row => row.getAttribute('aria-label'))).toEqual(['hub.roamiModels', 'Claude Code', 'Codex', 'OpenCode', 'Pi'])
  expect(screen.getByRole('combobox', { name: 'agent.professional.refreshInterval' })).toBeTruthy()
  expect(screen.getByText('agent.professional.remaining{"percent":75}')).toBeTruthy()
  fireEvent.click(within(main).getByRole('button', { name: 'capabilities.agents.manage' }))
  expect(select).toHaveBeenCalledWith('roami')
  fireEvent.click(within(screen.getByRole('article', { name: 'OpenCode' })).getByRole('button', { name: 'capabilities.agents.manage' }))
  expect(select).toHaveBeenLastCalledWith('opencode')
})

it('embeds the existing executor details without a second mobile return bar', async () => {
  state.phone = true
  render(<AgentCatalog embedded initialKind="pi" onSelect={vi.fn()} onLaunch={vi.fn()} />)
  expect(await screen.findByRole('textbox', { name: 'capabilities.agents.command' })).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByRole('button', { name: 'common.back' })).toBeNull()
})

it.each([false, true])('lets MiniMax Code users manage models and save a launch command on phone=%s', async phone => {
  state.phone = phone
  const select = vi.fn()
  vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [{ kind: 'mcode', displayName: 'MiniMax Code', installed: true, command: 'mcode', models: true, quota: { state: 'unknown' } }] })
  render(<AgentCatalog embedded initialKind="mcode" onSelect={select} />)
  const field = await screen.findByRole('textbox', { name: 'capabilities.agents.command' }) as HTMLInputElement
  await waitFor(() => {
    expect(field.disabled).toBe(false)
    expect(field.value).toBe('mcode')
  })
  expect(screen.getByText('capabilities.agents.mcodeCommandHint')).toBeTruthy()
  const command = '/opt/mcode --model custom_provider:demo/vendor/model'
  fireEvent.change(field, { target: { value: command } })
  fireEvent.click(screen.getByRole('button', { name: 'capabilities.saveChanges' }))
  await screen.findByText('capabilities.agents.saved')
  expect(state.save).toHaveBeenCalledWith({ agentCommands: { mcode: command }, mcodeCommand: command })
  fireEvent.click(screen.getByRole('button', { name: 'capabilities.models.manage' }))
  expect(select).toHaveBeenCalledWith('mcode/models')
})

it('shows exhausted and weekly balances and hides expired snapshots', () => {
  const view = render(<AgentBalance agent={snapshot} />)
  expect(screen.getByText('agent.professional.remaining{"percent":0}')).toBeTruthy()
  expect(screen.getByText('agent.professional.periodDays{"n":7}')).toBeTruthy()
  expect(screen.getAllByText(/agent.professional.resetsAt/)).toHaveLength(2)
  view.rerender(<AgentBalance agent={{ ...snapshot, quota: { state: 'available', windows: [{ remainingPercent: 80, windowMinutes: 300, resetsAt: 1 }] } }} />)
  expect(screen.getByText('agent.professional.reason.no_snapshot')).toBeTruthy()
})

it('shows agent cards without opening details and keeps installation separate from sign-in', async () => {
  const select = vi.fn()
  render(<AgentCatalog onSelect={select} />)
  await screen.findByText('agent.professional.remaining{"percent":75}')
  expect(screen.getAllByRole('article')).toHaveLength(5)
  const card = await screen.findByRole('article', { name: 'Codex' })
  expect(within(card).getByText('agent.professional.installed')).toBeTruthy()
  expect(within(card).getByText('capabilities.agents.auth.unknown')).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(within(card).getByRole('button', { name: 'capabilities.agents.manage' }))
  expect(select).toHaveBeenCalledWith('codex')
})

it('waits for stored preferences before hydrating a command and preserves edits after a failed save', async () => {
  state.loaded = false
  const view = render(<AgentCatalog initialKind="codex" onSelect={vi.fn()} />)
  const field = await screen.findByRole('textbox', { name: 'capabilities.agents.command' }) as HTMLInputElement
  expect(field.disabled).toBe(true); expect(field.value).toBe('')
  state.loaded = true; state.prefs = { ...state.prefs, codexCommand: '/custom/codex --model stored' }
  view.rerender(<AgentCatalog initialKind="codex" onSelect={vi.fn()} />)
  await waitFor(() => expect(field.value).toBe('/custom/codex --model stored'))
  fireEvent.change(field, { target: { value: '/custom/codex --model chosen' } })
  state.save.mockResolvedValueOnce(false)
  fireEvent.click(screen.getByRole('button', { name: 'capabilities.saveChanges' }))
  await screen.findByText('settings.preference.failed')
  expect(field.value).toBe('/custom/codex --model chosen')
  expect(state.save).toHaveBeenCalledWith({ agentCommands: { codex: '/custom/codex --model chosen' }, codexCommand: '/custom/codex --model chosen' })
  fireEvent.click(await screen.findByRole('button', { name: 'capabilities.saveChanges' }))
  await screen.findByText('capabilities.agents.saved')
})

it('accepts newer versions from automatic snapshots and preserves data after discovery failure', async () => {
  vi.mocked(checkAgent).mockResolvedValue({ ...snapshot, version: 'codex-cli 1.2.3', versionState: 'available' })
  render(<AgentCatalog initialKind="codex" onSelect={vi.fn()} />)
  const card = await screen.findByRole('article', { name: 'Codex' })
  await within(card).findByText('agent.professional.remaining{"percent":75}')
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'capabilities.agents.check' }))
  await within(card).findByText('codex-cli 1.2.3')
  expect(checkAgent).toHaveBeenCalledWith('codex')
  vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [{ ...snapshot, version: 'codex-cli 2.0.0', versionState: 'available' }] })
  await act(() => state.polls[0](new AbortController().signal))
  expect(within(card).getByText('codex-cli 2.0.0')).toBeTruthy()
  expect(screen.queryByText('codex-cli 1.2.3')).toBeNull()
  vi.mocked(discoverAgentCatalog).mockRejectedValueOnce(new Error('offline'))
  await act(async () => { try { await state.polls[0](new AbortController().signal) } catch {} })
  expect(screen.getByText('agent.professional.loadFailed')).toBeTruthy()
  expect(within(card).getByText('codex-cli 2.0.0')).toBeTruthy()
})

it('upgrades an installed agent after confirmation and displays the verified version', async () => {
  vi.mocked(upgradeAgent).mockResolvedValue({ ...snapshot, version: 'codex-cli 2.0.0', versionState: 'available' })
  render(<AgentCatalog onSelect={vi.fn()} />)
  const card = await screen.findByRole('article', { name: 'Codex' })
  fireEvent.click(await within(card).findByRole('button', { name: 'capabilities.agents.update' }))
  expect(upgradeAgent).not.toHaveBeenCalled()
  fireEvent.click(within(await screen.findByRole('tooltip')).getByRole('button', { name: 'capabilities.agents.update' }))
  await within(card).findByText('codex-cli 2.0.0')
  expect(upgradeAgent).toHaveBeenCalledWith('codex')
  expect(installAgent).not.toHaveBeenCalled()
})

it('opens the agent model route directly from its card', async () => {
  const select = vi.fn()
  render(<AgentCatalog onSelect={select} />)
  const card = await screen.findByRole('article', { name: 'Codex' })
  fireEvent.click(within(card).getByRole('button', { name: 'capabilities.models.manage' }))
  expect(select).toHaveBeenCalledWith('codex/models')
})

it.each([false, true])('opens native agent settings from card and detail on phone=%s', async phone => {
  state.phone = phone
  const select = vi.fn()
  const view = render(<AgentCatalog onSelect={select} />)
  const card = await screen.findByRole('article', { name: 'Codex' })
  fireEvent.click(within(card).getByRole('button', { name: 'capabilities.settings.manage' }))
  expect(select).toHaveBeenCalledWith('codex/settings')

  view.rerender(<AgentCatalog initialKind="codex" initialSection="settings" onSelect={select} />)
  expect(await screen.findByTestId('agent-native-settings')).toBeTruthy()
  expect(screen.getByTestId('agent-native-settings').textContent).toBe('codex')
})

it('shows all installed versions on entry without explicit checks and marks unreadable versions', async () => {
  vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [
    ...['claude', 'codex', 'opencode'].map(kind => ({ ...snapshot, kind, version: kind + ' 1.0', versionState: 'available' as const })),
    { ...snapshot, kind: 'pi', versionState: 'unavailable' },
  ] })
  render(<AgentCatalog onSelect={vi.fn()} />)
  for (const kind of ['claude', 'codex', 'opencode']) expect(await screen.findByText(kind + ' 1.0')).toBeTruthy()
  expect(within(screen.getByRole('article', { name: 'Pi' })).getByText('capabilities.agents.versionUnknown')).toBeTruthy()
  expect(checkAgent).not.toHaveBeenCalled()
})

it('uses the installation endpoint only after confirming a missing agent installation', async () => {
  vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [snapshot, { kind: 'pi', installed: false, quota: { state: 'unknown' } }] })
  vi.mocked(installAgent).mockResolvedValue()
  render(<AgentCatalog onSelect={vi.fn()} />)
  const card = await screen.findByRole('article', { name: 'Pi' })
  fireEvent.click(await within(card).findByRole('button', { name: 'agentDiscovery.install' }))
  expect(installAgent).not.toHaveBeenCalled()
  fireEvent.click(within(await screen.findByRole('tooltip')).getByRole('button', { name: 'agentDiscovery.install' }))
  await waitFor(() => expect(installAgent).toHaveBeenCalledWith('pi'))
})

it('shows the server-reported reason when an installation fails', async () => {
  vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [snapshot, { kind: 'pi', installed: false, quota: { state: 'unknown' } }] })
  vi.mocked(installAgent).mockRejectedValue(Object.assign(new Error('code ENOTEMPTY'), { status: 500, apiError: { code: 'AGENT_INSTALL_FAILED', message: 'code ENOTEMPTY' } }))
  render(<AgentCatalog onSelect={vi.fn()} />)
  const card = await screen.findByRole('article', { name: 'Pi' })
  fireEvent.click(await within(card).findByRole('button', { name: 'agentDiscovery.install' }))
  fireEvent.click(within(await screen.findByRole('tooltip')).getByRole('button', { name: 'agentDiscovery.install' }))
  expect(await screen.findByText('agent.professional.installFailed: code ENOTEMPTY')).toBeTruthy()
})

it('opens the existing terminal workflow for login and model configuration', async () => {
  const launch = vi.fn().mockResolvedValue(undefined)
  render(<AgentCatalog initialKind="codex" onSelect={vi.fn()} onLaunch={launch} />)
  const open = await screen.findByRole('button', { name: 'capabilities.agents.openTerminal' }) as HTMLButtonElement
  await waitFor(() => expect(open.disabled).toBe(false))
  fireEvent.click(open)
  await waitFor(() => expect(launch).toHaveBeenCalledWith('codex'))
})

it('keeps mobile details in URL history and returns to the agent catalog', async () => {
  state.phone = true
  const select = vi.fn()
  render(<AgentCatalog initialKind="codex" onSelect={select} />)
  await screen.findByRole('textbox', { name: 'capabilities.agents.command' })
  expect(useBackDismiss).toHaveBeenCalledWith(false, expect.any(Function))
  fireEvent.click(screen.getByRole('button', { name: 'common.back' }))
  expect(select).toHaveBeenCalledWith('')
})

it('installs Claude Code directly from its model settings page', async () => {
  vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [{ kind: 'claude', installed: false, quota: { state: 'unknown' } }] })
  vi.mocked(installAgent).mockResolvedValue()
  render(<AgentCatalog initialKind="claude" initialSection="models" onSelect={vi.fn()} />)
  const dialog = await screen.findByRole('dialog')
  fireEvent.click(await within(dialog).findByRole('button', { name: 'agentDiscovery.install' }))
  expect(installAgent).not.toHaveBeenCalled()
  fireEvent.click(within(await screen.findByRole('tooltip')).getByRole('button', { name: 'agentDiscovery.install' }))
  await waitFor(() => expect(installAgent).toHaveBeenCalledWith('claude'))
})

it.each(['batch-harness', 'future-harness'])('hydrates %s from host metadata without an existing registry cache', async kind => {
  vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [{ ...snapshot, kind, displayName: 'Registered Harness', command: 'registered-cli --task', interactive: false, models: false, settings: false, canInstall: true }] })
  render(<AgentCatalog initialKind={kind} onSelect={vi.fn()} onLaunch={vi.fn()} />)
  const field = await screen.findByRole('textbox', { name: 'capabilities.agents.command' }) as HTMLInputElement
  await waitFor(() => expect(field.value).toBe('registered-cli --task'))
  expect(screen.queryByRole('button', { name: 'capabilities.agents.openTerminal' })).toBeNull()
  expect(within(screen.getByRole('dialog')).queryByRole('button', { name: 'capabilities.models.manage' })).toBeNull()
  expect(within(screen.getByRole('dialog')).queryByRole('button', { name: 'capabilities.settings.manage' })).toBeNull()
  expect(screen.getByRole('article', { name: 'Registered Harness' })).toBeTruthy()
  fireEvent.change(field, { target: { value: '' } })
  fireEvent.click(screen.getByRole('button', { name: 'capabilities.saveChanges' }))
  await waitFor(() => expect(state.save).toHaveBeenCalledWith({ agentCommands: { [kind]: 'registered-cli --task' } }))
})

it('enables Antigravity verification with standard hint without legacy API-key-only copy', async () => {
  vi.mocked(discoverAgentCatalog).mockResolvedValue({ agents: [{
    ...snapshot,
    kind: 'antigravity',
    displayName: 'Antigravity CLI',
    command: 'agy',
    installed: true,
    managed: true,
  }] })
  render(<AgentCatalog initialKind="antigravity" onSelect={vi.fn()} onLaunch={vi.fn()} />)
  const verify = await screen.findByRole<HTMLButtonElement>('button', { name: 'onboarding.verify' })
  expect(verify.disabled).toBe(false)
  expect(screen.getByText('onboarding.verifyHint')).toBeTruthy()
  expect(screen.queryByText('capabilities.agents.antigravityManagedHint')).toBeNull()
  const altToggle = await screen.findByRole('switch', { name: 'capabilities.agents.altScreen' })
  await waitFor(() => expect(altToggle.getAttribute('aria-checked')).toBe('true'))
  fireEvent.click(altToggle)
  await waitFor(() => expect(saveAntigravitySettings).toHaveBeenCalledWith('never'))
  await waitFor(() => expect(altToggle.getAttribute('aria-checked')).toBe('false'))
})

it('uses fast follow-up polling while quotas refresh and reuses cached cards across remounts', async () => {
  vi.mocked(discoverAgentCatalog).mockResolvedValueOnce({
    agents: [{ kind: 'antigravity', displayName: 'Antigravity CLI', installed: true, version: '1.5.29', quota: { state: 'unknown', reason: 'loading', refreshing: true } }],
  })
  const store = new WorkspaceStateStore()
  const scope = store.scope('page', 'local:capabilities')
  const view = render(<WorkspaceStateProvider store={store}><ViewStateProvider scope={scope}><AgentCatalog onSelect={vi.fn()} /></ViewStateProvider></WorkspaceStateProvider>)
  expect(await screen.findByText('agent.professional.reason.loading')).toBeTruthy()
  const intervalArg = state.intervals[0]
  expect(typeof intervalArg === 'function' ? intervalArg() : intervalArg).toBe(1500)

  vi.mocked(discoverAgentCatalog).mockResolvedValueOnce({
    agents: [{ ...snapshot, kind: 'antigravity', displayName: 'Antigravity CLI', version: '1.5.29' }],
  })
  await act(() => state.polls[0](new AbortController().signal))
  expect(screen.getByText('agent.professional.remaining{"percent":75}')).toBeTruthy()
  expect(typeof intervalArg === 'function' ? intervalArg() : intervalArg).toBe(60_000)

  // Remounting inside the same ViewState scope paints the cached card immediately without waiting for network.
  view.unmount()
  let resolveSlow!: (value: { agents: RegisteredAgent[] }) => void
  vi.mocked(discoverAgentCatalog).mockImplementationOnce(() => new Promise(resolve => { resolveSlow = resolve }))
  render(<WorkspaceStateProvider store={store}><ViewStateProvider scope={scope}><AgentCatalog onSelect={vi.fn()} /></ViewStateProvider></WorkspaceStateProvider>)
  expect(screen.getByRole('article', { name: 'Antigravity CLI' })).toBeTruthy()
  expect(screen.getByText('agent.professional.remaining{"percent":75}')).toBeTruthy()
  await act(async () => { resolveSlow({ agents: [{ ...snapshot, kind: 'antigravity', displayName: 'Antigravity CLI', version: '1.5.29' }] }) })
})

it('aligns Roami and agent card anatomy with capability cards', async () => {
  const select = vi.fn()
  render(<AgentCatalog onSelect={select} />)
  const roami = screen.getByRole('article', { name: 'hub.roamiModels' })
  expect(roami.querySelector('.tt-capability-cardhead')).toBeTruthy()
  expect(roami.querySelector('.tt-capability-cardname .tt-capability-open')?.textContent).toBe('Roami')
  expect(roami.querySelector('.tt-capability-cardfooter .tt-act')).toBeTruthy()
  fireEvent.click(within(roami).getByRole('button', { name: 'Roami' }))
  expect(select).toHaveBeenCalledWith('roami')

  const codex = await screen.findByRole('article', { name: 'Codex' })
  expect(codex.querySelector('.tt-capability-cardname .tt-capability-open')?.textContent).toBe('Codex')
  expect(codex.querySelector('.tt-capability-cardfooter .tt-act')?.textContent).toContain('capabilities.agents.manage')
  const update = within(codex).getByRole('button', { name: 'capabilities.agents.update' })
  expect(update.classList.contains('tt-act')).toBe(true)
})
