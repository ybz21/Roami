import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type Dispatch,
  type ReactNode,
  type SetStateAction,
} from 'react'
import { agentName, isAgentKind } from '../../agent-kind'
import { atPaths } from '../../agent-paths'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import {
  AgentLogo,
  ArrowRight,
  AtSignIcon,
  CheckIcon,
  ChevronDown,
  CloseIcon,
  CopyIcon,
  Disclosure,
  FileTextIcon,
  HashIcon,
  OpenInIcon,
  ReplyIcon,
} from '../../icons'
import BackButton from '../BackButton'
import ConversationComposer, {
  type ComposerAttachmentItem,
  type ComposerMentionCandidate,
} from '../chat/ConversationComposer'
import { useCurrentNodeId } from '../cluster/node-url'
import Markdown from '../markdown/Markdown'
import Timestamp from '../Timestamp'
import { shortModelName } from './swarm-chat-model'
import type {
  SendSwarmV2MessageRequest,
  SwarmV2Artifact,
  SwarmV2Member,
  SwarmV2Message,
} from './swarm-v2-api'
import {
  artifactBaseName,
  formatArtifactBytes,
  formatReplyQuotePrefix,
  hasRichMarkdown,
  isCompactSystemMessage,
  isDirectRelayMessage,
  matchArtifactsForMessage,
  memberInitial,
  parseSwarmV2Reply,
  resolveSwarmArtifactPath,
  toProjectRelativePath,
  type SwarmV2ReplyTarget,
} from './swarm-v2-message-format'

export type SwarmV2ChatFilter = 'all' | 'group' | 'direct' | 'artifacts'

type Props = {
  swarmId: string
  projectDir: string
  members: SwarmV2Member[]
  memberById: Map<string, SwarmV2Member>
  messages: SwarmV2Message[]
  artifacts: SwarmV2Artifact[]
  hasMoreMessages: boolean
  draft: string
  onDraftChange: (value: string) => void
  attachments: ComposerAttachmentItem[]
  onAttachmentsChange: Dispatch<SetStateAction<ComposerAttachmentItem[]>>
  replyTarget: SwarmV2ReplyTarget | null
  onReplyTargetChange: (target: SwarmV2ReplyTarget | null) => void
  draftFocusNonce: number
  memberFilterId: string | null
  onClearMemberFilter: () => void
  onOpenMemberPane: (memberId: string) => void
  onSelectArtifact: (artifact: SwarmV2Artifact) => void
  onOpenFile?: (path: string, projectDir: string) => void
  onSendMessage: (req: SendSwarmV2MessageRequest) => Promise<SwarmV2Message>
  onLoadEarlier: () => Promise<void>
  jumpToMessage?: { id: number; nonce: number } | null
  onBack?: () => void
  headerActions?: ReactNode
}

