import { useEffect, useRef, useState } from 'react'
import { App, Dropdown } from 'antd'
import { useRegisteredAgents } from '../../../agent-registry'
import { agentName, isAgentKind, type AgentKind } from '../../../agent-kind'
import { AgentLogo, ChevronDown, ClockIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import ConversationComposer from '../../chat/ConversationComposer'
import VoiceInput from '../../chat/VoiceInput'
import type { AgentSnapshot } from '../workspace/agent-protocol'
import AgentOutbox from '../workspace/AgentOutbox'
import type { useAgentOutbox } from '../workspace/useAgentOutbox'
import AgentCompactionStatus from './AgentCompactionStatus'
import AgentComposerPlus from './AgentComposerPlus'
import AgentDraftFiles from './AgentDraftFiles'
import type { ProjectConversationBinding } from './AgentConversation'
import type { useAgentAttachments } from './useAgentAttachments'
import type { useAgentModels } from './useAgentModels'

const SLASH_COMMANDS = ['compact', 'model', 'status', 'tasks', 'memory', 'stop', 'help'] as const

export type AgentConversationComposerProps = {
  cid: string
  node: string | null
  draftKey: string
  draft: string
  onDraftChange: (value: string) => void
  onVoiceResult: (text: string) => void
  phone: boolean
  pageActive: boolean
  inactive: boolean
  project?: ProjectConversationBinding
  projects: { id: string; name: string }[]
  target: string
  onTargetChange: (target: string) => void
  executor: AgentKind
  onExecutorChange: (executor: AgentKind) => void
  sending: boolean
  readOnly: boolean
  historical: boolean
  running: boolean
  compacting: boolean
  compaction: AgentSnapshot['compaction']
  contextRevision: string
  models: ReturnType<typeof useAgentModels>
  modelRequest: number
  attachments: ReturnType<typeof useAgentAttachments>
  outbox: ReturnType<typeof useAgentOutbox>
  outboxReady: boolean
  queueDraft: boolean
  onSend: () => void
  onSubmitCommand: (command: string, consumeDraft?: boolean) => void
  onStop: () => void
  onOpenContext: () => void
  onAddFiles: (files: File[]) => Promise<void>
}

export default function AgentConversationComposer({
  cid, node, draftKey, draft, onDraftChange, onVoiceResult, phone, pageActive, inactive,
  project, projects, target, onTargetChange, executor, onExecutorChange,
  sending, readOnly, historical, running, compacting, compaction, contextRevision,
  models, modelRequest, attachments, outbox, outboxReady, queueDraft,
  onSend, onSubmitCommand, onStop, onOpenContext, onAddFiles,
}: AgentConversationComposerProps) {
  const { t } = useI18n()
  const { message } = App.useApp()
  const agents = useRegisteredAgents().filter(agent => agent.managed !== false)
  const [commandsDismissed, setCommandsDismissed] = useState(false)
  const [commandsOpen, setCommandsOpen] = useState(false)
  const [commandIndex, setCommandIndex] = useState(0)
  const fileInput = useRef<HTMLInputElement>(null)

  useEffect(() => {
    setCommandsOpen(false)
    setCommandsDismissed(false)
    setCommandIndex(0)
  }, [draftKey])

  useEffect(() => {
    if (!draft) setCommandsOpen(false)
  }, [draft])

  const slash = !commandsDismissed && (commandsOpen || (draft.startsWith('/') && !draft.includes(' ') && !draft.includes('\n')))
    ? SLASH_COMMANDS.filter(name => commandsOpen || ('/' + name).startsWith(draft))
    : []

  const openCommand = (name: string) => {
    setCommandsOpen(false)
    setCommandsDismissed(true)
    setCommandIndex(0)
    onSubmitCommand('/' + name, false)
  }

  const composerActions = {
    contextUsage: {
      cid: historical ? '' : cid,
      model: `${models.settings?.main?.model || ''}:${models.settings?.main?.contextWindow || ''}`,
      revision: contextRevision,
      active: running || compacting,
    },
    onContext: onOpenContext,
    models,
    node,
    modelRequest,
    disabled: readOnly || sending,
    canCompact: !!cid && !readOnly && !compacting && !running && !project?.nativeModel && !project?.modelControlsDisabled,
    canDelegate: !project && !attachments.items.length,
    onFiles: () => fileInput.current?.click(),
    onTask: project ? undefined : () => onTargetChange('loose'),
    onCompact: () => { onSubmitCommand('/compact', false) },
    onCommands: () => { setCommandsDismissed(false); setCommandsOpen(value => !value); setCommandIndex(0) },
    onSkill: (name: string) => {
      onTargetChange('direct')
      onDraftChange((draft ? draft + '\n\n' : '') + t('agent.composer.skillDraft', { name, path: 'skill://' + name }) + '\n')
    },
  }

  return (
    <div className="agent-composer">
      <AgentCompactionStatus value={compaction} onOpen={onOpenContext} />
      <AgentOutbox key={draftKey} outbox={outbox} ready={outboxReady} running={running} />
      <ConversationComposer
        className="agent-compose-card"
        minRows={phone ? 1 : 2}
        value={draft}
        onChange={value => {
          onDraftChange(value)
          setCommandsDismissed(false)
          setCommandIndex(0)
          if (!value) setCommandsOpen(false)
        }}
        label={project?.inputLabel || t('agent.message')}
        placeholder={project?.placeholder || t(target === 'direct' ? 'agent.placeholder' : 'composer.taskPlaceholder')}
        maxLength={target === 'direct' ? 100000 : 20000}
        disabled={readOnly}
        hasAttachments={!!attachments.ids.length}
        send={{
          label: queueDraft ? t('agent.outbox.add') : project?.sendLabel || t(target !== 'direct' ? 'composer.createTask' : 'agent.send'),
          disabled: Boolean(project?.blockedReason) || sending || attachments.blocked || (target !== 'direct' && draft.trim().length > 20000),
          pending: sending,
          icon: queueDraft ? <ClockIcon size={16} /> : undefined,
          onClick: () => {
            if (queueDraft) setCommandsOpen(false)
            onSend()
          },
        }}
        stop={running && !readOnly ? { label: t('agent.stop'), onClick: onStop } : undefined}
        attachments={
          <AgentDraftFiles
            attachments={attachments}
            disabled={sending}
            imagesAvailable={!!models.settings?.main?.images}
            onError={() => message.error(t('agent.requestFailed'))}
          />
        }
        suggestions={<>
          {slash.length > 0 && (
            <div className="agent-slash" role="listbox" aria-label={t('agent.commands')}>
              {slash.map((name, index) => (
                <button
                  type="button"
                  key={name}
                  role="option"
                  aria-selected={index === commandIndex % slash.length}
                  onClick={() => { if (commandsOpen) openCommand(name); else onSubmitCommand('/' + name) }}
                >
                  <code>/{name}</code>
                  <span>{t('agent.command.' + name)}</span>
                </button>
              ))}
            </div>
          )}
          {attachments.items.length > 0 && (
            <div className="agent-compose-status">
              <span role="status">{t('agent.composer.attachmentMode')}</span>
            </div>
          )}
        </>}
        onPaste={event => {
          if (event.clipboardData.files.length) {
            event.preventDefault()
            void onAddFiles(Array.from(event.clipboardData.files))
          }
        }}
        onKeyDown={event => {
          if (slash.length && ['ArrowDown', 'ArrowUp', 'Enter', 'Escape'].includes(event.key)) {
            if (event.key === 'Escape') { event.preventDefault(); setCommandsOpen(false); setCommandsDismissed(true); return }
            if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
              event.preventDefault()
              setCommandIndex(index => (index + (event.key === 'ArrowDown' ? 1 : -1) + slash.length) % slash.length)
              return
            }
            if (event.key === 'Enter' && !event.shiftKey) {
              event.preventDefault()
              const selected = slash[commandIndex % slash.length]
              if (commandsOpen) openCommand(selected)
              else if (draft === '/' + selected) onSend()
              else { onDraftChange('/' + selected + (selected === 'compact' ? ' ' : '')); setCommandsOpen(false) }
            }
          }
        }}
        leading={
          <AgentComposerPlus
            {...composerActions}
            mode={project ? undefined : { task: target !== 'direct', onChange: task => onTargetChange(task ? 'loose' : 'direct') }}
            options={<>
              <Dropdown
                trigger={['click']}
                menu={{
                  selectedKeys: [target],
                  items: [{ key: 'loose', label: t('agent.loose') }, ...projects.map(item => ({ key: 'project:' + item.id, label: item.name }))],
                  onClick: ({ key }) => onTargetChange(key),
                }}
              >
                <button type="button" className="tt-pill sel" aria-label={t('agent.destination')}>
                  {target === 'loose' ? t('agent.loose') : projects.find(item => 'project:' + item.id === target)?.name}
                  <ChevronDown />
                </button>
              </Dropdown>
              <Dropdown
                overlayClassName="agent-executor-menu"
                trigger={['click']}
                menu={{
                  selectedKeys: [executor],
                  items: agents.map(({ kind }) => ({ key: kind, label: kind === 'claude' ? 'Claude Code' : agentName(kind), icon: <AgentLogo kind={kind} /> })),
                  onClick: ({ key }) => { if (key === 'native' || isAgentKind(key)) onExecutorChange(key) },
                }}
              >
                <button type="button" className="tt-pill sel" aria-label={t('agent.executor')}>
                  <AgentLogo kind={executor} />
                  {executor === 'claude' ? 'Claude Code' : agentName(executor)}
                  <ChevronDown />
                </button>
              </Dropdown>
            </>}
          />
        }
        settings={
          project?.modelControlsDisabled
            ? undefined
            : project?.nativeModel
              ? <span className="tt-pill">{project.nativeModel}</span>
              : <AgentComposerPlus {...composerActions} modelTrigger />
        }
        voice={
          <VoiceInput
            inline
            scope={draftKey}
            hotkey={pageActive && !inactive}
            disabled={readOnly || inactive}
            accent="var(--accent)"
            onResult={onVoiceResult}
          />
        }
      />
      <input
        ref={fileInput}
        type="file"
        multiple
        className="agent-file-input"
        aria-label={t('agent.composer.addFiles')}
        onChange={event => {
          const files = Array.from(event.target.files || [])
          event.target.value = ''
          void onAddFiles(files)
        }}
      />
    </div>
  )
}
