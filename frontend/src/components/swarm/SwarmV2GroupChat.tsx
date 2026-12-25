import {
  Fragment,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type Dispatch,
  type ReactNode,
  type SetStateAction,
} from 'react'
import { isAgentKind } from '../../agent-kind'
import { atPaths } from '../../agent-paths'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import {
  AgentLogo,
  ArrowRight,
  CheckIcon,
  ChevronRight,
  CloseIcon,
  CopyIcon,
  FileTextIcon,
  HashIcon,
  ImageIcon,
  PlayIcon,
  ReplyIcon,
  UserIcon,
} from '../../icons'
import BackButton from '../BackButton'
import ConversationComposer, {
  type ComposerAttachmentItem,
  type ComposerMentionCandidate,
} from '../chat/ConversationComposer'
import { useCurrentNodeId } from '../cluster/node-url'
import Markdown from '../markdown/Markdown'
import Timestamp from '../Timestamp'
import {
  isImageArtifactPath,
  type ArtifactAcceptanceRecord,
} from './swarm-v2-acceptance'
import type {
  SendSwarmV2MessageRequest,
  SwarmV2Artifact,
  SwarmV2Member,
  SwarmV2Message,
} from './swarm-api'
import {
  artifactBaseName,
  formatReplyQuotePrefix,
  formatSwarmMarkdownForDisplay,
  hasRichMarkdown,
  isDirectRelayMessage,
  matchArtifactsForMessage,
  normalizeSwarmMessageBody,
  parseSwarmV2Reply,
  resolveSwarmArtifactPath,
  stripInlineMarkdown,
  toProjectRelativePath,
  type SwarmV2ReplyTarget,
} from './swarm-v2-message-format'
import { formatMemberRuntimeLabel } from './swarm-v2-models'

export type SwarmV2ChatFilter = 'all' | 'dm' | 'artifacts'

