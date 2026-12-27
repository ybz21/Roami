import type { ReactNode } from 'react'
import { Tabs } from 'antd'
import { BellIcon, CalendarIcon, ChecklistIcon, NotebookIcon, PanelRightIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import HomeCalendarPanel from '../../activity/HomeCalendarPanel'
import AgentTasks from '../tasks/AgentTasks'
import AgentMemory from '../memory/AgentMemory'
import AgentInbox from './AgentInbox'
import { useAgentData } from './useAgentData'
import type { AgentInboxState } from './useAgentInbox'
import type { WorkspaceTab } from './useAgentWorkspace'
import './agent-workspace.css'

export default function AgentWorkspaceRail({ cid, connected, actions, inbox, tab, task, change, close, onTask, onSession, onChanged, onDispatchTodo, projects, select }: {
  cid: string; connected: boolean; tab: WorkspaceTab; task: string
  actions?: ReactNode; inbox: AgentInboxState
  change: (tab: WorkspaceTab) => void; close: () => void; onTask: (id: string) => void; onSession: (id: string) => void; onChanged: () => void
  onDispatchTodo?: (prompt: string) => void
  projects: { id: string; name: string }[]; select: (cid: string, branch?: string, message?: string) => void
}) {
  const { t } = useI18n()
  const usesInboxSummary = Boolean(cid && cid === inbox.conversations[0]?.id)
  const fallbackSummary = useAgentData<{ unread: number; conversationId?: string }>(
    cid && !usesInboxSummary ? '/agent/notifications/summary?conversationId=' + encodeURIComponent(cid) : null,
    10000,
  )
  const unread = usesInboxSummary
    ? inbox.unread
    : (fallbackSummary.value?.conversationId === cid ? fallbackSummary.value.unread : 0)
  const label = (key: WorkspaceTab, icon: ReactNode) => <span className="agent-workspace-tab">{icon}{t('agent.workspace.' + key)}</span>
  return <aside className="agent-workspace-rail" data-tab={tab} aria-label={t('agent.workspace.title')}>
    <Tabs activeKey={tab} onChange={key => change(key as WorkspaceTab)} tabBarExtraContent={{ right: <div className="agent-workspace-toolbar">
      <span className="agent-workspace-connection" data-connected={connected} role="img" aria-label={t(connected ? 'agent.workspace.connected' : 'agent.workspace.reconnecting')} title={t(connected ? 'agent.workspace.connected' : 'agent.workspace.reconnecting')} />
      {actions}
      <button type="button" className="tt-act" aria-label={t('agent.workspace.close')} title={t('agent.workspace.close')} onClick={close}><PanelRightIcon size={18} /></button>
    </div> }} destroyInactiveTabPane items={[
      { key: 'tasks', label: label('tasks', <ChecklistIcon size={15} />), children: <AgentTasks projects={projects} compact cid={cid} selectedTask={task} onSelectTask={onTask} onSession={onSession} onChanged={onChanged} onSelectConversation={select} /> },
      { key: 'messages', label: <>{label('messages', <BellIcon size={15} />)}{!!unread && <span className="agent-workspace-unread">{unread > 99 ? '99+' : unread}</span>}</>, children: <AgentInbox includeScheduled={cid === inbox.conversations[0]?.id} key={cid} conversationId={cid} inbox={inbox} select={select} /> },
      { key: 'memory', label: label('memory', <NotebookIcon size={15} />), children: <AgentMemory compact cid={cid} defaultGroup="all" projects={projects} select={select} /> },
      { key: 'calendar', label: label('calendar', <CalendarIcon size={15} />), children: <HomeCalendarPanel onDispatchTodo={onDispatchTodo} /> },
    ]} />
  </aside>
}
