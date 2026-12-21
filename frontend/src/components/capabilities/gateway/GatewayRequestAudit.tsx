import { useEffect, useRef, useState } from 'react'
import { ChevronRight, CloseIcon, SearchIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import { usePageActive } from '../../../page-activity'
import BackButton from '../../BackButton'
import MobileSubPage from '../../MobileSubPage'
import {
  requestFailureReasons,
  useGatewayRequests,
  type RequestAuditPreset,
  type RequestFailureReason,
  type RequestWindow,
} from './gateway-request-api'
import { formatDurationMs } from './GatewayRequestDiagnostics'
import { Alert, Button, Input, Select, Spin } from '../models/model-controls'
import type { ModelCatalog } from '../models/model-hub-api'
import './gateway-request.css'
import './gateway-request-audit.css'

const outcomes = ['success', 'recovered', 'blocked', 'exhausted', 'interrupted', 'failed', 'uncertain']
const failureLabel = (reason: RequestFailureReason) => 'gatewayTrace.' + (reason === 'quota' ? 'reason.quota' : reason)

export default function GatewayRequestAudit({
  active,
  catalog,
  initialFilter,
  onBack,
  onRequest,
}: {
  active: boolean
  catalog: ModelCatalog
  initialFilter?: RequestAuditPreset | null
  onBack: () => void
  onRequest: (id: string) => void
}) {
  const { t, locale } = useI18n()
  const { phone } = useLayout()
  const pageActive = usePageActive()
  const [hours, setHours] = useState<number>(initialFilter?.hours ?? 6)
  const [route, setRoute] = useState(initialFilter?.route ?? '')
  const [caller, setCaller] = useState(initialFilter?.caller ?? '')
  const [outcome, setOutcome] = useState(initialFilter?.outcome ?? '')
  const [reason, setReason] = useState<RequestFailureReason | undefined>(initialFilter?.reason)
  const [window, setWindow] = useState<RequestWindow | null>(initialFilter?.window ?? null)
  const [query, setQuery] = useState('')
  const openedRow = useRef<HTMLButtonElement | null>(null)

  useEffect(() => {
    if (!initialFilter) return
    if (initialFilter.hours !== undefined) setHours(initialFilter.hours)
    setRoute(initialFilter.route ?? '')
    setCaller(initialFilter.caller ?? '')
    setOutcome(initialFilter.outcome ?? '')
    setReason(initialFilter.reason)
    setWindow(initialFilter.window ?? null)
  }, [initialFilter])

  const state = useGatewayRequests(active && pageActive, hours, route, caller, outcome, window, reason)
  const title = t('gatewayTrace.audit')
  const routeNames = new Map([...Object.entries(state.data?.routes || {}), ...catalog.models.map(model => [model.id, model.name] as const)])
  if (route && !routeNames.has(route)) routeNames.set(route, route)
  const sourceNames = new Map(catalog.sources.map(source => [source.id, source.name]))
  const callers = new Set([...Object.keys(state.data?.callers || {}), ...(caller ? [caller] : [])])
  const callerName = (value: string) => (value === 'external' ? t('hub.gateway.externalClient') : value)
  const time = new Intl.DateTimeFormat(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  const stamp = new Intl.DateTimeFormat(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  const windowLabel = window && stamp.formatRange(window.from, window.to)

  useEffect(() => {
    if (active && openedRow.current?.isConnected) openedRow.current.focus({ preventScroll: true })
  }, [active])

  const select = (label: string, value: string, options: { value: string; label: string }[], change: (value: string) => void) => (
    <label className="agent-settings-field">{label}<Select virtual={false} aria-label={label} value={value} options={options} onChange={change} /></label>
  )
  const filterChip = (label: string, clear: () => void) => (
    <button type="button" className="tt-act" aria-label={t('gatewayTrace.removeFilter', { label })} onClick={clear}>
      <span>{label}</span>
      <CloseIcon size={14} />
    </button>
  )

  const trimmed = query.trim().toLowerCase()
  const visibleRows = (state.data?.recent || []).filter(row => {
    if (!trimmed) return true
    const routeLabel = routeNames.get(row.routeId) || row.model
    const sourceLabel = sourceNames.get(row.sourceId) || row.sourceId || ''
    return [row.requestId, routeLabel, row.model, sourceLabel, row.caller, row.error || '', String(row.status || '')]
      .some(part => part.toLowerCase().includes(trimmed))
  })
  const hasFilters = !!(route || caller || outcome || reason || window || trimmed)

  const content = <>
    <div className="tt-request-audit-filters">
      <label className="agent-settings-field">
        {t('monitor.range')}
        <Select<number>
          aria-label={t('monitor.range')}
          value={hours}
          options={[0.25, 1, 6, 24].map(value => ({
            value,
            label: value === 0.25 ? t('gatewayTrace.last15Min') : value === 1 ? t('gatewayTrace.lastHour') : t('monitor.hours', { hours: value }),
          }))}
          onChange={value => { setHours(value); setWindow(null) }}
        />
      </label>
      {select(t('monitor.model'), route, [{ value: '', label: t('monitor.allModels') }, ...[...routeNames].map(([value, label]) => ({ value, label }))], setRoute)}
      {select(t('gatewayTrace.caller'), caller, [{ value: '', label: t('gatewayTrace.allCallers') }, ...[...callers].map(value => ({ value, label: callerName(value) }))], setCaller)}
      {select(t('modelUsage.state'), outcome, [{ value: '', label: t('modelUsage.allStates') }, ...outcomes.map(value => ({ value, label: t('gatewayTrace.' + value) }))], value => { setReason(undefined); setOutcome(value) })}
      {select(t('gatewayTrace.failureBreakdown'), reason || '', [{ value: '', label: t('modelUsage.allStates') }, ...requestFailureReasons.map(value => ({ value, label: t(failureLabel(value)) }))], value => { setOutcome(''); setReason((value || undefined) as RequestFailureReason | undefined) })}
      <label className="agent-settings-field">
        {t('gatewayTrace.searchAudit')}
        <Input
          aria-label={t('gatewayTrace.searchAudit')}
          placeholder={t('gatewayTrace.searchAuditPlaceholder')}
          prefix={<SearchIcon />}
          value={query}
          onChange={event => setQuery(event.target.value)}
          allowClear
        />
      </label>
    </div>
    {(route || caller || outcome || reason || windowLabel) && <div className="tt-request-filter-chips">
      {route && filterChip(routeNames.get(route) || route, () => setRoute(''))}
      {caller && filterChip(callerName(caller), () => setCaller(''))}
      {windowLabel && filterChip(windowLabel, () => setWindow(null))}
      {outcome && filterChip(t('gatewayTrace.' + outcome), () => setOutcome(''))}
      {reason && filterChip(t(failureLabel(reason)), () => setReason(undefined))}
    </div>}
    {state.failed && <Alert type="error" role="alert" message={t('monitor.failed')} action={<Button onClick={state.retry}>{t('agent.retry')}</Button>} />}
    {state.unsupported && <p className="agent-settings-hint">{t('gatewayTrace.unsupported')}</p>}
    {state.pending ? <Spin /> : state.data && (
      visibleRows.length ? <>
        <ul className="tt-request-list">
          {visibleRows.map(row => <li key={row.requestId}>
            <button type="button" className="tt-act" onClick={event => { openedRow.current = event.currentTarget; onRequest(row.requestId) }}>
              <span className="tt-request-row-model">
                <strong>{routeNames.get(row.routeId) || row.model}</strong>
                <small>
                  {[
                    callerName(row.caller),
                    row.sourceId ? (sourceNames.get(row.sourceId) || row.sourceId) : '',
                    time.format(row.at),
                  ].filter(Boolean).join(' · ')}
                </small>
              </span>
              <span className="tt-request-row-result">
                <strong className={'tt-request-outcome is-' + row.outcome}>{t('gatewayTrace.' + row.outcome)}</strong>
                <small>{[row.status > 0 ? 'HTTP ' + row.status : '', row.durationMs > 0 ? formatDurationMs(row.durationMs, locale) : ''].filter(Boolean).join(' · ')}</small>
              </span>
              <ChevronRight />
            </button>
          </li>)}
        </ul>
        {state.data.recent.length === 50 && <p className="agent-settings-hint">{t('gatewayTrace.recentLimit')}</p>}
      </> : <p className="agent-settings-hint">{t(hasFilters ? 'hub.directory.noMatches' : 'gatewayTrace.empty')}</p>
    )}
  </>

  if (phone) return active ? <MobileSubPage title={title} onBack={onBack} search={false} manageHistory={false}>{content}</MobileSubPage> : null
  return <section className="tt-request-detail tt-request-audit" hidden={!active} aria-label={title}>
    <header className="tt-pagehead"><BackButton onClick={onBack} /><h2>{title}</h2></header>
    <div className="tt-request-detail-scroll" aria-busy={state.pending}>{content}</div>
  </section>
}
