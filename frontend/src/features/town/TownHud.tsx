import { BackLink } from '../../components/BackButton'
import { useI18n } from '../../i18n'
import {
  AppsIcon,
  BoxIcon,
  CityIcon,
  CoinIcon,
  CpuIcon,
  GlobeIcon,
  PanelRightIcon,
  SparkIcon,
  StarIcon,
  UndoIcon,
} from '../../icons'
import type { TownState } from './types'

export interface TownHudProps {
  state: TownState
  highlightProd: boolean
  onToggleHighlightProd: () => void
  layoutMode: boolean
  onToggleLayoutMode: () => void
  mapOpen: boolean
  onToggleMap: () => void
  onUndo: () => void
  canUndo: boolean
  busy: boolean
  previewMode: boolean
  catalogOpen: boolean
  onToggleCatalog: () => void
  onOpenInventory: () => void
}

export default function TownHud({
  state,
  highlightProd,
  onToggleHighlightProd,
  layoutMode,
  onToggleLayoutMode,
  mapOpen,
  onToggleMap,
  onUndo,
  canUndo,
  busy,
  previewMode,
  catalogOpen,
  onToggleCatalog,
  onOpenInventory,
}: TownHudProps) {
  const { t } = useI18n()

  return (
    <header className="town-topbar">
      <div className="town-topbar-left">
        <BackLink href="#/home" label={t('town.backHome')} />
        <div className="town-title-group">
          <CityIcon size={16} />
          <h1 className="town-title">{t('town.title')}</h1>
          <span className="town-level-pill">{t('town.levelBadge', { level: state.cityLevel })}</span>
          <span className="town-xp-label">{t('town.xpProgress', { xp: state.cityXp })}</span>
        </div>
      </div>

      <div className="town-topbar-center">
        <span className="town-resource-chip credits" title={t('town.credits')}>
          <CoinIcon size={14} />
          <span className="town-resource-chip-label">{t('town.credits')}</span>
          <strong>{state.balance.credits}</strong>
        </span>
        <span className="town-resource-chip compute" title={t('town.compute')}>
          <CpuIcon size={14} />
          <span className="town-resource-chip-label">{t('town.compute')}</span>
          <strong>{state.balance.compute}</strong>
        </span>
        <span className="town-resource-chip reputation" title={t('town.reputation')}>
          <StarIcon size={14} />
          <span className="town-resource-chip-label">{t('town.reputation')}</span>
          <strong>{state.balance.reputation}</strong>
        </span>
      </div>

      <div className="town-topbar-right">
        <button
          type="button"
          className={`town-btn${mapOpen ? ' active' : ''}`}
          aria-pressed={mapOpen}
          onClick={onToggleMap}
        >
          <GlobeIcon size={14} />
          <span>{t('town.minimapTitle')}</span>
        </button>

        <button
          type="button"
          className={`town-btn${layoutMode ? ' active' : ''}`}
          aria-pressed={layoutMode}
          disabled={busy}
          onClick={onToggleLayoutMode}
        >
          <AppsIcon size={14} />
          <span>{t('town.layoutEnter')}</span>
        </button>

        <button
          type="button"
          className={`town-btn${highlightProd ? ' ok' : ''}`}
          aria-pressed={highlightProd}
          onClick={onToggleHighlightProd}
        >
          <SparkIcon size={14} />
          <span>{t('town.highlightProd')}</span>
        </button>

        <button
          type="button"
          className="town-btn"
          onClick={onOpenInventory}
        >
          <BoxIcon size={14} />
          <span>{t('town.tabInventory', { count: state.inventory.length })}</span>
        </button>

        <button
          type="button"
          className="town-btn"
          disabled={busy || previewMode || !canUndo}
          onClick={onUndo}
          aria-label={t('town.undo')}
        >
          <UndoIcon size={14} />
          <span>{t('town.undo')}</span>
        </button>

        <button
          type="button"
          className={`town-btn${catalogOpen ? ' active' : ''}`}
          aria-label={t('town.toggleCatalog')}
          aria-pressed={catalogOpen}
          onClick={onToggleCatalog}
        >
          <PanelRightIcon size={14} />
        </button>
      </div>
    </header>
  )
}
