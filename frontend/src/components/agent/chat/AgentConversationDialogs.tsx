import { useState } from 'react'
import { App, Input, Modal } from 'antd'
import { api } from '../../../api'
import { useI18n } from '../../../i18n'
import MobileSubPage from '../../MobileSubPage'
import AgentMemory from '../memory/AgentMemory'
import AgentTasks from '../tasks/AgentTasks'
import type { AgentMessage, AgentSnapshot } from '../workspace/agent-protocol'
import AgentContextDetails from './AgentContextDetails'
import { agentFailure } from './agent-request-failure'

export type ConversationPanel = 'tasks' | 'memory' | 'context' | null

export type AgentConversationDialogsProps = {
  cid: string
  branch: string
  node: string | null
  phone: boolean
  project?: { isCurrent: () => boolean }
  projects: { id: string; name: string }[]
  panel: ConversationPanel
  onClosePanel: () => void
  workspaceTask: string
  onSelectWorkspaceTask: (value: string) => void
  compaction: AgentSnapshot['compaction']
  running: boolean
  readOnly: boolean
  onSession: (session: string) => void
  onChanged: () => void
  onSelectConversation: (cid: string, branch?: string, message?: string) => void
  onMemoryError: (text: string) => void
  onCompact: () => void
  onCancelCompaction: () => void
  onInsertCommand: (commandText: string) => void
  memorySource: AgentMessage | null
  onCloseMemory: () => void
}

const CONTEXT_COMMANDS = ['compact', 'status', 'tasks', 'memory', 'stop', 'help'] as const

export default function AgentConversationDialogs({
  cid, branch, node, phone, project, projects, panel, onClosePanel,
  workspaceTask, onSelectWorkspaceTask, compaction, running, readOnly,
  onSession, onChanged, onSelectConversation, onMemoryError,
  onCompact, onCancelCompaction, onInsertCommand, memorySource, onCloseMemory,
}: AgentConversationDialogsProps) {
  const { t } = useI18n()
  const { message } = App.useApp()
  const [prevSource, setPrevSource] = useState<AgentMessage | null>(null)
  const [memoryTitle, setMemoryTitle] = useState('')
  const [memoryBody, setMemoryBody] = useState('')

  if (memorySource !== prevSource) {
    setPrevSource(memorySource)
    if (memorySource) {
      setMemoryTitle((memorySource.content.text || '').slice(0, 80))
      setMemoryBody(memorySource.content.text || '')
    }
  }

  const saveMemory = async () => {
    if (!memorySource || (project && !project.isCurrent())) return
    try {
      await api('POST', '/agent/memories', {
        title: memoryTitle,
        body: memoryBody,
        sourceMessageId: memorySource.id,
        conversationId: cid,
      })
      onCloseMemory()
      message.success(t('agent.memorySaved'))
    } catch (reason) {
      message.error(agentFailure(reason, t))
    }
  }

  const panelTitle = panel ? t(`agent.${panel}`) : ''
  const panelBody = <>
    {panel === 'tasks' && (
      <AgentTasks
        selectedTask={project ? workspaceTask : undefined}
        onSelectTask={project ? onSelectWorkspaceTask : undefined}
        projects={projects}
        key={`${node || 'local'}:${cid}`}
        cid={cid}
        onSession={(session) => { onClosePanel(); onSession(session) }}
        onChanged={onChanged}
        onSelectConversation={(targetCid, targetBranch, targetMessage) => { onClosePanel(); onSelectConversation(targetCid, targetBranch, targetMessage) }}
      />
    )}
    {panel === 'memory' && (
      <AgentMemory
        cid={cid}
        projects={projects}
        select={(sourceCID, sourceBranch, sourceMessage) => {
          if (project && sourceCID !== cid) { onMemoryError(t('agent.requestFailed')); return }
          onClosePanel()
          onSelectConversation(sourceCID, sourceBranch, sourceMessage)
        }}
      />
    )}
    {panel === 'context' && (
      <AgentContextDetails
        key={`${node || 'local'}:${cid}:${branch}`}
        cid={cid}
        node={node}
        branch={branch}
        compaction={compaction}
        running={running}
        readOnly={readOnly}
        onCompact={onCompact}
        onCancel={onCancelCompaction}
      >
        <div className="agent-command-list">
          {CONTEXT_COMMANDS.map((name) => (
            <button
              className="tt-act"
              type="button"
              key={name}
              onClick={() => { onInsertCommand('/' + name + (name === 'compact' ? ' ' : '')); onClosePanel() }}
            >
              <code>/{name}</code>
              <span>{t('agent.command.' + name)}</span>
            </button>
          ))}
        </div>
      </AgentContextDetails>
    )}
  </>

  return <>
    {phone && panel
      ? <MobileSubPage title={panelTitle} onBack={onClosePanel}><div className="agent-project-panel">{panelBody}</div></MobileSubPage>
      : (
        <Modal
          title={panelTitle}
          open={!!panel}
          onCancel={onClosePanel}
          footer={null}
          destroyOnClose
          className={panel === 'tasks' ? 'agent-task-dialog' : undefined}
          wrapClassName={panel === 'tasks' ? 'agent-task-wrap' : undefined}
          centered={panel === 'tasks'}
          width={panel === 'tasks' ? 'calc(var(--sp-5) * 32)' : undefined}
        >
          {panelBody}
        </Modal>
      )}
    <Modal
      destroyOnClose
      title={t('agent.remember')}
      open={!!memorySource}
      onCancel={onCloseMemory}
      onOk={() => { void saveMemory() }}
      okText={t('agent.save')}
      cancelText={t('common.cancel')}
      okButtonProps={{ 'aria-label': t('agent.save'), disabled: !memoryBody.trim() || memoryBody.length > 20000 }}
    >
      <label className="agent-field">
        {t('agent.memoryTitle')}
        <Input aria-label={t('agent.memoryTitle')} value={memoryTitle} maxLength={200} onChange={(e) => setMemoryTitle(e.target.value)} />
      </label>
      <label className="agent-field">
        {t('agent.memoryBody')}
        <Input.TextArea aria-label={t('agent.memoryBody')} value={memoryBody} autoSize={{ minRows: 4, maxRows: 10 }} maxLength={20000} onChange={(e) => setMemoryBody(e.target.value)} />
      </label>
    </Modal>
  </>
}
