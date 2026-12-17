import { useEffect, useId, useMemo, useState, type ReactNode } from 'react'
import { Button, Input, Modal, Select, Switch } from 'antd'
import { AgentLogo, TrashIcon } from '../../icons'
import { agentName, isAgentKind } from '../../agent-kind'
import { useRegisteredAgents } from '../../agent-registry'
import { useI18n } from '../../i18n'
import { usePageEffect } from '../../page-activity'
import { useAgentData } from '../agent/workspace/useAgentData'
import {
  configuredGatewayModels,
  directoryModelId,
  directoryModelTitle,
  isSelectableGatewayModel,
  prioritizeGatewayModels,
  type GatewayModelCatalog,
} from '../capabilities/gateway/gateway-model-catalog'
import { MODEL_CATALOG_CHANGED, modelProtocols, type ModelCatalog } from '../capabilities/models/model-hub-api'
import {
  SWARM_V2_EXECUTORS,
  type AddSwarmV2MemberRequest,
  type SwarmV2Executor,
  type SwarmV2Member,
  type SwarmV2MemberRole,
  type UpdateSwarmV2MemberRequest,
} from './swarm-v2-api'

type Props = {
  open: boolean
  member: SwarmV2Member | null
  onClose: () => void
  onAdd: (req: AddSwarmV2MemberRequest) => Promise<SwarmV2Member>
  onUpdate: (memberId: string, patch: UpdateSwarmV2MemberRequest) => Promise<SwarmV2Member>
  onRemove?: (memberId: string) => Promise<void>
}

function executorDisplayName(kind: string): string {
  if (kind === 'claude') return 'Claude Code'
  return agentName(kind)
}

function renderExecutorLabel(kind: string, label: ReactNode) {
  const logoKind = isAgentKind(kind) ? kind : 'native'
  return <span className="swarm-v2-executor-opt">
    <span className="tt-agentmark" aria-hidden="true"><AgentLogo kind={logoKind} size={14} /></span>
    <span>{label}</span>
  </span>
}

function useGatewayModelOptions(active: boolean) {
  const catalog = useAgentData<ModelCatalog>(active ? '/agent/model-gateway/catalog' : null, 0)
  const hasCatalog = Boolean(catalog.value && Array.isArray(catalog.value.sources))
  const revision = hasCatalog ? catalog.value!.revision : undefined
  const directoryPath = !active || (catalog.loading && !hasCatalog)
    ? null
    : revision
      ? '/agent/model-gateway/models?revision=' + encodeURIComponent(revision)
      : '/agent/model-gateway/models'
  const directory = useAgentData<GatewayModelCatalog>(directoryPath, 0)
  const refreshCatalog = catalog.refresh
  const refreshDirectory = directory.refresh

  usePageEffect(() => {
    if (!active) return
    const onChanged = () => {
      refreshCatalog()
      if (!revision) refreshDirectory()
    }
    window.addEventListener(MODEL_CATALOG_CHANGED, onChanged)
    return () => window.removeEventListener(MODEL_CATALOG_CHANGED, onChanged)
  }, [active, revision, refreshCatalog, refreshDirectory])

  const matchedDirectory = revision && directory.value?.revision === revision ? directory.value : undefined
  const models = useMemo(() => {
    if (hasCatalog) {
      return prioritizeGatewayModels(configuredGatewayModels(catalog.value, matchedDirectory).filter(isSelectableGatewayModel))
    }
    return prioritizeGatewayModels((directory.value?.models || []).filter(model =>
      model.configured && model.enabled && !model.gatewayHidden && (!model.protocol || modelProtocols.includes(model.protocol))))
  }, [hasCatalog, catalog.value, matchedDirectory, directory.value])

  return {
    models,
    loading: (catalog.loading || directory.loading) && !models.length,
    failed: (catalog.failed || directory.failed) && !models.length,
  }
}

