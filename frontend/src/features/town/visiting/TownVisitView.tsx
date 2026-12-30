import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../../i18n'
import {
  ChevronLeft,
  CityIcon,
  CloseIcon,
  FlagIcon,
  GlobeIcon,
  ImageIcon,
  RefreshIcon,
  ShieldIcon,
  SparkIcon,
  StarIcon,
  SunIcon,
  SwarmIcon,
  TargetIcon,
  WarnIcon,
} from '../../../icons'
import { useLayout } from '../../../layout'
import { useThemeMode } from '../../../theme'
import { buildPreviewTerrainChunk, FALLBACK_CATALOG, formatModelName, indexCatalog } from '../catalog'
import { ChunkStreamer, parseDistrictId } from '../chunk-streamer'
import { exportTownPostcard } from '../extras/postcard-export'
import TownMinimap, { type TownMinimapHandle } from '../TownMinimap'
import { TownSceneController, type TownSceneCallbacks } from '../town-scene'
import {
  STARTER_CHUNK_X,
  STARTER_CHUNK_Z,
  type CatalogItem,
  type TerrainChunk,
} from '../types'
import '../town.css'
import {
  toReadonlyTownState,
  type CityDeltaEvent,
  type PublicCitySnapshot,
  type VisitConnectionState,
  type VisitReactKind,
} from './protocol'
import { TownVisitClient, type WebSocketFactory } from './visit-client'
import { useVisitingCopy } from './visiting-copy'
import './visiting.css'

export interface TownVisitViewProps {
  cityId: string
  inviteCode?: string
  relayBaseUrl?: string
  catalogItems?: CatalogItem[]
  onExit?: () => void
  /** Optional WebSocket factory for deterministic testing. */
  wsFactory?: WebSocketFactory
  /** Optional scene controller factory for deterministic testing. */
  sceneFactory?: (
    container: HTMLElement,
    callbacks: TownSceneCallbacks,
    theme: 'dark' | 'light',
  ) => TownSceneController
}

interface LiveDeltaNotice {
  id: string
  summary: string
  x?: number
  z?: number
  districtId?: string
}

interface ReactionBurstItem {
  id: string
  label: string
}

const REACT_KINDS: readonly VisitReactKind[] = ['applause', 'sparkle', 'heart', 'firework']

function ReactIcon({ kind }: { kind: VisitReactKind }) {
  switch (kind) {
    case 'applause':
      return <FlagIcon size={13} />
    case 'sparkle':
      return <SparkIcon size={13} />
    case 'heart':
      return <StarIcon size={13} filled />
    case 'firework':
      return <SunIcon size={13} />
  }
}

function connDotClass(state: VisitConnectionState): string {
  if (state === 'connected') return 'town-visit-dot online'
  if (state === 'connecting' || state === 'reconnecting') return 'town-visit-dot connecting'
  if (state === 'error') return 'town-visit-dot error'
  return 'town-visit-dot'
}

