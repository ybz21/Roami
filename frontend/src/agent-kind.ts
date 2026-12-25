import { agentDefinition } from './agent-registry'
import { agentUI } from './agents'
import { createSessionPoll } from './session-poll'

// Kinds are registered by the host; this layer validates wire identifiers only.
export type AgentKind = string
export const isAgentKind = (value: unknown): value is AgentKind =>
  typeof value === 'string' && /^[a-z][a-z0-9-]{0,63}$/.test(value) && !['native', 'roami', 'none', 'shell', 'terminal', 'auto', 'unknown', 'cli', 'roami-cli'].includes(value)

const names: Record<string, string> = { native: 'Roami', claude: 'Claude', codex: 'Codex', gemini: 'CLI', opencode: 'OpenCode', pi: 'Pi', antigravity: 'Antigravity CLI', mcode: 'MiniMax Code' }
export const agentName = (kind: string): string => names[kind] || agentDefinition(kind)?.displayName || agentUI.get(kind).displayName()
export const hasRenderedChat = (kind: string): boolean => {
  if (['claude', 'codex', 'opencode', 'pi'].includes(kind)) return true
  return Boolean(agentDefinition(kind)?.capabilities?.transcript)
}

type Inventory = { kinds: Record<string, AgentKind>; alternatives: Record<string, AgentKind[]>; antigravityChat?: Record<string, string>; mcodeChat?: Record<string, string> }
const empty: Inventory = { kinds: {}, alternatives: {}, antigravityChat: {}, mcodeChat: {} }
export const useAgentKindInventory = createSessionPoll<Inventory>('/sessions/agents', 6000, empty, response => ({
  kinds: Object.fromEntries(Object.entries(response?.data || {}).filter(([, kind]) => isAgentKind(kind))) as Inventory['kinds'],
  antigravityChat: Object.fromEntries(Object.entries(response?.antigravityChat || {}).filter(([, id]) => typeof id === 'string')) as Inventory['antigravityChat'],
  mcodeChat: Object.fromEntries(Object.entries(response?.mcodeChat || {}).filter(([, id]) => typeof id === 'string' && id.length > 0)) as Inventory['mcodeChat'],
  alternatives: Object.fromEntries(Object.entries(response?.alternatives || {}).flatMap(([name, kinds]) =>
    Array.isArray(kinds) ? [[name, kinds.filter(isAgentKind)]] : [])),
}))

export function useAgentKinds(enabled = true): Record<string, AgentKind> {
  return useAgentKindInventory(enabled).value.kinds
}
