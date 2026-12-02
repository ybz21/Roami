// @vitest-environment jsdom
import { expect, it, vi } from 'vitest'
import { forwardAuthorizationPaste, isTerminalPasteShortcut } from './terminal-paste'

it.each([
  { key: 'v', ctrlKey: false, shiftKey: false, metaKey: true, altKey: false },
  { key: 'V', ctrlKey: true, shiftKey: true, metaKey: false, altKey: false },
])('forwards the fake code on an authorization paste shortcut', async event => {
  expect(isTerminalPasteShortcut(event)).toBe(true)
  const socket = { readyState: WebSocket.OPEN, send: vi.fn() }
  await forwardAuthorizationPaste(socket, async () => 'fake-code\r\n', () => true)
  expect(socket.send.mock.calls).toEqual([[new TextEncoder().encode('fake-code')]])
})

it('drops clipboard text if the authorization terminal changes during the read', async () => {
  const socket = { readyState: WebSocket.OPEN, send: vi.fn() }
  let current = true
  await forwardAuthorizationPaste(socket, async () => {
    current = false
    return 'fake-code'
  }, () => current)
  expect(socket.send).not.toHaveBeenCalled()
})
