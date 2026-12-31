import { message, Spin } from 'antd'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../i18n'
import { CloseIcon, InfoIcon, RotateCwIcon, WarnIcon } from '../../icons'
import { useLayout } from '../../layout'
import { useSessionOverview } from '../../session-overview'
import { useThemeMode } from '../../theme'
import { useViewState } from '../../view-state'
import {
  applyTownLayout,
  bindBuildingEntity,
  bindDistrictProject,
  buyBuilding,
  demolishPlacement,
  fetchReadonlyProjects,
  fetchReadonlySwarms,
  fetchTownState,
  loadTownBootstrap,
  makeOperationId,
  placeFromInventory,
  settleTown,
  stashPlacement,
  TownApiError,
  undoTown,
  unlockDistrict,
  updatePlacement,
  updateRoads,
  type BuildingBindingTargetKind,
  type ReadonlyProjectSummary,
  type ReadonlySwarmSummary,
} from './api'
import {
  demolishRefund,
  FALLBACK_CATALOG,
  formatModelName,
  getEvolutionStageLabel,
  indexCatalog,
  isPropModel,
  rotatedFootprint,
  validatePlacement,
} from './catalog'
import {
  ChunkStreamer,
  districtUnlockCost,
  getDistrictBiome,
} from './chunk-streamer'
import { classifyLocalCalendarDay } from './citizen-routine-dsl'
import CitizenInspector from './CitizenInspector'
import { DistrictProjectionPlaque } from './EntityProjectionPanel'
import LayoutModeBar, {
  applyLayoutDraftToState,
  buildLayoutApplyRequest,
  draftMoveBuilding,
  draftPlaceFromInventory,
  draftStashBuilding,
  EMPTY_LAYOUT_DRAFT,
  hasLayoutDraftChanges,
  type LayoutDraft,
} from './LayoutModeBar'
import TownCatalogPanel, { type CatalogScope, type SidebarTab } from './TownCatalogPanel'
import TownHud, { TownSimDock, type TownUtilityKind } from './TownHud'
import TownInspector from './TownInspector'
import TownMinimap, { type TownMinimapHandle } from './TownMinimap'
import {
  exportTownPostcard,
  fromBackendBlueprint,
  TownBlueprintPanel,
  TownCodexModal,
  type TownThemeFilterId,
} from './extras'
import { CityPlazaModal, VisitingSettingsModal } from './visiting'
import {
  useTownSimulation,
  type HeatmapLayer,
  type HeatmapSnapshot,
} from './sim'
import type { CitizenSelection } from './scene-living-world'
import { readPersistedAudioPrefs, TownAudioEngine } from './town-audio'
import { tileToWorldCenter, TownSceneController } from './town-scene'
import {
  CHUNK_SIZE,
  CHUNKS_PER_AXIS,
  STARTER_CHUNK_X,
  STARTER_CHUNK_Z,
  type CameraSnapshot,
  type CatalogItem,
  type FloatingCredit,
  type PropSlot,
  type RoadKind,
  type RotationQuarter,
  type StashedBuilding,
  type TerrainChunk,
  type TownState,
  type TownToolMode,
} from './types'
import './town.css'

function heatmapCellColor(layer: HeatmapLayer, value: number): string {
  const ratio = Math.max(0, Math.min(1, value / 100))
  if (ratio <= 0.01) return 'rgba(139, 148, 158, 0.12)'
  if (layer === 'power') {
    return ratio >= 0.55
      ? `rgba(63, 185, 80, ${(0.25 + ratio * 0.65).toFixed(2)})`
      : `rgba(210, 153, 34, ${(0.25 + ratio * 0.65).toFixed(2)})`
  }
  if (layer === 'water') {
    return `rgba(88, 166, 255, ${(0.22 + ratio * 0.72).toFixed(2)})`
  }
  if (layer === 'livability') {
    return ratio >= 0.5
      ? `rgba(63, 185, 80, ${(0.2 + ratio * 0.7).toFixed(2)})`
      : `rgba(210, 153, 34, ${(0.25 + (1 - ratio) * 0.5).toFixed(2)})`
  }
  // Traffic congestion: green -> amber -> danger red
  if (ratio >= 0.7) return `rgba(248, 81, 73, ${(0.35 + ratio * 0.6).toFixed(2)})`
  if (ratio >= 0.35) return `rgba(210, 153, 34, ${(0.3 + ratio * 0.6).toFixed(2)})`
  return `rgba(63, 185, 80, ${(0.25 + ratio * 0.55).toFixed(2)})`
}

function TownHeatmapPreviewCanvas({
  heatmap,
  focusCx,
  focusCz,
}: {
  heatmap: HeatmapSnapshot | null
  focusCx: number
  focusCz: number
}) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  const spanChunks = 3
  const tileSpan = spanChunks * CHUNK_SIZE // 48 tiles

  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return
    const ctx = canvas.getContext('2d')
    if (!ctx) return
    ctx.clearRect(0, 0, tileSpan, tileSpan)

    const minCx = Math.max(0, Math.min(CHUNKS_PER_AXIS - spanChunks, focusCx - 1))
    const minCz = Math.max(0, Math.min(CHUNKS_PER_AXIS - spanChunks, focusCz - 1))
    const originX = minCx * CHUNK_SIZE
    const originZ = minCz * CHUNK_SIZE

    if (heatmap && heatmap.layer !== 'none' && heatmap.data.length >= heatmap.size * heatmap.size) {
      for (let dz = 0; dz < tileSpan; dz++) {
        const tz = originZ + dz
        for (let dx = 0; dx < tileSpan; dx++) {
          const tx = originX + dx
          const v = heatmap.data[tz * heatmap.size + tx] ?? 0
          ctx.fillStyle = heatmapCellColor(heatmap.layer, v)
          ctx.fillRect(dx, dz, 1, 1)
        }
      }
    }

    // Highlight active focus 16x16 district outline
    const fx = (focusCx - minCx) * CHUNK_SIZE
    const fz = (focusCz - minCz) * CHUNK_SIZE
    ctx.strokeStyle = 'rgba(230, 237, 243, 0.85)'
    ctx.lineWidth = 1
    ctx.strokeRect(fx + 0.5, fz + 0.5, CHUNK_SIZE - 1, CHUNK_SIZE - 1)
  }, [focusCx, focusCz, heatmap, tileSpan])

  return (
    <canvas
      ref={canvasRef}
      width={tileSpan}
      height={tileSpan}
      className="town-heatmap-canvas"
    />
  )
}

function isTypingTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  const tag = target.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable
}

