import { useEffect, useRef, useState } from 'react'
import { Tooltip } from 'antd'
import { BackLink } from '../../components/BackButton'
import { useI18n } from '../../i18n'
import {
  AppsIcon,
  BoltIcon,
  CalendarIcon,
  CheckIcon,
  CityIcon,
  ClockIcon,
  CoinIcon,
  CpuIcon,
  DropletIcon,
  GlobeIcon,
  ImageIcon,
  LinkIcon,
  MoonIcon,
  MoreIcon,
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
import { classifyLocalCalendarDay } from './citizen-routine-dsl'
import { useExtrasCopy } from './extras'
import {
  createRealtimeWorldClock,
  getLocalTimeZoneInfo,
  type CityMetrics,
  type HeatmapLayer,
  type SimSpeed,
  type WorldClockState,
} from './sim'
import type { TownState } from './types'
import { useVisitingCopy } from './visiting'

const SIM_SPEEDS: readonly SimSpeed[] = [1, 2, 4]
const HEATMAP_LAYERS: readonly HeatmapLayer[] = ['none', 'power', 'water', 'livability', 'traffic']

export function formatSimClockTime(hour: number): string {
  const safe = Number.isFinite(hour) ? (((hour % 24) + 24) % 24) : 8.4
  const totalMinutes = Math.floor(safe * 60 + 1e-3) % (24 * 60)
  const hh = Math.floor(totalMinutes / 60)
  const mm = totalMinutes % 60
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
  onOpenInventory?: () => void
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
  const [moreOpen, setMoreOpen] = useState(false)
  const moreRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!moreOpen) return
    const onPointerDown = (e: PointerEvent) => {
      if (moreRef.current && !moreRef.current.contains(e.target as Node)) {
        setMoreOpen(false)
      }
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMoreOpen(false)
    }
    window.addEventListener('pointerdown', onPointerDown)
    window.addEventListener('keydown', onKeyDown)
    return () => {
      window.removeEventListener('pointerdown', onPointerDown)
      window.removeEventListener('keydown', onKeyDown)
    }
  }, [moreOpen])

  const runMoreAction = (fn?: () => void) => {
    setMoreOpen(false)
    fn?.()
  }

  return (
    <header className="town-header">
      <div className="town-topbar">
        <div className="town-hud-capsule town-topbar-left">
          <BackLink href="#/home" label={t('town.backHome')} className="town-hud-back" />
          <div className="town-title-group">
            <span className="town-title-emblem" aria-hidden="true">
              <CityIcon size={15} />
            </span>
            <h1 className="town-title">{t('town.shortTitle')}</h1>
            <span className="town-level-pill" title={t('town.xpProgress', { xp: state.cityXp })}>
              {t('town.levelBadge', { level: state.cityLevel })}
            </span>
          </div>
        </div>

        <div className="town-hud-capsule town-topbar-center" aria-label={t('town.title')}>
          <Tooltip title={t('town.creditsHint')} placement="bottom">
            <span className="town-resource-chip credits">
              <span className="town-resource-icon" aria-hidden="true">
                <CoinIcon size={14} />
              </span>
              <span className="town-resource-chip-label">{t('town.credits')}</span>
              <strong>{state.balance.credits}</strong>
            </span>
          </Tooltip>
          <Tooltip title={t('town.reputationHint')} placement="bottom">
            <span className="town-resource-chip reputation">
              <span className="town-resource-icon" aria-hidden="true">
                <StarIcon size={14} />
              </span>
              <span className="town-resource-chip-label">{t('town.reputation')}</span>
              <strong>{state.balance.reputation}</strong>
            </span>
          </Tooltip>
        </div>

        <div className="town-hud-capsule town-topbar-right">
          <button
            type="button"
            className="town-btn town-hud-btn"
            disabled={busy || previewMode || !canUndo}
            onClick={onUndo}
            aria-label={t('town.undo')}
          >
            <UndoIcon size={14} />
            <span>{t('town.undo')}</span>
          </button>

          <button
            type="button"
            className={`town-btn town-hud-btn${layoutMode ? ' active' : ''}`}
            aria-pressed={layoutMode}
            disabled={busy}
            onClick={onToggleLayoutMode}
          >
            <AppsIcon size={14} />
            <span>{t('town.layoutEnter')}</span>
          </button>

          <button
            type="button"
            className={`town-btn town-hud-btn${mapOpen ? ' active' : ''}`}
            aria-pressed={mapOpen}
            onClick={onToggleMap}
          >
            <GlobeIcon size={14} />
            <span>{t('town.minimapTitle')}</span>
          </button>

          <div className="town-more-wrap" ref={moreRef}>
            <button
              type="button"
              className={`town-btn town-hud-btn icon-only${moreOpen || codexOpen || blueprintsOpen || plazaOpen || visitingSettingsOpen ? ' active' : ''}`}
              aria-haspopup="menu"
              aria-expanded={moreOpen}
              aria-label={t('common.more')}
              onClick={() => setMoreOpen((v) => !v)}
            >
              <MoreIcon size={15} />
              {pendingBlueprintsCount > 0 && <span className="town-more-dot" aria-hidden="true" />}
            </button>

            {moreOpen && (
              <div className="town-more-menu" role="menu">
                <button
                  type="button"
                  role="menuitemcheckbox"
                  aria-checked={highlightProd}
                  className={`town-more-item${highlightProd ? ' active' : ''}`}
                  onClick={() => runMoreAction(onToggleHighlightProd)}
                >
                  <SparkIcon size={14} />
                  <span>{t('town.highlightProd')}</span>
                  {highlightProd && <CheckIcon size={13} />}
                </button>

                {onToggleCodex && (
                  <button
                    type="button"
                    role="menuitem"
                    className={`town-more-item${codexOpen ? ' active' : ''}`}
                    onClick={() => runMoreAction(onToggleCodex)}
                  >
                    <CityIcon size={14} />
                    <span>{extrasCopy.codexHeading}</span>
                  </button>
                )}

                {onToggleBlueprints && (
                  <button
                    type="button"
                    role="menuitem"
                    className={`town-more-item${blueprintsOpen ? ' active' : ''}`}
                    onClick={() => runMoreAction(onToggleBlueprints)}
                  >
                    <TargetIcon size={14} />
                    <span>{extrasCopy.blueprintHeading}</span>
                    {pendingBlueprintsCount > 0 && (
                      <span className="town-more-badge">{pendingBlueprintsCount}</span>
                    )}
                  </button>
                )}

                {onExportPostcard && (
                  <button
                    type="button"
                    role="menuitem"
                    disabled={busy}
                    className="town-more-item"
                    onClick={() => runMoreAction(onExportPostcard)}
                  >
                    <ImageIcon size={14} />
                    <span>{visitingCopy.visitPostcardAction}</span>
                  </button>
                )}

                {(onOpenPlaza || onOpenVisitingSettings) && <div className="town-more-sep" role="separator" />}

                {onOpenPlaza && (
                  <button
                    type="button"
                    role="menuitem"
                    className={`town-more-item${plazaOpen ? ' active' : ''}`}
                    onClick={() => runMoreAction(onOpenPlaza)}
                  >
                    <SwarmIcon size={14} />
                    <span>{visitingCopy.plazaHeading}</span>
                  </button>
                )}

                {onOpenVisitingSettings && (
                  <button
                    type="button"
                    role="menuitem"
                    className={`town-more-item${visitingSettingsOpen ? ' active' : ''}`}
                    onClick={() => runMoreAction(onOpenVisitingSettings)}
                  >
                    <LinkIcon size={14} />
                    <span>{visitingCopy.settingsHeading}</span>
                  </button>
                )}
              </div>
            )}
          </div>

          <button
            type="button"
            className={`town-btn town-hud-btn icon-only${catalogOpen ? ' active' : ''}`}
            aria-label={t('town.toggleCatalog')}
            aria-pressed={catalogOpen}
            onClick={onToggleCatalog}
          >
            <PanelRightIcon size={15} />
          </button>
        </div>
      </div>
    </header>
  )
}

