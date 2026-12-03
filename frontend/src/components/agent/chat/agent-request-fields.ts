// Extension slots keep project-specific request metadata out of the shared agent UI.
export type AgentRequestFields = Record<string, unknown>

export type AgentPreparedMessage = string | {
  payload: string
  fields?: AgentRequestFields
  receiptFields?: AgentRequestFields
}

const QUEUED_CORE_FIELDS = new Set(['id', 'text', 'payload', 'fields', 'receiptFields', 'attachments', 'state'])

// Queued items from an older bundle may still carry their product field at the top level.
export function queuedRequestFields(item: Record<string, unknown>): AgentRequestFields {
  const extra: AgentRequestFields = { ...(item.fields as AgentRequestFields | undefined) }
  for (const [key, value] of Object.entries(item)) {
    if (!QUEUED_CORE_FIELDS.has(key)) extra[key] = value
  }
  return extra
}
