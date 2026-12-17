import { useCallback, useEffect, useMemo, useState } from 'react'
import { Button, Input, Select, Spin } from 'antd'
import {
  AgentLogo,
  ChecklistIcon,
  ClockIcon,
  CloseIcon,
  FileTextIcon,
  GearIcon,
  HashIcon,
  PanelRightIcon,
  PauseIcon,
  PlayIcon,
  PlusIcon,
  SwarmIcon,
  TrashIcon,
  UserIcon,
  WarnIcon,
} from '../../icons'
import { agentName, isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { usePersistedViewState } from '../../view-state'
import BackButton from '../BackButton'
import type { ComposerAttachmentItem } from '../chat/ConversationComposer'
import MobileSubPage from '../MobileSubPage'
import Timestamp from '../Timestamp'
import { shortModelName } from './swarm-chat-model'
import {
  type SwarmV2Artifact,
  type SwarmV2Member,
  type SwarmV2TaskStatus,
} from './swarm-v2-api'
import {
  artifactBaseName,
  toProjectRelativePath,
  type SwarmV2ReplyTarget,
} from './swarm-v2-message-format'
import { useSwarmV2 } from './useSwarmV2'
import SwarmV2ArtifactPreview from './SwarmV2ArtifactPreview'
import SwarmV2ConfigModal from './SwarmV2ConfigModal'
import SwarmV2GroupChat from './SwarmV2GroupChat'
import SwarmV2MemberPane from './SwarmV2MemberPane'
import SwarmV2Stage from './SwarmV2Stage'
import './swarm-v2.css'

export type SwarmV2WorkspaceProps = {
  swarmId: string
  onOpenFile?: (path: string, projectDir: string) => void
  onOpenSession?: (sessionId: string) => void
  openTerm?: (sessionId: string) => void
  onBack?: () => void
}

type InspectorTab = 'artifacts' | 'tasks' | 'crons'
type StageDockMode = 'bottom' | 'full' | 'collapsed'
type PhoneOverlay = null | 'members' | 'stage' | 'drawer' | 'artifact'

const TASK_STATUSES: SwarmV2TaskStatus[] = ['todo', 'doing', 'done', 'blocked']

export default function SwarmV2Workspace({
  swarmId,
  onOpenFile,
  onOpenSession,
  openTerm,
  onBack,
}: SwarmV2WorkspaceProps) {
  const { t } = useI18n()
  const { phone, size } = useLayout()
  const swarm = useSwarmV2(swarmId)
  const handleOpenSession = onOpenSession ?? openTerm

  const [selected, setSelected] = useState<'group' | string>('group')
  const [inspectorOpen, setInspectorOpen] = usePersistedViewState(
    'swarm.v2.inspector.open',
    'roami.swarm.v2.inspector.open',
    size === 'large',
    {
      policy: 'view',
      parse: raw => raw === '1' || raw === 'true',
      serialize: value => (value ? '1' : '0'),
    },
  )
  const [stageMode, setStageMode] = usePersistedViewState<StageDockMode>(
    'swarm.v2.stage.mode',
    'roami.swarm.v2.stage.mode',
    'bottom',
    {
      policy: 'view',
      parse: raw => (raw === 'full' || raw === 'collapsed' ? raw : 'bottom'),
      serialize: value => value,
    },
  )
  const [inspectorTab, setInspectorTab] = useState<InspectorTab>('artifacts')
  const [selectedArtifactId, setSelectedArtifactId] = useState<string | null>(null)
  const [phoneOverlay, setPhoneOverlay] = useState<PhoneOverlay>(null)
  const [memberFilterId, setMemberFilterId] = useState<string | null>(null)
  const [jumpToMessage, setJumpToMessage] = useState<{ id: number; nonce: number } | null>(null)
  const [configTarget, setConfigTarget] = useState<{ open: boolean; member: SwarmV2Member | null }>({
    open: false,
    member: null,
  })

  // Group composer state (lifted so switching to a member pane and back preserves draft, attachments & reply target)
  const [groupDraft, setGroupDraft] = useState('')
  const [groupAttachments, setGroupAttachments] = useState<ComposerAttachmentItem[]>([])
  const [groupReplyTarget, setGroupReplyTarget] = useState<SwarmV2ReplyTarget | null>(null)
  const [draftFocusNonce, setDraftFocusNonce] = useState(0)
  const [pauseBusy, setPauseBusy] = useState(false)
  const [workspaceError, setWorkspaceError] = useState('')
  const [expandedTaskIds, setExpandedTaskIds] = useState<Record<string, boolean>>({})

  useEffect(() => {
    setGroupDraft('')
    setGroupAttachments([])
    setGroupReplyTarget(null)
  }, [swarmId])

  // Quick add task form
  const [taskTitle, setTaskTitle] = useState('')
  const [taskAssignee, setTaskAssignee] = useState('')
  const [taskBusy, setTaskBusy] = useState(false)
  const [taskError, setTaskError] = useState('')

  // Quick add cron form
  const [cronMode, setCronMode] = useState<'cron' | 'once'>('cron')
  const [cronSchedule, setCronSchedule] = useState('0 9 * * *')
  const [cronAfterMinutes, setCronAfterMinutes] = useState('30')
  const [cronTarget, setCronTarget] = useState('')
  const [cronPrompt, setCronPrompt] = useState('')
  const [cronBusy, setCronBusy] = useState(false)
  const [cronError, setCronError] = useState('')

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

  const onlineCount = useMemo(
    () => activeMembers.filter(m => m.state !== 'offline').length,
    [activeMembers],
  )

  const selectedMember = useMemo(
    () => (selected === 'group' ? null : activeMembers.find(m => m.id === selected) || null),
    [selected, activeMembers],
  )

  const defaultCronTarget = cronTarget || activeMembers[0]?.id || ''

  const handleOpenFile = useMemo(() => {
    if (!onOpenFile) return undefined
    return (targetPath: string, baseDir: string) => {
      const effectiveDir = baseDir || swarm.data?.swarm.projectDir || ''
      const relative = toProjectRelativePath(targetPath, effectiveDir)
      if (!relative) return
      onOpenFile(relative, effectiveDir)
    }
  }, [onOpenFile, swarm.data?.swarm.projectDir])

  const selectChannel = useCallback((next: 'group' | string) => {
    setSelected(next)
    if (phone) setPhoneOverlay(null)
  }, [phone])

  const handleSelectArtifact = useCallback((artifact: SwarmV2Artifact) => {
    setSelectedArtifactId(artifact.id)
    if (phone) {
      setPhoneOverlay('artifact')
      return
    }
    setInspectorTab('artifacts')
    setInspectorOpen(true)
    if (stageMode === 'full') setStageMode('bottom')
  }, [phone, setInspectorOpen, stageMode, setStageMode])

  const handleStageSelectMember = useCallback((memberId: string) => {
    setMemberFilterId(prev => (prev === memberId ? null : memberId))
    setSelected('group')
    if (phone) setPhoneOverlay(null)
  }, [phone])

  const handleJumpToFlow = useCallback((flow: { messageId?: number; artifactId?: string }) => {
    if (flow.artifactId) {
      const targetArtifact = swarm.data?.artifacts.find(item => item.id === flow.artifactId)
      if (targetArtifact) {
        handleSelectArtifact(targetArtifact)
        return
      }
    }
    if (flow.messageId) {
      setSelected('group')
      if (phone) setPhoneOverlay(null)
      setJumpToMessage(prev => ({ id: flow.messageId!, nonce: (prev?.nonce || 0) + 1 }))
    }
  }, [swarm.data?.artifacts, handleSelectArtifact, phone])

  const handleApproveArtifact = useCallback(async (artifact: SwarmV2Artifact) => {
    const prefix = artifact.memberName ? `@${artifact.memberName} ` : ''
    const body = `${prefix}${t('swarm.v2.artifact.approveMessage', { path: artifact.path })}`
    await swarm.sendMessage({ body })
    if (phone) setPhoneOverlay(null)
  }, [swarm, t, phone])

  const handleRequestArtifactChanges = useCallback((artifact: SwarmV2Artifact) => {
    const prefix = artifact.memberName ? `@${artifact.memberName} ` : ''
    setGroupDraft(`${prefix}${t('swarm.v2.artifact.feedbackDraft', { path: artifact.path })}`)
    setSelected('group')
    if (phone) setPhoneOverlay(null)
    setDraftFocusNonce(n => n + 1)
  }, [t, phone])

  const toggleDesktopInspector = () => {
    setInspectorOpen(prev => !prev)
  }

  const handleToggleStageFromHeader = () => {
    setStageMode(prev => (prev === 'collapsed' ? 'bottom' : prev === 'full' ? 'bottom' : 'collapsed'))
  }

  const handleTogglePause = async () => {
    if (pauseBusy || !swarm.data) return
    setPauseBusy(true)
    setWorkspaceError('')
    try {
      await swarm.toggleTeamPause(!swarm.data.swarm.paused)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setWorkspaceError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setPauseBusy(false)
    }
  }

  const handleAddTask = async () => {
    const title = taskTitle.trim()
    if (!title || taskBusy) return
    setTaskBusy(true)
    setTaskError('')
    try {
      await swarm.createTask({
        title,
        assigneeMemberId: taskAssignee || undefined,
      })
      setTaskTitle('')
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setTaskError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setTaskBusy(false)
    }
  }

  const handleUpdateTaskStatus = async (taskId: string, status: SwarmV2TaskStatus) => {
    setTaskError('')
    try {
      await swarm.updateTask(taskId, { status })
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setTaskError(t('swarm.v2.actionFailed', { reason }))
    }
  }

  const handleAddCron = async () => {
    const prompt = cronPrompt.trim()
    const targetMemberId = defaultCronTarget
    if (!prompt || !targetMemberId || cronBusy) return
    setCronBusy(true)
    setCronError('')
    try {
      if (cronMode === 'cron') {
        const schedule = cronSchedule.trim()
        if (!schedule) return
        await swarm.createCron({ targetMemberId, schedule, prompt })
      } else {
        const minutes = Number.parseFloat(cronAfterMinutes)
        if (!Number.isFinite(minutes) || minutes <= 0) return
        await swarm.createCron({ targetMemberId, afterSeconds: Math.round(minutes * 60), prompt })
      }
      setCronPrompt('')
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setCronError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setCronBusy(false)
    }
  }

  const handleDeleteCron = async (cronId: string) => {
    setCronError('')
    try {
      await swarm.deleteCron(cronId)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setCronError(t('swarm.v2.actionFailed', { reason }))
    }
  }

  if (swarm.loading && !swarm.data) {
    return (
      <div className="swarm-v2" aria-label={t('swarm.v2.workspaceLabel')}>
        <div className="swarm-v2-empty"><Spin /></div>
      </div>
    )
  }

  if (swarm.missing) {
    return (
      <div className="swarm-v2" aria-label={t('swarm.v2.workspaceLabel')}>
        <p className="swarm-v2-empty" role="status">{t('swarm.v2.notFound')}</p>
      </div>
    )
  }

  if (!swarm.data) {
    return (
      <div className="swarm-v2" aria-label={t('swarm.v2.workspaceLabel')}>
        <div className="swarm-v2-empty" role="alert">
          <p>{t('swarm.v2.loadFailed')}</p>
          <button type="button" className="tt-act" onClick={() => void swarm.refresh()}>
            {t('swarm.v2.retry')}
          </button>
        </div>
      </div>
    )
  }

  const { swarm: summary, tasks, artifacts, crons } = swarm.data
  const showDesktopInspector = !phone && inspectorOpen
  const activeMobileArtifact = selectedArtifactId
    ? artifacts.find(item => item.id === selectedArtifactId) || artifacts[0] || null
    : artifacts[0] || null

  const reconnectingBadge = swarm.reconnecting && !swarm.connected ? (
    <span className="swarm-v2-badge warn" role="status">{t('swarm.v2.reconnecting')}</span>
  ) : null

  const desktopInspectorToggle = (
    <button
      type="button"
      className={`tt-act ico${showDesktopInspector ? ' on' : ''}`}
      aria-label={showDesktopInspector ? t('swarm.v2.closeDrawer') : t('swarm.v2.openDrawer')}
      aria-expanded={showDesktopInspector}
      onClick={toggleDesktopInspector}
    >
      <PanelRightIcon size={15} />
    </button>
  )

  const phoneHeaderActions = (
    <>
      {reconnectingBadge}
      <button
        type="button"
        className="tt-act ico"
        aria-label={t('swarm.v2.stage.title')}
        onClick={() => setPhoneOverlay('stage')}
      >
        <SwarmIcon size={15} />
      </button>
      <button
        type="button"
        className="tt-act ico"
        aria-label={t('swarm.v2.membersNav')}
        onClick={() => setPhoneOverlay('members')}
      >
        <UserIcon size={15} />
      </button>
      <button
        type="button"
        className="tt-act ico"
        aria-label={t('swarm.v2.openDrawer')}
        onClick={() => setPhoneOverlay('drawer')}
      >
        <PanelRightIcon size={15} />
      </button>
    </>
  )

  const renderMembersNavContent = () => (
    <>
      <div className="swarm-v2-sidebar-head">
        <div className="swarm-v2-team-meta">
          {!phone && onBack && <BackButton label={t('common.back')} onClick={onBack} />}
          <h2 className="swarm-v2-team-name">{summary.name}</h2>
          {summary.paused && <span className="swarm-v2-badge warn">{t('swarm.v2.pausedBadge')}</span>}
        </div>
        <div className="swarm-v2-sidebar-actions">
          <button
            type="button"
            className={`tt-act ico ${summary.paused ? 'ok' : ''}`}
            aria-label={summary.paused ? t('swarm.v2.resumeTeam') : t('swarm.v2.pauseTeam')}
            aria-pressed={summary.paused}
            disabled={pauseBusy}
            onClick={() => void handleTogglePause()}
          >
            {summary.paused ? <PlayIcon size={12} /> : <PauseIcon size={12} />}
          </button>
          <button
            type="button"
            className="tt-act ico"
            aria-label={t('swarm.v2.addMember')}
            onClick={() => setConfigTarget({ open: true, member: null })}
          >
            <PlusIcon size={14} />
          </button>
        </div>
      </div>

      {workspaceError && (
        <div className="swarm-v2-error-banner" role="alert">
          <WarnIcon size={14} />
          <span className="swarm-v2-error-banner-text">{workspaceError}</span>
        </div>
      )}

      <nav className="swarm-v2-member-list" aria-label={t('swarm.v2.membersNav')}>
        <button
          type="button"
          className="swarm-v2-nav-item"
          aria-current={selectedMember === null ? 'true' : undefined}
          onClick={() => selectChannel('group')}
        >
          <HashIcon size={15} />
          <span className="swarm-v2-nav-body">
            <span className="swarm-v2-nav-name">{t('swarm.v2.groupChat')}</span>
            <span className="swarm-v2-nav-sub">
              {t('swarm.v2.groupChatSubtitle', { count: activeMembers.length, online: onlineCount })}
            </span>
          </span>
        </button>

        {activeMembers.map(member => {
          const logoKind = isAgentKind(member.executor) ? member.executor : 'native'
          const frameworkLabel = member.executor === 'claude' ? 'Claude Code' : agentName(member.executor)
          const modelLabel = shortModelName(member.model) || member.model
          return (
            <button
              key={member.id}
              type="button"
              className="swarm-v2-nav-item"
              aria-current={selectedMember?.id === member.id ? 'true' : undefined}
              onClick={() => selectChannel(member.id)}
            >
              <span
                className="swarm-v2-dot"
                data-state={member.state}
                aria-label={t(`swarm.v2.state.${member.state}`)}
              />
              <span className="swarm-v2-nav-body">
                <span className="swarm-v2-nav-title-row">
                  <span className="swarm-v2-nav-name">{member.name}</span>
                  {member.role === 'main' && (
                    <span className="swarm-v2-badge accent">{t('swarm.v2.role.main')}</span>
                  )}
                  {member.paused && (
                    <span className="swarm-v2-badge warn">{t('swarm.v2.memberPausedBadge')}</span>
                  )}
                </span>
                <span className="swarm-v2-nav-sub">
                  <span className="tt-agentmark" aria-hidden="true">
                    <AgentLogo kind={logoKind} size={12} />
                  </span>
                  <span>{modelLabel ? `${frameworkLabel} · ${modelLabel}` : frameworkLabel}</span>
                </span>
              </span>
              {member.lastError && (
                <span className="swarm-v2-warn-ico" aria-label={t('swarm.v2.member.lastError')}>
                  <WarnIcon size={14} />
                </span>
              )}
            </button>
          )
        })}
      </nav>
    </>
  )

  const renderInspectorTabsBody = (forMobile: boolean) => (
    <>
      {inspectorTab === 'artifacts' && (
        forMobile ? (
          <div className="swarm-v2-drawer-scroll">
            <p className="swarm-v2-hint">{t('swarm.v2.artifact.reviewHint')}</p>
            {artifacts.length === 0 ? (
              <p className="swarm-v2-hint">{t('swarm.v2.artifact.empty')}</p>
            ) : (
              <ul className="swarm-v2-list">
                {artifacts.map(artifact => (
                  <li key={artifact.id} className="swarm-v2-list-row">
                    <button
                      type="button"
                      className="swarm-v2-artifact-btn"
                      aria-label={t('swarm.v2.artifact.open', { path: artifact.path })}
                      onClick={() => handleSelectArtifact(artifact)}
                    >
                      <span className="swarm-v2-artifact-path">
                        <FileTextIcon size={13} />
                        <span>{artifact.path}</span>
                      </span>
                      {artifact.summary && <span className="swarm-v2-row-title">{artifact.summary}</span>}
                      <span className="swarm-v2-row-meta">
                        <span>{artifact.memberName}</span>
                        <Timestamp value={artifact.createdMs} />
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        ) : (
          <SwarmV2ArtifactPreview
            artifacts={artifacts}
            selectedArtifactId={selectedArtifactId}
            onSelectArtifact={artifact => setSelectedArtifactId(artifact.id)}
            projectDir={summary.projectDir}
            onApproveArtifact={handleApproveArtifact}
            onRequestChanges={handleRequestArtifactChanges}
            onOpenFile={handleOpenFile}
          />
        )
      )}

      {inspectorTab === 'tasks' && (
        <div className="swarm-v2-drawer-scroll">
          <form
            className="swarm-v2-inline-form"
            onSubmit={event => {
              event.preventDefault()
              void handleAddTask()
            }}
          >
            <Input
              value={taskTitle}
              aria-label={t('swarm.v2.task.titlePlaceholder')}
              placeholder={t('swarm.v2.task.titlePlaceholder')}
              disabled={taskBusy}
              onChange={event => setTaskTitle(event.target.value)}
            />
            <div className="swarm-v2-inline-row">
              <Select
                style={{ flex: 1 }}
                aria-label={t('swarm.v2.task.assignee')}
                value={taskAssignee}
                disabled={taskBusy}
                onChange={setTaskAssignee}
                options={[
                  { value: '', label: t('swarm.v2.task.unassigned') },
                  ...activeMembers.map(member => ({ value: member.id, label: member.name })),
                ]}
              />
              <Button
                htmlType="submit"
                icon={<PlusIcon size={13} />}
                loading={taskBusy}
                disabled={!taskTitle.trim()}
              >
                {t('swarm.v2.task.create')}
              </Button>
            </div>
            {taskError && <p className="swarm-v2-composer-error" role="alert">{taskError}</p>}
          </form>

          {tasks.length === 0 ? (
            <p className="swarm-v2-hint">{t('swarm.v2.task.empty')}</p>
          ) : (
            <ul className="swarm-v2-list">
              {tasks.map(task => {
                const assignee = task.assigneeMemberId ? memberById.get(task.assigneeMemberId) : null
                const expanded = Boolean(expandedTaskIds[task.id])
                return (
                  <li key={task.id} className="swarm-v2-list-row">
                    <div className="swarm-v2-row-top">
                      <span className="swarm-v2-row-title">{task.title}</span>
                      <Select
                        size="small"
                        aria-label={`${t('swarm.v2.task.statusLabel')}: ${task.title}`}
                        value={task.status}
                        onChange={status => {
                          void handleUpdateTaskStatus(task.id, status as SwarmV2TaskStatus)
                        }}
                        options={TASK_STATUSES.map(status => ({
                          value: status,
                          label: t(`swarm.v2.task.status.${status}`),
                        }))}
                      />
                    </div>
                    {task.description && (
                      <button
                        type="button"
                        className={`swarm-v2-task-desc-btn${expanded ? ' is-expanded' : ''}`}
                        aria-expanded={expanded}
                        onClick={() => setExpandedTaskIds(prev => ({ ...prev, [task.id]: !prev[task.id] }))}
                      >
                        <span className="swarm-v2-hint swarm-v2-task-desc">{task.description}</span>
                      </button>
                    )}
                    <div className="swarm-v2-row-meta">
                      <span>{assignee ? assignee.name : t('swarm.v2.task.unassigned')}</span>
                      {task.needHuman && (
                        <span className="swarm-v2-badge warn">
                          <WarnIcon size={11} />
                          <span>{t('swarm.v2.task.needHuman')}</span>
                        </span>
                      )}
                    </div>
                  </li>
                )
              })}
            </ul>
          )}

          <div className="swarm-v2-members-section">
            <h4 className="swarm-v2-section-title">{t('swarm.v2.membersNav')}</h4>
            <ul className="swarm-v2-list">
              {activeMembers.map(member => {
                const logoKind = isAgentKind(member.executor) ? member.executor : 'native'
                const frameworkLabel = member.executor === 'claude' ? 'Claude Code' : agentName(member.executor)
                const modelLabel = shortModelName(member.model) || member.model
                return (
                  <li key={member.id} className="swarm-v2-list-row">
                    <div className="swarm-v2-row-top">
                      <span className="swarm-v2-row-title swarm-v2-member-inline-title">
                        <span className="swarm-v2-dot" data-state={member.state} aria-hidden="true" />
                        <span>{member.name}</span>
                        {member.role === 'main' && (
                          <span className="swarm-v2-badge accent">{t('swarm.v2.role.main')}</span>
                        )}
                      </span>
                      <button
                        type="button"
                        className="tt-act"
                        aria-label={`${t('swarm.v2.member.config')}: ${member.name}`}
                        onClick={() => setConfigTarget({ open: true, member })}
                      >
                        <GearIcon size={12} />
                        <span>{t('swarm.v2.member.config')}</span>
                      </button>
                    </div>
                    <div className="swarm-v2-row-meta">
                      <span className="tt-agentmark" aria-hidden="true">
                        <AgentLogo kind={logoKind} size={12} />
                      </span>
                      <span>{modelLabel ? `${frameworkLabel} · ${modelLabel}` : frameworkLabel}</span>
                      <span>{t(`swarm.v2.state.${member.state}`)}</span>
                    </div>
                  </li>
                )
              })}
            </ul>
          </div>
        </div>
      )}

      {inspectorTab === 'crons' && (
        <div className="swarm-v2-drawer-scroll">
          <form
            className="swarm-v2-inline-form"
            onSubmit={event => {
              event.preventDefault()
              void handleAddCron()
            }}
          >
            <div className="swarm-v2-inline-row">
              <div className="swarm-v2-mode-group" role="group" aria-label={t('swarm.v2.cron.add')}>
                <button
                  type="button"
                  className="swarm-v2-mode-btn"
                  aria-pressed={cronMode === 'cron'}
                  onClick={() => setCronMode('cron')}
                >
                  {t('swarm.v2.cron.modeCron')}
                </button>
                <button
                  type="button"
                  className="swarm-v2-mode-btn"
                  aria-pressed={cronMode === 'once'}
                  onClick={() => setCronMode('once')}
                >
                  {t('swarm.v2.cron.modeOnce')}
                </button>
              </div>
              <Select
                style={{ flex: 1 }}
                aria-label={t('swarm.v2.cron.target')}
                value={defaultCronTarget}
                disabled={cronBusy || activeMembers.length === 0}
                onChange={setCronTarget}
                options={activeMembers.map(member => ({ value: member.id, label: member.name }))}
              />
            </div>

            {cronMode === 'cron' ? (
              <Input
                value={cronSchedule}
                aria-label={t('swarm.v2.cron.schedulePlaceholder')}
                placeholder={t('swarm.v2.cron.schedulePlaceholder')}
                disabled={cronBusy}
                onChange={event => setCronSchedule(event.target.value)}
              />
            ) : (
              <Input
                value={cronAfterMinutes}
                aria-label={t('swarm.v2.cron.afterMinutesPlaceholder')}
                placeholder={t('swarm.v2.cron.afterMinutesPlaceholder')}
                disabled={cronBusy}
                onChange={event => setCronAfterMinutes(event.target.value)}
              />
            )}

            <div className="swarm-v2-inline-row">
              <Input
                style={{ flex: 1 }}
                value={cronPrompt}
                aria-label={t('swarm.v2.cron.promptPlaceholder')}
                placeholder={t('swarm.v2.cron.promptPlaceholder')}
                disabled={cronBusy}
                onChange={event => setCronPrompt(event.target.value)}
              />
              <Button
                htmlType="submit"
                icon={<PlusIcon size={13} />}
                loading={cronBusy}
                disabled={!cronPrompt.trim() || !defaultCronTarget}
              >
                {t('swarm.v2.cron.add')}
              </Button>
            </div>
            {cronError && <p className="swarm-v2-composer-error" role="alert">{cronError}</p>}
          </form>

          {crons.length === 0 ? (
            <p className="swarm-v2-hint">{t('swarm.v2.cron.empty')}</p>
          ) : (
            <ul className="swarm-v2-list">
              {crons.map(cron => {
                const target = memberById.get(cron.targetMemberId)
                return (
                  <li key={cron.id} className="swarm-v2-list-row">
                    <div className="swarm-v2-row-top">
                      <span className="swarm-v2-row-title">{cron.prompt}</span>
                      <button
                        type="button"
                        className="tt-act danger ico"
                        aria-label={`${t('swarm.v2.cron.delete')}: ${cron.prompt}`}
                        onClick={() => void handleDeleteCron(cron.id)}
                      >
                        <TrashIcon size={13} />
                      </button>
                    </div>
                    <div className="swarm-v2-row-meta">
                      <span className="swarm-v2-badge">
                        {cron.schedule || t('swarm.v2.cron.oneShot')}
                      </span>
                      {target && <span>{target.name}</span>}
                      {cron.nextRunMs > 0 && (
                        <span>
                          {t('swarm.v2.cron.nextRun')} <Timestamp value={cron.nextRunMs} />
                        </span>
                      )}
                    </div>
                  </li>
                )
              })}
            </ul>
          )}
        </div>
      )}
    </>
  )

  return (
    <div className="swarm-v2" aria-label={t('swarm.v2.workspaceLabel')}>
      {!phone && (
        <aside className="swarm-v2-sidebar" aria-label={t('swarm.v2.membersNav')}>
          {renderMembersNavContent()}
        </aside>
      )}

      <main className="swarm-v2-main">
        {selectedMember ? (
          <SwarmV2MemberPane
            key={selectedMember.id}
            swarmId={swarmId}
            projectDir={summary.projectDir}
            member={selectedMember}
            messages={swarm.data.messages}
            onControlSession={swarm.controlMemberSession}
            onSendDirect={(memberId, body) => swarm.sendMessage({ body, recipientMemberId: memberId })}
            onOpenConfig={member => setConfigTarget({ open: true, member })}
            onOpenSession={handleOpenSession}
            onBack={phone ? () => setSelected('group') : undefined}
            headerExtra={phone ? phoneHeaderActions : <>{reconnectingBadge}{desktopInspectorToggle}</>}
          />
        ) : (
          <SwarmV2GroupChat
            swarmId={swarmId}
            projectDir={summary.projectDir}
            members={activeMembers}
            memberById={memberById}
            messages={swarm.data.messages}
            artifacts={artifacts}
            hasMoreMessages={swarm.hasMoreMessages}
            draft={groupDraft}
            onDraftChange={setGroupDraft}
            attachments={groupAttachments}
            onAttachmentsChange={setGroupAttachments}
            replyTarget={groupReplyTarget}
            onReplyTargetChange={setGroupReplyTarget}
            draftFocusNonce={draftFocusNonce}
            memberFilterId={memberFilterId}
            onClearMemberFilter={() => setMemberFilterId(null)}
            onOpenMemberPane={memberId => selectChannel(memberId)}
            onSelectArtifact={handleSelectArtifact}
            onOpenFile={handleOpenFile}
            onSendMessage={swarm.sendMessage}
            onLoadEarlier={() => swarm.loadEarlierMessages()}
            jumpToMessage={jumpToMessage}
            onBack={phone ? onBack : undefined}
            headerActions={phone ? phoneHeaderActions : <>{reconnectingBadge}{desktopInspectorToggle}</>}
          />
        )}
      </main>

      {showDesktopInspector && (
        <aside className="swarm-v2-drawer" aria-label={t('swarm.v2.drawer.title')}>
          <div className="swarm-v2-drawer-head">
            <div className="swarm-v2-drawer-tabs" role="tablist" aria-label={t('swarm.v2.drawer.title')}>
              <button
                type="button"
                role="tab"
                className="swarm-v2-drawer-tab"
                aria-selected={stageMode !== 'full' && inspectorTab === 'artifacts'}
                onClick={() => {
                  setInspectorTab('artifacts')
                  if (stageMode === 'full') setStageMode('bottom')
                }}
              >
                <FileTextIcon size={13} />
                <span>{t('swarm.v2.drawer.artifacts')}</span>
                {artifacts.length > 0 && <span>{artifacts.length}</span>}
              </button>
              <button
                type="button"
                role="tab"
                className="swarm-v2-drawer-tab"
                aria-selected={stageMode !== 'full' && inspectorTab === 'tasks'}
                onClick={() => {
                  setInspectorTab('tasks')
                  if (stageMode === 'full') setStageMode('bottom')
                }}
              >
                <ChecklistIcon size={13} />
                <span>{t('swarm.v2.drawer.tasks')}</span>
                {tasks.length > 0 && <span>{tasks.length}</span>}
              </button>
              <button
                type="button"
                role="tab"
                className="swarm-v2-drawer-tab"
                aria-selected={stageMode !== 'full' && inspectorTab === 'crons'}
                onClick={() => {
                  setInspectorTab('crons')
                  if (stageMode === 'full') setStageMode('bottom')
                }}
              >
                <ClockIcon size={13} />
                <span>{t('swarm.v2.drawer.crons')}</span>
                {crons.length > 0 && <span>{crons.length}</span>}
              </button>
            </div>
            <div className="swarm-v2-drawer-head-actions">
              <button
                type="button"
                className={`tt-act ico${stageMode !== 'collapsed' ? ' on' : ''}`}
                aria-label={t(stageMode === 'collapsed' ? 'swarm.v2.stage.show' : 'swarm.v2.stage.collapse')}
                aria-pressed={stageMode !== 'collapsed'}
                onClick={handleToggleStageFromHeader}
              >
                <SwarmIcon size={13} />
              </button>
              <button
                type="button"
                className="tt-act ico"
                aria-label={t('swarm.v2.closeDrawer')}
                onClick={() => setInspectorOpen(false)}
              >
                <CloseIcon size={14} />
              </button>
            </div>
          </div>

          <div className="swarm-v2-inspector-body">
            {stageMode !== 'full' && (
              <div className="swarm-v2-drawer-body">
                {renderInspectorTabsBody(false)}
              </div>
            )}

            {stageMode !== 'collapsed' && (
              <div className={`swarm-v2-inspector-stage${stageMode === 'full' ? ' is-full' : ''}`}>
                <SwarmV2Stage
                  snapshot={swarm.data}
                  selectedMemberId={memberFilterId}
                  onSelectMember={handleStageSelectMember}
                  onJumpToFlow={handleJumpToFlow}
                  mode={stageMode}
                  onToggleExpand={() => setStageMode(prev => (prev === 'full' ? 'bottom' : 'full'))}
                  onCollapse={() => setStageMode('collapsed')}
                />
              </div>
            )}
          </div>
        </aside>
      )}

      {phone && phoneOverlay === 'members' && (
        <MobileSubPage
          title={t('swarm.v2.membersNav')}
          search={false}
          onBack={() => setPhoneOverlay(null)}
        >
          <div className="swarm-v2-mobile-sub">
            {renderMembersNavContent()}
          </div>
        </MobileSubPage>
      )}

      {phone && phoneOverlay === 'stage' && (
        <MobileSubPage
          title={t('swarm.v2.stage.title')}
          search={false}
          onBack={() => setPhoneOverlay(null)}
        >
          <div className="swarm-v2-mobile-sub">
            <SwarmV2Stage
              snapshot={swarm.data}
              selectedMemberId={memberFilterId}
              onSelectMember={handleStageSelectMember}
              onJumpToFlow={handleJumpToFlow}
              mode="mobile"
            />
          </div>
        </MobileSubPage>
      )}

      {phone && phoneOverlay === 'drawer' && (
        <MobileSubPage
          title={t('swarm.v2.drawer.title')}
          search={false}
          onBack={() => setPhoneOverlay(null)}
        >
          <div className="swarm-v2-mobile-sub">
            <div className="swarm-v2-drawer-head">
              <div className="swarm-v2-drawer-tabs" role="tablist" aria-label={t('swarm.v2.drawer.title')}>
                <button
                  type="button"
                  role="tab"
                  className="swarm-v2-drawer-tab"
                  aria-selected={inspectorTab === 'artifacts'}
                  onClick={() => setInspectorTab('artifacts')}
                >
                  <FileTextIcon size={13} />
                  <span>{t('swarm.v2.drawer.artifacts')}</span>
                  {artifacts.length > 0 && <span>{artifacts.length}</span>}
                </button>
                <button
                  type="button"
                  role="tab"
                  className="swarm-v2-drawer-tab"
                  aria-selected={inspectorTab === 'tasks'}
                  onClick={() => setInspectorTab('tasks')}
                >
                  <ChecklistIcon size={13} />
                  <span>{t('swarm.v2.drawer.tasks')}</span>
                  {tasks.length > 0 && <span>{tasks.length}</span>}
                </button>
                <button
                  type="button"
                  role="tab"
                  className="swarm-v2-drawer-tab"
                  aria-selected={inspectorTab === 'crons'}
                  onClick={() => setInspectorTab('crons')}
                >
                  <ClockIcon size={13} />
                  <span>{t('swarm.v2.drawer.crons')}</span>
                  {crons.length > 0 && <span>{crons.length}</span>}
                </button>
              </div>
            </div>
            <div className="swarm-v2-drawer-body">
              {renderInspectorTabsBody(true)}
            </div>
          </div>
        </MobileSubPage>
      )}

      {phone && phoneOverlay === 'artifact' && activeMobileArtifact && (
        <MobileSubPage
          title={artifactBaseName(activeMobileArtifact.path)}
          search={false}
          onBack={() => setPhoneOverlay(null)}
        >
          <div className="swarm-v2-mobile-sub">
            <SwarmV2ArtifactPreview
              artifacts={artifacts}
              selectedArtifactId={activeMobileArtifact.id}
              onSelectArtifact={artifact => setSelectedArtifactId(artifact.id)}
              projectDir={summary.projectDir}
              onApproveArtifact={handleApproveArtifact}
              onRequestChanges={handleRequestArtifactChanges}
              onOpenFile={handleOpenFile}
            />
          </div>
        </MobileSubPage>
      )}

      <SwarmV2ConfigModal
        open={configTarget.open}
        member={configTarget.member}
        onClose={() => setConfigTarget({ open: false, member: null })}
        onAdd={swarm.addMember}
        onUpdate={swarm.updateMember}
        onRemove={async memberId => {
          await swarm.removeMember(memberId)
          if (selected === memberId) setSelected('group')
        }}
      />
    </div>
  )
}