type Props = {
  swarmId: string
  projectDir: string
  teamPaused: boolean
  pauseBusy?: boolean
  onResumeTeam: () => Promise<void> | void
  members: SwarmV2Member[]
  memberById: Map<string, SwarmV2Member>
  messages: SwarmV2Message[]
  auditMessages: SwarmV2Message[]
  auditLoading?: boolean
  onLoadAuditMessages: () => Promise<SwarmV2Message[]>
  artifacts: SwarmV2Artifact[]
  acceptanceById: Map<string, ArtifactAcceptanceRecord>
  modelTitleLookup: Map<string, string>
  filter: SwarmV2ChatFilter
  onFilterChange: (next: SwarmV2ChatFilter) => void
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
  teamPaused,
  pauseBusy = false,
  onResumeTeam,
  members,
  memberById,
  messages,
  auditMessages,
  auditLoading = false,
  onLoadAuditMessages,
  artifacts,
  acceptanceById,
  modelTitleLookup,
  filter,
  onFilterChange,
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
  const streamInnerRef = useRef<HTMLDivElement>(null)
  const mountedRef = useRef(true)
  const scrollStorageKey = `roami.swarm.v2.scroll:${nodeId || 'local'}:${swarmId}:${filter}`
  const atBottomRef = useRef(true)
  const pendingRestoreTopRef = useRef<number | null>(null)
  const initializedScrollKeyRef = useRef('')
  const programmaticScrollTopRef = useRef<number | null>(null)
  const copiedTimerRef = useRef<number | null>(null)
  const flashTimerRef = useRef<number | null>(null)
  const jumpRafRef = useRef<number | null>(null)

  const [sending, setSending] = useState(false)
  const [earlierBusy, setEarlierBusy] = useState(false)
  const [error, setError] = useState('')
  const [copiedId, setCopiedId] = useState<number | null>(null)
  const [flashMessageId, setFlashMessageId] = useState<number | null>(null)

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
    if (filter === 'dm') {
      void onLoadAuditMessages()
    }
  }, [filter, onLoadAuditMessages])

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
      atBottomRef.current = false
      pendingRestoreTopRef.current = null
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
        name: t('swarm.v2.mentionAllLabel'),
        handle: 'all',
        hint: t('swarm.chat.mentionAllHint'),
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
        hint: member.state === 'offline'
          ? t('swarm.v2.mentionOfflineWake')
          : t(`swarm.v2.state.${member.state}`),
      })
    }
    return items
  }, [members, t])

  // Merge auditMessages + any direct/tick/cron messages already present in snapshot messages
  const combinedAuditMessages = useMemo(() => {
    const map = new Map<number, SwarmV2Message>()
    for (const msg of messages) {
      if (isDirectRelayMessage(msg) || msg.kind === 'tick' || msg.kind === 'cron') {
        map.set(msg.id, msg)
      }
    }
    for (const msg of auditMessages) {
      map.set(msg.id, msg)
    }
    return [...map.values()].sort((a, b) => a.id - b.id)
  }, [messages, auditMessages])

  const groupOnlyMessages = useMemo(
    () => messages.filter(msg => !isDirectRelayMessage(msg) && msg.kind !== 'tick' && msg.kind !== 'cron'),
    [messages],
  )

  const matchedArtifactsByMessage = useMemo(() => {
    const map = new Map<number, SwarmV2Artifact[]>()
    for (const msg of groupOnlyMessages) {
      const matched = matchArtifactsForMessage(msg, artifacts)
      if (matched.length > 0) map.set(msg.id, matched)
    }
    return map
  }, [groupOnlyMessages, artifacts])

  const filteredMessages = useMemo(() => {
    const source = filter === 'dm' ? combinedAuditMessages : groupOnlyMessages
    return source.filter(msg => {
      if (memberFilterId) {
        const matchesAuthor = msg.authorMemberId === memberFilterId
        const matchesRecipient = msg.recipientMemberId === memberFilterId
        const matchesMention = msg.mentions.includes(memberFilterId)
        if (!matchesAuthor && !matchesRecipient && !matchesMention) return false
      }
      if (filter === 'artifacts') {
        return (matchedArtifactsByMessage.get(msg.id)?.length || 0) > 0
      }
      return true
    })
  }, [filter, combinedAuditMessages, groupOnlyMessages, memberFilterId, matchedArtifactsByMessage])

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

  const saveGroupScroll = useCallback((top: number, atBottom: boolean) => {
    try {
      sessionStorage.setItem(scrollStorageKey, JSON.stringify({ top: Math.max(0, top), atBottom }))
    } catch {
      // Best-effort reading position cache.
    }
  }, [scrollStorageKey])

  const applyGroupScrollTop = useCallback((el: HTMLDivElement, top: number) => {
    el.scrollTop = top
    programmaticScrollTopRef.current = el.scrollTop
  }, [])

  const handleGroupScroll = useCallback(() => {
    const el = scrollRef.current
    if (!el || (el.clientHeight === 0 && el.scrollHeight === 0)) return
    if (programmaticScrollTopRef.current !== null) {
      const expected = programmaticScrollTopRef.current
      programmaticScrollTopRef.current = null
      if (Math.abs(el.scrollTop - expected) <= 1) return
    }
    pendingRestoreTopRef.current = null
    atBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80
    saveGroupScroll(el.scrollTop, atBottomRef.current)
  }, [saveGroupScroll])

  // 打开群聊或切换过滤时：若有上次离底浏览位置则恢复，否则自动滚到最底部，并在新消息到达时保持贴底。
  useLayoutEffect(() => {
    const el = scrollRef.current
    if (!el) return
    const keyChanged = initializedScrollKeyRef.current !== scrollStorageKey
    if (keyChanged) {
      initializedScrollKeyRef.current = scrollStorageKey
      let restoredAtBottom = true
      let restoredTop: number | null = null
      try {
        const raw = sessionStorage.getItem(scrollStorageKey)
        if (raw) {
          const parsed = JSON.parse(raw) as { top?: number; atBottom?: boolean }
          if (parsed && parsed.atBottom === false && typeof parsed.top === 'number' && parsed.top > 0) {
            restoredAtBottom = false
            restoredTop = parsed.top
          }
        }
      } catch { /* fallback to bottom */ }
      atBottomRef.current = restoredAtBottom
      pendingRestoreTopRef.current = restoredTop
    }
    if (filteredMessages.length === 0 && unmatchedArtifacts.length === 0) return
    if (jumpToMessage?.id) return
    if (atBottomRef.current) {
      applyGroupScrollTop(el, el.scrollHeight)
      if (typeof requestAnimationFrame === 'function') {
        const rafId = requestAnimationFrame(() => {
          if (scrollRef.current && atBottomRef.current) {
            applyGroupScrollTop(scrollRef.current, scrollRef.current.scrollHeight)
          }
        })
        return () => cancelAnimationFrame(rafId)
      }
    } else if (pendingRestoreTopRef.current !== null) {
      const targetTop = pendingRestoreTopRef.current
      applyGroupScrollTop(el, targetTop)
      if (el.clientHeight > 0 && el.scrollHeight >= targetTop + el.clientHeight) {
        pendingRestoreTopRef.current = null
      }
    }
  }, [scrollStorageKey, filteredMessages.length, unmatchedArtifacts.length, jumpToMessage?.id, applyGroupScrollTop])

  useLayoutEffect(() => {
    const box = scrollRef.current
    const inner = streamInnerRef.current
    if (!box || !inner || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => {
      if (box.clientHeight === 0) return
      if (atBottomRef.current) {
        applyGroupScrollTop(box, box.scrollHeight)
      } else if (pendingRestoreTopRef.current !== null) {
        const targetTop = pendingRestoreTopRef.current
        applyGroupScrollTop(box, targetTop)
        if (box.scrollHeight >= targetTop + box.clientHeight) {
          pendingRestoreTopRef.current = null
        }
      }
    })
    observer.observe(inner)
    observer.observe(box)
    return () => observer.disconnect()
  }, [applyGroupScrollTop])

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
      await onSendMessage({ body })
      atBottomRef.current = true
      pendingRestoreTopRef.current = null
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

  const renderArtifactCard = (artifact: SwarmV2Artifact) => {
    const acceptance = acceptanceById.get(artifact.id)
    const verified = Boolean(acceptance?.verified)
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

  const filterControls = (
    <div className="swarm-v2-filter-strip" role="tablist" aria-label={t('swarm.v2.chat.filterLabel')}>
      <button
        type="button"
        role="tab"
        className="swarm-v2-filter-btn"
        aria-selected={filter === 'all'}
        onClick={() => onFilterChange('all')}
      >
        <span>{t('swarm.v2.chat.filterAll')}</span>
      </button>
      <button
        type="button"
        role="tab"
        className="swarm-v2-filter-btn"
        aria-selected={filter === 'dm'}
        onClick={() => onFilterChange('dm')}
      >
        <span>{t('swarm.v2.chat.filterMemberDM')}</span>
        {combinedAuditMessages.length > 0 && (
          <span className="swarm-v2-filter-count">{combinedAuditMessages.length}</span>
        )}
      </button>
      <button
        type="button"
        role="tab"
        className="swarm-v2-filter-btn"
        aria-selected={filter === 'artifacts'}
        onClick={() => onFilterChange('artifacts')}
      >
        <span>{t('swarm.v2.chat.filterArtifacts')}</span>
        {artifacts.length > 0 && (
          <span className="swarm-v2-filter-count">{artifacts.length}</span>
        )}
      </button>
    </div>
  )

  const placeholderText = teamPaused
    ? t('swarm.v2.pausedComposerPlaceholder')
    : t('swarm.v2.groupPlaceholder')

  return (
    <div ref={sectionRef} className="swarm-v2-chat-column">
      {!phone && (
        <header className="swarm-v2-header">
          <div className="swarm-v2-header-left">
            {onBack && <BackButton label={t('common.back')} onClick={onBack} />}
            <HashIcon size={16} />
            <h3 className="swarm-v2-header-title">{t('swarm.v2.groupChat')}</h3>
            <span className="swarm-v2-header-sub">
              {t('swarm.v2.groupChatWorkingMeta', { count: members.length, working: workingMembers.length })}
            </span>
          </div>
          <div className="swarm-v2-header-actions">
            {filterControls}
            {headerActions}
          </div>
        </header>
      )}

      {phone && (
        <div className="swarm-v2-phone-filter-bar">
          {filterControls}
        </div>
      )}

      {activeMemberFilter && (
        <div className="swarm-v2-sub-bar">
          <div className="swarm-v2-stream-inner swarm-v2-member-filter-chip" role="status">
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
              className="tt-act ico ghost"
              aria-label={t('swarm.v2.chat.clearMemberFilter')}
              onClick={onClearMemberFilter}
            >
              <CloseIcon size={12} />
            </button>
          </div>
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

      <div ref={scrollRef} className="swarm-v2-chat-scroll" onScroll={handleGroupScroll}>
        <div ref={streamInnerRef} className="swarm-v2-stream-inner">
          {filter === 'dm' && (
            <div className="swarm-v2-day-divider">{t('swarm.v2.chat.dmAuditDivider')}</div>
          )}

          {filter !== 'dm' && hasMoreMessages && (
            <div className="swarm-v2-load-more">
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

          {filter === 'dm' && auditLoading && filteredMessages.length === 0 ? (
            <p className="swarm-v2-empty" role="status">{t('swarm.v2.chat.dmAuditLoading')}</p>
          ) : filteredMessages.length === 0 && unmatchedArtifacts.length === 0 ? (
            <p className="swarm-v2-empty">
              {filter === 'dm'
                ? t('swarm.v2.chat.dmAuditEmpty')
                : filter === 'all' && !memberFilterId
                  ? t('swarm.v2.groupEmpty')
                  : t('swarm.v2.chat.filterEmpty')}
            </p>
          ) : (
            <ol className="swarm-v2-msg-list">
              {filteredMessages.map(msg => {
                const isFlash = flashMessageId === msg.id

                if (msg.kind === 'system' || msg.authorKind === 'system') {
                  return (
                    <li
                      key={msg.id}
                      data-msg-id={msg.id}
                      className={`swarm-v2-msg-system${isFlash ? ' is-flash' : ''}`}
                      role="status"
                    >
                      <span>{stripInlineMarkdown(msg.body)}</span>
                      <Timestamp value={msg.createdMs} />
                    </li>
                  )
                }

                const authorMember = msg.authorMemberId ? memberById.get(msg.authorMemberId) : null
                const authorLabel = msg.authorKind === 'human'
                  ? t('swarm.v2.you')
                  : authorMember?.name || msg.authorName || t('swarm.v2.system')
                const parsed = parseSwarmV2Reply(normalizeSwarmMessageBody(msg.body))
                const content = normalizeSwarmMessageBody(parsed.content)
                const rich = hasRichMarkdown(content)
                const matchedArtifacts = matchedArtifactsByMessage.get(msg.id) || []

                if (msg.authorKind === 'human') {
                  const recipientMember = msg.recipientMemberId ? memberById.get(msg.recipientMemberId) : null
                  return (
                    <li
                      key={msg.id}
                      data-msg-id={msg.id}
                      className={`swarm-v2-msg${isFlash ? ' is-flash' : ''}`}
                      data-author="human"
                    >
                      {!phone && (
                        <span className="swarm-v2-av sm human" aria-hidden="true">
                          <UserIcon size={14} />
                        </span>
                      )}
                      <div className="swarm-v2-msg-main">
                        <div className="swarm-v2-msg-head">
                          <div className="swarm-v2-msg-meta">
                            {phone && (
                              <span className="swarm-v2-av inline human" aria-hidden="true">
                                <UserIcon size={11} />
                              </span>
                            )}
                            <span className="swarm-v2-msg-author">{authorLabel}</span>
                            {recipientMember && (
                              <span className="swarm-v2-dm-route-tag">
                                <span>{t('swarm.v2.chat.dmTag')}</span>
                                <ArrowRight size={10} />
                                <span>{recipientMember.name}</span>
                              </span>
                            )}
                            <span className="swarm-v2-msg-time"><Timestamp value={msg.createdMs} /></span>
                          </div>
                          <span className="swarm-v2-msg-hover-acts">
                            {filter !== 'dm' && (
                              <button
                                type="button"
                                className="swarm-v2-msg-ico-btn"
                                aria-label={t('swarm.v2.chat.replyAction')}
                                onClick={() => {
                                  onReplyTargetChange({
                                    messageId: msg.id,
                                    authorName: authorLabel,
                                    excerpt: stripInlineMarkdown(content).slice(0, 120),
                                  })
                                  sectionRef.current?.querySelector<HTMLTextAreaElement>('textarea')?.focus()
                                }}
                              >
                                <ReplyIcon size={13} />
                              </button>
                            )}
                            <button
                              type="button"
                              className="swarm-v2-msg-ico-btn"
                              aria-label={t(copiedId === msg.id ? 'common.copied' : 'common.copy')}
                              onClick={() => void handleCopy(msg.id, content)}
                            >
                              {copiedId === msg.id ? <CheckIcon size={13} /> : <CopyIcon size={13} />}
                            </button>
                          </span>
                        </div>
                        {parsed.quote && (
                          <button
                            type="button"
                            className="swarm-v2-quote-strip"
                            onClick={() => scrollToAndFlash(parsed.quote!.messageId)}
                          >
                            <ReplyIcon size={12} />
                            <strong>{parsed.quote.authorName}</strong>
                            <span>{stripInlineMarkdown(parsed.quote.excerpt)}</span>
                          </button>
                        )}
                        <div className="swarm-v2-human-bubble">
                          {rich ? (
                            <Markdown onLinkClick={handleMarkdownLinkClick}>
                              {formatSwarmMarkdownForDisplay(content)}
                            </Markdown>
                          ) : (
                            <p className="swarm-v2-msg-plain">{renderPlainWithMentions(content, mentionTargets)}</p>
                          )}
                        </div>
                      </div>
                    </li>
                  )
                }

                // Member message: prefer historical snapshot (authorExecutor / authorModel) over current member config!
                const hasSnapshot = Boolean(msg.authorExecutor || msg.authorModel)
                const effectiveExecutor = msg.authorExecutor || authorMember?.executor || ''
                const effectiveModel = hasSnapshot ? msg.authorModel : authorMember?.model
                const logoKind = effectiveExecutor && isAgentKind(effectiveExecutor) ? effectiveExecutor : 'native'
                const runtimeLabel = effectiveExecutor
                  ? formatMemberRuntimeLabel(effectiveExecutor, effectiveModel, modelTitleLookup)
                  : ''
                const recipientMember = msg.recipientMemberId ? memberById.get(msg.recipientMemberId) : null
                const isAuditRoute = filter === 'dm' || Boolean(recipientMember) || msg.kind === 'tick' || msg.kind === 'cron'

                return (
                  <li
                    key={msg.id}
                    data-msg-id={msg.id}
                    className={`swarm-v2-msg${isFlash ? ' is-flash' : ''}`}
                    data-author="member"
                  >
                    {!phone && (
                      <span
                        className="swarm-v2-av sm"
                        data-state={authorMember?.state || 'idle'}
                        aria-hidden="true"
                      >
                        <AgentLogo kind={logoKind} size={15} />
                      </span>
                    )}
                    <div className="swarm-v2-msg-main">
                      <div className="swarm-v2-msg-head">
                        <div className="swarm-v2-msg-meta">
                          {phone && (
                            <span
                              className="swarm-v2-av inline"
                              data-state={authorMember?.state || 'idle'}
                              aria-hidden="true"
                            >
                              <AgentLogo kind={logoKind} size={12} />
                            </span>
                          )}
                          <span className="swarm-v2-msg-author">{authorLabel}</span>
                          {authorMember?.role === 'main' && (
                            <span className="swarm-v2-role-tag">{t('swarm.v2.role.main')}</span>
                          )}
                          {isAuditRoute ? (
                            <span className={`swarm-v2-dm-route-tag${msg.kind === 'tick' || msg.kind === 'cron' ? ' is-warn' : ''}`}>
                              <span>
                                {msg.kind === 'tick'
                                  ? t('swarm.v2.stage.kind.tick')
                                  : msg.kind === 'cron'
                                    ? t('swarm.v2.kind.cron')
                                    : t('swarm.v2.chat.dmTag')}
                              </span>
                              {recipientMember && (
                                <>
                                  <ArrowRight size={10} />
                                  <span>{recipientMember.name}</span>
                                </>
                              )}
                            </span>
                          ) : null}
                          {runtimeLabel && (
                            <span className="swarm-v2-msg-runtime" title={runtimeLabel}>{runtimeLabel}</span>
                          )}
                          <span className="swarm-v2-msg-time"><Timestamp value={msg.createdMs} /></span>
                        </div>
                        <span className="swarm-v2-msg-hover-acts">
                          {filter !== 'dm' && (
                            <button
                              type="button"
                              className="swarm-v2-msg-ico-btn"
                              aria-label={t('swarm.v2.chat.replyAction')}
                              onClick={() => {
                                onReplyTargetChange({
                                  messageId: msg.id,
                                  authorName: authorLabel,
                                  excerpt: stripInlineMarkdown(content).slice(0, 120),
                                })
                                sectionRef.current?.querySelector<HTMLTextAreaElement>('textarea')?.focus()
                              }}
                            >
                              <ReplyIcon size={13} />
                            </button>
                          )}
                          <button
                            type="button"
                            className="swarm-v2-msg-ico-btn"
                            aria-label={t(copiedId === msg.id ? 'common.copied' : 'common.copy')}
                            onClick={() => void handleCopy(msg.id, content)}
                          >
                            {copiedId === msg.id ? <CheckIcon size={13} /> : <CopyIcon size={13} />}
                          </button>
                        </span>
                      </div>

                      {parsed.quote && (
                        <button
                          type="button"
                          className="swarm-v2-quote-strip"
                          onClick={() => scrollToAndFlash(parsed.quote!.messageId)}
                        >
                          <ReplyIcon size={12} />
                          <strong>{parsed.quote.authorName}</strong>
                          <span>{stripInlineMarkdown(parsed.quote.excerpt)}</span>
                        </button>
                      )}

                      <div className="swarm-v2-prose">
                        {rich ? (
                          <Markdown onLinkClick={handleMarkdownLinkClick}>
                            {formatSwarmMarkdownForDisplay(content)}
                          </Markdown>
                        ) : (
                          <p className="swarm-v2-msg-body swarm-v2-msg-plain">
                            {renderPlainWithMentions(content, mentionTargets)}
                          </p>
                        )}
                      </div>

                      {matchedArtifacts.length > 0 && (
                        <div className="swarm-v2-inline-artifacts">
                          {matchedArtifacts.map(renderArtifactCard)}
                        </div>
                      )}
                    </div>
                  </li>
                )
              })}

              {unmatchedArtifacts.map(artifact => {
                const authorMember = artifact.memberId ? memberById.get(artifact.memberId) : null
                const logoKind = authorMember && isAgentKind(authorMember.executor) ? authorMember.executor : 'native'
                return (
                  <li key={`art-${artifact.id}`} className="swarm-v2-msg" data-author="member">
                    {!phone && (
                      <span className="swarm-v2-av sm" data-state={authorMember?.state || 'idle'} aria-hidden="true">
                        <AgentLogo kind={logoKind} size={15} />
                      </span>
                    )}
                    <div className="swarm-v2-msg-main">
                      <div className="swarm-v2-msg-head">
                        {phone && (
                          <span className="swarm-v2-av inline" data-state={authorMember?.state || 'idle'} aria-hidden="true">
                            <AgentLogo kind={logoKind} size={12} />
                          </span>
                        )}
                        <span className="swarm-v2-msg-author">{artifact.memberName || t('swarm.v2.system')}</span>
                        <span className="swarm-v2-msg-time"><Timestamp value={artifact.createdMs} /></span>
                      </div>
                      <div className="swarm-v2-inline-artifacts">
                        {renderArtifactCard(artifact)}
                      </div>
                    </div>
                  </li>
                )
              })}
            </ol>
          )}

          {filter !== 'dm' && !teamPaused && workingMembers.length > 0 && (
            <div className="swarm-v2-live-pulse" role="status">
              <span className="swarm-v2-pulse-bars" aria-hidden="true">
                <span />
                <span />
                <span />
              </span>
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
        </div>
      </div>

      <div className="conversation-composer-dock swarm-v2-composer-wrap">
        <div className="swarm-v2-composer-inner">
          {filter === 'dm' ? (
            <p className="swarm-v2-dm-audit-note" role="note">
              {t('swarm.v2.chat.dmAuditReadOnlyNote')}
            </p>
          ) : (
            <>
              {error && <p className="swarm-v2-composer-error" role="alert">{error}</p>}
              <ConversationComposer
                value={draft}
                onChange={onDraftChange}
                label={placeholderText}
                placeholder={placeholderText}
                showModelPicker={false}
                mentions={mentionCandidates}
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
                      className="tt-act ico ghost"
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
            </>
          )}
        </div>
      </div>
    </div>
  )
}
