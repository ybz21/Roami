import { useEffect, useId, useMemo, useState } from 'react'
import { Button, Input, Select, Switch } from 'antd'
import {
  AgentLogo,
  CloseIcon,
  PlayIcon,
  PlusIcon,
  RefreshIcon,
  StopIcon,
  TrashIcon,
} from '../../icons'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  type AddSwarmV2MemberRequest,
  type SwarmV2Executor,
  type SwarmV2Member,
  type SwarmV2MemberRole,
  type SwarmV2SessionAction,
  type SwarmV2SwitchMode,
  type UpdateSwarmV2MemberRequest,
} from './swarm-v2-api'
import {
  executorFullLabel,
  getSwarmV2Executors,
  type SwarmV2GatewayCatalogState,
} from './swarm-v2-models'

type Props = {
  open: boolean
  member: SwarmV2Member | null
  openTaskCount?: number
  gateway: SwarmV2GatewayCatalogState
  onClose: () => void
  onAdd: (req: AddSwarmV2MemberRequest) => Promise<SwarmV2Member>
  onUpdate: (memberId: string, patch: UpdateSwarmV2MemberRequest) => Promise<SwarmV2Member>
  onControlSession?: (memberId: string, action: SwarmV2SessionAction) => Promise<SwarmV2Member>
  onRemove?: (memberId: string) => Promise<void>
}

