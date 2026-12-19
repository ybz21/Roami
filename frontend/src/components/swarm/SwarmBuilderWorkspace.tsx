import {
  Fragment,
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { Button, Input, Select, Spin } from 'antd'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
  ArrowRight,
  CheckIcon,
  FileTextIcon,
  PanelRightIcon,
  RefreshIcon,
  WarnIcon,
} from '../../icons'
import BackButton from '../BackButton'
import { DirPicker } from '../sessions/DirPicker'
import {
  SWARM_V2_EXECUTORS,
  createSwarmV2,
  sendSwarmV2Message,
  type SwarmV2Executor,
  type SwarmV2Member,
} from './swarm-v2-api'
import {
  executorFullLabel,
  formatMemberRuntimeLabel,
  useSwarmV2GatewayCatalog,
} from './swarm-v2-models'
import { formatCronScheduleHuman } from './swarm-v2-schedule'
import SwarmV2ConfigModal from './SwarmV2ConfigModal'
import SwarmV2MemberPane from './SwarmV2MemberPane'
import { useSwarmV2 } from './useSwarmV2'
import './swarm-v2.css'
import './swarm-builder.css'

const FileBrowser = lazy(() => import('../files/FileBrowser'))

export type BuildRhythm = 'confirm' | 'direct'
type StepStatus = 'done' | 'active' | 'pending'

export type SwarmBuilderExtraStep = {
  id: string
  label: string
  done: boolean
  targetTab: string
}

export type SwarmBuilderExtraTab = {
  id: string
  label: string
  ready?: boolean
  content: ReactNode
}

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

export type SwarmBuilderWorkspaceProps = {
  swarmId?: string
  projectId?: string
  projectName?: string
  projectDir?: string
  title?: string
  badge?: string
  badgeAccent?: boolean
  launchHeading?: string
  launchSub?: string
  goalPlaceholder?: string
  presets?: SwarmBuilderPreset[]
  mainMission?: string
  buildPrompt?: (ctx: SwarmBuilderPromptContext) => string
  extraSteps?: SwarmBuilderExtraStep[]
  extraTabs?: SwarmBuilderExtraTab[]
  defaultTab?: string
  revisionTag?: string
  composerOption?: ReactNode
  onActivity?: () => void
  renderFiles?: (params: {
    dir: string
    active: boolean
    openRequest?: { path: string; nonce: number }
  }) => ReactNode
  onBack?: () => void
  onCreated?: (swarmId: string) => void
  onEnterTeam?: (swarmId: string) => void
  onManualCreate?: () => void
  manualLabel?: string
}

function deriveTeamName(goal: string, projectName?: string): string {
  const firstLine = goal.trim().split(/\r?\n/)[0]?.trim() || ''
  if (firstLine) {
    return firstLine.length > 24 ? firstLine.slice(0, 24) : firstLine
  }
  return projectName?.trim() || 'Swarm'
}

