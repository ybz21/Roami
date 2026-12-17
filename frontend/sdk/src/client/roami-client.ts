import {
  RoamiApiError,
  type AgentDescriptor,
  type ConnectionProbe,
  type CreateSessionInput,
  type MaterializedOverlay,
  type McpServerInput,
  type MintTokenRequest,
  type RemoteEndpoint,
  type RoamiClientConfig,
  type SessionRecord,
  type SkillInput,
  type SwitchAgentInput,
  type TokenProvider,
  type VirtualFileEntry,
  type WorkspaceFileInfo,
  type WorkspaceInput,
  type WorkspaceRecord,
} from './types'

/** Normalizes a remote Roami server URL to a clean origin + optional base path without trailing slash. */
export function normalizeServerUrl(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) {
    throw new Error('RoamiClient requires a non-empty serverUrl (e.g. https://roami.example.com:13579)')
  }
  const parsed = new URL(trimmed)
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error(`Unsupported serverUrl protocol: ${parsed.protocol}`)
  }
  const cleanPath = parsed.pathname.replace(/\/+$/, '').replace(/\/api$/, '')
  return `${parsed.origin}${cleanPath}`
}

export class RoamiClient {
  private serverUrl: string
  private nodeId?: string
  private token?: TokenProvider
  private apiKey?: string
  private credentials: RequestCredentials
  private fetchImpl: typeof globalThis.fetch
  private endpointListeners = new Set<(ep: RemoteEndpoint) => void>()

  constructor(config: RoamiClientConfig) {
    this.serverUrl = normalizeServerUrl(config.serverUrl)
    this.nodeId = config.nodeId?.trim() || undefined
    this.token = config.token
    this.apiKey = config.apiKey?.trim() || undefined
    this.credentials = config.credentials ?? 'omit'
    this.fetchImpl = config.fetch ?? ((input, init) => globalThis.fetch(input, init))
  }

  getEndpoint(): RemoteEndpoint {
    return { serverUrl: this.serverUrl, nodeId: this.nodeId, token: this.token }
  }

  /** Reconfigures the remote Roami server address, cluster node, or token at runtime. */
  setEndpoint(next: Partial<RemoteEndpoint>): RemoteEndpoint {
    if (next.serverUrl !== undefined) {
      this.serverUrl = normalizeServerUrl(next.serverUrl)
    }
    if ('nodeId' in next) {
      this.nodeId = next.nodeId?.trim() || undefined
    }
    if ('token' in next) {
      this.token = next.token
    }
    const snapshot = this.getEndpoint()
    this.endpointListeners.forEach((fn) => fn(snapshot))
    return snapshot
  }

  subscribeEndpoint(listener: (ep: RemoteEndpoint) => void): () => void {
    this.endpointListeners.add(listener)
    return () => {
      this.endpointListeners.delete(listener)
    }
  }

  /** Resolves an API path against the configured remote serverUrl and optional Hub nodeId. */
  apiUrl(path: string, hubLocal = false): string {
    const clean = path.startsWith('/') ? path : '/' + path
    const apiPath = clean.startsWith('/api') ? clean : '/api' + clean
    if (this.nodeId && !hubLocal) {
      return `${this.serverUrl}/n/${encodeURIComponent(this.nodeId)}${apiPath}`
    }
    return `${this.serverUrl}${apiPath}`
  }

  /** Resolves a WebSocket URL (ws:// or wss://) against the configured remote serverUrl. */
  wsUrl(path: string, query?: Record<string, string>): string {
    const httpUrl = new URL(this.apiUrl(path))
    httpUrl.protocol = httpUrl.protocol === 'https:' ? 'wss:' : 'ws:'
    if (query) {
      for (const [k, v] of Object.entries(query)) {
        if (v !== undefined && v !== '') {
          httpUrl.searchParams.set(k, v)
        }
      }
    }
    return httpUrl.toString()
  }

