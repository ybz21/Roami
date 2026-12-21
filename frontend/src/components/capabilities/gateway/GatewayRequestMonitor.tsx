import { useId, useState } from 'react'
import { usePageActive } from '../../../page-activity'
import { CloseIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import { Alert, Button, Select, Spin } from '../models/model-controls'
import type { ModelCatalog } from '../models/model-hub-api'
import {
  requestFailureReasons,
  successfulRequests,
  useGatewayRequestSummary,
  type RequestAuditPreset,
  type RequestFailureReason,
  type RequestSample,
  type RequestWindow,
} from './gateway-request-api'
import GatewayRequestDiagnostics, { formatCompactTokens, formatDurationMs } from './GatewayRequestDiagnostics'
import GatewayRequestDetail from './GatewayRequestDetail'

const outcomes = ['blocked', 'exhausted', 'interrupted', 'failed', 'recovered', 'success', 'uncertain'] as const
const series = ['success', 'recovered', 'failed', 'uncertain'] as const
const rangeOptions = [
  { hours: 0.25, buckets: 15 },
  { hours: 1, buckets: 24 },
  { hours: 6, buckets: 24 },
  { hours: 24, buckets: 24 },
] as const
const failureLabel = (reason: RequestFailureReason) => 'gatewayTrace.' + (reason === 'quota' ? 'reason.quota' : reason)
type TrendMode = 'volume' | 'latency' | 'speed'

export default function GatewayRequestMonitor({
  active,
  catalog,
  onAudit,
  onSelectSource,
}: {
  active: boolean
  catalog: ModelCatalog | null
  onAudit?: (preset?: RequestAuditPreset) => void
  onSelectSource?: (sourceId: string) => void
}) {
  const { t, locale } = useI18n()
  const [hours, setHours] = useState<number>(1)
  const [route, setRoute] = useState('')
  const [caller, setCaller] = useState('')
  const [window, setWindow] = useState<RequestWindow | null>(null)
  const [outcome, setOutcome] = useState('')
  const [reason, setReason] = useState<RequestFailureReason>()
  const [preferReasons, setPreferReasons] = useState(true)
  const [trendMode, setTrendMode] = useState<TrendMode>('volume')
  const [filtersOpen, setFiltersOpen] = useState(false)
  const [selectedSample, setSelectedSample] = useState<RequestSample | null>(null)
  const filterId = useId()
  const pageActive = usePageActive()
  const bucketCount = rangeOptions.find(opt => opt.hours === hours)?.buckets ?? 24
  const state = useGatewayRequestSummary(active && pageActive, hours, route, caller, outcome, window, {
    reason,
    includeSamples: true,
    buckets: bucketCount,
  })

  const data = state.data
  const names = new Map([...Object.entries(data?.routes || {}), ...(catalog?.models.map(model => [model.id, model.name] as const) || [])])
  if (route && !names.has(route)) names.set(route, route)
  const sourceNames = new Map((catalog?.sources || []).map(source => [source.id, source.name]))
  const callers = new Set([...Object.keys(data?.callers || {}), ...(caller ? [caller] : [])])
  const number = new Intl.NumberFormat(locale)
  const rate = new Intl.NumberFormat(locale, { maximumSignificantDigits: 3 })
  const percent = new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 1 })
  const clock = new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
  const stamp = new Intl.DateTimeFormat(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  const count = (value: number) => number.format(value)
  const callerName = (value: string) => (value === 'external' ? t('hub.gateway.externalClient') : value)
  const selected = !!(route || caller || window || outcome || reason)
  const windowLabel = window && stamp.formatRange(window.from, window.to)

  const failureRows = requestFailureReasons.filter(key => data?.failureReasons?.[key] || reason === key)
  const showReasons = preferReasons && failureRows.length > 0
  const breakdownLabel = t(showReasons ? 'gatewayTrace.failureBreakdown' : 'gatewayTrace.breakdown')
  const breakdown = showReasons
    ? failureRows.map(key => ({
        key,
        label: t(failureLabel(key)),
        total: data?.failureReasons?.[key] || 0,
        pressed: reason === key,
        tone: 'failed',
        toggle: () => { setOutcome(''); setReason(reason === key ? undefined : key) },
      }))
    : outcomes.filter(key => data?.outcomes[key] || outcome === key).map(key => ({
        key,
        label: t('gatewayTrace.' + key),
        total: data?.outcomes[key] || 0,
        pressed: outcome === key,
        tone: key,
        toggle: () => { setReason(undefined); setOutcome(outcome === key ? '' : key) },
      }))
  breakdown.sort((a, b) => b.total - a.total)
  const breakdownTotal = breakdown.reduce((total, row) => total + row.total, 0)

  const points = data?.points || []
  const volumePeak = Math.max(1, ...points.map(point => point.totals.requests))
  const latencyPeak = Math.max(1, ...points.map(point => Math.max(point.firstTokenP95 || 0, point.firstTokenP50 || 0, point.durationP95 || 0)))
  const speedPeak = Math.max(1, ...points.map(point => Math.max(point.outputSpeedP50 || 0, point.outputSpeedP95 || 0)))

  const select = (label: string, value: string, options: { value: string; label: string }[], change: (value: string) => void) =>
    <label className="agent-settings-field">{label}<Select virtual={false} aria-label={label} value={value} options={options} onChange={change} /></label>
  const filterChip = (label: string, clear: () => void) =>
    <button type="button" className="tt-act" aria-label={t('gatewayTrace.removeFilter', { label })} onClick={clear}><span>{label}</span><CloseIcon size={14} /></button>

  const directSuccessCount = data ? Math.max(0, successfulRequests(data.totals) - data.totals.recovered) : 0
  const avgInput = data && data.tokens.samples > 0 ? data.tokens.input / data.tokens.samples : null
  const cacheRate = data && data.tokens.input > 0 && (data.tokens.cached || 0) > 0 ? (data.tokens.cached || 0) / data.tokens.input : null
  const cooldowns = data?.live?.cooldowns || []
  const showAxisLabel = (index: number, total: number) => {
    if (total <= 8) return true
    const step = Math.max(1, Math.floor(total / 5))
    return index === 0 || index === total - 1 || index % step === 0
  }

  return <section className="tt-request-monitor" hidden={!active} aria-label={t('gatewayTrace.requests')}>
    <div className="tt-request-toolbar">
      <div className="tt-request-seg" role="group" aria-label={t('monitor.range')}>
        {rangeOptions.map(opt => (
          <button
            key={opt.hours}
            type="button"
            className={hours === opt.hours ? 'is-active' : undefined}
            aria-pressed={hours === opt.hours}
            onClick={() => { setHours(opt.hours); setWindow(null) }}
          >
            {opt.hours === 0.25 ? t('gatewayTrace.last15Min') : opt.hours === 1 ? t('gatewayTrace.lastHour') : t('monitor.hours', { hours: opt.hours })}
          </button>
        ))}
      </div>
      <Button aria-expanded={filtersOpen} aria-controls={filterId} onClick={() => setFiltersOpen(open => !open)}>{t('modelUsage.filters')}</Button>
      {onAudit && <Button className="tt-request-open-audit" onClick={() => onAudit({ hours, route, caller, outcome, reason, window })}>{t('gatewayTrace.openAudit')}</Button>}
    </div>
    <div className="tt-request-toolbar" id={filterId} hidden={!filtersOpen}>
      {select(t('monitor.model'), route, [{ value: '', label: t('monitor.allModels') }, ...[...names].map(([value, label]) => ({ value, label }))], setRoute)}
      {select(t('gatewayTrace.caller'), caller, [{ value: '', label: t('gatewayTrace.allCallers') }, ...[...callers].map(value => ({ value, label: callerName(value) }))], setCaller)}
    </div>
    {selected && <div className="tt-request-filter-chips">
      {route && filterChip(names.get(route) || route, () => setRoute(''))}
      {caller && filterChip(callerName(caller), () => setCaller(''))}
      {windowLabel && filterChip(windowLabel, () => setWindow(null))}
      {outcome && filterChip(t('gatewayTrace.' + outcome), () => setOutcome(''))}
      {reason && filterChip(t(failureLabel(reason)), () => setReason(undefined))}
    </div>}
    {state.failed && <Alert type="error" role="alert" message={t('monitor.failed')} action={<Button onClick={state.retry}>{t('agent.retry')}</Button>} />}
    {state.pending && data && <p className="agent-settings-hint" role="status">{t('gatewayTrace.updating')}</p>}
    {!data ? state.unsupported ? <p className="agent-settings-hint">{t('gatewayTrace.summaryUnsupported')}</p> : !state.failed && <Spin /> :
      <div aria-busy={state.pending}>
        {data.live && <div className="tt-request-live">
          <span className="tt-request-live-item">
            <span className={'tt-request-dot ' + (cooldowns.length ? 'is-warn' : 'is-recovered')} aria-hidden="true" />
            {t(cooldowns.length ? 'gatewayTrace.liveDegraded' : 'gatewayTrace.liveHealthy')}
          </span>
          <span className="tt-request-live-sep" aria-hidden="true" />
          <span className="tt-request-live-item">{t('gatewayTrace.inFlight', { count: count(data.live.inFlight) })}</span>
          <span className="tt-request-live-sep" aria-hidden="true" />
          {cooldowns.length > 0 ? cooldowns.map(item => {
            const remainSec = Math.max(1, Math.ceil((item.until - data.now) / 1000))
            const label = sourceNames.get(item.sourceId) || item.sourceId
            return <button
              key={item.sourceId}
              type="button"
              className="tt-request-cooldown-pill"
              onClick={() => onSelectSource?.(item.sourceId)}
            >
              <span className="tt-request-dot is-warn" aria-hidden="true" />
              <strong>{label}</strong>
              <span>{t('gatewayTrace.cooldownBadge', { status: String(item.status || 429), seconds: String(remainSec) })}</span>
            </button>
          }) : <span className="tt-request-live-item">{t('gatewayTrace.noCooldowns')}</span>}
        </div>}

        {data.totals.requests > 0 && <dl className="tt-request-totals">
          <div>
            <dt>{t('gatewayTrace.requests')}</dt>
            <dd>{count(data.totals.requests)}</dd>
            <dd className="tt-request-kpi-sub">{t('gatewayTrace.perMinute', { value: rate.format(data.totals.requests * 60_000 / Math.max(1, data.range.to - data.range.from)) })}</dd>
          </div>
          <div>
            <dt>{t('gatewayTrace.successRate')}</dt>
            <dd className={successfulRequests(data.totals) / data.totals.requests < 0.99 ? 'is-warn' : 'is-recovered'}>
              {percent.format(successfulRequests(data.totals) / data.totals.requests)}
            </dd>
            <dd className="tt-request-kpi-sub">{t('gatewayTrace.directRate', { value: percent.format(directSuccessCount / data.totals.requests) })}</dd>
          </div>
          <div>
            <dt>{t('gatewayTrace.finalFailures')} / {t('gatewayTrace.recovered')}</dt>
            <dd>
              <span className={data.totals.failed ? 'is-failed' : undefined}>{count(data.totals.failed)}</span>
              <span className="tt-request-kpi-slash"> / </span>
              <span className={data.totals.recovered ? 'is-recovered' : undefined}>{count(data.totals.recovered)}</span>
            </dd>
            <dd className="tt-request-kpi-sub">
              {data.totals.crossSource || data.totals.sameSource
                ? t('gatewayTrace.switchBreakdown', { cross: count(data.totals.crossSource), same: count(data.totals.sameSource) })
                : t('gatewayTrace.noSwitches')}
            </dd>
          </div>
          <div>
            <dt>{t('gatewayTrace.firstTokenLatency')}</dt>
            <dd className={(data.firstToken?.p50 || 0) > 5000 ? 'is-warn' : undefined}>
              {data.firstToken ? formatDurationMs(data.firstToken.p50, locale) : '-'}
            </dd>
            <dd className="tt-request-kpi-sub">
              {data.firstToken ? `P95 ${formatDurationMs(data.firstToken.p95, locale)}` : t('gatewayTrace.noSamples')}
            </dd>
          </div>
          <div>
            <dt>{t('gatewayTrace.outputSpeed')}</dt>
            <dd>{data.outputSpeed ? t('gatewayTrace.outputSpeedShort', { value: rate.format(data.outputSpeed.p50) }) : '-'}</dd>
            <dd className="tt-request-kpi-sub">
              {data.outputSpeed ? `P95 ${t('gatewayTrace.outputSpeedShort', { value: rate.format(data.outputSpeed.p95) })}` : t('gatewayTrace.noSamples')}
            </dd>
          </div>
          <div>
            <dt>{t('gatewayTrace.avgContext')}</dt>
            <dd className={(avgInput || 0) > 100000 ? 'is-warn' : undefined}>{formatCompactTokens(avgInput, locale)}</dd>
            <dd className="tt-request-kpi-sub">
              {cacheRate !== null
                ? t('gatewayTrace.cacheHitRate', { value: percent.format(cacheRate) })
                : data.tokens.samples > 0
                  ? t('gatewayTrace.tokenCount', { count: formatCompactTokens(data.tokens.input, locale) })
                  : t('gatewayTrace.noSamples')}
            </dd>
          </div>
        </dl>}

        {(breakdown.length > 0 || points.some(point => point.totals.requests > 0) || window) && <div className="tt-request-charts">
          <section className="tt-request-trend" aria-label={t('gatewayTrace.volume')}>
            <div className="tt-request-section-head">
              <h3>{trendMode === 'volume' ? t('gatewayTrace.volume') : trendMode === 'latency' ? t('gatewayTrace.latencyTrend') : t('gatewayTrace.speedTrend')}</h3>
              <div className="tt-request-seg" role="group" aria-label={t('monitor.trend')}>
                {(['volume', 'latency', 'speed'] as const).map(mode => (
                  <button
                    key={mode}
                    type="button"
                    className={trendMode === mode ? 'is-active' : undefined}
                    aria-pressed={trendMode === mode}
                    onClick={() => setTrendMode(mode)}
                  >
                    {mode === 'volume' ? t('gatewayTrace.trendVolume') : mode === 'latency' ? t('gatewayTrace.trendLatency') : t('gatewayTrace.trendSpeed')}
                  </button>
                ))}
              </div>
            </div>
            {trendMode === 'volume' && <div className="tt-request-legend">{series.map(key => <span key={key} className={'is-' + key}>{t('gatewayTrace.' + key)}</span>)}</div>}
            {trendMode === 'latency' && <div className="tt-request-legend">
              <span className="is-success">{t('gatewayTrace.firstTokenLatency')} P50</span>
              <span className="is-warn">{t('gatewayTrace.firstTokenLatency')} P95</span>
            </div>}
            {trendMode === 'speed' && <div className="tt-request-legend">
              <span className="is-success">{t('gatewayTrace.outputSpeed')} P50</span>
              <span className="is-recovered">{t('gatewayTrace.outputSpeed')} P95</span>
            </div>}
            <div className="tt-request-plot">
              <div className="tt-request-scale" aria-hidden="true">
                <span>{trendMode === 'volume' ? count(volumePeak) : trendMode === 'latency' ? formatDurationMs(latencyPeak, locale) : rate.format(speedPeak)}</span>
                <span>{count(0)}</span>
              </div>
              <div
                className="tt-request-bars"
                style={{ gridTemplateColumns: `repeat(${Math.max(1, points.length)}, minmax(0, 1fr))` }}
                role="group"
                aria-label={t('gatewayTrace.volume')}
              >
                {points.map((point, index) => {
                  const totals = point.totals
                  const groups = { success: successfulRequests(totals) - totals.recovered, recovered: totals.recovered, failed: totals.failed, uncertain: totals.uncertain }
                  const label = t('gatewayTrace.bucket', { time: stamp.formatRange(point.from, point.to), count: count(totals.requests), failed: count(totals.failed), recovered: count(totals.recovered) })
                  const pressed = window?.from === point.from
                  return <button
                    type="button"
                    key={index}
                    aria-pressed={pressed}
                    aria-label={label}
                    onClick={() => setWindow(pressed ? null : { from: point.from, to: point.to, end: data.now })}
                  >
                    {trendMode === 'volume' ? (
                      <span className="tt-request-bar-stack" aria-hidden="true">
                        {series.map(key => <i key={key} className={'is-' + key} style={{ height: groups[key] / volumePeak * 100 + '%' }} />)}
                      </span>
                    ) : trendMode === 'latency' ? (
                      <span className="tt-request-bar-pair" aria-hidden="true">
                        <i className="is-success" style={{ height: ((point.firstTokenP50 || 0) / latencyPeak) * 100 + '%' }} />
                        <i className="is-warn" style={{ height: ((point.firstTokenP95 || 0) / latencyPeak) * 100 + '%' }} />
                      </span>
                    ) : (
                      <span className="tt-request-bar-pair" aria-hidden="true">
                        <i className="is-success" style={{ height: ((point.outputSpeedP50 || 0) / speedPeak) * 100 + '%' }} />
                        <i className="is-recovered" style={{ height: ((point.outputSpeedP95 || 0) / speedPeak) * 100 + '%' }} />
                      </span>
                    )}
                    <time dateTime={new Date(point.from).toISOString()}>
                      {showAxisLabel(index, points.length) ? clock.format(point.from) : ''}
                    </time>
                  </button>
                })}
              </div>
            </div>
          </section>

          <section className="tt-request-breakdown" aria-label={breakdownLabel}>
            <div className="tt-request-section-head">
              <h3>{breakdownLabel}</h3>
              {failureRows.length > 0 && <Button onClick={() => setPreferReasons(!showReasons)}>{t(showReasons ? 'gatewayTrace.breakdown' : 'gatewayTrace.failureBreakdown')}</Button>}
            </div>
            {breakdown.length ? <ul className="tt-request-outcomes">
              {breakdown.map(row => <li key={row.key}>
                <button className={'tt-act is-' + row.tone} type="button" aria-pressed={row.pressed} onClick={row.toggle}>
                  <span>{row.label}</span><strong>{count(row.total)} · {breakdownTotal ? percent.format(row.total / breakdownTotal) : percent.format(0)}</strong>
                  <span className="tt-request-outcome-track" aria-hidden="true"><i style={{ width: (breakdownTotal ? row.total / breakdownTotal * 100 : 0) + '%' }} /></span>
                </button>
              </li>)}
            </ul> : <p className="agent-settings-hint">{t('gatewayTrace.empty')}</p>}
          </section>
        </div>}

        {data.totals.requests > 0
          ? <GatewayRequestDiagnostics
              data={data}
              names={names}
              sources={catalog?.sources}
              onFilterModel={id => setRoute(current => current === id ? '' : id)}
              onFilterCaller={id => setCaller(current => current === id ? '' : id)}
              onSelectSource={onSelectSource}
              onSelectSample={catalog ? sample => setSelectedSample(sample) : undefined}
            />
          : <p className="agent-settings-hint">{t(selected ? 'gatewayTrace.filteredEmpty' : 'gatewayTrace.empty')}</p>}
      </div>}

    {selectedSample && catalog && (
      <div className="tt-request-sample-drawer">
        <GatewayRequestDetail
          id={selectedSample.requestId}
          routeId={selectedSample.routeId}
          catalog={catalog}
          onBack={() => setSelectedSample(null)}
          onSource={id => { setSelectedSample(null); onSelectSource?.(id) }}
          onLimits={() => setSelectedSample(null)}
        />
      </div>
    )}
  </section>
}
