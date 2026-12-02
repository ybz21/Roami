import { useEffect, useState } from 'react'
import { Alert, Checkbox, Select, Spin } from 'antd'
import { api } from '../../../api'
import { useCurrentNodeId } from '../../cluster/node-url'
import { useI18n } from '../../../i18n'
import { configuredGatewayModels, freeGatewayModel, isSelectableGatewayModel, prioritizeGatewayModels, type GatewayModelCatalog } from '../gateway/gateway-model-catalog'
import GatewayModelPicker from '../gateway/GatewayModelPicker'
import { MODEL_CATALOG_CHANGED, useModelCatalog } from './model-hub-api'
export type { ModelDirectoryEntry } from './model-hub-api'

export type ModelChoice = { model: string; freeOnly: boolean }
export const defaultModelChoice: ModelChoice = { model: 'auto', freeOnly: false }
export function modelChoiceRequest({ model, freeOnly }: ModelChoice) {
  return { ...(model !== 'auto' || freeOnly ? { model } : {}), freeOnly }
}
export const modelCapabilities = ['text', 'image', 'audio', 'video', 'tools', 'reasoning', 'structuredOutput', 'streaming'] as const

export default function ModelSelectionFields({ value, onChange, disabled = false, scope = 'session' }: {
  value: ModelChoice; onChange: (choice: ModelChoice) => void; disabled?: boolean; scope?: 'session' | 'task'
}) {
  const { t } = useI18n(), node = useCurrentNodeId()
  const catalog = useModelCatalog()
  const [directory, setDirectory] = useState<GatewayModelCatalog>(), [loading, setLoading] = useState(true), [failed, setFailed] = useState(false)
  const [kind, setKind] = useState(''), [capability, setCapability] = useState(''), [version, setVersion] = useState(0)
  useEffect(() => {
    const abort = new AbortController()
    const changed = () => setVersion(current => current + 1)
    window.addEventListener(MODEL_CATALOG_CHANGED, changed)
    setLoading(true); setFailed(false)
    void api('GET', '/agent/model-gateway/models', undefined, { signal: abort.signal }).then(({ data }) => {
      if (!abort.signal.aborted) setDirectory(data)
    }).catch(() => { if (!abort.signal.aborted) setFailed(true) }).finally(() => { if (!abort.signal.aborted) setLoading(false) })
    return () => { abort.abort(); window.removeEventListener(MODEL_CATALOG_CHANGED, changed) }
  }, [node, version])
  const models = catalog.value?.revision && catalog.value.revision === directory?.revision
    ? configuredGatewayModels(catalog.value, directory)
    : directory?.models || []
  const compatible = prioritizeGatewayModels(models.filter(isSelectableGatewayModel))
  const visible = compatible.filter(model => (!kind || model.kind === kind) && (!value.freeOnly || freeGatewayModel(model)) && (!capability || model.capabilities[capability]?.support === 'supported'))
  const selected = models.find(model => model.id === value.model)
  // A filter never silently replaces an already chosen route.
  const pickerModels = value.model !== 'auto' && selected && !visible.some(model => model.id === value.model) ? [...visible, selected] : visible
  let issue = ''
  if (!loading && !failed && value.model !== 'auto') {
    if (!selected?.configured) issue = 'modelSelection.notConfigured'
    else if (!isSelectableGatewayModel(selected)) issue = 'modelSelection.disabled'
    else if (value.freeOnly && !freeGatewayModel(selected)) issue = 'modelSelection.freeUnconfirmed'
  }
  return <div className="agent-settings-form">
    {failed && <Alert type="error" message={t('modelSelection.failed')} action={<button type="button" className="tt-act" onClick={() => setVersion(current => current + 1)}>{t('agent.retry')}</button>} />}
    <label className="agent-settings-field">{t('modelSelection.kind')}<Select aria-label={t('modelSelection.kind')} value={kind} disabled={disabled} onChange={setKind} options={['', 'single', 'aggregate'].map(value => ({ value, label: t('modelSelection.kind.' + (value || 'all')) }))} /></label>
    <label className="agent-settings-field">{t('modelSelection.capability')}<Select aria-label={t('modelSelection.capability')} value={capability} disabled={disabled} onChange={setCapability} options={[{ value: '', label: t('modelSelection.allCapabilities') }, ...modelCapabilities.map(name => ({ value: name, label: t('modelSelection.capability.' + name) }))]} /></label>
    <label className="agent-settings-field">{t('agent.composer.model')}<GatewayModelPicker ariaLabel={t('agent.composer.model')} value={value.model} models={pickerModels} defaultOption={{ value: 'auto', label: t('modelSelection.auto') }} loading={loading || !catalog.value && !catalog.error} disabled={disabled || failed} onChange={model => onChange({ ...value, model })} /></label>
    {issue && <Alert type="warning" message={t(issue)} />}
    <Checkbox checked={value.freeOnly} disabled={disabled} onChange={event => onChange({ ...value, freeOnly: event.target.checked })}>{t('modelSelection.freeOnly')}</Checkbox>
    {loading ? <Spin size="small" /> : <p className="agent-settings-hint">{t(value.freeOnly ? 'modelSelection.freeHint' : scope === 'task' ? 'modelSelection.taskScope' : 'modelSelection.scope')}</p>}
    {capability && <p className="agent-settings-hint">{t('modelSelection.advertisedHint')}</p>}
  </div>
}
