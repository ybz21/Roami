import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import {
  AgentLogo,
  ChevronRight,
  FileTextIcon,
  GearIcon,
  ImageIcon,
  OpenInIcon,
  PlayIcon,
  TerminalIcon,
  UserIcon,
  WarnIcon,
} from '../../icons'
import { isAgentKind } from '../../agent-kind'
import { atPaths } from '../../agent-paths'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { nodeApi, useCurrentNodeId } from '../cluster/node-url'
import BackButton from '../BackButton'
import ExecutorSessionChat from '../chat/ExecutorSessionChat'
import ConversationComposer, { type ComposerAttachmentItem } from '../chat/ConversationComposer'
import Markdown from '../markdown/Markdown'
import Timestamp from '../Timestamp'
import {
  isImageArtifactPath,
  type ArtifactAcceptanceRecord,
} from './swarm-v2-acceptance'
import type {
  SwarmV2Artifact,
  SwarmV2Member,
  SwarmV2Message,
  SwarmV2SessionAction,
} from './swarm-v2-api'
import {
  artifactBaseName,
  hasRichMarkdown,
  matchArtifactsForMessage,
  stripInlineMarkdown,
} from './swarm-v2-message-format'
import { formatMemberRuntimeLabel, formatPendingSwitchTarget } from './swarm-v2-models'

type Props = {
  swarmId: string
  projectDir?: string
  teamPaused: boolean
  pauseBusy?: boolean
  onResumeTeam: () => Promise<void> | void
  member: SwarmV2Member
  messages: SwarmV2Message[]
  artifacts: SwarmV2Artifact[]
  acceptanceById: Map<string, ArtifactAcceptanceRecord>
  modelTitleLookup: Map<string, string>
  initialDraft?: string
  draftFocusNonce?: number
  onDraftSeedConsumed?: () => void
  onLoadDirectMessages: (memberId: string) => Promise<void>
  onControlSession: (memberId: string, action: SwarmV2SessionAction) => Promise<SwarmV2Member>
  onSendDirect: (memberId: string, body: string) => Promise<SwarmV2Message>
  onSelectArtifact: (artifact: SwarmV2Artifact) => void
  onOpenConfig: (member: SwarmV2Member) => void
  onOpenSession?: (sessionId: string) => void
  onBack?: () => void
  headerExtra?: ReactNode
}

