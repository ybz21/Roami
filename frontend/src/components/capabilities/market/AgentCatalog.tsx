import { usePageEffect } from '../../../page-activity'
import BackButton from '../../BackButton'
import { useEffect, useRef, useState } from 'react'
import { Alert, Button, Empty, Input, Modal, Popconfirm, Select, Spin, Switch, message } from 'antd'
import { AgentLogo, RoamiLogo, GearIcon, SearchIcon } from '../../../icons'
import RoamiAgentModels from '../models/RoamiAgentModels'
import RoamiAgentMemory from '../models/RoamiAgentMemory'
import { type AgentKind, agentName } from '../../../agent-kind'
import { agentCommand, agentCommandKeys } from '../../../agent-command'
import { checkAgent, discoverAgentCatalog, installAgent, readAntigravitySettings, saveAntigravitySettings, upgradeAgent, verifyAgent, type RegisteredAgent, type GatewayDailyQuota } from '../../../agent-registry'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import { preferencesLoaded, usePreferences, type Preferences } from '../../../preferences'
import { pollWhileVisible } from '../../../visible-poll'
import { useViewState } from '../../../view-state'
import MobileSubPage from '../../MobileSubPage'
import { AgentBalance, GatewayBalance } from './AgentBalance'
import AgentModels from '../models/AgentModels'
import AgentNativeSettings from './AgentNativeSettings'
import { onboardingChanged } from '../../onboarding/onboarding-state'
import './capabilities.css'
import './agents.css'

const intervals = [30, 60, 300]