export default function TownVisitView({
  cityId,
  inviteCode,
  relayBaseUrl,
  catalogItems = FALLBACK_CATALOG.items,
  onExit,
  wsFactory,
  sceneFactory,
}: TownVisitViewProps) {
  const { locale } = useI18n()
  const { mode: themeMode } = useThemeMode()
  const { phone, reducedMotion } = useLayout()
  const copy = useVisitingCopy()

  const [connState, setConnState] = useState<VisitConnectionState>('connecting')
  const [errorCode, setErrorCode] = useState<string | null>(null)
  const [reconnectAttempt, setReconnectAttempt] = useState(0)
  const [snapshot, setSnapshot] = useState<PublicCitySnapshot | null>(null)
  const [visitorCount, setVisitorCount] = useState<number>(1)
  const [focusChunk, setFocusChunk] = useState<{ cx: number; cz: number }>({
    cx: STARTER_CHUNK_X,
    cz: STARTER_CHUNK_Z,
  })
  const [zoomTier, setZoomTier] = useState<'street' | 'district'>('street')
  const [activeChunks, setActiveChunks] = useState<TerrainChunk[]>([])
  const [cachedChunks, setCachedChunks] = useState<TerrainChunk[]>([])
  const [mapOpen, setMapOpen] = useState(false)
  const [selectedBuildingId, setSelectedBuildingId] = useState<string | null>(null)
  const [deltaNotices, setDeltaNotices] = useState<LiveDeltaNotice[]>([])
  const [reactBursts, setReactBursts] = useState<ReactionBurstItem[]>([])
  const [reactCooling, setReactCooling] = useState(false)
  const [statusFeedback, setStatusFeedback] = useState<string | null>(null)
  const [webglError, setWebglError] = useState<string | null>(null)
  const [contextLost, setContextLost] = useState(false)

  const stageRef = useRef<HTMLDivElement | null>(null)
  const sceneRef = useRef<TownSceneController | null>(null)
  const streamerRef = useRef<ChunkStreamer | null>(null)
  const clientRef = useRef<TownVisitClient | null>(null)
  const minimapRef = useRef<TownMinimapHandle | null>(null)
  const timersRef = useRef<Set<ReturnType<typeof setTimeout>>>(new Set())

  const catalogMap = useMemo(() => indexCatalog(catalogItems), [catalogItems])
  const readonlyState = useMemo(() => (snapshot ? toReadonlyTownState(snapshot) : null), [snapshot])

  const selectedBuilding = useMemo(() => {
    if (!snapshot || !selectedBuildingId) return null
    return snapshot.placements.find((p) => p.id === selectedBuildingId) ?? null
  }, [selectedBuildingId, snapshot])

  const copyRef = useRef(copy)
  copyRef.current = copy
  const localeRef = useRef(locale)
  localeRef.current = locale
  const catalogMapRef = useRef(catalogMap)
  catalogMapRef.current = catalogMap

  const scheduleTimeout = useCallback((fn: () => void, ms: number) => {
    const id = setTimeout(() => {
      timersRef.current.delete(id)
      fn()
    }, ms)
    timersRef.current.add(id)
    return id
  }, [])

  const clearAllTimers = useCallback(() => {
    for (const id of timersRef.current) {
      clearTimeout(id)
    }
    timersRef.current.clear()
  }, [])

  const pushReactionBurst = useCallback(
    (label: string) => {
      const id = `rb-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`
      setReactBursts((prev) => [...prev.slice(-3), { id, label }])
      scheduleTimeout(() => {
        setReactBursts((prev) => prev.filter((item) => item.id !== id))
      }, 2600)
    },
    [scheduleTimeout],
  )

  const pushDeltaNotice = useCallback(
    (delta: CityDeltaEvent) => {
      const item = delta.modelId ? catalogMapRef.current.get(delta.modelId) : undefined
      const displayName = item
        ? formatModelName(item, localeRef.current)
        : delta.districtId || undefined
      const summary = copyRef.current.visitDeltaOpSummary(delta.op, displayName)
      const id = `dn-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`
      setDeltaNotices((prev) => [
        ...prev.slice(-2),
        {
          id,
          summary,
          x: delta.x ?? delta.placement?.x,
          z: delta.z ?? delta.placement?.z,
          districtId: delta.districtId,
        },
      ])
      scheduleTimeout(() => {
        setDeltaNotices((prev) => prev.filter((n) => n.id !== id))
      }, 6500)
    },
    [scheduleTimeout],
  )

  const syncChunksFromStreamer = useCallback(() => {
    const streamer = streamerRef.current
    if (!streamer) return
    setActiveChunks(streamer.getActiveChunks())
    setCachedChunks(streamer.getAllCachedChunks())
  }, [])

  // WebSocket visitor client lifecycle: connects on mount and cleans up completely on unmount.
  useEffect(() => {
    if (phone) return
    setSnapshot(null)
    setErrorCode(null)
    setDeltaNotices([])
    setSelectedBuildingId(null)

    const client = new TownVisitClient({
      cityId,
      invite: inviteCode,
      relayBaseUrl,
      wsFactory,
      callbacks: {
        onStateChange: (nextState, detail) => {
          setConnState(nextState)
          if (detail?.attempt !== undefined) setReconnectAttempt(detail.attempt)
          if (nextState === 'connected') setErrorCode(null)
          if (nextState === 'error' && detail?.code) setErrorCode(detail.code)
        },
        onSnapshot: (snap) => {
          setSnapshot(snap)
          if (typeof snap.visitorCount === 'number') {
            setVisitorCount(snap.visitorCount)
          }
        },
        onDelta: (delta, nextSnap) => {
          setSnapshot(nextSnap)
          if (typeof nextSnap.visitorCount === 'number') {
            setVisitorCount(nextSnap.visitorCount)
          }
          pushDeltaNotice(delta)
        },
        onPresence: (ev) => {
          setVisitorCount(ev.visitorCount)
        },
        onReact: (ev) => {
          const label = copyRef.current.visitReactLabels[ev.kind]
          pushReactionBurst(copyRef.current.visitReactBurst(label))
        },
        onHostOffline: () => {
          setErrorCode('CITY_OFFLINE')
        },
        onError: (code) => {
          setErrorCode(code)
        },
      },
    })

    clientRef.current = client
    client.connect()

    return () => {
      client.close()
      if (clientRef.current === client) {
        clientRef.current = null
      }
      clearAllTimers()
    }
  }, [cityId, clearAllTimers, inviteCode, phone, pushDeltaNotice, pushReactionBurst, relayBaseUrl, wsFactory])

  // Deterministic terrain ChunkStreamer seeded by the visited city's snapshot seed.
  const snapshotSeed = snapshot?.seed
  useEffect(() => {
    if (phone || snapshotSeed === undefined) return
    const seed = snapshotSeed
    const streamer = new ChunkStreamer({
      previewMode: false,
      fetcher: async (cx, cz) => buildPreviewTerrainChunk(cx, cz, seed),
      initialChunks: [buildPreviewTerrainChunk(STARTER_CHUNK_X, STARTER_CHUNK_Z, seed)],
      onChunkLoaded: () => {
        syncChunksFromStreamer()
      },
    })
    streamerRef.current = streamer
    streamer.updateFocus(STARTER_CHUNK_X, STARTER_CHUNK_Z)
    syncChunksFromStreamer()

    return () => {
      streamer.dispose()
      if (streamerRef.current === streamer) {
        streamerRef.current = null
      }
    }
  }, [phone, snapshotSeed, syncChunksFromStreamer])

  // Mount Three.js scene controller once we have the stage and initial snapshot; dispose fully on unmount.
  const hasSnapshot = snapshot !== null
  useEffect(() => {
    if (phone || !hasSnapshot) return
    const el = stageRef.current
    if (!el) return

    const callbacks: TownSceneCallbacks = {
      onSelectBuilding: (id) => {
        setSelectedBuildingId(id)
      },
      onClickTile: () => {
        setSelectedBuildingId(null)
      },
      onHoverTile: () => {
        // Read-only visiting mode shows no placement ghost.
      },
      onContextLost: () => setContextLost(true),
      onContextRestored: () => setContextLost(false),
      onCameraChange: (vp) => {
        setZoomTier(vp.zoomTier)
        setFocusChunk((prev) =>
          prev.cx === vp.focusCx && prev.cz === vp.focusCz ? prev : { cx: vp.focusCx, cz: vp.focusCz },
        )
        const streamer = streamerRef.current
        if (streamer) {
          const res = streamer.updateFocus(vp.focusCx, vp.focusCz)
          if (res.added.length > 0 || res.removed.length > 0) {
            syncChunksFromStreamer()
          }
        }
      },
      onFrame: () => {
        const vp = sceneRef.current?.getViewportBounds?.()
        if (vp) minimapRef.current?.drawViewport(vp)
      },
    }

    let controller: TownSceneController
    try {
      controller = sceneFactory
        ? sceneFactory(el, callbacks, themeMode)
        : new TownSceneController(el, callbacks, themeMode)
    } catch {
      setWebglError(copyRef.current.visitWebglError)
      return
    }
    setWebglError(null)
    controller.setPickBuildings(true)
    controller.setGhostPreview(null)
    sceneRef.current = controller

    return () => {
      controller.dispose()
      if (sceneRef.current === controller) {
        sceneRef.current = null
      }
    }
  }, [hasSnapshot, phone, sceneFactory, syncChunksFromStreamer]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    sceneRef.current?.setThemeMode(themeMode)
  }, [themeMode])

  useEffect(() => {
    sceneRef.current?.setReducedMotion?.(reducedMotion)
  }, [reducedMotion, hasSnapshot])

  useEffect(() => {
    sceneRef.current?.setCatalog(catalogItems)
  }, [catalogItems, hasSnapshot])

  const unlockedKey = (snapshot?.unlockedDistricts ?? []).join(',')
  useEffect(() => {
    if (!sceneRef.current || !activeChunks.length) return
    const unlocked = unlockedKey ? unlockedKey.split(',') : ['chunk_3_3']
    if (typeof sceneRef.current.setChunks === 'function') {
      sceneRef.current.setChunks(activeChunks, focusChunk.cx, focusChunk.cz, unlocked)
    } else {
      sceneRef.current.setTerrain(activeChunks[0])
    }
  }, [activeChunks, focusChunk.cx, focusChunk.cz, hasSnapshot, unlockedKey])

  useEffect(() => {
    if (!readonlyState || !sceneRef.current) return
    sceneRef.current.setRoads(readonlyState.roads)
    sceneRef.current.setPlacements(readonlyState.placements)
    sceneRef.current.setCityLevel?.(readonlyState.cityLevel)
  }, [hasSnapshot, readonlyState])

  useEffect(() => {
    sceneRef.current?.setSelectedBuilding(selectedBuildingId)
  }, [selectedBuildingId])

  // Keyboard shortcuts: M toggles strategic map, Escape closes map or selection.
  useEffect(() => {
    if (phone) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return
      const target = e.target as HTMLElement | null
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')) return
      if (e.key === 'm' || e.key === 'M') {
        e.preventDefault()
        setMapOpen((prev) => !prev)
      } else if (e.key === 'Escape') {
        if (mapOpen) {
          e.preventDefault()
          setMapOpen(false)
        } else if (selectedBuildingId) {
          setSelectedBuildingId(null)
        }
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [mapOpen, phone, selectedBuildingId])

  const handleExit = useCallback(() => {
    if (onExit) {
      onExit()
    } else if (typeof window !== 'undefined') {
      window.location.hash = '#/town'
    }
  }, [onExit])

  const handleFlyToDistrict = useCallback(
    (cx: number, cz: number) => {
      setFocusChunk({ cx, cz })
      streamerRef.current?.updateFocus(cx, cz)
      syncChunksFromStreamer()
      sceneRef.current?.flyToDistrict?.(cx, cz)
    },
    [syncChunksFromStreamer],
  )

  const handleFlyToNotice = useCallback(
    (notice: LiveDeltaNotice) => {
      if (typeof notice.x === 'number' && typeof notice.z === 'number') {
        sceneRef.current?.flyToTile?.(notice.x, notice.z)
        return
      }
      if (notice.districtId) {
        const parsed = parseDistrictId(notice.districtId)
        if (parsed) handleFlyToDistrict(parsed.cx, parsed.cz)
      }
    },
    [handleFlyToDistrict],
  )

  const handleSendReact = useCallback(
    (kind: VisitReactKind) => {
      const client = clientRef.current
      if (!client) return
      const sent = client.sendReact(kind)
      if (sent) {
        const label = copy.visitReactLabels[kind]
        pushReactionBurst(copy.visitReactSent(label))
        setReactCooling(true)
        scheduleTimeout(() => setReactCooling(false), 1500)
      } else {
        setStatusFeedback(copy.visitReactCooldown)
        scheduleTimeout(() => setStatusFeedback(null), 1600)
      }
    },
    [copy, pushReactionBurst, scheduleTimeout],
  )

  const handleExportPostcard = useCallback(async () => {
    if (!snapshot) return
    const canvas = stageRef.current?.querySelector('canvas')
    if (!canvas) {
      setStatusFeedback(copy.visitPostcardFailed)
      scheduleTimeout(() => setStatusFeedback(null), 2200)
      return
    }
    try {
      await exportTownPostcard({
        sourceCanvas: canvas,
        cityName: snapshot.cityName,
        cityLevel: snapshot.level,
        livability: snapshot.livability,
        locale,
      })
      setStatusFeedback(copy.visitPostcardDone)
      scheduleTimeout(() => setStatusFeedback(null), 2400)
    } catch {
      setStatusFeedback(copy.visitPostcardFailed)
      scheduleTimeout(() => setStatusFeedback(null), 2400)
    }
  }, [copy.visitPostcardDone, copy.visitPostcardFailed, locale, scheduleTimeout, snapshot])

  const resolveErrorText = (): string => {
    switch (errorCode) {
      case 'INVITE_REJECTED':
        return copy.visitErrorInvite
      case 'CITY_OFFLINE':
        return copy.visitErrorOffline
      case 'CITY_FULL':
        return copy.visitErrorFull
      default:
        return copy.visitErrorGeneric
    }
  }

  if (phone) {
    return (
      <div className="town-visit-phone-gate" data-testid="town-visit-phone-gate">
        <CityIcon size={28} />
        <h1>{copy.visitDesktopOnlyTitle}</h1>
        <p>{copy.visitDesktopOnlyDesc}</p>
        <button type="button" className="town-visit-btn" onClick={handleExit}>
          <ChevronLeft size={14} />
          <span>{copy.visitBack}</span>
        </button>
      </div>
    )
  }

  const selectedCatalogItem = selectedBuilding ? catalogMap.get(selectedBuilding.modelId) : undefined

  return (
    <div className="town-visit-view" data-testid="town-visit-view" data-readonly="true">
      <header className="town-visit-topbar">
        <div className="town-visit-topbar-left">
          <button
            type="button"
            className="town-visit-btn icon-only ghost"
            onClick={handleExit}
            aria-label={copy.visitBack}
          >
            <ChevronLeft size={16} />
          </button>
          <h1 className="town-visit-city-heading">
            {snapshot ? snapshot.cityName : cityId}
          </h1>
          {snapshot && (
            <>
              <span className="town-plaza-row-handle">@{snapshot.handle}</span>
              <span className="town-visit-pill">Lv.{snapshot.level}</span>
              <span className="town-visit-pill">{copy.plazaLivability(snapshot.livability)}</span>
            </>
          )}
          <span className="town-visit-pill ok" data-testid="visit-readonly-badge">
            <ShieldIcon size={12} />
            <span>{copy.visitReadonlyBadge}</span>
          </span>
          <span className="town-visit-pill" data-testid="visit-connection-pill">
            <span className={connDotClass(connState)} aria-hidden="true" />
            <span>
              {connState === 'reconnecting' && reconnectAttempt > 0
                ? copy.visitReconnectingAttempt(reconnectAttempt)
                : copy.visitConnStates[connState]}
            </span>
          </span>
          <span className="town-visit-pill accent">
            <SwarmIcon size={12} />
            <span>{copy.visitVisitorsCount(visitorCount)}</span>
          </span>
        </div>

        <div className="town-visit-topbar-right">
          {statusFeedback && (
            <span className="town-visit-pill ok" role="status">
              {statusFeedback}
            </span>
          )}
          <button
            type="button"
            className={`town-visit-btn${mapOpen ? ' accent' : ''}`}
            disabled={!readonlyState}
            onClick={() => setMapOpen((prev) => !prev)}
          >
            <GlobeIcon size={14} />
            <span>{copy.visitMinimapToggle}</span>
          </button>
          <button
            type="button"
            className="town-visit-btn"
            disabled={!snapshot || Boolean(webglError)}
            onClick={() => void handleExportPostcard()}
          >
            <ImageIcon size={14} />
            <span>{copy.visitPostcardAction}</span>
          </button>
        </div>
      </header>

      <div className="town-visit-stage-wrap">
        <div ref={stageRef} className="town-visit-stage" data-testid="town-visit-stage" />

        {readonlyState && (
          <TownMinimap
            ref={minimapRef}
            state={readonlyState}
            terrainChunks={cachedChunks}
            focusCx={focusChunk.cx}
            focusCz={focusChunk.cz}
            zoomTier={zoomTier}
            mapOpen={mapOpen}
            busy={false}
            previewMode={true}
            onToggleMap={setMapOpen}
            onFlyToDistrict={handleFlyToDistrict}
            onUnlockDistrict={() => {
              // Strictly read-only in visitor mode.
            }}
          />
        )}

        {selectedBuilding && (
          <aside className="town-visit-inspect-card" data-testid="visit-building-inspector">
            <div className="town-visit-inspect-head">
              <h3>
                {selectedCatalogItem
                  ? formatModelName(selectedCatalogItem, locale)
                  : selectedBuilding.modelId}
              </h3>
              <button
                type="button"
                className="town-visit-btn icon-only ghost"
                onClick={() => setSelectedBuildingId(null)}
                aria-label={copy.visitInspectClose}
              >
                <CloseIcon size={13} />
              </button>
            </div>
            <div className="town-visit-inspect-meta">
              <span className="town-visit-pill">{copy.visitInspectTier(selectedBuilding.tier)}</span>
              <span className="town-visit-pill">
                {copy.visitInspectFootprint(selectedBuilding.w, selectedBuilding.h)}
              </span>
              {selectedCatalogItem && (
                <span className="town-visit-pill">
                  {locale.toLowerCase().startsWith('zh')
                    ? selectedCatalogItem.categoryZh
                    : selectedCatalogItem.category}
                </span>
              )}
            </div>
            <div className="town-visit-note">
              <ShieldIcon size={13} />
              <span>{copy.visitInspectReadonlyHint}</span>
            </div>
          </aside>
        )}

        {deltaNotices.length > 0 && (
          <div
            className="town-visit-delta-feed"
            role="status"
            aria-label={copy.visitLiveActivityHeading}
            data-testid="visit-delta-feed"
          >
            {deltaNotices.map((notice) => (
              <div key={notice.id} className="town-visit-delta-card">
                <span className="town-visit-delta-text">
                  <SparkIcon size={13} />
                  <span>{notice.summary}</span>
                </span>
                {(notice.x !== undefined || notice.districtId) && (
                  <button
                    type="button"
                    className="town-visit-btn accent"
                    onClick={() => handleFlyToNotice(notice)}
                  >
                    <TargetIcon size={12} />
                    <span>{copy.visitDeltaFlyTo}</span>
                  </button>
                )}
              </div>
            ))}
          </div>
        )}

        {reactBursts.length > 0 && (
          <div className="town-visit-react-burst" aria-live="polite">
            {reactBursts.map((burst) => (
              <span key={burst.id} className="town-visit-react-chip">
                <SparkIcon size={12} />
                <span>{burst.label}</span>
              </span>
            ))}
          </div>
        )}

        {snapshot && connState === 'connected' && (
          <div className="town-visit-react-dock" data-testid="visit-react-dock">
            {REACT_KINDS.map((kind) => (
              <button
                key={kind}
                type="button"
                className="town-visit-react-btn"
                disabled={reactCooling}
                onClick={() => handleSendReact(kind)}
              >
                <ReactIcon kind={kind} />
                <span>{copy.visitReactLabels[kind]}</span>
              </button>
            ))}
          </div>
        )}

        {(!snapshot && connState !== 'error') && (
          <div className="town-visit-state-overlay" data-testid="visit-connecting-overlay">
            <div className="town-visit-state-card">
              <GlobeIcon size={22} />
              <p>{copy.visitConnectingTitle}</p>
            </div>
          </div>
        )}

        {(connState === 'error' || webglError || contextLost) && (
          <div className="town-visit-state-overlay" role="alert" data-testid="visit-error-overlay">
            <div className="town-visit-state-card">
              <WarnIcon size={22} />
              <p>
                {webglError
                  ? webglError
                  : contextLost
                    ? copy.visitWebglLost
                    : resolveErrorText()}
              </p>
              <div className="town-visit-modal-actions">
                {connState === 'error' && (
                  <button
                    type="button"
                    className="town-visit-btn primary"
                    onClick={() => clientRef.current?.reconnectNow()}
                  >
                    <RefreshIcon size={13} />
                    <span>{copy.visitReconnectAction}</span>
                  </button>
                )}
                <button type="button" className="town-visit-btn" onClick={handleExit}>
                  <ChevronLeft size={13} />
                  <span>{copy.visitBack}</span>
                </button>
              </div>
            </div>
          </div>
        )}
      </div>
    </div>
  )
}
