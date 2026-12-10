import type { GatewayDailyQuota, RegisteredAgent } from '../../../agent-registry'
import { useI18n } from '../../../i18n'

export function AgentBalance({ agent, gateway, detail = false, onDetails }: {
  agent?: RegisteredAgent
  gateway?: GatewayDailyQuota
  detail?: boolean
  onDetails?: () => void
}) {
  const { t, locale } = useI18n()
  if (agent?.quota.reason === 'gateway') return <GatewayBalance quota={gateway} detail={detail} />
  const quota = agent?.quota
  const legacy = quota?.remainingPercent === undefined ? [] : [{ remainingPercent: quota.remainingPercent, windowMinutes: quota.windowMinutes, resetsAt: quota.resetsAt, label: undefined }]
  const windows = quota?.state === 'available'
    ? (quota.windows?.length ? quota.windows : legacy).filter(window => !window.resetsAt || window.resetsAt * 1000 > Date.now())
    : []
  const visible = detail || !onDetails ? windows : windows.slice(0, 2)
  const shortDate = (time: number) => new Date(time * 1000).toLocaleString(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  const period = (minutes?: number) => {
    if (!minutes) return ''
    return minutes % 1440 === 0
      ? t('agent.professional.periodDays', { n: minutes / 1440 })
      : t('agent.professional.periodHours', { n: Math.round(minutes / 6) / 10 })
  }
  return <div className="agent-balance">
    {visible.length ? visible.map((window, index) => {
      const name = window.label === 'Monthly' ? t('agent.professional.monthly') : window.label
      const label = [name, period(window.windowMinutes)].filter(Boolean).join(' · ') || t('agent.professional.quota')
      const remaining = t('agent.professional.remaining', { percent: Math.round(window.remainingPercent) })
      return <div className="agent-balance-window" key={index}>
        <div className="agent-balance-values"><span>{label}</span><strong>{remaining}</strong></div>
        <progress className="agent-balance-meter" aria-label={t('agent.professional.quotaWindow', { label, remaining })} max={100} value={window.remainingPercent} />
        {!!window.resetsAt && <span className="agent-balance-reset">{t('agent.professional.resetsAt', { time: shortDate(window.resetsAt) })}</span>}
      </div>
    }) : <span className="agent-balance-unavailable">{t(`agent.professional.reason.${quota?.reason || 'no_snapshot'}`)}</span>}
    {onDetails && windows.length > visible.length && <button type="button" className="tt-act agent-balance-action" onClick={onDetails}>
      {t('agent.professional.allWindows', { count: windows.length })}
    </button>}
    {detail && !!windows.length && quota?.source && <span className="agent-settings-hint">{t('agent.professional.quotaSource', { source: quota.source })}</span>}
    {detail && !!windows.length && quota?.observedAt && <span className="agent-settings-hint">{t('agentDiscovery.observed', { time: new Date(quota.observedAt).toLocaleString(locale) })}</span>}
  </div>
}

export function GatewayBalance({ quota, detail }: { quota?: GatewayDailyQuota; detail?: boolean }) {
  const { t, locale } = useI18n()
  const current = quota && quota.resetsAt * 1000 > Date.now() ? quota : undefined
  const currency = current && new Intl.NumberFormat(locale, {
    style: 'currency', currency: current.currency, currencyDisplay: 'code', maximumFractionDigits: 9,
  })
  const balance = !current ? t('agent.professional.reason.request_failed')
    : current.limit === null ? t('agent.proxy.unlimited')
    : current.remaining === undefined ? t('modelUsage.pendingBalance')
    : t('agent.professional.gatewayRemaining', { remaining: currency?.format(current.remaining) || '', limit: currency?.format(current.limit) || '' })
  return <div className="agent-balance">
    <div className="agent-balance-window">
      <div className="agent-balance-values"><span>{t('agent.professional.sharedDailyLimit')}</span><strong className="agent-balance-amount">{balance}</strong></div>
      {detail && current?.limit != null && <span className="agent-balance-reset">{t('agent.professional.resetsAt', { time: new Date(current.resetsAt * 1000).toLocaleString(locale) })}</span>}
    </div>
    <a className="tt-act agent-balance-action" href="#/capabilities/models/usage">{t('agent.professional.manageGatewayQuota')}</a>
  </div>
}
