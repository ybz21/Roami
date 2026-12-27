// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import type { ComponentProps } from 'react'
import Panel from './PluginsPanel'
import { api } from '../../api'
import { useAppRoute } from '../../app/useAppRoute'
import CapabilitiesPage from '../capabilities/market/CapabilitiesPage'
import { useBackDismiss } from '../shell/useBackDismiss'

const layout = vi.hoisted(() => ({ phone: false, size: 'large' as const, coarse: false, desktop: true }))
vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../layout', () => ({ useLayout: () => layout }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: 'en-US' }) }))
vi.mock('../../visible-poll', () => ({ pollWhileVisible: () => ({ stop: vi.fn() }) }))
vi.mock('../shell/useBackDismiss', () => ({ useBackDismiss: vi.fn() }))
vi.mock('./HostMonitorPanel', () => ({ default: () => <div>Monitor content</div> }))
vi.mock('./KeepalivePanel', () => ({ default: () => <div>Keepalive content</div> }))

const monitor = {
  manifest: { id: 'roam.host-monitor', name: 'monitor', version: '1.2.0', displayName: { 'en-US': 'Host monitor' }, description: { 'en-US': 'Monitor this machine' }, runtime: { kind: 'builtin' },
    contributes: { configFields: [{ key: 'destination', title: { 'en-US': 'Destination' } }, { key: 'token', title: { 'en-US': 'Token' }, secret: true }] } },
  enabled: true, installed: '2026-10-21',
}
const archive = { manifest: { id: 'external.archive', name: 'archive', version: '2.0.0', displayName: { 'en-US': 'Delivery archive' }, description: { 'en-US': 'Organize deliverables' }, runtime: { kind: 'exec' } }, enabled: false, installed: '2026-10-21' }
const customViewPlugin = {
  manifest: {
    id: 'acme.analytics', name: 'analytics', version: '0.5.0',
    displayName: { 'en-US': 'Analytics' }, description: { 'en-US': 'Custom webview plugin' },
    runtime: { kind: 'node' },
    contributes: {
      views: [{ id: 'dashboard', title: { 'en-US': 'Dashboard' }, entry: 'ui/dist/index.html', slot: 'subpage', order: 1, supportsMobile: true }],
    },
  },
  enabled: true, installed: '2026-12-22',
}
const cron = {
  ...monitor, manifest: { ...monitor.manifest, id: 'roam.cron', name: 'cron', displayName: { 'en-US': 'Scheduled tasks' }, contributes: {} },
}

function PluginsPanel(props: Omit<ComponentProps<typeof Panel>, 'onNav'>) {
  return <Panel {...props} onNav={vi.fn()} />
}

beforeAll(() => {
  const style = window.getComputedStyle
  window.getComputedStyle = element => style(element)
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
})
beforeEach(() => {
  layout.phone = false
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (path === '/plugins') return [monitor, archive, customViewPlugin]
    if (path.endsWith('/config')) return { destination: 'Roami', token: '********' }
    return []
  })
})
afterEach(() => { cleanup(); vi.clearAllMocks(); vi.mocked(api).mockReset() })

it('opens an encoded plugin deep link through the capabilities route', async () => {
  layout.phone = true
  history.replaceState(null, '', '#/plugins/roam%2Ehost-monitor')
  function RoutedPlugins() {
    const route = useAppRoute()
    return <CapabilitiesPage sub={route.pluginSub} onNav={route.go} />
  }
  try {
    render(<RoutedPlugins />)
    await screen.findByText('Monitor content')
  } finally {
    history.replaceState(null, '', '#/home')
  }
})

it('keeps plugin details closed until requested and searches names, descriptions and IDs', async () => {
  render(<PluginsPanel />)
  await screen.findByRole('article', { name: 'Host monitor' })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.getByText('1.2.0')).toBeTruthy()
  expect(screen.getByText('capabilities.source.builtin')).toBeTruthy()
  const search = screen.getByRole('textbox', { name: 'plugins.search' })
  fireEvent.change(search, { target: { value: 'external.archive' } })
  expect(screen.queryByRole('article', { name: 'Host monitor' })).toBeNull()
  expect(screen.getByRole('article', { name: 'Delivery archive' })).toBeTruthy()
  fireEvent.change(search, { target: { value: 'unknown' } })
  expect(screen.getByText('plugins.noResults')).toBeTruthy()
})

