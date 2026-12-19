import { useMemo, useState } from 'react'
import { Switch } from 'antd'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
  ClockIcon,
  PencilIcon,
  PlusIcon,
  TrashIcon,
} from '../../icons'
import Timestamp from '../Timestamp'
import type {
  CreateSwarmV2CronRequest,
  SwarmV2Cron,
  SwarmV2CronDeliveryMode,
  SwarmV2Member,
  UpdateSwarmV2CronRequest,
} from './swarm-v2-api'
import { stripInlineMarkdown } from './swarm-v2-message-format'
import {
  DEFAULT_SCHEDULE_DRAFT,
  SCHEDULE_HOURLY_MINUTES,
  SCHEDULE_HOURLY_STEPS,
  SCHEDULE_ONCE_PRESET_MINUTES,
  SCHEDULE_WEEKDAY_ORDER,
  compileScheduleToCron,
  formatCronScheduleHuman,
  formatScheduleDraftHuman,
  normalizeCronDeliveryMode,
  parseCronToScheduleDraft,
  type ScheduleDraft,
  type ScheduleFrequency,
  type ScheduleWeekday,
} from './swarm-v2-schedule'

type Props = {
  teamPaused: boolean
  crons: SwarmV2Cron[]
  members: SwarmV2Member[]
  memberById: Map<string, SwarmV2Member>
  onCreateCron: (req: CreateSwarmV2CronRequest) => Promise<void>
  onUpdateCron: (cronId: string, patch: UpdateSwarmV2CronRequest) => Promise<SwarmV2Cron>
  onDeleteCron: (cronId: string) => Promise<void>
}

type ScheduleTemplateId = 'mainMorning' | 'mainEvening' | 'dataSync' | 'opsPatrol'

type ScheduleTemplateSpec = {
  id: ScheduleTemplateId
  preferMain: boolean
  frequency: ScheduleFrequency
  time?: string
  hourStep?: number
  hourMinute?: number
  deliveryMode: SwarmV2CronDeliveryMode
}

const SCHEDULE_TEMPLATES: readonly ScheduleTemplateSpec[] = [
  {
    id: 'mainMorning',
    preferMain: true,
    frequency: 'daily',
    time: '10:00',
    deliveryMode: 'direct',
  },
  {
    id: 'mainEvening',
    preferMain: true,
    frequency: 'daily',
    time: '20:30',
    deliveryMode: 'direct',
  },
  {
    id: 'dataSync',
    preferMain: false,
    frequency: 'daily',
    time: '09:30',
    deliveryMode: 'direct',
  },
  {
    id: 'opsPatrol',
    preferMain: false,
    frequency: 'hourly',
    hourStep: 2,
    hourMinute: 0,
    deliveryMode: 'direct',
  },
]

const ALL_FREQUENCIES: readonly ScheduleFrequency[] = ['daily', 'hourly', 'weekly', 'once', 'custom']

