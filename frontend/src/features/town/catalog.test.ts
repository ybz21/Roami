import { describe, expect, it } from 'vitest'
import {
  KIT_UNIFORM_SCALE,
  computePrototypePlacementY,
  getModelScaleBounds,
  isFlushGroundTileModel,
} from './model-loader'
import {
  buildPreviewState,
  buildPreviewTerrainChunk,
  buildTerrainMap,
  CATEGORY_ORDER,
  computePropSlotFromLocal,
  demolishRefund,
  FALLBACK_CATALOG,
  filterCatalogItems,
  formatModelName,
  getEvolutionStageLabel,
  getPropSlotOffset,
  indexCatalog,
  isItemUnlocked,
  isPropModel,
  resolveEvolutionModelId,
  rotatedFootprint,
  validatePlacement,
} from './catalog'

describe('town catalog and placement rules', () => {
  it('loads all 209 items across 18 categories including AI Compute Center and Skyport Transit Hub', () => {
    expect(FALLBACK_CATALOG.items).toHaveLength(209)
    const cats = new Set(FALLBACK_CATALOG.items.map((item) => item.category))
    expect(cats.size).toBe(18)
    for (const cat of CATEGORY_ORDER) {
      expect(cats.has(cat)).toBe(true)
    }

    const map = indexCatalog(FALLBACK_CATALOG.items)
    const computeCenter = map.get('energia/compute_center')
    expect(computeCenter).toBeDefined()
    expect(computeCenter).toMatchObject({
      modelId: 'energia/compute_center',
      category: 'energia',
      nameZh: 'AI 算力中心',
      footprint: '2×2',
      w: 2,
      h: 2,
      terrain: 'grass / forest',
      unlockLv: 1,
      credits: 80,
      compute: 0,
      reputation: 0,
      xp: 120,
      effect: '城市算力 +200（升阶 500/1100）· 通信 +40 · 耗电 18',
    })
    expect(formatModelName(computeCenter!, 'zh-CN')).toBe('AI 算力中心')
    expect(formatModelName(computeCenter!, 'en-US')).toBe('AI Compute Center')
    expect(isItemUnlocked(computeCenter!, 1)).toBe(true)

    const substation = map.get('energia/subestacao')
    expect(substation).toMatchObject({ nameZh: '社区发电站', unlockLv: 1, credits: 45 })
    expect(formatModelName(substation!, 'zh-CN')).toBe('社区发电站')
    expect(formatModelName(substation!, 'en-US')).toBe('Community Power Station')
    expect(isItemUnlocked(substation!, 1)).toBe(true)

    const well = map.get('agua/poco_artesiano')
    expect(well).toMatchObject({ unlockLv: 1, credits: 40 })
    expect(isItemUnlocked(well!, 1)).toBe(true)

    const cellTower = map.get('energia/torre_celular')
    expect(cellTower).toMatchObject({ unlockLv: 1, credits: 50 })
    expect(isItemUnlocked(cellTower!, 1)).toBe(true)

    const skyport = indexCatalog(FALLBACK_CATALOG.items).get('transporte/skyport_hub')
    expect(skyport).toBeDefined()
    expect(skyport).toMatchObject({
      modelId: 'transporte/skyport_hub',
      category: 'transporte',
      nameZh: '低空起降枢纽站',
      w: 2,
      h: 2,
      terrain: 'grass / forest',
      unlockLv: 6,
      credits: 420,
      compute: 80,
      reputation: 40,
      xp: 160,
    })
    expect(formatModelName(skyport!, 'zh-CN')).toBe('低空起降枢纽站')
    expect(formatModelName(skyport!, 'en-US')).toBe('Skyport Transit Hub')
    expect(isItemUnlocked(skyport!, 5)).toBe(false)
    expect(isItemUnlocked(skyport!, 6)).toBe(true)
  })

  it('filters catalog by category, query, unlock level, and production flag', () => {
    const lv1Unlocked = filterCatalogItems(FALLBACK_CATALOG.items, { scope: 'unlocked', cityLevel: 1 })
    expect(lv1Unlocked.length).toBeGreaterThan(0)
    expect(lv1Unlocked.every((item) => item.unlockLv <= 1)).toBe(true)

    const prodItems = filterCatalogItems(FALLBACK_CATALOG.items, { scope: 'prod', cityLevel: 20 })
    expect(prodItems.length).toBe(8)
    expect(prodItems.every((item) => item.prod)).toBe(true)

    const pierMatches = filterCatalogItems(FALLBACK_CATALOG.items, { category: 'beira_rio', query: 'trapiche', cityLevel: 20 })
    expect(pierMatches).toHaveLength(1)
    expect(pierMatches[0].modelId).toBe('beira_rio/trapiche')
  })

  it('computes rotated footprints and 50% demolish refunds', () => {
    expect(rotatedFootprint(2, 3, 0)).toEqual({ w: 2, h: 3 })
    expect(rotatedFootprint(2, 3, 1)).toEqual({ w: 3, h: 2 })
    expect(rotatedFootprint(2, 3, 2)).toEqual({ w: 2, h: 3 })
    expect(rotatedFootprint(2, 3, 3)).toEqual({ w: 3, h: 2 })

    expect(demolishRefund(45)).toBe(22)
    expect(demolishRefund(100)).toBe(50)
    expect(demolishRefund(0)).toBe(0)
  })

  it('validates terrain whitelists, adjacency, occupancy, and free relocation', () => {
    const chunk = buildPreviewTerrainChunk()
    const terrainMap = buildTerrainMap(chunk)
    const state = buildPreviewState()
    const map = indexCatalog(FALLBACK_CATALOG.items)

    const house = map.get('residencial/casa_simples')!
    const pier = map.get('beira_rio/trapiche')!
    const wind = map.get('energia/parque_eolico')!

    expect(isItemUnlocked(house, 1)).toBe(true)

    // Valid grass tile inside unlocked chunk_3_3 (origin 48, 48).
    expect(validatePlacement({ item: house, x: 52, z: 52, rot: 0, terrainMap, state })).toEqual({ valid: true })

    // Locked district outside chunk_3_3.
    expect(validatePlacement({ item: house, x: 10, z: 10, rot: 0, terrainMap, state })).toEqual({
      valid: false,
      reason: 'locked_district',
    })

    // Occupied by preview-hq-1 at (53, 53).
    expect(validatePlacement({ item: house, x: 53, z: 53, rot: 0, terrainMap, state })).toEqual({
      valid: false,
      reason: 'occupied',
    })

    // Relocating the same building onto its own tile passes when ignored.
    expect(
      validatePlacement({ item: house, x: 53, z: 53, rot: 0, terrainMap, state, ignoreBuildingId: 'preview-hq-1' }),
    ).toEqual({ valid: true })

    // House cannot be built on water (lake center at 61, 61).
    expect(validatePlacement({ item: house, x: 61, z: 61, rot: 0, terrainMap, state })).toEqual({
      valid: false,
      reason: 'terrain',
    })

    // Pier on deep water without adjacent land fails adjacency.
    expect(validatePlacement({ item: pier, x: 62, z: 62, rot: 0, terrainMap, state })).toEqual({
      valid: false,
      reason: 'adjacency',
    })

    // Hill whitelist item allowed on hill tile (48, 48).
    expect(validatePlacement({ item: wind, x: 48, z: 48, rot: 0, terrainMap, state })).toEqual({ valid: true })
  })

  it('computes 4-slot corner offsets and validates street prop overlays on roads and corners', () => {
    expect(isPropModel('mobiliario/hidrante')).toBe(true)
    expect(isPropModel('residencial/casa_simples')).toBe(false)

    expect(getPropSlotOffset(0)).toEqual({ dx: -0.32, dz: -0.32 })
    expect(getPropSlotOffset(1)).toEqual({ dx: 0.32, dz: -0.32 })
    expect(getPropSlotOffset(2)).toEqual({ dx: -0.32, dz: 0.32 })
    expect(getPropSlotOffset(3)).toEqual({ dx: 0.32, dz: 0.32 })

    expect(computePropSlotFromLocal(0.2, 0.2)).toBe(0)
    expect(computePropSlotFromLocal(0.8, 0.2)).toBe(1)
    expect(computePropSlotFromLocal(0.2, 0.8)).toBe(2)
    expect(computePropSlotFromLocal(0.8, 0.8)).toBe(3)

    const chunk = buildPreviewTerrainChunk()
    const terrainMap = buildTerrainMap(chunk)
    const state = buildPreviewState()
    const map = indexCatalog(FALLBACK_CATALOG.items)
    const hydrant = map.get('mobiliario/hidrante')!
    const house = map.get('residencial/casa_simples')!

    // Allowed on a road tile (originX + 7 = 55, originZ + 7 = 55).
    const road = state.roads[0]
    expect(validatePlacement({ item: hydrant, x: road.x, z: road.z, rot: 0, slot: 0, terrainMap, state })).toEqual({
      valid: true,
    })

    // Blocked inside solid building footprint (preview-hq-1 at 53, 53).
    expect(validatePlacement({ item: hydrant, x: 53, z: 53, rot: 0, slot: 0, terrainMap, state })).toEqual({
      valid: false,
      reason: 'occupied',
    })

    // 4 props can coexist on slots 0..3 of the same road tile, duplicate slot fails, and house on prop tile fails.
    const stateWithProps = {
      ...state,
      placements: [
        ...state.placements,
        { id: 'p0', x: road.x, z: road.z, w: 1, h: 1, modelId: 'mobiliario/hidrante', tier: 1, rot: 0 as const, slot: 0 as const, investedCredits: 5, builtAt: 0 },
        { id: 'p1', x: road.x, z: road.z, w: 1, h: 1, modelId: 'mobiliario/poste_luz', tier: 1, rot: 0 as const, slot: 1 as const, investedCredits: 5, builtAt: 0 },
        { id: 'p2', x: 52, z: 52, w: 1, h: 1, modelId: 'mobiliario/banco_praca', tier: 1, rot: 0 as const, slot: 2 as const, investedCredits: 5, builtAt: 0 },
      ],
    }
    expect(validatePlacement({ item: hydrant, x: road.x, z: road.z, rot: 0, slot: 0, terrainMap, state: stateWithProps })).toEqual({
      valid: false,
      reason: 'occupied',
    })
    expect(validatePlacement({ item: hydrant, x: road.x, z: road.z, rot: 0, slot: 2, terrainMap, state: stateWithProps })).toEqual({
      valid: true,
    })
    expect(validatePlacement({ item: house, x: 52, z: 52, rot: 0, terrainMap, state: stateWithProps })).toEqual({
      valid: false,
      reason: 'occupied',
    })
  })

  it('enforces unified physical kit scale and underground dirt-skirt sinking across ground tiles and props', () => {
    expect(KIT_UNIFORM_SCALE).toBe(0.5)
    expect(isFlushGroundTileModel('ruas/calcada')).toBe(true)
    expect(isFlushGroundTileModel('terreno/grama')).toBe(true)
    expect(isFlushGroundTileModel('residencial/casa_simples_a')).toBe(false)

    expect(computePrototypePlacementY('ruas/calcada', -0.3, 0.073, 0.5)).toBe(0.004)
    expect(computePrototypePlacementY('terreno/grama', -0.3, 0.0, 0.5)).toBe(0.004)
    expect(computePrototypePlacementY('residencial/casa_simples_a', 0.0, 1.8, 0.43)).toBe(0)
    expect(computePrototypePlacementY('mobiliario/hidrante', 0.02, 0.8, 0.3)).toBeCloseTo(-0.006, 6)

    // Seamless full span for flush tiles vs 0.96 lot clamp for buildings/props.
    expect(getModelScaleBounds('ruas/calcada', 1.0, 1)).toEqual({
      maxSpan: 1.0,
      maxHeight: Number.POSITIVE_INFINITY,
      maxScale: 0.5,
    })
    expect(getModelScaleBounds('industrial/canteiro_obras_grande', 2.0, 1)).toEqual({
      maxSpan: 1.92,
      maxHeight: Number.POSITIVE_INFINITY,
      maxScale: 0.5,
    })
  })

  it('resolves Tier 1->2->3 in-place evolution modelIds and stage labels for all 4 core utilities', () => {
    // Power evolution line (2x2 footprint preserved across all tiers)
    expect(resolveEvolutionModelId('energia/subestacao', 0)).toBe('energia/subestacao')
    expect(resolveEvolutionModelId('energia/subestacao', 1)).toBe('energia/subestacao')
    expect(resolveEvolutionModelId('energia/subestacao', 2)).toBe('energia/estacao_gas')
    expect(resolveEvolutionModelId('energia/subestacao', 3)).toBe('energia/parque_eolico')
    expect(resolveEvolutionModelId('energia/subestacao', 5)).toBe('energia/parque_eolico')
    expect(getEvolutionStageLabel('energia/subestacao', 1)).toEqual({ zh: '社区发电站', en: 'Community Power Station' })
    expect(getEvolutionStageLabel('energia/subestacao', 2)).toEqual({ zh: '清洁燃气电站', en: 'Clean Gas Power Plant' })
    expect(getEvolutionStageLabel('energia/subestacao', 3)).toEqual({ zh: '山脊风力清洁电站', en: 'Clean Wind Power Farm' })

    // Water evolution line (1x1 footprint preserved across all tiers)
    expect(resolveEvolutionModelId('agua/poco_artesiano', 1)).toBe('agua/poco_artesiano')
    expect(resolveEvolutionModelId('agua/poco_artesiano', 2)).toBe('agua/caixa_dagua')
    expect(resolveEvolutionModelId('agua/poco_artesiano', 3)).toBe('agua/estacao_filtragem')
    expect(getEvolutionStageLabel('agua/poco_artesiano', 1)).toEqual({ zh: '深层自流井', en: 'Artesian Well' })
    expect(getEvolutionStageLabel('agua/poco_artesiano', 2)).toEqual({ zh: '高架圆柱水塔', en: 'Elevated Water Tower' })
    expect(getEvolutionStageLabel('agua/poco_artesiano', 3)).toEqual({ zh: '现代净水过滤站', en: 'Water Filtration Plant' })

    // Procedural Compute & Comms evolution lines keep base modelId while providing stage labels
    expect(resolveEvolutionModelId('energia/compute_center', 2)).toBe('energia/compute_center')
    expect(resolveEvolutionModelId('energia/compute_center', 3)).toBe('energia/compute_center')
    expect(getEvolutionStageLabel('energia/compute_center', 1)?.zh).toBe('社区算力节点')
    expect(getEvolutionStageLabel('energia/compute_center', 2)?.zh).toBe('AI 超算中心')
    expect(getEvolutionStageLabel('energia/compute_center', 3)?.zh).toBe('未来量子算力枢纽')

    expect(resolveEvolutionModelId('energia/torre_celular', 2)).toBe('energia/torre_celular')
    expect(resolveEvolutionModelId('energia/torre_celular', 3)).toBe('energia/torre_celular')
    expect(getEvolutionStageLabel('energia/torre_celular', 1)?.zh).toBe('街区通信塔')
    expect(getEvolutionStageLabel('energia/torre_celular', 2)?.zh).toBe('6G 边缘通信塔')
    expect(getEvolutionStageLabel('energia/torre_celular', 3)?.zh).toBe('全域低空光联枢纽')

    // Non-evolving buildings return unchanged modelId and null label
    expect(resolveEvolutionModelId('residencial/casa_simples', 3)).toBe('residencial/casa_simples')
    expect(getEvolutionStageLabel('residencial/casa_simples', 2)).toBeNull()
  })
})
