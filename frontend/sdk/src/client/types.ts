export type AgentKind = string

export type TokenProvider = string | (() => string | Promise<string>)

export interface RemoteEndpoint {
  /** Remote Roami server origin, e.g. "https://roami.example.com:13579" */
  serverUrl: string
  /** Optional cluster node ID when connecting through a Roami Hub */
  nodeId?: string
  /** Static EmbedToken or async getter (e.g. from host BFF) */
  token?: TokenProvider
}

export interface RoamiClientConfig extends RemoteEndpoint {
  /** Optional Master SDK API Key (for server-side BFF mintEmbedToken calls only) */
  apiKey?: string
  /** Fetch credentials policy; defaults to 'omit' for cross-origin Bearer auth */
  credentials?: RequestCredentials
  /** Custom fetch implementation (optional) */
  fetch?: typeof globalThis.fetch
}

export interface ConnectionProbe {
  ok: boolean
  serverUrl: string
  nodeId?: string
  latencyMs: number
  sdkVersion?: string
  roamiVersion?: string
  nativeTerminal?: boolean
  agents?: number
  error?: string
}

export interface AgentModelOption {
  id: string
  label: string
  provider?: string
}

export interface AgentDescriptor {
  kind: AgentKind
  displayName: string
  command?: string
  interactive: boolean
  models: boolean
  defaultModel?: string
  availableModels?: AgentModelOption[]
  modelSwitchMode?: 'slash_command' | 'restart'
  renderedChat: boolean
  hotReloadable: boolean
  requiresScopedLaunch?: boolean
  overlayMode?: string
}

export interface VirtualFileEntry {
  path: string
  content: string
  encoding?: 'utf-8' | 'base64'
}

export interface FolderMount {
  id?: string
  alias: string
  type: 'path' | 'virtual'
  path?: string
  files?: VirtualFileEntry[]
  access?: 'ro' | 'rw'
  locked?: boolean
  realDir?: string
}

export type WorkspaceInput =
  | { mode: 'path'; path: string; allowCreate?: boolean; folders?: FolderMount[] }
  | { mode: 'worktree'; repoPath: string; baseBranch?: string; branch?: string; folders?: FolderMount[] }
  | { mode: 'upload'; files?: VirtualFileEntry[]; folders?: FolderMount[] }

export interface WorkspaceRecord {
  id: string
  mode: 'path' | 'upload' | 'worktree' | string
  workdir: string
  branch?: string
  ephemeral: boolean
  readOnly: boolean
  folders: FolderMount[]
  createdAt: string
  totalBytes: number
}

export interface WorkspaceFileInfo {
  path: string
  isDir: boolean
  size: number
}

export interface SkillInput {
  id?: string
  source: 'registry' | 'inline' | 'path'
  name: string
  version?: string
  description?: string
  skillMd?: string
  path?: string
  files?: VirtualFileEntry[]
  enabled?: boolean
  locked?: boolean
  hidden?: boolean
}

export interface McpServerInput {
  id?: string
  name: string
  transport: 'ref' | 'streamable_http' | 'sse' | 'stdio'
  refName?: string
  url?: string
  templateId?: string
  args?: string[]
  headers?: Record<string, string>
  headerSecretRefs?: Record<string, string>
  readOnlyTools?: string[]
  enabled?: boolean
  locked?: boolean
  hidden?: boolean
}

export interface MaterializedOverlay {
  sessionId: string
  agent: AgentKind
  overlayDir: string
  envPreview: Record<string, string>
  launchArgs: string[]
  launchPreview: string
  hotReloadable: boolean
  skillNames: string[]
  mcpNames: string[]
}

export type SessionMode = 'multi' | 'bound' | 'single' | 'controlled'

export interface SessionRecord {
  sessionId: string
  workspaceId: string
  scopeKey?: string
  title?: string
  agent: AgentKind
  model?: string
  workdir: string
  branch?: string
  folders: FolderMount[]
  skills: SkillInput[]
  mcps: McpServerInput[]
  contextEnvelope?: Record<string, unknown>
  generation?: number
  providerSessionId?: string
  state?: 'created' | 'running' | 'hibernated' | 'archived' | 'deleted' | string
  overlay?: MaterializedOverlay
  nativeSession: boolean
  lastActiveAt?: string
  createdAt: string
}

export interface CreateSessionInput {
  agent?: AgentKind
  model?: string
  scopeKey?: string
  title?: string
  workspaceId?: string
  workspace?: WorkspaceInput
  folders?: FolderMount[]
  skills?: SkillInput[]
  mcps?: McpServerInput[]
  contextEnvelope?: Record<string, unknown>
  label?: string
  prompt?: string
}

export interface EnsureSessionResult {
  session: SessionRecord
  resumed: boolean
}

export interface ResetSessionResult {
  session: SessionRecord
  reset: boolean
}

export interface SessionTailResult {
  lines: string[]
  running: boolean
}

export interface WorkspaceFileContent {
  path: string
  size: number
  truncated: boolean
  isBinary: boolean
  content: string
}

export interface UserSkillRecord {
  id: string
  name: string
  description?: string
  source: 'upload_archive' | 'upload_dir' | 'inline' | string
  fileCount: number
  totalBytes: number
  enabledDefault: boolean
  createdAt: string
  updatedAt: string
}

export interface UserMCPRecord {
  id: string
  name: string
  transport: 'streamable_http' | 'sse' | 'stdio_template' | string
  url?: string
  templateId?: string
  headerKeys?: string[]
  headerSecretRefs?: Record<string, string>
  enabledDefault: boolean
  createdAt: string
  updatedAt: string
}

export interface MCPImportRejection {
  name: string
  code: string
  reason: string
}

export interface MCPImportResult {
  imported: UserMCPRecord[]
  rejected: MCPImportRejection[]
}

export interface SwitchAgentInput {
  agent: AgentKind
  model?: string
  strategy?: 'clean' | 'handoff'
  handoffBrief?: string
}

export interface MintTokenRequest {
  subject?: string
  appId?: string
  tenantId?: string
  ttlSeconds?: number
  scopes?: string[]
  allowedAgents?: AgentKind[]
  defaultAgent?: AgentKind
  allowedRoots?: string[]
  allowCreateEphemeral?: boolean
  allowWorktree?: boolean
  maxUploadBytes?: number
  readOnly?: boolean
  allowInlineSkills?: boolean
  allowedMcpHosts?: string[]
  allowedStdioTemplates?: string[]
  pinnedSkills?: string[]
  pinnedMcps?: string[]
  secretBindings?: Record<string, string>
}

export interface TranscriptBlock {
  kind: 'text' | 'thinking' | 'tool_use' | 'tool_result' | string
  text?: string
  name?: string
  input?: string
  id?: string
  toolUseId?: string
  isError?: boolean
}

export interface TranscriptMessage {
  id?: string
  role: 'user' | 'assistant' | 'tool' | 'system' | string
  blocks: TranscriptBlock[]
  ts?: string
  final?: boolean
}

export interface TranscriptPage {
  messages: TranscriptMessage[]
  nextOffset: number
  file: string
  more?: boolean
  pending?: boolean
  replace?: boolean
}

export class RoamiApiError extends Error {
  readonly code: string
  readonly status: number
  readonly details?: Record<string, unknown>

  constructor(code: string, message: string, status: number, details?: Record<string, unknown>) {
    super(message || code)
    this.name = 'RoamiApiError'
    this.code = code
    this.status = status
    this.details = details
  }
}
