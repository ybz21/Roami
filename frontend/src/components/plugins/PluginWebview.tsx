import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Alert, Modal, message } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { usePageActive } from '../../page-activity'
import { useThemeMode } from '../../theme'
import {
  collectHostCssTokens,
  isPluginBridgeMessage,
  pluginViewAssetUrl,
  resolveSafePluginNavTarget,
  sanitizePluginSubRoute,
  type HostBridgeMessage,
  type PluginBridgeContext,
  type PluginViewContrib,
} from './plugin-bridge'

export type PluginWebviewProps = {
  pluginId: string
  view: PluginViewContrib
  title: string
  active?: boolean
  subRoute?: string
  onNav?: (route: string) => void
  onOpenSession?: (name: string) => void
  onSubRouteChange?: (path: string) => void
}

const TOAST_LEVELS = new Set(['info', 'success', 'warning', 'error'] as const)

export default function PluginWebview({
  pluginId,
  view,
  title,
  active = true,
  subRoute,
  onNav,
  onOpenSession,
  onSubRouteChange,
}: PluginWebviewProps) {
  const { t, locale } = useI18n()
  const { mode } = useThemeMode()
  const { size, coarse, phone, desktop } = useLayout()
  const pageActive = usePageActive()
  const iframeRef = useRef<HTMLIFrameElement>(null)
  const [docHidden, setDocHidden] = useState(() => typeof document !== 'undefined' && document.hidden)
  const [fillViewport, setFillViewport] = useState((view.slot || 'subpage') === 'subpage')
  const [frameHeight, setFrameHeight] = useState<number | null>(null)

  const src = useMemo(() => pluginViewAssetUrl(pluginId, view.entry), [pluginId, view.entry])
  const visible = active && pageActive && !docHidden

  useEffect(() => {
    setFillViewport((view.slot || 'subpage') === 'subpage')
    setFrameHeight(null)
  }, [pluginId, view.id, view.slot])

  useEffect(() => {
    if (typeof document === 'undefined') return
    const onVis = () => setDocHidden(document.hidden)
    document.addEventListener('visibilitychange', onVis)
    return () => document.removeEventListener('visibilitychange', onVis)
  }, [])

  const context: PluginBridgeContext = useMemo(() => ({
    pluginId,
    viewId: view.id,
    theme: mode,
    tokens: collectHostCssTokens(mode),
    locale,
    layout: {
      size,
      pointer: coarse ? 'coarse' : 'fine',
      phone,
      desktop,
    },
    visible,
    subRoute,
  }), [pluginId, view.id, mode, locale, size, coarse, phone, desktop, visible, subRoute])

  const contextRef = useRef(context)
  contextRef.current = context

  // Keep mutable callback props in a ref so parent re-renders (e.g. inline
  // onSubRouteChange closures) never tear down the message bridge or drop
  // in-flight plugin:runCommand responses.
  const callbacksRef = useRef({ title, onNav, onOpenSession, onSubRouteChange })
  callbacksRef.current = { title, onNav, onOpenSession, onSubRouteChange }

  const postToPlugin = useCallback((msg: HostBridgeMessage) => {
    const win = iframeRef.current?.contentWindow
    if (!win) return
    // Sandboxed iframe without allow-same-origin has opaque origin ('null'), so targetOrigin must be '*'.
    win.postMessage(msg, '*')
  }, [])

  // Push updated context whenever theme, locale, layout, visibility, or subRoute changes.
  useEffect(() => {
    postToPlugin({ source: 'roami-host', type: 'host:context', context })
  }, [context, postToPlugin])

  useEffect(() => {
    let alive = true
    const reply = (reqId: string | undefined, ok: boolean, data?: unknown, error?: string) => {
      if (!alive || !reqId) return
      postToPlugin({ source: 'roami-host', type: 'host:response', reqId, ok, data, error })
    }

    const onMessage = (event: MessageEvent) => {
      const win = iframeRef.current?.contentWindow
      if (!win || event.source !== win) return
      if (!isPluginBridgeMessage(event.data)) return
      const msg = event.data

      switch (msg.type) {
        case 'plugin:ready':
          postToPlugin({ source: 'roami-host', type: 'host:init', context: contextRef.current })
          return

        case 'plugin:runCommand': {
          const command = msg.payload?.command?.trim()
          if (!command) {
            reply(msg.reqId, false, undefined, 'BAD_COMMAND')
            return
          }
          const rawArgs = msg.payload?.args
          const args: Record<string, string> = {}
          if (rawArgs && typeof rawArgs === 'object') {
            for (const [k, v] of Object.entries(rawArgs)) {
              if (k.trim() && v != null) args[k] = String(v)
            }
          }
          void api('POST', `/plugins/${encodeURIComponent(pluginId)}/run`, {
            command,
            args,
            cacheable: !!msg.payload?.cacheable,
          })
            .then(data => reply(msg.reqId, true, data))
            .catch((err: Error) => reply(msg.reqId, false, undefined, err?.message || 'COMMAND_FAILED'))
          return
        }

        case 'plugin:toast': {
          const text = msg.payload?.text?.trim()
          if (!text) {
            reply(msg.reqId, false, undefined, 'EMPTY_TEXT')
            return
          }
          const level = msg.payload?.level && TOAST_LEVELS.has(msg.payload.level) ? msg.payload.level : 'info'
          message[level](text)
          reply(msg.reqId, true)
          return
        }

        case 'plugin:confirm': {
          const titleText = msg.payload?.title?.trim() || callbacksRef.current.title
          Modal.confirm({
            title: titleText,
            content: msg.payload?.content,
            okText: msg.payload?.okText,
            cancelText: msg.payload?.cancelText,
            okButtonProps: msg.payload?.danger ? { danger: true } : undefined,
            onOk: () => reply(msg.reqId, true, { confirmed: true }),
            onCancel: () => reply(msg.reqId, true, { confirmed: false }),
          })
          return
        }

        case 'plugin:navigate': {
          const session = msg.payload?.session?.trim()
          if (session && callbacksRef.current.onOpenSession) {
            callbacksRef.current.onOpenSession(session)
            reply(msg.reqId, true)
            return
          }
          const safeRoute = resolveSafePluginNavTarget(msg.payload?.target || '')
          if (!safeRoute) {
            reply(msg.reqId, false, undefined, 'INVALID_TARGET')
            return
          }
          if (callbacksRef.current.onNav) callbacksRef.current.onNav(safeRoute)
          else location.hash = '#/' + safeRoute
          reply(msg.reqId, true)
          return
        }

        case 'plugin:resize': {
          if (typeof msg.payload?.fillViewport === 'boolean') {
            setFillViewport(msg.payload.fillViewport)
          }
          if (typeof msg.payload?.height === 'number' && Number.isFinite(msg.payload.height) && msg.payload.height > 0) {
            setFrameHeight(Math.round(msg.payload.height))
          }
          reply(msg.reqId, true)
          return
        }

        case 'plugin:setSubRoute': {
          const onSubRoute = callbacksRef.current.onSubRouteChange
          if (!onSubRoute) {
            reply(msg.reqId, false, undefined, 'UNSUPPORTED')
            return
          }
          const next = sanitizePluginSubRoute(msg.payload?.path ?? '')
          if (next === null) {
            reply(msg.reqId, false, undefined, 'INVALID_SUBROUTE')
            return
          }
          onSubRoute(next)
          reply(msg.reqId, true)
          return
        }
      }
    }

    window.addEventListener('message', onMessage)
    return () => {
      alive = false
      window.removeEventListener('message', onMessage)
    }
  }, [pluginId, postToPlugin])

  if (!src) {
    return <div className="tt-plugin-webview-error"><Alert type="error" showIcon message={t('plugins.loadFailed')} /></div>
  }

  return (
    <div className="tt-plugin-webview" data-fill={fillViewport ? 'true' : undefined}>
      <iframe
        ref={iframeRef}
        className="tt-plugin-webview-frame"
        title={title}
        src={src}
        sandbox="allow-scripts allow-forms"
        allow="microphone"
        referrerPolicy="no-referrer"
        style={!fillViewport && frameHeight ? { height: frameHeight } : undefined}
        onLoad={() => postToPlugin({ source: 'roami-host', type: 'host:init', context: contextRef.current })}
      />
    </div>
  )
}
