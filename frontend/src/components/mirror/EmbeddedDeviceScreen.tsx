import { useEffect, useRef, useState } from 'react'
import {
  formatRelativeActiveAge,
  isConflictActive,
  isDeviceLive,
  type DeviceActivityRecord,
} from '../../device-activity'
import { useI18n } from '../../i18n'
import { BrowserIcon, PhoneIcon } from '../../icons'
import { connect, type DuplexTransport } from '../../p2p/transport'
import { nodeWs } from '../cluster/node-url'
import { connectBrowserStream } from './browser-stream'
import './embedded-device-screen.css'

export function EmbeddedBrowserScreen({
  active,
  sessionId,
  records,
  activeTabId,
  now,
}: {
  active: boolean
  sessionId?: string
  records: DeviceActivityRecord[]
  activeTabId?: string
  now: number
}) {
  const { t } = useI18n()
  const imgRef = useRef<HTMLImageElement>(null)
  const tpRef = useRef<DuplexTransport | null>(null)
  const [follow, setFollow] = useState(true)
  const [pinnedTab, setPinnedTab] = useState('')
  const [control, setControl] = useState(false)
  const [connected, setConnected] = useState(false)
  const sizeRef = useRef({ w: 1280, h: 800 })

  const currentTabId = follow
    ? (activeTabId || records[0]?.resourceId || '')
    : (records.some((r) => r.resourceId === pinnedTab) ? pinnedTab : (activeTabId || records[0]?.resourceId || ''))

  const currentRec = records.find((r) => r.resourceId === currentTabId) || records[0]
  const activeRec = records.find((r) => r.resourceId === activeTabId)
  const diverged = !follow && !!activeRec && !!currentRec && activeRec.resourceId !== currentRec.resourceId

  // Never carry takeover control across session or tab switches.
  useEffect(() => {
    setControl(false)
  }, [sessionId, currentTabId])

  useEffect(() => {
    if (!active || !currentTabId || !imgRef.current) {
      setConnected(false)
      return
    }
    const params = new URLSearchParams({ target: currentTabId, control: control ? '1' : '0', auto: '1' })
    const frpUrl = nodeWs(`/browser/stream?${params}`)
    const stream = connectBrowserStream(
      imgRef.current,
      () => connect('screencast', { frpUrl, initParams: Object.fromEntries(params) }),
      ({ w, h }) => { sizeRef.current = { w, h } },
    )
    tpRef.current = stream
    stream.onopen = () => setConnected(true)
    stream.onclose = () => setConnected(false)
    return () => {
      tpRef.current = null
      stream.close()
      setConnected(false)
    }
  }, [active, currentTabId, control])

  const sendMouse = (sub: 'down' | 'up' | 'move', e: React.MouseEvent<HTMLImageElement>) => {
    if (!control || !tpRef.current || !imgRef.current) return
    const r = imgRef.current.getBoundingClientRect()
    if (!r.width || !r.height) return
    const x = Math.round(((e.clientX - r.left) / r.width) * sizeRef.current.w)
    const y = Math.round(((e.clientY - r.top) / r.height) * sizeRef.current.h)
    const button = e.button === 2 ? 'right' : e.button === 1 ? 'middle' : 'left'
    const modifiers = (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0)
    tpRef.current.send(JSON.stringify({ type: 'mouse', sub, x, y, button, buttons: e.buttons, modifiers }))
  }

  if (!currentRec) {
    return (
      <div className="tt-devscreen-empty">
        <BrowserIcon size={24} />
        <span>{t('deviceScreen.emptyBrowser')}</span>
      </div>
    )
  }

  const live = isDeviceLive(currentRec.lastActiveAt, currentRec.inFlight, now)

  return (
    <div className="tt-devscreen">
      <div className="tt-devscreen-bar">
        <div className="tt-devscreen-id">
          <span className={`tt-dev-chip${live ? ' live' : ''}`}>
            <span className={`tt-dev-dot${live ? ' live' : ''}`} />
            <span>{live ? t('deviceScreen.active') : t('deviceScreen.idle')} · {formatRelativeActiveAge(currentRec.lastActiveAt, t, now)}</span>
          </span>
          {!connected && active && <span>{t('deviceScreen.connecting')}</span>}
        </div>
        <div className="tt-devscreen-actions">
          <button
            type="button"
            className={`tt-act${follow ? ' ok' : ''}`}
            onClick={() => {
              const next = !follow
              setFollow(next)
              if (!next) setPinnedTab(currentTabId)
            }}
          >
            {follow ? t('deviceScreen.following') : t('deviceScreen.pinnedTab')}
          </button>
          <button
            type="button"
            className={`tt-act${control ? ' ok' : ''}`}
            onClick={() => setControl((v) => !v)}
          >
            {control ? t('deviceScreen.releaseControl') : t('deviceScreen.takeover')}
          </button>
        </div>
      </div>

      {records.length > 1 && (
        <div className="tt-devscreen-tabs" role="tablist">
          {records.map((rec) => {
            const on = rec.resourceId === currentTabId
            const tabLive = isDeviceLive(rec.lastActiveAt, rec.inFlight, now)
            return (
              <button
                key={rec.resourceId}
                type="button"
                role="tab"
                aria-selected={on}
                className={`tt-devscreen-tab${on ? ' active' : ''}`}
                title={rec.url || rec.resourceName || rec.resourceId}
                onClick={() => {
                  setPinnedTab(rec.resourceId)
                  setFollow(rec.resourceId === activeTabId)
                }}
              >
                <span className={`tt-dev-dot${tabLive ? ' live' : ''}`} />
                <span className="tt-devscreen-tab-text">{rec.resourceName || rec.url || rec.resourceId}</span>
              </button>
            )
          })}
        </div>
      )}

      {diverged && activeRec && (
        <div className="tt-devscreen-banner">
          <span>{t('deviceScreen.operatingOtherTab', { tab: activeRec.resourceName || activeRec.resourceId })}</span>
          <button type="button" className="tt-act" onClick={() => setFollow(true)}>
            {t('deviceScreen.jumpToActiveTab')}
          </button>
        </div>
      )}

      <div className="tt-devscreen-stage">
        <img
          ref={imgRef}
          alt={currentRec.resourceName || t('deviceScreen.browserTitle')}
          className={`tt-devscreen-img${control ? ' takeover' : ''}`}
          draggable={false}
          onMouseDown={(e) => sendMouse('down', e)}
          onMouseUp={(e) => sendMouse('up', e)}
          onMouseMove={(e) => { if (control) sendMouse('move', e) }}
        />
      </div>

      {currentRec.history && currentRec.history.length > 0 && (
        <div className="tt-devscreen-footer">
          {currentRec.history.slice(0, 3).map((item, idx) => (
            <div className="tt-devscreen-log" key={`${item.at}-${idx}`}>
              <span className="tt-devscreen-log-cmd">{item.action}</span>
              <span className="tt-devscreen-log-time">{formatRelativeActiveAge(item.at, t, now)}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

export function EmbeddedPhoneScreen({
  active,
  sessionId,
  records,
  activeSerial,
  now,
}: {
  active: boolean
  sessionId?: string
  records: DeviceActivityRecord[]
  activeSerial?: string
  now: number
}) {
  const { t } = useI18n()
  const imgRef = useRef<HTMLImageElement>(null)
  const tpRef = useRef<DuplexTransport | null>(null)
  const [selectedSerial, setSelectedSerial] = useState('')
  const [control, setControl] = useState(false)
  const [connected, setConnected] = useState(false)
  const sizeRef = useRef({ w: 1080, h: 2400 })

  const serial = records.some((r) => r.resourceId === selectedSerial)
    ? selectedSerial
    : (activeSerial || records[0]?.resourceId || '')
  const currentRec = records.find((r) => r.resourceId === serial) || records[0]

  // Never carry takeover control across session or device switches.
  useEffect(() => {
    setControl(false)
  }, [sessionId, serial])

  useEffect(() => {
    if (!active || !serial || !imgRef.current) {
      setConnected(false)
      return
    }
    const params = new URLSearchParams({ serial, control: control ? '1' : '0', auto: '1' })
    const frpUrl = nodeWs(`/phone/stream?${params}`)
    const stream = connectBrowserStream(
      imgRef.current,
      () => connect('phone', { frpUrl, initParams: Object.fromEntries(params) }),
      ({ w, h }) => { sizeRef.current = { w, h } },
    )
    tpRef.current = stream
    stream.onopen = () => setConnected(true)
    stream.onclose = () => setConnected(false)
    return () => {
      tpRef.current = null
      stream.close()
      setConnected(false)
    }
  }, [active, serial, control])

  const onTap = (e: React.MouseEvent<HTMLImageElement>) => {
    if (!control || !tpRef.current || !imgRef.current) return
    const r = imgRef.current.getBoundingClientRect()
    if (!r.width || !r.height) return
    const x = Math.round(((e.clientX - r.left) / r.width) * sizeRef.current.w)
    const y = Math.round(((e.clientY - r.top) / r.height) * sizeRef.current.h)
    tpRef.current.send(JSON.stringify({ type: 'tap', x, y }))
  }

  if (!currentRec) {
    return (
      <div className="tt-devscreen-empty">
        <PhoneIcon size={24} />
        <span>{t('deviceScreen.emptyPhone')}</span>
      </div>
    )
  }

  const live = isDeviceLive(currentRec.lastActiveAt, currentRec.inFlight, now)
  const conflictActive = isConflictActive(currentRec.conflictWith, now)
  const label = currentRec.alias || currentRec.resourceName || currentRec.resourceId

  return (
    <div className="tt-devscreen">
      <div className="tt-devscreen-bar">
        <div className="tt-devscreen-id">
          <span className={`tt-dev-chip${conflictActive ? ' warn' : (live ? ' live' : '')}`} title={currentRec.resourceId}>
            <span className={`tt-dev-dot${conflictActive ? ' warn' : (live ? ' live' : '')}`} />
            <span>{label} · {formatRelativeActiveAge(currentRec.lastActiveAt, t, now)}</span>
          </span>
          {!connected && active && <span>{t('deviceScreen.connecting')}</span>}
        </div>
        <div className="tt-devscreen-actions">
          <button
            type="button"
            className={`tt-act${control ? ' ok' : ''}`}
            onClick={() => setControl((v) => !v)}
          >
            {control ? t('deviceScreen.releaseControl') : t('deviceScreen.takeover')}
          </button>
        </div>
      </div>

      {records.length > 1 && (
        <div className="tt-devscreen-tabs" role="tablist">
          {records.map((rec) => {
            const on = rec.resourceId === serial
            const devLive = isDeviceLive(rec.lastActiveAt, rec.inFlight, now)
            return (
              <button
                key={rec.resourceId}
                type="button"
                role="tab"
                aria-selected={on}
                className={`tt-devscreen-tab${on ? ' active' : ''}`}
                title={rec.resourceId}
                onClick={() => setSelectedSerial(rec.resourceId)}
              >
                <span className={`tt-dev-dot${devLive ? ' live' : ''}`} />
                <span className="tt-devscreen-tab-text">{rec.alias || rec.resourceName || rec.resourceId}</span>
              </button>
            )
          })}
        </div>
      )}

      {conflictActive && currentRec.conflictWith && (
        <div className="tt-devscreen-banner warn">
          <span>
            {t('deviceScreen.phoneConflict', {
              device: label,
              session: currentRec.conflictWith.sessionId,
              age: formatRelativeActiveAge(currentRec.conflictWith.activeAt, t, now),
            })}
          </span>
        </div>
      )}

      <div className="tt-devscreen-stage">
        <img
          ref={imgRef}
          alt={label}
          className={`tt-devscreen-img${control ? ' takeover' : ''}`}
          draggable={false}
          onClick={onTap}
        />
      </div>

      {currentRec.history && currentRec.history.length > 0 && (
        <div className="tt-devscreen-footer">
          {currentRec.history.slice(0, 3).map((item, idx) => (
            <div className="tt-devscreen-log" key={`${item.at}-${idx}`}>
              <span className="tt-devscreen-log-cmd">{item.action}</span>
              <span className="tt-devscreen-log-time">{formatRelativeActiveAge(item.at, t, now)}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
