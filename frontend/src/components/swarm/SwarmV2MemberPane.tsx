import { useEffect, useMemo, useState, type ReactNode } from 'react'
import {
  AgentLogo,
  GearIcon,
  PlayIcon,
  RefreshIcon,
  StopIcon,
  TerminalIcon,
  WarnIcon,
} from '../../icons'
import { agentName, isAgentKind } from '../../agent-kind'
import { atPaths } from '../../agent-paths'
import { useI18n } from '../../i18n'
import { nodeApi, useCurrentNodeId } from '../cluster/node-url'
import BackButton from '../BackButton'
import ExecutorSessionChat from '../chat/ExecutorSessionChat'
import ConversationComposer, { type ComposerAttachmentItem } from '../chat/ConversationComposer'
import Markdown from '../markdown/Markdown'
import Timestamp from '../Timestamp'
import { shortModelName } from './swarm-chat-model'
import type {
  SwarmV2Member,
  SwarmV2Message,
  SwarmV2SessionAction,
} from './swarm-v2-api'
import { hasRichMarkdown } from './swarm-v2-message-format'

type Props = {
  swarmId: string
  projectDir?: string
  member: SwarmV2Member
  messages: SwarmV2Message[]
  onControlSession: (memberId: string, action: SwarmV2SessionAction) => Promise<SwarmV2Member>
  onSendDirect: (memberId: string, body: string) => Promise<SwarmV2Message>
  onOpenConfig: (member: SwarmV2Member) => void
  onOpenSession?: (sessionId: string) => void
  onBack?: () => void
  headerExtra?: ReactNode
}

