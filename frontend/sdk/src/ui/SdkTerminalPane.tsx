import { useEffect, useRef, useState, type MutableRefObject } from 'react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import type { RoamiClient } from '../client'

const AUTO_QUERY_REPLY_RE = /^\x1b(?:\[\?[0-9;]*c|\[>[0-9;]*c|\[\d+;\d+R|\[0n|\](?:10|11);rgb:[0-9a-fA-F/]+(?:\x07|\x1b\\))$/

const DARK_THEME = {
  background: '#0b0f14',
  foreground: '#e6edf3',
  cursor: '#58a6ff',
  selectionBackground: 'rgba(88, 166, 255, 0.28)',
  black: '#161b22',
  red: '#f85149',
  green: '#3fb950',
  yellow: '#d29922',
  blue: '#58a6ff',
  magenta: '#bc8cff',
  cyan: '#39c5cf',
  white: '#e6edf3',
}

const LIGHT_THEME = {
  background: '#ffffff',
  foreground: '#1f2328',
  cursor: '#0969da',
  selectionBackground: 'rgba(9, 105, 218, 0.22)',
  black: '#24292f',
  red: '#cf222e',
  green: '#1a7f37',
  yellow: '#9a6700',
  blue: '#0969da',
  magenta: '#8250df',
  cyan: '#1b7c83',
  white: '#6e7781',
}

export interface SdkTerminalHandle {
  sendInput: (data: string) => void
  focus: () => void
}

export interface SdkTerminalPaneProps {
  client: RoamiClient
  sessionId: string
  nativeSession: boolean
  theme: 'dark' | 'light'
  locale?: string
  apiRef?: MutableRefObject<SdkTerminalHandle | null>
}

export function SdkTerminalPane({ client, sessionId, nativeSession, theme, locale, apiRef }: SdkTerminalPaneProps) {
  const hostRef = useRef<HTMLDivElement>(null)
  const termRef = useRef<Terminal | null>(null)
  const fitRef = useRef<FitAddon | null>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const [status, setStatus] = useState<'connecting' | 'connected' | 'closed' | 'error'>('connecting')
  const [errorText, setErrorText] = useState<string>('')
  const zh = locale !== 'en-US'

  // Apply theme changes live without recreating the PTY connection.
  useEffect(() => {
    if (termRef.current) {
      termRef.current.options.theme = theme === 'light' ? LIGHT_THEME : DARK_THEME
    }
  }, [theme])

  useEffect(() => {
    const container = hostRef.current
    if (!container || !sessionId) return
    if (!nativeSession) {
      setStatus('error')
      setErrorText(zh ? '当前智能体使用内置对话运行时，请切换到「渲染」模式交互。' : 'This agent runs in rendered chat mode; switch to Rendered view.')
      return
    }
    if (typeof WebSocket === 'undefined') {
      setStatus('error')
      setErrorText('WebSocket unavailable')
      return
    }

    let disposed = false
    setStatus('connecting')
    setErrorText('')

    const term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      lineHeight: 1.35,
      scrollback: 5000,
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", monospace',
      theme: theme === 'light' ? LIGHT_THEME : DARK_THEME,
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    termRef.current = term
    fitRef.current = fit

    try {
      term.open(container)
      fit.fit()
    } catch {
      // jsdom / non-canvas test environment
      setStatus('closed')
      return () => {
        term.dispose()
        termRef.current = null
        fitRef.current = null
      }
    }

    const sendJSON = (payload: Record<string, unknown>) => {
      const sock = wsRef.current
      if (sock && sock.readyState === WebSocket.OPEN) {
        sock.send(JSON.stringify(payload))
      }
    }

    if (apiRef) {
      apiRef.current = {
        sendInput: (data: string) => {
          sendJSON({ type: 'input', data })
          term.focus()
        },
        focus: () => term.focus(),
      }
    }

    const syncSize = () => {
      try {
        fit.fit()
        if (term.cols > 0 && term.rows > 0) {
          sendJSON({ type: 'resize', cols: term.cols, rows: term.rows })
        }
      } catch {
        // Ignore transient zero-size layouts during drawer animation
      }
    }

    const inputDisposable = term.onData((data) => {
      if (AUTO_QUERY_REPLY_RE.test(data)) return
      sendJSON({ type: 'input', data })
    })

    const ro = typeof ResizeObserver !== 'undefined'
      ? new ResizeObserver(() => {
          if (!disposed) syncSize()
        })
      : null
    ro?.observe(container)

    void client
      .getTerminalWsUrl(sessionId)
      .then((wsUrl) => {
        if (disposed) return
        const ws = new WebSocket(wsUrl)
        ws.binaryType = 'arraybuffer'
        wsRef.current = ws

        ws.onopen = () => {
          if (disposed) return
          setStatus('connected')
          sendJSON({ type: 'claim', id: `claim-${Date.now()}` })
          syncSize()
          term.focus()
        }

        ws.onmessage = (ev) => {
          if (disposed) return
          if (typeof ev.data === 'string') {
            try {
              const parsed = JSON.parse(ev.data) as { type?: string; data?: string; exitCode?: number; error?: string }
              if (parsed.type === 'snapshot' && typeof parsed.data === 'string') {
                term.write(parsed.data)
              } else if (parsed.type === 'exited') {
                setStatus('closed')
              } else if (parsed.type === 'error' && parsed.error) {
                setErrorText(parsed.error)
              }
            } catch {
              term.write(ev.data)
            }
          } else if (ev.data instanceof ArrayBuffer && ev.data.byteLength > 8) {
            term.write(new Uint8Array(ev.data, 8))
          }
        }

        ws.onerror = () => {
          if (!disposed) {
            setStatus('error')
            setErrorText(zh ? '原生视图连接失败，请检查远程地址或网络。' : 'Native view connection failed.')
          }
        }

        ws.onclose = () => {
          if (!disposed) {
            setStatus((prev) => (prev === 'error' ? prev : 'closed'))
          }
        }
      })
      .catch((err) => {
        if (!disposed) {
          setStatus('error')
          setErrorText(err instanceof Error ? err.message : String(err))
        }
      })

    return () => {
      disposed = true
      if (apiRef) apiRef.current = null
      ro?.disconnect()
      inputDisposable.dispose()
      wsRef.current?.close()
      wsRef.current = null
      term.dispose()
      termRef.current = null
      fitRef.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [client, nativeSession, sessionId])

  return (
    <div className="roami-sdk-terminal" aria-label={zh ? '智能体原生视图' : 'Agent native view'}>
      {status !== 'connected' && (
        <div className="roami-sdk-term-banner">
          <span className={`roami-sdk-dot ${status === 'error' ? 'danger' : 'warn'}`} />
          <span>
            {status === 'connecting'
              ? zh ? '正在连接智能体原生视图…' : 'Connecting to agent native view…'
              : status === 'error'
                ? errorText || (zh ? '原生视图连接失败' : 'Native view error')
                : zh ? '智能体会话已结束，发消息或重置可重新启动。' : 'Agent session exited; send a message or reset to restart.'}
          </span>
        </div>
      )}
      <div
        ref={hostRef}
        className="roami-sdk-xterm-host"
        onClick={() => termRef.current?.focus()}
      />
    </div>
  )
}
