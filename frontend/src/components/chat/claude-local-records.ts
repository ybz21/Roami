import type { Msg } from './types'

export function isClaudeLocalRecord(message: Msg) {
  return message.source === 'claude_local_command' || message.source === 'claude_local_output' || message.source === 'claude_local_notice'
}

export function groupClaudeLocalRecords(messages: Msg[]): Msg[] {
  const commands = new Map<string, { command: Msg; related: Msg[] }>()
  const ambiguous = new Set<string>()
  for (const message of messages) {
    if (message.source !== 'claude_local_command' || !message.sourcePromptId) continue
    if (commands.has(message.sourcePromptId)) ambiguous.add(message.sourcePromptId)
    else commands.set(message.sourcePromptId, { command: message, related: [] })
  }
  for (const message of messages) {
    const id = message.sourcePromptId
    if (!id || ambiguous.has(id) || !isClaudeLocalRecord(message) || message.source === 'claude_local_command') continue
    commands.get(id)?.related.push(message)
  }
  return messages.flatMap(message => {
    const id = message.sourcePromptId
    const scoped = id && !ambiguous.has(id) && isClaudeLocalRecord(message) ? commands.get(id) : undefined
    if (!scoped || !scoped.related.length) return [message]
    if (message !== scoped.command) return []
    return [{ ...message, localRelated: scoped.related }]
  })
}
