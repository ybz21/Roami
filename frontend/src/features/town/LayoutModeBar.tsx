import { useI18n } from '../../i18n'
import { AppsIcon, CheckIcon, CloseIcon } from '../../icons'
import { rotatedFootprint } from './catalog'
import type {
  BuildingInstance,
  CatalogItem,
  LayoutApplyRequest,
  RotationQuarter,
  StashedBuilding,
  TownState,
} from './types'

export interface LayoutDraftPosition {
  x: number
  z: number
  rot: RotationQuarter
}

export interface LayoutDraft {
  /** Placed buildings (originally in baseState.placements) moved/rotated in draft. */
  moves: Record<string, LayoutDraftPosition>
  /** Placed building IDs (originally in baseState.placements) stashed into draft inventory. */
  stashes: string[]
  /** Inventory items (originally in baseState.inventory) placed onto the map in draft. */
  places: Record<string, LayoutDraftPosition>
}

export const EMPTY_LAYOUT_DRAFT: LayoutDraft = {
  moves: {},
  stashes: [],
  places: {},
}

export function getLayoutDraftCounts(draft: LayoutDraft): {
  moves: number
  stashes: number
  places: number
  total: number
} {
  const moves = Object.keys(draft.moves).length
  const stashes = draft.stashes.length
  const places = Object.keys(draft.places).length
  return { moves, stashes, places, total: moves + stashes + places }
}

export function hasLayoutDraftChanges(draft: LayoutDraft): boolean {
  return getLayoutDraftCounts(draft).total > 0
}

export function draftMoveBuilding(
  draft: LayoutDraft,
  baseState: TownState,
  buildingId: string,
  x: number,
  z: number,
  rot: RotationQuarter,
): LayoutDraft {
  const isFromInventory = baseState.inventory.some((s) => s.id === buildingId)
  if (isFromInventory) {
    return {
      ...draft,
      places: {
        ...draft.places,
        [buildingId]: { x, z, rot },
      },
    }
  }
  const orig = baseState.placements.find((p) => p.id === buildingId)
  const nextStashes = draft.stashes.filter((id) => id !== buildingId)
  const nextMoves = { ...draft.moves }
  if (orig && orig.x === x && orig.z === z && orig.rot === rot) {
    delete nextMoves[buildingId]
  } else {
    nextMoves[buildingId] = { x, z, rot }
  }
  return {
    ...draft,
    stashes: nextStashes,
    moves: nextMoves,
  }
}

export function draftStashBuilding(
  draft: LayoutDraft,
  baseState: TownState,
  buildingId: string,
): LayoutDraft {
  const isFromInventory = baseState.inventory.some((s) => s.id === buildingId)
  if (isFromInventory) {
    const nextPlaces = { ...draft.places }
    delete nextPlaces[buildingId]
    return {
      ...draft,
      places: nextPlaces,
    }
  }
  const nextMoves = { ...draft.moves }
  delete nextMoves[buildingId]
  const nextStashes = draft.stashes.includes(buildingId)
    ? draft.stashes
    : [...draft.stashes, buildingId]
  return {
    ...draft,
    moves: nextMoves,
    stashes: nextStashes,
  }
}

export function draftPlaceFromInventory(
  draft: LayoutDraft,
  baseState: TownState,
  stashId: string,
  x: number,
  z: number,
  rot: RotationQuarter,
): LayoutDraft {
  // If this building was originally placed on the map and stashed during this draft, convert to a clean move.
  if (draft.stashes.includes(stashId)) {
    return draftMoveBuilding(draft, baseState, stashId, x, z, rot)
  }
  return {
    ...draft,
    places: {
      ...draft.places,
      [stashId]: { x, z, rot },
    },
  }
}

