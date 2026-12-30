import { describe, expect, it } from 'vitest'
import {
  buildPreviewState,
  buildPreviewTerrainChunk,
  buildTerrainMap,
  CATEGORY_ORDER,
  demolishRefund,
  FALLBACK_CATALOG,
  filterCatalogItems,
  formatModelName,
  indexCatalog,
  isItemUnlocked,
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
      unlockLv: 2,
      credits: 90,
      compute: 0,
      reputation: 0,
      xp: 120,
      effect: '城市算力 +240 · 通信 +40 · 耗电 18',
    })
    expect(formatModelName(computeCenter!, 'zh-CN')).toBe('AI 算力中心')
    expect(formatModelName(computeCenter!, 'en-US')).toBe('AI Compute Center')
    expect(isItemUnlocked(computeCenter!, 1)).toBe(false)
    expect(isItemUnlocked(computeCenter!, 2)).toBe(true)

    const substation = map.get('energia/subestacao')
    expect(substation).toMatchObject({ unlockLv: 1, credits: 45 })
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
})
