import { message, Spin } from 'antd'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../i18n'
import { CloseIcon, InfoIcon, RotateCwIcon, WarnIcon } from '../../icons'
import { useLayout } from '../../layout'
import { useThemeMode } from '../../theme'
import { useViewState } from '../../view-state'
import {
  buyBuilding,
  demolishPlacement,
  fetchTownState,
  loadTownBootstrap,
  makeOperationId,
  placeFromInventory,
  settleTown,
  stashPlacement,
  TownApiError,
  undoTown,
  updatePlacement,
  updateRoads,
} from './api'
import {
  buildTerrainMap,
  demolishRefund,
  FALLBACK_CATALOG,
  formatModelName,
  indexCatalog,
  rotatedFootprint,
  validatePlacement,
} from './catalog'
import TownCatalogPanel, { type SidebarTab } from './TownCatalogPanel'
import TownHud from './TownHud'
import TownInspector from './TownInspector'
import { tileToWorldCenter, TownSceneController } from './town-scene'
import {
  type CameraSnapshot,
  type CatalogItem,
  type FloatingCredit,
  type RoadKind,
  type RotationQuarter,
  type StashedBuilding,
  type TerrainChunk,
  type TownState,
  type TownToolMode,
} from './types'
import './town.css'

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
  const [terrain, setTerrain] = useState<TerrainChunk | null>(null)
  const [previewMode, setPreviewMode] = useState(false)
  const [webglError, setWebglError] = useState<string | null>(null)
  const [contextLost, setContextLost] = useState(false)

  const [sidebarOpen, setSidebarOpen] = useState(true)
  const [sidebarTab, setSidebarTab] = useState<SidebarTab>('catalog')
  const [highlightProd, setHighlightProd] = useState(false)
  const [selectedBuildingId, setSelectedBuildingId] = useState<string | null>(null)
  const [hoveredTile, setHoveredTile] = useState<{ x: number; z: number } | null>(null)
  const [toolMode, setToolMode] = useState<TownToolMode>({ kind: 'inspect' })
  const [busy, setBusy] = useState(false)
  const [floatingCredits, setFloatingCredits] = useState<FloatingCredit[]>([])
  const [floatPositions, setFloatPositions] = useState<Record<string, { x: number; y: number; visible: boolean }>>({})

  const stageRef = useRef<HTMLDivElement | null>(null)
  const sceneRef = useRef<TownSceneController | null>(null)
  const stateRef = useRef<TownState | null>(null)
  const toolModeRef = useRef<TownToolMode>(toolMode)
  const floatingRef = useRef<FloatingCredit[]>(floatingCredits)
  const previewRef = useRef(previewMode)
  const cameraSnapRef = useRef(cameraSnap)

  stateRef.current = state
  toolModeRef.current = toolMode
  floatingRef.current = floatingCredits
  previewRef.current = previewMode
  cameraSnapRef.current = cameraSnap

  const catalogMap = useMemo(() => indexCatalog(catalogItems), [catalogItems])
  const terrainMap = useMemo(() => buildTerrainMap(terrain), [terrain])

  const selectedBuilding = useMemo(
    () => (state && selectedBuildingId ? state.placements.find((p) => p.id === selectedBuildingId) || null : null),
    [state, selectedBuildingId],
  )

  const refreshStateOnConflict = useCallback(async () => {
    try {
      const fresh = await fetchTownState()
      setState(fresh)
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
    (events: Array<{ credits: number; source: string; buildingId?: string }>, currentState: TownState, currentTerrain: TerrainChunk) => {
      if (reducedMotion || !events.length) return
      const prodBuildings = currentState.placements.filter((b) => catalogMap.get(b.modelId)?.prod)
      const now = Date.now()
      const created: FloatingCredit[] = events
        .filter((ev) => ev.credits > 0)
        .map((ev, idx) => {
          const target =
            (ev.buildingId && currentState.placements.find((p) => p.id === ev.buildingId))
            || prodBuildings[idx % Math.max(1, prodBuildings.length)]
            || currentState.placements[0]
          const center = target
            ? tileToWorldCenter(target.x, target.z, currentTerrain)
            : { x: 0, z: 0 }
          return {
            id: `fc-${now}-${idx}`,
            worldX: center.x,
            worldY: 3.1,
            worldZ: center.z,
            text: `+${ev.credits}`,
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
    [catalogMap, reducedMotion],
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
        setTerrain(boot.terrain)
        setPreviewMode(boot.previewMode)
        setLoading(false)

        if (!boot.previewMode) {
          try {
            const settled = await settleTown(controller.signal, boot.state.version)
            if (!active) return
            const nextState = settled.state || boot.state
            if (settled.state) setState(settled.state)
            if (settled.deltaCredits > 0) {
              message.success(tRef.current('town.settleToast', { credits: settled.deltaCredits }))
              triggerFloatingPopupsRef.current(settled.events || [], nextState, boot.terrain)
            } else if (settled.deltaCompute > 0) {
              message.success(tRef.current('town.settleCompute', { compute: settled.deltaCompute }))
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
    }
  }, [])

  const executeTileClick = useCallback(
    async (gx: number, gz: number) => {
      const curState = stateRef.current
      const mode = toolModeRef.current
      if (!curState) return

      if (mode.kind === 'inspect') {
        setSelectedBuildingId(null)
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
              ? { version: curState.version, remove: [{ x: gx, z: gz }] }
              : { version: curState.version, add: [{ x: gx, z: gz, kind: mode.roadAction }] },
          )
          setState(nextState)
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
        if (curState.balance.credits < item.credits || curState.balance.compute < item.compute) {
          message.warning(t('town.errInsufficientFunds'))
          return
        }
        const check = validatePlacement({ item, x: gx, z: gz, rot: mode.rot, terrainMap, state: curState })
        if (!check.valid) {
          message.warning(t('town.errInvalidPlacement'))
          return
        }
        setBusy(true)
        try {
          const nextState = await buyBuilding({
            operationId: makeOperationId(),
            version: curState.version,
            modelId: item.modelId,
            x: gx,
            z: gz,
            rot: mode.rot,
          })
          setState(nextState)
          message.success(t('town.okBuilt', { name: formatModelName(item, locale) }))
        } catch (err) {
          handleApiError(err)
        } finally {
          setBusy(false)
        }
        return
      }

      if (mode.kind === 'relocate') {
        const building = curState.placements.find((p) => p.id === mode.buildingId)
        const item = building ? catalogMap.get(building.modelId) : undefined
        if (!building || !item) return
        const check = validatePlacement({
          item,
          x: gx,
          z: gz,
          rot: mode.rot,
          terrainMap,
          state: curState,
          ignoreBuildingId: building.id,
        })
        if (!check.valid) {
          message.warning(t('town.errInvalidPlacement'))
          return
        }
        setBusy(true)
        try {
          const nextState = await updatePlacement(building.id, {
            version: curState.version,
            x: gx,
            z: gz,
            rot: mode.rot,
          })
          setState(nextState)
          setToolMode({ kind: 'inspect' })
          setSelectedBuildingId(building.id)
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
        const check = validatePlacement({ item, x: gx, z: gz, rot: mode.rot, terrainMap, state: curState })
        if (!check.valid) {
          message.warning(t('town.errInvalidPlacement'))
          return
        }
        setBusy(true)
        try {
          const nextState = await placeFromInventory(mode.stashId, {
            version: curState.version,
            x: gx,
            z: gz,
            rot: mode.rot,
          })
          setState(nextState)
          setToolMode({ kind: 'inspect' })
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
            }
          },
          onClickTile: (gx, gz) => {
            void executeTileClickRef.current(gx, gz)
          },
          onHoverTile: (gx, gz) => {
            setHoveredTile(gx !== null && gz !== null ? { x: gx, z: gz } : null)
          },
          onContextLost: () => setContextLost(true),
          onContextRestored: () => {
            setContextLost(false)
            message.success(t('town.webglRestored'))
          },
          onFrame: () => {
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
  }, [loading, setCameraSnap, t]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    sceneRef.current?.setThemeMode(themeMode)
  }, [themeMode])

  useEffect(() => {
    sceneRef.current?.setCatalog(catalogItems)
  }, [catalogItems, loading])

  useEffect(() => {
    if (terrain) sceneRef.current?.setTerrain(terrain)
  }, [terrain, loading])

  useEffect(() => {
    if (!state || !sceneRef.current) return
    sceneRef.current.setRoads(state.roads)
    sceneRef.current.setPlacements(state.placements)
  }, [state, loading])

  useEffect(() => {
    sceneRef.current?.setSelectedBuilding(selectedBuildingId)
    sceneRef.current?.setPickBuildings(toolMode.kind === 'inspect')
  }, [selectedBuildingId, toolMode.kind])

  useEffect(() => {
    sceneRef.current?.setHighlightProduction(highlightProd)
  }, [highlightProd])

  // Sync placement footprint ghost preview.
  useEffect(() => {
    const scene = sceneRef.current
    if (!scene || !state || !hoveredTile) {
      scene?.setGhostPreview(null)
      return
    }
    if (toolMode.kind === 'place' || toolMode.kind === 'placeInventory') {
      const item = catalogMap.get(toolMode.modelId)
      if (!item) {
        scene.setGhostPreview(null)
        return
      }
      const check = validatePlacement({
        item,
        x: hoveredTile.x,
        z: hoveredTile.z,
        rot: toolMode.rot,
        terrainMap,
        state,
      })
      scene.setGhostPreview({
        x: hoveredTile.x,
        z: hoveredTile.z,
        w: item.w,
        h: item.h,
        rot: toolMode.rot,
        valid: check.valid,
      })
      return
    }
    if (toolMode.kind === 'relocate') {
      const b = state.placements.find((p) => p.id === toolMode.buildingId)
      const item = b ? catalogMap.get(b.modelId) : undefined
      if (!b || !item) {
        scene.setGhostPreview(null)
        return
      }
      const check = validatePlacement({
        item,
        x: hoveredTile.x,
        z: hoveredTile.z,
        rot: toolMode.rot,
        terrainMap,
        state,
        ignoreBuildingId: b.id,
      })
      scene.setGhostPreview({
        x: hoveredTile.x,
        z: hoveredTile.z,
        w: item.w,
        h: item.h,
        rot: toolMode.rot,
        valid: check.valid,
      })
      return
    }
    scene.setGhostPreview(null)
  }, [catalogMap, hoveredTile, state, terrainMap, toolMode])

  const rotateActiveTool = useCallback(() => {
    setToolMode((prev) => {
      if (prev.kind === 'place' || prev.kind === 'relocate' || prev.kind === 'placeInventory') {
        const nextRot = ((prev.rot + 1) % 4) as RotationQuarter
        return { ...prev, rot: nextRot }
      }
      return prev
    })
  }, [])

  // Keyboard shortcuts: R to rotate 90°, Escape to cancel active tool. Ignored while typing/IME.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.isComposing || isTypingTarget(e.target) || isTypingTarget(document.activeElement)) return
      if (e.metaKey || e.ctrlKey || e.altKey) return
      if (e.key === 'r' || e.key === 'R') {
        if (toolModeRef.current.kind === 'place' || toolModeRef.current.kind === 'relocate' || toolModeRef.current.kind === 'placeInventory') {
          e.preventDefault()
          rotateActiveTool()
        }
      } else if (e.key === 'Escape') {
        if (toolModeRef.current.kind !== 'inspect') {
          e.preventDefault()
          setToolMode({ kind: 'inspect' })
        } else if (selectedBuildingId) {
          setSelectedBuildingId(null)
        }
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [rotateActiveTool, selectedBuildingId])

  const handleUndo = async () => {
    if (!state || previewMode || busy) return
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
    if (!state || !selectedBuilding || previewMode || busy) return
    const nextRot = ((selectedBuilding.rot + 1) % 4) as RotationQuarter
    setBusy(true)
    try {
      const next = await updatePlacement(selectedBuilding.id, { version: state.version, rot: nextRot })
      setState(next)
      const item = catalogMap.get(selectedBuilding.modelId)
      message.success(t('town.rotatedOk', { name: selectedBuilding.label || (item ? formatModelName(item, locale) : selectedBuilding.modelId) }))
    } catch (err) {
      handleApiError(err)
    } finally {
      setBusy(false)
    }
  }

  const handleStashSelected = async () => {
    if (!state || !selectedBuilding || previewMode || busy) return
    const item = catalogMap.get(selectedBuilding.modelId)
    const name = selectedBuilding.label || (item ? formatModelName(item, locale) : selectedBuilding.modelId)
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
    if (!state || !selectedBuilding || previewMode || busy) return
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

  const handleDemolishSelected = async () => {
    if (!state || !selectedBuilding || previewMode || busy) return
    const item = catalogMap.get(selectedBuilding.modelId)
    const name = selectedBuilding.label || (item ? formatModelName(item, locale) : selectedBuilding.modelId)
    const refund = demolishRefund(selectedBuilding.investedCredits)
    setBusy(true)
    try {
      const next = await demolishPlacement(selectedBuilding.id, state.version)
      setState(next)
      setSelectedBuildingId(null)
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

  if (!state) {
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
      const b = state.placements.find((p) => p.id === toolMode.buildingId)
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
    <div className="town-root">
      <TownHud
        state={state}
        highlightProd={highlightProd}
        onToggleHighlightProd={() => setHighlightProd((v) => !v)}
        onUndo={() => void handleUndo()}
        canUndo={Boolean(state.canUndo)}
        busy={busy}
        previewMode={previewMode}
        catalogOpen={sidebarOpen}
        onToggleCatalog={() => setSidebarOpen((v) => !v)}
        onOpenInventory={() => {
          setSidebarOpen(true)
          setSidebarTab('inventory')
        }}
      />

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

      <div className="town-body">
        <div className="town-stage-wrap" ref={stageRef}>
          <div className="town-stage-status">
            <span className="town-stage-pill">{t('town.chunkLabel')}</span>
            {hoveredCell && (
              <span className="town-stage-pill">
                {t('town.tileSelected', {
                  x: hoveredCell.x,
                  z: hoveredCell.z,
                  terrain: t(`town.terrain.${hoveredCell.terrain}`),
                })}
              </span>
            )}
          </div>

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

          {renderModeBanner()}

          {toolMode.kind === 'inspect' && selectedBuilding && (
            <TownInspector
              building={selectedBuilding}
              item={catalogMap.get(selectedBuilding.modelId)}
              busy={busy}
              previewMode={previewMode}
              onRelocate={() =>
                setToolMode({ kind: 'relocate', buildingId: selectedBuilding.id, rot: selectedBuilding.rot })
              }
              onRotate={() => void handleRotateSelected()}
              onStash={() => void handleStashSelected()}
              onToggleLock={() => void handleToggleLockSelected()}
              onDemolish={() => void handleDemolishSelected()}
              onClose={() => setSelectedBuildingId(null)}
            />
          )}
        </div>

        {sidebarOpen && (
          <TownCatalogPanel
            tab={sidebarTab}
            onTabChange={setSidebarTab}
            items={catalogItems}
            catalogMap={catalogMap}
            inventory={state.inventory}
            cityLevel={state.cityLevel}
            toolMode={toolMode}
            previewMode={previewMode}
            onSelectCatalogItem={(item) => {
              setSelectedBuildingId(null)
              setToolMode((prev) =>
                prev.kind === 'place' && prev.modelId === item.modelId
                  ? { kind: 'inspect' }
                  : { kind: 'place', modelId: item.modelId, rot: 0 },
              )
            }}
            onSelectInventoryItem={(stash: StashedBuilding) => {
              setSelectedBuildingId(null)
              setToolMode({ kind: 'placeInventory', stashId: stash.id, modelId: stash.modelId, rot: 0 })
            }}
            onSelectRoadAction={(roadAction) => {
              setSelectedBuildingId(null)
              setToolMode((prev) =>
                prev.kind === 'road' && prev.roadAction === roadAction
                  ? { kind: 'inspect' }
                  : { kind: 'road', roadAction },
              )
            }}
          />
        )}
      </div>
    </div>
  )
}
