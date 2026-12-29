import { useCallback, useEffect, useId, useRef, useState } from 'react'
import {
  CheckIcon,
  CloseIcon,
  CopyIcon,
  GlobeIcon,
  LinkIcon,
  LockIcon,
  PowerIcon,
  RefreshIcon,
  ShieldIcon,
  SwarmIcon,
  WarnIcon,
} from '../../../icons'
import {
  DEFAULT_VISITING_CONFIG,
  type VisitingConfig,
  type VisitingHostStatus,
  type VisitingMode,
} from './protocol'
import { fetchVisitingConfig, generateInviteCode, saveVisitingConfig } from './visit-client'
import { useVisitingCopy } from './visiting-copy'
import './visiting.css'

export interface VisitingSettingsModalProps {
  open: boolean
  onClose: () => void
  onSaved?: (config: VisitingConfig) => void
  initialConfig?: VisitingConfig
  fetchConfig?: (signal?: AbortSignal) => Promise<VisitingConfig>
  saveConfig?: (
    config: Pick<VisitingConfig, 'mode' | 'cityName' | 'handle' | 'relayUrl' | 'inviteCode' | 'maxVisitors'> & {
      version?: number
    },
    signal?: AbortSignal,
  ) => Promise<VisitingConfig>
}

const MODES: readonly VisitingMode[] = ['off', 'invite', 'public']

function ModeIcon({ mode }: { mode: VisitingMode }) {
  if (mode === 'off') return <PowerIcon size={14} />
  if (mode === 'invite') return <LockIcon size={14} />
  return <GlobeIcon size={14} />
}

function statusDotClass(status: VisitingHostStatus): string {
  if (status === 'online') return 'town-visit-dot online'
  if (status === 'connecting') return 'town-visit-dot connecting'
  if (status === 'error') return 'town-visit-dot error'
  return 'town-visit-dot'
}

function buildShareableVisitUrl(cityId: string, inviteCode?: string, relayUrl?: string): string {
  const origin = typeof window !== 'undefined' && window.location ? window.location.origin + window.location.pathname : ''
  const base = `${origin}#/town/visit/${encodeURIComponent(cityId)}`
  const params = new URLSearchParams()
  if (inviteCode && inviteCode.trim()) {
    params.set('invite', inviteCode.trim())
  }
  if (relayUrl && relayUrl.trim()) {
    try {
      const u = new URL(relayUrl.trim())
      const currentHost = typeof window !== 'undefined' ? window.location.host : ''
      if (u.host && u.host !== currentHost) {
        params.set('relay', u.origin)
      }
    } catch {
      // Ignore unparseable custom relay URL.
    }
  }
  const qs = params.toString()
  return qs ? `${base}?${qs}` : base
}

async function copyText(text: string): Promise<boolean> {
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Fall through to execCommand fallback.
  }
  if (typeof document === 'undefined') return false
  try {
    const area = document.createElement('textarea')
    area.value = text
    area.setAttribute('readonly', 'true')
    area.style.position = 'fixed'
    area.style.opacity = '0'
    document.body.appendChild(area)
    area.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(area)
    return ok
  } catch {
    return false
  }
}

