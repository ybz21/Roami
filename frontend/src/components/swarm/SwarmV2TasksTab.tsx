import { useMemo, useState } from 'react'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
  CheckIcon,
  FileTextIcon,
  ImageIcon,
  PlusIcon,
  WarnIcon,
} from '../../icons'
import Timestamp from '../Timestamp'
import { isImageArtifactPath } from './swarm-v2-acceptance'
import type {
  CreateSwarmV2TaskRequest,
  SwarmV2Artifact,
  SwarmV2Member,
  SwarmV2Task,
  SwarmV2TaskStatus,
  UpdateSwarmV2TaskRequest,
} from './swarm-v2-api'
import { artifactBaseName } from './swarm-v2-message-format'

type TaskStatusFilter = 'all' | SwarmV2TaskStatus

type Props = {
  tasks: SwarmV2Task[]
  members: SwarmV2Member[]
  memberById: Map<string, SwarmV2Member>
  artifacts: SwarmV2Artifact[]
  onCreateTask: (req: CreateSwarmV2TaskRequest) => Promise<SwarmV2Task>
  onUpdateTask: (taskId: string, patch: UpdateSwarmV2TaskRequest) => Promise<SwarmV2Task>
  onOpenArtifact: (artifact: SwarmV2Artifact) => void
  onOpenMemberChat: (memberId: string) => void
}

const STATUS_ORDER: Record<SwarmV2TaskStatus, number> = {
  doing: 0,
  blocked: 1,
  todo: 2,
  done: 3,
}

