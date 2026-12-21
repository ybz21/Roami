import { useCallback, useEffect, useId, useMemo, useState, type ReactNode } from 'react'
import { Button, Input, Select } from 'antd'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import { AgentLogo, ArrowRight, WarnIcon } from '../../icons'
import { DirPicker } from '../sessions/DirPicker'
import {
  SWARM_V2_EXECUTORS,
  createSwarmV2,
  sendSwarmV2Message,
  type SwarmV2Executor,
} from './swarm-v2-api'
import { executorFullLabel, useSwarmV2GatewayCatalog } from './swarm-v2-models'
import './swarm-builder.css'

export type BuildRhythm = 'confirm' | 'direct'

export type SwarmBuilderPreset = {
  label: string
  goal: string
}

export type SwarmBuilderPromptContext = {
  goal: string
  rhythm: BuildRhythm
  swarmId: string
  projectId?: string
}

export type PendingOpeningMessage = {
  swarmId: string
  memberId: string
  body: string
  error: string
}

export function deriveTeamName(goal: string, projectName?: string): string {
  const firstLine = goal.trim().split(/\r?\n/)[0]?.trim() || ''
  if (firstLine) {
    return firstLine.length > 24 ? firstLine.slice(0, 24) : firstLine
  }
  return projectName?.trim() || 'Swarm'
}

export function buildDefaultOpeningPrompt(params: SwarmBuilderPromptContext): string {
  const rhythmLine = params.rhythm === 'confirm'
    ? '构建节奏：请先给出一页简版蓝图（角色分工、执行器与模型建议、核心任务与定时）等我确认，确认后再执行 CLI 落地。'
    : '构建节奏：请按合理默认值直接执行 CLI 完成搭建，边落地边简要汇报进度，方便我边看右侧预览边微调。'
  const modeLine = `模式：普通 Swarm（swarmId=${params.swarmId}）。请按 swarm skill 梳理成员角色、编写成员手册、创建任务与定时。`
  return [
    `目标：${params.goal.trim()}`,
    rhythmLine,
    modeLine,
  ].join('\n\n')
}

export type SwarmLaunchpadFormProps = {
  projectId?: string
  projectName?: string
  projectDir?: string
  /** Modal / embedded mode hides the standalone heading and directory field (owned by the parent). */
  embedded?: boolean
  launchHeading?: string
  launchSub?: string
  goalPlaceholder?: string
  presets?: SwarmBuilderPreset[]
  mainMission?: string
  buildPrompt?: (ctx: SwarmBuilderPromptContext) => string
  composerOption?: ReactNode
  onManualCreate?: () => void
  manualLabel?: string
  onStarted: (swarmId: string, pendingOpening: PendingOpeningMessage | null) => void
}