function memberGuideSlug(member: SwarmV2Member): string {
  const normalized = member.name
    .trim()
    .toLowerCase()
    .replace(/\s+/g, '-')
    .replace(/[^a-z0-9\u4e00-\u9fa5_-]/g, '')
  return normalized || member.id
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

export default function SwarmBuilderWorkspace({
  swarmId = '',
  projectId,
  projectName,
  projectDir,
  title,
  badge,
  badgeAccent = false,
  launchHeading,
  launchSub,
  goalPlaceholder,
  presets,
  mainMission,
  buildPrompt,
  extraSteps = [],
  extraTabs = [],
  defaultTab,
  revisionTag,
  composerOption,
  onActivity,
  renderFiles,
  onBack,
  onCreated,
  onEnterTeam,
  onManualCreate,
  manualLabel,
}: SwarmBuilderWorkspaceProps) {
  const { t } = useI18n()
  const execFieldId = useId()
  const modelFieldId = useId()
  const dirFieldId = useId()
  const nameFieldId = useId()
  const goalFieldId = useId()

  const initialTab = defaultTab || extraTabs[0]?.id || 'team'
  const [activeSwarmId, setActiveSwarmId] = useState(swarmId)
  const [isBuilding, setIsBuilding] = useState(!swarmId)

  // 0->1 launchpad draft state
  const [executor, setExecutor] = useState<SwarmV2Executor>('claude')
  const [model, setModel] = useState('')
  const [dir, setDir] = useState(projectDir || '')
  const [teamName, setTeamName] = useState('')
  const [rhythm, setRhythm] = useState<BuildRhythm>('confirm')
  const [goal, setGoal] = useState('')
  const [pickingDir, setPickingDir] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [submitError, setSubmitError] = useState('')

  // Split workspace state
  const [previewOpen, setPreviewOpen] = useState(true)
  const [activeTab, setActiveTab] = useState<string>(initialTab)
  const [fileRequest, setFileRequest] = useState<{ path: string; nonce: number }>()
  const [configTarget, setConfigTarget] = useState<{ open: boolean; member: SwarmV2Member | null }>({
    open: false,
    member: null,
  })
  const [pauseBusy, setPauseBusy] = useState(false)
  const [pendingOpening, setPendingOpening] = useState<{
    swarmId: string
    memberId: string
    body: string
    error: string
  } | null>(null)

  useEffect(() => {
    if (swarmId) {
      setActiveSwarmId(swarmId)
      setIsBuilding(false)
    }
  }, [swarmId])

  useEffect(() => {
    if (projectDir && !activeSwarmId) {
      setDir(projectDir)
    }
  }, [projectDir, activeSwarmId])

  const gateway = useSwarmV2GatewayCatalog(true)
  const swarm = useSwarmV2(activeSwarmId, { enabled: Boolean(activeSwarmId) })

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

  // Live activity callback whenever Swarm messages/artifacts/members increase (debounced ~1s).
  const activityBaselineRef = useRef<{
    swarmId: string
    messages: number
    artifacts: number
    members: number
  } | null>(null)

  const messageCount = swarm.data?.messages.length || 0
  const artifactCount = swarm.data?.artifacts.length || 0
  const memberCount = swarm.data?.members.length || 0

  useEffect(() => {
    if (!onActivity || !activeSwarmId || !swarm.data) return
    const prev = activityBaselineRef.current
    if (!prev || prev.swarmId !== activeSwarmId) {
      activityBaselineRef.current = {
        swarmId: activeSwarmId,
        messages: messageCount,
        artifacts: artifactCount,
        members: memberCount,
      }
      return
    }
    const grew = messageCount > prev.messages || artifactCount > prev.artifacts || memberCount > prev.members
    activityBaselineRef.current = {
      swarmId: activeSwarmId,
      messages: messageCount,
      artifacts: artifactCount,
      members: memberCount,
    }
    if (!grew) return
    const timer = setTimeout(() => {
      onActivity()
    }, 1000)
    return () => clearTimeout(timer)
  }, [onActivity, activeSwarmId, swarm.data, messageCount, artifactCount, memberCount])

  const activeMembers = useMemo(() => {
    const list = (swarm.data?.members || []).filter(item => !item.retired)
    return list.sort((a, b) => {
      if (a.role !== b.role) return a.role === 'main' ? -1 : 1
      return a.createdMs - b.createdMs
    })
  }, [swarm.data?.members])

  const memberById = useMemo(
    () => new Map((swarm.data?.members || []).map(item => [item.id, item])),
    [swarm.data?.members],
  )

  const mainMember = useMemo(
    () => activeMembers.find(item => item.role === 'main') || activeMembers[0] || null,
    [activeMembers],
  )

  const effectiveProjectDir = swarm.data?.swarm.projectDir || projectDir || dir

  const handleResumeTeam = useCallback(async () => {
    if (pauseBusy || !swarm.data) return
    setPauseBusy(true)
    try {
      await swarm.toggleTeamPause(false)
    } finally {
      setPauseBusy(false)
    }
  }, [pauseBusy, swarm])

  const handleStartBuild = async () => {
    const trimmedGoal = goal.trim()
    const trimmedDir = dir.trim()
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
      setIsBuilding(true)
      setActiveSwarmId(snap.swarm.id)
      setActiveTab(defaultTab || extraTabs[0]?.id || 'team')
      onCreated?.(snap.swarm.id)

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
          setPendingOpening(null)
        } catch (cause) {
          const reason = cause instanceof Error ? cause.message : String(cause)
          setPendingOpening({
            swarmId: snap.swarm.id,
            memberId: createdMain.id,
            body: openingBody,
            error: t('swarm.builder.openingFailed', { reason }),
          })
        }
      }
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setSubmitError(t('swarm.builder.createFailed', { reason }))
    } finally {
      setSubmitting(false)
    }
  }

  const handleRetryOpening = async () => {
    if (!pendingOpening) return
    try {
      await sendSwarmV2Message(pendingOpening.swarmId, {
        recipientMemberId: pendingOpening.memberId,
        body: pendingOpening.body,
      })
      setPendingOpening(null)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setPendingOpening(prev => prev ? { ...prev, error: t('swarm.builder.openingFailed', { reason }) } : null)
    }
  }

  const openMemberGuide = (member: SwarmV2Member) => {
    if (!effectiveProjectDir) return
    const base = effectiveProjectDir.replace(/\/$/, '')
    const path = `${base}/agents/${memberGuideSlug(member)}/AGENTS.md`
    setFileRequest({ path, nonce: Date.now() })
    setActiveTab('files')
  }

  // Build steps: 1. Blueprint -> ...extraSteps -> Team & guides -> Tasks & crons
  const steps = useMemo<{ id: string; label: string; status: StepStatus; targetTab: string }[]>(() => {
    const tasksCount = swarm.data?.tasks.length || 0
    const cronsCount = swarm.data?.crons.length || 0
    const hasTeam = activeMembers.length > 1
    const hasTasksOrCrons = tasksCount > 0 || cronsCount > 0
    const anyExtraDone = extraSteps.some(item => item.done)
    const blueprintDone = messageCount >= 2 || anyExtraDone || hasTeam

    const rawSteps: { id: string; label: string; done: boolean; targetTab: string }[] = [
      {
        id: 'blueprint',
        label: t('swarm.builder.step.blueprint'),
        done: blueprintDone,
        targetTab: extraTabs[0]?.id || 'team',
      },
      ...extraSteps,
      {
        id: 'team',
        label: t('swarm.builder.step.team'),
        done: hasTeam,
        targetTab: 'team',
      },
      {
        id: 'tasks',
        label: t('swarm.builder.step.tasks'),
        done: hasTasksOrCrons,
        targetTab: 'team',
      },
    ]

    let prevDone = true
    return rawSteps.map((step, index) => {
      const status: StepStatus = step.done ? 'done' : prevDone ? 'active' : 'pending'
      prevDone = step.done
      return {
        id: step.id,
        label: `${index + 1}. ${step.label}`,
        status,
        targetTab: step.targetTab,
      }
    })
  }, [swarm.data?.tasks.length, swarm.data?.crons.length, activeMembers.length, messageCount, extraSteps, extraTabs, t])

  const doneSteps = steps.filter(item => item.status === 'done').length

  const resolvedPresets = presets || [
    { label: t('swarm.builder.preset.1'), goal: t('swarm.builder.preset.1.goal') },
    { label: t('swarm.builder.preset.2'), goal: t('swarm.builder.preset.2.goal') },
    { label: t('swarm.builder.preset.3'), goal: t('swarm.builder.preset.3.goal') },
  ]

  // ── A. 0->1 Launchpad ──
  if (!activeSwarmId) {
    const dirLocked = Boolean(projectId && projectDir)
    const canSubmit = Boolean(goal.trim() && dir.trim()) && !submitting
    const resolvedPlaceholder = goalPlaceholder || t('swarm.builder.goalPlaceholder')

    return (
      <section className="swarm-builder" aria-label={t('swarm.builder.workspaceLabel')}>
        <header className="swarm-builder-head">
          <div className="swarm-builder-identity">
            {onBack && <BackButton label={t('common.back')} onClick={onBack} />}
            <h2 className="swarm-builder-title">{title || t('swarm.builder.title')}</h2>
            <span className={`swarm-builder-badge${badgeAccent ? ' is-accent' : ''}`}>
              {badge || t('swarm.builder.badge')}
            </span>
          </div>
        </header>

        <div className="swarm-builder-launch">
          <div className="swarm-builder-launch-box">
            <div>
              <h3 className="swarm-builder-launch-heading">
                {launchHeading || t('swarm.builder.launchHeading')}
              </h3>
              <p className="swarm-builder-launch-sub">
                {launchSub || t('swarm.builder.launchSub')}
              </p>
            </div>

            <div className="swarm-builder-config-grid">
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
            </div>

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
          </div>
        </div>

        <DirPicker
          open={pickingDir}
          start={dir || undefined}
          onPick={value => {
            setDir(value)
            setPickingDir(false)
          }}
          onClose={() => setPickingDir(false)}
        />
      </section>
    )
  }

  // ── B. Split Builder & Chat-Adjust Workspace ──
  const previewTabs: { id: string; label: string; ready?: boolean }[] = [
    ...extraTabs.map(tab => ({ id: tab.id, label: tab.label, ready: tab.ready })),
    { id: 'team', label: t('swarm.builder.tab.team'), ready: activeMembers.length > 0 },
    { id: 'files', label: t('swarm.builder.tab.files') },
  ]

  const currentTab = previewTabs.some(tab => tab.id === activeTab) ? activeTab : previewTabs[0].id
  const activeExtraTab = extraTabs.find(tab => tab.id === currentTab)

  const tasks = swarm.data?.tasks || []
  const crons = swarm.data?.crons || []
  const openTasksForConfigMember = configTarget.member
    ? tasks.filter(task => task.assigneeMemberId === configTarget.member!.id && task.status !== 'done').length
    : 0

  const statusBadgeText = isBuilding
    ? t('swarm.builder.progressBadge', { done: doneSteps, total: steps.length })
    : revisionTag || t('swarm.builder.membersBadge', { count: activeMembers.length })

  return (
    <section className="swarm-builder" aria-label={t('swarm.builder.workspaceLabel')}>
      <header className="swarm-builder-head">
        <div className="swarm-builder-identity">
          {onBack && <BackButton label={t('common.back')} onClick={onBack} />}
          <h2 className="swarm-builder-title">
            {swarm.data?.swarm.name || projectName || title || t('swarm.builder.title')}
          </h2>
          <span className={`swarm-builder-badge${badgeAccent ? ' is-accent' : ''}`}>
            {statusBadgeText}
          </span>
        </div>

        <div className="swarm-builder-head-actions">
          <Button
            icon={<PanelRightIcon size={14} />}
            onClick={() => setPreviewOpen(value => !value)}
          >
            {t(previewOpen ? 'swarm.builder.hidePreview' : 'swarm.builder.showPreview')}
          </Button>
          {onEnterTeam && (
            <Button type="primary" onClick={() => onEnterTeam(activeSwarmId)}>
              {t('swarm.builder.enterTeam')}
            </Button>
          )}
        </div>
      </header>

      <div className={`swarm-builder-body${previewOpen ? '' : ' is-chat-only'}`}>
        <div className="swarm-builder-chat">
          {pendingOpening && (
            <div className="swarm-builder-opening-banner" role="alert">
              <span>{pendingOpening.error}</span>
              <button
                type="button"
                className="tt-act"
                onClick={() => void handleRetryOpening()}
              >
                {t('swarm.builder.retryOpening')}
              </button>
            </div>
          )}

          {swarm.loading && !swarm.data ? (
            <div className="swarm-builder-center">
              <Spin />
            </div>
          ) : mainMember ? (
            <SwarmV2MemberPane
              key={mainMember.id}
              swarmId={activeSwarmId}
              teamPaused={Boolean(swarm.data?.swarm.paused)}
              pauseBusy={pauseBusy}
              onResumeTeam={handleResumeTeam}
              member={mainMember}
              modelTitleLookup={gateway.titleLookup}
              onControlSession={swarm.controlMemberSession}
              onSendDirect={(memberId, body) => swarm.sendMessage({ body, recipientMemberId: memberId })}
              onOpenConfig={member => setConfigTarget({ open: true, member })}
            />
          ) : (
            <div className="swarm-builder-center" role="status">
              <p>{t('swarm.builder.noMain')}</p>
              <button type="button" className="tt-act" onClick={() => void swarm.refresh()}>
                <RefreshIcon size={13} />
                <span>{t('swarm.builder.refresh')}</span>
              </button>
            </div>
          )}
        </div>

        {previewOpen && (
          <aside className="swarm-builder-preview" aria-label={t('swarm.builder.previewLabel')}>
            {isBuilding && (
              <div className="swarm-builder-steps" aria-label={t('swarm.builder.rhythmLabel')}>
                {steps.map((step, index) => (
                  <Fragment key={step.id}>
                    {index > 0 && <span className="swarm-builder-step-sep" aria-hidden="true" />}
                    <button
                      type="button"
                      className={`swarm-builder-step${step.status === 'done' ? ' is-done' : step.status === 'active' ? ' is-active' : ''}`}
                      onClick={() => setActiveTab(step.targetTab)}
                    >
                      {step.status === 'done' && <CheckIcon size={11} />}
                      <span>{step.label}</span>
                    </button>
                  </Fragment>
                ))}
              </div>
            )}

            <div className="swarm-builder-tabs-bar">
              <div className="swarm-builder-tabs" role="tablist">
                {previewTabs.map(tab => (
                  <button
                    key={tab.id}
                    type="button"
                    role="tab"
                    aria-selected={currentTab === tab.id}
                    className={`swarm-builder-tab${currentTab === tab.id ? ' is-active' : ''}`}
                    onClick={() => setActiveTab(tab.id)}
                  >
                    <span>{tab.label}</span>
                    {tab.ready && <span className="swarm-builder-tab-dot" aria-hidden="true" />}
                  </button>
                ))}
              </div>
              {revisionTag && <span className="swarm-builder-rev-tag">{revisionTag}</span>}
            </div>

            {currentTab === 'files' ? (
              <div className="swarm-builder-preview-files">
                {renderFiles ? (
                  renderFiles({
                    dir: effectiveProjectDir,
                    active: currentTab === 'files',
                    openRequest: fileRequest,
                  })
                ) : effectiveProjectDir ? (
                  <Suspense fallback={<div className="swarm-builder-center"><Spin /></div>}>
                    <FileBrowser
                      dir={effectiveProjectDir}
                      active={currentTab === 'files'}
                      chrome="tree"
                      autoFocusSearch={false}
                      collapseEmptyPreview
                      layout="split"
                      openRequest={fileRequest}
                    />
                  </Suspense>
                ) : (
                  <div className="swarm-builder-preview-scroll">
                    <p className="swarm-builder-empty-hint">{t('swarm.builder.filesUnavailable')}</p>
                  </div>
                )}
              </div>
            ) : (
              <div className="swarm-builder-preview-scroll">
                {activeExtraTab && activeExtraTab.content}

                {currentTab === 'team' && (
                  <>
                    <section className="swarm-builder-section">
                      <div className="swarm-builder-section-head">
                        <span>{t('swarm.builder.sectionMembers')}</span>
                        <span>{activeMembers.length}</span>
                      </div>
                      <div className="swarm-builder-member-list">
                        {activeMembers.map(member => {
                          const logoKind = isAgentKind(member.executor) ? member.executor : 'native'
                          const runtimeLabel = formatMemberRuntimeLabel(member.executor, member.model, gateway.titleLookup)
                          const slug = memberGuideSlug(member)
                          return (
                            <div key={member.id} className="swarm-builder-member-row">
                              <span className="swarm-v2-av sm" data-state={member.state} aria-hidden="true">
                                <AgentLogo kind={logoKind} size={15} />
                              </span>
                              <div className="swarm-builder-member-main">
                                <div className="swarm-builder-member-top">
                                  <span className="swarm-builder-member-name">
                                    <span>{member.name}</span>
                                    {member.role === 'main' && (
                                      <span className="swarm-v2-role-tag">{t('swarm.v2.role.main')}</span>
                                    )}
                                    <span className={`swarm-v2-st-pill ${member.state}`}>
                                      {t(`swarm.v2.state.${member.state}`)}
                                    </span>
                                  </span>
                                  <span className="swarm-builder-exec-pill">{runtimeLabel}</span>
                                </div>
                                {member.mission && (
                                  <p className="swarm-builder-member-mission">{member.mission}</p>
                                )}
                                {effectiveProjectDir && (
                                  <div className="swarm-builder-member-foot">
                                    <button
                                      type="button"
                                      className="swarm-builder-guide-link"
                                      aria-label={`${t('swarm.builder.openGuide')}: agents/${slug}/AGENTS.md`}
                                      onClick={() => openMemberGuide(member)}
                                    >
                                      <FileTextIcon size={12} />
                                      <span>{`agents/${slug}/AGENTS.md`}</span>
                                    </button>
                                  </div>
                                )}
                              </div>
                            </div>
                          )
                        })}
                      </div>
                    </section>

                    <section className="swarm-builder-section">
                      <div className="swarm-builder-section-head">
                        <span>{t('swarm.builder.sectionTasks')}</span>
                        <span>{tasks.length}</span>
                      </div>
                      {tasks.length === 0 ? (
                        <p className="swarm-builder-empty-hint">{t('swarm.builder.emptyTasks')}</p>
                      ) : (
                        <div className="swarm-builder-item-list">
                          {tasks.map(task => {
                            const assignee = task.assigneeMemberId ? memberById.get(task.assigneeMemberId) : null
                            return (
                              <div key={task.id} className="swarm-builder-item-card">
                                <div className="swarm-builder-item-top">
                                  <span>{task.title}</span>
                                  <span className="swarm-builder-exec-pill">{t(`swarm.v2.task.status.${task.status}`)}</span>
                                </div>
                                {(assignee || task.description) && (
                                  <div className="swarm-builder-item-meta">
                                    {assignee && <span>{assignee.name}</span>}
                                    {task.description && <p className="swarm-builder-item-desc">{task.description}</p>}
                                  </div>
                                )}
                              </div>
                            )
                          })}
                        </div>
                      )}
                    </section>

                    <section className="swarm-builder-section">
                      <div className="swarm-builder-section-head">
                        <span>{t('swarm.builder.sectionCrons')}</span>
                        <span>{crons.length}</span>
                      </div>
                      {crons.length === 0 ? (
                        <p className="swarm-builder-empty-hint">{t('swarm.builder.emptyCrons')}</p>
                      ) : (
                        <div className="swarm-builder-item-list">
                          {crons.map(cron => {
                            const target = cron.targetMemberId ? memberById.get(cron.targetMemberId) : null
                            return (
                              <div key={cron.id} className="swarm-builder-item-card">
                                <div className="swarm-builder-item-top">
                                  <span>{cron.name || cron.prompt}</span>
                                  <span className="swarm-builder-exec-pill">{formatCronScheduleHuman(cron, t)}</span>
                                </div>
                                <div className="swarm-builder-item-meta">
                                  {target && <span>{target.name}</span>}
                                  {!cron.enabled && <span>{t('swarm.builder.cronDisabled')}</span>}
                                  {cron.name && cron.prompt && <p className="swarm-builder-item-desc">{cron.prompt}</p>}
                                </div>
                              </div>
                            )
                          })}
                        </div>
                      )}
                    </section>
                  </>
                )}
              </div>
            )}
          </aside>
        )}
      </div>

      <SwarmV2ConfigModal
        open={configTarget.open}
        member={configTarget.member}
        openTaskCount={openTasksForConfigMember}
        gateway={gateway}
        onClose={() => setConfigTarget({ open: false, member: null })}
        onAdd={swarm.addMember}
        onUpdate={swarm.updateMember}
        onControlSession={swarm.controlMemberSession}
        onRemove={swarm.removeMember}
      />
    </section>
  )
}
