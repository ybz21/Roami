// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import PluginWebview from './PluginWebview'
import { normalizePluginViewEntry, resolveSafePluginNavTarget } from './plugin-bridge'
import { api } from '../../api'

const layout = vi.hoisted(() => ({ size: 'large' as const, coarse: false, phone: false, desktop: true }))
const theme = vi.hoisted(() => ({ mode: 'dark' as 'dark' | 'light' }))
const toastFns = vi.hoisted(() => ({
  info: vi.fn(),
  success: vi.fn(),
  warning: vi.fn(),
  error: vi.fn(),
}))
const confirmFn = vi.hoisted(() => vi.fn())

vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../layout', () => ({ useLayout: () => layout }))
vi.mock('../../theme', () => ({
  THEME_TOKENS: {
    dark: { css: { '--bg-base': '#0d1117', '--accent': '#58a6ff' } },
    light: { css: { '--bg-base': '#f6f8fa', '--accent': '#0969da' } },
  },
  useThemeMode: () => ({ mode: theme.mode, toggle: vi.fn(), setMode: vi.fn() }),
}))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (k: string) => k, locale: 'zh-CN' }) }))
vi.mock('antd', async () => {
  const actual = await vi.importActual<typeof import('antd')>('antd')
  return {
    ...actual,
    message: toastFns,
    Modal: { ...actual.Modal, confirm: confirmFn },
  }
})

beforeEach(() => {
  layout.size = 'large'
  layout.coarse = false
  layout.phone = false
  layout.desktop = true
  theme.mode = 'dark'
  vi.mocked(api).mockReset()
  toastFns.info.mockReset()
  toastFns.success.mockReset()
  toastFns.warning.mockReset()
  toastFns.error.mockReset()
  confirmFn.mockReset()
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

it('validates entry paths and navigation target whitelists', () => {
  expect(normalizePluginViewEntry('ui/dist/index.html')).toBe('dist/index.html')
  expect(normalizePluginViewEntry('./index.html')).toBe('index.html')
  expect(normalizePluginViewEntry('../secret.html')).toBeNull()
  expect(normalizePluginViewEntry('/etc/passwd')).toBeNull()
  expect(normalizePluginViewEntry('ui\\index.html')).toBeNull()

  expect(resolveSafePluginNavTarget('#/projects/demo')).toBe('projects/demo')
  expect(resolveSafePluginNavTarget('capabilities/plugins/roam.keepalive')).toBe('capabilities/plugins/roam.keepalive')
  expect(resolveSafePluginNavTarget('javascript:alert(1)')).toBeNull()
  expect(resolveSafePluginNavTarget('https://evil.example')).toBeNull()
  expect(resolveSafePluginNavTarget('#/unknown/path')).toBeNull()
})

it('renders sandboxed iframe without allow-same-origin and syncs host context', () => {
  const view = render(
    <PluginWebview
      pluginId="acme.demo"
      view={{ id: 'main', entry: 'ui/dist/index.html', slot: 'subpage' }}
      title="Demo View"
      active
    />,
  )
  const iframe = screen.getByTitle('Demo View') as HTMLIFrameElement
  expect(iframe.getAttribute('sandbox')).toBe('allow-scripts allow-forms')
  expect(iframe.getAttribute('sandbox')).not.toContain('allow-same-origin')
  expect(iframe.getAttribute('allow')).toBe('microphone')
  expect(iframe.getAttribute('src')).toBe('/api/plugins/acme.demo/ui/dist/index.html')

  const postMessage = vi.fn()
  Object.defineProperty(iframe, 'contentWindow', { value: { postMessage }, configurable: true })

  // Plugin signals ready -> host replies with host:init containing tokens, locale, layout, visible
  window.dispatchEvent(new MessageEvent('message', {
    source: iframe.contentWindow,
    data: { source: 'roami-plugin', type: 'plugin:ready' },
  }))
  expect(postMessage).toHaveBeenCalledWith(expect.objectContaining({
    source: 'roami-host',
    type: 'host:init',
    context: expect.objectContaining({
      pluginId: 'acme.demo',
      viewId: 'main',
      theme: 'dark',
      locale: 'zh-CN',
      visible: true,
      layout: { size: 'large', pointer: 'fine', phone: false, desktop: true },
      tokens: expect.objectContaining({ '--bg-base': '#0d1117' }),
    }),
  }), '*')

  // Visibility change propagates visible: false to pause plugin polling
  postMessage.mockClear()
  view.rerender(
    <PluginWebview
      pluginId="acme.demo"
      view={{ id: 'main', entry: 'ui/dist/index.html', slot: 'subpage' }}
      title="Demo View"
      active={false}
    />,
  )
  expect(postMessage).toHaveBeenCalledWith(expect.objectContaining({
    source: 'roami-host',
    type: 'host:context',
    context: expect.objectContaining({ visible: false }),
  }), '*')
})

it('proxies runCommand, toast, confirm, and whitelisted navigate only from its own iframe', async () => {
  vi.mocked(api).mockResolvedValueOnce({ cpu: 42 })
  const onNav = vi.fn()
  const onOpenSession = vi.fn()
  confirmFn.mockImplementation((opts: { onOk?: () => void }) => { opts.onOk?.() })

  render(
    <PluginWebview
      pluginId="acme.demo"
      view={{ id: 'main', entry: 'index.html', slot: 'subpage' }}
      title="Demo View"
      onNav={onNav}
      onOpenSession={onOpenSession}
    />,
  )
  const iframe = screen.getByTitle('Demo View') as HTMLIFrameElement
  const postMessage = vi.fn()
  const fakeWin = { postMessage } as unknown as Window
  Object.defineProperty(iframe, 'contentWindow', { value: fakeWin, configurable: true })

  // Messages from another window must be ignored
  window.dispatchEvent(new MessageEvent('message', {
    source: window,
    data: { source: 'roami-plugin', type: 'plugin:toast', payload: { level: 'error', text: 'spoofed' } },
  }))
  expect(toastFns.error).not.toHaveBeenCalled()

  // runCommand
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:runCommand', reqId: 'r1', payload: { command: 'demo.stats', args: { detail: '1' } } },
  }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/plugins/acme.demo/run', { command: 'demo.stats', args: { detail: '1' }, cacheable: false }))
  await waitFor(() => expect(postMessage).toHaveBeenCalledWith({
    source: 'roami-host', type: 'host:response', reqId: 'r1', ok: true, data: { cpu: 42 }, error: undefined,
  }, '*'))

  // toast
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:toast', reqId: 'r2', payload: { level: 'success', text: 'Saved' } },
  }))
  expect(toastFns.success).toHaveBeenCalledWith('Saved')

  // confirm
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:confirm', reqId: 'r3', payload: { title: 'Proceed?', danger: true } },
  }))
  expect(confirmFn).toHaveBeenCalled()
  expect(postMessage).toHaveBeenCalledWith({
    source: 'roami-host', type: 'host:response', reqId: 'r3', ok: true, data: { confirmed: true }, error: undefined,
  }, '*')

  // navigate (whitelisted route & blocked URL)
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:navigate', reqId: 'r4', payload: { target: '#/projects/alpha' } },
  }))
  expect(onNav).toHaveBeenCalledWith('projects/alpha')

  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:navigate', reqId: 'r5', payload: { target: 'javascript:alert(1)' } },
  }))
  expect(postMessage).toHaveBeenCalledWith({
    source: 'roami-host', type: 'host:response', reqId: 'r5', ok: false, data: undefined, error: 'INVALID_TARGET',
  }, '*')

  // navigate to session
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:navigate', reqId: 'r6', payload: { session: 'sess-1' } },
  }))
  expect(onOpenSession).toHaveBeenCalledWith('sess-1')

  // setSubRoute without handler must return UNSUPPORTED (never fake ok)
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:setSubRoute', reqId: 'r7', payload: { path: 'detail/1' } },
  }))
  expect(postMessage).toHaveBeenCalledWith({
    source: 'roami-host', type: 'host:response', reqId: 'r7', ok: false, data: undefined, error: 'UNSUPPORTED',
  }, '*')
})