export default function SwarmV2ConfigModal({ open, member, onClose, onAdd, onUpdate, onRemove }: Props) {
  const { t } = useI18n()
  const isEdit = member !== null
  const nameId = useId()
  const roleId = useId()
  const executorId = useId()
  const modelId = useId()
  const missionId = useId()
  const pauseId = useId()
  const startNowId = useId()
  const restartId = useId()

  const registeredAgents = useRegisteredAgents(open)
  const gateway = useGatewayModelOptions(open)

  const [name, setName] = useState('')
  const [role, setRole] = useState<SwarmV2MemberRole>('member')
  const [executor, setExecutor] = useState<SwarmV2Executor>('claude')
  const [model, setModel] = useState('')
  const [mission, setMission] = useState('')
  const [paused, setPaused] = useState(false)
  const [startNow, setStartNow] = useState(true)
  const [restartOnSwitch, setRestartOnSwitch] = useState(true)
  const [saving, setSaving] = useState(false)
  const [removing, setRemoving] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!open) return
    setName(member?.name || '')
    setRole(member?.role || 'member')
    setExecutor(member?.executor || 'claude')
    setModel(member?.model || '')
    setMission(member?.mission || '')
    setPaused(Boolean(member?.paused))
    setStartNow(true)
    setRestartOnSwitch(true)
    setError('')
    setSaving(false)
    setRemoving(false)
  }, [open, member])

  const executorOptions = useMemo(() => {
    const names = new Map<string, string>()
    for (const kind of SWARM_V2_EXECUTORS) {
      names.set(kind, executorDisplayName(kind))
    }
    for (const agent of registeredAgents) {
      if (agent.managed === false || agent.driverMode === 'api') continue
      names.set(agent.kind, agent.displayName || executorDisplayName(agent.kind))
    }
    if (member?.executor && !names.has(member.executor)) {
      names.set(member.executor, executorDisplayName(member.executor))
    }
    return [...names.entries()].map(([value, label]) => ({
      value,
      label: renderExecutorLabel(value, label),
      textLabel: label,
    }))
  }, [registeredAgents, member?.executor])

  const modelOptions = useMemo(() => {
    const items: { value: string; label: string }[] = [
      { value: '', label: t('swarm.v2.config.modelDefault') },
    ]
    const seen = new Set<string>([''])
    for (const entry of gateway.models) {
      const value = directoryModelId(entry) || entry.id
      if (!value || seen.has(value)) continue
      seen.add(value)
      items.push({ value, label: directoryModelTitle(entry) || value })
    }
    if (model && !seen.has(model)) {
      items.push({ value: model, label: model })
    }
    return items
  }, [gateway.models, model, t])

  const handleSubmit = async () => {
    const trimmedName = name.trim()
    if (!trimmedName) {
      setError(t('swarm.v2.config.nameRequired'))
      return
    }
    setSaving(true)
    setError('')
    try {
      if (isEdit && member) {
        const patch: UpdateSwarmV2MemberRequest = {}
        if (trimmedName !== member.name) patch.name = trimmedName
        if (mission !== member.mission) patch.mission = mission
        if (executor !== member.executor) patch.executor = executor
        if (model !== member.model) patch.model = model
        if (paused !== member.paused) patch.paused = paused
        const runtimeChanged = executor !== member.executor || model !== member.model
        if (runtimeChanged && restartOnSwitch) patch.restart = true
        if (Object.keys(patch).length === 0) {
          onClose()
          return
        }
        await onUpdate(member.id, patch)
      } else {
        await onAdd({
          name: trimmedName,
          role,
          mission,
          executor,
          model: model || undefined,
          startNow,
        })
      }
      onClose()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.config.saveFailed', { reason }))
    } finally {
      setSaving(false)
    }
  }

  const handleRemove = async () => {
    if (!member || !onRemove || removing) return
    setRemoving(true)
    setError('')
    try {
      await onRemove(member.id)
      onClose()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.config.removeFailed', { reason }))
    } finally {
      setRemoving(false)
    }
  }

  const runtimeChanged = isEdit && member ? (executor !== member.executor || model !== member.model) : false

  return (
    <Modal
      open={open}
      onCancel={onClose}
      title={isEdit && member ? t('swarm.v2.config.editTitle', { name: member.name }) : t('swarm.v2.config.addTitle')}
      footer={null}
      destroyOnClose
    >
      <form
        className="swarm-v2-form"
        onSubmit={event => {
          event.preventDefault()
          void handleSubmit()
        }}
      >
        <div className="swarm-v2-field">
          <label className="swarm-v2-field-label" htmlFor={nameId}>{t('swarm.v2.config.name')}</label>
          <Input
            id={nameId}
            value={name}
            maxLength={64}
            placeholder={t('swarm.v2.config.namePlaceholder')}
            disabled={saving || removing}
            onChange={event => setName(event.target.value)}
          />
        </div>

        {!isEdit && (
          <div className="swarm-v2-field">
            <label className="swarm-v2-field-label" htmlFor={roleId}>{t('swarm.v2.config.role')}</label>
            <Select
              id={roleId}
              aria-label={t('swarm.v2.config.role')}
              value={role}
              disabled={saving}
              onChange={value => setRole(value as SwarmV2MemberRole)}
              options={[
                { value: 'member', label: t('swarm.v2.role.member') },
                { value: 'main', label: t('swarm.v2.role.main') },
              ]}
            />
          </div>
        )}

        <div className="swarm-v2-field">
          <label className="swarm-v2-field-label" htmlFor={executorId}>{t('swarm.v2.config.executor')}</label>
          <Select
            id={executorId}
            aria-label={t('swarm.v2.config.executor')}
            value={executor}
            disabled={saving || removing}
            onChange={value => setExecutor(value as SwarmV2Executor)}
            options={executorOptions}
          />
        </div>

        <div className="swarm-v2-field">
          <label className="swarm-v2-field-label" htmlFor={modelId}>{t('swarm.v2.config.model')}</label>
          <Select
            id={modelId}
            aria-label={t('swarm.v2.config.model')}
            value={model}
            disabled={saving || removing}
            loading={gateway.loading}
            showSearch
            optionFilterProp="label"
            onChange={value => setModel(value || '')}
            options={modelOptions}
          />
          {gateway.loading && <p className="swarm-v2-hint" role="status">{t('swarm.v2.config.modelLoading')}</p>}
          {gateway.failed && <p className="swarm-v2-hint" role="status">{t('swarm.v2.config.modelFailed')}</p>}
        </div>

        <div className="swarm-v2-field">
          <label className="swarm-v2-field-label" htmlFor={missionId}>{t('swarm.v2.config.mission')}</label>
          <Input.TextArea
            id={missionId}
            value={mission}
            rows={4}
            placeholder={t('swarm.v2.config.missionPlaceholder')}
            disabled={saving || removing}
            onChange={event => setMission(event.target.value)}
          />
        </div>

        {!isEdit ? (
          <div className="swarm-v2-field-row">
            <label className="swarm-v2-field-label" htmlFor={startNowId}>{t('swarm.v2.config.startNow')}</label>
            <Switch id={startNowId} checked={startNow} disabled={saving} onChange={setStartNow} />
          </div>
        ) : (
          <>
            {runtimeChanged && (
              <div className="swarm-v2-field-row">
                <label className="swarm-v2-field-label" htmlFor={restartId}>{t('swarm.v2.config.restartOnSwitch')}</label>
                <Switch id={restartId} checked={restartOnSwitch} disabled={saving || removing} onChange={setRestartOnSwitch} />
              </div>
            )}
            <div className="swarm-v2-field-row">
              <label className="swarm-v2-field-label" htmlFor={pauseId}>{t('swarm.v2.config.pauseMember')}</label>
              <Switch id={pauseId} checked={paused} disabled={saving || removing} onChange={setPaused} />
            </div>
          </>
        )}

        {error && <p className="swarm-v2-composer-error" role="alert">{error}</p>}

        <div className="swarm-v2-modal-footer">
          {isEdit && member && onRemove && (
            <button
              type="button"
              className="tt-act danger"
              disabled={saving || removing}
              onClick={() => void handleRemove()}
            >
              <TrashIcon size={13} />
              <span>{t('swarm.v2.config.removeMember')}</span>
            </button>
          )}
          <div className="swarm-v2-modal-footer-end">
            <Button onClick={onClose} disabled={saving || removing}>
              {t('swarm.v2.config.cancel')}
            </Button>
            <Button type="primary" htmlType="submit" loading={saving} disabled={removing}>
              {isEdit ? t('swarm.v2.config.save') : t('swarm.v2.config.create')}
            </Button>
          </div>
        </div>
      </form>
    </Modal>
  )
}
