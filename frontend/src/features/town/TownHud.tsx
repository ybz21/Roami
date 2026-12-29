import { BackLink } from '../../components/BackButton'
import { useI18n } from '../../i18n'
import {
  AppsIcon,
  BoxIcon,
  CityIcon,
  ClockIcon,
  CoinIcon,
  CpuIcon,
  GlobeIcon,
  LinkIcon,
  MoonIcon,
  PanelRightIcon,
  PauseIcon,
  PlayIcon,
  SparkIcon,
  StarIcon,
  SunIcon,
  SwarmIcon,
  TargetIcon,
  UndoIcon,
  UserIcon,
} from '../../icons'
import { useExtrasCopy } from './extras'
import type { CityMetrics, HeatmapLayer, SimSpeed, WorldClockState } from './sim'
import type { TownState } from './types'
import { useVisitingCopy } from './visiting'

const SIM_SPEEDS: readonly SimSpeed[] = [1, 2, 4]
const HEATMAP_LAYERS: readonly HeatmapLayer[] = ['none', 'power', 'water', 'livability', 'traffic']

export function formatSimClockTime(hour: number): string {
  const safe = Number.isFinite(hour) ? (((hour % 24) + 24) % 24) : 8.4
  const hh = Math.floor(safe)
  const mm = Math.floor((safe - hh) * 60)
  return `${String(hh).padStart(2, '0')}:${String(mm).padStart(2, '0')}`
}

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
  simClock?: WorldClockState | null
  simMetrics?: CityMetrics | null
  heatmapLayer?: HeatmapLayer
  onSetSimSpeed?: (speed: SimSpeed) => void
  onToggleSimPause?: () => void
  onSelectHeatmap?: (layer: HeatmapLayer) => void
  codexOpen?: boolean
  onToggleCodex?: () => void
  blueprintsOpen?: boolean
  pendingBlueprintsCount?: number
  onToggleBlueprints?: () => void
  onExportPostcard?: () => void
  plazaOpen?: boolean
  onOpenPlaza?: () => void
  visitingSettingsOpen?: boolean
  onOpenVisitingSettings?: () => void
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
  simClock = null,
  simMetrics = null,
  heatmapLayer = 'none',
  onSetSimSpeed,
  onToggleSimPause,
  onSelectHeatmap,
  codexOpen = false,
  onToggleCodex,
  blueprintsOpen = false,
  pendingBlueprintsCount = 0,
  onToggleBlueprints,
  onExportPostcard,
  plazaOpen = false,
  onOpenPlaza,
  visitingSettingsOpen = false,
  onOpenVisitingSettings,
}: TownHudProps) {
  const { t } = useI18n()
  const extrasCopy = useExtrasCopy()
  const visitingCopy = useVisitingCopy()

  const day = simClock?.day ?? 1
  const timeText = formatSimClockTime(simClock?.hour ?? 8.4)
  const isNightPhase = simClock?.phase === 'dusk' || simClock?.phase === 'night'
  const paused = Boolean(simClock?.paused)
  const activeSpeed: SimSpeed = simClock?.speed ?? 1

  const population = simMetrics?.population ?? 0
  const livability = simMetrics?.livability ?? 50
  const prosperity = simMetrics ? Math.max(0.5, Math.min(1.5, simMetrics.prosperityMultiplier)) : 1.0

  const livabilityTone = livability >= 70 ? 'ok' : livability < 50 ? 'warn' : ''
  const prosperityTone = prosperity >= 1.1 ? 'ok' : prosperity < 0.9 ? 'warn' : ''

  return (
    <header className="town-header">
      <div className="town-topbar">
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

          {onToggleCodex && (
            <button
              type="button"
              className={`town-btn${codexOpen ? ' active' : ''}`}
              aria-pressed={codexOpen}
              onClick={onToggleCodex}
            >
              <SparkIcon size={14} />
              <span>{extrasCopy.codexHeading}</span>
            </button>
          )}

          {onToggleBlueprints && (
            <button
              type="button"
              className={`town-btn${blueprintsOpen ? ' active' : ''}`}
              aria-pressed={blueprintsOpen}
              aria-label={extrasCopy.blueprintHeading}
              onClick={onToggleBlueprints}
            >
              <TargetIcon size={14} />
              <span>{pendingBlueprintsCount > 0 ? `${pendingBlueprintsCount}` : '0'}</span>
            </button>
          )}

          {onExportPostcard && (
            <button
              type="button"
              className="town-btn"
              disabled={busy}
              aria-label={visitingCopy.visitPostcardAction}
              onClick={onExportPostcard}
            >
              <StarIcon size={14} />
            </button>
          )}

          {onOpenPlaza && (
            <button
              type="button"
              className={`town-btn${plazaOpen ? ' active' : ''}`}
              aria-pressed={plazaOpen}
              onClick={onOpenPlaza}
            >
              <SwarmIcon size={14} />
              <span>{visitingCopy.plazaHeading}</span>
            </button>
          )}

          {onOpenVisitingSettings && (
            <button
              type="button"
              className={`town-btn${visitingSettingsOpen ? ' active' : ''}`}
              aria-pressed={visitingSettingsOpen}
              onClick={onOpenVisitingSettings}
            >
              <LinkIcon size={14} />
              <span>{visitingCopy.settingsHeading}</span>
            </button>
          )}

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
      </div>

      <div className="town-simbar">
        <div className="town-simbar-group">
          <span className="town-sim-clock" aria-live="off">
            {isNightPhase ? <MoonIcon size={13} /> : <SunIcon size={13} />}
            <ClockIcon size={13} />
            <strong>{t('town.sim.clockDayTime', { day, time: timeText })}</strong>
          </span>

          <div className="town-segmented" role="group" aria-label={t('town.sim.speedControl')}>
            <button
              type="button"
              className={`town-seg-btn${paused ? ' active' : ''}`}
              aria-pressed={paused}
              aria-label={paused ? t('town.sim.resume') : t('town.sim.pause')}
              onClick={() => onToggleSimPause?.()}
            >
              {paused ? <PlayIcon size={11} /> : <PauseIcon size={11} />}
              <span>{paused ? t('town.sim.resume') : t('town.sim.pause')}</span>
            </button>
            {SIM_SPEEDS.map((spd) => {
              const isActive = !paused && activeSpeed === spd
              const key = spd === 1 ? 'town.sim.speed1x' : spd === 2 ? 'town.sim.speed2x' : 'town.sim.speed4x'
              return (
                <button
                  key={spd}
                  type="button"
                  className={`town-seg-btn${isActive ? ' active' : ''}`}
                  aria-pressed={isActive}
                  onClick={() => onSetSimSpeed?.(spd)}
                >
                  {t(key)}
                </button>
              )
            })}
          </div>
        </div>

        <div className="town-simbar-group">
          <span className="town-sim-metric">
            <UserIcon size={13} />
            <span className="town-sim-metric-label">{t('town.sim.population')}</span>
            <strong>{population}</strong>
          </span>
          <span className={`town-sim-metric ${livabilityTone}`}>
            <SparkIcon size={13} />
            <span className="town-sim-metric-label">{t('town.sim.livability')}</span>
            <strong>{livability}%</strong>
          </span>
          <span className={`town-sim-metric ${prosperityTone}`}>
            <StarIcon size={13} />
            <span className="town-sim-metric-label">{t('town.sim.prosperity')}</span>
            <strong>{`${prosperity.toFixed(2)}×`}</strong>
          </span>
        </div>

        <div className="town-simbar-group">
          <span className="town-sim-heatmap-title">
            <TargetIcon size={12} />
            <span>{t('town.sim.heatmapLabel')}</span>
          </span>
          <div className="town-segmented" role="group" aria-label={t('town.sim.heatmapLabel')}>
            {HEATMAP_LAYERS.map((layer) => {
              const active = heatmapLayer === layer
              return (
                <button
                  key={layer}
                  type="button"
                  className={`town-seg-btn${active ? ' active' : ''}`}
                  aria-pressed={active}
                  onClick={() => onSelectHeatmap?.(layer)}
                >
                  {t(`town.sim.heatmap.${layer}` as 'town.sim.heatmap.none')}
                </button>
              )
            })}
          </div>
        </div>
      </div>
    </header>
  )
}
