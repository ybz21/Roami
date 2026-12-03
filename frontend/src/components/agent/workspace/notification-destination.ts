import type { AgentNotice } from './agent-protocol'

export type NotificationResolver = (notice: Pick<AgentNotice, 'conversation_id' | 'branch_id' | 'message_id'>, home: string) => Promise<string | null>

let resolver: NotificationResolver | null = null

export function registerNotificationResolver(next: NotificationResolver) {
  resolver = next
  return () => { if (resolver === next) resolver = null }
}

export async function notificationDestination(notice: Pick<AgentNotice, 'conversation_id' | 'branch_id' | 'message_id'>, home: string): Promise<string | null> {
  return resolver ? resolver(notice, home) : null
}