it('persists a card switch and keeps its last saved value when a later request fails', async () => {
  render(<PluginsPanel />)
  const card = await screen.findByRole('article', { name: 'Delivery archive' })
  const toggle = within(card).getByRole('switch')
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('true'))
  expect(api).toHaveBeenCalledWith('POST', '/plugins/external.archive/enable')
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'))
  expect(api).toHaveBeenCalledWith('POST', '/plugins/external.archive/disable')
  vi.mocked(api).mockClear()
  vi.mocked(api).mockRejectedValueOnce(new Error('offline'))
  fireEvent.click(toggle)
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/plugins/external.archive/enable'))
  await screen.findByText('offline')
  expect(toggle.getAttribute('aria-checked')).toBe('false')
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('opens configuration directly in a full-page subpage without a modal and submits only changes, preserving masked secrets', async () => {
  const onSelect = vi.fn()
  const view = render(<PluginsPanel onSelect={onSelect} />)
  const card = await screen.findByRole('article', { name: 'Host monitor' })
  fireEvent.click(within(card).getByRole('button', { name: 'plugins.tabConfig' }))
  expect(onSelect).toHaveBeenCalledWith('roam.host-monitor', 'config')
  view.rerender(<PluginsPanel initialId="roam.host-monitor" subPath={['config']} onSelect={onSelect} />)
  const subpage = await screen.findByRole('region', { name: 'Host monitor' })
  expect(screen.queryByRole('dialog')).toBeNull()
  // BackLink starts the title bar immediately before the heading
  const head = subpage.querySelector('.tt-plugin-subpage-head')!
  expect(head.firstElementChild?.getAttribute('aria-label')).toBe('common.back')
  expect(head.firstElementChild?.getAttribute('href')).toBe('#/capabilities/plugins')
  expect(within(subpage).getByRole('tab', { name: 'plugins.tabConfig' }).getAttribute('aria-selected')).toBe('true')
  const destination = within(subpage).getByRole('textbox', { name: 'Destination' })
  await waitFor(() => expect((destination as HTMLInputElement).value).toBe('Roami'))
  fireEvent.change(destination, { target: { value: 'Inbox' } })
  vi.mocked(api).mockRejectedValueOnce(new Error('could not save'))
  fireEvent.click(within(subpage).getByRole('button', { name: 'plugins.save' }))
  await screen.findByText('could not save')
  expect((destination as HTMLInputElement).value).toBe('Inbox')
  expect(api).toHaveBeenCalledWith('PUT', '/plugins/roam.host-monitor/config', { set: { destination: 'Inbox' } })
  fireEvent.click(within(subpage).getByRole('button', { name: 'plugins.save' }))
  await screen.findByText('plugins.saved')
  // BackLink returns to the catalog
  fireEvent.click(within(subpage).getByRole('link', { name: 'common.back' }))
  expect(onSelect).toHaveBeenCalledWith('')
})

it('renders manifest contributes.views inside a sandboxed PluginWebview on the full-page subpage and syncs subRoute URL', async () => {
  const onNav = vi.fn()
  render(<Panel initialId="acme.analytics" subPath={['dashboard', 'detail', '42']} onSelect={vi.fn()} onNav={onNav} />)
  const subpage = await screen.findByRole('region', { name: 'Analytics' })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(within(subpage).getByRole('tab', { name: 'Dashboard' }).getAttribute('aria-selected')).toBe('true')
  const iframe = within(subpage).getByTitle('Dashboard') as HTMLIFrameElement
  expect(iframe.getAttribute('sandbox')).toBe('allow-scripts allow-forms')
  expect(iframe.getAttribute('src')).toBe('/api/plugins/acme.analytics/ui/dist/index.html')

  // Verify plugin:ready receives subRoute from URL and plugin:setSubRoute updates URL via onNav
  const postMessage = vi.fn()
  const fakeWin = { postMessage } as unknown as Window
  Object.defineProperty(iframe, 'contentWindow', { value: fakeWin, configurable: true })
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:ready' },
  }))
  expect(postMessage).toHaveBeenCalledWith(expect.objectContaining({
    source: 'roami-host',
    type: 'host:init',
    context: expect.objectContaining({ subRoute: 'detail/42' }),
  }), '*')

  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:setSubRoute', reqId: 'sub1', payload: { path: 'item/99' } },
  }))
  expect(onNav).toHaveBeenCalledWith('capabilities/plugins/acme.analytics/dashboard/item/99')
  expect(postMessage).toHaveBeenCalledWith({
    source: 'roami-host', type: 'host:response', reqId: 'sub1', ok: true, data: undefined, error: undefined,
  }, '*')
})

