import { useRegisteredAgents } from '../../agent-registry'
// 项目下按会话的派生关系组织导航，目录归属只用于打开目标。
import { Fragment, memo, useEffect, useReducer, useState, type ReactNode } from 'react'
import { Dropdown, Tooltip } from 'antd'
import { useI18n } from '../../i18n'
import { type AgentKind } from '../../agent-kind'

import { AgentLogo, ChevronDown, CloseIcon, HomeIcon, MoreIcon, OpenInIcon, PencilIcon, PlusIcon, SwarmIcon, TargetIcon, TerminalIcon, TrashIcon } from '../../icons'
import type { ProjectSwarm } from '../projects/okr/okr-directory'
import SwarmMark from '../swarm/SwarmMark'
import type { SwarmV2Summary } from '../swarm/swarm-v2-api'
import { isManagedSwarmSession } from '../swarm/swarm-session-membership'
import { formatSessionLabel, useSessionLabelRevision } from '../sessions/session-label'
import { isLooseTask, taskKeyOf, type TaskKey } from '../sessions/task-key'
import { sessionBranches, type SessionBranch } from './session-lineage'
import type { TaskTree, TreeSession } from './task-tree'
import { absTime } from '../../time-format'
import { currentNodeId } from '../cluster/node-url'
import { SESSION_MIME, type SessionDrag } from './session-drop'

const CLOSED_KEY = 'roam.tree.closed'

/** 行尾的紧凑时间（Orca 的「1d」）：刚刚 / 3m / 2h / 1d——整句「1 分钟前」在 30px 高的行尾放不下 */
function ago(sec: number, t: (k: string) => string): string {
  const d = Math.max(0, Math.floor(Date.now() / 1000 - sec))
  if (d < 60) return t('time.justNow')
  if (d < 3600) return `${Math.floor(d / 60)}m`
  if (d < 86400) return `${Math.floor(d / 3600)}h`
  return `${Math.floor(d / 86400)}d`
}

/** 折叠态记本机：默认全展开，只记「收起了哪些项目」，新项目一出现就是展开的 */
function readClosed(): Set<string> {
  try {
    const v = JSON.parse(localStorage.getItem(CLOSED_KEY) || '[]')
    return new Set(Array.isArray(v) ? v.filter((x) => typeof x === 'string') : [])
  } catch { return new Set() }
}
function writeClosed(s: Set<string>) {
  try { localStorage.setItem(CLOSED_KEY, JSON.stringify([...s])) } catch { /* 记不住而已 */ }
}

/** 状态属于具体会话，不向父会话汇总。 */
function dot(o: { running?: boolean; waiting?: boolean; lifecycle?: TreeSession['lifecycle'] }, t: (k: string) => string): ReactNode {
  if (o.lifecycle === 'attention') return <i className="dot error" role="img" aria-label={t('session.lifecycle.attention')} />
  if (o.lifecycle === 'preparing') return <i className="dot prep" role="img" aria-label={t('session.lifecycle.preparing')} />
  const tone = o.waiting ? 'wait' : o.running ? 'run' : ''
  return tone ? <i className={`dot ${tone}`} role="img" aria-label={t(o.waiting ? 'mobile.st.waiting' : 'mobile.st.running')} /> : null
}