export default function TownWorkspace() {
  const { t, locale } = useI18n()
  const { mode: themeMode } = useThemeMode()
  const { reducedMotion } = useLayout()

  const [cameraSnap, setCameraSnap] = useViewState<CameraSnapshot | null>('town.camera', null, { policy: 'view' })
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [state, setState] = useState<TownState | null>(null)
  const [catalogItems, setCatalogItems] = useState<CatalogItem[]>(FALLBACK_CATALOG.items)
  const [terrainChunks, setTerrainChunks] = useState<TerrainChunk[]>([])
  const [activeChunks, setActiveChunks] = useState<TerrainChunk[]>([])
  const [focusChunk, setFocusChunk] = useState<{ cx: number; cz: number }>({
    cx: STARTER_CHUNK_X,
    cz: STARTER_CHUNK_Z,
  })
  const [zoomTier, setZoomTier] = useState<'street' | 'district'>('street')
  const [mapOpen, setMapOpen] = useState(false)
  const [layoutMode, setLayoutMode] = useState(false)
  const [layoutDraft, setLayoutDraft] = useState<LayoutDraft>(EMPTY_LAYOUT_DRAFT)

  const [previewMode, setPreviewMode] = useState(false)
  const [webglError, setWebglError] = useState<string | null>(null)
  const [contextLost, setContextLost] = useState(false)

  const [sidebarOpen, setSidebarOpen] = useState(true)
  const [sidebarTab, setSidebarTab] = useState<SidebarTab>('catalog')
  const [catalogCategory, setCatalogCategory] = useState<string>('all')
  const [catalogScope, setCatalogScope] = useState<CatalogScope>('all')
  const [catalogQuery, setCatalogQuery] = useState('')
  const [codexOpen, setCodexOpen] = useState(false)
  const [blueprintsOpen, setBlueprintsOpen] = useState(false)
  const [plazaOpen, setPlazaOpen] = useState(false)
  const [visitingSettingsOpen, setVisitingSettingsOpen] = useState(false)
  const [activeThemeFilter, setActiveThemeFilter] = useState<TownThemeFilterId>('clear')
  const [highlightProd, setHighlightProd] = useState(false)
  const [selectedBuildingId, setSelectedBuildingId] = useState<string | null>(null)
  const [selectedCitizen, setSelectedCitizen] = useState<CitizenSelection | null>(null)
  const [followedCitizenId, setFollowedCitizenId] = useState<string | null>(null)
  const [hoveredTile, setHoveredTile] = useState<{ x: number; z: number; slot?: PropSlot } | null>(null)
  const [toolMode, setToolMode] = useState<TownToolMode>({ kind: 'inspect' })
  const [busy, setBusy] = useState(false)
  const [floatingCredits, setFloatingCredits] = useState<FloatingCredit[]>([])
  const [floatPositions, setFloatPositions] = useState<Record<string, { x: number; y: number; visible: boolean }>>({})
  const [heatmapLayer, setHeatmapLayer] = useState<HeatmapLayer>('none')
  const [audioMuted, setAudioMuted] = useState<boolean>(() => readPersistedAudioPrefs().muted)
  const [projects, setProjects] = useState<ReadonlyProjectSummary[]>([])
  const [swarms, setSwarms] = useState<ReadonlySwarmSummary[]>([])

  const sessionOverview = useSessionOverview(!loading)

  const stageRef = useRef<HTMLDivElement | null>(null)
  const sceneRef = useRef<TownSceneController | null>(null)
  const minimapRef = useRef<TownMinimapHandle | null>(null)
  const streamerRef = useRef<ChunkStreamer | null>(null)
  const audioRef = useRef<TownAudioEngine | null>(null)

  useEffect(() => {
    const engine = new TownAudioEngine()
    audioRef.current = engine
    setAudioMuted(engine.isMuted())
    return () => {
      engine.dispose()
      audioRef.current = null
    }
  }, [])

  const handleToggleAudio = useCallback(() => {
    const engine = audioRef.current
    if (!engine) return
    setAudioMuted(engine.toggle())
  }, [])

  const catalogMap = useMemo(() => indexCatalog(catalogItems), [catalogItems])

  const effectiveState = useMemo(() => {
    if (!state) return null
    return layoutMode ? applyLayoutDraftToState(state, layoutDraft, catalogMap) : state
  }, [catalogMap, layoutDraft, layoutMode, state])

  const terrainMap = useMemo(() => {
    const map = new Map<string, TerrainChunk['cells'][number]>()
    for (const chunk of terrainChunks) {
      for (const cell of chunk.cells) {
        map.set(`${cell.x},${cell.z}`, cell)
      }
    }
    return map
  }, [terrainChunks])

  const stateRef = useRef<TownState | null>(null)
  const effectiveStateRef = useRef<TownState | null>(null)
  const toolModeRef = useRef<TownToolMode>(toolMode)
  const floatingRef = useRef<FloatingCredit[]>(floatingCredits)
  const previewRef = useRef(previewMode)
  const cameraSnapRef = useRef(cameraSnap)
  const layoutModeRef = useRef(layoutMode)
  const mapOpenRef = useRef(mapOpen)

  stateRef.current = state
  effectiveStateRef.current = effectiveState
  toolModeRef.current = toolMode
  floatingRef.current = floatingCredits
  previewRef.current = previewMode
  cameraSnapRef.current = cameraSnap
  layoutModeRef.current = layoutMode
  mapOpenRef.current = mapOpen

  const selectedBuilding = useMemo(
    () => (effectiveState && selectedBuildingId ? effectiveState.placements.find((p) => p.id === selectedBuildingId) || null : null),
    [effectiveState, selectedBuildingId],
  )

  const syncChunksFromStreamer = useCallback(() => {
    const streamer = streamerRef.current
    if (!streamer) return
    setActiveChunks(streamer.getActiveChunks())
    setTerrainChunks(streamer.getAllCachedChunks())
  }, [])

  const refreshStateOnConflict = useCallback(async () => {
    try {
      const fresh = await fetchTownState()
      setState(fresh)
      if (layoutModeRef.current) {
        setLayoutMode(false)
        setLayoutDraft(EMPTY_LAYOUT_DRAFT)
        setToolMode({ kind: 'inspect' })
      }
    } catch {
      // Keep current state if refresh also fails.
    }
  }, [])

  const handleApiError = useCallback(
    (err: unknown) => {
      if (err instanceof TownApiError) {
        if (err.status === 409) {
          message.warning(t('town.errConflict'))
          void refreshStateOnConflict()
          return
        }
        if (err.code === 'LOCKED') {
          message.warning(t('town.errLocked'))
          return
        }
        message.error(t('town.errRequestFailed', { reason: err.message }))
        return
      }
      message.error(t('town.errRequestFailed', { reason: err instanceof Error ? err.message : String(err) }))
    },
    [refreshStateOnConflict, t],
  )

  const triggerFloatingPopups = useCallback(
    (
      events: Array<{ credits: number; reputation?: number; source: string; buildingId?: string }>,
      currentState: TownState,
      currentTerrain: TerrainChunk,
    ) => {
      if (reducedMotion || !events.length) return
      const prodBuildings = currentState.placements.filter((b) => catalogMap.get(b.modelId)?.prod)
      const now = Date.now()
      const created: FloatingCredit[] = events
        .filter((ev) => ev.credits > 0 || (ev.reputation ?? 0) > 0)
        .map((ev, idx) => {
          const target =
            (ev.buildingId && currentState.placements.find((p) => p.id === ev.buildingId))
            || prodBuildings[idx % Math.max(1, prodBuildings.length)]
            || currentState.placements[0]
          const center = target
            ? tileToWorldCenter(target.x, target.z, currentTerrain)
            : { x: 0, z: 0 }
          const text = ev.credits > 0
            ? `+${ev.credits}`
            : t('town.settleReputationUnit', { reputation: ev.reputation ?? 0 })
          return {
            id: `fc-${now}-${idx}`,
            worldX: center.x,
            worldY: 3.1,
            worldZ: center.z,
            text,
            source: ev.source,
            createdAt: now,
          }
        })
      if (!created.length) return
      setFloatingCredits((prev) => [...prev, ...created])
      window.setTimeout(() => {
        const ids = new Set(created.map((c) => c.id))
        setFloatingCredits((prev) => prev.filter((item) => !ids.has(item.id)))
      }, 2700)
    },
    [catalogMap, reducedMotion, t],
  )

  const triggerFloatingPopupsRef = useRef(triggerFloatingPopups)
  triggerFloatingPopupsRef.current = triggerFloatingPopups
  const handleApiErrorRef = useRef(handleApiError)
  handleApiErrorRef.current = handleApiError
  const tRef = useRef(t)
  tRef.current = t

  useEffect(() => {
    const controller = new AbortController()
    let active = true
    void (async () => {
      try {
        const boot = await loadTownBootstrap(controller.signal)
        if (!active) return
        setState(boot.state)
        setCatalogItems(boot.catalog.items)
        setPreviewMode(boot.previewMode)

        const streamer = new ChunkStreamer({
          previewMode: boot.previewMode,
          initialChunks: [boot.terrain],
          onChunkLoaded: () => {
            if (!active) return
            syncChunksFromStreamer()
          },
        })
        streamerRef.current = streamer
        streamer.updateFocus(STARTER_CHUNK_X, STARTER_CHUNK_Z)
        syncChunksFromStreamer()
        setLoading(false)

        if (!boot.previewMode) {
          void Promise.all([
            fetchReadonlyProjects(controller.signal),
            fetchReadonlySwarms(controller.signal),
          ]).then(([projList, swarmList]) => {
            if (!active) return
            setProjects(projList)
            setSwarms(swarmList)
          })

          try {
            const settled = await settleTown(controller.signal, boot.state.version)
            if (!active) return
            const nextState = settled.state || boot.state
            if (settled.state) setState(settled.state)

            const events = settled.events || []
            const prEvents = events.filter((ev) => ev.source === 'pr_merged' || ev.source === 'pr_reviewed')
            const prReputation = prEvents.reduce((sum, ev) => sum + (ev.reputation ?? 0), 0)
            const prCredits = prEvents.reduce((sum, ev) => sum + (ev.credits ?? 0), 0)

            if (prEvents.length > 0 && (prReputation > 0 || settled.reputationAdded > 0)) {
              const repTotal = prReputation > 0 ? prReputation : settled.reputationAdded
              if (prCredits > 0) {
                message.success(
                  tRef.current('town.settlePrToast', {
                    reputation: repTotal,
                    credits: prCredits,
                    count: prEvents.length,
                  }),
                )
              } else {
                message.success(
                  tRef.current('town.settlePrRepOnlyToast', {
                    reputation: repTotal,
                    count: prEvents.length,
                  }),
                )
              }
            }

            const remainingCredits = Math.max(0, settled.deltaCredits - prCredits)
            const remainingReputation = Math.max(0, settled.reputationAdded - prReputation)
            const summaryParts: string[] = []
            if (remainingCredits > 0) {
              summaryParts.push(tRef.current('town.settleCreditsUnit', { credits: remainingCredits }))
            }
            if (remainingReputation > 0) {
              summaryParts.push(tRef.current('town.settleReputationUnit', { reputation: remainingReputation }))
            }

            if (summaryParts.length > 0) {
              if (remainingCredits > 0 && remainingReputation === 0 && prEvents.length === 0) {
                message.success(tRef.current('town.settleToast', { credits: remainingCredits }))
              } else if (remainingReputation > 0 && remainingCredits === 0 && prEvents.length === 0) {
                message.success(tRef.current('town.settleReputation', { reputation: remainingReputation }))
              } else {
                message.success(tRef.current('town.settleFullToast', { summary: summaryParts.join(' · ') }))
              }
            }

            if (settled.deltaCredits > 0 || settled.reputationAdded > 0) {
              triggerFloatingPopupsRef.current(events, nextState, boot.terrain)
              audioRef.current?.playReact(prEvents.length > 0 ? 'firework' : 'sparkle')
            }
          } catch {
            // Settle failure does not block exploring or building.
          }
        }
      } catch (err) {
        if (!active || controller.signal.aborted) return
        setLoading(false)
        setLoadError(err instanceof Error ? err.message : String(err))
        handleApiErrorRef.current(err)
      }
    })()
    return () => {
      active = false
      controller.abort()
      streamerRef.current?.dispose()
      streamerRef.current = null
    }
  }, [syncChunksFromStreamer])

  const executeTileClick = useCallback(
    async (gx: number, gz: number, slot?: PropSlot) => {
      const baseState = stateRef.current
      const curState = effectiveStateRef.current
      const mode = toolModeRef.current
      if (!baseState || !curState) return

      if (mode.kind === 'inspect') {
        setSelectedBuildingId(null)
        setSelectedCitizen(null)
        return
      }

      // Layout draft mode handles relocate & placeInventory locally without API calls.
      if (layoutModeRef.current) {
        if (mode.kind === 'relocate') {
          const building = curState.placements.find((p) => p.id === mode.buildingId)
          const item = building ? catalogMap.get(building.modelId) : undefined
          if (!building || !item) return
          const propSlot = isPropModel(item.modelId) ? slot : undefined
          const check = validatePlacement({
            item,
            x: gx,
            z: gz,
            rot: mode.rot,
            slot: propSlot,
            terrainMap,
            state: curState,
            ignoreBuildingId: building.id,
          })
          if (!check.valid) {
            message.warning(t('town.errInvalidPlacement'))
            return
          }
          setLayoutDraft((prev) => draftMoveBuilding(prev, baseState, building.id, gx, gz, mode.rot, propSlot))
          setToolMode({ kind: 'inspect' })
          setSelectedBuildingId(building.id)
          audioRef.current?.playPlace()
          message.success(t('town.layoutDraftMoved', { name: building.label || formatModelName(item, locale) }))
          return
        }

        if (mode.kind === 'placeInventory') {
          const item = catalogMap.get(mode.modelId)
          if (!item) return
          const propSlot = isPropModel(item.modelId) ? slot : undefined
          const check = validatePlacement({ item, x: gx, z: gz, rot: mode.rot, slot: propSlot, terrainMap, state: curState })
          if (!check.valid) {
            message.warning(t('town.errInvalidPlacement'))
            return
          }
          setLayoutDraft((prev) => draftPlaceFromInventory(prev, baseState, mode.stashId, gx, gz, mode.rot, propSlot))
          setToolMode({ kind: 'inspect' })
          audioRef.current?.playPlace()
          message.success(t('town.layoutDraftPlaced', { name: formatModelName(item, locale) }))
          return
        }

        message.info(t('town.layoutDisabledInDraft'))
        return
      }

      if (previewRef.current) {
        message.info(t('town.previewReadOnly'))
        return
      }

      if (mode.kind === 'road') {
        setBusy(true)
        try {
          const nextState = await updateRoads(
            mode.roadAction === 'erase'
              ? { version: baseState.version, remove: [{ x: gx, z: gz }] }
              : { version: baseState.version, add: [{ x: gx, z: gz, kind: mode.roadAction }] },
          )
          setState(nextState)
          if (mode.roadAction === 'erase') {
            audioRef.current?.playDemolish()
          } else {
            audioRef.current?.playRoad()
          }
          message.success(t('town.roadUpdatedOk'))
        } catch (err) {
          handleApiError(err)
        } finally {
          setBusy(false)
        }
        return
      }

      if (mode.kind === 'place') {
        const item = catalogMap.get(mode.modelId)
        if (!item) return
        if (baseState.balance.credits < item.credits) {
          message.warning(t('town.errInsufficientFunds'))
          return
        }
        const propSlot = isPropModel(item.modelId) ? slot : undefined
        const check = validatePlacement({ item, x: gx, z: gz, rot: mode.rot, slot: propSlot, terrainMap, state: baseState })
        if (!check.valid) {
          message.warning(t('town.errInvalidPlacement'))
          return
        }
        setBusy(true)
        try {
          const nextState = await buyBuilding({
            operationId: makeOperationId(),
            version: baseState.version,
            modelId: item.modelId,
            x: gx,
            z: gz,
            rot: mode.rot,
            ...(propSlot !== undefined ? { slot: propSlot } : {}),
          })
          setState(nextState)
          audioRef.current?.playPlace()
          message.success(t('town.okBuilt', { name: formatModelName(item, locale) }))
        } catch (err) {
          handleApiError(err)
        } finally {
          setBusy(false)
        }
        return
      }

      if (mode.kind === 'relocate') {
        const building = baseState.placements.find((p) => p.id === mode.buildingId)
        const item = building ? catalogMap.get(building.modelId) : undefined
        if (!building || !item) return
        const propSlot = isPropModel(item.modelId) ? slot : undefined
        const check = validatePlacement({
          item,
          x: gx,
          z: gz,
          rot: mode.rot,
          slot: propSlot,
          terrainMap,
          state: baseState,
          ignoreBuildingId: building.id,
        })
        if (!check.valid) {
          message.warning(t('town.errInvalidPlacement'))
          return
        }
        setBusy(true)
        try {
          const nextState = await updatePlacement(building.id, {
            version: baseState.version,
            x: gx,
            z: gz,
            rot: mode.rot,
            ...(propSlot !== undefined ? { slot: propSlot } : {}),
          })
          setState(nextState)
          setToolMode({ kind: 'inspect' })
          setSelectedBuildingId(building.id)
          audioRef.current?.playPlace()
          message.success(t('town.okMoved', { name: building.label || formatModelName(item, locale) }))
        } catch (err) {
          handleApiError(err)
        } finally {
          setBusy(false)
        }
        return
      }

      if (mode.kind === 'placeInventory') {
        const item = catalogMap.get(mode.modelId)
        if (!item) return
        const propSlot = isPropModel(item.modelId) ? slot : undefined
        const check = validatePlacement({ item, x: gx, z: gz, rot: mode.rot, slot: propSlot, terrainMap, state: baseState })
        if (!check.valid) {
          message.warning(t('town.errInvalidPlacement'))
          return
        }
        setBusy(true)
        try {
          const nextState = await placeFromInventory(mode.stashId, {
            version: baseState.version,
            x: gx,
            z: gz,
            rot: mode.rot,
            ...(propSlot !== undefined ? { slot: propSlot } : {}),
          })
          setState(nextState)
          setToolMode({ kind: 'inspect' })
          audioRef.current?.playPlace()
          message.success(t('town.okPlacedFromInventory', { name: formatModelName(item, locale) }))
        } catch (err) {
          handleApiError(err)
        } finally {
          setBusy(false)
        }
      }
    },
    [catalogMap, handleApiError, locale, t, terrainMap],
  )

  const executeTileClickRef = useRef(executeTileClick)
  executeTileClickRef.current = executeTileClick

  // Mount Three.js scene once the stage element is available.
  useEffect(() => {
    const el = stageRef.current
    if (!el || loading) return
    let controller: TownSceneController
    try {
      controller = new TownSceneController(
        el,
        {
          onSelectBuilding: (id) => {
            if (toolModeRef.current.kind === 'inspect') {
              setSelectedBuildingId(id)
              if (id) setSelectedCitizen(null)
            }
          },
          onSelectCitizen: (citizen) => {
            if (toolModeRef.current.kind === 'inspect') {
              setSelectedCitizen(citizen)
              if (citizen) setSelectedBuildingId(null)
            }
          },
          onFollowCitizenChange: (citizenId) => {
            setFollowedCitizenId(citizenId)
          },
          onClickTile: (gx, gz, slot) => {
            void executeTileClickRef.current(gx, gz, slot)
          },
          onHoverTile: (gx, gz, slot) => {
            setHoveredTile(gx !== null && gz !== null ? { x: gx, z: gz, slot } : null)
          },
          onContextLost: () => setContextLost(true),
          onContextRestored: () => {
            setContextLost(false)
            message.success(t('town.webglRestored'))
          },
          onCameraChange: (vp) => {
            setZoomTier(vp.zoomTier)
            setFocusChunk((prev) => (prev.cx === vp.focusCx && prev.cz === vp.focusCz ? prev : { cx: vp.focusCx, cz: vp.focusCz }))
            const streamer = streamerRef.current
            if (streamer) {
              const res = streamer.updateFocus(vp.focusCx, vp.focusCz)
              if (res.added.length > 0 || res.removed.length > 0) {
                syncChunksFromStreamer()
              }
            }
          },
          onFrame: () => {
            const vp = controller.getViewportBounds?.()
            if (vp) minimapRef.current?.drawViewport(vp)
            if (!floatingRef.current.length) return
            const next: Record<string, { x: number; y: number; visible: boolean }> = {}
            for (const item of floatingRef.current) {
              next[item.id] = controller.projectWorldToScreen(item.worldX, item.worldY, item.worldZ)
            }
            setFloatPositions(next)
          },
        },
        themeMode,
        cameraSnapRef.current || undefined,
      )
    } catch {
      setWebglError(t('town.webglFailed'))
      return
    }
    sceneRef.current = controller
    return () => {
      setCameraSnap(controller.getCameraSnapshot())
      controller.dispose()
      sceneRef.current = null
    }
  }, [loading, setCameraSnap, syncChunksFromStreamer, t]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    sceneRef.current?.setThemeMode(themeMode)
  }, [themeMode])

  useEffect(() => {
    sceneRef.current?.setReducedMotion?.(reducedMotion)
  }, [reducedMotion, loading])

  useEffect(() => {
    sceneRef.current?.setCatalog(catalogItems)
  }, [catalogItems, loading])

  const unlockedDistrictsKey = (state?.unlockedDistricts ?? ['chunk_3_3']).join(',')

  const simulation = useTownSimulation({
    enabled: !loading && Boolean(effectiveState),
    state: effectiveState,
    initialFocusChunk: focusChunk,
  })

  useEffect(() => {
    simulation.setFocusChunk(focusChunk.cx, focusChunk.cz)
  }, [focusChunk.cx, focusChunk.cz, simulation.setFocusChunk]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (heatmapLayer === 'none' || !simulation.ready) return
    simulation.requestHeatmap(heatmapLayer)
  }, [effectiveState?.version, heatmapLayer, simulation.ready, simulation.requestHeatmap]) // eslint-disable-line react-hooks/exhaustive-deps

  const handleSelectHeatmap = useCallback(
    (layer: HeatmapLayer) => {
      setHeatmapLayer(layer)
      simulation.requestHeatmap(layer)
    },
    [simulation.requestHeatmap], // eslint-disable-line react-hooks/exhaustive-deps
  )

  const handleSelectUtility = useCallback((utility: TownUtilityKind) => {
    setSidebarOpen(true)
    setSidebarTab('catalog')
    setCatalogCategory(utility === 'water' ? 'agua' : 'energia')
    setCatalogScope('all')
    setCatalogQuery('')
  }, [])

  const navigateWithCameraSave = useCallback(
    (hash: string) => {
      if (sceneRef.current) {
        setCameraSnap(sceneRef.current.getCameraSnapshot())
      }
      window.location.hash = hash
    },
    [setCameraSnap],
  )

  const handleBindDistrict = useCallback(
    async (distId: string, projectId: string | null) => {
      if (!state || busy) return
      if (previewMode) {
        message.info(t('town.previewReadOnly'))
        return
      }
      setBusy(true)
      try {
        const next = await bindDistrictProject(distId, projectId, state.version)
        setState(next)
        if (projectId) {
          const projName = projects.find((p) => p.key === projectId)?.name || projectId
          message.success(t('town.entity.districtBindOk', { name: projName }))
        } else {
          message.success(t('town.entity.districtUnbindOk'))
        }
      } catch (err) {
        handleApiError(err)
      } finally {
        setBusy(false)
      }
    },
    [busy, handleApiError, previewMode, projects, state, t],
  )

  const handleBindBuilding = useCallback(
    async (buildingId: string, targetKind: BuildingBindingTargetKind, targetId: string) => {
      if (!state || busy) return
      if (previewMode) {
        message.info(t('town.previewReadOnly'))
        return
      }
      setBusy(true)
      try {
        const next = await bindBuildingEntity(buildingId, targetKind, targetId, state.version)
        setState(next)
        if (targetId.trim()) {
          const label = targetKind === 'swarm'
            ? (swarms.find((s) => s.id === targetId)?.name || targetId)
            : (projects.find((p) => p.key === targetId)?.name || targetId)
          message.success(t('town.entity.buildingBindOk', { name: label }))
        } else {
          message.success(t('town.entity.buildingUnbindOk'))
        }
      } catch (err) {
        handleApiError(err)
      } finally {
        setBusy(false)
      }
    },
    [busy, handleApiError, previewMode, projects, state, swarms, t],
  )

  useEffect(() => {
    if (!sceneRef.current || !activeChunks.length) return
    const unlocked = unlockedDistrictsKey ? unlockedDistrictsKey.split(',') : ['chunk_3_3']
    if (typeof sceneRef.current.setChunks === 'function') {
      sceneRef.current.setChunks(activeChunks, focusChunk.cx, focusChunk.cz, unlocked)
    } else {
      sceneRef.current.setTerrain(activeChunks[0])
    }
  }, [activeChunks, focusChunk.cx, focusChunk.cz, loading, unlockedDistrictsKey])

  useEffect(() => {
    if (!effectiveState || !sceneRef.current) return
    sceneRef.current.setRoads(effectiveState.roads)
    sceneRef.current.setPlacements(effectiveState.placements)
    sceneRef.current.setCityLevel?.(effectiveState.cityLevel)
  }, [effectiveState, loading])

  useEffect(() => {
    sceneRef.current?.setSelectedBuilding(selectedBuildingId)
    sceneRef.current?.setPickBuildings(toolMode.kind === 'inspect')
  }, [selectedBuildingId, toolMode.kind])

  useEffect(() => {
    const id = selectedCitizen?.profile.id ?? null
    sceneRef.current?.setSelectedCitizen?.(id)
    if (followedCitizenId && followedCitizenId !== id) {
      sceneRef.current?.stopFollow?.()
    }
  }, [followedCitizenId, selectedCitizen?.profile.id])

  useEffect(() => {
    if (!selectedCitizen) return
    const citizenId = selectedCitizen.profile.id
    const timer = window.setInterval(() => {
      const fresh = sceneRef.current?.getCitizenById?.(citizenId)
      if (fresh) setSelectedCitizen(fresh)
    }, 1000)
    return () => window.clearInterval(timer)
  }, [selectedCitizen?.profile.id]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    sceneRef.current?.setHighlightProduction(highlightProd)
  }, [highlightProd])

  useEffect(() => {
    if (simulation.clock) {
      sceneRef.current?.setWorldHour?.(simulation.clock.hour)
      audioRef.current?.setLocalHour(simulation.clock.hour)
      const clockDate = simulation.clock.lastRealMs > 0 ? new Date(simulation.clock.lastRealMs) : new Date()
      sceneRef.current?.setCalendarKind?.(classifyLocalCalendarDay(clockDate))
      sceneRef.current?.setDayOfWeek?.(clockDate.getDay())
    }
  }, [simulation.clock, loading])

  useEffect(() => {
    if (simulation.metrics) {
      sceneRef.current?.setPopulation?.(simulation.metrics.population)
      sceneRef.current?.setCitySignals?.({
        powerRatio: simulation.metrics.utilities.power.ratio,
        computeRatio: simulation.metrics.utilities.computeGrid.ratio,
        commsRatio: simulation.metrics.utilities.comms.ratio,
        waterRatio: simulation.metrics.utilities.water.ratio,
        livability: simulation.metrics.livability,
      })
    }
  }, [simulation.metrics])

  // Sync placement footprint ghost preview.
  useEffect(() => {
    const scene = sceneRef.current
    if (!scene || !effectiveState || !hoveredTile) {
      scene?.setGhostPreview(null)
      return
    }
    if (toolMode.kind === 'place' || toolMode.kind === 'placeInventory') {
      const item = catalogMap.get(toolMode.modelId)
      if (!item) {
        scene.setGhostPreview(null)
        return
      }
      const isProp = isPropModel(item.modelId)
      const propSlot = isProp ? (hoveredTile.slot ?? 0) : undefined
      const check = validatePlacement({
        item,
        x: hoveredTile.x,
        z: hoveredTile.z,
        rot: toolMode.rot,
        slot: propSlot,
        terrainMap,
        state: effectiveState,
      })
      scene.setGhostPreview({
        x: hoveredTile.x,
        z: hoveredTile.z,
        w: item.w,
        h: item.h,
        rot: toolMode.rot,
        valid: check.valid,
        isProp,
        slot: propSlot,
      })
      return
    }
    if (toolMode.kind === 'relocate') {
      const b = effectiveState.placements.find((p) => p.id === toolMode.buildingId)
      const item = b ? catalogMap.get(b.modelId) : undefined
      if (!b || !item) {
        scene.setGhostPreview(null)
        return
      }
      const isProp = isPropModel(item.modelId)
      const propSlot = isProp ? (hoveredTile.slot ?? 0) : undefined
      const check = validatePlacement({
        item,
        x: hoveredTile.x,
        z: hoveredTile.z,
        rot: toolMode.rot,
        slot: propSlot,
        terrainMap,
        state: effectiveState,
        ignoreBuildingId: b.id,
      })
      scene.setGhostPreview({
        x: hoveredTile.x,
        z: hoveredTile.z,
        w: item.w,
        h: item.h,
        rot: toolMode.rot,
        valid: check.valid,
        isProp,
        slot: propSlot,
      })
      return
    }
    scene.setGhostPreview(null)
  }, [catalogMap, effectiveState, hoveredTile, terrainMap, toolMode])

  const rotateActiveTool = useCallback(() => {
    setToolMode((prev) => {
      if (prev.kind === 'place' || prev.kind === 'relocate' || prev.kind === 'placeInventory') {
        const nextRot = ((prev.rot + 1) % 4) as RotationQuarter
        return { ...prev, rot: nextRot }
      }
      return prev
    })
  }, [])

  // Keyboard shortcuts: M toggles strategic map, R rotates 90°, Escape closes map / cancels active tool.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.isComposing || isTypingTarget(e.target) || isTypingTarget(document.activeElement)) return
      if (e.metaKey || e.ctrlKey || e.altKey) return
      if (e.key === 'm' || e.key === 'M') {
        e.preventDefault()
        setMapOpen((prev) => !prev)
      } else if (e.key === 'r' || e.key === 'R') {
        if (toolModeRef.current.kind === 'place' || toolModeRef.current.kind === 'relocate' || toolModeRef.current.kind === 'placeInventory') {
          e.preventDefault()
          rotateActiveTool()
        }
      } else if (e.key === 'Escape') {
        if (mapOpenRef.current) {
          e.preventDefault()
          setMapOpen(false)
        } else if (toolModeRef.current.kind !== 'inspect') {
          e.preventDefault()
          setToolMode({ kind: 'inspect' })
        } else if (followedCitizenId) {
          e.preventDefault()
          sceneRef.current?.stopFollow?.()
        } else if (selectedBuildingId) {
          setSelectedBuildingId(null)
        } else if (selectedCitizen) {
          setSelectedCitizen(null)
        }
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [followedCitizenId, rotateActiveTool, selectedBuildingId, selectedCitizen])

  const handleFlyToDistrict = useCallback(
    (cx: number, cz: number) => {
      setFocusChunk({ cx, cz })
      streamerRef.current?.updateFocus(cx, cz)
      syncChunksFromStreamer()
      sceneRef.current?.flyToDistrict?.(cx, cz)
    },
    [syncChunksFromStreamer],
  )

  const handleUnlockDistrict = useCallback(
    async (distId: string, cx: number, cz: number) => {
      if (!state || busy) return
      if (previewMode) {
        message.info(t('town.previewReadOnly'))
        return
      }
      const cost = districtUnlockCost(state.unlockedDistricts.length + 1)
      if (state.balance.credits < cost) {
        message.warning(t('town.districtNotEnoughCredits', { cost }))
        return
      }
      setBusy(true)
      try {
        const next = await unlockDistrict({ version: state.version, districtId: distId })
        setState(next)
        audioRef.current?.playUnlock()
        await streamerRef.current?.ensureChunkLoaded(cx, cz)
        syncChunksFromStreamer()
        const biomeName = t(`town.biome.${getDistrictBiome(cx, cz)}`)
        message.success(t('town.districtUnlockOk', { name: `${biomeName} (${cx}, ${cz})` }))
        // Immediately close map modal and glide camera onto the newly unlocked district so the player can see & build right away.
        setMapOpen(false)
        handleFlyToDistrict(cx, cz)
      } catch (err) {
        handleApiError(err)
      } finally {
        setBusy(false)
      }
    },
    [busy, handleApiError, handleFlyToDistrict, previewMode, state, syncChunksFromStreamer, t],
  )

  const handleToggleLayoutMode = useCallback(() => {
    if (layoutMode) {
      setLayoutDraft(EMPTY_LAYOUT_DRAFT)
      setLayoutMode(false)
      setToolMode({ kind: 'inspect' })
      if (hasLayoutDraftChanges(layoutDraft)) {
        message.info(t('town.layoutDiscarded'))
      }
      return
    }
    setLayoutDraft(EMPTY_LAYOUT_DRAFT)
    setLayoutMode(true)
    setToolMode({ kind: 'inspect' })
    setSidebarOpen(true)
    setSidebarTab('inventory')
  }, [layoutDraft, layoutMode, t])

  const handleApplyLayout = useCallback(async () => {
    if (!state || busy) return
    if (!hasLayoutDraftChanges(layoutDraft)) {
      message.info(t('town.layoutNoChanges'))
      return
    }
    if (previewMode) {
      message.info(t('town.previewReadOnly'))
      return
    }
    setBusy(true)
    try {
      const req = buildLayoutApplyRequest(layoutDraft, state.version, makeOperationId())
      const next = await applyTownLayout(req)
      setState(next)
      setLayoutDraft(EMPTY_LAYOUT_DRAFT)
      setLayoutMode(false)
      setToolMode({ kind: 'inspect' })
      setSelectedBuildingId(null)
      audioRef.current?.playPlace()
      message.success(t('town.layoutAppliedOk'))
    } catch (err) {
      handleApiError(err)
    } finally {
      setBusy(false)
    }
  }, [busy, handleApiError, layoutDraft, previewMode, state, t])

  const handleDiscardLayout = useCallback(() => {
    setLayoutDraft(EMPTY_LAYOUT_DRAFT)
    setLayoutMode(false)
    setToolMode({ kind: 'inspect' })
    setSelectedBuildingId(null)
    message.info(t('town.layoutDiscarded'))
  }, [t])

  const handleUndo = async () => {
    if (!state || previewMode || busy || layoutMode) return
    setBusy(true)
    try {
      const next = await undoTown(state.version)
      setState(next)
      setSelectedBuildingId(null)
      message.success(t('town.undoSuccess'))
    } catch (err) {
      handleApiError(err)
    } finally {
      setBusy(false)
    }
  }

  const handleRotateSelected = async () => {
    if (!state || !effectiveState || !selectedBuilding || busy) return
    const nextRot = ((selectedBuilding.rot + 1) % 4) as RotationQuarter
    const item = catalogMap.get(selectedBuilding.modelId)
    const name = selectedBuilding.label || (item ? formatModelName(item, locale) : selectedBuilding.modelId)

    if (layoutMode) {
      if (item) {
        const check = validatePlacement({
          item,
          x: selectedBuilding.x,
          z: selectedBuilding.z,
          rot: nextRot,
          slot: selectedBuilding.slot,
          terrainMap,
          state: effectiveState,
          ignoreBuildingId: selectedBuilding.id,
        })
        if (!check.valid) {
          message.warning(t('town.errInvalidPlacement'))
          return
        }
      }
      setLayoutDraft((prev) =>
        draftMoveBuilding(prev, state, selectedBuilding.id, selectedBuilding.x, selectedBuilding.z, nextRot, selectedBuilding.slot),
      )
      message.success(t('town.layoutDraftRotated', { name }))
      return
    }

    if (previewMode) return
    setBusy(true)
    try {
      const next = await updatePlacement(selectedBuilding.id, { version: state.version, rot: nextRot })
      setState(next)
      message.success(t('town.rotatedOk', { name }))
    } catch (err) {
      handleApiError(err)
    } finally {
      setBusy(false)
    }
  }

  const handleStashSelected = async () => {
    if (!state || !selectedBuilding || busy) return
    const item = catalogMap.get(selectedBuilding.modelId)
    const name = selectedBuilding.label || (item ? formatModelName(item, locale) : selectedBuilding.modelId)

    if (layoutMode) {
      setLayoutDraft((prev) => draftStashBuilding(prev, state, selectedBuilding.id))
      setSelectedBuildingId(null)
      setSidebarOpen(true)
      setSidebarTab('inventory')
      message.success(t('town.layoutDraftStashed', { name }))
      return
    }

    if (previewMode) return
    setBusy(true)
    try {
      const next = await stashPlacement(selectedBuilding.id, state.version)
      setState(next)
      setSelectedBuildingId(null)
      message.success(t('town.okStashed', { name }))
    } catch (err) {
      handleApiError(err)
    } finally {
      setBusy(false)
    }
  }

  const handleToggleLockSelected = async () => {
    if (!state || !selectedBuilding || previewMode || busy || layoutMode) return
    setBusy(true)
    try {
      const next = await updatePlacement(selectedBuilding.id, {
        version: state.version,
        locked: !selectedBuilding.locked,
      })
      setState(next)
    } catch (err) {
      handleApiError(err)
    } finally {
      setBusy(false)
    }
  }

  const handleUpgradeSelected = async () => {
    if (!state || !selectedBuilding || previewMode || busy || layoutMode || selectedBuilding.locked) return
    if (selectedBuilding.tier >= 3) return
    const item = catalogMap.get(selectedBuilding.modelId)
    if (!item) return
    const nextTier = selectedBuilding.tier + 1
    const costCredits =
      nextTier === 2
        ? (item.tier2?.credits ?? Math.round(item.credits * 1.5))
        : (item.tier3?.credits ?? item.credits * 3)
    if (state.balance.credits < costCredits) {
      message.warning(t('town.errInsufficientFunds'))
      return
    }
    const nextEvolution = getEvolutionStageLabel(selectedBuilding.modelId, nextTier)
    const isZh = locale.toLowerCase().startsWith('zh')
    const name =
      selectedBuilding.label
      || (nextEvolution ? (isZh ? nextEvolution.zh : nextEvolution.en) : formatModelName(item, locale))
    setBusy(true)
    try {
      const next = await updatePlacement(selectedBuilding.id, {
        version: state.version,
        tier: nextTier,
      })
      setState(next)
      audioRef.current?.playUpgrade()
      message.success(t('town.okUpgraded', { name, tier: nextTier }))
    } catch (err) {
      handleApiError(err)
    } finally {
      setBusy(false)
    }
  }

  const handleDemolishSelected = async () => {
    if (!state || !selectedBuilding || previewMode || busy || layoutMode) return
    const item = catalogMap.get(selectedBuilding.modelId)
    const name = selectedBuilding.label || (item ? formatModelName(item, locale) : selectedBuilding.modelId)
    const refund = demolishRefund(selectedBuilding.investedCredits)
    setBusy(true)
    try {
      const next = await demolishPlacement(selectedBuilding.id, state.version)
      setState(next)
      setSelectedBuildingId(null)
      audioRef.current?.playDemolish()
      message.success(t('town.okDemolished', { name, refund }))
    } catch (err) {
      handleApiError(err)
    } finally {
      setBusy(false)
    }
  }

  if (loading) {
    return (
      <div className="town-phone-gate">
        <Spin size="large" />
        <p>{t('town.loading')}</p>
      </div>
    )
  }

  if (!state || !effectiveState) {
    return (
      <div className="town-phone-gate">
        <p>{t('town.errRequestFailed', { reason: loadError || 'UNKNOWN' })}</p>
        <button type="button" className="town-btn" onClick={() => window.location.reload()}>
          {t('town.backHome')}
        </button>
      </div>
    )
  }

  const hoveredCell = hoveredTile ? terrainMap.get(`${hoveredTile.x},${hoveredTile.z}`) : null
  const activeBiome = t(`town.biome.${getDistrictBiome(focusChunk.cx, focusChunk.cz)}`)

  const renderModeBanner = () => {
    if (toolMode.kind === 'inspect') return null
    let text = ''
    let canRotate = false
    if (toolMode.kind === 'place') {
      const item = catalogMap.get(toolMode.modelId)
      if (item) {
        const size = rotatedFootprint(item.w, item.h, toolMode.rot)
        text = t('town.modePlacing', {
          name: formatModelName(item, locale),
          w: size.w,
          h: size.h,
          deg: toolMode.rot * 90,
        })
        canRotate = true
      }
    } else if (toolMode.kind === 'relocate') {
      const b = effectiveState.placements.find((p) => p.id === toolMode.buildingId)
      const item = b ? catalogMap.get(b.modelId) : undefined
      text = t('town.modeRelocating', { name: b?.label || (item ? formatModelName(item, locale) : '') })
      canRotate = true
    } else if (toolMode.kind === 'placeInventory') {
      const item = catalogMap.get(toolMode.modelId)
      text = t('town.modeInventory', { name: item ? formatModelName(item, locale) : toolMode.modelId })
      canRotate = true
    } else if (toolMode.kind === 'road') {
      const labelMap: Record<RoadKind | 'erase', string> = {
        asphalt: t('town.roadPaint'),
        dirt: t('town.roadDirt'),
        bridge: t('town.roadBridge'),
        erase: t('town.roadErase'),
      }
      text = t('town.modeRoad', { kind: labelMap[toolMode.roadAction] })
    }

    return (
      <div className="town-mode-bar" role="status">
        <span>{text}</span>
        {canRotate && (
          <button type="button" className="town-btn" onClick={rotateActiveTool}>
            <RotateCwIcon size={14} />
            <span>{t('town.rotateHint')}</span>
          </button>
        )}
        <button type="button" className="town-btn" onClick={() => setToolMode({ kind: 'inspect' })}>
          <CloseIcon size={14} />
          <span>{t('town.cancelMode')}</span>
        </button>
      </div>
    )
  }

  return (
    <div
      className="town-root town-page"
      data-sidebar={sidebarOpen ? 'open' : 'closed'}
    >
      <div
        className="town-stage-wrap"
        ref={stageRef}
        onContextMenu={(e) => {
          if (toolMode.kind !== 'inspect') {
            e.preventDefault()
            setToolMode({ kind: 'inspect' })
          }
        }}
      >
        {!reducedMotion && floatingCredits.length > 0 && (
          <div className="town-float-layer" aria-hidden="true">
            {floatingCredits.map((fc) => {
              const pos = floatPositions[fc.id]
              if (!pos || !pos.visible) return null
              return (
                <span
                  key={fc.id}
                  className="town-float-credit"
                  style={{ left: `${pos.x}px`, top: `${pos.y}px` }}
                >
                  {fc.text}
                </span>
              )
            })}
          </div>
        )}
      </div>

      <TownHud
        state={effectiveState}
        highlightProd={highlightProd}
        onToggleHighlightProd={() => setHighlightProd((v) => !v)}
        layoutMode={layoutMode}
        onToggleLayoutMode={handleToggleLayoutMode}
        mapOpen={mapOpen}
        onToggleMap={() => setMapOpen((v) => !v)}
        onUndo={() => void handleUndo()}
        canUndo={Boolean(state.canUndo) && !layoutMode}
        busy={busy}
        previewMode={previewMode}
        catalogOpen={sidebarOpen}
        onToggleCatalog={() => setSidebarOpen((v) => !v)}
        onOpenInventory={() => {
          setSidebarOpen(true)
          setSidebarTab('inventory')
        }}
        codexOpen={codexOpen}
        onToggleCodex={() => setCodexOpen((v) => !v)}
        blueprintsOpen={blueprintsOpen}
        pendingBlueprintsCount={effectiveState.pendingBlueprints?.length ?? 0}
        onToggleBlueprints={() => setBlueprintsOpen((v) => !v)}
        onExportPostcard={() => {
          const canvas = stageRef.current?.querySelector('canvas')
          if (!canvas) return
          const redactStrings = [
            ...Object.values(effectiveState.districtBindings ?? {}),
            ...Object.values(effectiveState.buildingBindings ?? {}),
            ...projects.map((p) => p.name),
            ...swarms.map((s) => s.name),
          ].filter(Boolean)
          void exportTownPostcard({
            sourceCanvas: canvas,
            cityName: 'Roami City',
            cityLevel: effectiveState.cityLevel,
            livability: simulation.metrics?.livability ?? 60,
            redactStrings,
          })
        }}
        plazaOpen={plazaOpen}
        onOpenPlaza={() => setPlazaOpen(true)}
        visitingSettingsOpen={visitingSettingsOpen}
        onOpenVisitingSettings={() => setVisitingSettingsOpen(true)}
        audioMuted={audioMuted}
        onToggleAudio={handleToggleAudio}
      />

      {(previewMode || contextLost || webglError) && (
        <div className="town-banner-stack">
          {previewMode && (
            <div className="town-banner" role="status">
              <InfoIcon size={14} />
              <span>{t('town.previewBanner')}</span>
            </div>
          )}

          {contextLost && (
            <div className="town-banner error" role="alert">
              <WarnIcon size={14} />
              <span>{t('town.webglLost')}</span>
            </div>
          )}

          {webglError && (
            <div className="town-banner error" role="alert">
              <WarnIcon size={14} />
              <span>{webglError}</span>
            </div>
          )}
        </div>
      )}

      <TownMinimap
        ref={minimapRef}
        state={effectiveState}
        terrainChunks={terrainChunks}
        focusCx={focusChunk.cx}
        focusCz={focusChunk.cz}
        zoomTier={zoomTier}
        mapOpen={mapOpen}
        busy={busy}
        previewMode={previewMode}
        onToggleMap={setMapOpen}
        onFlyToDistrict={handleFlyToDistrict}
        onUnlockDistrict={(id, cx, cz) => void handleUnlockDistrict(id, cx, cz)}
      />

      {mapOpen && (
        <div className="town-stage-status">
          <span className="town-stage-pill">
            {t('town.chunkActiveLabel', {
              biome: activeBiome,
              cx: focusChunk.cx,
              cz: focusChunk.cz,
              loaded: activeChunks.length,
            })}
          </span>
          <DistrictProjectionPlaque
            state={effectiveState}
            focusCx={focusChunk.cx}
            focusCz={focusChunk.cz}
            projects={projects}
            busy={busy}
            previewMode={previewMode || layoutMode}
            onBindDistrict={handleBindDistrict}
            onNavigate={navigateWithCameraSave}
            onFlyToDistrict={handleFlyToDistrict}
          />
        </div>
      )}

      {!selectedBuilding && !selectedCitizen && !layoutMode && (
        <TownSimDock
          simClock={simulation.clock}
          simMetrics={simulation.metrics}
          heatmapLayer={heatmapLayer}
          onSelectHeatmap={handleSelectHeatmap}
          onSelectUtility={handleSelectUtility}
        />
      )}

      {heatmapLayer !== 'none' && (
        <div
          className="town-heatmap-card"
          role="region"
          aria-label={t('town.sim.heatmapPanelTitle', {
            layer: t(`town.sim.heatmap.${heatmapLayer}` as 'town.sim.heatmap.power'),
          })}
        >
          <div className="town-heatmap-head">
            <strong>
              {t('town.sim.heatmapPanelTitle', {
                layer: t(`town.sim.heatmap.${heatmapLayer}` as 'town.sim.heatmap.power'),
              })}
            </strong>
            <button
              type="button"
              className="town-btn town-btn-compact"
              aria-label={t('common.close')}
              onClick={() => handleSelectHeatmap('none')}
            >
              <CloseIcon size={12} />
            </button>
          </div>
          <TownHeatmapPreviewCanvas
            heatmap={simulation.heatmap}
            focusCx={focusChunk.cx}
            focusCz={focusChunk.cz}
          />
          <div className="town-heatmap-legend">
            <span>{t('town.sim.heatmapLow')}</span>
            <span className={`town-heatmap-ramp ${heatmapLayer}`} aria-hidden="true" />
            <span>{t('town.sim.heatmapHigh')}</span>
          </div>
          {simulation.metrics && (
            <div className="town-heatmap-stats">
              {heatmapLayer === 'power' && (
                <>
                  <span>{t('town.sim.heatmapSupplyDemand', { supply: simulation.metrics.powerSupply, demand: simulation.metrics.powerDemand })}</span>
                  <span>{t('town.sim.heatmapCoverage', { pct: Math.round(simulation.metrics.powerCoverage * 100) })}</span>
                </>
              )}
              {heatmapLayer === 'water' && (
                <>
                  <span>{t('town.sim.heatmapSupplyDemand', { supply: simulation.metrics.waterSupply, demand: simulation.metrics.waterDemand })}</span>
                  <span>{t('town.sim.heatmapCoverage', { pct: Math.round(simulation.metrics.waterCoverage * 100) })}</span>
                </>
              )}
              {heatmapLayer === 'livability' && (
                <span>{t('town.sim.livability')}: {simulation.metrics.livability}%</span>
              )}
              {heatmapLayer === 'traffic' && (
                <span>
                  {t('town.sim.heatmapTrafficSummary', {
                    vehicles: simulation.macroStats?.activeVehicles ?? 0,
                    pct: Math.round(simulation.metrics.congestion * 100),
                  })}
                </span>
              )}
            </div>
          )}
          {simulation.metrics && simulation.metrics.alerts.length > 0 && (
            <div className="town-heatmap-alerts">
              {simulation.metrics.alerts.slice(0, 2).map((alert) => (
                <span key={alert.code} className="town-heatmap-alert-item">
                  <InfoIcon size={12} />
                  <span>{t(alert.messageKey as 'town.sim.alert.power_deficit', alert.params)}</span>
                </span>
              ))}
            </div>
          )}
        </div>
      )}

      {layoutMode && (
        <LayoutModeBar
          draft={layoutDraft}
          busy={busy}
          previewMode={previewMode}
          onApply={() => void handleApplyLayout()}
          onDiscard={handleDiscardLayout}
        />
      )}

      {renderModeBanner()}

      {toolMode.kind === 'inspect' && selectedBuilding && (
        <TownInspector
          building={selectedBuilding}
          item={catalogMap.get(selectedBuilding.modelId)}
          state={effectiveState}
          projects={projects}
          swarms={swarms}
          sessions={sessionOverview.value}
          busy={busy}
          previewMode={previewMode && !layoutMode}
          onRelocate={() =>
            setToolMode({ kind: 'relocate', buildingId: selectedBuilding.id, rot: selectedBuilding.rot })
          }
          onRotate={() => void handleRotateSelected()}
          onStash={() => void handleStashSelected()}
          onToggleLock={() => void handleToggleLockSelected()}
          onUpgrade={layoutMode ? undefined : () => void handleUpgradeSelected()}
          onDemolish={() => void handleDemolishSelected()}
          onBindBuilding={handleBindBuilding}
          onNavigate={navigateWithCameraSave}
          onClose={() => setSelectedBuildingId(null)}
        />
      )}

      {toolMode.kind === 'inspect' && !selectedBuilding && selectedCitizen && (
        <CitizenInspector
          selection={selectedCitizen}
          placements={effectiveState.placements}
          catalogMap={catalogMap}
          following={followedCitizenId === selectedCitizen.profile.id}
          onToggleFollow={() => {
            if (followedCitizenId === selectedCitizen.profile.id) {
              sceneRef.current?.stopFollow?.()
            } else {
              sceneRef.current?.startFollowCitizen?.(selectedCitizen.profile.id)
            }
          }}
          onClose={() => {
            sceneRef.current?.stopFollow?.()
            setSelectedCitizen(null)
          }}
        />
      )}

      {sidebarOpen && (
        <TownCatalogPanel
          tab={sidebarTab}
          onTabChange={setSidebarTab}
          category={catalogCategory}
          onCategoryChange={setCatalogCategory}
          scope={catalogScope}
          onScopeChange={setCatalogScope}
          query={catalogQuery}
          onQueryChange={setCatalogQuery}
          items={catalogItems}
          catalogMap={catalogMap}
          inventory={effectiveState.inventory}
          cityLevel={effectiveState.cityLevel}
          toolMode={toolMode}
          previewMode={previewMode && !layoutMode}
          onSelectCatalogItem={(item) => {
            if (layoutMode) {
              message.info(t('town.layoutDisabledInDraft'))
              return
            }
            setSelectedBuildingId(null)
            setSelectedCitizen(null)
            setToolMode((prev) =>
              prev.kind === 'place' && prev.modelId === item.modelId
                ? { kind: 'inspect' }
                : { kind: 'place', modelId: item.modelId, rot: 0 },
            )
          }}
          onSelectInventoryItem={(stash: StashedBuilding) => {
            setSelectedBuildingId(null)
            setSelectedCitizen(null)
            setToolMode({ kind: 'placeInventory', stashId: stash.id, modelId: stash.modelId, rot: 0 })
          }}
          onSelectRoadAction={(roadAction) => {
            if (layoutMode) {
              message.info(t('town.layoutDisabledInDraft'))
              return
            }
            setSelectedBuildingId(null)
            setSelectedCitizen(null)
            setToolMode((prev) =>
              prev.kind === 'road' && prev.roadAction === roadAction
                ? { kind: 'inspect' }
                : { kind: 'road', roadAction },
            )
          }}
        />
      )}

      {codexOpen && (
        <TownCodexModal
          open={codexOpen}
          items={catalogItems}
          state={effectiveState}
          activeFilter={activeThemeFilter}
          onSelectFilter={setActiveThemeFilter}
          onClose={() => setCodexOpen(false)}
        />
      )}

      {blueprintsOpen && (
        <TownBlueprintPanel
          blueprints={(effectiveState.pendingBlueprints ?? []).map(fromBackendBlueprint)}
          stateVersion={effectiveState.version}
          balance={effectiveState.balance}
          catalogMap={catalogMap}
          busy={busy}
          previewMode={previewMode}
          onApproved={(next) => {
            setState(next)
            audioRef.current?.playPlace()
          }}
          onRejected={(next) => setState(next)}
          onClose={() => setBlueprintsOpen(false)}
        />
      )}

      <CityPlazaModal
        open={plazaOpen}
        onClose={() => setPlazaOpen(false)}
        onEnterCity={(cityId, inviteCode) => {
          setPlazaOpen(false)
          const q = inviteCode ? `?invite=${encodeURIComponent(inviteCode)}` : ''
          window.location.hash = `#/town/visit/${encodeURIComponent(cityId)}${q}`
        }}
      />

      <VisitingSettingsModal
        open={visitingSettingsOpen}
        onClose={() => setVisitingSettingsOpen(false)}
      />
    </div>
  )
}