it('uses full-height mobile webview container without double scroll for subpage views on phone', async () => {
  layout.phone = true
  render(<Panel initialId="acme.analytics" onSelect={vi.fn()} onNav={vi.fn()} />)
  const iframe = await screen.findByTitle('Dashboard')
  const webview = iframe.closest('.tt-plugin-webview')
  expect(webview?.getAttribute('data-fill')).toBe('true')
  expect(iframe.closest('.tt-plugin-mobile-webview')).not.toBeNull()
  expect(iframe.closest('.tt-plugin-detail.is-webview-fill')).not.toBeNull()
  expect(iframe.closest('.tt-capability-detail-scroll')).toBeNull()
})

it('preserves the config tab across catalog-to-subpage route remount when clicking Settings on a plugin card', async () => {
  history.replaceState(null, '', '#/capabilities/plugins')
  function RoutedCapabilities() {
    const route = useAppRoute()
    return <CapabilitiesPage sub={route.pluginSub} onNav={route.go} />
  }
  try {
    render(<RoutedCapabilities />)
    const card = await screen.findByRole('article', { name: 'Host monitor' })
    fireEvent.click(within(card).getByRole('button', { name: 'plugins.tabConfig' }))
    await waitFor(() => expect(location.hash).toBe('#/capabilities/plugins/roam.host-monitor/config'))
    const subpage = await screen.findByRole('region', { name: 'Host monitor' })
    expect(within(subpage).getByRole('tab', { name: 'plugins.tabConfig' }).getAttribute('aria-selected')).toBe('true')
  } finally {
    history.replaceState(null, '', '#/home')
  }
})

it('opens mobile deep links without adding an overlay history entry and returns to the catalog', async () => {
  layout.phone = true
  const onSelect = vi.fn()
  render(<PluginsPanel initialId="roam.host-monitor" onSelect={onSelect} />)
  await screen.findByText('Monitor content')
  expect(useBackDismiss).toHaveBeenCalledWith(false, expect.any(Function))
  fireEvent.click(screen.getByRole('button', { name: 'common.back' }))
  expect(onSelect).toHaveBeenCalledWith('')
  await waitFor(() => expect(screen.queryByText('Monitor content')).toBeNull())
})

it('retries an initial catalog failure without offering a permanent refresh action', async () => {
  vi.mocked(api).mockRejectedValueOnce(new Error('offline'))
  render(<PluginsPanel />)
  fireEvent.click(await screen.findByRole('button', { name: 'agent.retry' }))
  await screen.findByRole('article', { name: 'Host monitor' })
  expect(screen.queryByRole('button', { name: 'agent.retry' })).toBeNull()
})

it('uninstalls an external plugin with the explicit purge option and closes its subpage', async () => {
  render(<PluginsPanel initialId="external.archive" />)
  const subpage = await screen.findByRole('region', { name: 'Delivery archive' })
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(within(subpage).getByRole('button', { name: 'plugins.uninstall' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'plugins.uninstallPurge' }))
  fireEvent.click(screen.getByRole('button', { name: 'OK' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('DELETE', '/plugins/external.archive?purge=1'))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Delivery archive' })).toBeNull())
})

it('blocks editing after a configuration load failure and recovers without submitting empty fields', async () => {
  let fail = true
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (path === '/plugins') return [monitor]
    if (method === 'GET' && path.endsWith('/config')) {
      if (fail) throw new Error('offline')
      return { destination: 'Roami', token: '********' }
    }
    return []
  })
  render(<PluginsPanel initialId="roam.host-monitor" />)
  await screen.findByText('Monitor content')
  fireEvent.click(await screen.findByRole('tab', { name: 'plugins.tabConfig' }))
  await waitFor(() => expect(screen.queryByText('Monitor content')).toBeNull())
  await screen.findByText('plugins.configLoadFailed')
  expect(screen.queryByRole('textbox', { name: 'Destination' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'plugins.save' })).toBeNull()
  expect(vi.mocked(api).mock.calls.some(([method]) => method === 'PUT')).toBe(false)
  fail = false
  fireEvent.click(screen.getByRole('button', { name: 'agent.retry' }))
  const field = await screen.findByRole('textbox', { name: 'Destination' }) as HTMLInputElement
  expect(field.value).toBe('Roami')
  expect((screen.getByLabelText('Token') as HTMLInputElement).value).toBe('********')
})

