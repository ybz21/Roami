import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Dropdown, Modal, Spin, message } from 'antd'
import {
  AgentLogo,
  CloseIcon,
  GearIcon,
  HashIcon,
  MoreIcon,
  NotebookIcon,
  PanelRightIcon,
  PauseIcon,
  PencilIcon,
  PlayIcon,
  PlusIcon,
  TrashIcon,
  UserIcon,
  WarnIcon,
} from '../../icons'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { usePersistedViewState } from '../../view-state'
import BackButton from '../BackButton'
import type { ComposerAttachmentItem } from '../chat/ConversationComposer'
import { lazyRetry } from '../lazy-retry'
import MobileSubPage from '../MobileSubPage'
import Timestamp from '../Timestamp'
import {
  dedupeArtifactsByPath,
  deriveAllArtifactAcceptance,
  deriveWaitingReplies,
  formatLatestGroupPreview,
  type SwarmV2WaitingReplyItem,
} from './swarm-v2-acceptance'
import {
  deleteSwarmV2,
  getSwarmV2MemoryStatus,
  type SwarmV2Artifact,
  type SwarmV2Member,
  type SwarmV2MemoryStatusItem,
} from './swarm-api'
import { SWARM_PROFILE_CHANGED } from './swarm-directory'
import { compactFlaggedMemoryScopes } from './compact-flagged-memory-scopes'
import {
  artifactBaseName,
  toProjectRelativePath,
  type SwarmV2ReplyTarget,
} from './swarm-v2-message-format'
import {
  formatMemberRuntimeLabel,
  formatPendingSwitchTarget,
  useSwarmV2GatewayCatalog,
} from './swarm-v2-models'
import { useSwarmV2 } from './useSwarmV2'
import SwarmV2ArtifactPreview from './SwarmV2ArtifactPreview'
import SwarmV2ConfigModal from './SwarmV2ConfigModal'
import SwarmV2GroupChat, { type SwarmV2ChatFilter } from './SwarmV2GroupChat'
import SwarmV2InboxTab from './SwarmV2InboxTab'
import SwarmV2MemoryDrawer from './SwarmV2MemoryDrawer'
import SwarmV2MemberPane from './SwarmV2MemberPane'
import SwarmV2ScheduleTab from './SwarmV2ScheduleTab'
import SwarmV2Stage from './SwarmV2Stage'
import SwarmV2TasksTab from './SwarmV2TasksTab'
import './swarm-v2.css'

const SwarmBuilderWorkspace = lazyRetry(() => import('./SwarmBuilderWorkspace'))

export type SwarmV2WorkspaceProps = {
  swarmId: string
  embedded?: boolean
  onOpenFile?: (path: string, projectDir: string) => void
  onOpenSession?: (sessionId: string) => void
  openTerm?: (sessionId: string) => void
  onBack?: () => void
}

export type SwarmV2RightTab = 'inbox' | 'stage' | 'artifact' | 'tasks' | 'schedule'
type MobileSubTab = 'chat' | SwarmV2RightTab

