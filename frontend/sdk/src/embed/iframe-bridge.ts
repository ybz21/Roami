import { normalizeServerUrl, type AgentKind, type FolderMount, type McpServerInput, type SkillInput, type TokenProvider, type WorkspaceInput } from '../client'

export interface RoamiIframeProps {
  defaultAgent?: AgentKind
  allowedAgents?: AgentKind[]
  workspace?: WorkspaceInput
  folders?: FolderMount[]
  skills?: SkillInput[]
  mcps?: McpServerInput[]
  theme?: 'dark' | 'light' | 'auto'
  locale?: 'zh-CN' | 'en-US'
}

export interface RoamiIframeOptions {
  container: HTMLElement
  /** Remote Roami server origin, e.g. "https://roami.example.com:13579" */
  serverUrl: string
  /** Optional custom embed path; defaults to "/embed/agent" */
  embedPath?: string
  nodeId?: string
  token?: TokenProvider
  initialProps?: RoamiIframeProps
}

export interface RoamiIframeHandle {
  iframe: HTMLIFrameElement
  updateProps: (next: Partial<RoamiIframeProps>) => Promise<void>
  on: (event: string, listener: (payload: unknown) => void) => () => void
  destroy: () => void
}

/** Mounts a strongly isolated hosted Roami iframe from a remote serverUrl and bridges props via postMessage. */
export function createRoamiIframe(opts: RoamiIframeOptions): RoamiIframeHandle {
  const origin = new URL(normalizeServerUrl(opts.serverUrl)).origin
  const embedPath = opts.embedPath || '/embed/agent'
  const src = `${normalizeServerUrl(opts.serverUrl)}${embedPath.startsWith('/') ? embedPath : '/' + embedPath}`

  const iframe = document.createElement('iframe')
  iframe.src = src
  iframe.style.width = '100%'
  iframe.style.height = '100%'
  iframe.style.border = '0'
  iframe.setAttribute('title', 'Roami Agent Studio')
  opts.container.appendChild(iframe)

  let currentProps: RoamiIframeProps = { ...(opts.initialProps || {}) }
  const listeners = new Map<string, Set<(payload: unknown) => void>>()

  const resolveToken = async (): Promise<string> => {
    if (!opts.token) return ''
    return typeof opts.token === 'function' ? await opts.token() : opts.token
  }

  const sendInit = async (type: 'roami:init' | 'roami:update') => {
    const tok = await resolveToken()
    iframe.contentWindow?.postMessage(
      {
        source: 'roami-agent-host',
        type,
        payload: {
          ...currentProps,
          nodeId: opts.nodeId,
          token: tok,
        },
      },
      origin,
    )
  }

  const onMessage = (ev: MessageEvent) => {
    if (ev.origin !== origin) return
    const data = ev.data
    if (!data || data.source !== 'roami-agent-embed') return
    if (data.type === 'roami:loaded') {
      void sendInit('roami:init')
    }
    const set = listeners.get(data.type)
    if (set) {
      set.forEach((fn) => fn(data.payload))
    }
  }

  window.addEventListener('message', onMessage)

  return {
    iframe,
    updateProps: async (next) => {
      currentProps = { ...currentProps, ...next }
      await sendInit('roami:update')
    },
    on: (event, listener) => {
      let set = listeners.get(event)
      if (!set) {
        set = new Set()
        listeners.set(event, set)
      }
      set.add(listener)
      return () => {
        set?.delete(listener)
      }
    },
    destroy: () => {
      window.removeEventListener('message', onMessage)
      iframe.remove()
      listeners.clear()
    },
  }
}