export default function VisitingSettingsModal({
  open,
  onClose,
  onSaved,
  initialConfig,
  fetchConfig = fetchVisitingConfig,
  saveConfig = saveVisitingConfig,
}: VisitingSettingsModalProps) {
  const copy = useVisitingCopy()
  const titleId = useId()
  const cityNameId = useId()
  const handleId = useId()
  const relayUrlId = useId()
  const maxVisitorsId = useId()
  const inviteCodeId = useId()

  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)
  const [savedBanner, setSavedBanner] = useState(false)
  const [copiedTarget, setCopiedTarget] = useState<'code' | 'link' | null>(null)

  const [config, setConfig] = useState<VisitingConfig>(initialConfig ?? DEFAULT_VISITING_CONFIG)
  const loadFailedMsgRef = useRef(copy.settingsLoadFailed)
  loadFailedMsgRef.current = copy.settingsLoadFailed

  useEffect(() => {
    if (!open) return
    setErrorMsg(null)
    setSavedBanner(false)
    setCopiedTarget(null)
    if (initialConfig) {
      setConfig(initialConfig)
      return
    }
    const ctrl = new AbortController()
    let active = true
    setLoading(true)
    void fetchConfig(ctrl.signal)
      .then((loaded) => {
        if (!active) return
        setConfig(loaded)
      })
      .catch(() => {
        if (!active || ctrl.signal.aborted) return
        setErrorMsg(loadFailedMsgRef.current)
      })
      .finally(() => {
        if (active) setLoading(false)
      })
    return () => {
      active = false
      ctrl.abort()
    }
  }, [fetchConfig, initialConfig, open])

  useEffect(() => {
    if (!open) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        onClose()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [onClose, open])

  const handleSelectMode = useCallback((mode: VisitingMode) => {
    setSavedBanner(false)
    setErrorMsg(null)
    setConfig((prev) => ({
      ...prev,
      mode,
      inviteCode: mode === 'invite' && !prev.inviteCode.trim() ? generateInviteCode() : prev.inviteCode,
    }))
  }, [])

  const handleGenerateInvite = useCallback(() => {
    setSavedBanner(false)
    setConfig((prev) => ({ ...prev, inviteCode: generateInviteCode() }))
  }, [])

  const handleCopy = useCallback(
    async (target: 'code' | 'link') => {
      const value =
        target === 'code'
          ? config.inviteCode.trim()
          : config.cityId
            ? buildShareableVisitUrl(
                config.cityId,
                config.mode === 'invite' ? config.inviteCode : undefined,
                config.relayUrl,
              )
            : ''
      if (!value) return
      const ok = await copyText(value)
      if (ok) {
        setCopiedTarget(target)
        window.setTimeout(() => setCopiedTarget((cur) => (cur === target ? null : cur)), 1800)
      } else {
        setErrorMsg(copy.copyFailed)
      }
    },
    [config.cityId, config.inviteCode, config.mode, config.relayUrl, copy.copyFailed],
  )

  const submitConfig = useCallback(
    async (nextDraft: VisitingConfig) => {
      setSaving(true)
      setErrorMsg(null)
      setSavedBanner(false)
      try {
        const saved = await saveConfig({
          version: nextDraft.version,
          mode: nextDraft.mode,
          cityName: nextDraft.cityName,
          handle: nextDraft.handle,
          relayUrl: nextDraft.relayUrl,
          inviteCode: nextDraft.inviteCode,
          maxVisitors: Math.max(1, Math.min(100, Math.round(nextDraft.maxVisitors || 20))),
        })
        setConfig(saved)
        setSavedBanner(true)
        onSaved?.(saved)
      } catch {
        setErrorMsg(copy.settingsSaveFailed)
      } finally {
        setSaving(false)
      }
    },
    [copy.settingsSaveFailed, onSaved, saveConfig],
  )

  const handleSave = useCallback(() => {
    void submitConfig(config)
  }, [config, submitConfig])

  const handleQuickDisconnect = useCallback(() => {
    const offDraft: VisitingConfig = { ...config, mode: 'off' }
    setConfig(offDraft)
    void submitConfig(offDraft)
  }, [config, submitConfig])

  if (!open) return null

  const hostStatus: VisitingHostStatus = config.status ?? (config.online ? 'online' : 'offline')
  const isOnline = hostStatus === 'online' || Boolean(config.online)
  const visitorCount = config.visitorCount ?? 0

  return (
    <div
      className="town-visit-overlay"
      role="presentation"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div
        className="town-visit-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        data-testid="visiting-settings-modal"
      >
        <div className="town-visit-modal-header">
          <div className="town-visit-modal-title">
            <GlobeIcon size={16} />
            <h2 id={titleId}>{copy.settingsHeading}</h2>
          </div>
          <div className="town-visit-modal-actions">
            <button
              type="button"
              className="town-visit-btn icon-only ghost"
              onClick={onClose}
              aria-label={copy.settingsClose}
            >
              <CloseIcon size={15} />
            </button>
          </div>
        </div>

        <div className="town-visit-modal-body">
          <div className="town-visit-status-bar" data-testid="visiting-host-status">
            <div className="town-visit-status-left">
              <span className={statusDotClass(hostStatus)} aria-hidden="true" />
              <strong>{copy.hostStatusLabels[hostStatus]}</strong>
              {config.cityId && (
                <span className="town-visit-pill">
                  {copy.cityIdLabel}: {config.cityId}
                </span>
              )}
            </div>
            <div className="town-visit-modal-actions">
              <span className="town-visit-pill accent">
                <SwarmIcon size={12} />
                <span>{copy.onlineVisitors(visitorCount, config.maxVisitors)}</span>
              </span>
              {config.cityId && config.mode !== 'off' && (
                <button
                  type="button"
                  className="town-visit-btn"
                  onClick={() => void handleCopy('link')}
                >
                  {copiedTarget === 'link' ? <CheckIcon size={13} /> : <LinkIcon size={13} />}
                  <span>{copiedTarget === 'link' ? copy.copied : copy.copyVisitLink}</span>
                </button>
              )}
            </div>
          </div>

          {loading ? (
            <div className="town-visit-note">{copy.settingsLoading}</div>
          ) : (
            <>
              <div className="town-visit-section" role="radiogroup" aria-label={copy.modeSectionLabel}>
                <span className="town-visit-section-label">{copy.modeSectionLabel}</span>
                <div className="town-visit-mode-grid">
                  {MODES.map((mode) => {
                    const active = config.mode === mode
                    return (
                      <button
                        key={mode}
                        type="button"
                        role="radio"
                        aria-checked={active}
                        data-mode={mode}
                        className={`town-visit-mode-card${active ? ' active' : ''}`}
                        onClick={() => handleSelectMode(mode)}
                      >
                        <span className="town-visit-mode-head">
                          <ModeIcon mode={mode} />
                          <span>{copy.modeLabels[mode]}</span>
                        </span>
                        <span className="town-visit-mode-desc">{copy.modeDescs[mode]}</span>
                      </button>
                    )
                  })}
                </div>
              </div>

              <div className="town-visit-form-grid">
                <div className="town-visit-field">
                  <label htmlFor={cityNameId}>{copy.cityNameLabel}</label>
                  <input
                    id={cityNameId}
                    type="text"
                    className="town-visit-input"
                    maxLength={32}
                    value={config.cityName}
                    placeholder={copy.cityNameInputHint}
                    onChange={(e) => setConfig((prev) => ({ ...prev, cityName: e.target.value }))}
                  />
                </div>

                <div className="town-visit-field">
                  <label htmlFor={handleId}>{copy.handleLabel}</label>
                  <input
                    id={handleId}
                    type="text"
                    className="town-visit-input"
                    maxLength={24}
                    value={config.handle}
                    placeholder={copy.handleInputHint}
                    onChange={(e) => setConfig((prev) => ({ ...prev, handle: e.target.value }))}
                  />
                </div>

                <div className="town-visit-field">
                  <label htmlFor={relayUrlId}>{copy.relayUrlLabel}</label>
                  <input
                    id={relayUrlId}
                    type="text"
                    className="town-visit-input"
                    value={config.relayUrl}
                    placeholder={copy.relayUrlInputHint}
                    onChange={(e) => setConfig((prev) => ({ ...prev, relayUrl: e.target.value }))}
                  />
                </div>

                <div className="town-visit-field">
                  <label htmlFor={maxVisitorsId}>{copy.maxVisitorsLabel}</label>
                  <input
                    id={maxVisitorsId}
                    type="number"
                    min={1}
                    max={200}
                    className="town-visit-input"
                    value={config.maxVisitors}
                    onChange={(e) =>
                      setConfig((prev) => ({
                        ...prev,
                        maxVisitors: Math.max(1, Math.min(200, Number(e.target.value) || 1)),
                      }))
                    }
                  />
                </div>

                {config.mode !== 'off' && (
                  <div className="town-visit-field full">
                    <label htmlFor={inviteCodeId}>{copy.inviteCodeLabel}</label>
                    <div className="town-visit-input-row">
                      <input
                        id={inviteCodeId}
                        type="text"
                        className="town-visit-input"
                        maxLength={32}
                        value={config.inviteCode}
                        placeholder={copy.inviteCodeInputHint}
                        onChange={(e) => setConfig((prev) => ({ ...prev, inviteCode: e.target.value }))}
                      />
                      <button
                        type="button"
                        className="town-visit-btn"
                        onClick={handleGenerateInvite}
                      >
                        <RefreshIcon size={13} />
                        <span>{copy.generateInvite}</span>
                      </button>
                      <button
                        type="button"
                        className="town-visit-btn"
                        disabled={!config.inviteCode.trim()}
                        onClick={() => void handleCopy('code')}
                      >
                        {copiedTarget === 'code' ? <CheckIcon size={13} /> : <CopyIcon size={13} />}
                        <span>{copiedTarget === 'code' ? copy.copied : copy.copyInvite}</span>
                      </button>
                    </div>
                  </div>
                )}
              </div>

              <div className="town-visit-note">
                <ShieldIcon size={14} />
                <span>{copy.settingsPrivacyNote}</span>
              </div>

              {config.lastError && !errorMsg && (
                <div className="town-visit-note error" role="alert">
                  <WarnIcon size={14} />
                  <span>{config.lastError}</span>
                </div>
              )}

              {errorMsg && (
                <div className="town-visit-note error" role="alert">
                  <WarnIcon size={14} />
                  <span>{errorMsg}</span>
                </div>
              )}

              {savedBanner && (
                <div className="town-visit-note ok" role="status">
                  <CheckIcon size={14} />
                  <span>{copy.settingsSaved}</span>
                </div>
              )}
            </>
          )}
        </div>

        <div className="town-visit-modal-footer">
          {isOnline && (
            <button
              type="button"
              className="town-visit-btn danger"
              disabled={saving || loading}
              onClick={handleQuickDisconnect}
            >
              <PowerIcon size={13} />
              <span>{copy.settingsDisconnect}</span>
            </button>
          )}
          <div className="town-visit-modal-footer-right">
            <button type="button" className="town-visit-btn" onClick={onClose}>
              {copy.settingsCancel}
            </button>
            <button
              type="button"
              className="town-visit-btn primary"
              disabled={saving || loading}
              onClick={handleSave}
            >
              <CheckIcon size={13} />
              <span>{saving ? copy.settingsSaving : copy.settingsSave}</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  )
}