function renderPlainWithMentions(body: string, mentionTargets: Set<string>): ReactNode {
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
    const known = handle === 'all'
      || handle === 'human'
      || handle === 'main'
      || handle === '人类'
      || handle === '所有人'
      || mentionTargets.has(handle)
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

export default function SwarmV2GroupChat({
  swarmId,
  projectDir,
  members,
  memberById,
  messages,
  artifacts,
  hasMoreMessages,
  draft,
  onDraftChange,
  attachments,
  onAttachmentsChange,
  replyTarget,
  onReplyTargetChange,
  draftFocusNonce,
  memberFilterId,
  onClearMemberFilter,
  onOpenMemberPane,
  onSelectArtifact,
  onOpenFile,
  onSendMessage,
  onLoadEarlier,
  jumpToMessage,
  onBack,
  headerActions,
}: Props) {
  const { t, locale } = useI18n()
  const { phone } = useLayout()
  const nodeId = useCurrentNodeId()
  const sectionRef = useRef<HTMLDivElement>(null)
  const scrollRef = useRef<HTMLDivElement>(null)
  const mountedRef = useRef(true)
  const copiedTimerRef = useRef<number | null>(null)
  const flashTimerRef = useRef<number | null>(null)
  const jumpRafRef = useRef<number | null>(null)

  const [filter, setFilter] = useState<SwarmV2ChatFilter>('all')
  const [sendMode, setSendMode] = useState<'group' | 'direct'>('group')
  const [directTargetId, setDirectTargetId] = useState('')
  const [sending, setSending] = useState(false)
  const [earlierBusy, setEarlierBusy] = useState(false)
  const [error, setError] = useState('')
  const [copiedId, setCopiedId] = useState<number | null>(null)
  const [flashMessageId, setFlashMessageId] = useState<number | null>(null)
  const [expandedDirectIds, setExpandedDirectIds] = useState<Record<number, boolean>>({})
  const [expandedSystemIds, setExpandedSystemIds] = useState<Record<number, boolean>>({})

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      if (copiedTimerRef.current !== null) window.clearTimeout(copiedTimerRef.current)
      if (flashTimerRef.current !== null) window.clearTimeout(flashTimerRef.current)
      if (jumpRafRef.current !== null) window.cancelAnimationFrame(jumpRafRef.current)
    }
  }, [])

  useEffect(() => {
    if (!draftFocusNonce) return
    const textarea = sectionRef.current?.querySelector<HTMLTextAreaElement>('textarea')
    if (textarea) {
      textarea.focus()
      const end = textarea.value.length
      textarea.setSelectionRange(end, end)
    }
  }, [draftFocusNonce])

  const scrollToAndFlash = useCallback((messageId: number) => {
    if (!mountedRef.current || !messageId) return
    const el = sectionRef.current?.querySelector<HTMLElement>(`[data-msg-id="${messageId}"]`)
    if (el) {
      el.scrollIntoView?.({ behavior: 'smooth', block: 'center' })
      setFlashMessageId(messageId)
      if (flashTimerRef.current !== null) window.clearTimeout(flashTimerRef.current)
      flashTimerRef.current = window.setTimeout(() => {
        flashTimerRef.current = null
        if (mountedRef.current) setFlashMessageId(null)
      }, 1800)
    }
  }, [])

  useEffect(() => {
    if (!jumpToMessage?.id) return
    setFilter('all')
    const id = jumpToMessage.id
    if (jumpRafRef.current !== null) window.cancelAnimationFrame(jumpRafRef.current)
    const rafId = window.requestAnimationFrame(() => {
      jumpRafRef.current = null
      scrollToAndFlash(id)
    })
    jumpRafRef.current = rafId
    return () => {
      window.cancelAnimationFrame(rafId)
      if (jumpRafRef.current === rafId) jumpRafRef.current = null
    }
  }, [jumpToMessage, scrollToAndFlash])

  const onlineCount = useMemo(
    () => members.filter(m => m.state !== 'offline').length,
    [members],
  )

  const workingMembers = useMemo(
    () => members.filter(m => m.state === 'working'),
    [members],
  )

  const mentionTargets = useMemo(() => {
    const set = new Set<string>()
    for (const m of members) set.add(m.name.toLowerCase())
    return set
  }, [members])

  const mentionCandidates = useMemo<ComposerMentionCandidate[]>(() => {
    const items: ComposerMentionCandidate[] = [
      {
        id: 'special-all',
        name: t('swarm.v2.mentionAll'),
        handle: 'all',
        hint: t('swarm.chat.mentionAllHint'),
        isSpecial: true,
      },
      {
        id: 'special-human',
        name: t('swarm.v2.mentionHuman'),
        handle: 'human',
        hint: t('swarm.v2.you'),
        isSpecial: true,
      },
    ]
    for (const member of members) {
      items.push({
        id: member.id,
        name: member.name,
        handle: member.name,
        executor: member.executor,
        state: member.state,
        hint: `${member.role === 'main' ? t('swarm.v2.role.main') : t('swarm.v2.role.member')} · ${t(`swarm.v2.state.${member.state}`)}`,
      })
    }
    return items
  }, [members, t])

  const effectiveDirectTargetId = useMemo(() => {
    if (directTargetId && members.some(m => m.id === directTargetId)) return directTargetId
    return members[0]?.id || ''
  }, [directTargetId, members])

  const matchedArtifactsByMessage = useMemo(() => {
    const map = new Map<number, SwarmV2Artifact[]>()
    for (const msg of messages) {
      const matched = matchArtifactsForMessage(msg, artifacts)
      if (matched.length > 0) map.set(msg.id, matched)
    }
    return map
  }, [messages, artifacts])

  const dmCount = useMemo(
    () => messages.filter(isDirectRelayMessage).length,
    [messages],
  )

  const filteredMessages = useMemo(() => {
    return messages.filter(msg => {
      if (memberFilterId) {
        const matchesAuthor = msg.authorMemberId === memberFilterId
        const matchesRecipient = msg.recipientMemberId === memberFilterId
        const matchesMention = msg.mentions.includes(memberFilterId)
        if (!matchesAuthor && !matchesRecipient && !matchesMention) return false
      }
      if (filter === 'group') return !isDirectRelayMessage(msg)
      if (filter === 'direct') return isDirectRelayMessage(msg)
      if (filter === 'artifacts') return (matchedArtifactsByMessage.get(msg.id)?.length || 0) > 0
      return true
    })
  }, [messages, memberFilterId, filter, matchedArtifactsByMessage])

  const unmatchedArtifacts = useMemo(() => {
    if (filter !== 'artifacts') return []
    const matchedIds = new Set<string>()
    for (const list of matchedArtifactsByMessage.values()) {
      for (const item of list) matchedIds.add(item.id)
    }
    return artifacts.filter(item => {
      if (matchedIds.has(item.id)) return false
      if (memberFilterId && item.memberId !== memberFilterId) return false
      return true
    })
  }, [filter, artifacts, matchedArtifactsByMessage, memberFilterId])

  const activeMemberFilter = memberFilterId ? memberById.get(memberFilterId) || null : null

  const insertMention = (handle: string) => {
    const spacer = draft && !/\s$/.test(draft) ? ' ' : ''
    onDraftChange(`${draft}${spacer}@${handle} `)
  }

  const handleLoadEarlier = async () => {
    if (earlierBusy) return
    setEarlierBusy(true)
    setError('')
    try {
      await onLoadEarlier()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.loadEarlierFailed', { reason }))
    } finally {
      setEarlierBusy(false)
    }
  }

  const handleSend = async () => {
    const trimmed = draft.trim()
    const readyPaths = attachments
      .filter(item => !item.uploading && Boolean(item.path))
      .map(item => item.path)
    if ((!trimmed && readyPaths.length === 0) || sending) return

    const parts: string[] = []
    if (replyTarget) parts.push(formatReplyQuotePrefix(replyTarget).trimEnd())
    if (trimmed) parts.push(trimmed)
    if (readyPaths.length > 0) parts.push(atPaths(readyPaths).trim())
    const body = parts.join('\n\n')

    setSending(true)
    setError('')
    try {
      const req: SendSwarmV2MessageRequest = sendMode === 'direct' && effectiveDirectTargetId
        ? { body, recipientMemberId: effectiveDirectTargetId }
        : { body }
      await onSendMessage(req)
      onDraftChange('')
      onReplyTargetChange(null)
      onAttachmentsChange([])
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.sendFailed', { reason }))
    } finally {
      setSending(false)
    }
  }

  const handleCopy = async (messageId: number, text: string) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopiedId(messageId)
      if (copiedTimerRef.current !== null) window.clearTimeout(copiedTimerRef.current)
      copiedTimerRef.current = window.setTimeout(() => {
        copiedTimerRef.current = null
        if (mountedRef.current) setCopiedId(null)
      }, 1500)
    } catch {
      setError(t('common.copyFailed'))
    }
  }

  const handleMarkdownLinkClick = (href: string, event: React.MouseEvent<HTMLAnchorElement>) => {
    const matched = artifacts.find(item =>
      item.path === href
      || resolveSwarmArtifactPath(item.path, projectDir) === href,
    )
    if (matched) {
      event.preventDefault()
      onSelectArtifact(matched)
      return
    }
    if (href.startsWith('/') && onOpenFile) {
      event.preventDefault()
      const relative = toProjectRelativePath(href, projectDir)
      if (relative) onOpenFile(relative, projectDir)
    }
  }

  const renderArtifactCard = (artifact: SwarmV2Artifact) => (
    <button
      key={artifact.id}
      type="button"
      className="swarm-v2-inline-artifact"
      aria-label={t('swarm.v2.artifact.open', { path: artifact.path })}
      onClick={() => onSelectArtifact(artifact)}
    >
      <span className="swarm-v2-inline-artifact-icon" aria-hidden="true">
        <FileTextIcon size={15} />
      </span>
      <span className="swarm-v2-inline-artifact-body">
        <span className="swarm-v2-inline-artifact-path">{artifact.path}</span>
        {artifact.summary && (
          <span className="swarm-v2-inline-artifact-summary">{artifact.summary}</span>
        )}
      </span>
      <span className="swarm-v2-inline-artifact-meta">
        <span>{formatArtifactBytes(artifact.bytes)}</span>
        <OpenInIcon size={12} />
      </span>
    </button>
  )

  const composerModeSlot = (
    <div className="swarm-v2-composer-mode" role="group" aria-label={t('swarm.v2.chat.sendMode')}>
      <button
        type="button"
        className={`tt-pill${sendMode === 'group' ? ' on' : ''}`}
        aria-pressed={sendMode === 'group'}
        onClick={() => setSendMode('group')}
      >
        <span>{t('swarm.v2.groupChat')}</span>
      </button>
      <button
        type="button"
        className={`tt-pill${sendMode === 'direct' ? ' on ok' : ''}`}
        aria-pressed={sendMode === 'direct'}
        disabled={members.length === 0}
        onClick={() => setSendMode('direct')}
      >
        <span>{t('swarm.v2.member.modeDirect')}</span>
      </button>
      {sendMode === 'direct' && members.length > 0 && (
        <label className="tt-pill sel swarm-v2-direct-picker">
          <span className="swarm-v2-direct-picker-label">
            {memberById.get(effectiveDirectTargetId)?.name || ''}
          </span>
          <ChevronDown size={12} />
          <select
            className="swarm-v2-direct-native"
            aria-label={t('swarm.v2.chat.directTarget')}
            value={effectiveDirectTargetId}
            onChange={event => setDirectTargetId(event.target.value)}
          >
            {members.map(member => (
              <option key={member.id} value={member.id}>
                {member.name}
              </option>
            ))}
          </select>
        </label>
      )}
    </div>
  )

  const placeholderText = sendMode === 'direct' && effectiveDirectTargetId
    ? t('swarm.v2.member.directPlaceholder', {
      name: memberById.get(effectiveDirectTargetId)?.name || '',
    })
    : t('swarm.v2.groupPlaceholder')

  return (
    <div ref={sectionRef} className="swarm-v2-chat-column">
      <header className="swarm-v2-header">
        <div className="swarm-v2-header-left">
          {phone && onBack && (
            <BackButton label={t('common.back')} onClick={onBack} />
          )}
          <HashIcon size={15} />
          <h3 className="swarm-v2-header-title">{t('swarm.v2.groupChat')}</h3>
          <span className="swarm-v2-header-sub">
            {t('swarm.v2.groupChatSubtitle', { count: members.length, online: onlineCount })}
          </span>
        </div>
        <div className="swarm-v2-header-actions">
          {headerActions}
        </div>
      </header>

      <div className="swarm-v2-filter-strip">
        <div className="swarm-v2-filter-tabs" role="tablist" aria-label={t('swarm.v2.chat.filterLabel')}>
          <button
            type="button"
            role="tab"
            className="swarm-v2-filter-pill"
            aria-selected={filter === 'all'}
            onClick={() => setFilter('all')}
          >
            {t('swarm.v2.chat.filterAll')}
          </button>
          <button
            type="button"
            role="tab"
            className="swarm-v2-filter-pill"
            aria-selected={filter === 'group'}
            onClick={() => setFilter('group')}
          >
            {t('swarm.v2.chat.filterGroup')}
          </button>
          <button
            type="button"
            role="tab"
            className="swarm-v2-filter-pill"
            aria-selected={filter === 'direct'}
            onClick={() => setFilter('direct')}
          >
            <span>{t('swarm.v2.chat.filterDirect')}</span>
            {dmCount > 0 && <span className="swarm-v2-filter-count">{dmCount}</span>}
          </button>
          <button
            type="button"
            role="tab"
            className="swarm-v2-filter-pill"
            aria-selected={filter === 'artifacts'}
            onClick={() => setFilter('artifacts')}
          >
            <span>{t('swarm.v2.chat.filterArtifacts')}</span>
            {artifacts.length > 0 && <span className="swarm-v2-filter-count">{artifacts.length}</span>}
          </button>
        </div>

        {activeMemberFilter && (
          <div className="swarm-v2-member-filter-chip" role="status">
            <span className="swarm-v2-dot" data-state={activeMemberFilter.state} aria-hidden="true" />
            <span>{t('swarm.v2.chat.filteringMember', { name: activeMemberFilter.name })}</span>
            <button
              type="button"
              className="tt-act"
              onClick={() => onOpenMemberPane(activeMemberFilter.id)}
            >
              {t('swarm.v2.chat.openMember')}
            </button>
            <button
              type="button"
              className="tt-act ico"
              aria-label={t('swarm.v2.chat.clearMemberFilter')}
              onClick={onClearMemberFilter}
            >
              <CloseIcon size={12} />
            </button>
          </div>
        )}
      </div>

      <div ref={scrollRef} className="swarm-v2-chat-scroll">
        {hasMoreMessages && (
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

        {filteredMessages.length === 0 && unmatchedArtifacts.length === 0 ? (
          <p className="swarm-v2-empty">
            {filter === 'all' && !memberFilterId
              ? t('swarm.v2.groupEmpty')
              : t('swarm.v2.chat.filterEmpty')}
          </p>
        ) : (
          <ol className="swarm-v2-msg-list">
            {filteredMessages.map(msg => {
              const isFlash = flashMessageId === msg.id

              if (isCompactSystemMessage(msg)) {
                const expanded = Boolean(expandedSystemIds[msg.id])
                const longLine = msg.body.length > 90 || msg.body.includes('\n')
                return (
                  <li
                    key={msg.id}
                    data-msg-id={msg.id}
                    className={`swarm-v2-system-line${isFlash ? ' is-flash' : ''}`}
                    data-kind={msg.kind}
                  >
                    <button
                      type="button"
                      className="swarm-v2-system-pill"
                      aria-expanded={longLine ? expanded : undefined}
                      onClick={() => {
                        if (longLine) {
                          setExpandedSystemIds(prev => ({ ...prev, [msg.id]: !prev[msg.id] }))
                        }
                      }}
                    >
                      <span className={`swarm-v2-badge${msg.kind === 'tick' ? ' warn' : ''}`}>
                        {t(`swarm.v2.kind.${msg.kind}`)}
                      </span>
                      <span className={`swarm-v2-system-text${expanded ? ' is-expanded' : ''}`}>
                        {msg.body}
                      </span>
                      <Timestamp value={msg.createdMs} />
                    </button>
                  </li>
                )
              }

              const authorMember = msg.authorMemberId ? memberById.get(msg.authorMemberId) : null
              const authorLabel = msg.authorKind === 'human'
                ? t('swarm.v2.you')
                : authorMember?.name || msg.authorName || t('swarm.v2.system')
              const parsed = parseSwarmV2Reply(msg.body)
              const rich = hasRichMarkdown(parsed.content)
              const matchedArtifacts = matchedArtifactsByMessage.get(msg.id) || []

              if (isDirectRelayMessage(msg)) {
                const recipientMember = msg.recipientMemberId ? memberById.get(msg.recipientMemberId) : null
                const recipientLabel = recipientMember?.name || msg.recipientMemberId || t('swarm.v2.system')
                const expanded = expandedDirectIds[msg.id] !== false
                return (
                  <li
                    key={msg.id}
                    data-msg-id={msg.id}
                    className={`swarm-v2-msg swarm-v2-msg-direct${isFlash ? ' is-flash' : ''}`}
                    data-author={msg.authorKind}
                  >
                    <div className="swarm-v2-dm-card">
                      <button
                        type="button"
                        className="swarm-v2-dm-head"
                        aria-expanded={expanded}
                        onClick={() => setExpandedDirectIds(prev => ({ ...prev, [msg.id]: !expanded }))}
                      >
                        <Disclosure open={expanded} size={12} />
                        <span className="swarm-v2-badge ok">{t('swarm.v2.chat.directRelayBadge')}</span>
                        <span className="swarm-v2-dm-route">
                          <span>{authorLabel}</span>
                          <ArrowRight size={12} />
                          <span>{recipientLabel}</span>
                        </span>
                        <span className="swarm-v2-dm-time">
                          <Timestamp value={msg.createdMs} />
                        </span>
                      </button>
                      {expanded && (
                        <div className="swarm-v2-dm-body">
                          {parsed.quote && (
                            <button
                              type="button"
                              className="swarm-v2-quote-strip"
                              onClick={() => scrollToAndFlash(parsed.quote!.messageId)}
                            >
                              <ReplyIcon size={12} />
                              <strong>{parsed.quote.authorName}</strong>
                              <span>{parsed.quote.excerpt}</span>
                            </button>
                          )}
                          <div className="swarm-v2-prose">
                            {rich ? (
                              <Markdown onLinkClick={handleMarkdownLinkClick}>{parsed.content}</Markdown>
                            ) : (
                              <p className="swarm-v2-msg-body">
                                {renderPlainWithMentions(parsed.content, mentionTargets)}
                              </p>
                            )}
                          </div>
                          {matchedArtifacts.length > 0 && (
                            <div className="swarm-v2-inline-artifacts">
                              {matchedArtifacts.map(renderArtifactCard)}
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  </li>
                )
              }

              const logoKind = authorMember && isAgentKind(authorMember.executor)
                ? authorMember.executor
                : 'native'
              const frameworkLabel = authorMember
                ? (authorMember.executor === 'claude' ? 'Claude Code' : agentName(authorMember.executor))
                : ''
              const modelLabel = authorMember ? (shortModelName(authorMember.model) || authorMember.model) : ''

              return (
                <li
                  key={msg.id}
                  data-msg-id={msg.id}
                  className={`swarm-v2-msg${isFlash ? ' is-flash' : ''}`}
                  data-author={msg.authorKind}
                >
                  <div className="swarm-v2-msg-head">
                    <span
                      className="swarm-v2-avatar"
                      data-role={msg.authorKind === 'human' ? 'human' : authorMember?.role || 'member'}
                      aria-hidden="true"
                    >
                      {memberInitial(authorLabel)}
                    </span>
                    <span className="swarm-v2-msg-author">{authorLabel}</span>
                    {authorMember?.role === 'main' && (
                      <span className="swarm-v2-badge accent">{t('swarm.v2.role.main')}</span>
                    )}
                    {authorMember && (
                      <span className="swarm-v2-msg-runtime">
                        <span className="tt-agentmark" aria-hidden="true">
                          <AgentLogo kind={logoKind} size={12} />
                        </span>
                        <span>{modelLabel ? `${frameworkLabel} · ${modelLabel}` : frameworkLabel}</span>
                      </span>
                    )}
                    <Timestamp value={msg.createdMs} />
                  </div>

                  <div className="swarm-v2-msg-content">
                    {parsed.quote && (
                      <button
                        type="button"
                        className="swarm-v2-quote-strip"
                        onClick={() => scrollToAndFlash(parsed.quote!.messageId)}
                      >
                        <ReplyIcon size={12} />
                        <strong>{parsed.quote.authorName}</strong>
                        <span>{parsed.quote.excerpt}</span>
                      </button>
                    )}

                    <div className="swarm-v2-prose">
                      {rich ? (
                        <Markdown onLinkClick={handleMarkdownLinkClick}>{parsed.content}</Markdown>
                      ) : (
                        <p className="swarm-v2-msg-body">
                          {renderPlainWithMentions(parsed.content, mentionTargets)}
                        </p>
                      )}
                    </div>

                    {matchedArtifacts.length > 0 && (
                      <div className="swarm-v2-inline-artifacts">
                        {matchedArtifacts.map(renderArtifactCard)}
                      </div>
                    )}

                    <div className="swarm-v2-msg-actions" role="toolbar" aria-label={t('swarm.chat.messageActions')}>
                      <button
                        type="button"
                        className="tt-act swarm-v2-msg-act"
                        onClick={() => {
                          onReplyTargetChange({
                            messageId: msg.id,
                            authorName: authorLabel,
                            excerpt: parsed.content.slice(0, 120),
                          })
                          sectionRef.current?.querySelector<HTMLTextAreaElement>('textarea')?.focus()
                        }}
                      >
                        <ReplyIcon size={12} />
                        <span>{t('swarm.v2.chat.replyAction')}</span>
                      </button>
                      {authorMember && (
                        <button
                          type="button"
                          className="tt-act swarm-v2-msg-act"
                          onClick={() => insertMention(authorMember.name)}
                        >
                          <AtSignIcon size={12} />
                          <span>{t('swarm.chat.mentionMember')}</span>
                        </button>
                      )}
                      <button
                        type="button"
                        className="tt-act swarm-v2-msg-act"
                        onClick={() => void handleCopy(msg.id, parsed.content)}
                      >
                        {copiedId === msg.id ? <CheckIcon size={12} /> : <CopyIcon size={12} />}
                        <span>{t(copiedId === msg.id ? 'common.copied' : 'common.copy')}</span>
                      </button>
                    </div>
                  </div>
                </li>
              )
            })}

            {unmatchedArtifacts.map(artifact => (
              <li key={`art-${artifact.id}`} className="swarm-v2-msg" data-author="member">
                <div className="swarm-v2-msg-head">
                  <span className="swarm-v2-avatar" data-role="member" aria-hidden="true">
                    {memberInitial(artifact.memberName || artifactBaseName(artifact.path))}
                  </span>
                  <span className="swarm-v2-msg-author">{artifact.memberName || t('swarm.v2.system')}</span>
                  <span className="swarm-v2-badge swarm">{t('swarm.v2.drawer.artifacts')}</span>
                  <Timestamp value={artifact.createdMs} />
                </div>
                <div className="swarm-v2-msg-content">
                  {renderArtifactCard(artifact)}
                </div>
              </li>
            ))}
          </ol>
        )}
      </div>

      {workingMembers.length > 0 && (
        <div className="swarm-v2-typing-bar" role="status">
          <span className="swarm-v2-dot" data-state="working" aria-hidden="true" />
          <span>
            {t('swarm.chat.membersWorking', {
              names: typeof Intl !== 'undefined' && 'ListFormat' in Intl
                ? new Intl.ListFormat(locale, { style: 'short', type: 'conjunction' }).format(
                  workingMembers.map(item => item.name),
                )
                : workingMembers.map(item => item.name).join(', '),
            })}
          </span>
        </div>
      )}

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
          {members.map(member => (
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

        {error && <p className="swarm-v2-composer-error" role="alert">{error}</p>}

        <ConversationComposer
          value={draft}
          onChange={onDraftChange}
          label={placeholderText}
          placeholder={placeholderText}
          showModelPicker={false}
          mentions={mentionCandidates}
          modeSlot={composerModeSlot}
          fileUpload={{
            directory: projectDir || '/tmp',
            imageDirectory: projectDir || '/tmp',
            items: attachments,
            onItemsChange: onAttachmentsChange,
            onError: setError,
          }}
          voiceConfig={{
            scope: `swarm-v2:${swarmId}:group:${nodeId || 'local'}`,
            hotkey: true,
            accent: 'var(--accent)',
          }}
          header={replyTarget ? (
            <div className="swarm-v2-reply-banner" role="status">
              <ReplyIcon size={13} />
              <span className="swarm-v2-reply-banner-text">
                <strong>{t('swarm.chat.replyingToAuthor', { name: replyTarget.authorName })}</strong>
                <span>{replyTarget.excerpt}</span>
              </span>
              <button
                type="button"
                className="tt-act ico"
                aria-label={t('common.cancel')}
                onClick={() => onReplyTargetChange(null)}
              >
                <CloseIcon size={12} />
              </button>
            </div>
          ) : undefined}
          send={{
            label: t('swarm.v2.send'),
            pending: sending,
            onClick: () => { void handleSend() },
          }}
        />
      </div>
    </div>
  )
}