export default function SwarmV2Workspace({
  swarmId,
  embedded = false,
  onOpenFile,
  onBack,
}: SwarmV2WorkspaceProps) {
  const { t } = useI18n()
  const { phone } = useLayout()
  const swarm = useSwarmV2(swarmId)
  const gateway = useSwarmV2GatewayCatalog(true)

  const [selected, setSelected] = useState<'group' | string>('group')
  const [groupFilter, setGroupFilter] = useState<SwarmV2ChatFilter>('all')
  // Default expanded on every desktop size (expanded + large); bump key to drop stale '0' from size==='large'
  const [rightOpen, setRightOpen] = usePersistedViewState(
    'swarm.v2.right.open',
    'roami.swarm.v2.right.open',
    true,
    {
      policy: 'view',
      parse: raw => raw === '1' || raw === 'true',
      serialize: value => (value ? '1' : '0'),
    },
  )
  // Prototype default right tab: 待处理 (inbox)
  const [rightTab, setRightTab] = useState<SwarmV2RightTab>('inbox')
  const [mobileTab, setMobileTab] = useState<MobileSubTab>('chat')
  const [mobileMembersOpen, setMobileMembersOpen] = useState(false)
  const [selectedArtifactId, setSelectedArtifactId] = useState<string | null>(null)
  const [memberFilterId, setMemberFilterId] = useState<string | null>(null)
  const [selectedStageMemberId, setSelectedStageMemberId] = useState<string | null>(null)
  const [jumpToMessage, setJumpToMessage] = useState<{ id: number; nonce: number } | null>(null)
  const [configTarget, setConfigTarget] = useState<{ open: boolean; member: SwarmV2Member | null }>({
    open: false,
    member: null,
  })

  // Lifted group composer state so switching channels preserves draft, attachments, and reply target
  const [groupDraft, setGroupDraft] = useState('')
  const [groupAttachments, setGroupAttachments] = useState<ComposerAttachmentItem[]>([])
  const [groupReplyTarget, setGroupReplyTarget] = useState<SwarmV2ReplyTarget | null>(null)
  const [draftFocusNonce, setDraftFocusNonce] = useState(0)
  const [pauseBusy, setPauseBusy] = useState(false)
  const [workspaceError, setWorkspaceError] = useState('')
  const [adjusting, setAdjusting] = useState(false)
  const [memoryOpen, setMemoryOpen] = useState(false)
  const [memoryStatusItems, setMemoryStatusItems] = useState<SwarmV2MemoryStatusItem[]>([])
  const [memoryCompacting, setMemoryCompacting] = useState(false)
  const activeSwarmIdRef = useRef(swarmId)
  activeSwarmIdRef.current = swarmId
  const memoryReqSeqRef = useRef(0)

  useEffect(() => {
    memoryReqSeqRef.current += 1
    setGroupDraft('')
    setGroupAttachments([])
    setGroupReplyTarget(null)
    setSelectedArtifactId(null)
    setGroupFilter('all')
    setRightTab('inbox')
    setMobileTab('chat')
    setMobileMembersOpen(false)
    setAdjusting(false)
    setMemoryOpen(false)
    setMemoryStatusItems([])
  }, [swarmId])

  const loadMemoryStatus = useCallback(async () => {
    if (!swarmId) return
    const reqSwarmId = swarmId
    const reqSeq = ++memoryReqSeqRef.current
    try {
      const status = await getSwarmV2MemoryStatus(reqSwarmId)
      if (activeSwarmIdRef.current !== reqSwarmId || memoryReqSeqRef.current !== reqSeq) return
      setMemoryStatusItems(status.items)
    } catch {
      if (activeSwarmIdRef.current !== reqSwarmId || memoryReqSeqRef.current !== reqSeq) return
      // Silently degrade when older backend does not expose /memory/status (e.g. 404).
      setMemoryStatusItems([])
    }
  }, [swarmId])

  useEffect(() => {
    void loadMemoryStatus()
  }, [loadMemoryStatus])

  const flaggedMemoryItems = useMemo(
    () => memoryStatusItems.filter(item => item.overLimit || item.drifted),
    [memoryStatusItems],
  )
  const hasOverLimitMemory = useMemo(
    () => flaggedMemoryItems.some(item => item.overLimit),
    [flaggedMemoryItems],
  )
  const hasDriftedOnlyMemory = useMemo(
    () => flaggedMemoryItems.some(item => !item.overLimit && item.drifted),
    [flaggedMemoryItems],
  )
  const memoryAlertSummaryKey = hasOverLimitMemory && hasDriftedOnlyMemory
    ? 'swarm.v2.memory.driftSummary'
    : hasOverLimitMemory
      ? 'swarm.v2.memory.overLimitSummary'
      : 'swarm.v2.memory.driftedOnlySummary'

  const handleCompactFlaggedMemory = useCallback(async () => {
    if (memoryCompacting || flaggedMemoryItems.length === 0) return
    setMemoryCompacting(true)
    try {
      await compactFlaggedMemoryScopes(swarmId, flaggedMemoryItems)
      message.success(t(hasOverLimitMemory ? 'swarm.v2.memory.compactDone' : 'swarm.v2.memory.syncDone'))
      await loadMemoryStatus()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      message.error(t('swarm.v2.memory.compactFailed', { reason }))
    } finally {
      setMemoryCompacting(false)
    }
  }, [memoryCompacting, flaggedMemoryItems, hasOverLimitMemory, swarmId, loadMemoryStatus, t])

  // Preload audit stream when entering Stage tab so DM/tick handoffs appear on stage;
  // intentionally keyed on stageVisible/swarmId so transient failures do not trigger a retry loop.
  const stageVisible = (phone && mobileTab === 'stage') || (!phone && rightOpen && rightTab === 'stage')
  useEffect(() => {
    if (stageVisible && !swarm.auditLoaded) {
      void swarm.loadAuditMessages()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stageVisible, swarmId])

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

  const workingCount = useMemo(
    () => activeMembers.filter(m => m.state === 'working').length,
    [activeMembers],
  )

  const selectedMember = useMemo(
    () => (selected === 'group' ? null : activeMembers.find(m => m.id === selected) || null),
    [selected, activeMembers],
  )

  const acceptanceById = useMemo(
    () => deriveAllArtifactAcceptance(
      swarm.data?.artifacts || [],
      swarm.data?.messages || [],
      memberById,
      t('swarm.v2.you'),
    ),
    [swarm.data?.artifacts, swarm.data?.messages, memberById, t],
  )

  const waitingReplies = useMemo(
    () => deriveWaitingReplies(
      swarm.data?.tasks || [],
      swarm.data?.messages || [],
      memberById,
      t('swarm.v2.system'),
    ),
    [swarm.data?.tasks, swarm.data?.messages, memberById, t],
  )

  const waitingReplyMemberIds = useMemo(
    () => new Set(waitingReplies.map(item => item.memberId).filter(Boolean)),
    [waitingReplies],
  )

  const dedupedArtifacts = useMemo(
    () => dedupeArtifactsByPath(
      (swarm.data?.artifacts || []).filter(item => !item.archived && item.kind !== 'evidence'),
      swarm.data?.swarm.projectDir || '',
    ),
    [swarm.data?.artifacts, swarm.data?.swarm.projectDir],
  )

  const inboxCount = waitingReplies.length

  const doingTaskCount = useMemo(
    () => (swarm.data?.tasks || []).filter(task => task.status === 'doing').length,
    [swarm.data?.tasks],
  )

  const latestGroupPreview = useMemo(
    () => formatLatestGroupPreview(
      swarm.data?.messages || [],
      memberById,
      t('swarm.v2.you'),
      t('swarm.v2.system'),
    ),
    [swarm.data?.messages, memberById, t],
  )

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
    if (next === 'group') {
      setGroupFilter('all')
    } else {
      setSelectedStageMemberId(next)
    }
    if (phone) {
      setMobileMembersOpen(false)
      setMobileTab('chat')
    }
  }, [phone])

  const handleOpenArtifact = useCallback((artifact: SwarmV2Artifact) => {
    setSelectedArtifactId(artifact.id)
    setRightTab('artifact')
    if (phone) {
      setMobileTab('artifact')
      return
    }
    setRightOpen(true)
  }, [phone, setRightOpen])

  const handleOpenDMAudit = useCallback(() => {
    setSelected('group')
    setGroupFilter('dm')
    if (phone) setMobileTab('chat')
    void swarm.loadAuditMessages()
  }, [phone, swarm])

  const handleStageSelectMember = useCallback((memberId: string) => {
    setSelectedStageMemberId(memberId)
    setSelected(memberId)
    if (phone) setMobileTab('chat')
  }, [phone])

  const handleJumpToFlow = useCallback((flow: { messageId?: number; artifactId?: string; openDMAudit?: boolean }) => {
    if (flow.openDMAudit) {
      handleOpenDMAudit()
      if (flow.messageId) {
        setJumpToMessage(prev => ({ id: flow.messageId!, nonce: (prev?.nonce || 0) + 1 }))
      }
      return
    }
    if (flow.artifactId) {
      const targetArtifact = swarm.data?.artifacts.find(item => item.id === flow.artifactId)
      if (targetArtifact) {
        handleOpenArtifact(targetArtifact)
        return
      }
    }
    if (flow.messageId) {
      setSelected('group')
      setGroupFilter('all')
      if (phone) setMobileTab('chat')
      setJumpToMessage(prev => ({ id: flow.messageId!, nonce: (prev?.nonce || 0) + 1 }))
    }
  }, [handleOpenDMAudit, swarm.data?.artifacts, handleOpenArtifact, phone])

  const handleRequestArtifactChanges = useCallback((artifact: SwarmV2Artifact) => {
    const draftText = t('swarm.v2.artifact.feedbackDraft', { path: artifactBaseName(artifact.path) })
    const author = artifact.memberId ? memberById.get(artifact.memberId) : null
    const mentionName = author && !author.retired ? author.name : artifact.memberName
    const prefix = mentionName ? `@${mentionName} ` : ''
    setGroupDraft(`${prefix}${draftText}`)
    setSelected('group')
    setGroupFilter('all')
    setDraftFocusNonce(n => n + 1)
    if (phone) setMobileTab('chat')
  }, [memberById, t, phone])

  const handleReplyWaitingItem = useCallback((item: SwarmV2WaitingReplyItem) => {
    if (item.kind === 'message' && item.messageId) {
      setSelected('group')
      setGroupFilter('all')
      if (item.memberName) {
        setGroupDraft(prev => (prev.startsWith(`@${item.memberName} `) ? prev : `@${item.memberName} ${prev}`))
      }
      setJumpToMessage(prev => ({ id: item.messageId!, nonce: (prev?.nonce || 0) + 1 }))
      setDraftFocusNonce(n => n + 1)
      if (phone) setMobileTab('chat')
      return
    }
    if (item.memberId && memberById.has(item.memberId)) {
      setSelected(item.memberId)
      if (phone) setMobileTab('chat')
      return
    }
    setSelected('group')
    setGroupFilter('all')
    setDraftFocusNonce(n => n + 1)
    if (phone) setMobileTab('chat')
  }, [memberById, phone])

  const handleTogglePause = useCallback(async () => {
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
  }, [pauseBusy, swarm, t])

  const handleDeleteTeam = useCallback(() => {
    if (!swarm.data) return
    const name = swarm.data.swarm.name
    Modal.confirm({
      title: t('swarm.deleteTeamConfirm', { name }),
      content: t('swarm.deleteTeamDesc'),
      okText: t('swarm.deleteTeam'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: async () => {
        try {
          await deleteSwarmV2(swarmId)
          message.success(t('swarm.teamDeleted'))
          window.dispatchEvent(new Event(SWARM_PROFILE_CHANGED))
          if (onBack) onBack()
          else location.hash = '#/projects'
        } catch (cause) {
          const reason = cause instanceof Error ? cause.message : String(cause)
          setWorkspaceError(t('swarm.v2.actionFailed', { reason }))
        }
      },
    })
  }, [onBack, swarm.data, swarmId, t])

  if (adjusting && !embedded) {
    return (
      <Suspense fallback={<div className="swarm-v2"><div className="swarm-v2-empty"><Spin /></div></div>}>
        <SwarmBuilderWorkspace
          swarmId={swarmId}
          onBack={() => setAdjusting(false)}
          onEnterTeam={() => setAdjusting(false)}
        />
      </Suspense>
    )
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
  const showDesktopRight = !phone && rightOpen
  const activeRightTab: SwarmV2RightTab = phone && mobileTab !== 'chat' ? mobileTab : rightTab

  const reconnectingBadge = swarm.reconnecting && !swarm.connected ? (
    <span className="swarm-v2-st-pill warn" role="status">{t('swarm.v2.reconnecting')}</span>
  ) : null

  const memoryEntryBtn = summary.projectDir ? (
    <button
      type="button"
      className="tt-act ghost"
      aria-label={t('swarm.v2.memory.entry')}
      onClick={() => setMemoryOpen(true)}
    >
      <NotebookIcon size={13} />
      <span>{t('swarm.v2.memory.entry')}</span>
      {flaggedMemoryItems.length > 0 && <span className="swarm-v2-memory-dot" aria-hidden="true" />}
    </button>
  ) : null

  const mobileMemoryBtn = summary.projectDir ? (
    <button
      type="button"
      className="tt-act ico ghost"
      aria-label={t('swarm.v2.memory.entry')}
      onClick={() => setMemoryOpen(true)}
    >
      <NotebookIcon size={16} />
      {flaggedMemoryItems.length > 0 && <span className="swarm-v2-memory-dot" aria-hidden="true" />}
    </button>
  ) : null

  const chatAdjustBtn = !embedded && !phone ? (
    <button
      type="button"
      className="tt-act"
      onClick={() => setAdjusting(true)}
    >
      <PencilIcon size={13} />
      <span>{t('swarm.v2.chatAdjust')}</span>
    </button>
  ) : null

  const reopenRightBtn = !phone && !rightOpen ? (
    <button
      type="button"
      className="tt-act ghost"
      aria-label={t('swarm.v2.openRightPanel')}
      onClick={() => setRightOpen(true)}
    >
      <PanelRightIcon size={14} />
      <span>{t('swarm.v2.expandPanel')}</span>
    </button>
  ) : null

  const openTasksForConfigMember = configTarget.member
    ? tasks.filter(task => task.assigneeMemberId === configTarget.member!.id && task.status !== 'done').length
    : 0

  const renderSidebarContent = (inMobileDrawer: boolean) => (
    <>
      <div className="swarm-v2-sidebar-head">
        <div className="swarm-v2-team-meta">
          {!inMobileDrawer && !phone && onBack && <BackButton label={t('common.back')} onClick={onBack} />}
          <h2 className="swarm-v2-team-name">{summary.name}</h2>
        </div>
        <div className="swarm-v2-sidebar-actions">
          <button
            type="button"
            className={`tt-act ico ghost${summary.paused ? ' on' : ''}`}
            aria-label={summary.paused ? t('swarm.v2.resumeTeam') : t('swarm.v2.pauseTeam')}
            aria-pressed={summary.paused}
            disabled={pauseBusy}
            onClick={() => void handleTogglePause()}
          >
            {summary.paused ? <PlayIcon size={12} /> : <PauseIcon size={12} />}
          </button>
          <button
            type="button"
            className="tt-act ico ghost"
            aria-label={t('swarm.v2.addMember')}
            onClick={() => {
              if (inMobileDrawer) setMobileMembersOpen(false)
              setConfigTarget({ open: true, member: null })
            }}
          >
            <PlusIcon size={14} />
          </button>
          <Dropdown
            trigger={['click']}
            placement="bottomRight"
            menu={{
              items: [
                {
                  key: 'delete',
                  icon: <TrashIcon size={14} />,
                  label: t('swarm.deleteTeam'),
                  danger: true,
                  onClick: () => {
                    if (inMobileDrawer) setMobileMembersOpen(false)
                    handleDeleteTeam()
                  },
                },
              ],
            }}
          >
            <button
              type="button"
              className="tt-act ico ghost"
              aria-label={t('common.more')}
            >
              <MoreIcon size={14} />
            </button>
          </Dropdown>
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
          className={`swarm-v2-side-row${selectedMember === null ? ' is-on' : ''}`}
          aria-current={selectedMember === null ? 'true' : undefined}
          onClick={() => selectChannel('group')}
        >
          <span className="swarm-v2-av group" aria-hidden="true">
            <HashIcon size={16} />
          </span>
          <span className="swarm-v2-side-body">
            <span className="swarm-v2-side-top">
              <span className="swarm-v2-side-name">{t('swarm.v2.groupChat')}</span>
              {latestGroupPreview && latestGroupPreview.createdMs > 0 && (
                <span className="swarm-v2-side-right swarm-v2-msg-time">
                  <Timestamp value={latestGroupPreview.createdMs} />
                </span>
              )}
            </span>
            <span className="swarm-v2-side-sub">
              {latestGroupPreview
                ? latestGroupPreview.text
                : t('swarm.v2.groupChatWorkingMeta', { count: activeMembers.length, working: workingCount })}
            </span>
          </span>
        </button>

        <div className="swarm-v2-side-section-label">
          {t('swarm.v2.directSectionLabel', { count: activeMembers.length })}
        </div>

        {activeMembers.map(member => {
          const isSelected = selectedMember?.id === member.id
          const logoKind = isAgentKind(member.executor) ? member.executor : 'native'
          const stepKey = member.switchStep && member.switchStep >= 1 && member.switchStep <= 4
            ? `swarm.v2.switchStep.${member.switchStep}`
            : ''
          const hasPendingSwitch = Boolean(member.pendingExecutor || member.pendingModel)
          const pendingTarget = hasPendingSwitch
            ? formatPendingSwitchTarget(member.pendingExecutor, member.pendingModel, member.executor, gateway.titleLookup)
            : ''
          const statusText = member.state === 'switching' && stepKey
            ? t('swarm.v2.state.switchingStep', { step: member.switchStep!, label: t(stepKey) })
            : t(`swarm.v2.state.${member.state}`)
          const runtimeLabel = hasPendingSwitch
            ? t('swarm.v2.state.pendingSwitch', { target: pendingTarget })
            : formatMemberRuntimeLabel(member.executor, member.model, gateway.titleLookup)

          return (
            <button
              key={member.id}
              type="button"
              className={`swarm-v2-side-row${isSelected ? ' is-on' : ''}${member.state === 'offline' ? ' is-offline' : ''}`}
              aria-current={isSelected ? 'true' : undefined}
              onClick={() => selectChannel(member.id)}
            >
              <span className="swarm-v2-av" data-state={member.state} aria-hidden="true">
                <AgentLogo kind={logoKind} size={17} />
              </span>
              <span className="swarm-v2-side-body">
                <span className="swarm-v2-side-top">
                  <span className="swarm-v2-side-name">{member.name}</span>
                  {member.role === 'main' && (
                    <span className="swarm-v2-role-tag">{t('swarm.v2.role.main')}</span>
                  )}
                  <span className="swarm-v2-side-right">
                    <span className={`swarm-v2-st-pill ${member.state}`}>
                      {statusText}
                    </span>
                  </span>
                </span>
                <span className="swarm-v2-side-sub-wrap">
                  <span className="swarm-v2-side-sub">{runtimeLabel}</span>
                  {waitingReplyMemberIds.has(member.id) && (
                    <span className="swarm-v2-st-pill warn">
                      {t('swarm.v2.sidebar.waitingReply')}
                    </span>
                  )}
                  {member.lastError && (
                    <span className="swarm-v2-warn-ico" aria-label={t('swarm.v2.member.lastError')}>
                      <WarnIcon size={13} />
                    </span>
                  )}
                </span>
              </span>
            </button>
          )
        })}
      </nav>
    </>
  )

  const renderRightTabContent = (tab: SwarmV2RightTab) => {
    if (tab === 'inbox') {
      return (
        <SwarmV2InboxTab
          waitingReplies={waitingReplies}
          memberById={memberById}
          onReplyWaitingItem={handleReplyWaitingItem}
        />
      )
    }
    if (tab === 'stage') {
      return (
        <SwarmV2Stage
          snapshot={swarm.data!}
          auditMessages={swarm.auditMessages}
          selectedMemberId={selectedStageMemberId || selectedMember?.id || null}
          onSelectMember={handleStageSelectMember}
          onJumpToFlow={handleJumpToFlow}
        />
      )
    }
    if (tab === 'artifact') {
      return (
        <SwarmV2ArtifactPreview
          swarmId={swarmId}
          artifacts={artifacts}
          selectedArtifactId={selectedArtifactId}
          onSelectArtifact={artifact => setSelectedArtifactId(artifact?.id || null)}
          acceptanceById={acceptanceById}
          memberById={memberById}
          projectDir={summary.projectDir}
          onRequestChanges={handleRequestArtifactChanges}
          onOpenFile={handleOpenFile}
          onArtifactsChanged={() => swarm.refresh()}
        />
      )
    }
    if (tab === 'tasks') {
      return (
        <SwarmV2TasksTab
          tasks={tasks}
          members={activeMembers}
          memberById={memberById}
          artifacts={artifacts}
          onCreateTask={swarm.createTask}
          onUpdateTask={swarm.updateTask}
          onOpenArtifact={handleOpenArtifact}
          onOpenMemberChat={memberId => selectChannel(memberId)}
        />
      )
    }
    return (
      <SwarmV2ScheduleTab
        teamPaused={summary.paused}
        crons={crons}
        members={activeMembers}
        memberById={memberById}
        onCreateCron={swarm.createCron}
        onUpdateCron={swarm.updateCron}
        onDeleteCron={swarm.deleteCron}
      />
    )
  }

  const rightTabs: { id: SwarmV2RightTab; label: string; count?: number }[] = [
    { id: 'inbox', label: t('swarm.v2.tab.inbox'), count: inboxCount },
    { id: 'stage', label: t('swarm.v2.tab.stage') },
    { id: 'artifact', label: t('swarm.v2.tab.artifact'), count: dedupedArtifacts.length },
    { id: 'tasks', label: t('swarm.v2.tab.tasks'), count: doingTaskCount },
    { id: 'schedule', label: t('swarm.v2.tab.schedule') },
  ]

  const mobileTabs: { id: MobileSubTab; label: string; count?: number }[] = [
    { id: 'chat', label: t('swarm.v2.tab.chat') },
    { id: 'inbox', label: t('swarm.v2.tab.inbox'), count: inboxCount },
    { id: 'stage', label: t('swarm.v2.tab.stage') },
    { id: 'artifact', label: t('swarm.v2.tab.artifact') },
    { id: 'tasks', label: t('swarm.v2.tab.tasks') },
    { id: 'schedule', label: t('swarm.v2.tab.schedule') },
  ]

  return (
    <div className="swarm-v2" aria-label={t('swarm.v2.workspaceLabel')}>
      {phone && (
        <>
          {selectedMember && (
            <header className="swarm-v2-mobile-head">
              <div className="swarm-v2-mobile-head-left">
                <BackButton
                  label={t('swarm.v2.groupChat')}
                  onClick={() => {
                    setSelected('group')
                    setMobileTab('chat')
                  }}
                />
                <div className="swarm-v2-mobile-titles">
                  <span className="swarm-v2-mobile-title">{selectedMember.name}</span>
                  <span className="swarm-v2-mobile-sub">
                    {`${t(`swarm.v2.state.${selectedMember.state}`)} · ${formatMemberRuntimeLabel(selectedMember.executor, selectedMember.model, gateway.titleLookup)}`}
                  </span>
                </div>
              </div>
              <div className="swarm-v2-mobile-head-right">
                {reconnectingBadge}
                {mobileMemoryBtn}
                <button
                  type="button"
                  className="tt-act ico ghost"
                  aria-label={t('swarm.v2.membersNav')}
                  onClick={() => setMobileMembersOpen(true)}
                >
                  <UserIcon size={18} />
                </button>
                <button
                  type="button"
                  className="tt-act ico ghost"
                  aria-label={t('swarm.v2.member.settings')}
                  onClick={() => setConfigTarget({ open: true, member: selectedMember })}
                >
                  <GearIcon size={18} />
                </button>
              </div>
            </header>
          )}

          <div className="swarm-v2-mobile-bar">
            {!selectedMember && (
              <button
                type="button"
                className="swarm-v2-mobile-members-btn"
                aria-label={t('swarm.v2.membersNav')}
                onClick={() => setMobileMembersOpen(true)}
              >
                <UserIcon size={16} />
              </button>
            )}
            <nav className="swarm-v2-mobile-subtabs" role="tablist" aria-label={t('swarm.v2.drawer.title')}>
              {mobileTabs.map(tab => (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  className="swarm-v2-mobile-subtab"
                  aria-selected={mobileTab === tab.id}
                  onClick={() => {
                    if (tab.id === 'artifact' && mobileTab === 'artifact') {
                      setSelectedArtifactId(null)
                    }
                    setMobileTab(tab.id)
                    if (tab.id !== 'chat') setRightTab(tab.id)
                  }}
                >
                  <span>{tab.label}</span>
                  {Boolean(tab.count && tab.count > 0) && (
                    <span className="swarm-v2-tab-cnt">{tab.count}</span>
                  )}
                </button>
              ))}
            </nav>
            {!selectedMember && (reconnectingBadge || mobileMemoryBtn) && (
              <div className="swarm-v2-mobile-bar-status">
                {reconnectingBadge}
                {mobileMemoryBtn}
              </div>
            )}
          </div>
        </>
      )}

      {flaggedMemoryItems.length > 0 && (
        <div className="swarm-v2-memory-alert" role="status">
          <WarnIcon size={14} />
          <span className="swarm-v2-memory-alert-text">
            {t(memoryAlertSummaryKey, { count: flaggedMemoryItems.length })}
          </span>
          <button
            type="button"
            className="tt-act"
            onClick={() => setMemoryOpen(true)}
          >
            {t('swarm.v2.memory.preview')}
          </button>
          <button
            type="button"
            className="tt-act"
            disabled={memoryCompacting}
            onClick={() => void handleCompactFlaggedMemory()}
          >
            {t(hasOverLimitMemory ? 'swarm.v2.memory.compact' : 'swarm.v2.memory.sync')}
          </button>
        </div>
      )}

      <div className="swarm-v2-body">
        {!phone && (
          <aside className="swarm-v2-sidebar" aria-label={t('swarm.v2.membersNav')}>
            {renderSidebarContent(false)}
          </aside>
        )}

        {(!phone || mobileTab === 'chat') && (
          <main className="swarm-v2-main">
            {selectedMember ? (
              <SwarmV2MemberPane
                key={selectedMember.id}
                swarmId={swarmId}
                teamPaused={summary.paused}
                pauseBusy={pauseBusy}
                onResumeTeam={handleTogglePause}
                member={selectedMember}
                modelTitleLookup={gateway.titleLookup}
                onControlSession={swarm.controlMemberSession}
                onSendDirect={(memberId, body) => swarm.sendMessage({ body, recipientMemberId: memberId })}
                onOpenConfig={member => setConfigTarget({ open: true, member })}
                headerExtra={<>{reconnectingBadge}{memoryEntryBtn}{chatAdjustBtn}{reopenRightBtn}</>}
              />
            ) : (
              <SwarmV2GroupChat
                swarmId={swarmId}
                projectDir={summary.projectDir}
                teamPaused={summary.paused}
                pauseBusy={pauseBusy}
                onResumeTeam={handleTogglePause}
                members={activeMembers}
                memberById={memberById}
                messages={swarm.data.messages}
                auditMessages={swarm.auditMessages}
                auditLoading={swarm.auditLoading}
                onLoadAuditMessages={swarm.loadAuditMessages}
                artifacts={artifacts}
                acceptanceById={acceptanceById}
                modelTitleLookup={gateway.titleLookup}
                filter={groupFilter}
                onFilterChange={setGroupFilter}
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
                onSelectArtifact={handleOpenArtifact}
                onOpenFile={handleOpenFile}
                onSendMessage={swarm.sendMessage}
                onLoadEarlier={() => swarm.loadEarlierMessages()}
                jumpToMessage={jumpToMessage}
                headerActions={<>{reconnectingBadge}{memoryEntryBtn}{chatAdjustBtn}{reopenRightBtn}</>}
              />
            )}
          </main>
        )}

        {(showDesktopRight || (phone && mobileTab !== 'chat')) && (
          <aside className="swarm-v2-right-panel" aria-label={t('swarm.v2.drawer.title')}>
            {!phone && (
              <div className="swarm-v2-right-tabs-bar">
                <div className="swarm-v2-right-tabs" role="tablist" aria-label={t('swarm.v2.drawer.title')}>
                  {rightTabs.map(tab => (
                    <button
                      key={tab.id}
                      type="button"
                      role="tab"
                      className="swarm-v2-right-tab"
                      aria-selected={rightTab === tab.id}
                      onClick={() => {
                        if (tab.id === 'artifact' && rightTab === 'artifact') {
                          setSelectedArtifactId(null)
                        }
                        setRightTab(tab.id)
                      }}
                    >
                      <span>{tab.label}</span>
                      {Boolean(tab.count && tab.count > 0) && (
                        <span className="swarm-v2-tab-cnt">{tab.count}</span>
                      )}
                    </button>
                  ))}
                </div>
                <button
                  type="button"
                  className="tt-act ico ghost"
                  aria-label={t('swarm.v2.closeDrawer')}
                  onClick={() => setRightOpen(false)}
                >
                  <CloseIcon size={14} />
                </button>
              </div>
            )}

            <div className="swarm-v2-right-body">
              {renderRightTabContent(activeRightTab)}
            </div>
          </aside>
        )}
      </div>

      {phone && mobileMembersOpen && (
        <MobileSubPage
          title={t('swarm.v2.membersNav')}
          search={false}
          onBack={() => setMobileMembersOpen(false)}
        >
          <div className="swarm-v2-mobile-sub">
            {renderSidebarContent(true)}
          </div>
        </MobileSubPage>
      )}

      <SwarmV2MemoryDrawer
        open={memoryOpen}
        swarmId={swarmId}
        summary={summary}
        members={activeMembers}
        statusItems={memoryStatusItems}
        onRefreshStatus={loadMemoryStatus}
        onClose={() => setMemoryOpen(false)}
        onOpenFile={handleOpenFile}
      />

      <SwarmV2ConfigModal
        open={configTarget.open}
        member={configTarget.member}
        openTaskCount={openTasksForConfigMember}
        gateway={gateway}
        onClose={() => setConfigTarget({ open: false, member: null })}
        onAdd={swarm.addMember}
        onUpdate={swarm.updateMember}
        onControlSession={swarm.controlMemberSession}
        onRemove={async memberId => {
          await swarm.removeMember(memberId)
          if (selected === memberId) setSelected('group')
        }}
      />
    </div>
  )
}