type AgentCatalogProps = { embedded?: boolean; mainVerified?: boolean; initialKind?: string; initialSection?: string; onSelect: (kind: string) => void; onLaunch?: (kind: AgentKind) => Promise<void> }
export function AgentCatalog(props: AgentCatalogProps) {
  if (props.initialKind === 'roami') return props.initialSection === 'memory'
    ? <RoamiAgentMemory onBack={() => props.onSelect('roami')} />
    : <RoamiAgentModels onBack={() => props.onSelect('')} onMemory={() => props.onSelect('roami/memory')} />
  return <ProfessionalAgentCatalog {...props} />
}
function ProfessionalAgentCatalog({ initialKind, initialSection, onSelect, onLaunch, embedded = false, mainVerified }: AgentCatalogProps) {
  const { t } = useI18n(), { phone } = useLayout()
  const mounted = useRef(true)
  useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])
  const [prefs, savePrefs] = usePreferences()
  const interval = intervals.includes(prefs.agentBalanceRefreshSeconds || 0) ? prefs.agentBalanceRefreshSeconds! : 60
  const [agents, setAgents] = useViewState<RegisteredAgent[] | null>('agentCatalog.agents', null, { policy: 'cache' })
  const [gatewayQuota, setGatewayQuota] = useViewState<GatewayDailyQuota | undefined>('agentCatalog.gatewayQuota', undefined, { policy: 'cache' })
  const [failed, setFailed] = useState(false), [version, setVersion] = useState(0)
  const [query, setQuery] = useState(''), [busy, setBusy] = useState('')
  const [launching, setLaunching] = useState(false)
  const refreshingRef = useRef(false)
  refreshingRef.current = !!agents?.some(row => row.quota?.refreshing)
  usePageEffect(() => {
    const changed = () => setVersion(value => value + 1)
    window.addEventListener('roam:agent-models-changed', changed)
    return () => window.removeEventListener('roam:agent-models-changed', changed)
  }, [])
  usePageEffect(() => {
    const poll = pollWhileVisible(async signal => {
      try {
        const catalog = await discoverAgentCatalog(signal)
        if (!signal.aborted) {
          refreshingRef.current = catalog.agents.some(row => row.quota?.refreshing)
          setAgents(catalog.agents)
          setGatewayQuota(catalog.gatewayQuota)
          setFailed(false)
        }
      } catch (error) { if (!signal.aborted) setFailed(true); throw error }
    }, () => refreshingRef.current ? 1500 : interval * 1000)
    return poll.stop
  }, [interval, version])
  const rows = agents || []
  const kinds = rows.map(row => row.kind)
  const names = Object.fromEntries(rows.map(row => [row.kind, row.displayName || (row.kind === 'claude' ? 'Claude Code' : agentName(row.kind))]))
  const description = (kind: string) => {
    const key = 'capabilities.agents.description.' + kind, text = t(key)
    return text === key ? t('capabilities.agents.description.registered') : text
  }
  const current = rows.find(row => row.kind === initialKind)?.kind || null
  const modelsOpen = initialSection === 'models' && rows.some(row => row.kind === current && row.models !== false)
  const settingsOpen = initialSection === 'settings' && rows.some(row => row.kind === current && row.settings !== false)
  const selected = rows.find(row => row.kind === current)
  const loginHint = current === 'antigravity' ? 'capabilities.agents.antigravityLoginHint' : selected?.interactive === false ? 'capabilities.agents.headlessHint' : 'capabilities.agents.loginHint'
  const close = () => onSelect('')
  const check = async (kind: AgentKind) => {
    if (busy) return
    setBusy('check:' + kind)
    try {
      const result = await checkAgent(kind)
      if (!mounted.current) return
      setAgents(value => value ? [...value.filter(row => row.kind !== kind), result] : [result]); onboardingChanged()
    } catch { message.error(t('capabilities.agents.checkFailed')) }
    finally { setBusy('') }
  }
  const install = async (kind: AgentKind) => {
    if (busy) return
    setBusy('install:' + kind)
    try {
      await installAgent(kind)
      if (!mounted.current) return
      message.success(t('agentDiscovery.installed')); setVersion(value => value + 1); onboardingChanged()
    } catch (cause) {
      const detail = (cause as { apiError?: { message?: string } })?.apiError?.message
      message.error(detail ? t('agent.professional.installFailed') + ': ' + detail : t('agent.professional.installFailed'))
    }
    finally { setBusy('') }
  }
  const upgrade = async (kind: AgentKind) => {
    if (busy) return
    setBusy('upgrade:' + kind)
    try {
      const result = await upgradeAgent(kind)
      if (!mounted.current) return
      setAgents(previous => previous ? previous.map(row => row.kind === kind ? result : row) : [result])
      message.success(t('capabilities.agents.upgraded'))
    } catch (cause) {
      const failure = cause as { apiError?: { code?: string; message?: string } }
      const code = failure?.apiError?.code
      if (code === 'AGENT_UPGRADE_UNVERIFIED') setVersion(value => value + 1)
      const label = t(code === 'AGENT_UPGRADE_UNSUPPORTED' ? 'capabilities.agents.manualUpgrade' : code === 'AGENT_MAINTENANCE_BUSY' ? 'capabilities.agents.maintenanceBusy' : code === 'AGENT_UPGRADE_UNVERIFIED' ? 'capabilities.agents.upgradeUnverified' : 'capabilities.agents.upgradeFailed')
      message.error(failure?.apiError?.message ? label + ': ' + failure.apiError.message : label)
    } finally { setBusy('') }
  }
  const installation = (row?: RegisteredAgent) => t(!row ? 'agent.professional.probeUnknown' : row.installed ? 'agent.professional.installed' : 'agent.professional.missing')
  const authentication = (row?: RegisteredAgent) => row?.modelPreset ? t('capabilities.models.presetName', { name: row.modelPreset }) : t('capabilities.agents.auth.' + (row?.authentication || 'unknown'))
  const launch = async () => {
    if (!current || !onLaunch || launching || !preferencesLoaded()) return
    setLaunching(true)
    try { await onLaunch(current) } catch { message.error(t('capabilities.agents.openFailed')) }
    finally { setLaunching(false) }
  }
  const installAction = (kind: AgentKind, row?: RegisteredAgent, card = false) => {
    if (!row || row.canInstall === false) return null
    const label = t(row.installed ? 'capabilities.agents.update' : 'agentDiscovery.install')
    const disabled = !!busy || (row.installed && row.canUpgrade === false)
    const loading = busy === (row.installed ? 'upgrade:' : 'install:') + kind
    return <Popconfirm classNames={{ root: 'tt-agent-install-confirm' }}
      title={t(row.installed ? 'capabilities.agents.updateConfirm' : 'agentDiscovery.installConfirm', { name: names[kind] })}
      onConfirm={() => row.installed ? upgrade(kind) : install(kind)} okText={label} cancelText={t('common.cancel')}>
      {card
        ? <button type="button" className="tt-act" disabled={disabled} aria-busy={loading}>{label}</button>
        : <Button disabled={disabled} loading={loading}>{label}</Button>}
    </Popconfirm>
  }
  const verify = async (kind: AgentKind) => {
    if (busy) return
    setBusy('verify:' + kind)
    try { const result = await verifyAgent(kind); if (!mounted.current) return; if (!result.verified) throw new Error('AGENT_VERIFICATION_FAILED'); setAgents(rows => [...(rows || []).filter(row => row.kind !== kind), result]); message.success(t('onboarding.verified')) }
    catch { message.error(t('onboarding.verifyFailed')) }
    finally { setBusy(''); onboardingChanged() }
  }
  const detail = current && <div className="tt-agent-detail">
    {embedded && !phone && <h3>{names[current]}</h3>}
    <dl><dt>{t('capabilities.agents.installation')}</dt><dd>{installation(selected)}</dd>
      <dt>{t(selected?.modelPreset ? 'capabilities.models.connection' : 'capabilities.agents.authentication')}</dt><dd>{authentication(selected)}</dd>
      <dt>{t('capabilities.agents.version')}</dt><dd>{selected?.version || t(selected?.versionState === 'unavailable' ? 'capabilities.agents.versionUnavailable' : 'capabilities.agents.versionUnchecked')}</dd>
      {selected?.binary && <><dt>{t('capabilities.agents.binary')}</dt><dd><code>{selected.binary}</code></dd></>}</dl>
    <div className="tt-agent-detail-actions">
      {onLaunch && selected?.interactive !== false && <Button type="primary" disabled={!selected?.installed || !!busy || !preferencesLoaded()} loading={launching} onClick={() => { void launch() }}>{t('capabilities.agents.openTerminal')}</Button>}
      <Button loading={busy === 'check:' + current} disabled={!!busy} onClick={() => { void check(current) }}>{t('capabilities.agents.check')}</Button>
      {installAction(current, selected)}
      <Button loading={busy === 'verify:' + current} disabled={!selected?.installed || !!busy} onClick={() => { void verify(current) }}>{t('onboarding.verify')}</Button>
      {selected?.verified && <span role="status">{t('onboarding.verified')}</span>}
      {selected?.models !== false && <Button disabled={!!busy} onClick={() => onSelect(current + '/models')}>{t('capabilities.models.manage')}</Button>}
      {selected?.settings !== false && <Button disabled={!!busy} onClick={() => onSelect(current + '/settings')}>{t('capabilities.settings.manage')}</Button>}
    </div>
    {selected?.installed && selected.canUpgrade === false && <p>{t('capabilities.agents.manualUpgrade')}</p>}
    <p>{t(loginHint, { command: selected?.setupCommand || selected?.command || current })}</p>
    <p>{t('onboarding.verifyHint')}</p>
    {selected && selected.kind === 'antigravity' && <AntigravityDisplaySetting />}
    {selected && <AgentCommandForm key={current} kind={current} defaultCommand={selected.command} />}
    {selected?.installed && <AgentBalance agent={selected} gateway={gatewayQuota} detail />}
    {selected?.installed && selected.kind === 'mcode' && selected.quota.reason === 'login_required' && <p className="agent-settings-hint">{t('agent.professional.miniMaxQuotaHint')}</p>}
  </div>
  const models = current && selected?.models !== false && <AgentModels key={current} kind={current} installed={selected?.installed === true} setup={<div className="tt-agent-model-toolbar"><span>{installation(selected)}{selected?.version && ' · ' + selected.version}</span><div className="tt-agent-detail-actions">{installAction(current, selected)}{onLaunch && selected?.interactive !== false && <Button disabled={!selected?.installed || !!busy || !preferencesLoaded()} loading={launching} onClick={() => { void launch() }}>{t('capabilities.agents.openTerminal')}</Button>}</div></div>} />
  const settings = current && selected?.settings !== false && <AgentNativeSettings key={current} kind={current} />
  const filtered = kinds.filter(kind => `${names[kind]} ${description(kind)}`.toLowerCase().includes(query.trim().toLowerCase()))
  if (embedded && current) return <section className="onboarding-agent-detail">{!phone && <BackButton onClick={close} />}{modelsOpen ? models : settingsOpen ? settings : detail}</section>
  return <section className="tt-capability-catalog" data-kind="agents" data-filtered={!!query}>
    <div className="tt-capability-toolbar"><Input prefix={<SearchIcon size={16} />} aria-label={t('capabilities.agents.search')} placeholder={t('capabilities.agents.search')} value={query} onChange={event => setQuery(event.target.value)} allowClear /></div>
    {failed && <Alert type="error" className="tt-capability-alert" showIcon message={t('agent.professional.loadFailed')} action={<Button onClick={() => setVersion(value => value + 1)}>{t('agent.retry')}</Button>} />}
    {!agents && !failed && <Spin />}
    {agents && !filtered.length && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('capabilities.agents.empty')} />}
    <div className="tt-capability-list">{!query && <article className="tt-capability-row" aria-label={t('hub.roamiModels')}>
      <div className="tt-capability-cardhead tt-agent-cardhead">
        <span className="tt-agentmark"><RoamiLogo size={32} /></span>
        <span className="tt-capability-source">{t('capabilities.source.builtin')}</span>
        {mainVerified !== undefined && <span className={'tt-capability-connection' + (mainVerified ? ' connected' : '')} role="status"><i aria-hidden="true" />{t(mainVerified ? 'onboarding.verified' : 'onboarding.pending')}</span>}
      </div>
      <div className="tt-capability-cardname">
        <button type="button" className="tt-capability-open" onClick={() => onSelect('roami')}><strong>Roami</strong></button>
      </div>
      <p className="tt-capability-description">{t('hub.roamiModels')}</p>
      <GatewayBalance quota={gatewayQuota} />
      <div className="tt-capability-cardfooter">
        <div><button type="button" className="tt-act" onClick={() => onSelect('roami')}><GearIcon size={14} />{t('capabilities.agents.manage')}</button></div>
      </div>
    </article>}{filtered.map(kind => {
      const row = rows.find(row => row.kind === kind)
      const versionText = row?.installed ? (row.version || t('capabilities.agents.versionUnknown')) : ''
      return <article className="tt-capability-row" key={kind} aria-label={names[kind]}>
        <div className="tt-capability-cardhead tt-agent-cardhead"><span className="tt-agentmark"><AgentLogo kind={kind} size={32} /></span>
          <span className={'tt-capability-connection' + (row?.installed ? ' connected' : '')}><i aria-hidden="true" />{installation(row)}</span></div>
        <div className="tt-capability-cardname">
          <button type="button" className="tt-capability-open" onClick={() => onSelect(kind)}><strong>{names[kind]}</strong></button>
          {versionText && <span className="tt-agent-version" title={versionText}>{versionText}</span>}
        </div>
        <p className="tt-capability-description">{description(kind)}</p>
        <div className="tt-agent-meta"><span>{row?.verified ? t('onboarding.verified') : authentication(row)}</span></div>
        {row?.installed && <AgentBalance agent={row} gateway={gatewayQuota} onDetails={() => onSelect(kind)} />}
        <div className="tt-capability-cardfooter"><div><button type="button" className="tt-act" onClick={() => onSelect(kind)}><GearIcon size={14} />{t('capabilities.agents.manage')}</button>
          {row?.models !== false && <button type="button" className="tt-act" onClick={() => onSelect(kind + '/models')}>{t('capabilities.models.manage')}</button>}
          {row?.settings !== false && <button type="button" className="tt-act" onClick={() => onSelect(kind + '/settings')}>{t('capabilities.settings.manage')}</button>}</div>
          <div>{installAction(kind, row, true)}</div>
        </div>
        {row?.installed && row.canUpgrade === false && <p className="tt-agent-upgrade-hint">{t('capabilities.agents.manualUpgrade')}</p>}
      </article>
    })}</div>
    <div className="tt-agent-cadence"><span>{t('agent.professional.refreshInterval')}</span><Select aria-label={t('agent.professional.refreshInterval')} value={interval}
      options={intervals.map(seconds => ({ value: seconds, label: t('agent.professional.everySeconds', { seconds }) }))}
      onChange={seconds => { void savePrefs({ agentBalanceRefreshSeconds: seconds }).then(ok => { if (!ok) message.error(t('settings.preference.failed')) }) }} /></div>
    {phone ? current && <MobileSubPage title={modelsOpen ? t('capabilities.models.title', { name: names[current] }) : settingsOpen ? t('capabilities.settings.title', { name: names[current] }) : names[current]} search={false} onBack={close} manageHistory={false} keepBottomNav>
      {modelsOpen ? models : settingsOpen ? settings : <div className="tt-capability-detail-scroll">{detail}</div>}</MobileSubPage>
      : <Modal open={!!current} title={current ? modelsOpen ? t('capabilities.models.title', { name: names[current] }) : settingsOpen ? t('capabilities.settings.title', { name: names[current] }) : names[current] : ''} onCancel={close} footer={null} width="var(--content-form)" className={'tt-capability-modal' + (modelsOpen || settingsOpen ? ' tt-agent-model-modal' : '')} destroyOnClose>
        {modelsOpen && current ? models : settingsOpen && current ? settings : detail}</Modal>}
  </section>
}

