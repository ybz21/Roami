import { api } from './api'
import { createSessionPoll } from './session-poll'
import { nodeApi } from './components/cluster/node-url'

export type AgentCapabilities = {
  driverMode?: 'term' | 'api'
  interactive?: boolean
  managed?: boolean
  pinsConvId?: boolean
  transcript?: boolean
  models?: boolean
  reasoningEffort?: boolean
  promptPanel?: boolean
  allowImages?: boolean
  canInstall?: boolean
}

export type AgentDefinition = {
  kind: string
  displayName: string
  driverMode?: 'term' | 'api'
  command: string
  promptFlag?: string
  setupCommand?: string
  interactive: boolean
  managed?: boolean
  models: boolean
  canInstall: boolean
  capabilities?: AgentCapabilities
}
const definitions = new Map<string, AgentDefinition[]>()
const emptyDefinitions: AgentDefinition[] = []
export const agentDefinition = (kind: string) => definitions.get(nodeApi('/agent/registry'))?.find(agent => agent.kind === kind)
const useRegistry = createSessionPoll<AgentDefinition[]>('/agent/registry', 60_000, emptyDefinitions, response => {
  const rows: AgentDefinition[] = Array.isArray(response?.agents) ? response.agents : []
  return rows
}, () => false)
export function useRegisteredAgents(enabled = true) {
  const snapshot = useRegistry(enabled)
  if (snapshot.loaded) definitions.set(nodeApi('/agent/registry'), snapshot.value)
  return snapshot.value
}

export type RegisteredAgent = Partial<AgentDefinition> & {
  verified?: boolean
  settings?: boolean
  kind: string
  installed: boolean
  binary?: string
  version?: string
  versionState?: 'available' | 'unavailable'
  authentication?: 'unknown' | 'required' | 'expired'
  canUpgrade?: boolean
  upgradeMethod?: 'native' | 'npm'
  modelPreset?: string
  quota: {
    state: 'available' | 'unknown'
    reason?: 'gateway' | 'plan_unavailable' | 'provider_managed' | 'login_required' | 'login_expired' | 'no_snapshot' | 'request_failed' | 'rate_limited' | 'loading'
    refreshing?: boolean
    remainingPercent?: number
    windowMinutes?: number
    resetsAt?: number
    observedAt?: string
    source?: string
    windows?: { remainingPercent: number; windowMinutes?: number; resetsAt?: number; label?: string }[]
  }
}

export type GatewayDailyQuota = {
  currency: string
  limit: number | null
  remaining?: number
  resetsAt: number
  observedAt: string
}

type AgentCatalogData = { agents: RegisteredAgent[]; gatewayQuota?: GatewayDailyQuota }

const discoveryRequests = new Map<string, Promise<RegisteredAgent[]>>()
export async function discoverAgents(signal?: AbortSignal): Promise<RegisteredAgent[]> {
  const scope = nodeApi('/agent/professional')
  let request = discoveryRequests.get(scope)
  if (!request) {
    const abort = new AbortController(), timeout = setTimeout(() => abort.abort(), 22_000)
    request = api('GET', '/agent/professional', undefined, { signal: abort.signal }).then(result => result?.agents || []).finally(() => { clearTimeout(timeout); discoveryRequests.delete(scope) })
    discoveryRequests.set(scope, request)
  }
  const rows = await request
  if (signal?.aborted) throw new DOMException('Aborted', 'AbortError')
  return rows
}

export async function discoverAgentCatalog(signal?: AbortSignal): Promise<AgentCatalogData> {
  const [agents, gatewayQuota] = await Promise.all([
    discoverAgents(signal),
    api('GET', '/agent/model-gateway/allowance', undefined, { signal }).then(result => result?.data).catch(() => undefined),
  ])
  return { agents, gatewayQuota }
}

export async function installAgent(kind: string): Promise<void> {
  await api('POST', `/agent/professional/${encodeURIComponent(kind)}/install`)
}

export async function checkAgent(kind: string): Promise<RegisteredAgent> {
  const result = await api('POST', `/agent/professional/${encodeURIComponent(kind)}/check`)
  return result.agent
}

export async function upgradeAgent(kind: string): Promise<RegisteredAgent> {
  const result = await api('POST', `/agent/professional/${encodeURIComponent(kind)}/upgrade`)
  return result.agent
}

export type AgentModelProfile = {
  id: string
  name: string
  baseUrl: string
  model: string
  protocol: string
  authMode: string
  keyEnv?: string
  reasoningEffort?: string
  hasKey: boolean
  applied: boolean
  models?: { id: string; name: string }[]
}

export type AgentModelInput = Omit<AgentModelProfile, 'id' | 'hasKey' | 'applied'> & { apiKey?: string }
export type AgentModelView = {
  mode?: 'official' | 'custom'
  profiles: AgentModelProfile[]
  current: { provider?: string; model?: string; baseUrl?: string }
  revision: string
  activeId?: string
  changed: boolean
  canRestore: boolean
  configPaths: string[]
  opencodeMajor?: number
}

