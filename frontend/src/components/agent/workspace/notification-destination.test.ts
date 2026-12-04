// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { notificationDestination, registerNotificationResolver } from './notification-destination'
import type { AgentNotice } from './agent-protocol'

const notice = { conversation_id: 'main', branch_id: 'branch', message_id: 'message' } as AgentNotice
const reset = () => registerNotificationResolver(async () => null)
afterEach(reset)

it('has no destination until a product module registers one', async () => {
  expect(await notificationDestination(notice, 'home')).toBeNull()
})

it('delegates lookup to the registered resolver and releases it', async () => {
  const resolver = vi.fn(async () => '#/team/main')
  const release = registerNotificationResolver(resolver)
  expect(await notificationDestination(notice, 'home')).toBe('#/team/main')
  expect(resolver).toHaveBeenCalledWith(notice, 'home')
  release()
  expect(await notificationDestination(notice, 'home')).toBeNull()
})