/** Projects a LayoutDraft onto baseState so 3D rendering, minimap, and validation reflect live edits. */
export function applyLayoutDraftToState(
  baseState: TownState,
  draft: LayoutDraft,
  catalogMap: ReadonlyMap<string, CatalogItem>,
): TownState {
  if (!hasLayoutDraftChanges(draft)) return baseState

  const stashSet = new Set(draft.stashes)
  const nextPlacements: BuildingInstance[] = []
  const nextInventory: StashedBuilding[] = []

  for (const b of baseState.placements) {
    if (stashSet.has(b.id)) {
      nextInventory.push({
        id: b.id,
        modelId: b.modelId,
        tier: b.tier,
        investedCredits: b.investedCredits,
        label: b.label,
      })
      continue
    }
    const mv = draft.moves[b.id]
    if (mv) {
      const item = catalogMap.get(b.modelId)
      const baseW = item?.w ?? b.w
      const baseH = item?.h ?? b.h
      const size = rotatedFootprint(baseW, baseH, mv.rot)
      nextPlacements.push({
        ...b,
        x: mv.x,
        z: mv.z,
        rot: mv.rot,
        w: size.w,
        h: size.h,
      })
    } else {
      nextPlacements.push(b)
    }
  }

  for (const st of baseState.inventory) {
    const pl = draft.places[st.id]
    if (pl) {
      const item = catalogMap.get(st.modelId)
      const baseW = item?.w ?? 1
      const baseH = item?.h ?? 1
      const size = rotatedFootprint(baseW, baseH, pl.rot)
      nextPlacements.push({
        id: st.id,
        x: pl.x,
        z: pl.z,
        w: size.w,
        h: size.h,
        modelId: st.modelId,
        tier: st.tier,
        rot: pl.rot,
        locked: false,
        investedCredits: st.investedCredits,
        label: st.label,
        builtAt: st.builtAt ?? st.stashedAt ?? Date.now(),
      })
    } else {
      nextInventory.push(st)
    }
  }

  return {
    ...baseState,
    placements: nextPlacements,
    inventory: nextInventory,
  }
}

export function buildLayoutApplyRequest(
  draft: LayoutDraft,
  version: number,
  operationId: string,
): LayoutApplyRequest {
  const moves = Object.entries(draft.moves).map(([id, pos]) => ({
    id,
    x: pos.x,
    z: pos.z,
    rot: pos.rot,
  }))
  const places = Object.entries(draft.places).map(([id, pos]) => ({
    id,
    x: pos.x,
    z: pos.z,
    rot: pos.rot,
  }))
  return {
    operationId,
    version,
    ...(draft.stashes.length > 0 ? { stashes: [...draft.stashes] } : {}),
    ...(moves.length > 0 ? { moves } : {}),
    ...(places.length > 0 ? { places } : {}),
  }
}

export interface LayoutModeBarProps {
  draft: LayoutDraft
  busy: boolean
  previewMode: boolean
  onApply: () => void
  onDiscard: () => void
}

export default function LayoutModeBar({
  draft,
  busy,
  previewMode,
  onApply,
  onDiscard,
}: LayoutModeBarProps) {
  const { t } = useI18n()
  const counts = getLayoutDraftCounts(draft)

  return (
    <div className="town-layout-bar" role="region" aria-label={t('town.layoutBadge')}>
      <div className="town-layout-meta">
        <span className="town-layout-badge">
          <AppsIcon size={13} />
          <span>{t('town.layoutBadge')}</span>
        </span>
        <span className="town-layout-counts">
          {counts.total > 0
            ? t('town.layoutSummary', {
                moves: counts.moves,
                stashes: counts.stashes,
                places: counts.places,
              })
            : t('town.layoutHint')}
        </span>
      </div>

      <div className="town-layout-actions">
        <button
          type="button"
          className="town-btn ok"
          disabled={busy || previewMode || counts.total === 0}
          onClick={onApply}
        >
          <CheckIcon size={14} />
          <span>{t('town.layoutApply')}</span>
        </button>
        <button
          type="button"
          className="town-btn danger"
          disabled={busy}
          onClick={onDiscard}
        >
          <CloseIcon size={14} />
          <span>{t('town.layoutDiscard')}</span>
        </button>
      </div>
    </div>
  )
}