export default function SwarmV2TasksTab({
  tasks,
  members,
  memberById,
  artifacts,
  onCreateTask,
  onUpdateTask,
  onOpenArtifact,
  onOpenMemberChat,
}: Props) {
  const { t } = useI18n()
  const [statusFilter, setStatusFilter] = useState<TaskStatusFilter>('all')
  const [assigneeFilter, setAssigneeFilter] = useState<string>('all')
  const [formOpen, setFormOpen] = useState(false)
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [assignee, setAssignee] = useState('')
  const [status, setStatus] = useState<SwarmV2TaskStatus>('doing')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({})

  const byAssignee = useMemo(
    () => tasks.filter(task => assigneeFilter === 'all' || task.assigneeMemberId === assigneeFilter),
    [tasks, assigneeFilter],
  )

  const counts = useMemo(() => ({
    all: byAssignee.length,
    doing: byAssignee.filter(item => item.status === 'doing').length,
    todo: byAssignee.filter(item => item.status === 'todo').length,
    blocked: byAssignee.filter(item => item.status === 'blocked').length,
    done: byAssignee.filter(item => item.status === 'done').length,
  }), [byAssignee])

  const visibleTasks = useMemo(() => {
    return byAssignee
      .filter(task => statusFilter === 'all' || task.status === statusFilter)
      .slice()
      .sort((a, b) => {
        const diff = STATUS_ORDER[a.status] - STATUS_ORDER[b.status]
        if (diff !== 0) return diff
        return b.updatedMs - a.updatedMs
      })
  }, [byAssignee, statusFilter])

  const artifactsByTaskId = useMemo(() => {
    const map = new Map<string, SwarmV2Artifact[]>()
    for (const artifact of artifacts) {
      if (!artifact.taskId) continue
      const list = map.get(artifact.taskId) || []
      list.push(artifact)
      map.set(artifact.taskId, list)
    }
    return map
  }, [artifacts])

  const handleSubmit = async () => {
    const trimmed = title.trim()
    if (!trimmed || busy) return
    setBusy(true)
    setError('')
    try {
      await onCreateTask({
        title: trimmed,
        description: description.trim() || undefined,
        assigneeMemberId: assignee || undefined,
        status,
      })
      setTitle('')
      setDescription('')
      setFormOpen(false)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setBusy(false)
    }
  }

  const handleToggleStatus = async (task: SwarmV2Task, next: SwarmV2TaskStatus) => {
    setError('')
    try {
      await onUpdateTask(task.id, { status: next })
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.actionFailed', { reason }))
    }
  }

  const statusTone = (st: SwarmV2TaskStatus) => {
    if (st === 'doing') return 'working'
    if (st === 'done') return 'idle'
    if (st === 'blocked') return 'danger'
    return 'warn'
  }

  return (
    <div className="swarm-v2-tasks-tab">
      <div className="swarm-v2-panel-bar swarm-v2-tasks-bar">
        <div className="swarm-v2-filter-pills" role="tablist" aria-label={t('swarm.v2.task.statusLabel')}>
          <button
            type="button"
            role="tab"
            className="swarm-v2-t-filter"
            aria-selected={statusFilter === 'all'}
            onClick={() => setStatusFilter('all')}
          >
            {t('swarm.v2.task.filterAll', { count: counts.all })}
          </button>
          <button
            type="button"
            role="tab"
            className="swarm-v2-t-filter"
            aria-selected={statusFilter === 'doing'}
            onClick={() => setStatusFilter('doing')}
          >
            {t('swarm.v2.task.filterDoing', { count: counts.doing })}
          </button>
          <button
            type="button"
            role="tab"
            className="swarm-v2-t-filter"
            aria-selected={statusFilter === 'todo'}
            onClick={() => setStatusFilter('todo')}
          >
            {t('swarm.v2.task.filterTodo', { count: counts.todo })}
          </button>
          {counts.blocked > 0 && (
            <button
              type="button"
              role="tab"
              className="swarm-v2-t-filter"
              aria-selected={statusFilter === 'blocked'}
              onClick={() => setStatusFilter('blocked')}
            >
              {t('swarm.v2.task.filterBlocked', { count: counts.blocked })}
            </button>
          )}
          <button
            type="button"
            role="tab"
            className="swarm-v2-t-filter"
            aria-selected={statusFilter === 'done'}
            onClick={() => setStatusFilter('done')}
          >
            {t('swarm.v2.task.filterDone', { count: counts.done })}
          </button>
        </div>

        <div className="swarm-v2-tasks-bar-right">
          <select
            className="swarm-v2-native-select"
            aria-label={t('swarm.v2.task.filterAssignee')}
            value={assigneeFilter}
            onChange={event => setAssigneeFilter(event.target.value)}
          >
            <option value="all">{t('swarm.v2.task.allMembers')}</option>
            {members.map(member => (
              <option key={member.id} value={member.id}>{member.name}</option>
            ))}
          </select>
          <button
            type="button"
            className={`tt-act${formOpen ? ' on' : ''}`}
            onClick={() => setFormOpen(open => !open)}
          >
            <PlusIcon size={13} />
            <span>{t('swarm.v2.task.newButton')}</span>
          </button>
        </div>
      </div>

      {formOpen && (
        <form
          className="swarm-v2-inline-form"
          onSubmit={event => {
            event.preventDefault()
            void handleSubmit()
          }}
        >
          <input
            className="swarm-v2-f-input"
            value={title}
            aria-label={t('swarm.v2.task.titlePlaceholder')}
            placeholder={t('swarm.v2.task.titlePlaceholder')}
            disabled={busy}
            onChange={event => setTitle(event.target.value)}
          />
          <div className="swarm-v2-f-row">
            <select
              className="swarm-v2-f-select"
              aria-label={t('swarm.v2.task.assignee')}
              value={assignee}
              disabled={busy}
              onChange={event => setAssignee(event.target.value)}
            >
              <option value="">{t('swarm.v2.task.unassigned')}</option>
              {members.map(member => (
                <option key={member.id} value={member.id}>{member.name}</option>
              ))}
            </select>
            <select
              className="swarm-v2-f-select"
              aria-label={t('swarm.v2.task.statusLabel')}
              value={status}
              disabled={busy}
              onChange={event => setStatus(event.target.value as SwarmV2TaskStatus)}
            >
              <option value="doing">{t('swarm.v2.task.status.doing')}</option>
              <option value="todo">{t('swarm.v2.task.status.todo')}</option>
            </select>
          </div>
          <textarea
            className="swarm-v2-f-textarea"
            rows={3}
            value={description}
            aria-label={t('swarm.v2.task.descPlaceholder')}
            placeholder={t('swarm.v2.task.descPlaceholder')}
            disabled={busy}
            onChange={event => setDescription(event.target.value)}
          />
          <div className="swarm-v2-f-actions">
            <button type="button" className="tt-act ghost" onClick={() => setFormOpen(false)}>
              {t('common.cancel')}
            </button>
            <button type="submit" className="tt-act primary" disabled={busy || !title.trim()}>
              {t('swarm.v2.task.createSubmit')}
            </button>
          </div>
        </form>
      )}

      {error && <p className="swarm-v2-composer-error swarm-v2-inline-alert" role="alert">{error}</p>}

      <div className="swarm-v2-tasks-list">
        {visibleTasks.length === 0 ? (
          <p className="swarm-v2-empty">{t('swarm.v2.task.empty')}</p>
        ) : (
          visibleTasks.map(task => {
            const owner = task.assigneeMemberId ? memberById.get(task.assigneeMemberId) : null
            const logoKind = owner && isAgentKind(owner.executor) ? owner.executor : 'native'
            const expanded = Boolean(expandedIds[task.id])
            const isLongDesc = task.description.length > 90 || task.description.includes('\n')
            const linkedDeliverables = artifactsByTaskId.get(task.id) || []

            return (
              <div key={task.id} className="swarm-v2-task-row">
                <div className="swarm-v2-task-top">
                  <span className="swarm-v2-task-title">{task.title}</span>
                  <span className={`swarm-v2-st-pill ${statusTone(task.status)}`}>
                    {t(`swarm.v2.task.status.${task.status}`)}
                  </span>
                </div>

                <div className="swarm-v2-task-meta">
                  {owner ? (
                    <button
                      type="button"
                      className="swarm-v2-owner-chip"
                      data-state={owner.state}
                      onClick={() => onOpenMemberChat(owner.id)}
                    >
                      <span className="tt-agentmark" aria-hidden="true">
                        <AgentLogo kind={logoKind} size={13} />
                      </span>
                      <span>{owner.name}</span>
                    </button>
                  ) : (
                    <span>{t('swarm.v2.task.unassigned')}</span>
                  )}
                  {task.needHuman && (
                    <span className="swarm-v2-st-pill warn">
                      <WarnIcon size={11} />
                      <span>{t('swarm.v2.task.needHuman')}</span>
                    </span>
                  )}
                  <span>·</span>
                  <Timestamp value={task.updatedMs || task.createdMs} />
                </div>

                {task.description && (
                  <>
                    <div className={`swarm-v2-task-desc${expanded ? ' is-expanded' : ''}`}>
                      {task.description}
                    </div>
                    {isLongDesc && (
                      <button
                        type="button"
                        className="swarm-v2-expand-link"
                        aria-expanded={expanded}
                        onClick={() => setExpandedIds(prev => ({ ...prev, [task.id]: !prev[task.id] }))}
                      >
                        {t(expanded ? 'swarm.v2.task.collapseDesc' : 'swarm.v2.task.expandDesc')}
                      </button>
                    )}
                  </>
                )}

                <div className="swarm-v2-task-foot">
                  <div className="swarm-v2-deliv-list">
                    {linkedDeliverables.map(artifact => {
                      const isImg = isImageArtifactPath(artifact.path)
                      return (
                        <button
                          key={artifact.id}
                          type="button"
                          className="swarm-v2-deliv-pill"
                          onClick={() => onOpenArtifact(artifact)}
                        >
                          {isImg ? <ImageIcon size={12} /> : <FileTextIcon size={12} />}
                          <span>{artifactBaseName(artifact.path)}</span>
                        </button>
                      )
                    })}
                  </div>
                  <div className="swarm-v2-task-quick">
                    {task.status !== 'done' ? (
                      <button
                        type="button"
                        className="tt-act ok"
                        onClick={() => void handleToggleStatus(task, 'done')}
                      >
                        <CheckIcon size={12} />
                        <span>{t('swarm.v2.task.markDone')}</span>
                      </button>
                    ) : (
                      <button
                        type="button"
                        className="tt-act ghost"
                        onClick={() => void handleToggleStatus(task, 'doing')}
                      >
                        {t('swarm.v2.task.reopen')}
                      </button>
                    )}
                    {owner && (
                      <button
                        type="button"
                        className="tt-act ghost"
                        onClick={() => onOpenMemberChat(owner.id)}
                      >
                        {t('swarm.v2.task.directChat')}
                      </button>
                    )}
                  </div>
                </div>
              </div>
            )
          })
        )}
      </div>
    </div>
  )
}