  private async resolveToken(): Promise<string> {
    if (!this.token) return ''
    if (typeof this.token === 'function') {
      return (await this.token())?.trim() || ''
    }
    return this.token.trim()
  }

  async request<T>(method: string, path: string, body?: unknown, opts?: { signal?: AbortSignal; hubLocal?: boolean; skipAuth?: boolean; extraHeaders?: Record<string, string> }): Promise<T> {
    const headers: Record<string, string> = { ...(opts?.extraHeaders || {}) }
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json'
    }
    if (!opts?.skipAuth) {
      const tok = await this.resolveToken()
      if (tok) {
        headers['Authorization'] = `Bearer ${tok}`
      }
    }
    const res = await this.fetchImpl(this.apiUrl(path, opts?.hubLocal), {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
      credentials: this.credentials,
      cache: 'no-store',
      signal: opts?.signal,
    })
    const ct = res.headers.get('content-type') || ''
    const payload = ct.includes('application/json') ? await res.json().catch(() => null) : await res.text()
    if (!res.ok) {
      const errObj = typeof payload === 'object' && payload !== null ? (payload as Record<string, any>).error : undefined
      const code = typeof errObj === 'string' ? errObj : errObj?.code || `HTTP_${res.status}`
      const message = typeof errObj === 'string' ? errObj : errObj?.message || code
      throw new RoamiApiError(code, message, res.status, typeof errObj === 'object' ? errObj : undefined)
    }
    if (typeof payload === 'object' && payload !== null && 'data' in payload) {
      return (payload as { data: T }).data
    }
    return payload as T
  }

  /** Probes reachability and latency of the configured remote Roami server. */
  async probeConnection(signal?: AbortSignal): Promise<ConnectionProbe> {
    const started = performance.now()
    try {
      const data = await this.request<{
        ok: boolean
        sdkVersion?: string
        roamiVersion?: string
        nativeTerminal?: boolean
        agents?: number
      }>('GET', '/sdk/health', undefined, { signal, skipAuth: true })
      return {
        ok: Boolean(data?.ok),
        serverUrl: this.serverUrl,
        nodeId: this.nodeId,
        latencyMs: Math.max(1, Math.round(performance.now() - started)),
        sdkVersion: data?.sdkVersion,
        roamiVersion: data?.roamiVersion,
        nativeTerminal: data?.nativeTerminal,
        agents: data?.agents,
      }
    } catch (err) {
      return {
        ok: false,
        serverUrl: this.serverUrl,
        nodeId: this.nodeId,
        latencyMs: Math.max(1, Math.round(performance.now() - started)),
        error: err instanceof Error ? err.message : String(err),
      }
    }
  }

  /** BFF server-side helper: exchanges Master SDK API Key for a short-lived scoped EmbedToken. */
  async mintEmbedToken(req: MintTokenRequest, apiKey?: string): Promise<{ token: string; expiresAt: number }> {
    const key = apiKey || this.apiKey
    if (!key) {
      throw new Error('mintEmbedToken requires an apiKey')
    }
    return this.request('POST', '/sdk/tokens', req, {
      hubLocal: true,
      skipAuth: true,
      extraHeaders: { 'X-Roami-SDK-Key': key },
    })
  }

  async mintWsTicket(signal?: AbortSignal): Promise<{ ticket: string; expiresIn: number }> {
    return this.request('POST', '/sdk/ws-ticket', undefined, { signal })
  }

  async getTerminalWsUrl(sessionId: string, opts?: { pane?: string; readOnly?: boolean }): Promise<string> {
    const { ticket } = await this.mintWsTicket()
    return this.wsUrl(`/term/native/${encodeURIComponent(sessionId)}`, {
      ws_ticket: ticket,
      pane: opts?.pane || '',
      readonly: opts?.readOnly ? '1' : '',
    })
  }

  async listAgents(signal?: AbortSignal): Promise<AgentDescriptor[]> {
    const data = await this.request<{ agents: AgentDescriptor[] }>('GET', '/sdk/agents', undefined, { signal })
    return data?.agents || []
  }

  async createWorkspace(input: WorkspaceInput, signal?: AbortSignal): Promise<{ workspace: WorkspaceRecord; files: WorkspaceFileInfo[] }> {
    return this.request('POST', '/sdk/workspaces', input, { signal })
  }

  async listWorkspaceFiles(workspaceId: string, signal?: AbortSignal): Promise<{ workspace: WorkspaceRecord; files: WorkspaceFileInfo[] }> {
    return this.request('GET', `/sdk/workspaces/${encodeURIComponent(workspaceId)}/files`, undefined, { signal })
  }

  async uploadWorkspaceFiles(workspaceId: string, files: VirtualFileEntry[], signal?: AbortSignal): Promise<{ writtenBytes: number; files: WorkspaceFileInfo[] }> {
    return this.request('PUT', `/sdk/workspaces/${encodeURIComponent(workspaceId)}/files`, { files }, { signal })
  }

  /** Reads browser File / webkitdirectory FileList into VirtualFileEntry[] and uploads to remote Roami. */
  async uploadDirectoryFiles(workspaceId: string, files: FileList | File[], signal?: AbortSignal): Promise<{ writtenBytes: number; files: WorkspaceFileInfo[] }> {
    const entries: VirtualFileEntry[] = []
    for (const file of Array.from(files)) {
      const rel = ((file as File & { webkitRelativePath?: string }).webkitRelativePath || file.name).replace(/^\/+/, '')
      const buf = await file.arrayBuffer()
      entries.push({
        path: rel,
        content: arrayBufferToBase64(buf),
        encoding: 'base64',
      })
    }
    return this.uploadWorkspaceFiles(workspaceId, entries, signal)
  }

  async createSession(input: CreateSessionInput, signal?: AbortSignal): Promise<SessionRecord> {
    return this.request('POST', '/sdk/sessions', input, { signal })
  }

  async ensureSession(input: CreateSessionInput, signal?: AbortSignal): Promise<import('./types').EnsureSessionResult> {
    return this.request('POST', '/sdk/sessions/ensure', input, { signal })
  }

  async listSessions(opts?: { scopeKey?: string; includeArchived?: boolean }, signal?: AbortSignal): Promise<SessionRecord[]> {
    const q = new URLSearchParams()
    if (opts?.scopeKey) q.set('scopeKey', opts.scopeKey)
    if (opts?.includeArchived) q.set('includeArchived', '1')
    const suffix = q.toString() ? `?${q.toString()}` : ''
    const data = await this.request<{ sessions: SessionRecord[] }>('GET', `/sdk/sessions${suffix}`, undefined, { signal })
    return Array.isArray(data?.sessions) ? data.sessions : []
  }

  async getSession(sessionId: string, signal?: AbortSignal): Promise<SessionRecord> {
    return this.request('GET', `/sdk/sessions/${encodeURIComponent(sessionId)}`, undefined, { signal })
  }

  async patchSession(
    sessionId: string,
    patch: { title?: string; model?: string; archived?: boolean; contextEnvelope?: Record<string, unknown> },
  ): Promise<SessionRecord> {
    return this.request('PATCH', `/sdk/sessions/${encodeURIComponent(sessionId)}`, patch)
  }

  async resetSession(sessionId: string): Promise<import('./types').ResetSessionResult> {
    return this.request('POST', `/sdk/sessions/${encodeURIComponent(sessionId)}/reset`, {})
  }

  async interruptSession(sessionId: string): Promise<{ sessionId: string; interrupted: boolean }> {
    return this.request('POST', `/sdk/sessions/${encodeURIComponent(sessionId)}/interrupt`, {})
  }

  async getSessionTail(sessionId: string, signal?: AbortSignal): Promise<import('./types').SessionTailResult> {
    const data = await this.request<import('./types').SessionTailResult>(
      'GET',
      `/sdk/sessions/${encodeURIComponent(sessionId)}/tail`,
      undefined,
      { signal },
    )
    return {
      lines: Array.isArray(data?.lines) ? data.lines : [],
      running: Boolean(data?.running),
    }
  }

  async readWorkspaceFile(workspaceId: string, path: string, signal?: AbortSignal): Promise<import('./types').WorkspaceFileContent> {
    return this.request(
      'GET',
      `/sdk/workspaces/${encodeURIComponent(workspaceId)}/file?path=${encodeURIComponent(path)}`,
      undefined,
      { signal },
    )
  }

  async sendMessage(sessionId: string, text: string, requestId?: string): Promise<{ sessionId: string; requestId: string; delivered: boolean; agent: string; title?: string }> {
    return this.request('POST', `/sdk/sessions/${encodeURIComponent(sessionId)}/messages`, { text, requestId })
  }

  async switchAgent(sessionId: string, input: SwitchAgentInput): Promise<{ session: SessionRecord; previousSessionId: string; strategy?: string }> {
    return this.request('POST', `/sdk/sessions/${encodeURIComponent(sessionId)}/switch-agent`, input)
  }

  async updateOverlay(sessionId: string, patch: { skills?: SkillInput[]; mcps?: McpServerInput[] }): Promise<{ applied: 'hot' | 'restart_required'; overlay: MaterializedOverlay; session: SessionRecord }> {
    return this.request('PATCH', `/sdk/sessions/${encodeURIComponent(sessionId)}/overlay`, patch)
  }

  async deleteSession(sessionId: string): Promise<{ deleted: boolean; sessionId: string }> {
    return this.request('DELETE', `/sdk/sessions/${encodeURIComponent(sessionId)}`)
  }

  async listUserSkills(signal?: AbortSignal): Promise<import('./types').UserSkillRecord[]> {
    const data = await this.request<{ skills: import('./types').UserSkillRecord[] }>('GET', '/sdk/skills', undefined, { signal })
    return Array.isArray(data?.skills) ? data.skills : []
  }

  /** Uploads a .zip/.tar.gz archive, local skill folder, or standalone SKILL.md into the user's isolated skill library. */
  async uploadSkillFiles(files: FileList | File[], enabledDefault = true, signal?: AbortSignal): Promise<import('./types').UserSkillRecord> {
    const token = await this.resolveToken()
    const headers: Record<string, string> = {}
    if (token) headers.Authorization = `Bearer ${token}`
    const form = new FormData()
    form.append('enabledDefault', enabledDefault ? 'true' : 'false')
    const items = Array.from(files)
    if (items.length === 1 && /\.(zip|tar\.gz|tgz)$/i.test(items[0].name)) {
      form.append('archive', items[0], items[0].name)
    } else {
      for (const f of items) {
        const rel = ((f as File & { webkitRelativePath?: string }).webkitRelativePath || f.name).replace(/^\/+/, '')
        form.append('files', f, f.name)
        form.append('paths', rel)
      }
    }
    return this.multipartRequest('/sdk/skills/upload', form, headers, signal)
  }

  async patchUserSkill(id: string, enabledDefault: boolean): Promise<import('./types').UserSkillRecord> {
    return this.request('PATCH', `/sdk/skills/${encodeURIComponent(id)}`, { enabledDefault })
  }

  async deleteUserSkill(id: string): Promise<{ deleted: boolean; id: string }> {
    return this.request('DELETE', `/sdk/skills/${encodeURIComponent(id)}`)
  }

  async listUserMCPs(signal?: AbortSignal): Promise<import('./types').UserMCPRecord[]> {
    const data = await this.request<{ mcps: import('./types').UserMCPRecord[] }>('GET', '/sdk/mcps', undefined, { signal })
    return Array.isArray(data?.mcps) ? data.mcps : []
  }

  async importMCPFile(file: File, signal?: AbortSignal): Promise<import('./types').MCPImportResult> {
    const token = await this.resolveToken()
    const headers: Record<string, string> = {}
    if (token) headers.Authorization = `Bearer ${token}`
    const form = new FormData()
    form.append('file', file, file.name)
    return this.multipartRequest('/sdk/mcps/import', form, headers, signal)
  }

  async importMCPJSON(payload: Record<string, unknown>, signal?: AbortSignal): Promise<import('./types').MCPImportResult> {
    return this.request('POST', '/sdk/mcps/import', payload, { signal })
  }

  async patchUserMCP(id: string, enabledDefault: boolean): Promise<import('./types').UserMCPRecord> {
    return this.request('PATCH', `/sdk/mcps/${encodeURIComponent(id)}`, { enabledDefault })
  }

  async deleteUserMCP(id: string): Promise<{ deleted: boolean; id: string }> {
    return this.request('DELETE', `/sdk/mcps/${encodeURIComponent(id)}`)
  }

  private async multipartRequest<T>(
    path: string,
    form: FormData,
    headers: Record<string, string>,
    signal?: AbortSignal,
  ): Promise<T> {
    const res = await this.fetchImpl(this.apiUrl(path), {
      method: 'POST',
      headers,
      body: form,
      credentials: this.credentials,
      signal,
    })
    const raw = await res.text()
    let payload: any = null
    try {
      payload = raw ? JSON.parse(raw) : null
    } catch {
      payload = null
    }
    if (!res.ok) {
      const code = payload?.error?.code || `HTTP_${res.status}`
      const msg = payload?.error?.message || res.statusText || code
      throw new RoamiApiError(code, msg, res.status)
    }
    return (payload?.data ?? payload) as T
  }

  /** Fetches real incremental conversation transcript turns for rendered chat mode. */
  async getTranscript(
    sessionId: string,
    opts?: { offset?: number; file?: string; limit?: number },
    signal?: AbortSignal,
  ): Promise<import('./types').TranscriptPage> {
    const q = new URLSearchParams()
    if (opts?.offset && opts.offset > 0) {
      q.set('offset', String(opts.offset))
      q.set('boff', '1')
    }
    if (opts?.file) q.set('file', opts.file)
    if (opts?.limit && opts.limit > 0) q.set('limit', String(opts.limit))
    const suffix = q.toString() ? `?${q.toString()}` : ''
    const data = await this.request<import('./types').TranscriptPage>(
      'GET',
      `/sdk/sessions/${encodeURIComponent(sessionId)}/transcript${suffix}`,
      undefined,
      { signal },
    )
    return {
      messages: Array.isArray(data?.messages) ? data.messages : [],
      nextOffset: typeof data?.nextOffset === 'number' ? data.nextOffset : 0,
      file: typeof data?.file === 'string' ? data.file : '',
      more: Boolean(data?.more),
      pending: typeof data?.pending === 'boolean' ? data.pending : undefined,
      replace: Boolean(data?.replace),
    }
  }

  /** Sends recorded WAV audio to Roami's configured ASR endpoint (/api/sdk/speech/transcribe). */
  async transcribeSpeech(audio: Blob, filename = 'voice.wav', signal?: AbortSignal): Promise<string> {
    const token = await this.resolveToken()
    const headers: Record<string, string> = {}
    if (token) headers.Authorization = `Bearer ${token}`
    const form = new FormData()
    form.append('audio', audio, filename)
    const res = await this.fetchImpl(this.apiUrl('/sdk/speech/transcribe'), {
      method: 'POST',
      headers,
      body: form,
      credentials: this.credentials,
      signal,
    })
    const raw = await res.text()
    let payload: any = null
    try {
      payload = raw ? JSON.parse(raw) : null
    } catch {
      payload = null
    }
    if (!res.ok) {
      const code = payload?.error?.code || `HTTP_${res.status}`
      const msg = payload?.error?.message || res.statusText || code
      throw new RoamiApiError(code, msg, res.status)
    }
    return String(payload?.data?.text || payload?.text || '').trim()
  }
}

function arrayBufferToBase64(buf: ArrayBuffer): string {
  const bytes = new Uint8Array(buf)
  let binary = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk))
  }
  return btoa(binary)
}
