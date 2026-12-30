import { forwardRef, useEffect, useImperativeHandle, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../i18n'
import {
  CloseIcon,
  CoinIcon,
  FullscreenIcon,
  GlobeIcon,
  LockIcon,
  Swatch,
  TargetIcon,
} from '../../icons'
import {
  BIOME_SKIRT_COLORS,
  districtId,
  districtUnlockCost,
  getDistrictBiome,
  getDistrictStatus,
} from './chunk-streamer'
import {
  CHUNK_SIZE,
  CHUNKS_PER_AXIS,
  WORLD_SIZE,
  type CameraViewportBounds,
  type TerrainChunk,
  type TerrainKind,
  type TownState,
} from './types'

const TERRAIN_PIXEL_COLORS: Record<TerrainKind, string> = {
  grass: '#94d381',
  forest: '#68b263',
  water: '#4cb9dc',
  sand: '#efe0b6',
  hill: '#7aa874',
  ramp: '#a2c987',
}

export interface TownMinimapHandle {
  drawViewport: (bounds: CameraViewportBounds) => void
}

export interface TownMinimapProps {
  state: TownState
  terrainChunks: TerrainChunk[]
  focusCx: number
  focusCz: number
  zoomTier: 'street' | 'district'
  mapOpen: boolean
  busy: boolean
  previewMode: boolean
  onToggleMap: (open: boolean) => void
  onFlyToDistrict: (cx: number, cz: number) => void
  onUnlockDistrict: (districtId: string, cx: number, cz: number) => void
}

const TownMinimap = forwardRef<TownMinimapHandle, TownMinimapProps>(function TownMinimap(
  {
    state,
    terrainChunks,
    focusCx,
    focusCz,
    zoomTier,
    mapOpen,
    busy,
    previewMode,
    onToggleMap,
    onFlyToDistrict,
    onUnlockDistrict,
  },
  ref,
) {
  const { t } = useI18n()
  const visibleCanvasRef = useRef<HTMLCanvasElement | null>(null)
  const bigMapCanvasRef = useRef<HTMLCanvasElement | null>(null)
  const offscreenCanvasRef = useRef<HTMLCanvasElement | null>(null)
  const lastBoundsRef = useRef<CameraViewportBounds | null>(null)
  const [selectedDistrict, setSelectedDistrict] = useState<{ cx: number; cz: number; id: string } | null>(null)

  const unlockedSet = useMemo(() => new Set(state.unlockedDistricts), [state.unlockedDistricts])
  const nextCost = useMemo(() => districtUnlockCost(state.unlockedDistricts.length + 1), [state.unlockedDistricts.length])

  const buildingCountByDistrict = useMemo(() => {
    const counts = new Map<string, number>()
    for (const b of state.placements) {
      const cx = Math.floor(b.x / CHUNK_SIZE)
      const cz = Math.floor(b.z / CHUNK_SIZE)
      const id = districtId(cx, cz)
      counts.set(id, (counts.get(id) ?? 0) + 1)
    }
    return counts
  }, [state.placements])

  const blitToCanvas = (target: HTMLCanvasElement | null, bounds: CameraViewportBounds | null, drawBorder: boolean) => {
    const offscreen = offscreenCanvasRef.current
    if (!target || !offscreen) return
    const ctx = target.getContext('2d')
    if (!ctx) return

    ctx.clearRect(0, 0, target.width, target.height)
    ctx.imageSmoothingEnabled = false
    ctx.drawImage(offscreen, 0, 0, target.width, target.height)

    if (!bounds || !drawBorder) return
    const scaleX = target.width / WORLD_SIZE
    const scaleZ = target.height / WORLD_SIZE
    const rx = Math.max(0, Math.min(WORLD_SIZE - 4, bounds.minTileX)) * scaleX
    const rz = Math.max(0, Math.min(WORLD_SIZE - 4, bounds.minTileZ)) * scaleZ
    const rw = Math.max(4, Math.min(WORLD_SIZE - bounds.minTileX, bounds.maxTileX - bounds.minTileX)) * scaleX
    const rh = Math.max(4, Math.min(WORLD_SIZE - bounds.minTileZ, bounds.maxTileZ - bounds.minTileZ)) * scaleZ

    ctx.strokeStyle = '#ffffff'
    ctx.lineWidth = target.width > WORLD_SIZE ? 2 : 1.5
    ctx.strokeRect(rx + 0.5, rz + 0.5, rw, rh)
  }

  // Redraw offscreen 128x128 base map ONLY when districts, terrain chunks, roads, or placements change.
  useEffect(() => {
    if (!offscreenCanvasRef.current && typeof document !== 'undefined') {
      const c = document.createElement('canvas')
      c.width = WORLD_SIZE
      c.height = WORLD_SIZE
      offscreenCanvasRef.current = c
    }
    const offscreen = offscreenCanvasRef.current
    if (!offscreen) return
    const ctx = offscreen.getContext('2d')
    if (!ctx) return

    // 1. Base 8x8 visual geography fill (always readable so locked sea/mountains are immediately obvious).
    for (let cz = 0; cz < CHUNKS_PER_AXIS; cz++) {
      for (let cx = 0; cx < CHUNKS_PER_AXIS; cx++) {
        const biome = getDistrictBiome(cx, cz)
        const status = getDistrictStatus(cx, cz, unlockedSet)
        ctx.fillStyle = BIOME_SKIRT_COLORS[biome].css
        ctx.globalAlpha = status === 'unlocked' ? 1 : status === 'purchasable' ? 0.78 : 0.45
        ctx.fillRect(cx * CHUNK_SIZE, cz * CHUNK_SIZE, CHUNK_SIZE, CHUNK_SIZE)
      }
    }
    ctx.globalAlpha = 1

    // 2. Loaded high-res terrain cells
    for (const chunk of terrainChunks) {
      const unlocked = unlockedSet.has(districtId(chunk.cx, chunk.cz))
      ctx.globalAlpha = unlocked ? 1 : 0.72
      for (const cell of chunk.cells) {
        ctx.fillStyle = TERRAIN_PIXEL_COLORS[cell.terrain] || '#94d381'
        ctx.fillRect(cell.x, cell.z, 1, 1)
      }
    }
    ctx.globalAlpha = 1

    // 3. Roads
    ctx.fillStyle = '#2d3540'
    for (const road of state.roads) {
      ctx.fillRect(road.x, road.z, 1, 1)
    }

    // 4. Buildings
    ctx.fillStyle = '#ffcb47'
    for (const b of state.placements) {
      ctx.fillRect(b.x, b.z, Math.max(1, b.w), Math.max(1, b.h))
    }

    blitToCanvas(visibleCanvasRef.current, lastBoundsRef.current, true)
    if (mapOpen) {
      blitToCanvas(bigMapCanvasRef.current, lastBoundsRef.current, true)
    }
  }, [mapOpen, state.placements, state.roads, terrainChunks, unlockedSet])

  // Refresh big visual map canvas whenever modal opens.
  useEffect(() => {
    if (mapOpen) {
      blitToCanvas(bigMapCanvasRef.current, lastBoundsRef.current, true)
    } else {
      setSelectedDistrict(null)
    }
  }, [mapOpen])

  useImperativeHandle(ref, () => ({
    drawViewport: (bounds: CameraViewportBounds) => {
      lastBoundsRef.current = bounds
      blitToCanvas(visibleCanvasRef.current, bounds, true)
      if (mapOpen) {
        blitToCanvas(bigMapCanvasRef.current, bounds, true)
      }
    },
  }))

  const activeSelection = selectedDistrict ?? { cx: focusCx, cz: focusCz, id: districtId(focusCx, focusCz) }
  const activeStatus = getDistrictStatus(activeSelection.cx, activeSelection.cz, unlockedSet)
  const activeBiome = getDistrictBiome(activeSelection.cx, activeSelection.cz)
  const activeCount = buildingCountByDistrict.get(activeSelection.id) ?? 0

  const handleDistrictClick = (cx: number, cz: number) => {
    const id = districtId(cx, cz)
    const status = getDistrictStatus(cx, cz, unlockedSet)
    if (status === 'unlocked') {
      setSelectedDistrict(null)
      onFlyToDistrict(cx, cz)
      onToggleMap(false)
      return
    }
    setSelectedDistrict({ cx, cz, id })
  }

  return (
    <>
      <div className="town-minimap-dock">
        <div className="town-minimap-header">
          <span className="town-minimap-tier">
            {zoomTier === 'district' ? t('town.zoomDistrict') : t('town.zoomStreet')}
          </span>
          <button
            type="button"
            className="town-minimap-expand-btn"
            aria-label={t('town.minimapExpand')}
            title={t('town.minimapExpand')}
            onClick={() => onToggleMap(true)}
          >
            <FullscreenIcon size={13} />
          </button>
        </div>
        <div className="town-minimap-canvas-frame">
          <button
            type="button"
            className="town-minimap-canvas-btn"
            aria-label={t('town.minimapTitle')}
            onClick={() => onToggleMap(true)}
          >
            <canvas
              ref={visibleCanvasRef}
              width={WORLD_SIZE}
              height={WORLD_SIZE}
              className="town-minimap-canvas"
            />
          </button>
        </div>
      </div>

      {mapOpen && (
        <div
          className="town-map-overlay"
          role="dialog"
          aria-modal="true"
          aria-label={t('town.zoomMap')}
          onClick={(e) => {
            if (e.target === e.currentTarget) onToggleMap(false)
          }}
        >
          <div className="town-map-modal">
            <div className="town-map-header">
              <div className="town-map-title-row">
                <GlobeIcon size={16} />
                <h2>{t('town.zoomMap')}</h2>
                <span className="town-map-summary">
                  {t('town.mapSummary', {
                    unlocked: state.unlockedDistricts.length,
                    total: CHUNKS_PER_AXIS * CHUNKS_PER_AXIS,
                    nextCost,
                  })}
                </span>
              </div>
              <button
                type="button"
                className="town-btn"
                aria-label={t('town.minimapClose')}
                onClick={() => onToggleMap(false)}
              >
                <CloseIcon size={14} />
              </button>
            </div>

            <div className="town-map-body">
              <div className="town-map-visual-stage">
                <canvas
                  ref={bigMapCanvasRef}
                  width={448}
                  height={448}
                  className="town-map-visual-canvas"
                />
                <div className="town-map-grid-overlay" role="grid" aria-label={t('town.zoomMap')}>
                  {Array.from({ length: CHUNKS_PER_AXIS * CHUNKS_PER_AXIS }, (_, idx) => {
                    const cx = idx % CHUNKS_PER_AXIS
                    const cz = Math.floor(idx / CHUNKS_PER_AXIS)
                    const id = districtId(cx, cz)
                    const status = getDistrictStatus(cx, cz, unlockedSet)
                    const biome = getDistrictBiome(cx, cz)
                    const isFocus = cx === focusCx && cz === focusCz
                    const isSelected = activeSelection.id === id
                    const count = buildingCountByDistrict.get(id) ?? 0

                    return (
                      <button
                        key={id}
                        type="button"
                        className={`town-district-cell ${status}${isFocus ? ' focus' : ''}${isSelected ? ' selected' : ''}`}
                        aria-label={`${t(`town.biome.${biome}`)} ${t('town.districtCoord', { cx, cz })}`}
                        onClick={() => handleDistrictClick(cx, cz)}
                      >
                        {isFocus && (
                          <span className="town-district-pin" aria-hidden="true">
                            <TargetIcon size={11} />
                          </span>
                        )}
                        {status === 'unlocked' && count > 0 && (
                          <span className="town-district-badge unlocked">{count}</span>
                        )}
                        {status === 'purchasable' && (
                          <span className="town-district-badge purchasable">{nextCost}</span>
                        )}
                      </button>
                    )
                  })}
                </div>
              </div>

              <div className="town-map-inspector">
                <div className="town-map-legend-col">
                  <span className="town-map-legend-item">
                    <Swatch color="var(--ok)" />
                    <span>{t('town.mapLegendUnlocked')}</span>
                  </span>
                  <span className="town-map-legend-item">
                    <Swatch color="var(--warn)" />
                    <span>{t('town.mapLegendPurchasable')}</span>
                  </span>
                  <span className="town-map-legend-item">
                    <Swatch color="var(--border)" />
                    <span>{t('town.mapLegendLocked')}</span>
                  </span>
                </div>

                <div className="town-map-detail-card">
                  <div className="town-map-detail-head">
                    <strong>{t(`town.biome.${activeBiome}`)}</strong>
                    <span className="town-map-detail-coord">
                      {t('town.districtCoord', { cx: activeSelection.cx, cz: activeSelection.cz })}
                    </span>
                  </div>

                  {activeStatus === 'unlocked' && (
                    <>
                      <p className="town-map-detail-desc">
                        {t('town.districtBuildings', { count: activeCount })}
                      </p>
                      <button
                        type="button"
                        className="town-btn active town-map-primary-btn"
                        onClick={() => {
                          onFlyToDistrict(activeSelection.cx, activeSelection.cz)
                          onToggleMap(false)
                        }}
                      >
                        <TargetIcon size={13} />
                        <span>{t('town.districtFlyTo')}</span>
                      </button>
                    </>
                  )}

                  {activeStatus === 'purchasable' && (
                    <>
                      <p className="town-map-detail-desc">
                        {state.balance.credits < nextCost
                          ? t('town.districtNotEnoughCredits', { cost: nextCost })
                          : t('town.districtPurchasable', { cost: nextCost })}
                      </p>
                      <button
                        type="button"
                        className="town-btn ok town-map-primary-btn"
                        disabled={busy || previewMode || state.balance.credits < nextCost}
                        onClick={() => onUnlockDistrict(activeSelection.id, activeSelection.cx, activeSelection.cz)}
                      >
                        <CoinIcon size={13} />
                        <span>{t('town.districtBuyAction', { cost: nextCost })}</span>
                      </button>
                    </>
                  )}

                  {activeStatus === 'locked' && (
                    <p className="town-map-detail-desc">
                      <LockIcon size={12} /> {t('town.districtLocked')}
                    </p>
                  )}
                </div>
              </div>
            </div>
          </div>
        </div>
      )}
    </>
  )
})

export default TownMinimap
