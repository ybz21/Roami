import { Select, Spin } from 'antd'
import { useI18n } from '../../i18n'
import ModelCapabilities from './ModelCapabilities'
import type { ModelDirectoryEntry, ModelSource } from './model-hub-api'
import './gateway-model-picker.css'

type Props = {
  value?: string
  models: ModelDirectoryEntry[]
  onChange: (value: string) => void
  sources?: ModelSource[]
  loading?: boolean
  disabled?: boolean
  allowAuto?: boolean
  autoLabel?: string
  ariaLabel: string
}

export default function GatewayModelPicker({ value, models, onChange, sources = [], loading = false, disabled = false, allowAuto = false, autoLabel, ariaLabel }: Props) {
  const { t } = useI18n()
  const sourceName = (model: ModelDirectoryEntry) => {
    if (model.kind === 'aggregate') return t('gatewayModelPicker.aggregate')
    const candidate = model.candidates?.[0]
    const source = sources.find(row => row.id === candidate?.sourceId)
    return source?.name || model.sourceKey || candidate?.sourceId || t('gatewayModelPicker.sourceUnknown')
  }
  const publishedName = (model: ModelDirectoryEntry) => model.kind === 'aggregate'
    ? model.gatewayAlias || model.id
    : model.sourceKey
      ? `${model.sourceKey}/${model.candidates?.[0]?.model || model.id}`
      : model.id
  const options = [
    ...(allowAuto ? [{ value: 'auto', label: autoLabel || t('modelSelection.auto') }] : []),
    ...models.map(model => ({ value: model.id, label: model.name })),
  ]
  const selected = models.find(model => model.id === value)
  return <div className="tt-gateway-model-picker">
    <Select
      aria-label={ariaLabel}
      classNames={{ popup: { root: 'tt-gateway-model-picker-popup' } }}
      value={value}
      options={options}
      loading={loading}
      disabled={disabled || loading}
      showSearch
      virtual={false}
      filterOption={(query, option) => {
        const row = models.find(model => model.id === option?.value)
        return [option?.value, option?.label, row && sourceName(row)].some(text => String(text || '').toLowerCase().includes(query.toLowerCase()))
      }}
      optionRender={({ value: optionValue, label }) => {
        const model = models.find(row => row.id === optionValue)
        if (!model) return <span>{label}</span>
        return <span className="tt-gateway-model-picker-option">
          <span className="tt-gateway-model-picker-option-head"><strong>{model.name}</strong><span>{sourceName(model)}</span></span>
          <span className="tt-gateway-model-picker-id">{publishedName(model)}</span>
          <ModelCapabilities model={model} />
        </span>
      }}
      labelRender={({ label, value: selectedValue }) => {
        const model = models.find(row => row.id === selectedValue)
        return <span className="tt-gateway-model-picker-selected">{model ? <><strong>{model.name}</strong><span>{sourceName(model)}</span></> : label || selectedValue}</span>
      }}
      onChange={onChange}
      notFoundContent={loading ? <Spin size="small" /> : t('gatewayWorkspace.noCallable')}
    />
    {selected && <ModelCapabilities model={selected} />}
  </div>
}
