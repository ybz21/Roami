import { useMemo, useState } from 'react'
import { useI18n } from '../../i18n'
import {
  ArrowRight,
  CalendarIcon,
  CheckIcon,
  CityIcon,
  CloseIcon,
  CodeIcon,
  CopyIcon,
  Disclosure,
  HomeIcon,
  InfoIcon,
  TargetIcon,
  UserIcon,
  WarnIcon,
} from '../../icons'
import { formatModelName } from './catalog'
import {
  formatCitizenName,
  type CitizenAction,
  type CitizenAnchor,
} from './citizen-routine-dsl'
import type { CitizenSelection } from './scene-living-world'
import type { BuildingInstance, CatalogItem } from './types'

export interface CitizenInspectorProps {
  selection: CitizenSelection
  placements: readonly BuildingInstance[]
  catalogMap: ReadonlyMap<string, CatalogItem>
  following?: boolean
  onToggleFollow?: () => void
  onClose: () => void
}

function resolveBuildingDisplayName(
  buildingId: string | null | undefined,
  modelId: string | null | undefined,
  placements: readonly BuildingInstance[],
  catalogMap: ReadonlyMap<string, CatalogItem>,
  locale: string,
): string | null {
  if (buildingId) {
    const placed = placements.find((b) => b.id === buildingId)
    if (placed?.label) return placed.label
    if (placed) {
      const item = catalogMap.get(placed.modelId)
      if (item) return formatModelName(item, locale)
    }
  }
  if (modelId) {
    const item = catalogMap.get(modelId)
    if (item) return formatModelName(item, locale)
    return modelId
  }
  return null
}

function formatAnchorPlace(
  anchor: CitizenAnchor | null,
  placements: readonly BuildingInstance[],
  catalogMap: ReadonlyMap<string, CatalogItem>,
  locale: string,
  fallback: string,
): string {
  if (!anchor) return fallback
  const name = resolveBuildingDisplayName(anchor.buildingId, anchor.modelId, placements, catalogMap, locale)
  return name ? `${name} (${anchor.x}, ${anchor.z})` : `${fallback} (${anchor.x}, ${anchor.z})`
}

function getActionLabelKey(action: CitizenAction, indoors: boolean): string {
  if (
    indoors
    && (
      action === 'sleep'
      || action === 'work'
      || action === 'commute_work'
      || action === 'coffee_errand'
      || action === 'dine'
      || action === 'shop'
      || action === 'commute_home'
    )
  ) {
    return `town.citizen.indoors.${action}`
  }
  return `town.citizen.action.${action}`
}

