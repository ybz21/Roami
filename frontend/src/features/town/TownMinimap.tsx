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
  grass: '#4f9d5a',
  forest: '#357a47',
  water: '#2f81c7',
  sand: '#d6c08a',
  hill: '#6c8c5e',
  ramp: '#869a68',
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
  const offscreenCanvasRef = useRef<HTMLCanvasElement | null>(null)
  const lastBoundsRef = useRef<CameraViewportBounds | null>(null)
  const [selectedPurchasable, setSelectedPurchasable] = useState<{ cx: number; cz: number; id: string } | null>(null)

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

  const blitWithViewport = (bounds: CameraViewportBounds | null) => {
    const visible = visibleCanvasRef.current
    const offscreen = offscreenCanvasRef.current
    if (!visible || !offscreen) return
    const ctx = visible.getContext('2d')
    if (!ctx) return

    ctx.clearRect(0, 0, WORLD_SIZE, WORLD_SIZE)
    ctx.drawImage(offscreen, 0, 0)

    if (!bounds) return
    const rx = Math.max(0, Math.min(WORLD_SIZE - 4, bounds.minTileX))
    const rz = Math.max(0, Math.min(WORLD_SIZE - 4, bounds.minTileZ))
    const rw = Math.max(4, Math.min(WORLD_SIZE - rx, bounds.maxTileX - bounds.minTileX))
    const rh = Math.max(4, Math.min(WORLD_SIZE - rz, bounds.maxTileZ - bounds.minTileZ))

    ctx.strokeStyle = '#ffffff'
    ctx.lineWidth = 1.5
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

    // 1. Base 8x8 district biome fill
    for (let cz = 0; cz < CHUNKS_PER_AXIS; cz++) {
      for (let cx = 0; cx < CHUNKS_PER_AXIS; cx++) {
        const biome = getDistrictBiome(cx, cz)
        const status = getDistrictStatus(cx, cz, unlockedSet)
        ctx.fillStyle = BIOME_SKIRT_COLORS[biome].css
        ctx.globalAlpha = status === 'unlocked' ? 0.92 : status === 'purchasable' ? 0.52 : 0.24
        ctx.fillRect(cx * CHUNK_SIZE, cz * CHUNK_SIZE, CHUNK_SIZE, CHUNK_SIZE)
      }
    }
    ctx.globalAlpha = 1

    // 2. Loaded high-res terrain cells
    for (const chunk of terrainChunks) {
      const unlocked = unlockedSet.has(districtId(chunk.cx, chunk.cz))
      ctx.globalAlpha = unlocked ? 1 : 0.45
      for (const cell of chunk.cells) {
        ctx.fillStyle = TERRAIN_PIXEL_COLORS[cell.terrain] || '#4f9d5a'
        ctx.fillRect(cell.x, cell.z, 1, 1)
      }
    }
    ctx.globalAlpha = 1

    // 3. Roads
    ctx.fillStyle = '#c9d1d9'
    for (const road of state.roads) {
      ctx.fillRect(road.x, road.z, 1, 1)
    }

    // 4. Buildings
    ctx.fillStyle = '#f2cc60'
    for (const b of state.placements) {
      ctx.fillRect(b.x, b.z, Math.max(1, b.w), Math.max(1, b.h))
    }

    // 5. District grid & unlocked/purchasable borders
    ctx.lineWidth = 1
    for (let cz = 0; cz < CHUNKS_PER_AXIS; cz++) {
      for (let cx = 0; cx < CHUNKS_PER_AXIS; cx++) {
        const status = getDistrictStatus(cx, cz, unlockedSet)
        if (status === 'unlocked') {
          ctx.strokeStyle = 'rgba(63, 185, 80, 0.85)'
        } else if (status === 'purchasable') {
          ctx.strokeStyle = 'rgba(210, 153, 34, 0.72)'
        } else {
          ctx.strokeStyle = 'rgba(139, 148, 158, 0.18)'
        }
        ctx.strokeRect(cx * CHUNK_SIZE + 0.5, cz * CHUNK_SIZE + 0.5, CHUNK_SIZE - 1, CHUNK_SIZE - 1)
      }
    }

    blitWithViewport(lastBoundsRef.current)
  }, [state.placements, state.roads, terrainChunks, unlockedSet])

  useImperativeHandle(ref, () => ({
    drawViewport: (bounds: CameraViewportBounds) => {
      lastBoundsRef.current = bounds
      blitWithViewport(bounds)
    },
  }))

  // Clear selected purchasable if it was just unlocked.
  useEffect(() => {
    if (selectedPurchasable && unlockedSet.has(selectedPurchasable.id)) {
      setSelectedPurchasable(null)
    }
  }, [selectedPurchasable, unlockedSet])

  const handleDistrictClick = (cx: number, cz: number) => {
    const id = districtId(cx, cz)
    const status = getDistrictStatus(cx, cz, unlockedSet)
    if (status === 'unlocked') {
      setSelectedPurchasable(null)
      onFlyToDistrict(cx, cz)
      onToggleMap(false)
      return
    }
    if (status === 'purchasable') {
      setSelectedPurchasable({ cx, cz, id })
    }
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

      {mapOpen && (
        <div
          className="town-map-overlay"
          role="dialog"
          aria-modal="true"
          aria-label={t('town.zoomMap')}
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

            <div className="town-map-legend">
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
              <span className="town-map-legend-item">
                <TargetIcon size={12} />
                <span>{t('town.mapLegendFocus')}</span>
              </span>
            </div>

            <div className="town-map-grid" role="grid" aria-label={t('town.zoomMap')}>
              {Array.from({ length: CHUNKS_PER_AXIS * CHUNKS_PER_AXIS }, (_, idx) => {
                const cx = idx % CHUNKS_PER_AXIS
                const cz = Math.floor(idx / CHUNKS_PER_AXIS)
                const id = districtId(cx, cz)
                const status = getDistrictStatus(cx, cz, unlockedSet)
                const biome = getDistrictBiome(cx, cz)
                const isFocus = cx === focusCx && cz === focusCz
                const isSelected = selectedPurchasable?.id === id
                const count = buildingCountByDistrict.get(id) ?? 0

                return (
                  <button
                    key={id}
                    type="button"
                    className={`town-district-cell ${status} biome-${biome}${isFocus ? ' focus' : ''}${isSelected ? ' selected' : ''}`}
                    disabled={status === 'locked'}
                    aria-label={`${t(`town.biome.${biome}`)} ${t('town.districtCoord', { cx, cz })}`}
                    onClick={() => handleDistrictClick(cx, cz)}
                  >
                    <span className="town-district-top">
                      <span className="town-district-coord">{cx},{cz}</span>
                      {isFocus && <TargetIcon size={11} />}
                      {status === 'locked' && <LockIcon size={11} />}
                    </span>
                    <span className="town-district-biome">{t(`town.biome.${biome}`)}</span>
                    <span className="town-district-foot">
                      {status === 'unlocked' && t('town.districtBuildings', { count })}
                      {status === 'purchasable' && (
                        <span className="town-district-price">
                          <CoinIcon size={11} />
                          <span>{nextCost}</span>
                        </span>
                      )}
                      {status === 'locked' && t('town.districtLocked')}
                    </span>
                  </button>
                )
              })}
            </div>

            {selectedPurchasable && (
              <div className="town-map-action-bar">
                <div className="town-map-action-info">
                  <strong>
                    {t(`town.biome.${getDistrictBiome(selectedPurchasable.cx, selectedPurchasable.cz)}`)}
                  </strong>
                  <span>
                    {t('town.districtCoord', { cx: selectedPurchasable.cx, cz: selectedPurchasable.cz })} ·{' '}
                    {t('town.districtPurchasable', { cost: nextCost })}
                  </span>
                </div>
                <div className="town-map-action-btns">
                  <button
                    type="button"
                    className="town-btn ok"
                    disabled={busy || previewMode || state.balance.credits < nextCost}
                    onClick={() => onUnlockDistrict(selectedPurchasable.id, selectedPurchasable.cx, selectedPurchasable.cz)}
                  >
                    <CoinIcon size={14} />
                    <span>{t('town.districtBuyAction', { cost: nextCost })}</span>
                  </button>
                  <button
                    type="button"
                    className="town-btn"
                    onClick={() => setSelectedPurchasable(null)}
                  >
                    <CloseIcon size={14} />
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </>
  )
})

export default TownMinimap
