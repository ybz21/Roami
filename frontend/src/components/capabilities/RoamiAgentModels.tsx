import BackButton from '../BackButton'
import { useEffect, useRef, useState } from 'react'
import { Alert, App, Button, Checkbox, Select, Spin } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import MobileSubPage from '../MobileSubPage'
import { AgentSettingsForm } from '../settings/agent-settings'
import { useSettingsDraft } from '../settings/settings-draft'
import { configuredGatewayModels } from './gateway-model-catalog'
import { catalogFailure, useModelCatalog } from './model-hub-api'
import { modelCapabilities, type ModelDirectoryEntry } from './ModelSelectionFields'
import GatewayModelPicker from './GatewayModelPicker'
import './model-hub.css'

export default function RoamiAgentModels({ onBack, onMemory, inline = false, onSelectionChange }: { onBack: () => void; onMemory?: () => void; inline?: boolean; onSelectionChange?: (applied: boolean) => void }) {
  const { t } = useI18n(), { phone } = useLayout()
  const { modal, message } = App.useApp(), catalog = useModelCatalog()
  const [main, setMain] = useState(''), [worker, setWorker] = useState(''), [busy, setBusy] = useState(false), [error, setError] = useState(''), [advanced, setAdvanced] = useState(false)
  const [capability, setCapability] = useState(''), [freeOnly, setFreeOnly] = useState(false), [directory, setDirectory] = useState<ModelDirectoryEntry[]>([])
  useEffect(() => { const abort = new AbortController(); void api('GET', '/agent/model-gateway/models', undefined, { signal: abort.signal }).then(({ data }) => { if (!abort.signal.aborted) setDirectory(data.models || []) }).catch(() => {}); return () => abort.abort() }, [catalog.value?.revision])
  const live = useRef(true)
  useEffect(() => { live.current = true; return () => { live.current = false } }, [])
  const models = configuredGatewayModels(catalog.value, { revision: catalog.value?.revision, models: directory })
  const options = models.filter(model => model.enabled).map(model => ({ value: model.id, label: model.name }))
  const chosen = (role: string, draft: string) => {
    const saved = catalog.value?.roamiModels?.[role]
    return draft || (catalog.value?.models.some(model => model.id === saved) ? saved : options[0]?.value)
  }
  const usable = (value?: string) => !!value && options.some(option => option.value === value)
  const draftNotice = useSettingsDraft('onboarding-role-binding', { main: chosen('main', main) || '', worker: chosen('worker', worker) || '' }, { main: catalog.value?.roamiModels?.main || '', worker: catalog.value?.roamiModels?.worker || '' }, draft => { setMain(draft.main); setWorker(draft.worker) }, inline && !!catalog.value)
  const selectionApplied = options.length > 0 && !!catalog.value && ['main', 'worker'].every(role => usable(chosen(role, role === 'main' ? main : worker)) && chosen(role, role === 'main' ? main : worker) === catalog.value?.roamiModels?.[role])
  useEffect(() => { onSelectionChange?.(selectionApplied && !busy) }, [selectionApplied, busy, onSelectionChange])
  const apply = async (restore = false) => {
    if (!catalog.value || busy) return
    setBusy(true); setError('')
    try {
      await api('POST', '/agent/model-gateway/catalog/roles', { main: chosen('main', main) || '', worker: chosen('worker', worker) || '', revision: catalog.value.revision, restore })
      if (!live.current) return
      setAdvanced(false); catalog.retry(); message.success(t(restore ? 'capabilities.models.restored' : 'agent.models.saved'))
      window.dispatchEvent(new Event('roami:agent-model-settings-changed'))
    } catch (cause) { setError(catalogFailure(cause)) } finally { setBusy(false) }
  }
  const body = <div className={inline ? 'onboarding-model-binding' : 'tt-model-hub-scroll'}><div className="agent-settings-form">
    {onMemory && <div><Button onClick={onMemory}>{t('agent.memoryCenter')}</Button></div>}
    {draftNotice}
    {(error || catalog.error) && <Alert type="error" message={t(error || catalog.error)} action={<Button onClick={catalog.retry}>{t('capabilities.models.reread')}</Button>} />}
    {!catalog.value && !catalog.error ? <Spin /> : <>
      <p className="agent-settings-hint">{t('hub.roamiBindingHint')}</p>
      <label className="agent-settings-field">{t('modelSelection.capability')}<Select aria-label={t('modelSelection.capability')} value={capability} onChange={setCapability} options={[{ value: '', label: t('modelSelection.allCapabilities') }, ...modelCapabilities.map(name => ({ value: name, label: t('modelSelection.capability.' + name) }))]} /></label>
      <Checkbox checked={freeOnly} onChange={event => setFreeOnly(event.target.checked)}>{t('modelSelection.freePoolsOnly')}</Checkbox>
      {(['main', 'worker'] as const).map(role => {
        const value = chosen(role, role === 'main' ? main : worker)
        const filtered = directory.filter(row => (!freeOnly || row.freeOnly) && (!capability || row.capabilities[capability]?.support === 'supported'))
        const visibleModels = models.filter(model => directory.length === 0 || filtered.some(row => row.id === model.id) || model.id === value)
        return <label className="agent-settings-field" key={role}>{t('agent.models.role.' + role)}<GatewayModelPicker
          ariaLabel={t('agent.models.role.' + role)} value={value} models={visibleModels} sources={catalog.value?.sources}
          onChange={role === 'main' ? setMain : setWorker} disabled={busy || !options.length} /></label>
      })}
      {options.length > 0 && [chosen('main', main), chosen('worker', worker)].some(value => !!value && !usable(value)) && <p className="agent-settings-hint">{t('modelSelection.disabled')}</p>}
      {!options.length && <p>{t('gatewayWorkspace.noCallable')}</p>}
      <div className="tt-model-binding-actions"><Button type="primary" loading={busy} disabled={!usable(chosen('main', main)) || !usable(chosen('worker', worker))} onClick={() => modal.confirm({ title: t('hub.useGateway'), content: t('hub.roamiApplyScope'), onOk: () => apply() })}>{t('capabilities.models.apply')}</Button>
      <Button disabled={!catalog.value?.canRestoreRoami || busy} onClick={() => modal.confirm({ title: t('capabilities.models.restore'), content: t('capabilities.models.restoreConfirm'), onOk: () => apply(true) })}>{t('capabilities.models.restore')}</Button></div>
    </>}
    <details open={advanced} onToggle={event => setAdvanced(event.currentTarget.open)}><summary>{t('agent.models.advanced')}</summary>{advanced && <AgentSettingsForm key={catalog.value?.revision} onModelNames={() => {}} />}</details>
  </div></div>
  if (inline) return body
  return phone ? <MobileSubPage title={t('hub.roamiModels')} search={false} onBack={onBack} manageHistory={false} keepBottomNav>{body}</MobileSubPage> : <div className="tt-model-hub-roami"><div className="tt-model-hub-detail-head"><BackButton onClick={onBack} /><h3>{t('hub.roamiModels')}</h3></div>{body}</div>
}
