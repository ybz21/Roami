import workerSource from '../public/sw.js?raw'
import { expect, it, vi } from 'vitest'
import { readAgentPage } from './components/agent/workspace/agent-page-route'

function worker() {
  const listeners = new Map<string, (event: any) => void>()
  const showNotification = vi.fn(async (_title: string, _options: any) => {})
  const openWindow = vi.fn(async (_path: string) => {})
  const setAppBadge = vi.fn(async (_count: number) => {})
  const fetch = vi.fn()
  const self = {
    addEventListener: (name: string, handler: (event: any) => void) => listeners.set(name, handler),
    navigator: { language: 'en-US', setAppBadge, clearAppBadge: vi.fn() },
    registration: { showNotification },
    clients: { matchAll: async () => [], openWindow },
  }
  new Function('self', 'fetch', workerSource)(self, fetch)
  async function dispatch(name: string, fields: any) {
    let pending: Promise<unknown> | undefined
    listeners.get(name)!({ ...fields, waitUntil: (value: Promise<unknown>) => { pending = value } })
    await pending
  }
  return { dispatch, showNotification, openWindow, setAppBadge, fetch }
}

it('shows a hidden preview with the canonical agent badge and routes to the original message', async () => {
  const w = worker()
  await w.dispatch('push', { data: { json: () => ({ id: 42, type: 'agent.message', conversation: 'conversation', branch: 'branch', message: 'message', title: 'Roami', body: '', hidePreview: true, locale: 'en-US', badge: 7 }) } })
  const [title, options] = w.showNotification.mock.calls[0]
  expect(title).toBe('Roami')
  expect(options.body).toBe('New message from your agent')
  expect(options.tag).toBe('agent:conversation')
  expect(w.setAppBadge).toHaveBeenCalledWith(7)
  await w.dispatch('notificationclick', { notification: { data: options.data, close: vi.fn() } })
  expect(w.openWindow).toHaveBeenCalledWith('/#/home/conversation/branch/message')
})

it('opens the source conversation inbox for a hidden system notice without a message anchor', async () => {
  const w = worker()
  await w.dispatch('push', { data: { json: () => ({ id: 43, type: 'agent.notification', conversation: 'project-main', branch: 'project-branch', hidePreview: true, title: 'Roami', body: 'Hidden background failure', badge: 1 }) } })
  const [, options] = w.showNotification.mock.calls[0]
  expect(options.tag).toBe('agent:notification:project-main')
  expect(options.body).not.toContain('Hidden background failure')
  await w.dispatch('notificationclick', { notification: { data: options.data, close: vi.fn() } })
  const [path] = w.openWindow.mock.calls[0]
  expect(path).toBe('/#/home/notifications/home%2Fproject-main')
  expect(readAgentPage(path.slice(3))).toMatchObject({ view: 'notifications', origin: 'home/project-main' })
})

it.each(['agent.message', 'agent.notification'])('rejects arbitrary navigation and terminal actions for %s', async type => {
  const w = worker()
  await w.dispatch('notificationclick', { action: 'allow', notification: { data: { type, session: 'not-a-terminal', conversation: 'https://evil.test', branch: 'branch', message: 'message' }, close: vi.fn() } })
  expect(w.fetch).not.toHaveBeenCalled()
  expect(w.openWindow).toHaveBeenCalledWith('/#/home')
})
