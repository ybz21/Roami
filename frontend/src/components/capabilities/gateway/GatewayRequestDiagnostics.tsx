import { useState } from 'react'
import { useI18n } from '../../../i18n'
import { Button } from '../models/model-controls'
import {
  successfulRequests,
  type RequestCooldown,
  type RequestGroup,
  type RequestSample,
  type RequestSummary,
} from './gateway-request-api'
import type { ModelSource } from '../models/model-hub-api'

const initialRows = 8

export function formatDurationMs(value: number | null | undefined, locale: string): string {
  if (value === null || value === undefined || Number.isNaN(value)) return '-'
  if (value < 1000) {
    return new Intl.NumberFormat(locale, { style: 'unit', unit: 'millisecond', maximumFractionDigits: 1 }).format(value)
  }
  if (value < 60_000) {
    return new Intl.NumberFormat(locale, { style: 'unit', unit: 'second', maximumFractionDigits: 1 }).format(value / 1000)
  }
  const minutes = Math.floor(value / 60_000)
  const seconds = Math.round((value % 60_000) / 1000)
  return `${minutes}m ${seconds}s`
}

export function formatCompactTokens(value: number | null | undefined, locale: string): string {
  if (value === null || value === undefined || Number.isNaN(value)) return '-'
  return new Intl.NumberFormat(locale, { notation: 'compact', maximumFractionDigits: 1 }).format(value)
}

type RankTab = 'source' | 'model' | 'caller'
type SampleTab = 'failed' | 'slow' | 'switched'