function AgentCommandForm({ kind, defaultCommand }: { kind: AgentKind; defaultCommand?: string }) {
  const { t } = useI18n()
  const [prefs, savePrefs] = usePreferences()
  const [draft, setDraft] = useState(''), [baseline, setBaseline] = useState('')
  const [ready, setReady] = useState(false), [saving, setSaving] = useState(false), [failed, setFailed] = useState(false)
  const hydrated = useRef(false)
  const key = agentCommandKeys[kind]
  useEffect(() => {
    if (hydrated.current || !preferencesLoaded()) return
    const command = agentCommand(kind, prefs, defaultCommand)
    hydrated.current = true; setDraft(command); setBaseline(command); setReady(true)
  }, [prefs, key, kind, defaultCommand])
  const save = async () => {
    if (!ready || saving) return
    setSaving(true); setFailed(false)
    const value = draft.trim() || defaultCommand || kind
    try {
      const ok = await savePrefs({ agentCommands: { ...prefs.agentCommands, [kind]: value }, ...(key ? { [key]: value } : {}) } as Partial<Preferences>)
      if (!ok) { setFailed(true); return }
      setBaseline(value); setDraft(value); message.success(t('capabilities.agents.saved'))
    } catch { setFailed(true) } finally { setSaving(false) }
  }
  return <form className="tt-agent-command" onSubmit={event => { event.preventDefault(); void save() }}>
    <label>{t('capabilities.agents.command')}<Input aria-label={t('capabilities.agents.command')} value={draft} placeholder={kind} disabled={!ready || saving} autoComplete="off" onChange={event => setDraft(event.target.value)} /></label>
    <p>{t(kind === 'mcode' ? 'capabilities.agents.mcodeCommandHint' : 'capabilities.agents.commandHint')}</p>
    {failed && <Alert type="error" showIcon message={t('settings.preference.failed')} />}
    <Button type="primary" htmlType="submit" disabled={!ready || draft === baseline} loading={saving}>{t('capabilities.saveChanges')}</Button>
  </form>
}