export default function SwarmLaunchpadForm({
  projectId,
  projectName,
  projectDir,
  embedded = false,
  launchHeading,
  launchSub,
  goalPlaceholder,
  presets,
  mainMission,
  buildPrompt,
  composerOption,
  onManualCreate,
  manualLabel,
  onStarted,
}: SwarmLaunchpadFormProps) {
  const { t } = useI18n()
  const execFieldId = useId()
  const modelFieldId = useId()
  const dirFieldId = useId()
  const nameFieldId = useId()
  const goalFieldId = useId()

  const [executor, setExecutor] = useState<SwarmV2Executor>('claude')
  const [model, setModel] = useState('')
  const [dir, setDir] = useState(projectDir || '')
  const [teamName, setTeamName] = useState('')
  const [rhythm, setRhythm] = useState<BuildRhythm>('confirm')
  const [goal, setGoal] = useState('')
  const [pickingDir, setPickingDir] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [submitError, setSubmitError] = useState('')

  useEffect(() => {
    if (projectDir) setDir(projectDir)
  }, [projectDir])

  const gateway = useSwarmV2GatewayCatalog(true)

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
    return items
  }, [filteredModels, t])

  const handleSelectExecutor = useCallback((nextExec: SwarmV2Executor) => {
    setExecutor(nextExec)
    const nextModels = gateway.modelsForExecutor(nextExec)
    if (model && !nextModels.some(item => item.value === model)) {
      setModel('')
    }
  }, [gateway, model])

  const executorOptions = useMemo(
    () => SWARM_V2_EXECUTORS.map(kind => ({
      value: kind,
      label: (
        <span className="swarm-v2-executor-opt">
          <span className="tt-agentmark" aria-hidden="true">
            <AgentLogo kind={isAgentKind(kind) ? kind : 'native'} size={14} />
          </span>
          <span>{executorFullLabel(kind)}</span>
        </span>
      ),
    })),
    [],
  )

  const resolvedPresets = presets || [
    { label: t('swarm.builder.preset.1'), goal: t('swarm.builder.preset.1.goal') },
    { label: t('swarm.builder.preset.2'), goal: t('swarm.builder.preset.2.goal') },
    { label: t('swarm.builder.preset.3'), goal: t('swarm.builder.preset.3.goal') },
  ]

  const effectiveDir = embedded ? (projectDir || dir) : dir
  const dirLocked = Boolean(projectId && projectDir)
  const canSubmit = Boolean(goal.trim() && effectiveDir.trim()) && !submitting
  const resolvedPlaceholder = goalPlaceholder || t('swarm.builder.goalPlaceholder')

  const handleStartBuild = async () => {
    const trimmedGoal = goal.trim()
    const trimmedDir = effectiveDir.trim()
    if (!trimmedGoal || !trimmedDir || submitting) return
    setSubmitting(true)
    setSubmitError('')
    try {
      const resolvedName = teamName.trim() || deriveTeamName(trimmedGoal, projectName)
      const mission = mainMission || t('swarm.builder.defaultMission')
      const snap = await createSwarmV2({
        name: resolvedName,
        projectId: projectId || undefined,
        projectDir: trimmedDir,
        members: [
          {
            name: 'Main',
            role: 'main',
            executor,
            model: model || undefined,
            mission,
            startNow: true,
          },
        ],
      })
      const createdMain = snap.members.find(item => item.role === 'main') || snap.members[0]
      let pending: PendingOpeningMessage | null = null
      if (createdMain) {
        const promptCtx: SwarmBuilderPromptContext = {
          goal: trimmedGoal,
          rhythm,
          swarmId: snap.swarm.id,
          projectId,
        }
        const openingBody = buildPrompt ? buildPrompt(promptCtx) : buildDefaultOpeningPrompt(promptCtx)
        try {
          await sendSwarmV2Message(snap.swarm.id, {
            recipientMemberId: createdMain.id,
            body: openingBody,
          })
        } catch (cause) {
          const reason = cause instanceof Error ? cause.message : String(cause)
          pending = {
            swarmId: snap.swarm.id,
            memberId: createdMain.id,
            body: openingBody,
            error: t('swarm.builder.openingFailed', { reason }),
          }
        }
      }
      onStarted(snap.swarm.id, pending)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setSubmitError(t('swarm.builder.createFailed', { reason }))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className={`swarm-builder-launch-box${embedded ? ' is-embedded' : ''}`}>
      {!embedded && (
        <div>
          <h3 className="swarm-builder-launch-heading">
            {launchHeading || t('swarm.builder.launchHeading')}
          </h3>
          <p className="swarm-builder-launch-sub">
            {launchSub || t('swarm.builder.launchSub')}
          </p>
        </div>
      )}

      <div className={`swarm-builder-config-grid${embedded ? ' is-embedded' : ''}`}>
        <div className="swarm-builder-field">
          <label className="swarm-builder-field-label" htmlFor={execFieldId}>
            {t('swarm.builder.mainExecutor')}
          </label>
          <Select
            id={execFieldId}
            aria-label={t('swarm.builder.mainExecutor')}
            value={executor}
            disabled={submitting}
            onChange={value => handleSelectExecutor(value)}
            options={executorOptions}
          />
        </div>

        <div className="swarm-builder-field">
          <label className="swarm-builder-field-label" htmlFor={modelFieldId}>
            {t('swarm.builder.mainModel')}
          </label>
          <Select
            id={modelFieldId}
            aria-label={t('swarm.builder.mainModel')}
            value={model}
            disabled={submitting}
            loading={gateway.loading}
            showSearch
            optionFilterProp="label"
            onChange={value => setModel(value || '')}
            options={modelOptions}
          />
        </div>

        {!embedded ? (
          <div className="swarm-builder-field">
            <label className="swarm-builder-field-label" htmlFor={dirFieldId}>
              {t('swarm.builder.projectDir')}
            </label>
            <div className="swarm-builder-dir-row">
              <Input
                id={dirFieldId}
                value={dir}
                readOnly={dirLocked}
                disabled={submitting}
                placeholder={t('swarm.builder.projectDirPlaceholder')}
                onChange={event => setDir(event.target.value)}
              />
              {!dirLocked && (
                <button
                  type="button"
                  className="tt-act"
                  disabled={submitting}
                  onClick={() => setPickingDir(true)}
                >
                  {t('common.browse')}
                </button>
              )}
            </div>
          </div>
        ) : (
          <div className="swarm-builder-field">
            <label className="swarm-builder-field-label" htmlFor={nameFieldId}>
              {t('swarm.builder.teamName')}
            </label>
            <Input
              id={nameFieldId}
              value={teamName}
              maxLength={80}
              disabled={submitting}
              placeholder={t('swarm.builder.teamNamePlaceholder')}
              onChange={event => setTeamName(event.target.value)}
            />
          </div>
        )}
      </div>

      {!embedded && (
        <div className="swarm-builder-name-row">
          <label className="swarm-builder-field-label" htmlFor={nameFieldId}>
            {t('swarm.builder.teamName')}
          </label>
          <Input
            id={nameFieldId}
            value={teamName}
            maxLength={80}
            disabled={submitting}
            placeholder={t('swarm.builder.teamNamePlaceholder')}
            onChange={event => setTeamName(event.target.value)}
          />
        </div>
      )}

      <div className="swarm-builder-rhythm-grid" role="radiogroup" aria-label={t('swarm.builder.rhythmLabel')}>
        <button
          type="button"
          role="radio"
          aria-checked={rhythm === 'confirm'}
          className={`swarm-builder-rhythm-opt${rhythm === 'confirm' ? ' is-active' : ''}`}
          disabled={submitting}
          onClick={() => setRhythm('confirm')}
        >
          <strong>
            <span>{t('swarm.builder.rhythmConfirmTitle')}</span>
            <span className="swarm-builder-tag-rec">{t('swarm.builder.recommended')}</span>
          </strong>
          <small>{t('swarm.builder.rhythmConfirmDesc')}</small>
        </button>
        <button
          type="button"
          role="radio"
          aria-checked={rhythm === 'direct'}
          className={`swarm-builder-rhythm-opt${rhythm === 'direct' ? ' is-active' : ''}`}
          disabled={submitting}
          onClick={() => setRhythm('direct')}
        >
          <strong>{t('swarm.builder.rhythmDirectTitle')}</strong>
          <small>{t('swarm.builder.rhythmDirectDesc')}</small>
        </button>
      </div>

      <div className="swarm-builder-composer">
        <textarea
          id={goalFieldId}
          className="swarm-builder-textarea"
          aria-label={resolvedPlaceholder}
          placeholder={resolvedPlaceholder}
          value={goal}
          disabled={submitting}
          onChange={event => setGoal(event.target.value)}
        />
        <div className="swarm-builder-composer-foot">
          <div className="swarm-builder-composer-left">{composerOption}</div>
          <div className="swarm-builder-composer-right">
            {onManualCreate && (
              <Button disabled={submitting} onClick={onManualCreate}>
                {manualLabel || t('swarm.builder.manualCreate')}
              </Button>
            )}
            <Button
              type="primary"
              icon={<ArrowRight size={14} />}
              loading={submitting}
              disabled={!canSubmit}
              onClick={() => void handleStartBuild()}
            >
              {t('swarm.builder.startBuild')}
            </Button>
          </div>
        </div>
      </div>

      {submitError && (
        <div className="swarm-builder-error" role="alert">
          <div className="swarm-builder-error-left">
            <WarnIcon size={14} />
            <span>{submitError}</span>
          </div>
        </div>
      )}

      <div className="swarm-builder-presets">
        <span className="swarm-builder-presets-label">{t('swarm.builder.presetsLabel')}</span>
        {resolvedPresets.map(preset => (
          <button
            key={preset.label}
            type="button"
            className="swarm-builder-chip"
            disabled={submitting}
            onClick={() => setGoal(preset.goal)}
          >
            {preset.label}
          </button>
        ))}
      </div>

      {!embedded && (
        <DirPicker
          open={pickingDir}
          start={dir || undefined}
          onPick={value => {
            setDir(value)
            setPickingDir(false)
          }}
          onClose={() => setPickingDir(false)}
        />
      )}
    </div>
  )
}