export default function CitizenInspector({
  selection,
  placements,
  catalogMap,
  following = false,
  onToggleFollow,
  onClose,
}: CitizenInspectorProps) {
  const { t, locale } = useI18n()
  const [jsonOpen, setJsonOpen] = useState(false)
  const [copied, setCopied] = useState(false)

  const { profile, trip, indoors, intent, thoughtKey, cityReactive } = selection
  const displayName = formatCitizenName(profile, locale)
  const roleLabel = t(`town.citizen.role.${profile.role}` as 'town.citizen.role.engineer')
  const calendarLabel = t(`town.calendar.${trip.calendarKind}` as 'town.calendar.weekday')
  const actionLabel = t(getActionLabelKey(trip.action, indoors) as 'town.citizen.action.stroll')
  const activeIntent = intent ?? trip.intent
  const activeThoughtKey = thoughtKey ?? trip.thoughtKey
  const intentLabel = activeIntent
    ? t(`town.citizen.intent.${activeIntent}` as 'town.citizen.intent.work')
    : null
  const thoughtText = activeThoughtKey
    ? t(activeThoughtKey as 'town.citizen.thought.workFocus')
    : null

  const destName = resolveBuildingDisplayName(
    trip.destBuildingId,
    trip.destModelId,
    placements,
    catalogMap,
    locale,
  )
  const homePlace = formatAnchorPlace(
    profile.home,
    placements,
    catalogMap,
    locale,
    t('town.citizen.homeFallback'),
  )
  const workPlace = formatAnchorPlace(
    profile.work,
    placements,
    catalogMap,
    locale,
    t('town.citizen.workNone'),
  )

  const routineJson = useMemo(() => JSON.stringify(profile, null, 2), [profile])

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(routineJson)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1600)
    } catch {
      // Clipboard unavailable on insecure origins; user can still select text in <pre>.
    }
  }

  return (
    <section
      className="town-citizen-card"
      role="region"
      aria-label={`${t('town.citizen.cardTitle')} · ${displayName}`}
    >
      <div className="town-citizen-head">
        <div className="town-citizen-identity">
          <span className="town-citizen-avatar" aria-hidden="true">
            <UserIcon size={14} />
          </span>
          <strong className="town-citizen-name">{displayName}</strong>
          <span className="town-tag">{roleLabel}</span>
          <span className={`town-calendar-pill ${trip.calendarKind}`}>
            <CalendarIcon size={11} />
            <span>{calendarLabel}</span>
          </span>
        </div>

        <div className="town-citizen-actions">
          {onToggleFollow && (
            <button
              type="button"
              className={`town-btn town-btn-compact${following ? ' active' : ''}`}
              aria-pressed={following}
              onClick={onToggleFollow}
            >
              <TargetIcon size={12} />
              <span>{following ? t('town.citizen.following') : t('town.citizen.follow')}</span>
            </button>
          )}
          <button
            type="button"
            className="town-btn town-btn-compact"
            aria-label={t('common.close')}
            onClick={onClose}
          >
            <CloseIcon size={13} />
          </button>
        </div>
      </div>

      <div className="town-citizen-status">
        <span className="town-citizen-action">
          {actionLabel}
          {destName ? ` · ${destName}` : ''}
        </span>
        <span className="town-citizen-route">
          <span>({trip.fromX}, {trip.fromZ})</span>
          <ArrowRight size={12} />
          <span>({trip.toX}, {trip.toZ})</span>
        </span>
        {thoughtText && (
          <div className={`town-citizen-thought${cityReactive ? ' is-reactive' : ''}`}>
            {cityReactive ? <WarnIcon size={12} /> : <InfoIcon size={12} />}
            {intentLabel && (
              <span className={`town-citizen-intent-pill${cityReactive ? ' is-reactive' : ''}`}>
                {intentLabel}
              </span>
            )}
            <span className="town-citizen-thought-text">{thoughtText}</span>
          </div>
        )}
      </div>

      <div className="town-citizen-places">
        <div className="town-citizen-place-row">
          <HomeIcon size={12} />
          <span className="town-citizen-place-label">{t('town.citizen.homeLabel')}</span>
          <span className="town-citizen-place-val">{homePlace}</span>
        </div>
        <div className="town-citizen-place-row">
          <CityIcon size={12} />
          <span className="town-citizen-place-label">{t('town.citizen.workLabel')}</span>
          <span className="town-citizen-place-val">{workPlace}</span>
        </div>
      </div>

      <div className="town-citizen-json-wrap">
        <div className="town-citizen-json-bar">
          <button
            type="button"
            className="town-citizen-json-toggle"
            aria-expanded={jsonOpen}
            onClick={() => setJsonOpen((v) => !v)}
          >
            <Disclosure open={jsonOpen} size={12} />
            <CodeIcon size={12} />
            <span>{jsonOpen ? t('town.citizen.routineJsonHide') : t('town.citizen.routineJsonShow')}</span>
          </button>

          {jsonOpen && (
            <button
              type="button"
              className="town-btn town-btn-compact"
              onClick={() => void handleCopy()}
            >
              {copied ? <CheckIcon size={12} /> : <CopyIcon size={12} />}
              <span>{copied ? t('town.citizen.copiedJson') : t('town.citizen.copyJson')}</span>
            </button>
          )}
        </div>

        {jsonOpen && (
          <pre className="town-citizen-json-pre" tabIndex={0}>
            <code>{routineJson}</code>
          </pre>
        )}
      </div>
    </section>
  )
}