it.each([monitor.manifest.runtime, undefined])('hides lifecycle actions for builtin runtime %j', async runtime => {
  vi.mocked(api).mockResolvedValueOnce([{ ...monitor, manifest: { ...monitor.manifest, runtime } }, archive])
  render(<PluginsPanel />)
  const card = await screen.findByRole('article', { name: 'Host monitor' })
  expect(within(card).queryByRole('switch')).toBeNull()
  fireEvent.click(within(card).getByRole('button', { name: 'Host monitor' }))
  const subpage = await screen.findByRole('region', { name: 'Host monitor' })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(within(subpage).queryByRole('button', { name: 'plugins.uninstall' })).toBeNull()
  for (const value of ['capabilities.source.builtin', 'plugins.stateEnabled', '1.2.0', 'roam.host-monitor']) {
    expect(within(subpage).getByText(value)).toBeTruthy()
  }
})

it('opens the embedded jobs tab in a full-page subpage from the plugins category', async () => {
  vi.mocked(api).mockResolvedValueOnce([cron, archive])
  const onNav = vi.fn()
  render(<CapabilitiesPage sub="plugins/roam.cron" onNav={onNav} />)
  const subpage = await screen.findByRole('region', { name: 'Scheduled tasks' })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByRole('tab', { name: 'capabilities.tab.cron' })).toBe(within(subpage).getByRole('tab', { name: 'capabilities.tab.cron' }))
  expect(within(subpage).getAllByRole('tab')[0].getAttribute('aria-selected')).toBe('true')
  fireEvent.click(within(subpage).getByRole('button', { name: 'cron.add' }))
  expect(onNav).toHaveBeenCalledWith('capabilities/plugins/roam.cron/new')
  expect(vi.mocked(api).mock.calls.some(([, route]) => route === '/plugins/roam.cron/run')).toBe(false)
})

it('renders category=connector plugins as flattened platform entries with category tabs and search', async () => {
  const connectorPlugin = {
    manifest: {
      id: 'roam.im-bridge',
      name: 'im-bridge',
      category: 'connector',
      version: '0.5.0',
      displayName: { 'en-US': 'IM & Collaboration Connectors' },
      description: { 'en-US': 'Unified IM and email connectors' },
      runtime: { kind: 'builtin' },
      contributes: {
        connectors: [
          { id: 'feishu', connectorKind: 'im', title: { 'en-US': 'Feishu' }, description: { 'en-US': 'Feishu messaging' } },
          { id: 'email', connectorKind: 'email', title: { 'en-US': 'Email (IMAP/SMTP)' }, description: { 'en-US': 'Multi-account email' } },
        ],
      },
    },
    enabled: true,
    installed: '2026-12-25',
  }
  vi.mocked(api).mockResolvedValueOnce([connectorPlugin, monitor])
  const onSelect = vi.fn()
  render(<PluginsPanel onSelect={onSelect} />)

  await screen.findByRole('article', { name: 'Feishu' })
  expect(screen.getByRole('article', { name: 'Email (IMAP/SMTP)' })).toBeTruthy()
  expect(screen.getByRole('article', { name: 'Host monitor' })).toBeTruthy()

  // Category filter switches cleanly to connectors-only
  fireEvent.click(screen.getByRole('tab', { name: 'plugins.filter.connectors' }))
  expect(screen.queryByRole('article', { name: 'Host monitor' })).toBeNull()
  expect(screen.getByRole('article', { name: 'Email (IMAP/SMTP)' })).toBeTruthy()

  // Clicking a flattened connector entry opens its slide-over config drawer, and opening workspace navigates to the backing plugin
  fireEvent.click(within(screen.getByRole('article', { name: 'Email (IMAP/SMTP)' })).getByRole('button', { name: 'Email (IMAP/SMTP)' }))
  const drawer = await screen.findByRole('dialog')
  expect(within(drawer).getByText('Email (IMAP/SMTP)')).toBeTruthy()
  fireEvent.click(within(drawer).getByRole('button', { name: 'plugins.connector.openWorkspace' }))
  expect(onSelect).toHaveBeenCalledWith('roam.im-bridge', undefined)
})