export default function GatewayRequestDiagnostics({
  data,
  names,
  sources = [],
  onFilterModel,
  onFilterSource,
  onFilterCaller,
  onSelectSource,
  onSelectSample,
}: {
  data: RequestSummary
  names: ReadonlyMap<string, string>
  sources?: ModelSource[]
  onFilterModel?: (id: string) => void
  onFilterSource?: (id: string) => void
  onFilterCaller?: (id: string) => void
  onSelectSource?: (id: string) => void
  onSelectSample?: (sample: RequestSample) => void
}) {
  const { t, locale } = useI18n()
  const [rankTab, setRankTab] = useState<RankTab>('source')
  const [expanded, setExpanded] = useState(false)
  const defaultSampleTab: SampleTab = data.samples?.failed.length ? 'failed' : data.samples?.slow.length ? 'slow' : 'switched'
  const [sampleTab, setSampleTab] = useState<SampleTab>(defaultSampleTab)

  const count = new Intl.NumberFormat(locale)
  const rate = new Intl.NumberFormat(locale, { maximumSignificantDigits: 3 })
  const percent = new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 1 })
  const clock = new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })
  const sourceNames = new Map(sources.map(source => [source.id, source.name]))
  const cooldownMap = new Map<string, RequestCooldown>((data.live?.cooldowns || []).map(item => [item.sourceId, item]))
  const durationSeconds = Math.max(1, (data.range.to - data.range.from) / 1000)
  const successTotal = successfulRequests(data.totals)

  const callerName = (id: string) => (id === 'external' ? t('hub.gateway.externalClient') : id || t('gatewayTrace.noSource'))
  const sourceName = (id: string) => (id ? sourceNames.get(id) || id : t('gatewayTrace.noSource'))
  const modelName = (id: string) => names.get(id) || id

  const avgInput = data.tokens.samples > 0 ? data.tokens.input / data.tokens.samples : 0
  const avgOutput = data.tokens.samples > 0 ? data.tokens.output / data.tokens.samples : 0
  const cachedTokens = data.tokens.cached || 0
  const cacheRate = data.tokens.input > 0 ? cachedTokens / data.tokens.input : 0

  const rankGroups: RequestGroup[] =
    rankTab === 'source' ? data.bySource : rankTab === 'model' ? data.byModel : data.byCaller || []
  const rankTotal = Math.max(1, rankGroups.reduce((sum, item) => sum + item.totals.requests, 0))
  const rankLabel =
    rankTab === 'source' ? t('gatewayTrace.bySource') : rankTab === 'model' ? t('gatewayTrace.byModel') : t('gatewayTrace.byCaller')
  const rankDimension =
    rankTab === 'source' ? t('hub.source') : rankTab === 'model' ? t('monitor.model') : t('gatewayTrace.caller')
  const rowName = (id: string) => (rankTab === 'source' ? sourceName(id) : rankTab === 'model' ? modelName(id) : callerName(id))

  const samples = data.samples ? data.samples[sampleTab] || [] : []

  return <>
    <div className="tt-request-panels">
      <section className="tt-request-panel">
        <h3>{t('gatewayTrace.latency')}</h3>
        <table className="tt-request-metric-table tt-request-latency" aria-label={t('gatewayTrace.latency')}>
          <thead><tr>
            <th scope="col">{t('monitor.metric')}</th>
            {[50, 95, 99].map(value => <th scope="col" key={value}>{t('gatewayTrace.percentile', { value })}</th>)}
          </tr></thead>
          <tbody>
            <tr>
              <th scope="row">{t('gatewayTrace.firstTokenLatency')}{data.firstToken && <small>{t('gatewayTrace.samples', { count: count.format(data.firstToken.samples) })}</small>}</th>
              {data.firstToken ? <>
                <td className={data.firstToken.p50 > 5000 ? 'is-warn' : undefined}>{formatDurationMs(data.firstToken.p50, locale)}</td>
                <td className={data.firstToken.p95 > 10000 ? 'is-failed' : data.firstToken.p95 > 4000 ? 'is-warn' : undefined}>{formatDurationMs(data.firstToken.p95, locale)}</td>
                <td className={data.firstToken.p99 > 15000 ? 'is-failed' : undefined}>{formatDurationMs(data.firstToken.p99, locale)}</td>
              </> : <td colSpan={3}>{t('gatewayTrace.noSamples')}</td>}
            </tr>
            <tr>
              <th scope="row">{t('gatewayTrace.outputSpeed')}{data.outputSpeed && <small>{t('gatewayTrace.samples', { count: count.format(data.outputSpeed.samples) })}</small>}</th>
              {data.outputSpeed ? <>
                <td className="is-recovered">{t('gatewayTrace.outputSpeedShort', { value: rate.format(data.outputSpeed.p50) })}</td>
                <td>{t('gatewayTrace.outputSpeedShort', { value: rate.format(data.outputSpeed.p95) })}</td>
                <td>{t('gatewayTrace.outputSpeedShort', { value: rate.format(data.outputSpeed.p99) })}</td>
              </> : <td colSpan={3}>{t('gatewayTrace.noSamples')}</td>}
            </tr>
            <tr>
              <th scope="row">{t('gatewayTrace.totalLatency')}{data.duration && <small>{t('gatewayTrace.samples', { count: count.format(data.duration.samples) })}</small>}</th>
              {data.duration ? <>
                <td>{formatDurationMs(data.duration.p50, locale)}</td>
                <td className={data.duration.p95 > 60000 ? 'is-failed' : undefined}>{formatDurationMs(data.duration.p95, locale)}</td>
                <td className={data.duration.p99 > 60000 ? 'is-failed' : undefined}>{formatDurationMs(data.duration.p99, locale)}</td>
              </> : <td colSpan={3}>{t('gatewayTrace.noSamples')}</td>}
            </tr>
          </tbody>
        </table>
        <p className="agent-settings-hint">{t('gatewayTrace.latencyScope')}</p>
      </section>

      <section className="tt-request-panel">
        <h3>{t('gatewayTrace.tokenThroughput')}</h3>
        {data.tokens.samples > 0 ? <>
          <dl className="tt-request-throughput">
            <div>
              <dt>{t('gatewayTrace.inputTokens')}</dt>
              <dd>{t('gatewayTrace.tokensPerSecond', { value: rate.format(data.tokens.input / durationSeconds) })}</dd>
              <dd><small>{t('gatewayTrace.tokenCount', { count: count.format(data.tokens.input) })} · {t('gatewayTrace.avgInput')} {formatCompactTokens(avgInput, locale)}</small></dd>
            </div>
            <div>
              <dt>{t('gatewayTrace.outputTokens')}</dt>
              <dd>{t('gatewayTrace.tokensPerSecond', { value: rate.format(data.tokens.output / durationSeconds) })}</dd>
              <dd><small>{t('gatewayTrace.tokenCount', { count: count.format(data.tokens.output) })} · {t('gatewayTrace.avgOutput')} {formatCompactTokens(avgOutput, locale)}</small></dd>
            </div>
          </dl>
          {cachedTokens > 0 && <div className="tt-request-cache">
            <div className="tt-request-cache-head">
              <span>{t('gatewayTrace.cacheHitTitle')}</span>
              <strong>{t('gatewayTrace.cacheHitDetail', { rate: percent.format(cacheRate), count: formatCompactTokens(cachedTokens, locale) })}</strong>
            </div>
            <div className="tt-request-outcome-track" aria-hidden="true">
              <i className={cacheRate < 0.2 ? 'is-warn' : 'is-recovered'} style={{ width: Math.min(100, cacheRate * 100) + '%' }} />
            </div>
          </div>}
          <p className="agent-settings-hint">{t('gatewayTrace.tokenCoverage', { count: count.format(data.tokens.samples), total: count.format(successTotal) })}</p>
        </> : <p className="agent-settings-hint">{t('gatewayTrace.noUsage')}</p>}
      </section>
    </div>

    <section className="tt-request-section-block" aria-label={t('gatewayTrace.rankingTitle')}>
      <div className="tt-request-section-head">
        <h3>{t('gatewayTrace.rankingTitle')}</h3>
        <div className="tt-request-seg" role="group" aria-label={t('gatewayTrace.rankingTitle')}>
          {(['source', 'model', 'caller'] as const).map(tab => (
            <button
              key={tab}
              type="button"
              className={rankTab === tab ? 'is-active' : undefined}
              aria-pressed={rankTab === tab}
              onClick={() => { setRankTab(tab); setExpanded(false) }}
            >
              {tab === 'source' ? t('gatewayTrace.bySource') : tab === 'model' ? t('gatewayTrace.byModel') : t('gatewayTrace.byCaller')}
            </button>
          ))}
        </div>
      </div>
      <div className="tt-request-table-scroll">
        <table className="tt-request-metric-table tt-request-rank-table" aria-label={rankLabel}>
          <thead><tr>
            <th scope="col">{rankDimension}</th>
            <th scope="col">{t('gatewayTrace.requests')}</th>
            <th scope="col">{t('gatewayTrace.successRate')}</th>
            <th scope="col">{t('gatewayTrace.switches')}</th>
            <th scope="col">{t('gatewayTrace.ttftP50P95')}</th>
            <th scope="col">{t('gatewayTrace.outputSpeed')}</th>
            <th scope="col">{t('gatewayTrace.avgContext')}</th>
            <th scope="col"><span className="sr-only">{t('gatewayTrace.filterAction')}</span></th>
          </tr></thead>
          <tbody>
            {rankGroups.slice(0, expanded ? rankGroups.length : initialRows).map(group => {
              const { id, totals } = group
              const sr = totals.requests > 0 ? successfulRequests(totals) / totals.requests : 0
              const switches = totals.sameSource + totals.crossSource
              const cooldown = rankTab === 'source' ? cooldownMap.get(id) : undefined
              const remainSec = cooldown ? Math.max(1, Math.ceil((cooldown.until - data.now) / 1000)) : 0
              const dotClass = cooldown ? 'is-warn' : totals.failed > 0 ? 'is-failed' : 'is-recovered'
              const sharePct = (totals.requests / rankTotal) * 100
              return <tr key={id || '__empty'}>
                <th scope="row">
                  <span className="tt-request-entity">
                    <span className={'tt-request-dot ' + dotClass} aria-hidden="true" />
                    <span>{rowName(id)}</span>
                    {cooldown && <span className="tt-request-badge is-warn">{t('gatewayTrace.cooldownBadge', { status: String(cooldown.status || 429), seconds: String(remainSec) })}</span>}
                  </span>
                </th>
                <td>
                  <span className="tt-request-share">
                    <span>{count.format(totals.requests)}</span>
                    <span className="tt-request-minibar" aria-hidden="true"><i style={{ width: sharePct + '%' }} /></span>
                  </span>
                </td>
                <td className={sr < 0.99 ? 'is-warn' : 'is-recovered'}>{percent.format(sr)}</td>
                <td className={switches > 0 ? 'is-warn' : undefined}>{count.format(switches)}</td>
                <td>
                  {group.firstTokenP50 != null
                    ? <>{formatDurationMs(group.firstTokenP50, locale)} / <span className={(group.firstTokenP95 || 0) > 10000 ? 'is-failed' : (group.firstTokenP95 || 0) > 4000 ? 'is-warn' : undefined}>{formatDurationMs(group.firstTokenP95, locale)}</span></>
                    : '-'}
                </td>
                <td>{group.outputSpeedP50 != null ? t('gatewayTrace.outputSpeedShort', { value: rate.format(group.outputSpeedP50) }) : '-'}</td>
                <td className={(group.avgInputTokens || 0) > 100000 ? 'is-warn' : undefined}>{formatCompactTokens(group.avgInputTokens, locale)}</td>
                <td>
                  <span className="tt-request-row-acts">
                    {rankTab === 'model' && id && onFilterModel && (
                      <button type="button" className="tt-act" onClick={() => onFilterModel(id)}>{t('gatewayTrace.filterAction')}</button>
                    )}
                    {rankTab === 'caller' && id && onFilterCaller && (
                      <button type="button" className="tt-act" onClick={() => onFilterCaller(id)}>{t('gatewayTrace.filterAction')}</button>
                    )}
                    {rankTab === 'source' && id && onSelectSource && (
                      <button type="button" className="tt-act" onClick={() => onSelectSource(id)}>{t('gatewayTrace.sourceHealthAction')}</button>
                    )}
                    {rankTab === 'source' && id && !onSelectSource && onFilterSource && (
                      <button type="button" className="tt-act" onClick={() => onFilterSource(id)}>{t('gatewayTrace.filterAction')}</button>
                    )}
                  </span>
                </td>
              </tr>
            })}
          </tbody>
        </table>
      </div>
      {rankGroups.length > initialRows && <Button type="text" aria-expanded={expanded} onClick={() => setExpanded(current => !current)}>
        {t(expanded ? 'gatewayTrace.showFewerGroups' : 'gatewayTrace.showAllGroups', { count: count.format(rankGroups.length) })}
      </Button>}
    </section>

    {data.samples && (data.samples.failed.length > 0 || data.samples.slow.length > 0 || data.samples.switched.length > 0) && (
      <section className="tt-request-section-block" aria-label={t('gatewayTrace.samplesTitle')}>
        <div className="tt-request-section-head">
          <h3>{t('gatewayTrace.samplesTitle')}</h3>
          <div className="tt-request-seg" role="group" aria-label={t('gatewayTrace.samplesTitle')}>
            {(['failed', 'slow', 'switched'] as const).map(tab => (
              <button
                key={tab}
                type="button"
                className={sampleTab === tab ? 'is-active' : undefined}
                aria-pressed={sampleTab === tab}
                onClick={() => setSampleTab(tab)}
              >
                {tab === 'failed' ? t('gatewayTrace.samplesFailed') : tab === 'slow' ? t('gatewayTrace.samplesSlow') : t('gatewayTrace.samplesSwitched')}
              </button>
            ))}
          </div>
        </div>
        {samples.length > 0 ? <div className="tt-request-table-scroll">
          <table className="tt-request-metric-table tt-request-rank-table" aria-label={t('gatewayTrace.samplesTitle')}>
            <thead><tr>
              <th scope="col">{t('gatewayTrace.timeCol')}</th>
              <th scope="col">{t('monitor.model')}</th>
              <th scope="col">{t('gatewayTrace.caller')}</th>
              <th scope="col">{t('gatewayTrace.latencyCol')}</th>
              <th scope="col">{t('gatewayTrace.inputCol')}</th>
              <th scope="col">{t('gatewayTrace.summaryCol')}</th>
            </tr></thead>
            <tbody>
              {samples.map(sample => (
                <tr
                  key={sample.requestId}
                  className={onSelectSample ? 'is-clickable' : undefined}
                  onClick={onSelectSample ? () => onSelectSample(sample) : undefined}
                >
                  <th scope="row">{clock.format(sample.at)}</th>
                  <td style={{ textAlign: 'start' }}>
                    {modelName(sample.routeId) || sample.model}
                    <small>{sourceName(sample.sourceId)}</small>
                  </td>
                  <td>{callerName(sample.caller)}</td>
                  <td>
                    <span className={(sample.firstTokenMs || 0) > 10000 ? 'is-failed' : undefined}>{formatDurationMs(sample.firstTokenMs, locale)}</span>
                    {' / '}
                    {formatDurationMs(sample.durationMs, locale)}
                  </td>
                  <td className={(sample.inputTokens || 0) > 100000 ? 'is-warn' : undefined}>{sample.inputTokens ? formatCompactTokens(sample.inputTokens, locale) : '-'}</td>
                  <td className={sample.reason ? 'is-failed' : undefined}>
                    {sample.reason
                      ? t('gatewayTrace.' + (sample.reason === 'quota' ? 'reason.quota' : sample.reason))
                      : sample.switch === 'source'
                        ? t('gatewayTrace.crossSourceSwitch')
                        : sample.switch === 'model'
                          ? t('gatewayTrace.sameSourceSwitch')
                          : t('gatewayTrace.' + sample.outcome)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div> : <p className="agent-settings-hint">{t('gatewayTrace.samplesEmpty')}</p>}
      </section>
    )}
  </>
}
