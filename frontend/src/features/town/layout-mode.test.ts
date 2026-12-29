import { describe, expect, it } from 'vitest'
import { buildPreviewState, FALLBACK_CATALOG, indexCatalog } from './catalog'
import {
  applyLayoutDraftToState,
  buildLayoutApplyRequest,
  draftMoveBuilding,
  draftPlaceFromInventory,
  draftStashBuilding,
  EMPTY_LAYOUT_DRAFT,
  getLayoutDraftCounts,
} from './LayoutModeBar'

describe('layout organization draft logic', () => {
  const catalogMap = indexCatalog(FALLBACK_CATALOG.items)

  it('tracks batch moves, stashes, and inventory placements and builds atomic apply request', () => {
    const base = buildPreviewState()
    let draft = EMPTY_LAYOUT_DRAFT

    // 1. Move an existing building
    draft = draftMoveBuilding(draft, base, 'preview-home-1', 50, 50, 2)
    // 2. Stash an existing building
    draft = draftStashBuilding(draft, base, 'preview-shop-1')
    // 3. Place an existing inventory item onto the map
    draft = draftPlaceFromInventory(draft, base, 'preview-stash-1', 51, 50, 1)

    expect(getLayoutDraftCounts(draft)).toEqual({ moves: 1, stashes: 1, places: 1, total: 3 })

    const projected = applyLayoutDraftToState(base, draft, catalogMap)
    expect(projected.placements.find((p) => p.id === 'preview-home-1')).toMatchObject({ x: 50, z: 50, rot: 2 })
    expect(projected.placements.find((p) => p.id === 'preview-shop-1')).toBeUndefined()
    expect(projected.inventory.some((s) => s.id === 'preview-shop-1')).toBe(true)
    expect(projected.placements.find((p) => p.id === 'preview-stash-1')).toMatchObject({ x: 51, z: 50, rot: 1 })
    expect(projected.inventory.some((s) => s.id === 'preview-stash-1')).toBe(false)

    const req = buildLayoutApplyRequest(draft, base.version, 'op-layout-1')
    expect(req).toEqual({
      operationId: 'op-layout-1',
      version: base.version,
      stashes: ['preview-shop-1'],
      moves: [{ id: 'preview-home-1', x: 50, z: 50, rot: 2 }],
      places: [{ id: 'preview-stash-1', x: 51, z: 50, rot: 1 }],
    })
  })

  it('converts a stash-then-place of a placed building into a clean move op', () => {
    const base = buildPreviewState()
    let draft = draftStashBuilding(EMPTY_LAYOUT_DRAFT, base, 'preview-shop-1')
    expect(draft.stashes).toEqual(['preview-shop-1'])

    draft = draftPlaceFromInventory(draft, base, 'preview-shop-1', 52, 52, 3)
    expect(draft.stashes).toEqual([])
    expect(draft.moves['preview-shop-1']).toEqual({ x: 52, z: 52, rot: 3 })
    expect(draft.places).toEqual({})
  })
})