const modelPath = (kind: string) => `/agent/professional/${encodeURIComponent(kind)}/models`

export async function agentModels(kind: string, signal?: AbortSignal): Promise<AgentModelView> {
  return api('GET', modelPath(kind), undefined, { signal })
}

export async function saveAgentModel(kind: string, id: string | undefined, input: AgentModelInput): Promise<AgentModelProfile> {
  const result = await api(id ? 'PUT' : 'POST', modelPath(kind) + (id ? '/' + encodeURIComponent(id) : ''), input)
  return result.profile
}

export async function deleteAgentModel(kind: string, id: string): Promise<void> {
  await api('DELETE', modelPath(kind) + '/' + encodeURIComponent(id))
}

export async function applyAgentModel(kind: string, id: string, revision: string): Promise<AgentModelView> {
  return api('POST', modelPath(kind) + '/' + encodeURIComponent(id) + '/apply', { revision })
}

export async function restoreAgentModel(kind: string, revision: string): Promise<AgentModelView> {
  return api('POST', modelPath(kind) + '/restore', { revision })
}

export async function agentModelOptions(kind: string, input: AgentModelInput & { profileId?: string }, signal?: AbortSignal): Promise<string[]> {
  const result = await api('POST', `/agent/professional/${encodeURIComponent(kind)}/model-options`, input, { signal })
  return result.models
}

export async function verifyAgent(kind: string): Promise<RegisteredAgent> {
  const result = await api('POST', `/agent/professional/${encodeURIComponent(kind)}/verify`)
  return result.agent
}

export type AntigravitySettings = {
  altScreenMode: 'always' | 'never'
  explicit: boolean
}

export async function readAntigravitySettings(signal?: AbortSignal): Promise<AntigravitySettings> {
  return api('GET', '/agent/professional/antigravity/settings', undefined, { signal })
}

export async function saveAntigravitySettings(altScreenMode: 'always' | 'never'): Promise<AntigravitySettings> {
  return api('PUT', '/agent/professional/antigravity/settings', { altScreenMode })
}

export type AgentSettingFile = {
  name: string
  path: string
  format: 'json' | 'jsonc' | 'toml' | 'yaml'
  content: string
  exists: boolean
}

export type AgentSettingsView = {
  kind: string
  revision: string
  files: AgentSettingFile[]
}

export async function agentSettings(kind: string, signal?: AbortSignal): Promise<AgentSettingsView> {
  return api('GET', `/agent/professional/${encodeURIComponent(kind)}/native-settings`, undefined, { signal })
}

export async function saveAgentSettings(kind: string, input: { name: string; content: string; revision: string }): Promise<AgentSettingsView> {
  return api('PUT', `/agent/professional/${encodeURIComponent(kind)}/native-settings`, input)
}

export type AgentGatewayInjectLastRun = {
  runAt?: string
  status?: 'ok' | 'error'
  trigger?: string
  changed: boolean
  durationMs?: number
  summary?: string
  error?: string
}

export type AgentGatewayInjectView = {
  kind: string
  script: string
  isDefault: boolean
  enabled: boolean
  autoSync: boolean
  autoOnLaunch: boolean
  revision: string
  targetPaths: string[]
  lastRun?: AgentGatewayInjectLastRun
  gatewayReady: boolean
  gatewayConnected: boolean
  gatewayBaseUrl: string
  gatewayModelsUrl: string
  defaultModel: string
  providerId: string
  keyDisabled: boolean
}

export type AgentGatewayInjectFileDiff = {
  name: string
  path: string
  format: 'json' | 'jsonc' | 'toml' | 'yaml'
  changed: boolean
  diff: string
}

export type AgentGatewayInjectResult = {
  kind: string
  dryRun: boolean
  applied: boolean
  changed: boolean
  exitCode: number
  durationMs: number
  stdout: string
  stderr: string
  files: AgentGatewayInjectFileDiff[]
  errorCode?: string
  errorDetail?: string
  settingsRevision?: string
}

export async function agentGatewayInject(kind: string, signal?: AbortSignal): Promise<AgentGatewayInjectView> {
  return api('GET', `/agent/model-gateway/inject-scripts/${encodeURIComponent(kind)}`, undefined, { signal })
}

export async function saveAgentGatewayInject(kind: string, input: {
  script?: string
  reset?: boolean
  enabled?: boolean
  autoSync?: boolean
  autoOnLaunch?: boolean
}): Promise<AgentGatewayInjectView> {
  return api('PUT', `/agent/model-gateway/inject-scripts/${encodeURIComponent(kind)}`, input)
}

export async function previewAgentGatewayInject(kind: string, script?: string): Promise<AgentGatewayInjectResult> {
  return api('POST', `/agent/model-gateway/inject-scripts/${encodeURIComponent(kind)}/preview`, script ? { script } : {})
}

export async function runAgentGatewayInject(kind: string, script?: string): Promise<AgentGatewayInjectResult> {
  return api('POST', `/agent/model-gateway/inject-scripts/${encodeURIComponent(kind)}/run`, script ? { script } : {})
}
