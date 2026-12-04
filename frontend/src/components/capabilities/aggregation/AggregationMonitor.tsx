import { useLayoutEffect, useRef } from 'react'
import { useI18n } from '../../../i18n'
import { ArrowRight, ChevronRight } from '../../../icons'
import { usePageActive } from '../../../page-activity'
import { Alert, Button, Select, Spin } from '../models/model-controls'
import { attemptReason, successfulRequests, useGatewayRequestSummary, type RequestSwitchPreview, type RequestTotals } from '../gateway/gateway-request-api'
import type { ModelSource } from '../models/model-hub-api'
import '../gateway/gateway-request.css'
import './aggregation-monitor.css'

type Series = { key: string; label: string; count: (totals: RequestTotals) => number }
type Point = { from: number; to: number; totals: RequestTotals }

function AggregationTrend({ title, points, series, totals }: {
  title: string; points: Point[]; series: Series[]; totals?: RequestTotals
}) {
  const { t, locale } = useI18n()
  const number = new Intl.NumberFormat(locale)
  const clock = new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
  const stamp = new Intl.DateTimeFormat(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  const list = new Intl.ListFormat(locale)
  const peak = Math.max(1, ...points.map(point => series.reduce((sum, row) => sum + row.count(point.totals), 0)))

  return <>
    <h3>{title}</h3>
    <div className="tt-request-legend">{series.map(row => <span key={row.key} className={'is-' + row.key}>
      {row.label}{totals && <strong>{number.format(row.count(totals))}</strong>}
    </span>)}</div>
    <div className="tt-request-plot">
      <div className="tt-request-scale" aria-hidden="true"><span>{number.format(peak)}</span><span>{number.format(0)}</span></div>
      <ol className="tt-request-bars tt-pool-monitor-bars" role="list" aria-label={title}>
        {points.map(point => {
          const range = stamp.formatRange(point.from, point.to)
          const counts = list.format(series.map(row => `${row.label} ${number.format(row.count(point.totals))}`))
          const label = t('pool.monitor.bucket', { range, counts })
          return <li key={point.from} title={label} aria-label={label}>
            <span className="tt-request-bar-stack" aria-hidden="true">{series.map(row =>
              <i key={row.key} className={'is-' + row.key} style={{ height: row.count(point.totals) / peak * 100 + '%' }} />
            )}</span>
            <time dateTime={new Date(point.from).toISOString()} aria-hidden="true">{clock.format(point.from)}</time>
          </li>
        })}
      </ol>
    </div>
  </>
}

function LatestSwitch({ record, sources, visible, onOpen }: {
  record: RequestSwitchPreview; sources: ModelSource[]; visible: boolean; onOpen: () => void
}) {
  const { t, locale } = useI18n()
  const button = useRef<HTMLButtonElement>(null)
  const returning = useRef(false)
  useLayoutEffect(() => {
    if (!visible || !returning.current) return
    returning.current = false
    button.current?.focus({ preventScroll: true })
  }, [visible])
  const stamp = new Intl.DateTimeFormat(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  const number = new Intl.NumberFormat(locale)
  const { transition } = record
  const sourceName = (id: string) => sources.find(source => source.id === id)?.name || t('gatewayTrace.sourceRemoved')

  return <section className="tt-pool-monitor-latest">
    <div className="tt-request-section-head">
      <h3>{t('pool.monitor.latestSwitch')}</h3>
      <time dateTime={new Date(record.at).toISOString()}>{stamp.format(record.at)}</time>
    </div>
    <div className="tt-pool-switch-meta">
      <span>{t(record.kind === 'source' ? 'gatewayTrace.crossSourceSwitch' : 'gatewayTrace.sameSourceSwitch')}</span>
      <strong className={'tt-request-outcome is-' + record.outcome}>{t('gatewayTrace.' + record.outcome)}</strong>
    </div>
    {transition ? <div className="tt-pool-switch-path">
      <div>
        <span>{t('pool.monitor.switchBefore')}</span>
        <strong translate="no">{transition.before.model}</strong>
        <span>{sourceName(transition.before.sourceId)}</span>
        {!transition.before.success && <span className="tt-pool-switch-reason">{t('gatewayTrace.' + attemptReason(transition.before, record.outcome))}</span>}
      </div>
      <ArrowRight />
      <div>
        <span>{t('pool.monitor.switchAfter')}</span>
        <strong translate="no">{transition.after.model}</strong>
        <span>{sourceName(transition.after.sourceId)}</span>
      </div>
    </div> : <p className="tt-pool-switch-note">{t('pool.monitor.switchPathMissing')}</p>}
    <div className="tt-pool-switch-footer">
      <Button ref={button} onClick={() => { returning.current = true; onOpen() }}>{t('pool.monitor.openSwitch')}<ChevronRight /></Button>
      {record.attempts > 0 && <span>{t('pool.trace.attemptCount', { count: number.format(record.attempts) })}</span>}
    </div>
  </section>
}

export default function AggregationMonitor({ poolId, visible, active, hours, onHours, sources, onOpenSwitches, onOpenRequest, onOpenPolicy }: {
  poolId: string; visible: boolean; active: boolean; hours: number; onHours: (hours: number) => void; onOpenSwitches: () => void
  sources: ModelSource[]; onOpenRequest: (id: string) => void; onOpenPolicy: () => void
}) {
  const { t, locale } = useI18n()
  const pageActive = usePageActive()
  const state = useGatewayRequestSummary(active && visible && pageActive, hours, poolId, '', '', null, { includeLatestSwitch: true })
  const data = state.pending ? undefined : state.data
  const number = new Intl.NumberFormat(locale)
  const duration = new Intl.NumberFormat(locale, { style: 'unit', unit: 'millisecond' })
  const switched = data ? data.totals.sameSource + data.totals.crossSource : 0
  const switchedFailed = data?.totals.switchedFailed
  const switchedUncertain = data && switchedFailed != null ? switched - data.totals.recovered - switchedFailed : 0
  const latest = data?.latestSwitch
  const outcomes: Series[] = [
    { key: 'success', label: t('gatewayTrace.success'), count: successfulRequests },
    { key: 'failed', label: t('gatewayTrace.failed'), count: totals => totals.failed },
    { key: 'uncertain', label: t('gatewayTrace.uncertain'), count: totals => totals.uncertain },
  ]
  const switches: Series[] = [
    { key: 'same-source', label: t('gatewayTrace.sameSourceSwitch'), count: totals => totals.sameSource },
    { key: 'cross-source', label: t('gatewayTrace.crossSourceSwitch'), count: totals => totals.crossSource },
  ]

  return <section className="tt-routing-editor tt-pool-monitor" hidden={!visible} aria-label={t('pool.section.monitor')} aria-busy={state.pending}>
    <div className="tt-request-toolbar">
      <label className="agent-settings-field">{t('monitor.range')}<Select<number> aria-label={t('monitor.range')} value={hours} options={[1, 6, 24].map(value => ({ value, label: t('monitor.hours', { hours: value }) }))} onChange={onHours} /></label>
    </div>
    {state.failed && <Alert type="error" role="alert" message={t('monitor.failed')} action={<Button onClick={state.retry}>{t('agent.retry')}</Button>} />}
    {state.unsupported && <p className="agent-settings-hint">{t('gatewayTrace.unsupported')}</p>}
    {state.pending ? <Spin /> : data && <>
      <div className="tt-pool-switch-overview">
        <section className="tt-pool-monitor-failover">
          <h3>{t('pool.trace.failover')}</h3>
          <p className="tt-pool-switch-note">{t('pool.monitor.switchRule')}</p>
          {switched > 0 ? <dl className="tt-request-totals tt-pool-switch-totals">
            <div><dt>{t('pool.trace.switched')}</dt><dd>{number.format(switched)}</dd></div>
            <div><dt>{t('gatewayTrace.recovered')}</dt><dd className={data.totals.recovered ? 'is-recovered' : undefined}>{number.format(data.totals.recovered)}</dd></div>
            {switchedFailed != null && <div><dt>{t('pool.trace.switchFailed')}</dt><dd className={switchedFailed ? 'is-failed' : undefined}>{number.format(switchedFailed)}</dd></div>}
            {switchedUncertain > 0 && <div><dt>{t('pool.trace.switchUncertain')}</dt><dd>{number.format(switchedUncertain)}</dd></div>}
          </dl> : <p className="tt-pool-switch-note">{t(data.totals.requests ? 'pool.monitor.noSwitches' : 'gatewayTrace.empty')}</p>}
          <div className="tt-pool-switch-footer">
            {switched > 0 && <Button type="primary" onClick={onOpenSwitches}>{t('pool.trace.viewSwitches')}</Button>}
            <Button type="text" onClick={onOpenPolicy}>{t('pool.monitor.switchPolicy')}<ChevronRight /></Button>
          </div>
        </section>
        {!!latest && <LatestSwitch record={latest} sources={sources} visible={visible} onOpen={() => onOpenRequest(latest.requestId)} />}
      </div>
      {data.totals.requests > 0 && <>
        <dl className="tt-request-totals tt-pool-request-totals">
          <div><dt>{t('gatewayTrace.requests')}</dt><dd>{number.format(data.totals.requests)}</dd></div>
          <div><dt>{t('gatewayTrace.success')}</dt><dd>{number.format(successfulRequests(data.totals))}</dd></div>
          <div><dt>{t('gatewayTrace.failed')}</dt><dd className={data.totals.failed ? 'is-failed' : undefined}>{number.format(data.totals.failed)}</dd></div>
          {data.duration && <div><dt>{t('pool.trace.p95')}</dt><dd>{duration.format(data.duration.p95)}</dd></div>}
        </dl>
        <div className="tt-request-charts tt-pool-monitor-charts">
          <section className="tt-request-trend"><AggregationTrend title={t('pool.monitor.requestTrend')} points={data.points} series={outcomes} /></section>
          {switched > 0 && <section className="tt-request-breakdown"><AggregationTrend title={t('pool.monitor.switchTrend')} points={data.points} series={switches} totals={data.totals} /></section>}
        </div>
      </>}
    </>}
  </section>
}