it('renders connector accounts section above a collapsed legacy config panel on the plugin config tab', async () => {
  const connectorPlugin = {
    manifest: {
      id: 'roam.im-bridge',
      name: 'im-bridge',
      category: 'connector',
      version: '0.5.0',
      displayName: { 'en-US': 'IM & Collaboration Connectors' },
      description: { 'en-US': 'Unified IM and email connectors' },
      runtime: { kind: 'builtin' },
      contributes: {
        views: [{ id: 'workspace', title: { 'en-US': 'IM Workspace' }, entry: 'index.html', slot: 'subpage', order: 10, supportsMobile: true }],
        connectors: [
          { id: 'feishu', connectorKind: 'im', icon: 'feishu', title: { 'en-US': 'Feishu' }, description: { 'en-US': 'Feishu messaging' } },
          { id: 'dingtalk', connectorKind: 'im', icon: 'dingtalk', title: { 'en-US': 'DingTalk' }, description: { 'en-US': 'DingTalk messaging' } },
          { id: 'email', connectorKind: 'email', icon: 'email', title: { 'en-US': 'Email (IMAP / SMTP)' }, description: { 'en-US': 'Multi-account email' } },
          { id: 'slack', connectorKind: 'im', icon: 'slack', title: { 'en-US': 'Slack' }, description: { 'en-US': 'Slack workspaces' } },
        ],
        configGroups: [
          { key: 'inbound', title: { 'en-US': 'Legacy app-bot bridge' } },
        ],
        configFields: [
          { key: 'app_id', group: 'inbound', title: { 'en-US': 'App ID' } },
        ],
      },
    },
    enabled: true,
    installed: '2026-12-25',
  }
  vi.mocked(api).mockImplementation(async (method, path, body?: any) => {
    if (path === '/plugins') return [connectorPlugin]
    if (method === 'POST' && path === '/plugins/roam.im-bridge/run' && body?.command === 'im-bridge.accounts-list') {
      return {
        items: [
          { id: 'acc-1', platform: 'feishu', name: 'Work Feishu', connected: true },
          { id: 'acc-2', platform: 'dingtalk', name: 'Corp DingTalk', connected: false },
        ],
      }
    }
    if (method === 'GET' && path.endsWith('/config')) return { app_id: 'cli_test' }
    return {}
  })

  render(<PluginsPanel initialId="roam.im-bridge" subPath={['config']} onSelect={vi.fn()} />)

  const subpage = await screen.findByRole('region', { name: 'IM & Collaboration Connectors' })
  const accountsSection = within(subpage).getByRole('region', { name: 'plugins.connector.accountsTitle' })
  const feishuRow = within(accountsSection).getByRole('article', { name: 'Feishu' })
  const dingtalkRow = within(accountsSection).getByRole('article', { name: 'DingTalk' })
  const emailRow = within(accountsSection).getByRole('article', { name: 'Email (IMAP / SMTP)' })
  const slackRow = within(accountsSection).getByRole('article', { name: 'Slack' })

  await waitFor(() => expect(within(feishuRow).getByText('plugins.connector.connectedCount')).toBeTruthy())
  expect(within(feishuRow).getByRole('button', { name: 'plugins.connector.manage' })).toBeTruthy()
  expect(within(dingtalkRow).getByText('plugins.connector.pendingAuth')).toBeTruthy()
  expect(within(emailRow).getByText('plugins.connector.notConnected')).toBeTruthy()
  expect(within(emailRow).getByRole('button', { name: 'plugins.connector.connect' })).toBeTruthy()
  expect(within(slackRow).getByText('plugins.connector.notConnected')).toBeTruthy()

  // Clicking a platform opens ConnectorConfigDrawer
  fireEvent.click(within(feishuRow).getByRole('button', { name: 'plugins.connector.manage' }))
  const drawer = await screen.findByRole('dialog')
  expect(within(drawer).getByText('Work Feishu')).toBeTruthy()
  fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))

  // Legacy config form is collapsed by default and expands on click
  const legacyToggle = within(subpage).getByRole('button', { name: 'plugins.connector.legacyConfigTitle' })
  expect(legacyToggle.getAttribute('aria-expanded')).toBe('false')
  expect(within(subpage).queryByRole('textbox', { name: 'App ID' })).toBeNull()

  fireEvent.click(legacyToggle)
  expect(legacyToggle.getAttribute('aria-expanded')).toBe('true')
  const appIdInput = await within(subpage).findByRole('textbox', { name: 'App ID' }) as HTMLInputElement
  await waitFor(() => expect(appIdInput.value).toBe('cli_test'))
})