export default function SwarmV2ScheduleTab({
  teamPaused,
  crons,
  members,
  memberById,
  onCreateCron,
  onUpdateCron,
  onDeleteCron,
}: Props) {
  const { t } = useI18n()
  const [formOpen, setFormOpen] = useState(false)
  const [editingCronId, setEditingCronId] = useState<string | null>(null)
  const [editingIsOneShot, setEditingIsOneShot] = useState(false)
  const [editingOneShotRunAtMs, setEditingOneShotRunAtMs] = useState(0)

  const [name, setName] = useState('')
  const [targetMemberId, setTargetMemberId] = useState('')
  const [draft, setDraft] = useState<ScheduleDraft>(DEFAULT_SCHEDULE_DRAFT)
  const [onceMinutesText, setOnceMinutesText] = useState(String(DEFAULT_SCHEDULE_DRAFT.onceMinutes))
  const [deliveryMode, setDeliveryMode] = useState<SwarmV2CronDeliveryMode>('direct')
  const [prompt, setPrompt] = useState('')

  const [busy, setBusy] = useState(false)
  const [togglingId, setTogglingId] = useState<string | null>(null)
  const [error, setError] = useState('')

  const mainMember = useMemo(
    () => members.find(member => member.role === 'main') ?? null,
    [members],
  )
  const defaultTargetId = mainMember?.id || members[0]?.id || ''
  const effectiveTarget = targetMemberId || defaultTargetId
  const selectedTarget = effectiveTarget ? memberById.get(effectiveTarget) : undefined

  const isEditing = editingCronId !== null
  const availableFrequencies = useMemo(
    () => (isEditing && !editingIsOneShot
      ? ALL_FREQUENCIES.filter(freq => freq !== 'once')
      : ALL_FREQUENCIES),
    [isEditing, editingIsOneShot],
  )

  const compiled = useMemo(() => compileScheduleToCron(draft), [draft])
  const humanPreview = useMemo(() => formatScheduleDraftHuman(draft, t), [draft, t])

  const resetFormState = () => {
    setEditingCronId(null)
    setEditingIsOneShot(false)
    setEditingOneShotRunAtMs(0)
    setName('')
    setTargetMemberId(defaultTargetId)
    setDraft(DEFAULT_SCHEDULE_DRAFT)
    setOnceMinutesText(String(DEFAULT_SCHEDULE_DRAFT.onceMinutes))
    setDeliveryMode('direct')
    setPrompt('')
    setError('')
  }

  const openCreateForm = () => {
    if (formOpen && !isEditing) {
      setFormOpen(false)
      return
    }
    resetFormState()
    setFormOpen(true)
  }

  const openEditForm = (cron: SwarmV2Cron) => {
    const parsed = parseCronToScheduleDraft(cron)
    const isOneShot = !cron.schedule.trim()
    setEditingCronId(cron.id)
    setEditingIsOneShot(isOneShot)
    setEditingOneShotRunAtMs(isOneShot ? (cron.runAtMs || cron.nextRunMs || 0) : 0)
    setName(cron.name || '')
    setTargetMemberId(cron.targetMemberId || defaultTargetId)
    setDraft(parsed)
    setOnceMinutesText(String(parsed.onceMinutes))
    setDeliveryMode(normalizeCronDeliveryMode(cron.deliveryMode))
    setPrompt(cron.prompt || '')
    setError('')
    setFormOpen(true)
  }

  const closeForm = () => {
    setFormOpen(false)
    setEditingCronId(null)
    setEditingIsOneShot(false)
    setEditingOneShotRunAtMs(0)
    setError('')
  }

  const handleSelectFrequency = (frequency: ScheduleFrequency) => {
    setDraft(prev => {
      if (frequency === 'custom' && prev.frequency !== 'custom') {
        const currentCompiled = compileScheduleToCron(prev)
        return {
          ...prev,
          frequency,
          customCron: currentCompiled.schedule || prev.customCron,
        }
      }
      return { ...prev, frequency }
    })
  }

  const handleToggleWeekday = (day: ScheduleWeekday) => {
    setDraft(prev => {
      const exists = prev.weekdays.includes(day)
      if (exists && prev.weekdays.length <= 1) return prev
      const next = exists
        ? prev.weekdays.filter(d => d !== day)
        : [...prev.weekdays, day]
      return { ...prev, weekdays: next }
    })
  }

  const handleOnceMinutesChange = (value: string) => {
    setOnceMinutesText(value)
    const parsed = Number.parseFloat(value)
    setDraft(prev => ({
      ...prev,
      onceMinutes: Number.isFinite(parsed) ? parsed : 0,
    }))
  }

  const handleApplyTemplate = (spec: ScheduleTemplateSpec) => {
    if (spec.preferMain && mainMember) {
      setTargetMemberId(mainMember.id)
    }
    setName(t(`swarm.v2.cron.tpl.${spec.id}.name`))
    setPrompt(t(`swarm.v2.cron.tpl.${spec.id}.prompt`))
    setDeliveryMode(spec.deliveryMode)
    if (isEditing && editingIsOneShot) return
    const freq = isEditing && spec.frequency === 'once' ? 'daily' : spec.frequency
    setDraft(prev => ({
      ...prev,
      frequency: freq,
      time: spec.time ?? prev.time,
      weekdaysOnly: false,
      hourStep: spec.hourStep ?? prev.hourStep,
      hourMinute: spec.hourMinute ?? prev.hourMinute,
    }))
  }

  const handleSubmit = async () => {
    const trimmedPrompt = prompt.trim()
    if (!trimmedPrompt || !effectiveTarget || busy) return
    if (!isEditing && !compiled.valid) return
    if (isEditing && draft.frequency !== 'once' && !compiled.valid) return

    setBusy(true)
    setError('')
    try {
      if (isEditing && editingCronId) {
        const patch: UpdateSwarmV2CronRequest = {
          name: name.trim(),
          targetMemberId: effectiveTarget,
          prompt: trimmedPrompt,
          deliveryMode,
        }
        if (draft.frequency !== 'once' && compiled.schedule) {
          patch.schedule = compiled.schedule
        }
        await onUpdateCron(editingCronId, patch)
      } else {
        const req: CreateSwarmV2CronRequest = {
          name: name.trim() || undefined,
          targetMemberId: effectiveTarget,
          prompt: trimmedPrompt,
          deliveryMode,
        }
        if (draft.frequency === 'once') {
          req.afterSeconds = compiled.afterSeconds
        } else {
          req.schedule = compiled.schedule
        }
        await onCreateCron(req)
      }
      resetFormState()
      setFormOpen(false)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setBusy(false)
    }
  }

  const handleToggle = async (cron: SwarmV2Cron, enabled: boolean) => {
    setTogglingId(cron.id)
    setError('')
    try {
      await onUpdateCron(cron.id, { enabled })
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setTogglingId(null)
    }
  }

  const handleDelete = async (cronId: string) => {
    setError('')
    try {
      await onDeleteCron(cronId)
      if (editingCronId === cronId) {
        closeForm()
      }
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.actionFailed', { reason }))
    }
  }

  const isOneShotEdit = isEditing && editingIsOneShot
  const previewHumanText = isOneShotEdit ? t('swarm.v2.cron.oneShot') : humanPreview
  const previewRuleText = isOneShotEdit
    ? t('swarm.v2.cron.oneShotReadonlyRule')
    : draft.frequency === 'once'
      ? (compiled.afterSeconds ? `afterSeconds=${compiled.afterSeconds}` : t('swarm.v2.cron.invalidSchedule'))
      : (compiled.schedule || t('swarm.v2.cron.invalidSchedule'))

  const targetNameForPreview = selectedTarget?.name || t('swarm.v2.cron.target')
  const deliveryPreview = deliveryMode === 'group'
    ? t('swarm.v2.cron.previewDeliveryGroup', { name: targetNameForPreview })
    : t('swarm.v2.cron.previewDeliveryDirect', { name: targetNameForPreview })

  const canSubmit = !busy
    && Boolean(prompt.trim())
    && Boolean(effectiveTarget)
    && (isOneShotEdit ? true : compiled.valid)

  return (
    <div className="swarm-v2-schedule-tab">
      <div className="swarm-v2-guard-card">
        <div className="swarm-v2-guard-top">
          <span className="swarm-v2-guard-title">
            <ClockIcon size={14} />
            <span>{t('swarm.v2.cron.idleTickTitle')}</span>
          </span>
          <span className={`swarm-v2-st-pill ${teamPaused ? 'warn' : 'idle'}`}>
            {t(teamPaused ? 'swarm.v2.cron.pausedWithTeam' : 'swarm.v2.cron.guardActive')}
          </span>
        </div>
        <p className="swarm-v2-guard-desc">
          {t(teamPaused ? 'swarm.v2.cron.idleTickPausedDesc' : 'swarm.v2.cron.idleTickDesc')}
        </p>
      </div>

      <div className="swarm-v2-cron-head">
        <h3 className="swarm-v2-feed-sec-title">
          {t('swarm.v2.cron.listTitle', { count: crons.length })}
        </h3>
        <button
          type="button"
          className={`tt-act${formOpen && !isEditing ? ' on' : ''}`}
          onClick={openCreateForm}
        >
          <PlusIcon size={13} />
          <span>{t('swarm.v2.cron.newButton')}</span>
        </button>
      </div>

      {formOpen && (
        <form
          className="swarm-v2-inline-form is-boxed swarm-v2-cron-form"
          onSubmit={event => {
            event.preventDefault()
            void handleSubmit()
          }}
        >
          <div className="swarm-v2-cron-form-head">
            <strong className="swarm-v2-cron-form-title">
              {t(isEditing ? 'swarm.v2.cron.editTitle' : 'swarm.v2.cron.createTitle')}
            </strong>
            <span className="swarm-v2-cron-form-badge">
              {selectedTarget?.role === 'main'
                ? t('swarm.v2.cron.badgeMainRecommended')
                : t('swarm.v2.cron.badgeDirectMember', { name: targetNameForPreview })}
            </span>
          </div>

          {/* 1. Target member + name */}
          <div className="swarm-v2-cron-field">
            <div className="swarm-v2-cron-field-label">
              <span>{t('swarm.v2.cron.stepTarget')}</span>
              <span className="swarm-v2-cron-field-hint">{t('swarm.v2.cron.stepTargetHint')}</span>
            </div>
            <div className="swarm-v2-f-row">
              <select
                className="swarm-v2-f-select"
                aria-label={t('swarm.v2.cron.target')}
                value={effectiveTarget}
                disabled={busy || members.length === 0}
                onChange={event => setTargetMemberId(event.target.value)}
              >
                {members.map(member => (
                  <option key={member.id} value={member.id}>
                    {member.role === 'main'
                      ? t('swarm.v2.cron.memberMainOption', { name: member.name })
                      : member.name}
                  </option>
                ))}
              </select>
              <input
                className="swarm-v2-f-input"
                value={name}
                aria-label={t('swarm.v2.cron.namePlaceholder')}
                placeholder={t('swarm.v2.cron.namePlaceholder')}
                disabled={busy}
                onChange={event => setName(event.target.value)}
              />
            </div>
          </div>

          {/* 2. Frequency & time */}
          <div className="swarm-v2-cron-field">
            <div className="swarm-v2-cron-field-label">
              <span>{t('swarm.v2.cron.stepWhen')}</span>
              <span className="swarm-v2-cron-field-hint">
                {t(isOneShotEdit ? 'swarm.v2.cron.oneShotEditReadonlyHint' : 'swarm.v2.cron.stepWhenHint')}
              </span>
            </div>

            {isOneShotEdit ? (
              <div className="swarm-v2-cron-readonly-schedule" role="status">
                <span className="swarm-v2-st-pill idle">{t('swarm.v2.cron.oneShot')}</span>
                <span className="swarm-v2-cron-readonly-time">
                  {editingOneShotRunAtMs > 0 ? (
                    <>
                      {t('swarm.v2.cron.oneShotScheduledAt')} <Timestamp value={editingOneShotRunAtMs} />
                    </>
                  ) : (
                    t('swarm.v2.cron.oneShotReadonlyRule')
                  )}
                </span>
              </div>
            ) : (
              <>
                <div className="swarm-v2-mode-group swarm-v2-freq-seg" role="group" aria-label={t('swarm.v2.cron.stepWhen')}>
                  {availableFrequencies.map(freq => (
                    <button
                      key={freq}
                      type="button"
                      className="swarm-v2-mode-btn"
                      aria-pressed={draft.frequency === freq}
                      disabled={busy}
                      onClick={() => handleSelectFrequency(freq)}
                    >
                      {t(`swarm.v2.cron.freq.${freq}`)}
                    </button>
                  ))}
                </div>

                {draft.frequency === 'daily' && (
                  <div className="swarm-v2-cron-subrow">
                    <input
                      type="time"
                      className="swarm-v2-f-input mono swarm-v2-cron-time"
                      aria-label={t('swarm.v2.cron.timeLabel')}
                      value={draft.time}
                      disabled={busy}
                      onChange={event => setDraft(prev => ({ ...prev, time: event.target.value }))}
                    />
                    <label className="swarm-v2-cron-check">
                      <input
                        type="checkbox"
                        checked={draft.weekdaysOnly}
                        disabled={busy}
                        onChange={event => setDraft(prev => ({ ...prev, weekdaysOnly: event.target.checked }))}
                      />
                      <span>{t('swarm.v2.cron.weekdaysOnly')}</span>
                    </label>
                  </div>
                )}

                {draft.frequency === 'hourly' && (
                  <div className="swarm-v2-cron-subrow">
                    <select
                      className="swarm-v2-f-select"
                      aria-label={t('swarm.v2.cron.hourStepLabel')}
                      value={draft.hourStep}
                      disabled={busy}
                      onChange={event => setDraft(prev => ({ ...prev, hourStep: Number(event.target.value) }))}
                    >
                      {SCHEDULE_HOURLY_STEPS.map(step => (
                        <option key={step} value={step}>
                          {t('swarm.v2.cron.everyHoursOption', { step })}
                        </option>
                      ))}
                    </select>
                    <select
                      className="swarm-v2-f-select"
                      aria-label={t('swarm.v2.cron.hourMinuteLabel')}
                      value={draft.hourMinute}
                      disabled={busy}
                      onChange={event => setDraft(prev => ({ ...prev, hourMinute: Number(event.target.value) }))}
                    >
                      {SCHEDULE_HOURLY_MINUTES.map(min => (
                        <option key={min} value={min}>
                          {t('swarm.v2.cron.atMinuteOption', { minute: String(min).padStart(2, '0') })}
                        </option>
                      ))}
                    </select>
                  </div>
                )}

                {draft.frequency === 'weekly' && (
                  <div className="swarm-v2-cron-weekly">
                    <div className="swarm-v2-weekday-row" role="group" aria-label={t('swarm.v2.cron.weekdaysLabel')}>
                      {SCHEDULE_WEEKDAY_ORDER.map(day => (
                        <button
                          key={day}
                          type="button"
                          className="swarm-v2-day-chip"
                          aria-pressed={draft.weekdays.includes(day)}
                          disabled={busy}
                          onClick={() => handleToggleWeekday(day)}
                        >
                          {t(`swarm.v2.cron.weekdayLabel.${day}`)}
                        </button>
                      ))}
                    </div>
                    <div className="swarm-v2-cron-subrow">
                      <input
                        type="time"
                        className="swarm-v2-f-input mono swarm-v2-cron-time"
                        aria-label={t('swarm.v2.cron.timeLabel')}
                        value={draft.time}
                        disabled={busy}
                        onChange={event => setDraft(prev => ({ ...prev, time: event.target.value }))}
                      />
                    </div>
                  </div>
                )}

                {draft.frequency === 'once' && (
                  <div className="swarm-v2-cron-weekly">
                    <div className="swarm-v2-weekday-row">
                      {SCHEDULE_ONCE_PRESET_MINUTES.map(mins => (
                        <button
                          key={mins}
                          type="button"
                          className="swarm-v2-day-chip"
                          aria-pressed={draft.onceMinutes === mins}
                          disabled={busy}
                          onClick={() => handleOnceMinutesChange(String(mins))}
                        >
                          {mins >= 60
                            ? t('swarm.v2.cron.onceHoursChip', { hours: mins / 60 })
                            : t('swarm.v2.cron.onceMinutesChip', { minutes: mins })}
                        </button>
                      ))}
                    </div>
                    <div className="swarm-v2-cron-subrow">
                      <input
                        type="number"
                        min={1}
                        className="swarm-v2-f-input swarm-v2-cron-once-input"
                        value={onceMinutesText}
                        aria-label={t('swarm.v2.cron.afterMinutesPlaceholder')}
                        placeholder={t('swarm.v2.cron.afterMinutesPlaceholder')}
                        disabled={busy}
                        onChange={event => handleOnceMinutesChange(event.target.value)}
                      />
                      <span className="swarm-v2-cron-field-hint">{t('swarm.v2.cron.onceAutoDisableHint')}</span>
                    </div>
                  </div>
                )}

                {draft.frequency === 'custom' && (
                  <div className="swarm-v2-cron-subrow">
                    <input
                      className="swarm-v2-f-input mono"
                      value={draft.customCron}
                      aria-label={t('swarm.v2.cron.schedulePlaceholder')}
                      placeholder={t('swarm.v2.cron.schedulePlaceholder')}
                      disabled={busy}
                      onChange={event => setDraft(prev => ({ ...prev, customCron: event.target.value }))}
                    />
                  </div>
                )}
              </>
            )}
          </div>

          {/* 3. Delivery mode */}
          <div className="swarm-v2-cron-field">
            <div className="swarm-v2-cron-field-label">
              <span>{t('swarm.v2.cron.stepDelivery')}</span>
              <span className="swarm-v2-cron-field-hint">{t('swarm.v2.cron.stepDeliveryHint')}</span>
            </div>
            <div className="swarm-v2-delivery-grid" role="group" aria-label={t('swarm.v2.cron.stepDelivery')}>
              <button
                type="button"
                className="swarm-v2-delivery-opt"
                aria-pressed={deliveryMode === 'direct'}
                disabled={busy}
                onClick={() => setDeliveryMode('direct')}
              >
                <strong>{t('swarm.v2.cron.deliveryDirectTitle')}</strong>
                <span>{t('swarm.v2.cron.deliveryDirectDesc')}</span>
              </button>
              <button
                type="button"
                className="swarm-v2-delivery-opt"
                aria-pressed={deliveryMode === 'group'}
                disabled={busy}
                onClick={() => setDeliveryMode('group')}
              >
                <strong>{t('swarm.v2.cron.deliveryGroupTitle')}</strong>
                <span>{t('swarm.v2.cron.deliveryGroupDesc')}</span>
              </button>
            </div>
          </div>

          {/* 4. Prompt & quick templates */}
          <div className="swarm-v2-cron-field">
            <div className="swarm-v2-cron-field-label">
              <span>{t('swarm.v2.cron.stepPrompt')}</span>
              <span className="swarm-v2-cron-field-hint">{t('swarm.v2.cron.stepPromptHint')}</span>
            </div>
            <div className="swarm-v2-tpl-row">
              {SCHEDULE_TEMPLATES.map(spec => (
                <button
                  key={spec.id}
                  type="button"
                  className="swarm-v2-tpl-chip"
                  disabled={busy}
                  onClick={() => handleApplyTemplate(spec)}
                >
                  {t(`swarm.v2.cron.tpl.${spec.id}.chip`)}
                </button>
              ))}
            </div>
            <textarea
              className="swarm-v2-f-textarea"
              rows={3}
              value={prompt}
              aria-label={t('swarm.v2.cron.promptPlaceholder')}
              placeholder={t('swarm.v2.cron.promptPlaceholder')}
              disabled={busy}
              onChange={event => setPrompt(event.target.value)}
            />
          </div>

          {/* Live effective preview */}
          <div className={`swarm-v2-cron-preview${isOneShotEdit || compiled.valid ? '' : ' is-invalid'}`}>
            <div className="swarm-v2-cron-preview-main">
              <strong>{t('swarm.v2.cron.previewLabel')}</strong>
              <span>{previewHumanText} · {deliveryPreview}</span>
            </div>
            <div className="swarm-v2-cron-preview-rule">
              <code>{previewRuleText}</code>
              <span>{t('swarm.v2.cron.previewPauseNote')}</span>
            </div>
          </div>

          <div className="swarm-v2-f-actions">
            <button type="button" className="tt-act ghost" onClick={closeForm}>
              {t('common.cancel')}
            </button>
            <button
              type="submit"
              className="tt-act primary"
              disabled={!canSubmit}
            >
              {t(isEditing ? 'swarm.v2.cron.saveEdit' : 'swarm.v2.cron.save')}
            </button>
          </div>
        </form>
      )}

      {error && <p className="swarm-v2-composer-error" role="alert">{error}</p>}

      {crons.length === 0 ? (
        <p className="swarm-v2-inbox-empty">{t('swarm.v2.cron.empty')}</p>
      ) : (
        <div className="swarm-v2-cron-list">
          {crons.map(cron => {
            const target = memberById.get(cron.targetMemberId)
            const logoKind = target && isAgentKind(target.executor) ? target.executor : 'native'
            const title = cron.name || stripInlineMarkdown(cron.prompt)
            const humanFreq = formatCronScheduleHuman(cron, t)
            const mode = normalizeCronDeliveryMode(cron.deliveryMode)
            const promptPreview = stripInlineMarkdown(cron.prompt)
            const isCardEditing = editingCronId === cron.id && formOpen

            return (
              <div
                key={cron.id}
                className={`swarm-v2-cron-row${isCardEditing ? ' is-editing' : ''}${cron.enabled ? '' : ' is-off'}`}
              >
                <div className="swarm-v2-cron-top">
                  <span className="swarm-v2-cron-name">{title}</span>
                  <div className="swarm-v2-cron-actions">
                    <button
                      type="button"
                      className="tt-act ico ghost"
                      aria-label={`${t('swarm.v2.cron.edit')}: ${title}`}
                      onClick={() => openEditForm(cron)}
                    >
                      <PencilIcon size={13} />
                    </button>
                    <Switch
                      size="small"
                      aria-label={t('swarm.v2.cron.toggle', { name: title })}
                      checked={cron.enabled}
                      disabled={togglingId === cron.id}
                      onChange={checked => void handleToggle(cron, checked)}
                    />
                    <button
                      type="button"
                      className="tt-act danger ico ghost"
                      aria-label={`${t('swarm.v2.cron.delete')}: ${title}`}
                      onClick={() => void handleDelete(cron.id)}
                    >
                      <TrashIcon size={13} />
                    </button>
                  </div>
                </div>

                <div className="swarm-v2-cron-meta">
                  {target && (
                    <span className="swarm-v2-cron-target">
                      <span className="swarm-v2-av xs" data-state={target.state} aria-hidden="true">
                        <AgentLogo kind={logoKind} size={12} />
                      </span>
                      <span>{target.name}</span>
                    </span>
                  )}
                  <span className="swarm-v2-st-pill idle" title={cron.schedule || undefined}>
                    {humanFreq}
                  </span>
                  <span className={`swarm-v2-cron-delivery-pill${mode === 'group' ? ' is-group' : ''}`}>
                    {t(mode === 'group' ? 'swarm.v2.cron.deliveryBadgeGroup' : 'swarm.v2.cron.deliveryBadgeDirect')}
                  </span>
                  <span className="swarm-v2-cron-time-meta">
                    {teamPaused ? (
                      t('swarm.v2.cron.pausedWithTeam')
                    ) : cron.nextRunMs > 0 ? (
                      <>
                        {t('swarm.v2.cron.nextRunShort')} <Timestamp value={cron.nextRunMs} />
                      </>
                    ) : (
                      t('swarm.v2.cron.oneShot')
                    )}
                    {cron.lastRunMs > 0 && (
                      <>
                        {' · '}
                        {t('swarm.v2.cron.lastRunShort')} <Timestamp value={cron.lastRunMs} />
                      </>
                    )}
                  </span>
                </div>

                {promptPreview && (
                  <p className="swarm-v2-cron-prompt">
                    <span className="swarm-v2-cron-prompt-text">{promptPreview}</span>
                  </p>
                )}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
