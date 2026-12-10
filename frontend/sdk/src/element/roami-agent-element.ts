import { createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import type { RemoteEndpoint } from '../client'
import { RoamiProvider, type SdkLocale, type SdkTheme } from '../react'
import { RoamiAgentStudio, type RoamiAgentStudioProps } from '../ui'
import studioCss from '../ui/studio.css?inline'
import xtermCss from '@xterm/xterm/css/xterm.css?inline'

export interface RoamiElementConfig extends RemoteEndpoint, Omit<RoamiAgentStudioProps, 'onAgentChange' | 'onWorkspaceChange' | 'onError'> {
  theme?: SdkTheme
  locale?: SdkLocale
}

/**
 * Framework-agnostic Shadow DOM Web Component: <roami-agent-studio>
 * Supports HTML attributes (server-url, node-id, token, agent, workdir, theme, locale)
 * as well as complex JS configuration via `el.config = { ... }`.
 */
export class RoamiAgentStudioElement extends HTMLElement {
  static get observedAttributes() {
    return ['server-url', 'node-id', 'token', 'agent', 'workdir', 'theme', 'locale', 'default-view']
  }

  private shadow: ShadowRoot
  private mountNode: HTMLDivElement
  private root: Root | null = null
  private _config: Partial<RoamiElementConfig> = {}

  constructor() {
    super()
    this.shadow = this.attachShadow({ mode: 'open' })
    const style = document.createElement('style')
    style.textContent = `:host { display: block; height: 100%; min-height: 0; }\n${xtermCss}\n${studioCss}`
    this.mountNode = document.createElement('div')
    this.mountNode.style.height = '100%'
    this.mountNode.style.display = 'flex'
    this.mountNode.style.flexDirection = 'column'
    this.shadow.append(style, this.mountNode)
  }

  get config(): Partial<RoamiElementConfig> {
    return this._config
  }

  set config(next: Partial<RoamiElementConfig>) {
    this._config = next || {}
    this.render()
  }

  connectedCallback() {
    this.render()
  }

  disconnectedCallback() {
    this.root?.unmount()
    this.root = null
  }

  attributeChangedCallback() {
    if (this.isConnected) {
      this.render()
    }
  }

  private resolvedConfig(): RoamiElementConfig | null {
    const serverUrl = this._config.serverUrl || this.getAttribute('server-url') || ''
    if (!serverUrl.trim()) return null
    const workdirAttr = this.getAttribute('workdir') || ''
    return {
      ...this._config,
      serverUrl,
      nodeId: this._config.nodeId ?? (this.getAttribute('node-id') || undefined),
      token: this._config.token ?? (this.getAttribute('token') || undefined),
      defaultAgent: this._config.defaultAgent ?? (this.getAttribute('agent') || undefined),
      defaultView:
        this._config.defaultView ??
        ((this.getAttribute('default-view') as 'terminal' | 'chat' | null) || undefined),
      workspace: this._config.workspace ?? (workdirAttr ? { mode: 'path', path: workdirAttr } : undefined),
      theme: (this._config.theme ?? (this.getAttribute('theme') as SdkTheme | null) ?? 'dark'),
      locale: (this._config.locale ?? (this.getAttribute('locale') as SdkLocale | null) ?? 'zh-CN'),
    }
  }

  private render() {
    const cfg = this.resolvedConfig()
    if (!cfg) return
    if (!this.root) {
      this.root = createRoot(this.mountNode)
    }
    const { serverUrl, nodeId, token, theme, locale, ...studioProps } = cfg
    this.root.render(
      createElement(
        RoamiProvider,
        { serverUrl, nodeId, token, theme, locale, children: null },
        createElement(RoamiAgentStudio, {
          ...studioProps,
          onAgentChange: (detail) => {
            this.dispatchEvent(new CustomEvent('roami:agent-change', { detail, bubbles: true, composed: true }))
          },
          onWorkspaceChange: (workdir, workspaceId) => {
            this.dispatchEvent(
              new CustomEvent('roami:workspace-change', {
                detail: { workdir, workspaceId },
                bubbles: true,
                composed: true,
              }),
            )
          },
          onError: (err) => {
            this.dispatchEvent(
              new CustomEvent('roami:error', {
                detail: { message: err.message },
                bubbles: true,
                composed: true,
              }),
            )
          },
        }),
      ),
    )
  }
}

export function registerRoamiElements(tagName = 'roami-agent-studio') {
  if (typeof customElements !== 'undefined' && !customElements.get(tagName)) {
    customElements.define(tagName, RoamiAgentStudioElement)
  }
}