export interface TownSimDockProps {
  simClock?: WorldClockState | null
  simMetrics?: CityMetrics | null
  heatmapLayer?: HeatmapLayer
  onSetSimSpeed?: (speed: SimSpeed) => void
  onToggleSimPause?: () => void
  onSelectHeatmap?: (layer: HeatmapLayer) => void
}

/** Compact floating bottom-left simulation dock so the 3D city gets full vertical canvas height. */
export function TownSimDock({
  simClock = null,
  simMetrics = null,
  heatmapLayer = 'none',
  onSetSimSpeed,
  onToggleSimPause,
  onSelectHeatmap,
}: TownSimDockProps) {
  const { t } = useI18n()
  const [layerOpen, setLayerOpen] = useState(false)
  const layerRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!layerOpen) return
    const onPointerDown = (e: PointerEvent) => {
      if (layerRef.current && !layerRef.current.contains(e.target as Node)) {
        setLayerOpen(false)
      }
    }
    window.addEventListener('pointerdown', onPointerDown)
    return () => window.removeEventListener('pointerdown', onPointerDown)
  }, [layerOpen])

  const effectiveClock = simClock ?? createRealtimeWorldClock(new Date())
  const isRealtime = Boolean(effectiveClock.realtime)
  const day = effectiveClock.day
  const timeText = formatSimClockTime(effectiveClock.hour)
  const isNightPhase = effectiveClock.phase === 'dusk' || effectiveClock.phase === 'night'
  const paused = Boolean(effectiveClock.paused)
  const activeSpeed: SimSpeed = effectiveClock.speed
  const clockDate = effectiveClock.lastRealMs > 0 ? new Date(effectiveClock.lastRealMs) : new Date()
  const tzInfo = getLocalTimeZoneInfo(clockDate)
  const calendarKind = classifyLocalCalendarDay(clockDate)
  const calendarLabel = t(`town.calendar.${calendarKind}` as 'town.calendar.weekday')
  const clockLabel = isRealtime
    ? t('town.sim.clockRealtime', { time: timeText, tz: tzInfo.offsetLabel })
    : t('town.sim.clockDayTime', { day, time: timeText })
  const clockTitle = isRealtime
    ? (tzInfo.ianaTimeZone
        ? t('town.sim.clockRealtimeTitle', { timeZone: tzInfo.ianaTimeZone, offset: tzInfo.offsetLabel })
        : t('town.sim.clockRealtimeTitleFallback', { offset: tzInfo.offsetLabel }))
    : t('town.sim.clockPreviewTitle', { speed: activeSpeed })

  const population = simMetrics?.population ?? 0
  const livability = simMetrics?.livability ?? 50
  const prosperity = simMetrics ? Math.max(0.5, Math.min(1.5, simMetrics.prosperityMultiplier)) : 1.0
  const livabilityTone = livability >= 70 ? 'ok' : livability < 50 ? 'warn' : ''
  const prosperityTone = prosperity >= 1.1 ? 'ok' : prosperity < 0.9 ? 'warn' : ''

  const utilityEntries = [
    {
      key: 'power' as const,
      icon: <BoltIcon size={12} />,
      data: simMetrics?.utilities?.power ?? {
        supply: simMetrics?.powerSupply ?? 0,
        demand: simMetrics?.powerDemand ?? 0,
        ratio: 1,
        status: 'ok' as const,
      },
      name: t('town.sim.utility.power'),
      remedy: t('town.sim.utility.remedy.power'),
    },
    {
      key: 'water' as const,
      icon: <DropletIcon size={12} />,
      data: simMetrics?.utilities?.water ?? {
        supply: simMetrics?.waterSupply ?? 0,
        demand: simMetrics?.waterDemand ?? 0,
        ratio: 1,
        status: 'ok' as const,
      },
      name: t('town.sim.utility.water'),
      remedy: t('town.sim.utility.remedy.water'),
    },
    {
      key: 'computeGrid' as const,
      icon: <CpuIcon size={12} />,
      data: simMetrics?.utilities?.computeGrid ?? {
        supply: simMetrics?.computeSupply ?? 0,
        demand: simMetrics?.computeDemand ?? 0,
        ratio: 1,
        status: 'ok' as const,
      },
      name: t('town.sim.utility.computeGrid'),
      remedy: t('town.sim.utility.remedy.computeGrid'),
    },
  ]

  return (
    <div className="town-sim-dock" role="region" aria-label={t('town.sim.speedControl')}>
      <span className="town-sim-clock" aria-live="off" title={clockTitle}>
        {isNightPhase ? <MoonIcon size={13} /> : <SunIcon size={13} />}
        <ClockIcon size={13} />
        <strong>{clockLabel}</strong>
      </span>
      <span className={`town-calendar-pill ${calendarKind}`} title={calendarLabel}>
        <CalendarIcon size={11} />
        <span>{calendarLabel}</span>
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
              title={spd === 1 ? t('town.sim.speed1xTitle') : undefined}
              onClick={() => onSetSimSpeed?.(spd)}
            >
              {t(key)}
            </button>
          )
        })}
      </div>

      <span className="town-sim-divider" aria-hidden="true" />

      <div className="town-sim-utilities" role="group" aria-label={t('town.sim.utility.groupLabel')}>
        {utilityEntries.map((entry) => {
          const statusLabel = t(`town.sim.utility.status.${entry.data.status}` as 'town.sim.utility.status.ok')
          const pct = Math.min(99, Math.max(0, Math.round(entry.data.ratio * 100)))
          const tip =
            entry.data.status === 'ok'
              ? t('town.sim.utility.tipOk', {
                  name: entry.name,
                  status: statusLabel,
                  supply: entry.data.supply,
                  demand: entry.data.demand,
                  remedy: entry.remedy,
                })
              : t('town.sim.utility.tipLow', {
                  name: entry.name,
                  status: statusLabel,
                  pct,
                  supply: entry.data.supply,
                  demand: entry.data.demand,
                  remedy: entry.remedy,
                })
          return (
            <Tooltip key={entry.key} title={tip} placement="top">
              <span
                className={`town-sim-utility ${entry.data.status}`}
                data-utility={entry.key}
                data-status={entry.data.status}
                aria-label={tip}
              >
                {entry.icon}
                <span className="town-sim-utility-dot" aria-hidden="true" />
              </span>
            </Tooltip>
          )
        })}
      </div>

      <span className="town-sim-divider" aria-hidden="true" />

      <span className="town-sim-metric" title={t('town.sim.population')}>
        <UserIcon size={12} />
        <strong>{population}</strong>
      </span>
      <span className={`town-sim-metric ${livabilityTone}`} title={t('town.sim.livability')}>
        <SparkIcon size={12} />
        <strong>{livability}%</strong>
      </span>
      <span className={`town-sim-metric ${prosperityTone}`} title={t('town.sim.prosperity')}>
        <StarIcon size={12} />
        <strong>{`${prosperity.toFixed(2)}×`}</strong>
      </span>

      <div className="town-layer-wrap" ref={layerRef}>
        <button
          type="button"
          className={`town-btn town-btn-compact${heatmapLayer !== 'none' || layerOpen ? ' active' : ''}`}
          aria-expanded={layerOpen}
          onClick={() => setLayerOpen((v) => !v)}
        >
          <TargetIcon size={12} />
          <span>
            {heatmapLayer === 'none'
              ? t('town.sim.heatmapLabel')
              : t(`town.sim.heatmap.${heatmapLayer}` as 'town.sim.heatmap.power')}
          </span>
        </button>
        {layerOpen && (
          <div className="town-layer-popover" role="menu">
            {HEATMAP_LAYERS.map((layer) => {
              const active = heatmapLayer === layer
              return (
                <button
                  key={layer}
                  type="button"
                  role="menuitemradio"
                  aria-checked={active}
                  className={`town-more-item${active ? ' active' : ''}`}
                  onClick={() => {
                    onSelectHeatmap?.(layer)
                    setLayerOpen(false)
                  }}
                >
                  <span>{t(`town.sim.heatmap.${layer}` as 'town.sim.heatmap.none')}</span>
                  {active && <CheckIcon size={12} />}
                </button>
              )
            })}
          </div>
        )}
      </div>
    </div>
  )
}
