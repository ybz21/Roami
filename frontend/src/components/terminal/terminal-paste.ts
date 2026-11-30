export function isTerminalPasteShortcut(event: Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'shiftKey' | 'metaKey' | 'altKey'>) {
  return event.key.toLowerCase() === 'v' && !event.altKey &&
    (event.metaKey ? !event.ctrlKey : event.ctrlKey && event.shiftKey)
}

export async function forwardAuthorizationPaste(
  socket: Pick<WebSocket, 'readyState' | 'send'>,
  readText: () => string | Promise<string>,
  isCurrent: () => boolean,
) {
  const text = (await readText()).replace(/[\r\n]/g, '')
  if (text && isCurrent() && socket.readyState === WebSocket.OPEN) {
    socket.send(new TextEncoder().encode(text))
  }
}
