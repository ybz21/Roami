import { Fragment, useMemo, useState, type ReactNode } from 'react'
import { Button, Input, Select, Spin } from 'antd'
import {
  AgentLogo,
  AtSignIcon,
  ChecklistIcon,
  ClockIcon,
  CloseIcon,
  FileTextIcon,
  HashIcon,
  PanelRightIcon,
  PauseIcon,
  PlayIcon,
  PlusIcon,
  TrashIcon,
  WarnIcon,
} from '../../icons'
import { agentName, isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import BackButton from '../BackButton'
import ConversationComposer from '../chat/ConversationComposer'
import Timestamp from '../Timestamp'
import { shortModelName } from './swarm-chat-model'
import {
  type SwarmV2Member,
  type SwarmV2TaskStatus,
} from './swarm-v2-api'
import { useSwarmV2 } from './useSwarmV2'
import SwarmV2MemberPane from './SwarmV2MemberPane'
import SwarmV2ConfigModal from './SwarmV2ConfigModal'
import './swarm-v2.css'

export type SwarmV2WorkspaceProps = {
  swarmId: string
  onOpenFile?: (path: string, projectDir: string) => void
  onOpenSession?: (sessionId: string) => void
  openTerm?: (sessionId: string) => void
  onBack?: () => void
}

type DrawerTab = 'tasks' | 'artifacts' | 'crons'
type PhonePane = 'list' | 'content' | 'drawer'

const TASK_STATUSES: SwarmV2TaskStatus[] = ['todo', 'doing', 'done', 'blocked']

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

function renderMessageWithMentions(body: string, mentionTargets: Set<string>): ReactNode {
  const regex = /(^|[\s，。！？、；：,.!?;:([（【])(@[^\s@，。！？、；：,.!?;:)\]）】]+)/g
  const nodes: ReactNode[] = []
  let lastIndex = 0
  let match: RegExpExecArray | null
  let keyIndex = 0

  while ((match = regex.exec(body)) !== null) {
    const prefix = match[1]
    const token = match[2]
    const tokenStart = match.index + prefix.length
    if (tokenStart > lastIndex) {
      nodes.push(<Fragment key={`t-${keyIndex++}`}>{body.slice(lastIndex, tokenStart)}</Fragment>)
    }
    const handle = token.slice(1).toLowerCase()
    const known = handle === 'all' || handle === 'human' || handle === 'main' || handle === '人类' || handle === '所有人' || mentionTargets.has(handle)
    if (known) {
      nodes.push(<span key={`m-${keyIndex++}`} className="swarm-v2-mention">{token}</span>)
    } else {
      nodes.push(<Fragment key={`u-${keyIndex++}`}>{token}</Fragment>)
    }
    lastIndex = tokenStart + token.length
  }

  if (lastIndex < body.length) {
    nodes.push(<Fragment key={`e-${keyIndex++}`}>{body.slice(lastIndex)}</Fragment>)
  }
  return nodes.length ? nodes : body
}

export default function SwarmV2Workspace({ swarmId, onOpenFile, onOpenSession, openTerm, onBack }: SwarmV2WorkspaceProps) {
  const { t } = useI18n()
  const { phone } = useLayout()
  const swarm = useSwarmV2(swarmId)
  const handleOpenSession = onOpenSession ?? openTerm

  const [selected, setSelected] = useState<'group' | string>('group')
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [drawerTab, setDrawerTab] = useState<DrawerTab>('tasks')
  const [phonePane, setPhonePane] = useState<PhonePane>('content')
  const [configTarget, setConfigTarget] = useState<{ open: boolean; member: SwarmV2Member | null }>({
    open: false,
    member: null,
  })

  // 群聊输入草稿
  const [groupDraft, setGroupDraft] = useState('')
  const [groupSending, setGroupSending] = useState(false)
  const [groupError, setGroupError] = useState('')
  const [earlierBusy, setEarlierBusy] = useState(false)
  const [pauseBusy, setPauseBusy] = useState(false)
  const [workspaceError, setWorkspaceError] = useState('')

  // 任务板快捷添加表单
  const [taskTitle, setTaskTitle] = useState('')
  const [taskAssignee, setTaskAssignee] = useState('')
  const [taskBusy, setTaskBusy] = useState(false)
  const [taskError, setTaskError] = useState('')

  // 闹钟快捷添加表单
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

  const mentionTargets = useMemo(() => {
    const set = new Set<string>()
    for (const m of activeMembers) set.add(m.name.toLowerCase())
    return set
  }, [activeMembers])

  const onlineCount = useMemo(
    () => activeMembers.filter(m => m.state !== 'offline').length,
    [activeMembers],
  )

  const selectedMember = useMemo(
    () => (selected === 'group' ? null : activeMembers.find(m => m.id === selected) || null),
    [selected, activeMembers],
  )

  const groupMessages = useMemo(
    () => (swarm.data?.messages || []).filter(msg => !msg.recipientMemberId),
    [swarm.data?.messages],
  )

  const defaultCronTarget = cronTarget || activeMembers[0]?.id || ''

  const selectChannel = (next: 'group' | string) => {
    setSelected(next)
    if (phone) setPhonePane('content')
  }

  const toggleDrawer = () => {
    if (phone) {
      setPhonePane(prev => (prev === 'drawer' ? 'content' : 'drawer'))
      return
    }
    setDrawerOpen(prev => !prev)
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

  const handleLoadEarlier = async () => {
    if (earlierBusy) return
    setEarlierBusy(true)
    setGroupError('')
    try {
      await swarm.loadEarlierMessages()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setGroupError(t('swarm.v2.loadEarlierFailed', { reason }))
    } finally {
      setEarlierBusy(false)
    }
  }

  const handleSendGroup = async () => {
    const body = groupDraft.trim()
    if (!body || groupSending) return
    setGroupSending(true)
    setGroupError('')
    try {
      await swarm.sendMessage({ body })
      setGroupDraft('')
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setGroupError(t('swarm.v2.sendFailed', { reason }))
    } finally {
      setGroupSending(false)
    }
  }

  const insertMention = (handle: string) => {
    setGroupDraft(prev => {
      const spacer = prev && !/\s$/.test(prev) ? ' ' : ''
      return `${prev}${spacer}@${handle} `
    })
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
  const showSidebar = !phone || phonePane === 'list'
  const showMain = !phone || phonePane === 'content'
  const showDrawer = phone ? phonePane === 'drawer' : drawerOpen

  const reconnectingBadge = swarm.reconnecting && !swarm.connected ? (
    <span className="swarm-v2-badge warn" role="status">{t('swarm.v2.reconnecting')}</span>
  ) : null

  const drawerToggleButton = (
    <button
      type="button"
      className="tt-act ico"
      aria-label={showDrawer ? t('swarm.v2.closeDrawer') : t('swarm.v2.openDrawer')}
      aria-expanded={showDrawer}
      onClick={toggleDrawer}
    >
      <PanelRightIcon size={15} />
    </button>
  )

  return (
    <div className="swarm-v2" aria-label={t('swarm.v2.workspaceLabel')}>
      {showSidebar && (
        <aside className="swarm-v2-sidebar" aria-label={t('swarm.v2.membersNav')}>
          <div className="swarm-v2-sidebar-head">
            <div className="swarm-v2-team-meta">
              {onBack && <BackButton label={t('common.back')} onClick={onBack} />}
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
        </aside>
      )}

      {showMain && (
        <main className="swarm-v2-main">
          {selectedMember ? (
            <SwarmV2MemberPane
              swarmId={swarmId}
              member={selectedMember}
              messages={swarm.data.messages}
              onControlSession={swarm.controlMemberSession}
              onSendDirect={(memberId, body) => swarm.sendMessage({ body, recipientMemberId: memberId })}
              onOpenConfig={member => setConfigTarget({ open: true, member })}
              onOpenSession={handleOpenSession}
              onBack={phone ? () => setPhonePane('list') : undefined}
              headerExtra={<>{reconnectingBadge}{drawerToggleButton}</>}
            />
          ) : (
            <>
              <header className="swarm-v2-header">
                <div className="swarm-v2-header-left">
                  {phone && (
                    <BackButton
                      label={t('swarm.v2.backToMembers')}
                      onClick={() => setPhonePane('list')}
                    />
                  )}
                  <HashIcon size={15} />
                  <h3 className="swarm-v2-header-title">{t('swarm.v2.groupChat')}</h3>
                  <span className="swarm-v2-header-sub">
                    {t('swarm.v2.groupChatSubtitle', { count: activeMembers.length, online: onlineCount })}
                  </span>
                </div>
                <div className="swarm-v2-header-actions">
                  {reconnectingBadge}
                  {drawerToggleButton}
                </div>
              </header>

              <div className="swarm-v2-chat-scroll">
                {swarm.hasMoreMessages && (
                  <div>
                    <button
                      type="button"
                      className="tt-act"
                      disabled={earlierBusy}
                      onClick={() => void handleLoadEarlier()}
                    >
                      {t('swarm.v2.loadEarlier')}
                    </button>
                  </div>
                )}

                {groupMessages.length === 0 ? (
                  <p className="swarm-v2-empty">{t('swarm.v2.groupEmpty')}</p>
                ) : (
                  <ol className="swarm-v2-msg-list">
                    {groupMessages.map(msg => (
                      <li key={msg.id} className="swarm-v2-msg" data-author={msg.authorKind}>
                        <div className="swarm-v2-msg-head">
                          <span className="swarm-v2-msg-author">
                            {msg.authorKind === 'human'
                              ? t('swarm.v2.you')
                              : msg.authorName || t('swarm.v2.system')}
                          </span>
                          {(msg.kind === 'tick' || msg.kind === 'cron' || msg.kind === 'system') && (
                            <span className="swarm-v2-badge">{t(`swarm.v2.kind.${msg.kind}`)}</span>
                          )}
                          <Timestamp value={msg.createdMs} />
                        </div>
                        <p className="swarm-v2-msg-body">
                          {renderMessageWithMentions(msg.body, mentionTargets)}
                        </p>
                      </li>
                    ))}
                  </ol>
                )}
              </div>

              <div className="swarm-v2-composer-wrap">
                <div className="swarm-v2-quick-mentions">
                  <button
                    type="button"
                    className="tt-act"
                    aria-label={t('swarm.v2.quickMention', { name: t('swarm.v2.mentionAll') })}
                    onClick={() => insertMention('all')}
                  >
                    <AtSignIcon size={12} />
                    <span>{t('swarm.v2.mentionAll')}</span>
                  </button>
                  <button
                    type="button"
                    className="tt-act"
                    aria-label={t('swarm.v2.quickMention', { name: t('swarm.v2.mentionHuman') })}
                    onClick={() => insertMention('human')}
                  >
                    <AtSignIcon size={12} />
                    <span>{t('swarm.v2.mentionHuman')}</span>
                  </button>
                  {activeMembers.map(member => (
                    <button
                      key={member.id}
                      type="button"
                      className="tt-act"
                      aria-label={t('swarm.v2.quickMention', { name: member.name })}
                      onClick={() => insertMention(member.name)}
                    >
                      <AtSignIcon size={12} />
                      <span>{member.name}</span>
                    </button>
                  ))}
                </div>

                {groupError && <p className="swarm-v2-composer-error" role="alert">{groupError}</p>}

                <ConversationComposer
                  value={groupDraft}
                  onChange={setGroupDraft}
                  label={t('swarm.v2.groupPlaceholder')}
                  placeholder={t('swarm.v2.groupPlaceholder')}
                  send={{
                    label: t('swarm.v2.send'),
                    pending: groupSending,
                    onClick: () => { void handleSendGroup() },
                  }}
                />
              </div>
            </>
          )}
        </main>
      )}

      {showDrawer && (
        <aside className="swarm-v2-drawer" aria-label={t('swarm.v2.drawer.title')}>
          <div className="swarm-v2-drawer-head">
            <div className="swarm-v2-drawer-tabs" role="tablist" aria-label={t('swarm.v2.drawer.title')}>
              {phone && (
                <BackButton
                  label={t('swarm.v2.closeDrawer')}
                  onClick={() => setPhonePane('content')}
                />
              )}
              <button
                type="button"
                role="tab"
                className="swarm-v2-drawer-tab"
                aria-selected={drawerTab === 'tasks'}
                onClick={() => setDrawerTab('tasks')}
              >
                <ChecklistIcon size={13} />
                <span>{t('swarm.v2.drawer.tasks')}</span>
                {tasks.length > 0 && <span>{tasks.length}</span>}
              </button>
              <button
                type="button"
                role="tab"
                className="swarm-v2-drawer-tab"
                aria-selected={drawerTab === 'artifacts'}
                onClick={() => setDrawerTab('artifacts')}
              >
                <FileTextIcon size={13} />
                <span>{t('swarm.v2.drawer.artifacts')}</span>
                {artifacts.length > 0 && <span>{artifacts.length}</span>}
              </button>
              <button
                type="button"
                role="tab"
                className="swarm-v2-drawer-tab"
                aria-selected={drawerTab === 'crons'}
                onClick={() => setDrawerTab('crons')}
              >
                <ClockIcon size={13} />
                <span>{t('swarm.v2.drawer.crons')}</span>
                {crons.length > 0 && <span>{crons.length}</span>}
              </button>
            </div>
            {!phone && (
              <button
                type="button"
                className="tt-act ico"
                aria-label={t('swarm.v2.closeDrawer')}
                onClick={() => setDrawerOpen(false)}
              >
                <CloseIcon size={14} />
              </button>
            )}
          </div>

          <div className="swarm-v2-drawer-body">
            {drawerTab === 'tasks' && (
              <>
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
                          {task.description && <p className="swarm-v2-hint swarm-v2-task-desc">{task.description}</p>}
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
              </>
            )}

            {drawerTab === 'artifacts' && (
              <>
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
                          onClick={() => onOpenFile?.(artifact.path, summary.projectDir)}
                        >
                          <span className="swarm-v2-artifact-path">
                            <FileTextIcon size={13} />
                            <span>{artifact.path}</span>
                          </span>
                          {artifact.summary && <span className="swarm-v2-row-title">{artifact.summary}</span>}
                          <span className="swarm-v2-row-meta">
                            <span>{artifact.memberName}</span>
                            <span>{formatBytes(artifact.bytes)}</span>
                            <Timestamp value={artifact.createdMs} />
                          </span>
                        </button>
                      </li>
                    ))}
                  </ul>
                )}
              </>
            )}

            {drawerTab === 'crons' && (
              <>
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
              </>
            )}
          </div>
        </aside>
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
