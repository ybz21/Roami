import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import {
  ArrowRight,
  CityIcon,
  CloseIcon,
  GlobeIcon,
  OpenInIcon,
  RefreshIcon,
  SearchIcon,
  SwarmIcon,
  WarnIcon,
} from '../../../icons'
import type { PublicCitySummary } from './protocol'
import { fetchPublicCities } from './visit-client'
import { useVisitingCopy } from './visiting-copy'
import './visiting.css'

export interface CityPlazaModalProps {
  open: boolean
  onClose: () => void
  onEnterCity?: (cityId: string, inviteCode?: string) => void
  relayBaseUrl?: string
  fetchCities?: (opts?: { relayBaseUrl?: string; signal?: AbortSignal }) => Promise<PublicCitySummary[]>
}

export default function CityPlazaModal({
  open,
  onClose,
  onEnterCity,
  relayBaseUrl,
  fetchCities = fetchPublicCities,
}: CityPlazaModalProps) {
  const copy = useVisitingCopy()
  const titleId = useId()
  const directCityInputId = useId()
  const directInviteInputId = useId()

  const [cities, setCities] = useState<PublicCitySummary[]>([])
  const [loading, setLoading] = useState(false)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const [directCityId, setDirectCityId] = useState('')
  const [directInvite, setDirectInvite] = useState('')

  const loadFailedMsgRef = useRef(copy.plazaLoadFailed)
  loadFailedMsgRef.current = copy.plazaLoadFailed

  const loadDirectory = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true)
      setErrorMsg(null)
      try {
        const list = await fetchCities({ relayBaseUrl, signal })
        if (!signal?.aborted) {
          setCities(list)
        }
      } catch {
        if (!signal?.aborted) {
          setErrorMsg(loadFailedMsgRef.current)
        }
      } finally {
        if (!signal?.aborted) {
          setLoading(false)
        }
      }
    },
    [fetchCities, relayBaseUrl],
  )

  useEffect(() => {
    if (!open) return
    const ctrl = new AbortController()
    void loadDirectory(ctrl.signal)
    return () => ctrl.abort()
  }, [loadDirectory, open])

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

  const filteredCities = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return cities
    return cities.filter(
      (c) =>
        c.cityName.toLowerCase().includes(q)
        || c.handle.toLowerCase().includes(q)
        || c.cityId.toLowerCase().includes(q),
    )
  }, [cities, query])

  const enterCity = useCallback(
    (cityId: string, inviteCode?: string) => {
      const cleanId = cityId.trim()
      if (!cleanId) return
      const cleanInvite = inviteCode?.trim() || undefined
      if (onEnterCity) {
        onEnterCity(cleanId, cleanInvite)
      } else if (typeof window !== 'undefined') {
        const qs = cleanInvite ? `?invite=${encodeURIComponent(cleanInvite)}` : ''
        window.location.hash = `#/town/visit/${encodeURIComponent(cleanId)}${qs}`
      }
      onClose()
    },
    [onClose, onEnterCity],
  )

  if (!open) return null

  return (
    <div
      className="town-visit-overlay"
      role="presentation"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div
        className="town-visit-modal plaza"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        data-testid="city-plaza-modal"
      >
        <div className="town-visit-modal-header">
          <div className="town-visit-modal-title">
            <GlobeIcon size={16} />
            <h2 id={titleId}>{copy.plazaHeading}</h2>
            {cities.length > 0 && (
              <span className="town-visit-pill ok">{copy.plazaOnlineCount(cities.length)}</span>
            )}
          </div>
          <div className="town-visit-modal-actions">
            <button
              type="button"
              className="town-visit-btn"
              disabled={loading}
              onClick={() => void loadDirectory()}
            >
              <RefreshIcon size={13} />
              <span>{copy.plazaRefresh}</span>
            </button>
            <button
              type="button"
              className="town-visit-btn icon-only ghost"
              onClick={onClose}
              aria-label={copy.plazaClose}
            >
              <CloseIcon size={15} />
            </button>
          </div>
        </div>

        <div className="town-visit-modal-body">
          <form
            className="town-plaza-direct"
            onSubmit={(e) => {
              e.preventDefault()
              enterCity(directCityId, directInvite)
            }}
          >
            <span className="town-visit-section-label">{copy.plazaDirectHeading}</span>
            <div className="town-plaza-direct-row">
              <input
                id={directCityInputId}
                type="text"
                className="town-visit-input"
                value={directCityId}
                placeholder={copy.plazaDirectCityIdHint}
                aria-label={copy.plazaDirectCityIdHint}
                onChange={(e) => setDirectCityId(e.target.value)}
              />
              <input
                id={directInviteInputId}
                type="text"
                className="town-visit-input"
                value={directInvite}
                placeholder={copy.plazaDirectInviteHint}
                aria-label={copy.plazaDirectInviteHint}
                onChange={(e) => setDirectInvite(e.target.value)}
              />
              <button
                type="submit"
                className="town-visit-btn primary"
                disabled={!directCityId.trim()}
              >
                <ArrowRight size={13} />
                <span>{copy.plazaDirectEnter}</span>
              </button>
            </div>
          </form>

          <div className="town-plaza-toolbar">
            <span className="town-visit-section-label">{copy.plazaListHeading}</span>
            <div className="town-plaza-search">
              <span className="town-plaza-search-icon" aria-hidden="true">
                <SearchIcon size={13} />
              </span>
              <input
                type="search"
                className="town-visit-input"
                value={query}
                placeholder={copy.plazaSearchHint}
                aria-label={copy.plazaSearchHint}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
          </div>

          {errorMsg && (
            <div className="town-visit-note error" role="alert">
              <WarnIcon size={14} />
              <span>{errorMsg}</span>
              <button
                type="button"
                className="town-visit-btn"
                onClick={() => void loadDirectory()}
              >
                {copy.plazaRetry}
              </button>
            </div>
          )}

          <div className="town-plaza-list">
            {loading ? (
              <div className="town-plaza-empty">{copy.plazaLoading}</div>
            ) : filteredCities.length === 0 ? (
              <div className="town-plaza-empty">
                <CityIcon size={20} />
                <span>{cities.length === 0 ? copy.plazaNoCities : copy.plazaNoMatch}</span>
              </div>
            ) : (
              filteredCities.map((city) => (
                <div key={city.cityId} className="town-plaza-row" data-city-id={city.cityId}>
                  <div className="town-plaza-row-main">
                    <div className="town-plaza-row-title">
                      <span
                        className={`town-visit-dot${city.online !== false ? ' online' : ''}`}
                        aria-hidden="true"
                      />
                      <span>{city.cityName}</span>
                      <span className="town-plaza-row-handle">@{city.handle}</span>
                    </div>
                    <div className="town-plaza-row-meta">
                      <span className="town-visit-pill">Lv.{city.level}</span>
                      <span className="town-visit-pill">{copy.plazaLivability(city.livability)}</span>
                      <span className="town-visit-pill accent">
                        <SwarmIcon size={11} />
                        <span>{copy.plazaVisitorsBadge(city.visitorCount, city.maxVisitors)}</span>
                      </span>
                      {typeof city.buildingCount === 'number' && (
                        <span>{copy.plazaBuildingsBadge(city.buildingCount)}</span>
                      )}
                      {typeof city.unlockedDistrictCount === 'number' && (
                        <span>{copy.plazaDistrictsBadge(city.unlockedDistrictCount)}</span>
                      )}
                    </div>
                  </div>
                  <button
                    type="button"
                    className="town-visit-btn accent"
                    onClick={() => enterCity(city.cityId)}
                  >
                    <OpenInIcon size={13} />
                    <span>{copy.plazaVisitAction}</span>
                  </button>
                </div>
              ))
            )}
          </div>
        </div>
      </div>
    </div>
  )
}
