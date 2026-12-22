import { nodeApi } from '../cluster/node-url'
import { THEME_TOKENS, type ThemeMode } from '../../theme'
import type { WindowSize } from '../../layout'

export type PluginViewSlot = 'subpage' | 'pluginDetailTab' | 'nodeInspector'

export type PluginViewContrib = {
  id: string
  title?: Record<string, string>
  entry: string
  slot?: PluginViewSlot
  order?: number
  supportsMobile?: boolean
}

export type PluginBridgeContext = {
  pluginId: string
  viewId: string
  theme: ThemeMode
  tokens: Record<string, string>
  locale: string
  layout: {
    size: WindowSize
    pointer: 'coarse' | 'fine'
    phone: boolean
    desktop: boolean
  }
  visible: boolean
  subRoute?: string
}

export type HostBridgeMessage =
  | { source: 'roami-host'; type: 'host:init' | 'host:context'; context: PluginBridgeContext }
  | { source: 'roami-host'; type: 'host:response'; reqId: string; ok: boolean; data?: unknown; error?: string }

export type PluginBridgeMessage =
  | { source: 'roami-plugin'; type: 'plugin:ready'; reqId?: string }
  | { source: 'roami-plugin'; type: 'plugin:runCommand'; reqId?: string; payload?: { command?: string; args?: Record<string, string>; cacheable?: boolean } }
  | { source: 'roami-plugin'; type: 'plugin:toast'; reqId?: string; payload?: { level?: 'info' | 'success' | 'warning' | 'error'; text?: string } }
  | { source: 'roami-plugin'; type: 'plugin:confirm'; reqId?: string; payload?: { title?: string; content?: string; okText?: string; cancelText?: string; danger?: boolean } }
  | { source: 'roami-plugin'; type: 'plugin:navigate'; reqId?: string; payload?: { target?: string; session?: string } }
  | { source: 'roami-plugin'; type: 'plugin:resize'; reqId?: string; payload?: { height?: number; fillViewport?: boolean } }
  | { source: 'roami-plugin'; type: 'plugin:setSubRoute'; reqId?: string; payload?: { path?: string } }

const SYNCED_CSS_TOKENS = [
  '--bg-base', '--bg-container', '--bg-elevated', '--bg-term',
  '--border', '--border-subtle',
  '--text-bright', '--text-dim', '--text-dimmer',
  '--accent', '--accent-solid', '--accent-soft', '--accent-border', '--on-accent',
  '--ok', '--ok-solid', '--ok-soft', '--ok-border',
  '--warn', '--warn-soft', '--warn-border',
  '--danger', '--danger-soft', '--danger-border',
  '--sel-bg', '--list-hover',
  '--fs-micro', '--fs-meta', '--fs-sm', '--fs-body', '--fs-lg', '--fs-title',
  '--r-xs', '--r-sm', '--r-card', '--r-pill',
  '--sp-1', '--sp-2', '--sp-3', '--sp-4', '--sp-5',
  '--tap', '--ctl-h', '--pad-page',
] as const

const ALLOWED_NAV_PREFIXES = new Set([
  'home', 'projects', 'files', 'capabilities', 'plugins', 'settings',
  'tools', 'hub', 'swarm', 'browser', 'phone', 'term', 'okr',
])

export function normalizePluginViewEntry(entry: string): string | null {
  const raw = (entry || '').trim()
  if (!raw || raw.startsWith('/') || raw.includes('\\') || raw.includes('\0')) return null
  const stripped = raw.replace(/^\.\//, '').replace(/^ui\//, '')
  const segments = stripped.split('/').filter(Boolean)
  if (!segments.length || segments.some(seg => seg === '..' || seg === '.')) return null
  return segments.join('/')
}

export function pluginViewAssetUrl(pluginId: string, entry: string): string | null {
  const normalized = normalizePluginViewEntry(entry)
  if (!normalized) return null
  const encodedPath = normalized.split('/').map(encodeURIComponent).join('/')
  return nodeApi(`/plugins/${encodeURIComponent(pluginId)}/ui/${encodedPath}`)
}

export function collectHostCssTokens(mode: ThemeMode): Record<string, string> {
  const tokens: Record<string, string> = { ...THEME_TOKENS[mode].css }
  if (typeof window === 'undefined' || typeof document === 'undefined') return tokens
  const style = window.getComputedStyle(document.documentElement)
  for (const key of SYNCED_CSS_TOKENS) {
    const val = style.getPropertyValue(key).trim()
    if (val) tokens[key] = val
  }
  return tokens
}

/** Validates a plugin navigation request against the host route whitelist, returning a route without `#/`. */
export function resolveSafePluginNavTarget(target: string): string | null {
  const raw = (target || '').trim()
  if (!raw) return null
  // Reject explicit URI schemes (javascript:, http:, https:, data:, etc.)
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(raw)) return null
  const cleaned = raw.replace(/^#\/?/, '').replace(/^\/+/, '')
  if (!cleaned || cleaned.includes('..') || cleaned.includes('\\')) return null
  const firstSegment = cleaned.split(/[/?]/)[0]
  if (!ALLOWED_NAV_PREFIXES.has(firstSegment)) return null
  return cleaned
}

/** Validates a plugin sub-route path segment sequence; returns '' for root or null if unsafe. */
export function sanitizePluginSubRoute(path: string): string | null {
  const raw = (path || '').trim()
  if (!raw) return ''
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(raw) || raw.includes('\\') || raw.includes('\0') || raw.includes('?') || raw.includes('#')) {
    return null
  }
  const segments = raw.replace(/^\/+/, '').replace(/\/+$/, '').split('/').filter(Boolean)
  if (segments.some(seg => seg === '.' || seg === '..')) return null
  return segments.join('/')
}

export function isPluginBridgeMessage(data: unknown): data is PluginBridgeMessage {
  return !!data && typeof data === 'object' && (data as { source?: unknown }).source === 'roami-plugin'
    && typeof (data as { type?: unknown }).type === 'string'
}