function ProjectTreeInner({ tree, activeTask, activeSession, projectSwarms, projectOkrIds, projectV2Swarms, managedSwarmSessions, activeSwarmProject, activeSwarmId, activeOkrProject, onProject, onSession, onSwarm, onOpenSwarm, onNewTeam, onOpenOkr, onAddProject, onRename, onNewTask, onKill, onNewInTask, onRemoveProject }: {
  tree: TaskTree
  activeTask: TaskKey | null
  /** 当前会话用文字和选中线标识。 */
  activeSession: string | null
  projectSwarms?: ProjectSwarm[] | null
  projectOkrIds?: ReadonlySet<string>
  projectV2Swarms?: SwarmV2Summary[]
  managedSwarmSessions?: ReadonlySet<string>
  activeSwarmProject?: string
  activeSwarmId?: string
  activeOkrProject?: string
  onProject: (key: string) => void
  onSession: (key: TaskKey, name: string) => void
  onSwarm?: (project: string) => void
  onOpenSwarm?: (swarmId: string) => void
  onNewTeam?: (projectKey: string) => void
  onOpenOkr?: (projectKey: string, build: boolean) => void
  onAddProject?: () => void
  /** 双击 / 右键会话行：改会话展示名 */
  onRename?: (session: string) => void
  /** 项目行「+」新建会话：弹 composer，目录预设成这个项目、默认新建 worktree */
  onNewTask?: (dir: string) => void
  /** 右键会话行「关闭会话」：真的结束它（标签条的 × 只是收起标签） */
  onKill?: (session: string) => void
  /** 从选中的会话派生子会话，保留实际目录归属。 */
  onNewInTask?: (key: TaskKey, kind: 'shell' | AgentKind, parent?: string) => void
  /** 项目行「…」菜单里的「移除项目」（只动台账，不动目录和会话） */
  onRemoveProject?: (key: string) => void
}) {
  const agents = useRegisteredAgents()
  const { t } = useI18n()
  useSessionLabelRevision()
  const [closed, setClosed] = useState<Set<string>>(readClosed)
  const [, tick] = useReducer((n: number) => n + 1, 0)
  useEffect(() => {
    let timer: ReturnType<typeof setInterval> | undefined
    const arm = () => {
      clearInterval(timer)
      if (!document.hidden) timer = setInterval(tick, 15_000)
    }
    const onVisibility = () => {
      arm()
      if (!document.hidden) tick()
    }
    arm()
    document.addEventListener('visibilitychange', onVisibility)
    return () => { clearInterval(timer); document.removeEventListener('visibilitychange', onVisibility) }
  }, [])
  const toggle = (key: string) => setClosed((cur) => {
    const next = new Set(cur)
    if (next.has(key)) next.delete(key); else next.add(key)
    writeClosed(next)
    return next
  })

  // 所有行都操作真实会话，菜单派生明确绑定当前行。
  const openItem = (task: TaskKey, s: TreeSession) =>
    ({ key: 'open', icon: <OpenInIcon size={14} />, label: t('tree.menu.open'), onClick: () => onSession(task, s.name) })
  const renameSession = (s: TreeSession) => onRename
    ? [{ key: 'rename', icon: <PencilIcon size={14} />, label: t('session.rename'), onClick: () => onRename(s.name) }] : []
  const derive = (task: TaskKey, parent: string) => onNewInTask
    ? [{ type: 'group' as const, label: t('tree.menu.deriveHere'), children: [
      { key: 'sh', icon: <TerminalIcon size={14} />, label: t('tabs.newTerminal'), onClick: () => onNewInTask(task, 'shell', parent) },
      ...agents.map(agent => ({ key: agent.kind, icon: <AgentLogo kind={agent.kind} size={14} />, label: agent.interactive ? agent.displayName : t('capabilities.agents.taskOnly', { name: agent.displayName }), disabled: !agent.interactive, onClick: () => onNewInTask(task, agent.kind, parent) })),
    ] }] : []
  const killSession = (s: TreeSession) => onKill
    ? [{ type: 'divider' as const }, { key: 'kill', icon: <CloseIcon size={14} />, label: t('tree.menu.close'), danger: true, onClick: () => onKill(s.name) }] : []
  const sessionMenu = (task: TaskKey, s: TreeSession) => ({ items: [openItem(task, s), ...renameSession(s), ...derive(task, s.name), ...killSession(s)] })

  // 互审陪跑那一行：缩进半格挂在被审会话下面，名字写「互审 · 被审的是谁」——
  // 它自己的会话名是一串 id（<被审id>-review），照原样印出来没人认得出这是什么。
  const rowLabel = (s: TreeSession) => (
    s.reviewOf
      ? t('tree.reviewOf', { name: s.reviewOf })
      : formatSessionLabel(s.label, { createdBy: s.createdBy, agent: s.agent, name: s.name }) || s.name
  )

  const projectOf = new Map<string, string>()
  for (const p of tree.projects) for (const task of p.tasks) for (const s of task.sessions) projectOf.set(s.name, p.name)

  const sessionRow = (task: TaskKey, s: TreeSession) => {
    const label = rowLabel(s)
    // 拖到终端画面或对话区 = 把这个会话介绍给当前会话，方便指挥它
    return (
      <Dropdown key={s.name} trigger={['contextMenu']} menu={sessionMenu(task, s)}>
        <button type="button" draggable
          onDragStart={(e) => {
            const drag: SessionDrag = {
              id: s.name, label, project: projectOf.get(s.name),
              dir: s.worktree || s.cwd || '', agent: s.agent || '',
              node: currentNodeId() || '',
            }
            e.dataTransfer.setData(SESSION_MIME, JSON.stringify(drag))
            e.dataTransfer.effectAllowed = 'copy'
          }}
          className={`tt-nav-item tt-tree-row${activeTask === task && activeSession === s.name ? ' on' : ''}${s.dormant ? ' dormant' : ''}`}
          onClick={() => onSession(task, s.name)} title={s.dormant ? t('session.dormant.hint') : s.name} onDoubleClick={onRename ? () => onRename(s.name) : undefined}
          aria-current={activeTask === task && activeSession === s.name ? 'true' : undefined}>
          <span className="ic">{s.agent ? <AgentLogo kind={s.agent} size={15} /> : <TerminalIcon size={15} />}</span>
          <span className="nm">{label}</span>
          {s.dormant ? <span className="dot sleep" role="img" aria-label={t('tree.dormant')} /> : dot(s, t)}
          {s.lifecycle === 'attention' ? <span className="tm error">{t('session.lifecycle.attention')}</span>
            : s.lifecycle === 'preparing' ? <span className="tm">{t('session.lifecycle.preparing')}</span>
            : s.review?.role === 'reviewer' ? <span className="tm">{t(`session.review.phase.${s.review.phase}`)}</span>
            : s.at ? <span className="tm" title={absTime(s.at)}>{ago(s.at, t)}</span> : null}
        </button>
      </Dropdown>
    )
  }

  // 派生关系按整份会话名单解析，蜂群成员只在渲染时隐去行本身：
  // 早先是先过滤再分组，父会话一旦被 managedSwarmSessions 摘掉，它的子会话就找不到父、
  // 塌成平铺——同一行缩进一会儿有一会儿没有。改成子会话提到父那一层，缩进就稳了。
  const branchRows = (branch: SessionBranch): ReactNode => {
    if (isManagedSwarmSession(branch.session.name, managedSwarmSessions)) {
      return <Fragment key={branch.session.name}>{branch.children.map(branchRows)}</Fragment>
    }
    return (
      <div key={branch.session.name} className="tt-tree-session-branch">
        {sessionRow(branch.task?.key || taskKeyOf(branch.session.name), branch.session)}
        {branch.children.length > 0 && <div className="tt-tree-children" role="group" aria-label={t('session.fork.childOf', { parent: rowLabel(branch.session) })}>{branch.children.map(branchRows)}</div>}
      </div>
    )
  }

  const partitionManaged = (branches: SessionBranch[]) => {
    const regular: SessionBranch[] = []
    const managed: SessionBranch[] = []
    const walk = (branch: SessionBranch) => {
      if (isManagedSwarmSession(branch.session.name, managedSwarmSessions)) {
        branch.children.forEach(walk)
        return
      }
      if (branch.session.createdBy === 'agent-execution') managed.push(branch)
      else regular.push(branch)
    }
    branches.forEach(walk)
    return { regular, managed }
  }

  return (
    <div className="tt-tree">
      <div className="tt-tree-head">
        <span className="gl">{t('nav.projects')}</span>
        {onAddProject && (
          <Tooltip title={t('tree.addProject')} placement="right">
            <button type="button" className="tt-act ico" onClick={onAddProject} aria-label={t('tree.addProject')}><PlusIcon size={13} /></button>
          </Tooltip>
        )}
      </div>

      {tree.projects.map((p) => {
        const open = !closed.has(p.key)
        const swarm = projectSwarms?.find(team => team.projectId === p.key)
        const hasOkr = Boolean(projectOkrIds?.has(p.key))
        const standaloneV2Teams = (projectV2Swarms || []).filter(team =>
          team.projectId === p.key && !team.archived && team.id !== swarm?.id,
        )
        const branches = sessionBranches(p.tasks.flatMap(task => task.sessions.map(session => ({ session, task }))))
        const { regular, managed } = partitionManaged(branches)
        const hasPlusMenu = Boolean(onNewTeam || onOpenOkr)
        const plusMenuItems = [
          ...(onNewTask ? [{ key: 'task', icon: <TerminalIcon size={14} />, label: t('tree.menu.newSession'), onClick: () => onNewTask(p.dir) }] : []),
          ...(onNewTeam ? [{ key: 'team', icon: <SwarmIcon size={14} />, label: t('tree.menu.newTeam'), onClick: () => onNewTeam(p.key) }] : []),
          ...(onOpenOkr ? [{ key: 'okr', icon: <TargetIcon size={14} />, label: hasOkr ? t('okr.open') : t('okr.create'), onClick: () => onOpenOkr(p.key, !hasOkr) }] : []),
        ]
        return (
          <div key={p.key} className="tt-tree-proj">
            {/* 项目展开状态本地保留；项目主页从菜单进入。 */}
            <button type="button" className={`tt-nav-item tt-tree-row proj${open ? '' : ' closed'}`} title={p.dir}
              aria-expanded={open} onClick={() => toggle(p.key)}>
              <span className="ic"><span className="av">{p.name.slice(0, 1).toUpperCase()}</span></span>
              <span className="nm">{p.name}</span>
              {p.needs > 0 && <span className="bd">{p.needs}</span>}
              <Dropdown trigger={['click']} placement="bottomRight" menu={{ items: [
                { key: 'home', icon: <HomeIcon size={14} />, label: t('tree.menu.projectHome'), onClick: () => onProject(p.key) },
                ...(onRemoveProject ? [{ type: 'divider' as const }, { key: 'remove', icon: <TrashIcon size={14} />, label: t('project.remove'), danger: true, onClick: () => onRemoveProject(p.key) }] : []),
              ] }}>
                <span className="act" role="button" aria-label={t('common.more')} onClick={(e) => e.stopPropagation()}><MoreIcon size={14} /></span>
              </Dropdown>
              {hasPlusMenu ? (
                <Dropdown trigger={['click']} placement="bottomRight" menu={{ items: plusMenuItems }}>
                  <span className="act" role="button" aria-label={t('tree.menu.createInProject')} title={t('tree.menu.createInProject')}
                    onClick={(e) => e.stopPropagation()}><PlusIcon size={13} /></span>
                </Dropdown>
              ) : onNewTask && (
                <span className="act" role="button" aria-label={t('tree.menu.newTask')} title={t('tree.menu.newTask')}
                  onClick={(e) => { e.stopPropagation(); onNewTask(p.dir) }}><PlusIcon size={13} /></span>
              )}
              <span className="chev" role="button" aria-label={open ? t('common.collapse') : t('common.expand')}
                onClick={(e) => { e.stopPropagation(); toggle(p.key) }}><ChevronDown size={14} /></span>
            </button>
            {open && <div className="tt-tree-sessions tt-tree-roots">
              {swarm && onSwarm && <button type="button" className={`tt-nav-item tt-tree-row tt-tree-swarm${activeSwarmProject === p.key ? ' on' : ''}`} title={swarm.name}
                aria-current={activeSwarmProject === p.key ? 'page' : undefined} onClick={() => onSwarm(p.key)}>
                <span className="ic"><SwarmMark name={swarm.name} logo={swarm.logo} compact /></span>
                <span className="nm">{swarm.name}</span>
                {hasOkr && <span className="tt-tree-tag okr">{t('okr.title')}</span>}
              </button>}
              {!swarm && hasOkr && onOpenOkr && <button type="button" className={`tt-nav-item tt-tree-row tt-tree-okr${activeOkrProject === p.key ? ' on' : ''}`} title={t('okr.title')}
                aria-current={activeOkrProject === p.key ? 'page' : undefined} onClick={() => onOpenOkr(p.key, false)}>
                <span className="ic"><TargetIcon size={14} /></span>
                <span className="nm">{t('okr.title')}</span>
              </button>}
              {standaloneV2Teams.map(team => (
                <button key={team.id} type="button"
                  className={`tt-nav-item tt-tree-row tt-tree-swarm${activeSwarmId === team.id ? ' on' : ''}`}
                  title={team.name}
                  aria-current={activeSwarmId === team.id ? 'page' : undefined}
                  onClick={() => onOpenSwarm ? onOpenSwarm(team.id) : undefined}>
                  <span className="ic"><SwarmMark name={team.name} compact /></span>
                  <span className="nm">{team.name}</span>
                  {(team.workingCount ?? 0) > 0
                    ? <span className="tt-tree-tag ok">{t('project.teams.workingCount', { count: team.workingCount! })}</span>
                    : (team.memberCount ?? 0) > 0 && <span className="tm">{team.memberCount}</span>}
                </button>
              ))}
              {regular.map(branch => branchRows(branch))}
              {managed.length > 0 && (
                <div className="tt-tree-managed" role="group" aria-label={t('tree.managed')}>
                  <div className="tt-tree-subgl">{t('tree.managed')}</div>
                  {managed.map(branch => branchRows(branch))}
                </div>
              )}
            </div>}
          </div>
        )
      })}

      {tree.loose.some(session => !isManagedSwarmSession(session.name, managedSwarmSessions)) && (() => {
        const { regular, managed } = partitionManaged(sessionBranches(tree.loose.map(session => ({ session, task: null }))))
        return (
          <div className="tt-tree-proj loose">
            <div className="gl">{t('tree.loose')}</div>
            <div className="tt-tree-sessions tt-tree-roots">
              {regular.map(branch => branchRows(branch))}
              {managed.length > 0 && (
                <div className="tt-tree-managed" role="group" aria-label={t('tree.managed')}>
                  <div className="tt-tree-subgl">{t('tree.managed')}</div>
                  {managed.map(branch => branchRows(branch))}
                </div>
              )}
            </div>
          </div>
        )
      })()}

      {!tree.projects.length && !tree.loose.length && (
        <div className="tt-tree-empty">{t('tree.empty')}</div>
      )}
    </div>
  )
}

export const ProjectTree = memo(ProjectTreeInner)

/** 树里当前任务的第一个会话名（切任务时没有已开标签就打开它） */
export function firstSessionOf(tree: TaskTree, key: TaskKey): string | null {
  if (isLooseTask(key)) return key.slice('loose:'.length)
  for (const p of tree.projects) for (const task of p.tasks) if (task.key === key) return task.sessions[0]?.name || null
  return null
}

/** 任务的 worktree 路径（散会话没有） */
export function taskPathOf(tree: TaskTree, key: TaskKey): string | null {
  if (isLooseTask(key)) return null
  for (const p of tree.projects) for (const task of p.tasks) if (task.key === key) return task.path
  return null
}