it('validates and forwards plugin:setSubRoute when onSubRouteChange is provided', () => {
  const onSubRouteChange = vi.fn()
  render(
    <PluginWebview
      pluginId="acme.demo"
      view={{ id: 'main', entry: 'index.html', slot: 'subpage' }}
      title="Demo View"
      onSubRouteChange={onSubRouteChange}
    />,
  )
  const iframe = screen.getByTitle('Demo View') as HTMLIFrameElement
  const postMessage = vi.fn()
  const fakeWin = { postMessage } as unknown as Window
  Object.defineProperty(iframe, 'contentWindow', { value: fakeWin, configurable: true })

  // Unsafe traversal rejected
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:setSubRoute', reqId: 's1', payload: { path: '../secret' } },
  }))
  expect(onSubRouteChange).not.toHaveBeenCalled()
  expect(postMessage).toHaveBeenCalledWith({
    source: 'roami-host', type: 'host:response', reqId: 's1', ok: false, data: undefined, error: 'INVALID_SUBROUTE',
  }, '*')

  // Valid path forwarded
  window.dispatchEvent(new MessageEvent('message', {
    source: fakeWin,
    data: { source: 'roami-plugin', type: 'plugin:setSubRoute', reqId: 's2', payload: { path: '/items/42/' } },
  }))
  expect(onSubRouteChange).toHaveBeenCalledWith('items/42')
  expect(postMessage).toHaveBeenCalledWith({
    source: 'roami-host', type: 'host:response', reqId: 's2', ok: true, data: undefined, error: undefined,
  }, '*')
})