export default function SwarmV2MemberPane({
  swarmId,
  projectDir,
  teamPaused,
  pauseBusy = false,
  onResumeTeam,
  member,
  messages,
  artifacts,
  acceptanceById,
  modelTitleLookup,
  initialDraft = '',
  draftFocusNonce = 0,
  onDraftSeedConsumed,
  onLoadDirectMessages,
  onControlSession,
  onSendDirect,
  onSelectArtifact,
  onOpenConfig,
  onOpenSession,
  onBack,
  headerExtra,
}: Props) {
  const { t } = useI18n()
  const { phone } = useLayout()
  const nodeId = useCurrentNodeId()
  const paneRef = useRef<HTMLElement>(null)

  const isOnline = member.state !== 'offline' && Boolean(member.sessionId)
  // Prototype: clicking a member opens clean 1-on-1 direct chat by default; terminal is an optional toggle.
  const [terminalOpen, setTerminalOpen] = useState(false)
  const [busyAction, setBusyAction] = useState<SwarmV2SessionAction | null>(null)
  const [actionError, setActionError] = useState('')
  const [draft, setDraft] = useState(initialDraft)
  const [attachments, setAttachments] = useState<ComposerAttachmentItem[]>([])
  const [sending, setSending] = useState(false)

  useEffect(() => {
    setTerminalOpen(false)
    setDraft(initialDraft)
    if (initialDraft) onDraftSeedConsumed?.()
    setAttachments([])
    setActionError('')
    void onLoadDirectMessages(member.id)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [member.id])

  useEffect(() => {
    if (!draftFocusNonce) return
    if (initialDraft) {
      setDraft(initialDraft)
      onDraftSeedConsumed?.()
    }
    const textarea = paneRef.current?.querySelector<HTMLTextAreaElement>('textarea')
    if (textarea) {
      textarea.focus()
      const end = textarea.value.length
      textarea.setSelectionRange(end, end)
    }
  }, [draftFocusNonce, initialDraft, onDraftSeedConsumed])

  const directMessages = useMemo(
    () => messages.filter(
      msg => msg.recipientMemberId === member.id
        || (msg.kind === 'direct' && msg.authorMemberId === member.id),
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
  const runtimeLabel = formatMemberRuntimeLabel(member.executor, member.model, modelTitleLookup)
  const stepKey = member.switchStep && member.switchStep >= 1 && member.switchStep <= 4
    ? `swarm.v2.switchStep.${member.switchStep}`
    : ''
  const stateLabel = member.state === 'switching' && stepKey
    ? t('swarm.v2.state.switchingStep', { step: member.switchStep!, label: t(stepKey) })
    : t(`swarm.v2.state.${member.state}`)
  const hasPendingSwitch = Boolean(member.pendingExecutor || member.pendingModel)
  const pendingSwitchTarget = hasPendingSwitch
    ? formatPendingSwitchTarget(member.pendingExecutor, member.pendingModel, member.executor, modelTitleLookup)
    : ''
  const composerPlaceholder = teamPaused
    ? t('swarm.v2.pausedComposerPlaceholder')
    : t('swarm.v2.member.directPlaceholder', { name: member.name })

  const renderArtifactCard = (artifact: SwarmV2Artifact) => {
    const verified = Boolean(acceptanceById.get(artifact.id)?.verified)
    const isImage = isImageArtifactPath(artifact.path)
    return (
      <button
        key={artifact.id}
        type="button"
        className="swarm-v2-inline-artifact"
        aria-label={t('swarm.v2.artifact.open', { path: artifact.path })}
        onClick={() => onSelectArtifact(artifact)}
      >
        <span className={`swarm-v2-inline-artifact-icon${isImage ? ' is-img' : ''}`} aria-hidden="true">
          {isImage ? <ImageIcon size={15} /> : <FileTextIcon size={15} />}
        </span>
        <span className="swarm-v2-inline-artifact-body">
          <span className="swarm-v2-inline-artifact-path">{artifactBaseName(artifact.path)}</span>
          {artifact.summary && (
            <span className="swarm-v2-inline-artifact-summary">{stripInlineMarkdown(artifact.summary)}</span>
          )}
        </span>
        <span className={`swarm-v2-st-pill ${verified ? 'idle' : 'warn'}`}>
          {t(verified ? 'swarm.v2.artifact.verified' : 'swarm.v2.artifact.pending')}
        </span>
        <ChevronRight size={14} />
      </button>
    )
  }

  return (
    <section ref={paneRef} className="swarm-v2-member-pane" aria-label={member.name}>
      {!phone && (
        <header className="swarm-v2-header">
          <div className="swarm-v2-header-left">
            {onBack && <BackButton label={t('swarm.v2.backToMembers')} onClick={onBack} />}
            <span className="swarm-v2-av sm" data-state={member.state} aria-hidden="true">
              <AgentLogo kind={logoKind} size={15} />
            </span>
            <h3 className="swarm-v2-header-title">{member.name}</h3>
            {member.role === 'main' && (
              <span className="swarm-v2-role-tag">{t('swarm.v2.role.main')}</span>
            )}
            <span className={`swarm-v2-st-pill ${member.state}`}>
              {stateLabel}
            </span>
            {hasPendingSwitch && (
              <span className="swarm-v2-st-pill switching">
                {t('swarm.v2.state.pendingSwitch', { target: pendingSwitchTarget })}
              </span>
            )}
            <span className="swarm-v2-header-sub">{runtimeLabel}</span>
          </div>

          <div className="swarm-v2-header-actions">
            <button
              type="button"
              className={`tt-act${terminalOpen ? ' on' : ' ghost'}`}
              aria-pressed={terminalOpen}
              onClick={() => setTerminalOpen(open => !open)}
            >
              <TerminalIcon size={14} />
              <span>{t('swarm.v2.member.terminalToggle')}</span>
            </button>
            <button
              type="button"
              className="tt-act"
              onClick={() => onOpenConfig(member)}
            >
              <GearIcon size={14} />
              <span>{t('swarm.v2.member.settings')}</span>
            </button>
            {headerExtra}
          </div>
        </header>
      )}

      {phone && (
        <div className="swarm-v2-phone-member-bar">
          <span className={`swarm-v2-st-pill ${member.state}`}>{stateLabel}</span>
          <span className="swarm-v2-header-sub">{runtimeLabel}</span>
          <button
            type="button"
            className={`tt-act${terminalOpen ? ' on' : ' ghost'}`}
            aria-pressed={terminalOpen}
            onClick={() => setTerminalOpen(open => !open)}
          >
            <TerminalIcon size={14} />
            <span>{t('swarm.v2.member.terminalToggle')}</span>
          </button>
        </div>
      )}

      {teamPaused && (
        <div className="swarm-v2-pause-banner" role="status">
          <div className="swarm-v2-pause-banner-inner">
            <span>
              <strong>{t('swarm.v2.pausedBannerTitle')}</strong>
              {t('swarm.v2.pausedBannerDesc')}
            </span>
            <button
              type="button"
              className="tt-act"
              disabled={pauseBusy}
              onClick={() => void onResumeTeam()}
            >
              <PlayIcon size={11} />
              <span>{t('swarm.v2.resumeTeam')}</span>
            </button>
          </div>
        </div>
      )}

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
        {terminalOpen ? (
          <div className="swarm-v2-terminal-panel">
            <div className="swarm-v2-terminal-banner">
              <span>{t('swarm.v2.member.terminalHeader', { runtime: runtimeLabel })}</span>
              <div className="swarm-v2-terminal-banner-acts">
                {isOnline && onOpenSession && (
                  <button
                    type="button"
                    className="tt-act ico ghost"
                    aria-label={t('agent.openSession')}
                    onClick={() => onOpenSession(member.sessionId)}
                  >
                    <OpenInIcon size={13} />
                  </button>
                )}
                <button
                  type="button"
                  className="tt-act ghost"
                  onClick={() => setTerminalOpen(false)}
                >
                  {t('swarm.v2.member.backToChat')}
                </button>
              </div>
            </div>
            {isOnline ? (
              <div className="swarm-v2-terminal-host">
                <ExecutorSessionChat
                  key={`${member.id}:${member.sessionId}:${member.executor}`}
                  sessionId={member.sessionId}
                  executor={member.executor}
                  terminalOnly
                  actionsContainer={null}
                  storageKey={'roami.swarm-v2.member.view:' + nodeApi('/v2/swarms/' + encodeURIComponent(swarmId) + '/' + encodeURIComponent(member.id))}
                  onSend={async text => { await sendDirectText(text) }}
                />
              </div>
            ) : (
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
          </div>
        ) : (
          <div className="swarm-v2-chat-scroll">
            <div className="swarm-v2-stream-inner">
              <div className="swarm-v2-day-divider">
                {t('swarm.v2.member.directDivider', { name: member.name })}
              </div>

              {directMessages.length === 0 ? (
                <p className="swarm-v2-empty">{t('swarm.v2.member.directEmpty', { name: member.name })}</p>
              ) : (
                <ol className="swarm-v2-msg-list">
                  {directMessages.map(msg => {
                    const isHuman = msg.authorKind === 'human'
                    const hasSnapshot = Boolean(msg.authorExecutor || msg.authorModel)
                    const effectiveExecutor = msg.authorExecutor || member.executor
                    const effectiveModel = hasSnapshot ? msg.authorModel : member.model
                    const msgLogoKind = isAgentKind(effectiveExecutor) ? effectiveExecutor : 'native'
                    const msgRuntime = !isHuman
                      ? formatMemberRuntimeLabel(effectiveExecutor, effectiveModel, modelTitleLookup)
                      : ''
                    const matchedArtifacts = matchArtifactsForMessage(msg, artifacts)

                    return (
                      <li key={msg.id} className="swarm-v2-msg" data-author={msg.authorKind}>
                        <span
                          className={`swarm-v2-av sm${isHuman ? ' human' : ''}`}
                          data-state={isHuman ? undefined : member.state}
                          aria-hidden="true"
                        >
                          {isHuman ? <UserIcon size={14} /> : <AgentLogo kind={msgLogoKind} size={15} />}
                        </span>
                        <div className="swarm-v2-msg-main">
                          <div className="swarm-v2-msg-head">
                            <div className="swarm-v2-msg-meta">
                              <span className="swarm-v2-msg-author">
                                {isHuman ? t('swarm.v2.you') : (msg.authorName || member.name)}
                              </span>
                              {!isHuman && member.role === 'main' && (
                                <span className="swarm-v2-role-tag">{t('swarm.v2.role.main')}</span>
                              )}
                              {msgRuntime && <span className="swarm-v2-msg-runtime" title={msgRuntime}>{msgRuntime}</span>}
                              <span className="swarm-v2-msg-time"><Timestamp value={msg.createdMs} /></span>
                            </div>
                          </div>
                          {isHuman ? (
                            <div className="swarm-v2-human-bubble">
                              {hasRichMarkdown(msg.body) ? (
                                <Markdown>{msg.body}</Markdown>
                              ) : (
                                <p>{msg.body}</p>
                              )}
                            </div>
                          ) : (
                            <div className="swarm-v2-prose">
                              {hasRichMarkdown(msg.body) ? (
                                <Markdown>{msg.body}</Markdown>
                              ) : (
                                <p className="swarm-v2-msg-body">{msg.body}</p>
                              )}
                            </div>
                          )}
                          {matchedArtifacts.length > 0 && (
                            <div className="swarm-v2-inline-artifacts">
                              {matchedArtifacts.map(renderArtifactCard)}
                            </div>
                          )}
                        </div>
                      </li>
                    )
                  })}
                </ol>
              )}

              {member.state === 'working' && !teamPaused && (
                <div className="swarm-v2-live-pulse" role="status">
                  <span className="swarm-v2-pulse-bars" aria-hidden="true">
                    <span />
                    <span />
                    <span />
                  </span>
                  <span>{t('swarm.chat.membersWorking', { names: member.name })}</span>
                </div>
              )}
            </div>
          </div>
        )}

        {/* Persistent unified composer remains visible below BOTH direct chat AND terminal view! */}
        <div className="swarm-v2-composer-wrap">
          <div className="swarm-v2-composer-inner">
            <ConversationComposer
              value={draft}
              onChange={setDraft}
              label={composerPlaceholder}
              placeholder={composerPlaceholder}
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
        </div>
      </div>
    </section>
  )
}