export default function SwarmV2ConfigModal({
  open,
  member,
  openTaskCount = 0,
  gateway,
  onClose,
  onAdd,
  onUpdate,
  onControlSession,
  onRemove,
}: Props) {
  const { t } = useI18n()
  const isEdit = member !== null
  const titleId = useId()
  const nameId = useId()
  const roleId = useId()
  const modelId = useId()
  const missionId = useId()
  const pauseId = useId()
  const startNowId = useId()

  const executors = useMemo(() => getSwarmV2Executors(), [])

  const [name, setName] = useState('')
  const [role, setRole] = useState<SwarmV2MemberRole>('member')
  const [executor, setExecutor] = useState<SwarmV2Executor>('claude')
  const [model, setModel] = useState('')
  const [mission, setMission] = useState('')
  const [paused, setPaused] = useState(false)
  const [startNow, setStartNow] = useState(true)
  const [switchMode, setSwitchMode] = useState<SwarmV2SwitchMode>('after_turn')
  const [removeArmed, setRemoveArmed] = useState(false)
  const [saving, setSaving] = useState(false)
  const [removing, setRemoving] = useState(false)
  const [sessionBusy, setSessionBusy] = useState<SwarmV2SessionAction | null>(null)
  const [error, setError] = useState('')

  // Reset all draft fields cleanly whenever drawer opens or target member changes (unsaved edits discarded on cancel).
  useEffect(() => {
    if (!open) return
    setName(member?.name || '')
    setRole(member?.role || 'member')
    setExecutor(member?.executor || 'claude')
    setModel(member?.model || '')
    setMission(member?.mission || '')
    setPaused(Boolean(member?.paused))
    setStartNow(true)
    setSwitchMode('after_turn')
    setRemoveArmed(false)
    setError('')
    setSaving(false)
    setRemoving(false)
    setSessionBusy(null)
  }, [open, member])

  useEffect(() => {
    if (!open) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !saving && !removing) {
        event.preventDefault()
        onClose()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [open, saving, removing, onClose])

  const filteredModels = useMemo(
    () => gateway.modelsForExecutor(executor),
    [gateway, executor],
  )

  const modelOptions = useMemo(() => {
    const items: { value: string; label: string }[] = [
      { value: '', label: t('swarm.v2.config.modelDefault') },
    ]
    const seen = new Set<string>([''])
    for (const item of filteredModels) {
      if (!seen.has(item.value)) {
        seen.add(item.value)
        items.push({ value: item.value, label: item.label })
      }
    }
    if (model && !seen.has(model)) {
      const friendly = gateway.resolveModelName(model)
      items.push({ value: model, label: friendly || t('swarm.v2.config.modelConfiguredFallback') })
    }
    return items
  }, [filteredModels, model, gateway, t])

  const handleSelectExecutor = (nextExec: SwarmV2Executor) => {
    setExecutor(nextExec)
    const nextModels = gateway.modelsForExecutor(nextExec)
    if (model && !nextModels.some(item => item.value === model)) {
      setModel(nextModels[0]?.value || '')
    }
  }

  if (!open) return null

  const runtimeChanged = isEdit && member
    ? (executor !== member.executor || model !== member.model)
    : false
  const isBusyWorking = Boolean(isEdit && member && member.state === 'working')
  const isOnline = Boolean(isEdit && member && member.state !== 'offline' && member.sessionId)
  const busy = saving || removing || sessionBusy !== null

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
        if (runtimeChanged) {
          const effectiveMode: SwarmV2SwitchMode = isBusyWorking ? switchMode : 'immediate'
          patch.switchMode = effectiveMode
          if (effectiveMode === 'immediate') patch.restart = true
        }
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

  const handleControl = async (action: SwarmV2SessionAction) => {
    if (!member || !onControlSession || busy) return
    setSessionBusy(action)
    setError('')
    try {
      await onControlSession(member.id, action)
      onClose()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.member.actionFailed', { reason }))
    } finally {
      setSessionBusy(null)
    }
  }

  const handleRemoveClick = async () => {
    if (!member || !onRemove || busy) return
    if (!removeArmed) {
      setRemoveArmed(true)
      return
    }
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

  const memberLogoKind = member && isAgentKind(member.executor) ? member.executor : 'native'
  const fromLabel = member ? executorFullLabel(member.executor) : ''
  const toLabel = executorFullLabel(executor)

  return (
    <div
      className="swarm-v2-drawer-backdrop"
      onClick={event => {
        if (event.target === event.currentTarget && !busy) onClose()
      }}
    >
      <div
        className="swarm-v2-settings-drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
      >
        <div className="swarm-v2-settings-head">
          <div className="swarm-v2-settings-title" id={titleId}>
            {isEdit && member ? (
              <span className="swarm-v2-av xs" data-state={member.state} aria-hidden="true">
                <AgentLogo kind={memberLogoKind} size={13} />
              </span>
            ) : (
              <PlusIcon size={15} />
            )}
            <span>
              {isEdit && member
                ? t('swarm.v2.config.editTitle', { name: member.name })
                : t('swarm.v2.config.addTitle')}
            </span>
          </div>
          <button
            type="button"
            className="tt-act ico ghost"
            aria-label={t('swarm.v2.config.close')}
            disabled={busy}
            onClick={onClose}
          >
            <CloseIcon size={14} />
          </button>
        </div>

        <form
          className="swarm-v2-settings-form"
          onSubmit={event => {
            event.preventDefault()
            void handleSubmit()
          }}
        >
          <div className="swarm-v2-settings-body">
            <div className="swarm-v2-field">
              <label className="swarm-v2-field-label" htmlFor={nameId}>{t('swarm.v2.config.name')}</label>
              <Input
                id={nameId}
                value={name}
                maxLength={64}
                placeholder={t('swarm.v2.config.namePlaceholder')}
                disabled={busy}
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
                  disabled={busy}
                  onChange={value => setRole(value as SwarmV2MemberRole)}
                  options={[
                    { value: 'member', label: t('swarm.v2.role.member') },
                    { value: 'main', label: t('swarm.v2.role.main') },
                  ]}
                />
              </div>
            )}

            <div className="swarm-v2-field">
              <span className="swarm-v2-field-label">{t('swarm.v2.config.executor')}</span>
              <div className="swarm-v2-exec-grid" role="radiogroup" aria-label={t('swarm.v2.config.executor')}>
                {executors.map(item => {
                  const selected = executor === item.id
                  const logoKind = isAgentKind(item.id) ? item.id : 'native'
                  return (
                    <button
                      key={item.id}
                      type="button"
                      role="radio"
                      aria-checked={selected}
                      className={`swarm-v2-exec-opt${selected ? ' is-on' : ''}`}
                      disabled={busy}
                      onClick={() => handleSelectExecutor(item.id)}
                    >
                      <span className="tt-agentmark" aria-hidden="true">
                        <AgentLogo kind={logoKind} size={15} />
                      </span>
                      <span>{item.label}</span>
                    </button>
                  )
                })}
              </div>
            </div>

            <div className="swarm-v2-field">
              <label className="swarm-v2-field-label" htmlFor={modelId}>{t('swarm.v2.config.model')}</label>
              <Select
                id={modelId}
                aria-label={t('swarm.v2.config.model')}
                value={model}
                disabled={busy}
                loading={gateway.loading}
                showSearch
                optionFilterProp="label"
                onChange={value => setModel(value || '')}
                options={modelOptions}
              />
              <span className="swarm-v2-field-hint">
                {gateway.loading
                  ? t('swarm.v2.config.modelLoading')
                  : gateway.failed
                    ? t('swarm.v2.config.modelFailed')
                    : t('swarm.v2.config.modelGatewayHint')}
              </span>
            </div>

            {runtimeChanged && member && (
              <div className="swarm-v2-switch-plan" role="note">
                <span className="swarm-v2-switch-plan-title">
                  {t('swarm.v2.config.switchPlanTitle', { from: fromLabel, to: toLabel })}
                </span>
                <ol className="swarm-v2-switch-steps">
                  <li>
                    <strong>{t(isBusyWorking ? 'swarm.v2.config.step1BusyTitle' : 'swarm.v2.config.step1IdleTitle')}</strong>
                    <span>{t(isBusyWorking ? 'swarm.v2.config.step1BusyDesc' : 'swarm.v2.config.step1IdleDesc')}</span>
                  </li>
                  <li>
                    <strong>{t('swarm.v2.config.step2Title')}</strong>
                    <span>{t('swarm.v2.config.step2Desc', { count: openTaskCount })}</span>
                  </li>
                  <li>
                    <strong>{t('swarm.v2.config.step3Title')}</strong>
                    <span>{t('swarm.v2.config.step3Desc', { executor: toLabel })}</span>
                  </li>
                  <li>
                    <strong>{t('swarm.v2.config.step4Title')}</strong>
                    <span>{t('swarm.v2.config.step4Desc')}</span>
                  </li>
                </ol>
                {isBusyWorking && (
                  <div className="swarm-v2-switch-when" role="radiogroup" aria-label={t('swarm.v2.config.switchTiming')}>
                    <label className="swarm-v2-switch-when-opt">
                      <input
                        type="radio"
                        name="swarm-v2-switch-when"
                        value="after_turn"
                        checked={switchMode === 'after_turn'}
                        onChange={() => setSwitchMode('after_turn')}
                      />
                      <span>{t('swarm.v2.config.switchAfterTurn')}</span>
                    </label>
                    <label className="swarm-v2-switch-when-opt">
                      <input
                        type="radio"
                        name="swarm-v2-switch-when"
                        value="immediate"
                        checked={switchMode === 'immediate'}
                        onChange={() => setSwitchMode('immediate')}
                      />
                      <span>{t('swarm.v2.config.switchImmediate')}</span>
                    </label>
                  </div>
                )}
              </div>
            )}

            <div className="swarm-v2-field">
              <label className="swarm-v2-field-label" htmlFor={missionId}>{t('swarm.v2.config.mission')}</label>
              <Input.TextArea
                id={missionId}
                value={mission}
                rows={5}
                placeholder={t('swarm.v2.config.missionPlaceholder')}
                disabled={busy}
                onChange={event => setMission(event.target.value)}
              />
            </div>

            {!isEdit ? (
              <div className="swarm-v2-field-row">
                <label className="swarm-v2-field-label" htmlFor={startNowId}>{t('swarm.v2.config.startNow')}</label>
                <Switch id={startNowId} checked={startNow} disabled={busy} onChange={setStartNow} />
              </div>
            ) : (
              <div className="swarm-v2-drawer-lifecycle">
                <span className="swarm-v2-field-label">{t('swarm.v2.config.sessionControl')}</span>
                <span className="swarm-v2-field-hint">
                  {t('swarm.v2.config.unreadQueue', { count: member?.unreadCount ?? 0 })}
                </span>
                <div className="swarm-v2-lifecycle-btns">
                  {onControlSession && !isOnline && (
                    <button
                      type="button"
                      className="tt-act ok"
                      disabled={busy}
                      onClick={() => void handleControl('start')}
                    >
                      <PlayIcon size={12} />
                      <span>{t('swarm.v2.member.start')}</span>
                    </button>
                  )}
                  {onControlSession && isOnline && (
                    <>
                      <button
                        type="button"
                        className="tt-act"
                        disabled={busy}
                        onClick={() => void handleControl('restart')}
                      >
                        <RefreshIcon size={13} />
                        <span>{t('swarm.v2.member.restart')}</span>
                      </button>
                      <button
                        type="button"
                        className="tt-act"
                        disabled={busy}
                        onClick={() => void handleControl('stop')}
                      >
                        <StopIcon size={12} />
                        <span>{t('swarm.v2.member.stop')}</span>
                      </button>
                    </>
                  )}
                  {member && member.role !== 'main' && onRemove && (
                    <button
                      type="button"
                      className={`tt-act danger${removeArmed ? ' is-armed' : ''}`}
                      disabled={busy}
                      onClick={() => void handleRemoveClick()}
                    >
                      <TrashIcon size={13} />
                      <span>
                        {removeArmed
                          ? t('swarm.v2.config.confirmRemoveMember', { name: member.name })
                          : t('swarm.v2.config.removeMember')}
                      </span>
                    </button>
                  )}
                </div>
                <div className="swarm-v2-field-row">
                  <label className="swarm-v2-field-label" htmlFor={pauseId}>{t('swarm.v2.config.pauseMember')}</label>
                  <Switch id={pauseId} checked={paused} disabled={busy} onChange={setPaused} />
                </div>
              </div>
            )}

            {error && <p className="swarm-v2-composer-error" role="alert">{error}</p>}
          </div>

          <div className="swarm-v2-settings-foot">
            <Button onClick={onClose} disabled={busy}>
              {t('swarm.v2.config.cancel')}
            </Button>
            <Button type="primary" htmlType="submit" loading={saving} disabled={removing || sessionBusy !== null}>
              {!isEdit
                ? t('swarm.v2.config.create')
                : runtimeChanged
                  ? t('swarm.v2.config.switchAndSave')
                  : t('swarm.v2.config.save')}
            </Button>
          </div>
        </form>
      </div>
    </div>
  )
}
