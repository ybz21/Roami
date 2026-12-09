import { useEffect, useId, useRef, useState } from 'react'
import { Alert, Button, Input, Pagination, Select, Spin } from 'antd'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import { ChevronRight, SearchIcon } from '../../../icons'
import BackButton from '../../BackButton'
import MobileSubPage from '../../MobileSubPage'
import { useGatewayAgentNames } from '../gateway/gateway-agent'
import { ModelCharges } from '../../settings/model-charges'
import { gatewayTotals, gatewayUsage, type GatewayGroup } from '../../settings/local-model-gateway'
import { ModelUsageChart } from '../../settings/model-usage-chart'
import type { GatewaySettingsController } from '../../settings/gateway-settings'
import { initialUsageFilters, usageFilterQuery, useUsageWorkspace, type UsageFilters, type UsageWorkspaceData } from './model-usage-workspace-state'
import { sourceModelName, type ModelSource } from './model-hub-api'
import ModelUsageQuota from './ModelUsageQuota'
import './model-usage-workspace.css'

type Call = UsageWorkspaceData['recent'][number]
export default function ModelUsageWorkspace({ mode, controller: c, sources, onAudit, onOverview, onRequestAudit, active = true }: { mode: 'overview' | 'audit'; active?: boolean; controller: GatewaySettingsController; sources: ModelSource[]; onAudit: (query: string) => void; onOverview?: () => void; onRequestAudit?: () => void }) {
  const { t, locale } = useI18n(), { phone } = useLayout()
  const rangeName = useId()
  const gatewayAgentNames = useGatewayAgentNames(active)
  const [overviewFilters, setOverviewFilters] = useState(initialUsageFilters), [auditFilters,setAuditFilters]=useState(initialUsageFilters), [search, setSearch] = useState(() => initialUsageFilters().search)
  const filters = mode==='audit'?auditFilters:overviewFilters, setFilters = mode==='audit'?setAuditFilters:setOverviewFilters
  const [grain,setGrain]=useState('hour'),[point,setPoint]=useState(''),[focusedKey,setFocus]=useState<string|null>(null)
  const [group, setGroup] = useState<'sourceId' | 'agentKind' | 'model' | 'total'>('model'), [metric, setMetric] = useState('requests')
  const [sort, setSort] = useState('requests'), [descending, setDescending] = useState(true), [filtersOpen, setFiltersOpen] = useState(false)
  const scroll = useRef<HTMLDivElement>(null)
  const [selected, setSelected] = useState<Call | null>(null), lastButton = useRef<HTMLButtonElement | null>(null)
  const invalidDates = filters.days === -1 && (!filters.start || !filters.end || filters.start > filters.end)
  const state = useUsageWorkspace(mode, filters, c.usageVersion, !active || !!selected || invalidDates), data = invalidDates ? undefined : state.data
  useEffect(() => { if(mode!=='audit')return;const timer = setTimeout(() => setFilters(value => value.search === search ? value : { ...value, search, page: 1 }), 300); return () => clearTimeout(timer) }, [search,mode])
  useEffect(() => { setSelected(null) }, [mode, c.usageVersion])
  useEffect(() => { if (scroll.current) scroll.current.scrollTop = 0 }, [mode])
  const close = () => { setSelected(null); setTimeout(() => lastButton.current?.focus({ preventScroll: true }), 0) }
  useEffect(() => { const key = (event: KeyboardEvent) => { if (event.key === 'Escape') close() }; window.addEventListener('keydown', key); return () => window.removeEventListener('keydown', key) }, [])
  const update = (patch: Partial<UsageFilters>) => { if(mode==='overview')setPoint(''); setFilters(previous => ({ ...previous,...(patch.days!==undefined||patch.start!==undefined||patch.end!==undefined?{day:'',hour:''}:{}), ...patch, page: 1 })); setSelected(null) }
  const selectRange = (days: number) => {
    setGrain(days === 1 ? 'hour' : 'day')
    update(days === -1
      ? { days, start: filters.start || data?.from || '', end: filters.end || data?.to || '' }
      : { days, start: '', end: '' })
  }
  const clear = () => { setSearch(''); update({ sourceId: '', agentKind: '', model: '', source: '', state: '', search: '', day:'', hour:'' }) }
  const count = (value: number) => new Intl.NumberFormat(locale).format(value)
  const short = (value: number) => new Intl.NumberFormat(locale, { notation: 'compact', maximumFractionDigits: 2 }).format(value)
  const day = (value: string) => new Intl.DateTimeFormat(locale, { month: 'short', day: 'numeric', timeZone: 'UTC' }).format(new Date(value + 'T00:00:00Z'))
  const sourceName = (id: string) => sources.find(source => source.id === id)?.name || id || t('modelUsage.unattributed')
  const agentName = (kind: string) => gatewayAgentNames[kind] || (kind === 'external' ? t('hub.gateway.externalClient') : kind || t('modelUsage.unattributed'))
  const sourceValue = (id: string) => id ? 'id:' + id : 'unknown'
  const label = (key: string) => t(key === 'cost' ? 'agent.usage.cost' : 'agent.usage.' + ({ totalTokens: 'totalTokens', inputTokens: 'input', outputTokens: 'output', cacheReadTokens: 'cache', requests: 'totalRequests' }[key] || key))
  const totals = gatewayTotals(data?.groups || [], c.saved?.currency), today = gatewayTotals(data?.today || [], c.saved?.currency)
  const currencies = [...new Set(totals.charges.map(charge => charge.currency))]
  const metrics = ['totalTokens', 'inputTokens', 'outputTokens', 'cacheReadTokens', 'requests', ...currencies]
  const activeMetric = metrics.includes(metric) ? metric : 'requests'
  const metricLabel = currencies.includes(activeMetric) ? t('agent.usage.cost') + ' · ' + activeMetric : label(activeMetric)
  type Totals = ReturnType<typeof gatewayTotals>
  const metricValue = (value: Totals) => currencies.includes(activeMetric) ? Number(value.charges.find(charge => charge.currency === activeMetric)?.amount || 0) : value[activeMetric as 'totalTokens']
  const metricText = (value: number) => currencies.includes(activeMetric) ? new Intl.NumberFormat(locale, { style: 'currency', currency: activeMetric }).format(value) : short(value)
  const groupByModelAndSource = mode === 'overview' && group === 'model'
  const groupKey = (row: GatewayGroup) => {
    if (groupByModelAndSource) return JSON.stringify([row.model, row.sourceId || ''])
    return group === 'total' ? 'total' : row[group] || ''
  }
  const analysisRows=mode==='overview'&&grain==='hour'?(data?.hourly||[]):data?.groups||[]
  const rowsByGroup = new Map<string, GatewayGroup[]>()
  for (const row of analysisRows) {
    const key = groupKey(row)
    const rows = rowsByGroup.get(key)
    if (rows) rows.push(row)
    else rowsByGroup.set(key, [row])
  }
  const groups = [...rowsByGroup].map(([key, rows]) => {
    const { model, sourceId = '' } = rows[0]
    return { key, model, sourceId, ...gatewayTotals(rows) }
  })
  const focusedGroup = groups.find(row => row.key === focusedKey)
  const focus = focusedGroup?.key ?? null
  const sortValue = (row: Totals) => sort === 'metric' ? metricValue(row) : row[sort as 'totalTokens']
  groups.sort((a, b) => (sortValue(b) - sortValue(a)) * (descending ? 1 : -1) || a.key.localeCompare(b.key))
  const groupName = ({ key, model, sourceId }: typeof groups[number]) => {
    if (groupByModelAndSource) {
      const source = sources.find(source => source.id === sourceId)
      return sourceModelName(source ?? { id: sourceId || t('modelUsage.unattributed') }, model)
    }
    return group === 'sourceId' ? sourceName(key) : group === 'agentKind' ? agentName(key) : group === 'total' ? t('modelUsage.by.total') : key
  }
  const incomplete = (row: Totals) => row.pending > 0 || row.unknown > 0
  const tokens = (row: Totals) => row.missingUsage + row.pending > 0 ? t('agent.usage.knownTokens', { count: count(row.totalTokens) }) : count(row.totalTokens)
  const fees = (row: Totals) => <ModelCharges charges={row.charges} estimatedCharges={[]} incomplete={incomplete(row)} />
  const drill = (patch: Partial<UsageFilters>) => { const next={...overviewFilters,...patch,state:'',search:'',page:1};setAuditFilters(next);setSearch('');onAudit(usageFilterQuery(next)) }
  const groupFilter = (): Partial<UsageFilters> => {
    if (!focusedGroup || group === 'total') return {}
    if (groupByModelAndSource) return { model: focusedGroup.model, sourceId: sourceValue(focusedGroup.sourceId) }
    return group === 'sourceId' ? { sourceId: sourceValue(focusedGroup.key) } : { [group]: focusedGroup.key }
  }
    const activeFilters = [filters.sourceId, filters.agentKind, filters.model, filters.source].filter(Boolean).length
  const select = (name: string, value: string, options: { value: string; label: string }[], onChange: (value: string) => void) => <label className="model-usage-field"><span>{name}</span><Select virtual={false} aria-label={name} value={value} options={options} onChange={onChange} /></label>
  const withCurrent = (options: string[], value: string) => [...new Set([...options, ...(value ? [value] : [])])]
  const filtersView = <>
    <div className="model-usage-toolbar">
      <div className="model-usage-range" role="radiogroup" aria-label={t('agent.usage.range')}>
        {[1, 7, 30, -1].map(days => <label key={days} className="model-usage-range-option">
          <input type="radio" name={rangeName} value={days} checked={filters.days === days} onChange={() => selectRange(days)} />
          {t(days === -1 ? 'modelUsage.custom' : days === 1 ? 'modelUsage.today' : 'agent.usage.range.' + days)}
        </label>)}
      </div>
      {data && <span className="model-usage-period">{day(data.from)} – {day(data.to)} · {data.timezone}</span>}
      {phone && <Button aria-expanded={filtersOpen} icon={<SearchIcon />} onClick={() => setFiltersOpen(!filtersOpen)}>{t('modelUsage.filters')}{activeFilters ? ` (${count(activeFilters)})` : ''}</Button>}
    </div>
    {filters.days === -1 && <div className="model-usage-dates"><label className="model-usage-field"><span>{t('modelUsage.start')}</span><Input type="date" value={filters.start} max={data?.day} onChange={event => update({ start: event.target.value })} /></label><label className="model-usage-field"><span>{t('modelUsage.end')}</span><Input type="date" value={filters.end} max={data?.day} onChange={event => update({ end: event.target.value })} /></label></div>}
    <div className={'model-usage-filters' + (filtersOpen ? ' is-open' : '')}>
      {select(t('modelUsage.source'), filters.sourceId, [{ value: '', label: t('modelUsage.allSources') }, ...withCurrent((data?.options.sources || []).map(sourceValue), filters.sourceId).map(value => ({ value, label: value === 'unknown' ? t('modelUsage.unattributed') : sourceName(value.slice(3)) }))], sourceId => update({ sourceId }))}
      {select(t('hub.billing.agent'), filters.agentKind, [{ value: '', label: t('hub.billing.all') }, ...withCurrent(data?.options.agents || [], filters.agentKind).map(value => ({ value, label: agentName(value) }))], agentKind => update({ agentKind }))}
      {select(t('modelUsage.model'), filters.model, [{ value: '', label: t('modelUsage.allModels') }, ...withCurrent(data?.options.models || [], filters.model).map(value => ({ value, label: value }))], model => update({ model }))}
      {select(t('agent.usage.source'), filters.source, ['', 'rsi', 'other'].map(value => ({ value, label: t('agent.usage.source.' + (value || 'all')) })), source => update({ source }))}
    </div>
    {(activeFilters > 0 || filters.state || filters.search || filters.day || filters.hour !== '') && <div className="model-usage-selection">{filters.sourceId && <span>{filters.sourceId === 'unknown' ? t('modelUsage.unattributed') : sourceName(filters.sourceId.slice(3))}</span>}{filters.agentKind && <span>{agentName(filters.agentKind)}</span>}{filters.model && <span>{filters.model}</span>}{filters.day && <span>{day(filters.day)}{filters.hour !== '' ? ' · '+filters.hour.padStart(2,'0')+':00' : ''}</span>}<Button type="text" onClick={clear}>{t('modelUsage.clear')}</Button></div>}
  </>
  const sortHeader = (key: string, text: string) => <th aria-sort={sort === key ? descending ? 'descending' : 'ascending' : 'none'}><button type="button" className="model-usage-sort" onClick={() => { setSort(key); setDescending(sort === key ? !descending : true) }}>{text}</button></th>
  const dateTime = (value: number) => new Intl.DateTimeFormat(locale, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', timeZone: data?.timezone }).format(value)
  const stateText = (call: Call) => t('agent.proxy.state.' + call.state)
  const callTokens = (value: number | null) => value === null ? t('agent.gateway.tokenUnknown') : count(value)
  const callFees = (call: Call) => <ModelCharges charges={call.cost === null ? [] : [{ currency: call.currency, amount: call.cost }]} estimatedCharges={[]} />
  const callDetails = selected && <div className="model-usage-call-body"><h3>{selected.model}</h3><p className="agent-settings-hint">{sourceName(selected.sourceId || '')} · {agentName(selected.agentKind || '')}</p><span className={'model-usage-state ' + selected.state}>{stateText(selected)}</span>
    <dl>{[[t('agent.gateway.callId'), selected.id], [t('agent.gateway.requestId'), selected.requestId], [t('agent.gateway.upstreamRequestId'), selected.upstreamRequestId], [t('agent.gateway.sessionId'), selected.sessionId], [t('agent.gateway.routeId'), selected.routeId], [t('agent.gateway.sourceId'), selected.sourceId], [t('agent.usage.time'), dateTime(selected.startedMs)], [t('modelUsage.duration'), selected.finishedMs == null ? t('agent.gateway.tokenUnknown') : new Intl.NumberFormat(locale, { style: 'unit', unit: 'second', maximumFractionDigits: 2 }).format(Math.max(0, selected.finishedMs - selected.startedMs) / 1000)], [t('agent.gateway.httpStatus'), selected.httpStatus ? count(selected.httpStatus) : t('agent.gateway.noResponse')]].filter(([, value]) => value).map(([name, value]) => <div key={name}><dt>{name}</dt><dd>{value}</dd></div>)}</dl>
    <section><h4>{t('modelUsage.receipt')}</h4><dl><div><dt>{t('agent.usage.totalTokens')}</dt><dd>{selected.inputTokens === null || selected.outputTokens === null ? t('agent.gateway.tokenUnknown') : count(selected.inputTokens + selected.outputTokens)}</dd></div>{(['inputTokens', 'outputTokens', 'cacheReadTokens'] as const).map(key => <div key={key}><dt>{label(key)}</dt><dd>{callTokens(selected[key])}</dd></div>)}</dl><p className="agent-settings-hint">{t('modelUsage.cacheHint')}</p></section>
    <section><h4>{t('agent.usage.cost')}</h4>{callFees(selected)}<p className="agent-settings-hint">{t('modelUsage.costHint')}</p>{selected.price && <><h4>{t('modelUsage.priceSnapshot', { currency: selected.currency })}</h4><dl>{([['input_per_million', 'modelUsage.uncached'], ['cache_read_per_million', 'agent.usage.cache'], ['output_per_million', 'agent.usage.output']] as const).map(([key, name]) => <div key={key}><dt>{t(name)}</dt><dd>{new Intl.NumberFormat(locale, { maximumFractionDigits: 9 }).format(selected.price![key])}</dd></div>)}</dl></>}{selected.state === 'unknown' && <Button onClick={() => c.openReconcile(gatewayUsage({ ...data!, recent: [selected] }, c.saved?.currency || 'USD').recent[0])}>{t('agent.gateway.reconcile')}</Button>}</section>
    {(selected.errorCode || selected.reconciliation) && <details><summary>{t('agent.gateway.callDetails')}</summary>{selected.errorCode && <code>{selected.errorCode}</code>}{selected.reconciliation && <p>{selected.reconciliation}</p>}</details>}
  </div>
  const colors=['--accent-solid','--ok-solid','--warn','--danger','--text-dim']
  const ranked=[...groups].sort((a,b)=>metricValue(b)-metricValue(a)||a.key.localeCompare(b.key))
  const shown=focus===null?ranked.slice(0,4):ranked.filter(row=>row.key===focus)
  const hasOther=focus===null&&ranked.length>4
  const series=[...shown.map(row=>({label:groupName(row),color:colors[Math.min(ranked.findIndex(item=>item.key===row.key),4)]})),...(hasOther?[{label:t('agent.usage.otherModels'),color:colors[4]}]:[])]
  const selectedDay=filters.day||data?.hourlyDay||data?.to||''
  const days:string[]=[]
  if(data){for(let date=new Date(data.from+'T00:00:00Z');date.toISOString().slice(0,10)<=data.to;date.setUTCDate(date.getUTCDate()+1))days.push(date.toISOString().slice(0,10))}
  const pointRows=(key:string)=>analysisRows.filter(row=>(grain==='hour'?String(row.hour):row.day)===key&&(focus===null||groupKey(row)===focus))
  const chartPoints=(grain==='hour'?Array.from({length:24},(_,hour)=>String(hour)):days.slice(-90)).map(key=>{
    const rows=pointRows(key),total=metricValue(gatewayTotals(rows)),values=shown.map(item=>metricValue(gatewayTotals(rows.filter(row=>groupKey(row)===item.key))))
    if(hasOther)values.push(metricValue(gatewayTotals(rows.filter(row=>!shown.some(item=>item.key===groupKey(row))))))
    return {key,label:grain==='hour'?key.padStart(2,'0')+':00':day(key),total,values,totalText:metricText(total),valueTexts:values.map(metricText)}
  })
  const selectedRows=point?pointRows(point):analysisRows.filter(row=>focus===null||groupKey(row)===focus)
  const selectedTotals=gatewayTotals(selectedRows)
  const openAudit=()=>drill({...groupFilter(),...(point?(grain==='hour'?{days:-1,start:selectedDay,end:selectedDay,day:selectedDay,hour:point}:{days:-1,start:point,end:point,day:point,hour:''}):grain==='hour'?{days:-1,start:selectedDay,end:selectedDay,day:selectedDay,hour:''}:{day:'',hour:''})})
  const groupControls=select(t('modelUsage.groupBy'),group,['model','sourceId','agentKind','total'].map(value=>({value,label:t('modelUsage.by.'+value)})),value=>{setGroup(value as typeof group);setFocus(null);setPoint('')})
  const breakdown=<section className="model-usage-breakdown"><div className="model-usage-heading"><h3>{t('modelUsage.breakdown')}</h3>{groupControls}</div>
    {groups.length ? <><div className="model-usage-table-wrap"><table className="model-usage-group-table"><thead><tr><th>{t('modelUsage.by.' + group)}</th>{sortHeader('totalTokens', label('totalTokens'))}{sortHeader('requests', label('requests'))}{sortHeader('inputTokens', label('inputTokens'))}{sortHeader('outputTokens', label('outputTokens'))}{sortHeader('cacheReadTokens', label('cacheReadTokens'))}<th>{t('agent.usage.cost')}</th><th>{t('modelUsage.share')}</th></tr></thead><tbody>{groups.map(row=><tr key={row.key}><td>{groupName(row)}</td><td>{tokens(row)}</td><td>{count(row.requests)}</td><td>{count(row.inputTokens)}</td><td>{count(row.outputTokens)}</td><td>{count(row.cacheReadTokens)}</td><td>{fees(row)}</td><td>{new Intl.NumberFormat(locale,{style:'percent',maximumFractionDigits:1}).format(metricValue(totals)?metricValue(row)/metricValue(totals):0)}</td></tr>)}</tbody></table></div><div className="model-usage-group-cards">{groups.map(row=><div key={row.key}><strong>{groupName(row)}</strong><span>{tokens(row)} · {count(row.requests)} {t('agent.proxy.requests')}</span>{fees(row)}</div>)}</div></>:<p className="agent-settings-hint">{t('agent.usage.empty')}</p>}
  </section>

  const requestAuditAction = mode === 'audit' && onRequestAudit && <Button onClick={onRequestAudit}>{t('gatewayTrace.audit')}</Button>
  return <div className="model-usage-workspace" hidden={!active}><div className="model-usage-main"><div ref={scroll} className="model-usage-scroll" aria-busy={state.loading}>
    {!phone && <div className="tt-pagehead">{mode==='audit'&&onOverview&&<BackButton onClick={onOverview}/>}<div className="ttl"><h2>{t(mode === 'overview' ? 'hub.tab.usage' : 'hub.tab.audit')}</h2></div>{requestAuditAction && <div className="acts">{requestAuditAction}</div>}</div>}
    {phone && mode === 'audit' && <div className="model-usage-audit-back">{onOverview && <><BackButton onClick={onOverview}/><span>{t('hub.tab.usage')}</span></>}{requestAuditAction}</div>}
    {c.error && <Alert type="error" message={c.error} action={<Button onClick={c.retry}>{t('agent.retry')}</Button>} />}
    {filtersView}{data && data.archived > 0 && data.accountingTimezone && data.accountingTimezone !== data.timezone && <p className="agent-settings-hint">{t('modelUsage.archivedTimezone', { timezone: data.accountingTimezone })}</p>}{invalidDates && <Alert type="error" message={t('modelUsage.invalidDates')} />}{state.failed && <Alert role="alert" type="error" message={t('agent.proxy.loadFailed')} action={<Button onClick={state.retry}>{t('agent.retry')}</Button>} />}
    {mode === 'audit' && <div className="model-usage-audit-controls"><p className="agent-settings-hint">{t('agent.gateway.retention', { days: count((data?.detailRetentionHours || 48) / 24) })}</p><div className="model-usage-search"><Input aria-label={t('modelUsage.search')} placeholder={t('modelUsage.search')} prefix={<SearchIcon />} value={search} onChange={event => setSearch(event.target.value)} />{select(t('modelUsage.state'), filters.state, [{ value: '', label: t('modelUsage.allStates') }, ...['known', 'unknown', 'pending', 'failed'].map(value => ({ value, label: t('agent.proxy.state.' + value) }))], value => update({ state: value }))}</div></div>}
    {!data && !state.failed && !invalidDates && <Spin />}
    {data && (mode === 'overview' ? <><div className="agent-proxy-totals model-usage-totals"><div><span>{t('agent.usage.totalRequests')}</span><strong>{count(totals.requests)}</strong></div><div><span>{t('agent.usage.totalTokens')}</span><strong>{tokens(totals)}</strong></div><div><span>{t('agent.usage.totalCost')}</span><strong>{fees(totals)}</strong></div></div>
    {(totals.missingUsage > 0 || incomplete(totals)) && <p className="agent-settings-hint">{t('modelUsage.incomplete', { missing: count(totals.missingUsage), unknown: count(totals.unknown), pending: count(totals.pending) })}</p>}
    <ModelUsageQuota controller={c} today={data ? today : undefined} totals={totals} timezone={data?.accountingTimezone} /><section className="model-usage-trend"><div className="model-usage-heading"><h3>{t('modelUsage.trend')}</h3><div className="model-usage-chart-controls">{groupControls}{select(t('agent.usage.chartMetric'),activeMetric,metrics.map(value=>({value,label:currencies.includes(value)?t('agent.usage.cost')+' · '+value:label(value)})),setMetric)}{select(t('modelUsage.grain'),grain,['hour','day'].map(value=>({value,label:t('modelUsage.grain.'+value)})),value=>{setGrain(value);setPoint('')})}{grain==='hour'&&select(t('modelUsage.hourDate'),selectedDay,days.map(value=>({value,label:day(value)})),value=>update({day:value,hour:''}))}</div></div>
    {grain==='hour'&&data.dailyAggregated?<p className="agent-settings-hint" role="status">{t('modelUsage.hourArchived')} <Button onClick={()=>{setGrain('day');setPoint('')}}>{t('modelUsage.grain.day')}</Button></p>:<><div className="model-usage-legend" aria-label={t('modelUsage.legend')}>{ranked.map((row,index)=><button type="button" key={row.key} aria-pressed={focus===row.key} onClick={()=>{setFocus(focus===row.key?null:row.key);setPoint('')}}><i style={{background:'var('+colors[Math.min(index,4)]+')'}}/><span>{groupName(row)}</span><strong>{metricText(metricValue(row))}</strong></button>)}</div><div className="model-usage-chart-scroll"><div className={grain==='hour'?'model-usage-hourly-chart':''}><ModelUsageChart points={chartPoints} series={series} selected={point} label={metricLabel} integer={activeMetric==='requests'} onSelect={value=>setPoint(value===point?'':value)} format={metricText}/></div></div><div className="model-usage-interval"><div>{select(t('modelUsage.interval'),point,[{value:'',label:t('modelUsage.entirePeriod')},...chartPoints.map(item=>({value:item.key,label:item.label}))],setPoint)}<strong>{count(selectedTotals.requests)} {t('agent.proxy.requests')}</strong>{point&&<Button type="text" onClick={()=>setPoint('')}>{t('modelUsage.entirePeriod')}</Button>}</div><Button onClick={openAudit}>{t('modelUsage.openAudit')}</Button></div><div className="model-usage-distribution" aria-label={t('modelUsage.distribution')}>{ranked.map((row,index)=>{const value=metricValue(gatewayTotals(selectedRows.filter(item=>groupKey(item)===row.key))),total=metricValue(selectedTotals);return value>0?<span key={row.key} style={{flex:value,borderColor:'var('+colors[Math.min(index,4)]+')'}}>{groupName(row)} · {new Intl.NumberFormat(locale,{style:'percent',maximumFractionDigits:1}).format(total?value/total:0)}</span>:null})}</div></>}
    </section><p className="agent-settings-hint">{t('modelUsage.hourRetention',{hours:data.detailRetentionHours||48})}</p><p className="agent-settings-hint">{t('agent.usage.accountingHint')}</p></> : <section className="model-usage-audit"><details className="model-usage-audit-groups"><summary>{t('modelUsage.breakdown')}</summary>{breakdown}</details>{filters.hour!==''&&<p className="agent-settings-hint">{filters.day} · {filters.hour.padStart(2,'0')}:00</p>}
      {data.total > 0 && <p className="agent-settings-hint">{t('modelUsage.results', { count: count(data.total) })}</p>}
      <div className="model-usage-table-wrap"><table className="model-usage-audit-table"><thead><tr>{['agent.usage.time', 'modelUsage.source', 'hub.billing.agent', 'modelUsage.model', 'agent.usage.totalTokens', 'agent.usage.cost', 'modelUsage.state'].map(key => <th key={key}>{t(key)}</th>)}<th /></tr></thead><tbody>{data.recent.map(call => <tr key={call.id} className={selected?.id === call.id ? 'is-selected' : ''}><td>{dateTime(call.startedMs)}</td><td>{sourceName(call.sourceId || '')}</td><td>{agentName(call.agentKind || '')}</td><td>{call.model}</td><td>{call.inputTokens === null || call.outputTokens === null ? t('agent.gateway.tokenUnknown') : count(call.inputTokens + call.outputTokens)}</td><td>{callFees(call)}</td><td><span className={'model-usage-state ' + call.state}>{stateText(call)}</span></td><td><button type="button" className="tt-act" aria-label={t('modelUsage.inspectCall', { id: call.id })} onClick={event => { lastButton.current = event.currentTarget; setSelected(call) }}><ChevronRight size={18} /></button></td></tr>)}</tbody></table></div>
      <div className="model-usage-audit-cards">{data.recent.map(call => <button type="button" key={call.id} onClick={event => { lastButton.current = event.currentTarget; setSelected(call) }}><strong>{call.model}<ChevronRight /></strong><span>{sourceName(call.sourceId || '')} · {agentName(call.agentKind || '')}</span><span>{dateTime(call.startedMs)} · {stateText(call)}</span>{callFees(call)}</button>)}</div>
      {!data.recent.length && <p className="agent-settings-hint">{t(data.archived > 0 && !filters.search && !filters.state ? 'modelUsage.archived' : 'agent.gateway.noCalls')}</p>}{data.total > data.pageSize && <Pagination current={data.page} total={data.total} pageSize={data.pageSize} showSizeChanger={false} onChange={page => setFilters(previous => ({ ...previous, page }))} />}
    </section>)}
  </div></div>{selected && mode==='audit' && (phone ? <MobileSubPage title={t('modelUsage.callDetail')} onBack={close} search={false}>{callDetails}</MobileSubPage> : <aside className="model-usage-detail"><header><BackButton onClick={close} /><h3>{t('modelUsage.callDetail')}</h3></header>{callDetails}</aside>)}</div>
}
