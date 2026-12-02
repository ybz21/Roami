import { Select, Spin } from 'antd'
import { useI18n } from '../../../i18n'
import ModelCapabilities from '../models/ModelCapabilities'
import { directoryModelId, directoryModelTitle } from './gateway-model-catalog'
import type { ModelDirectoryEntry } from '../models/model-hub-api'
import './gateway-model-picker.css'

type Option = { value: string; label: string; disabled?: boolean; model?: ModelDirectoryEntry }

type Props = {
  value?: string
  models: ModelDirectoryEntry[]
  onChange: (value: string) => void
  loading?: boolean
  disabled?: boolean
  defaultOption?: { value: string; label: string }
  id?: string
  placeholder?: string
  placement?: 'topLeft' | 'bottomLeft'
  ariaLabel: string
}

export default function GatewayModelPicker({ value, models, onChange, loading = false, disabled = false, defaultOption, ariaLabel, id, placeholder, placement }: Props) {
  const { t } = useI18n()
  const sourceName = (model: ModelDirectoryEntry) => model.kind === 'aggregate'
    ? t('gatewayWorkspace.kind.pool')
    : model.sourceName || model.sourceKey || t('gatewayModelPicker.sourceUnknown')
  const options: Option[] = [
    ...(defaultOption ? [defaultOption] : []),
    ...models.map(model => ({ value: model.id, label: directoryModelTitle(model), disabled: !model.enabled, model })),
  ]
  const selected = models.find(model => model.id === value)
  return <div className="tt-gateway-model-picker">
    <Select<string, Option>
      id={id}
      aria-label={ariaLabel}
      placeholder={placeholder}
      placement={placement}
      classNames={{ popup: { root: 'tt-gateway-model-picker-popup' } }}
      value={value}
      options={options}
      loading={loading}
      disabled={disabled || loading}
      showSearch
      virtual={false}
      filterOption={(query, option) => {
        const row = option?.model
        const terms = [option?.label, option?.value, row?.gatewayAlias, row?.gatewayModelId]
        if (row) terms.push(row.name, sourceName(row), directoryModelId(row))
        return terms.some(term => term?.toLowerCase().includes(query.trim().toLowerCase()))
      }}
      optionRender={({ data, label }) => {
        const model = data.model
        if (!model) return <span>{label}</span>
        const title = directoryModelTitle(model)
        const callId = directoryModelId(model)
        const details = model.kind === 'aggregate' ? [] : [...new Set([model.name, callId === model.id ? '' : callId])].filter(text => text && text !== title)
        return <span className="tt-gateway-model-picker-option">
          <span className="tt-gateway-model-picker-option-head"><strong>{title}</strong><span>{sourceName(model)}</span></span>
          {!!details.length && <span className="tt-gateway-model-picker-id">{details.join(' · ')}</span>}
          <ModelCapabilities model={model} />
        </span>
      }}
      labelRender={({ label, value: selectedValue }) => {
        const model = models.find(row => row.id === selectedValue)
        return <span className="tt-gateway-model-picker-selected">{model ? <><strong>{directoryModelTitle(model)}</strong><span>{sourceName(model)}</span></> : label || selectedValue}</span>
      }}
      onChange={onChange}
      notFoundContent={loading ? <Spin size="small" /> : t(models.length ? 'directory.noMatches' : 'gatewayWorkspace.noCallable')}
    />
    {selected && <ModelCapabilities model={selected} />}
  </div>
}