function AntigravityDisplaySetting() {
  const { t } = useI18n()
  const [mode, setMode] = useState<'always' | 'never'>('always')
  const [ready, setReady] = useState(false)
  const [saving, setSaving] = useState(false)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const abort = new AbortController()
    void readAntigravitySettings(abort.signal).then(res => {
      if (abort.signal.aborted) return
      setMode(res.altScreenMode === 'never' ? 'never' : 'always')
      setReady(true)
    }).catch(() => {
      if (!abort.signal.aborted) setReady(true)
    })
    return () => abort.abort()
  }, [])
  const toggle = async (checked: boolean) => {
    if (!ready || saving) return
    const next: 'always' | 'never' = checked ? 'always' : 'never'
    const previous = mode
    setMode(next)
    setSaving(true)
    setFailed(false)
    try {
      const saved = await saveAntigravitySettings(next)
      setMode(saved.altScreenMode === 'never' ? 'never' : 'always')
      message.success(t('capabilities.agents.altScreenSaved'))
    } catch {
      setMode(previous)
      setFailed(true)
      message.error(t('capabilities.agents.altScreenFailed'))
    } finally {
      setSaving(false)
    }
  }
  return <div className="tt-agent-setting">
    <div className="tt-agent-setting-row">
      <span>{t('capabilities.agents.altScreen')}</span>
      <Switch aria-label={t('capabilities.agents.altScreen')} checked={mode === 'always'} disabled={!ready} loading={saving} onChange={checked => { void toggle(checked) }} />
    </div>
    <p>{t('capabilities.agents.altScreenHint')}</p>
    {failed && <Alert type="error" showIcon message={t('capabilities.agents.altScreenFailed')} />}
  </div>
}
