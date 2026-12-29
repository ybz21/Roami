import { useI18n } from '../../i18n'
import {
  BoxIcon,
  CloseIcon,
  LockIcon,
  MoveIcon,
  RotateCwIcon,
  TrashIcon,
  UnlockIcon,
} from '../../icons'
import type { OverviewItem } from '../../session-overview'
import type {
  BuildingBindingTargetKind,
  ReadonlyProjectSummary,
  ReadonlySwarmSummary,
} from './api'
import { demolishRefund, formatModelName, rotatedFootprint } from './catalog'
import { BuildingEntityProjection } from './EntityProjectionPanel'
import type { BuildingInstance, CatalogItem, TownState } from './types'

export interface TownInspectorProps {
  building: BuildingInstance
  item: CatalogItem | undefined
  state?: TownState
  projects?: ReadonlyProjectSummary[]
  swarms?: ReadonlySwarmSummary[]
  sessions?: OverviewItem[]
  busy: boolean
  previewMode: boolean
  onRelocate: () => void
  onRotate: () => void
  onStash: () => void
  onToggleLock: () => void
  onDemolish: () => void
  onBindBuilding?: (
    buildingId: string,
    targetKind: BuildingBindingTargetKind,
    targetId: string,
  ) => Promise<void> | void
  onNavigate?: (hash: string) => void
  onClose: () => void
}

export default function TownInspector({
  building,
  item,
  state,
  projects = [],
  swarms = [],
  sessions = [],
  busy,
  previewMode,
  onRelocate,
  onRotate,
  onStash,
  onToggleLock,
  onDemolish,
  onBindBuilding,
  onNavigate,
  onClose,
}: TownInspectorProps) {
  const { t, locale } = useI18n()
  const { w, h } = rotatedFootprint(building.w, building.h, building.rot)
  const refund = demolishRefund(building.investedCredits)
  const displayName = building.label || (item ? formatModelName(item, locale) : building.modelId)

  return (
    <div className="town-inspector-bar" role="region" aria-label={displayName}>
      <div className="town-inspector-top">
        <div className="town-inspector-meta">
          <div className="town-inspector-name">
            <span>{displayName}</span>
            {item?.prod && <span className="town-tag prod">{t('town.prodTag')}</span>}
            {building.locked && <span className="town-tag locked">{t('town.inspectorLocked')}</span>}
          </div>
          <div className="town-inspector-sub">
            {t('town.inspectorCoord', { x: building.x, z: building.z, w, h })} · {t('town.inspectorInvested', { credits: building.investedCredits })}
          </div>
        </div>

        <div className="town-inspector-actions">
          <button
            type="button"
            className="town-btn"
            disabled={busy || previewMode || building.locked}
            onClick={onRelocate}
          >
            <MoveIcon size={14} />
            <span>{t('town.actionMove')}</span>
          </button>

          <button
            type="button"
            className="town-btn"
            disabled={busy || previewMode || building.locked}
            onClick={onRotate}
          >
            <RotateCwIcon size={14} />
            <span>{t('town.actionRotate')}</span>
          </button>

          <button
            type="button"
            className="town-btn"
            disabled={busy || previewMode || building.locked}
            onClick={onStash}
          >
            <BoxIcon size={14} />
            <span>{t('town.actionStash')}</span>
          </button>

          <button
            type="button"
            className="town-btn"
            disabled={busy || previewMode}
            onClick={onToggleLock}
          >
            {building.locked ? <UnlockIcon size={14} /> : <LockIcon size={14} />}
            <span>{building.locked ? t('town.actionUnlock') : t('town.actionLock')}</span>
          </button>

          <button
            type="button"
            className="town-btn danger"
            disabled={busy || previewMode || building.locked}
            onClick={onDemolish}
          >
            <TrashIcon size={14} />
            <span>{t('town.actionDemolish', { refund })}</span>
          </button>

          <button
            type="button"
            className="town-btn"
            aria-label={t('common.close')}
            onClick={onClose}
          >
            <CloseIcon size={14} />
          </button>
        </div>
      </div>

      {state && onBindBuilding && onNavigate && (
        <BuildingEntityProjection
          building={building}
          item={item}
          state={state}
          projects={projects}
          swarms={swarms}
          sessions={sessions}
          busy={busy}
          previewMode={previewMode}
          onBindBuilding={onBindBuilding}
          onNavigate={onNavigate}
        />
      )}
    </div>
  )
}