export default function SwarmV2MemberPane({
  swarmId,
  projectDir,
  member,
  messages,
  onControlSession,
  onSendDirect,
  onOpenConfig,
  onOpenSession,
  onBack,
  headerExtra,
}: Props) {
  const { t } = useI18n()
  const nodeId = useCurrentNodeId()
  const isOnline = member.state !== 'offline' && Boolean(member.sessionId)
  const [viewMode, setViewMode] = useState<'terminal' | 'direct'>(isOnline ? 'terminal' : 'direct')
  const [busyAction, setBusyAction] = useState<SwarmV2SessionAction | null>(null)
  const [actionError, setActionError] = useState('')
  const [draft, setDraft] = useState('')
  const [attachments, setAttachments] = useState<ComposerAttachmentItem[]>([])
  const [sending, setSending] = useState(false)

  useEffect(() => {
    setDraft('')
    setAttachments([])
    setActionError('')
  }, [member.id])

  useEffect(() => {
    setViewMode(Boolean(member.sessionId) && member.state !== 'offline' ? 'terminal' : 'direct')
    setActionError('')
    // 仅在切换成员或底层会话变更时重置模式，避免 idle/working 状态翻转打断私聊阅读
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [member.id, member.sessionId])

  useEffect(() => {
    if (!isOnline && viewMode === 'terminal') setViewMode('direct')
  }, [isOnline, viewMode])

  const directMessages = useMemo(
    () => messages.filter(
      msg => msg.recipientMemberId === member.id || (msg.kind === 'direct' && msg.authorMemberId === member.id),
    ),
    [messages, member.id],
  )

  const handleControl = async (action: SwarmV2SessionAction) => {
    if (busyAction) return
    setBusyAction(action)
    setActionError('')
    try {
      await onControlSession(member.id, action)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setActionError(t('swarm.v2.member.actionFailed', { reason }))
    } finally {
      setBusyAction(null)
    }
  }

  const sendDirectText = async (text: string, extraPaths: string[] = []) => {
    const trimmed = text.trim()
    const parts: string[] = []
    if (trimmed) parts.push(trimmed)
    if (extraPaths.length > 0) parts.push(atPaths(extraPaths).trim())
    const body = parts.join('\n\n')
    if (!body) return
    setSending(true)
    setActionError('')
    try {
      await onSendDirect(member.id, body)
      setDraft('')
      setAttachments([])
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setActionError(t('swarm.v2.sendFailed', { reason }))
      throw cause
    } finally {
      setSending(false)
    }
  }

  const logoKind = isAgentKind(member.executor) ? member.executor : 'native'
  const frameworkLabel = member.executor === 'claude' ? 'Claude Code' : agentName(member.executor)
  const modelLabel = shortModelName(member.model) || member.model
  const stateLabel = t(`swarm.v2.state.${member.state}`)

  return (
    <section className="swarm-v2-member-pane" aria-label={member.name}>
      <header className="swarm-v2-header">
        <div className="swarm-v2-header-left">
          {onBack && <BackButton label={t('swarm.v2.backToMembers')} onClick={onBack} />}
          <span className="swarm-v2-dot" data-state={member.state} aria-hidden="true" />
          <h3 className="swarm-v2-header-title">{member.name}</h3>
          {member.role === 'main' && (
            <span className="swarm-v2-badge accent">{t('swarm.v2.role.main')}</span>
          )}
          <span className="swarm-v2-member-runtime">
            <span className="tt-agentmark" aria-hidden="true"><AgentLogo kind={logoKind} size={14} /></span>
            <span>{modelLabel ? `${frameworkLabel} / ${modelLabel}` : frameworkLabel}</span>
          </span>
          <span className={`swarm-v2-badge ${member.state === 'working' ? 'accent' : member.state === 'idle' ? 'ok' : ''}`}>
            {stateLabel}
          </span>
          {member.paused && (
            <span className="swarm-v2-badge warn">{t('swarm.v2.memberPausedBadge')}</span>
          )}
        </div>

        <div className="swarm-v2-header-actions">
          {isOnline && (
            <div className="swarm-v2-mode-group" role="group" aria-label={member.name}>
              <button
                type="button"
                className="swarm-v2-mode-btn"
                aria-pressed={viewMode === 'terminal'}
                onClick={() => setViewMode('terminal')}
              >
                <TerminalIcon size={13} />
                <span>{t('swarm.v2.member.modeTerminal')}</span>
              </button>
              <button
                type="button"
                className="swarm-v2-mode-btn"
                aria-pressed={viewMode === 'direct'}
                onClick={() => setViewMode('direct')}
              >
                <span>{t('swarm.v2.member.modeDirect')}</span>
              </button>
            </div>
          )}

          {!isOnline ? (
            <button
              type="button"
              className="tt-act ok"
              disabled={busyAction !== null}
              onClick={() => void handleControl('start')}
            >
              <PlayIcon size={12} />
              <span>{t('swarm.v2.member.start')}</span>
            </button>
          ) : (
            <>
              <button
                type="button"
                className="tt-act"
                disabled={busyAction !== null}
                onClick={() => void handleControl('restart')}
              >
                <RefreshIcon size={13} />
                <span>{t('swarm.v2.member.restart')}</span>
              </button>
              <button
                type="button"
                className="tt-act danger"
                disabled={busyAction !== null}
                onClick={() => void handleControl('stop')}
              >
                <StopIcon size={12} />
                <span>{t('swarm.v2.member.stop')}</span>
              </button>
            </>
          )}

          <button
            type="button"
            className="tt-act"
            onClick={() => onOpenConfig(member)}
          >
            <GearIcon size={13} />
            <span>{t('swarm.v2.member.config')}</span>
          </button>

          {headerExtra}
        </div>
      </header>

      <div className="swarm-v2-mission-strip">
        <span className="swarm-v2-mission-label">{t('swarm.v2.member.missionLabel')}</span>
        <p className="swarm-v2-mission-text" title={member.mission || undefined}>
          {member.mission || t('swarm.v2.member.missionEmpty')}
        </p>
      </div>

      {(member.lastError || actionError) && (
        <div className="swarm-v2-error-banner" role="alert">
          <WarnIcon size={14} />
          <div className="swarm-v2-error-banner-text">
            {member.lastError && (
              <div><strong>{t('swarm.v2.member.lastError')}</strong>: {member.lastError}</div>
            )}
            {actionError && <div>{actionError}</div>}
          </div>
        </div>
      )}

      <div className="swarm-v2-member-body">
        {isOnline && viewMode === 'terminal' ? (
          <div className="swarm-v2-terminal-host">
            <ExecutorSessionChat
              key={`${member.id}:${member.sessionId}:${member.executor}`}
              sessionId={member.sessionId}
              executor={member.executor}
              storageKey={'roami.swarm-v2.member.view:' + nodeApi('/v2/swarms/' + encodeURIComponent(swarmId) + '/' + encodeURIComponent(member.id))}
              onSend={async text => { await sendDirectText(text) }}
              onSession={onOpenSession}
            />
          </div>
        ) : (
          <>
            {!isOnline && (
              <div className="swarm-v2-offline-notice" role="status">
                <p>{t(member.paused ? 'swarm.v2.member.pausedHint' : 'swarm.v2.member.offlineHint')}</p>
                <button
                  type="button"
                  className="tt-act ok"
                  disabled={busyAction !== null}
                  onClick={() => void handleControl('start')}
                >
                  <PlayIcon size={12} />
                  <span>{t('swarm.v2.member.start')}</span>
                </button>
              </div>
            )}

            <div className="swarm-v2-chat-scroll">
              {directMessages.length === 0 ? (
                <p className="swarm-v2-empty">{t('swarm.v2.member.directEmpty', { name: member.name })}</p>
              ) : (
                <ol className="swarm-v2-msg-list">
                  {directMessages.map(msg => (
                    <li key={msg.id} className="swarm-v2-msg" data-author={msg.authorKind}>
                      <div className="swarm-v2-msg-head">
                        <span className="swarm-v2-msg-author">
                          {msg.authorKind === 'human' ? t('swarm.v2.you') : msg.authorName}
                        </span>
                        <Timestamp value={msg.createdMs} />
                      </div>
                      <div className="swarm-v2-prose">
                        {hasRichMarkdown(msg.body) ? (
                          <Markdown>{msg.body}</Markdown>
                        ) : (
                          <p className="swarm-v2-msg-body">{msg.body}</p>
                        )}
                      </div>
                    </li>
                  ))}
                </ol>
              )}
            </div>

            <div className="swarm-v2-composer-wrap">
              <ConversationComposer
                value={draft}
                onChange={setDraft}
                label={t('swarm.v2.member.directPlaceholder', { name: member.name })}
                placeholder={t('swarm.v2.member.directPlaceholder', { name: member.name })}
                showModelPicker={false}
                fileUpload={{
                  directory: projectDir || '/tmp',
                  imageDirectory: projectDir || '/tmp',
                  items: attachments,
                  onItemsChange: setAttachments,
                  onError: setActionError,
                }}
                voiceConfig={{
                  scope: `swarm-v2:${swarmId}:dm:${member.id}:${nodeId || 'local'}`,
                  hotkey: true,
                  accent: 'var(--accent)',
                }}
                send={{
                  label: t('swarm.v2.send'),
                  pending: sending,
                  onClick: () => {
                    const readyPaths = attachments
                      .filter(item => !item.uploading && Boolean(item.path))
                      .map(item => item.path)
                    void sendDirectText(draft, readyPaths).catch(() => {})
                  },
                }}
              />
            </div>
          </>
        )}
      </div>
    </section>
  )
}
