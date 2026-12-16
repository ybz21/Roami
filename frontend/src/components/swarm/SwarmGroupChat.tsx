import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { App } from 'antd'
import { api } from '../../api'
import { useSessionOverview } from '../../session-overview'
import { useLayout } from '../../layout'
import { useI18n } from '../../i18n'
import { useViewState, useWorkspaceStateStore } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'
import { AgentLogo, AtSignIcon, CheckIcon, CloseIcon, CopyIcon, FileTextIcon, ReplyIcon, WarnIcon } from '../../icons'
import { agentName, isAgentKind } from '../../agent-kind'
import { nodeApi, useCurrentNodeId } from '../cluster/node-url'
import { openAgentPage } from '../agent/workspace/agent-page-route'
import { taskExecutor, type TaskDetail } from '../agent/tasks/agent-task-protocol'
import { artifactPreviewHref } from '../agent/tasks/artifact-preview-route'
import Markdown from '../markdown/Markdown'
import { Timestamp } from '../Timestamp'
import ConversationComposer from '../chat/ConversationComposer'
import SwarmSessionRecovery from './SwarmSessionRecovery'
import { swarmActionErrorKey } from './swarm-action-error'
import { swarmMember, type SwarmTeamMember } from './swarm-members'
import type { SwarmPost, SwarmPostPage, SwarmSnapshot, SwarmWork } from './swarm-protocol'
import {
  activeMentionAtCursor,
  cleanMemberName,
  cleanSwarmMessageText,
  matchMentionInText,
  shortModelName,
  shouldGroupWithPrevious,
} from './swarm-chat-model'

type SendKey = {
  key: string
  payload: string
  body?: { text: string; workId?: string; taskRevision?: number | null; recipientMemberId?: string; replyTo?: number }
}

type ReplyTarget = {
  postId: number
  authorName: string
  excerpt: string
}

type LocalPostEntry = {
  key: string
  afterPostId: number
  post: SwarmPost
  replyQuote?: { authorName: string; excerpt: string }
}

const emptySendKey = (): SendKey => ({ key: crypto.randomUUID(), payload: '' })

const SESSION_CLOSED_CODES = new Set(['SESSION_TARGET_NOT_FOUND', 'TASK_SESSION_CLOSED'])

function isSessionClosedNotice(text: string): boolean {
  return SESSION_CLOSED_CODES.has(text.trim())
}

function loadThread(storageKey: string, legacyKey: string, recipient: string, members: SwarmTeamMember[]) {
  try {
    const value = JSON.parse(readPersisted(storageKey) || 'null') as { draft?: string; pending?: SendKey } | null
    if (value) return { draft: value.draft || '', pending: value.pending || emptySendKey() }
    const legacy = JSON.parse(readPersisted(legacyKey) || '{}') as { draft?: string; pending?: SendKey; scope?: string; recipient?: string }
    const previous = legacy.scope || legacy.recipient || 'group'
    const destination = previous === 'main' ? 'group' : swarmMember(members, previous)?.id || previous
    return destination === recipient ? { draft: legacy.draft || '', pending: legacy.pending || emptySendKey() } : { draft: '', pending: emptySendKey() }
  } catch { return { draft: '', pending: emptySendKey() } }
}

export default function SwarmGroupChat({
  data,
  members,
  currentMembers,
  recipient,
  selected,
  legacySharedDelivery,
  onSelect,
  onWork,
  onSession,
  onSent,
}: {
  data: SwarmSnapshot
  members: SwarmTeamMember[]
  currentMembers: SwarmTeamMember[]
  recipient: string
  selected: string
  legacySharedDelivery: boolean
  onSelect: (id: string) => void
  onWork: (item: SwarmWork) => void
  onSession: (id: string) => void
  onSent: () => Promise<void>
}) {
  const { t, locale } = useI18n(), { phone } = useLayout(), { message } = App.useApp()
  const sessions = useSessionOverview(!data.archived)
  const latestSessions = useRef(sessions); latestSessions.current = sessions
  const legacyKey = 'roami.swarm.draft:' + nodeApi('/agent/swarms/' + data.id)
  const storageKey = legacyKey + ':thread:' + recipient
  const node = useCurrentNodeId()
  const store = useWorkspaceStateStore()
  const threadScope = useMemo(
    () => store.node(node).child('page', nodeApi('/agent/swarms/' + data.id)).child('chat', recipient),
    [store, node, data.id, recipient],
  )
  const [threadState, setThreadState] = useViewState<{ draft: string; pending: SendKey }>(
    'thread',
    () => loadThread(storageKey, legacyKey, recipient, members),
    { scope: threadScope, policy: value => value.draft || value.pending.payload ? 'draft' : 'view' },
  )
  const draft = threadState.draft
  const pendingRef = useRef(threadState.pending); pendingRef.current = threadState.pending
  const setPending = (next: SendKey) => setThreadState(current => ({ ...current, pending: next }))
  const editDraft = (text: string) => setThreadState(current => ({ ...current, draft: text }))
  const scope = recipient
  const [opening, setOpening] = useState(false), [sending, setSending] = useState(false)
  const [replyTarget, setReplyTarget] = useState<ReplyTarget | null>(null)
  const [copiedId, setCopiedId] = useState<string | null>(null)
  const [cursorPos, setCursorPos] = useState<number>(draft.length)
  const [mentionIndex, setMentionIndex] = useState(0)
  const [dismissedMentionAt, setDismissedMentionAt] = useState<number | null>(null)
  const sendingRef = useRef(false)
  const alive = useRef(true), openingRef = useRef(false), latestScope = useRef(scope); latestScope.current = scope
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  useEffect(() => { writePersisted(storageKey, JSON.stringify({ draft, scope, pending: pendingRef.current })) }, [draft, scope, sending, storageKey])
  useEffect(() => {
    if (!copiedId) return
    const timer = setTimeout(() => setCopiedId(null), 1500)
    return () => clearTimeout(timer)
  }, [copiedId])

  const chooseRecipient = (id: string) => onSelect(swarmMember(members, id)?.id || id)

  const [olderPosts, setOlderPosts] = useViewState<SwarmPost[]>('earlier', [], { scope: threadScope, policy: 'cache' })
  const [localPosts, setLocalPosts] = useState<LocalPostEntry[]>([])
  const [hasEarlier, setHasEarlier] = useState(data.posts.length >= 100)
  const [earlierBusy, setEarlierBusy] = useState(false), [earlierFailed, setEarlierFailed] = useState(false)
  const previousPosts = useRef(data.posts), earlierExhausted = useRef(false)

  useEffect(() => {
    if (!earlierExhausted.current && data.posts.length >= 100) setHasEarlier(true)
    const current = data.posts, ids = new Set(current.map(post => post.id))
    const oldest = current.reduce((min, post) => Math.min(min, post.id), Infinity)
    const dropped = previousPosts.current.filter(post => !ids.has(post.id) && post.id < oldest)
    if (dropped.length) setOlderPosts(prior => {
      const known = new Set(prior.map(post => post.id))
      return [...prior, ...dropped.filter(post => !known.has(post.id))].sort((a, b) => a.id - b.id)
    })
    previousPosts.current = current
  }, [data.posts])

  const allPosts = useMemo(() => {
    const merged = new Map<number, SwarmPost>()
    for (const post of [...olderPosts, ...data.posts]) if (post.audience !== 'member') merged.set(post.id, post)
    return [...merged.values()].sort((a, b) => a.id - b.id)
  }, [olderPosts, data.posts])

  const pendingLocalPosts = useMemo(() => {
    const consumed = new Set<number>()
    return localPosts.filter(entry => {
      const match = allPosts.find(post => {
        if (consumed.has(post.id)) return false
        if (entry.post.mainTurn?.id) return post.mainTurn?.id === entry.post.mainTurn.id
        return post.id > entry.afterPostId &&
          (post.author === 'human' || post.authorKind === 'human') &&
          post.text === entry.post.text
      })
      if (match) { consumed.add(match.id); return false }
      return true
    })
  }, [localPosts, allPosts])

  useEffect(() => {
    if (pendingLocalPosts.length !== localPosts.length) setLocalPosts(pendingLocalPosts)
  }, [pendingLocalPosts, localPosts.length])

  const latestTime = useMemo(() => allPosts.reduce((max, post) => Math.max(max, post.createdMs), 0), [allPosts])

  const messages = useMemo(() => {
    const posts = [
      ...allPosts.map(post => ({ key: 'post:' + post.id, post, replyQuote: undefined as LocalPostEntry['replyQuote'] })),
      ...pendingLocalPosts.map(entry => ({ key: 'local:' + entry.key, post: entry.post, replyQuote: entry.replyQuote })),
    ].map(({ key, post, replyQuote }) => {
      const work = post.taskId ? data.work.find(item => item.task_id === post.taskId) : undefined
      return {
        id: key,
        postId: post.id > 0 ? post.id : null,
        taskId: post.taskId,
        author: post.author,
        authorKind: post.authorKind,
        text: post.text,
        time: post.createdMs,
        pending: post.deliveryState === 'pending',
        mainTurn: post.mainTurn?.conversationId === data.mainConversationId ? post.mainTurn : undefined,
        work,
        kind: post.kind,
        replyTo: post.replyTo,
        replyQuote,
        recipientMemberId: post.recipientMemberId,
        sourceRevision: post.sourceRevision,
        sourceRunId: post.sourceRunId,
        result: false,
        mainOnly: false,
      }
    })
    const reports = data.work.filter(work => work.attempt?.summary).map(work => ({
      id: 'result:' + work.id + ':' + work.attempt!.runId,
      postId: null as number | null,
      taskId: work.task_id,
      author: work.member_name,
      authorKind: 'member' as const,
      text: work.attempt!.summary!,
      time: work.attempt?.finishedMs || latestTime + 1,
      pending: false,
      mainTurn: undefined,
      work,
      kind: undefined,
      replyTo: undefined,
      replyQuote: undefined as LocalPostEntry['replyQuote'],
      recipientMemberId: undefined,
      sourceRevision: work.revision,
      sourceRunId: work.attempt!.runId,
      result: true,
      mainOnly: false,
    }))
    const main = data.mainMessages.filter(item => item.text).map(item => ({
      id: item.id,
      postId: null as number | null,
      taskId: undefined as string | null | undefined,
      author: 'Roami Main',
      authorKind: 'main' as const,
      text: item.text,
      time: item.createdMs,
      pending: false,
      mainTurn: undefined,
      work: undefined as SwarmWork | undefined,
      kind: undefined,
      replyTo: undefined,
      replyQuote: undefined as LocalPostEntry['replyQuote'],
      recipientMemberId: undefined,
      sourceRevision: undefined,
      sourceRunId: undefined,
      result: false,
      mainOnly: true,
    }))
    return [...posts, ...reports, ...main].sort((a, b) => a.time - b.time)
  }, [allPosts, pendingLocalPosts, data.work, data.mainConversationId, data.mainMessages, latestTime])

  const postsById = useMemo(() => new Map(allPosts.map(post => [post.id, post])), [allPosts])
  const currentMember = swarmMember(members, scope)
  const currentWork = currentMember?.work?.task_id ? currentMember.work : undefined
  const latestMember = useRef(currentMember); latestMember.current = currentMember
  const latestProject = useRef(data.target?.projectId); latestProject.current = data.target?.projectId
  const latestMain = useRef(data.mainConversationId); latestMain.current = data.mainConversationId
  const missingRecipient = scope !== 'group' && scope !== 'main' && !currentMember
  const unavailableRecipient = missingRecipient || Boolean(currentMember?.registered?.workId && !currentMember.work)
  const unavailableSession = Boolean(currentMember?.registered?.instance && ['closed', 'closing', 'unknown'].includes(currentMember.registered.instance.state))
  const latestWork = useRef(currentWork); latestWork.current = currentWork
  const thread = currentMember?.id || scope
  const visibleMessages = useMemo(
    () => messages.filter(item => thread === 'group' ? !item.mainOnly : thread === 'main' ? !item.taskId : Boolean(currentWork && item.taskId === currentWork.task_id)),
    [messages, thread, currentWork],
  )

  const savedPosition = useMemo(() => threadScope.get<{ top: number; follow: boolean }>('scroll'), [threadScope])
  const chatLog = useRef<HTMLDivElement>(null), chatSection = useRef<HTMLElement>(null)
  const followLatest = useRef(savedPosition?.follow ?? true), restoredPosition = useRef(false), pendingScroll = useRef<number | null>(null)
  const lastMessage = visibleMessages[visibleMessages.length - 1]
  const latestMessage = lastMessage ? lastMessage.id + ':' + (lastMessage.mainTurn?.state || '') : ''

  useLayoutEffect(() => {
    const pane = chatLog.current
    if (!pane) return
    if (!restoredPosition.current && savedPosition && !savedPosition.follow) pane.scrollTop = savedPosition.top
    else if (followLatest.current) pane.scrollTop = pane.scrollHeight
    restoredPosition.current = true
  }, [latestMessage, savedPosition])

  useLayoutEffect(() => {
    const pane = chatLog.current
    return () => { if (pane) threadScope.set('scroll', { top: pane.scrollTop, follow: followLatest.current }, 'view') }
  }, [threadScope])

  useLayoutEffect(() => {
    if (pendingScroll.current == null || !chatLog.current) return
    chatLog.current.scrollTop = chatLog.current.scrollHeight - pendingScroll.current
    pendingScroll.current = null
  }, [olderPosts])

  const loadEarlier = async () => {
    if (earlierBusy || !allPosts.length) return
    const offset = chatLog.current ? chatLog.current.scrollHeight - chatLog.current.scrollTop : 0
    setEarlierBusy(true); setEarlierFailed(false)
    try {
      const response = await api('GET', `/agent/swarms/${encodeURIComponent(data.id)}/posts?before=${allPosts[0].id}&limit=50`)
      const page = (response.data || {}) as SwarmPostPage
      setOlderPosts(current => [...(page.posts || []), ...current])
      setHasEarlier(Boolean(page.hasMore)); earlierExhausted.current = !page.hasMore
      pendingScroll.current = offset
    } catch { setEarlierFailed(true) }
    finally { setEarlierBusy(false) }
  }

  const memberFor = (id?: string | null) => id ? swarmMember(members, id) : undefined
  const recipientName = (id?: string | null) => {
    const found = memberFor(id)
    return found ? cleanMemberName(found.name) : t('swarm.conversation.members')
  }

  const identity = (item: (typeof messages)[number]) => {
    if (item.authorKind === 'human' || item.author === 'human') {
      return { name: t('swarm.chat.you'), kind: 'human' as const, hint: '', executor: 'native', mentionHandle: '' }
    }
    if (item.authorKind === 'main' || item.author === 'main') {
      return { name: t('swarm.chat.mainAuthor'), kind: 'main' as const, hint: t('swarm.conversation.mainRole'), executor: 'native', mentionHandle: 'leader' }
    }
    const member = members.find(entry => entry.name === item.author || entry.registered?.name === item.author || (item.work && entry.work?.id === item.work.id))
    const displayName = cleanMemberName(member?.name || item.author)
    const model = shortModelName(member?.model ?? member?.registered?.model ?? member?.registered?.provider?.model)
    const executor = member?.executor || item.work?.executor || 'native'
    const engine = isAgentKind(executor) ? agentName(executor) : ''
    const duty = member?.duty?.trim() || member?.registered?.dutyPreview?.trim() || ''
    const hint = model || (engine && duty ? `${engine} · ${duty}` : engine || duty)
    return {
      name: displayName,
      kind: 'member' as const,
      hint,
      executor,
      mentionHandle: member?.name || displayName,
    }
  }

  const actionableKindLabel = (item: (typeof messages)[number]) => {
    if (item.result || !item.kind || item.kind === 'progress' || item.kind === 'reply') return null
    return t(`swarm.chat.kind.${item.kind}`)
  }

  const cleanText = (text: string) => cleanSwarmMessageText(text, t('swarm.chat.internalId'))

  const quoteExcerpt = (text: string) => cleanText(text).replace(/```[\s\S]*?```/g, ' … ').replace(/\s+/g, ' ').trim().slice(0, 140)

  const quotePreview = (item: (typeof messages)[number]) => {
    if (item.replyQuote) return item.replyQuote
    if (item.replyTo == null) return null
    const original = postsById.get(item.replyTo)
    if (!original) return { authorName: '', excerpt: t('swarm.chat.replyUnavailable') }
    const authorName = (original.authorKind === 'human' || original.author === 'human')
      ? t('swarm.chat.you')
      : (original.authorKind === 'main' || original.author === 'main')
        ? t('swarm.chat.mainAuthor')
        : cleanMemberName(original.author)
    return { authorName, excerpt: quoteExcerpt(original.text) }
  }

  const enterConversation = async () => {
    if (!currentWork?.task_id || openingRef.current) return
    openingRef.current = true; setOpening(true)
    const taskId = currentWork.task_id, requestedScope = scope, requestedRevision = currentWork.revision, requestedRun = currentWork.attempt?.runId, requestedMember = currentMember!.id, requestedInstance = currentMember?.registered?.instance ? { ...currentMember.registered.instance } : undefined, requestedExecutor = currentMember?.executor, requestedNode = nodeApi('/agent/swarms/' + data.id), requestedProject = data.target?.projectId, requestedMain = data.mainConversationId
    const fallback = () => {
      if (!alive.current || latestScope.current !== requestedScope || nodeApi('/agent/swarms/' + data.id) !== requestedNode || latestMember.current?.id !== requestedMember) return
      if (latestWork.current?.task_id) openAgentPage('tasks', latestWork.current.task_id)
    }
    try {
      const response = await api('GET', '/agent/tasks/' + encodeURIComponent(taskId))
      const detail: TaskDetail = response.data
      if (!alive.current || latestScope.current !== requestedScope || nodeApi('/agent/swarms/' + data.id) !== requestedNode) return
      const observed = latestWork.current
      if (!observed || latestMember.current?.id !== requestedMember || latestMember.current?.executor !== requestedExecutor) return
      const instance = latestMember.current.registered?.instance
      if (instance?.id !== requestedInstance?.id || instance?.conversationId !== requestedInstance?.conversationId || instance?.branchId !== requestedInstance?.branchId || instance?.nativeSessionId !== requestedInstance?.nativeSessionId || instance && instance.state !== 'assigned') { fallback(); return }
      if (observed.task_id !== taskId || observed.revision !== requestedRevision || observed.attempt?.runId !== requestedRun) { if (observed.task_id) openAgentPage('tasks', observed.task_id); return }
      if (latestProject.current !== requestedProject || latestMain.current !== requestedMain) { fallback(); return }
      const attempt = detail.attempts[0]
      const sessions = latestSessions.current.failed ? [] : latestSessions.current.value.filter(session => session.name === attempt?.sessionId)
      const session = sessions.length === 1 && !sessions[0].dormant && sessions[0].agent === requestedExecutor ? sessions[0] : undefined
      const projectMatches = !requestedProject || (detail.task.projectId === requestedProject || detail.task.projectId == null && !detail.task.nativeSession && detail.task.origin_conversation_id === requestedMain && session?.projectKey === requestedProject) && (!session?.projectKey || session.projectKey === requestedProject)
      if (detail.task.id !== taskId || detail.task.revision !== currentWork.revision || !attempt || attempt.revision !== detail.task.revision || attempt.id !== currentWork.attempt?.runId || ['closing', 'closed', 'unknown'].includes(detail.sessionClosure?.state || '') || taskExecutor(detail.task) !== currentMember?.executor || !projectMatches) { fallback(); return }
      if (detail.task.nativeSession) {
        if (instance && (instance.conversationId !== detail.task.nativeSession.conversationId || instance.nativeSessionId !== detail.task.nativeSession.id)) { fallback(); return }
        openAgentPage('session', detail.task.nativeSession.id)
      }
      else if (session) onSession(session.name)
      else fallback()
    } catch { if (alive.current && latestScope.current === requestedScope) fallback() }
    finally { openingRef.current = false; if (alive.current) setOpening(false) }
  }

  const mentionMatch = useMemo(() => {
    if (scope !== 'group' || data.archived) return null
    const found = activeMentionAtCursor(draft, cursorPos)
    if (!found || dismissedMentionAt === found.start) return null
    return found
  }, [scope, data.archived, draft, cursorPos, dismissedMentionAt])

  const mentionOptions = useMemo(() => {
    if (!mentionMatch) return []
    const query = mentionMatch.query.toLowerCase()
    const pool = [
      {
        id: 'all',
        name: t('swarm.chat.mentionAllHandle'),
        displayName: t('swarm.chat.mentionAll'),
        executor: 'native',
        hint: t('swarm.chat.mentionAllHint'),
        aliases: ['all', 'everyone', '所有人', '大家', '全体', '全体成员', t('swarm.chat.mentionAll'), t('swarm.chat.mentionAllHandle')],
      },
      {
        id: 'main',
        name: 'leader',
        displayName: t('swarm.conversation.main'),
        executor: 'native',
        hint: t('swarm.conversation.mainRole'),
        aliases: ['leader', 'main', t('swarm.conversation.main')],
      },
      ...currentMembers.map(member => ({
        id: member.id,
        name: member.name,
        displayName: cleanMemberName(member.name),
        executor: member.executor,
        hint: shortModelName(member.model ?? member.registered?.model ?? member.registered?.provider?.model)
          || (isAgentKind(member.executor) ? agentName(member.executor) : member.duty || ''),
        aliases: [member.name, cleanMemberName(member.name), member.registered?.name || ''],
      })),
    ]
    return pool.filter(entry => !query || entry.aliases.some(alias => alias.toLowerCase().includes(query)))
  }, [mentionMatch, currentMembers, t])

  useEffect(() => { setMentionIndex(0) }, [mentionMatch?.query, mentionMatch?.start])

  const applyMention = (option: (typeof mentionOptions)[number]) => {
    if (!mentionMatch) return
    const inserted = '@' + option.name + ' '
    const nextDraft = draft.slice(0, mentionMatch.start) + inserted + draft.slice(mentionMatch.end)
    const nextCursor = mentionMatch.start + inserted.length
    editDraft(nextDraft)
    setCursorPos(nextCursor)
    setDismissedMentionAt(null)
    requestAnimationFrame(() => {
      const textarea = chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')
      if (textarea) {
        textarea.focus()
        textarea.setSelectionRange(nextCursor, nextCursor)
      }
    })
  }

  const insertMention = (handle: string) => {
    const textarea = chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')
    const hasSelection = textarea && typeof textarea.selectionStart === 'number' && typeof textarea.selectionEnd === 'number' && document.activeElement === textarea
    const start = hasSelection ? textarea.selectionStart : Math.max(0, Math.min(cursorPos, draft.length))
    const end = hasSelection ? textarea.selectionEnd : start
    const before = draft.slice(0, start)
    const after = draft.slice(end)
    const needsSpaceBefore = before.length > 0 && !/\s$/.test(before)
    const inserted = (needsSpaceBefore ? ' ' : '') + '@' + handle + ' '
    const next = before + inserted + after
    const nextCursor = before.length + inserted.length
    editDraft(next)
    setCursorPos(nextCursor)
    setDismissedMentionAt(null)
    requestAnimationFrame(() => {
      const target = chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')
      if (target) {
        target.focus()
        target.setSelectionRange(nextCursor, nextCursor)
      }
    })
  }

  const quickMentionItems = useMemo(() => {
    if (scope !== 'group' || data.archived) return []
    const allHandle = t('swarm.chat.mentionAllHandle')
    const prioritized = [...currentMembers].sort((a, b) => {
      const aWorking = a.chatState === 'working' || ['running', 'preparing'].includes(a.state) ? 0 : 1
      const bWorking = b.chatState === 'working' || ['running', 'preparing'].includes(b.state) ? 0 : 1
      return aWorking - bWorking
    })
    return [
      { id: 'all', handle: allHandle, label: '@' + allHandle },
      ...prioritized.slice(0, 4).map(member => {
        const display = cleanMemberName(member.name)
        return { id: member.id, handle: display, label: '@' + display }
      }),
    ]
  }, [scope, data.archived, currentMembers, t])

  const closedSessionMemberNames = useMemo(() => {
    if (scope !== 'group') return ''
    const alreadyNotified = new Set(
      visibleMessages
        .filter(item => item.result && isSessionClosedNotice(item.text))
        .map(item => cleanMemberName(item.author)),
    )
    const names = currentMembers
      .filter(member => member.registered?.instance && ['closed', 'closing', 'unknown'].includes(member.registered.instance.state))
      .map(member => cleanMemberName(member.name))
      .filter(name => !alreadyNotified.has(name))
    if (!names.length) return ''
    return new Intl.ListFormat(locale, { style: 'short', type: 'conjunction' }).format(names)
  }, [scope, currentMembers, visibleMessages, locale])

  const copyMessage = async (id: string, text: string) => {
    try {
      await navigator.clipboard?.writeText(text)
      setCopiedId(id)
    } catch { /* clipboard unavailable */ }
  }

  const legacyDirect = !legacySharedDelivery && scope !== 'group' && scope !== 'main'

  const send = async () => {
    const trimmed = draft.trim()
    if (!trimmed || sendingRef.current || legacyDirect || data.archived) return
    const target = thread === 'group' ? 'main' : thread
    const primaryPool = scope === 'group' ? currentMembers : members
    const parsed = matchMentionInText(trimmed, primaryPool)
    const addressedAll = Boolean(parsed?.addressedAll)
    const multiMention = Boolean(parsed?.multi)
    const addressedMain = Boolean(parsed?.addressedMain)
    const matches = parsed?.matches || []
    const broadcastGroup = scope === 'group' && (addressedAll || multiMention)
    if (parsed && !broadcastGroup && !addressedMain && matches.length !== 1) { message.error(t('swarm.member.recipientUnavailable')); return }
    const destination = scope === 'group' ? (broadcastGroup || addressedMain || !parsed ? target : matches[0].id) : scope
    const member = broadcastGroup ? undefined : swarmMember(members, destination)
    const work = member?.work
    if (scope !== 'group' && parsed && (addressedMain || addressedAll || matches[0]?.id !== currentMember?.id)) { message.error(t('swarm.conversation.recipientConflict')); return }
    const canAutoWakeMember = Boolean(scope === 'group' && member?.registered && member.state !== 'retired' && !member.registered.retiredAtMs)
    const closedInstance = Boolean(member?.registered?.instance && ['closed', 'closing', 'unknown'].includes(member.registered.instance.state))
    if (destination !== 'main' && !canAutoWakeMember && (closedInstance || !work?.task_id || !work.revision)) { message.error(t('swarm.member.recipientUnavailable')); return }

    const activeReply = replyTarget
    let body: { text: string; workId?: string; taskRevision?: number | null; recipientMemberId?: string; replyTo?: number } = {
      text: trimmed,
      ...(!broadcastGroup && work?.task_id ? { workId: work.id, taskRevision: work.revision } : {}),
      ...(!broadcastGroup && destination !== 'main' && member?.registered ? { recipientMemberId: member.id } : {}),
      ...(activeReply && activeReply.postId > 0 ? { replyTo: activeReply.postId } : {}),
    }
    const payload = JSON.stringify({ text: body.text, workId: body.workId, recipientMemberId: body.recipientMemberId, replyTo: body.replyTo })
    let sendKey = pendingRef.current
    if (sendKey.payload && payload !== sendKey.payload) sendKey = emptySendKey()
    if (sendKey.payload === payload && sendKey.body) body = sendKey.body
    else sendKey = { ...sendKey, body }
    sendKey = { ...sendKey, payload }

    const submitted = draft
    const isSlashCommand = trimmed.startsWith('/')
    pendingRef.current = sendKey
    setPending(sendKey)
    sendingRef.current = true
    setSending(true)
    const requestedNode = nodeApi('/agent/swarms/' + data.id)
    const afterPostId = allPosts.reduce((max, post) => Math.max(max, post.id), 0)

    // True 0-latency optimistic echo for normal messages before network settles.
    const optimisticKey = sendKey.key
    if (!isSlashCommand && scope === 'group') {
      const createdMs = Math.max(Date.now(), latestTime)
      setLocalPosts(current => current.some(entry => entry.key === optimisticKey) ? current : [...current, {
        key: optimisticKey,
        afterPostId,
        replyQuote: activeReply ? { authorName: activeReply.authorName, excerpt: activeReply.excerpt } : undefined,
        post: {
          id: -(createdMs * 100 + current.length + 1),
          author: 'human',
          authorKind: 'human',
          text: body.text,
          taskId: work?.task_id || null,
          createdMs,
          deliveryState: 'accepted',
          replyTo: body.replyTo ?? null,
          recipientMemberId: body.recipientMemberId || null,
        },
      }])
      setThreadState(current => {
        if (current.pending.key !== sendKey.key) return current
        return { ...current, draft: '' }
      })
      setReplyTarget(null)
      followLatest.current = true
    }

    try {
      const response = await api('POST', `/agent/swarms/${encodeURIComponent(data.id)}/messages`, { ...body, commandKey: sendKey.key })
      if (nodeApi('/agent/swarms/' + data.id) !== requestedNode) return
      const next = emptySendKey()
      setThreadState(current => {
        if (current.pending.key !== sendKey.key) return current
        const nextDraft = current.draft === submitted || current.draft === '' ? '' : current.draft
        writePersisted(storageKey, JSON.stringify({ draft: nextDraft, scope, pending: next }))
        return { draft: nextDraft, pending: next }
      })
      if (alive.current) {
        const result = (response?.data || {}) as { kind?: string; turnId?: string; taskId?: string; operationId?: string }
        const persistedPost = result.kind === 'message' || result.kind === 'assigned' || (!result.kind && Boolean(result.operationId || result.taskId))
        if (!persistedPost) {
          setLocalPosts(current => current.filter(entry => entry.key !== optimisticKey))
        } else {
          setLocalPosts(current => {
            const exists = current.some(entry => entry.key === optimisticKey)
            if (exists) {
              return current.map(entry => entry.key !== optimisticKey ? entry : {
                ...entry,
                post: {
                  ...entry.post,
                  taskId: result.taskId || entry.post.taskId,
                  ...(result.kind === 'message' && result.turnId && data.mainConversationId
                    ? { mainTurn: { id: result.turnId, conversationId: data.mainConversationId, state: 'queued' } }
                    : {}),
                },
              })
            }
            const createdMs = Math.max(Date.now(), latestTime)
            return [...current, {
              key: optimisticKey,
              afterPostId,
              replyQuote: activeReply ? { authorName: activeReply.authorName, excerpt: activeReply.excerpt } : undefined,
              post: {
                id: -(createdMs * 100 + current.length + 1),
                author: 'human',
                authorKind: 'human',
                text: body.text,
                taskId: result.taskId || work?.task_id || null,
                createdMs,
                deliveryState: 'accepted',
                replyTo: body.replyTo ?? null,
                recipientMemberId: body.recipientMemberId || null,
                ...(result.kind === 'message' && result.turnId && data.mainConversationId
                  ? { mainTurn: { id: result.turnId, conversationId: data.mainConversationId, state: 'queued' } }
                  : {}),
              },
            }]
          })
        }
        setReplyTarget(null)
        followLatest.current = true
        void onSent()
      }
    } catch (cause) {
      if (alive.current && nodeApi('/agent/swarms/' + data.id) === requestedNode) {
        setLocalPosts(current => current.filter(entry => entry.key !== optimisticKey))
        setThreadState(current => ({
          ...current,
          draft: current.draft ? current.draft : submitted,
        }))
        if (activeReply) setReplyTarget(activeReply)
        const error = cause as { status?: number; apiError?: { code?: string } }
        if (error.status === 409) setPending(emptySendKey())
        const code = error.apiError?.code
        message.error(t(code === 'SWARM_MEMBER_INTAKE_PAUSED' ? 'swarm.workspace.intakePaused' : (swarmActionErrorKey(code) ?? 'swarm.managed.sendFailed')))
      }
    } finally {
      sendingRef.current = false
      if (alive.current && nodeApi('/agent/swarms/' + data.id) === requestedNode) setSending(false)
    }
  }

  const liveActivity = useMemo(() => {
    if (scope !== 'group' || data.archived) return null
    const mainReplying = ['queued', 'running'].includes(data.mainState || '')
      || visibleMessages.some(item => item.mainTurn && ['queued', 'running'].includes(item.mainTurn.state))
    const workingNames = currentMembers
      .filter(member => member.chatState === 'working' || ['running', 'preparing'].includes(member.state))
      .map(member => cleanMemberName(member.name))
    const activeNames = [
      ...(mainReplying ? [t('swarm.conversation.main')] : []),
      ...workingNames,
    ].slice(0, 4)
    if (!activeNames.length) return null
    const formatted = new Intl.ListFormat(locale, { style: 'short', type: 'conjunction' }).format(activeNames)
    return t('swarm.chat.activeProcessing', { names: formatted })
  }, [scope, data.archived, data.mainState, visibleMessages, currentMembers, locale, t])

  return <section className="swarm-chat" ref={chatSection} aria-label={t('swarm.managed.tab.chat')}>
    {(unavailableRecipient || unavailableSession || currentMember) && <div className="swarm-chat-context">
      {(unavailableRecipient || unavailableSession || currentMember && !currentWork) && <span>{t(unavailableRecipient ? 'swarm.member.recipientUnavailable' : unavailableSession ? 'swarm.member.sessionUnavailable' : 'swarm.member.unassigned')}</span>}
      {(unavailableRecipient || unavailableSession || currentMember && !currentWork) && <button type="button" className="tt-act" onClick={() => chooseRecipient('main')}>{t('swarm.relations.adjustMain')}</button>}
      {currentWork && <div className="swarm-detail-actions">
        <button type="button" className="tt-act" onClick={() => openAgentPage('tasks', currentWork.task_id!)}>{t('swarm.relations.openWork')}</button>
        <button type="button" className="tt-act" disabled={opening || unavailableSession} onClick={() => void enterConversation()}>{t('swarm.managed.openSession')}</button>
      </div>}
    </div>}

    <div
      className="swarm-chat-log"
      ref={chatLog}
      onScroll={event => {
        const pane = event.currentTarget
        followLatest.current = pane.scrollHeight - pane.scrollTop - pane.clientHeight < pane.clientHeight * .1
      }}
      role="log"
      aria-label={t('swarm.managed.messages')}
    >
      {scope === 'group' && (hasEarlier || olderPosts.length > 0) && <div className="swarm-chat-earlier">
        {hasEarlier
          ? <button type="button" className="tt-act" disabled={earlierBusy} onClick={() => void loadEarlier()}>{t('swarm.chat.earlier')}</button>
          : <span className="swarm-note">{t('swarm.chat.noEarlier')}</span>}
        {earlierFailed && <span role="alert">{t('swarm.chat.earlierFailed')}</span>}
      </div>}

      {!visibleMessages.length && !closedSessionMemberNames && <p className="swarm-note swarm-chat-empty">{t('swarm.managed.chatEmpty')}</p>}

      {closedSessionMemberNames && <div className="swarm-sys-notice" role="status">
        <span className="swarm-sys-notice-icon" aria-hidden="true"><WarnIcon size={14} /></span>
        <span className="swarm-sys-notice-body">
          <strong>{closedSessionMemberNames}</strong>
          <span>{t('swarm.chat.sessionClosedNotice')}</span>
        </span>
        {!data.archived && <SwarmSessionRecovery compact status="" swarmId={data.id} refresh={onSent} />}
      </div>}

      {visibleMessages.map((item, index) => {
        const author = identity(item)
        if (item.result && isSessionClosedNotice(item.text)) {
          return <div key={item.id} className="swarm-sys-notice" role="status">
            <span className="swarm-sys-notice-icon" aria-hidden="true"><WarnIcon size={14} /></span>
            <span className="swarm-sys-notice-body">
              <strong>{author.name}</strong>
              <span>{t('swarm.chat.sessionClosedNotice')}</span>
            </span>
            {!data.archived && <SwarmSessionRecovery compact status="" swarmId={data.id} refresh={onSent} />}
          </div>
        }
        const prevItem = index > 0 ? visibleMessages[index - 1] : undefined
        const prevAuthor = prevItem ? identity(prevItem) : undefined
        const grouped = shouldGroupWithPrevious(
          prevItem && prevAuthor ? {
            authorKind: prevAuthor.kind,
            authorName: prevAuthor.name,
            time: prevItem.time,
            result: prevItem.result,
            replyTo: prevItem.replyTo,
            kind: prevItem.kind,
          } : undefined,
          {
            authorKind: author.kind,
            authorName: author.name,
            time: item.time,
            result: item.result,
            replyTo: item.replyTo,
            kind: item.kind,
          },
        )
        const kind = actionableKindLabel(item)
        const activeMember = item.work ? currentMembers.find(member => member.work?.id === item.work?.id) : undefined
        const timestampValue = item.time > 0 ? item.time : undefined
        const cleaned = cleanText(item.text)
        const quote = quotePreview(item)
        const agentKind = isAgentKind(author.executor) ? author.executor : 'native'
        const mentionHandle = activeMember ? activeMember.name : author.mentionHandle
        const deliverables = item.result ? (item.work?.evidence?.artifacts || []) : []

        return <article
          className="swarm-chat-message"
          key={item.id}
          data-selected={item.work?.id === selected}
          data-author-kind={author.kind}
          data-kind={item.kind}
          data-grouped={grouped ? 'true' : 'false'}
        >
          {author.kind === 'human' ? (
            <div className="swarm-human-row">
              {!grouped && <header className="swarm-msg-head swarm-human-head">
                <span className="swarm-chat-identity">
                  <strong className="swarm-chat-author-label">{author.name}</strong>
                  {item.recipientMemberId && <span className="swarm-chat-to">{t('swarm.chat.toMember', { name: recipientName(item.recipientMemberId) })}</span>}
                </span>
                {timestampValue && <Timestamp value={timestampValue} />}
              </header>}
              <div className="swarm-human-card">
                <div className="swarm-chat-body">
                  {quote && <blockquote className="swarm-chat-quote">
                    {quote.authorName && <span className="swarm-chat-quote-author">{quote.authorName}</span>}
                    <span>{quote.excerpt}</span>
                  </blockquote>}
                  {item.pending && <span className="swarm-note">{t('swarm.managed.deliveryPending')}</span>}
                  <Markdown>{cleaned}</Markdown>
                  {scope === 'group' && item.mainTurn?.state === 'failed' && <SwarmSessionRecovery
                    inline
                    status="swarm.chat.mainReplyFailed"
                    swarmId={data.archived ? undefined : data.id}
                    refresh={data.archived ? undefined : onSent}
                  >
                    <button type="button" className="tt-act" onClick={() => chooseRecipient('main')}>{t('swarm.chat.viewMain')}</button>
                  </SwarmSessionRecovery>}
                </div>
              </div>
              <div className="swarm-msg-actions" role="toolbar" aria-label={t('swarm.chat.messageActions')}>
                {grouped && timestampValue && <Timestamp value={timestampValue} className="swarm-grouped-time" />}
                {scope === 'group' && !data.archived && <button
                  type="button"
                  className="swarm-msg-act"
                  onClick={() => {
                    setReplyTarget({ postId: item.postId ?? 0, authorName: author.name, excerpt: cleaned.slice(0, 120) })
                    chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')?.focus()
                  }}
                >
                  <ReplyIcon size={13} />
                  <span>{t('swarm.chat.quoteReply')}</span>
                </button>}
                <button
                  type="button"
                  className="swarm-msg-act"
                  onClick={() => void copyMessage(item.id, cleaned)}
                >
                  {copiedId === item.id ? <CheckIcon size={13} /> : <CopyIcon size={13} />}
                  <span>{t(copiedId === item.id ? 'common.copied' : 'common.copy')}</span>
                </button>
              </div>
            </div>
          ) : (
            <div className="swarm-agent-row">
              <div className="swarm-agent-gutter">
                {!grouped
                  ? <span className="swarm-agent-mark tt-agentmark" aria-hidden="true"><AgentLogo kind={agentKind} size={18} /></span>
                  : timestampValue && <Timestamp value={timestampValue} className="swarm-grouped-time" />}
              </div>
              <div className="swarm-agent-main">
                {!grouped && <header className="swarm-msg-head">
                  <span className="swarm-chat-identity">
                    <button
                      type="button"
                      className="swarm-chat-author"
                      onClick={() => item.work ? chooseRecipient(swarmMember(members, item.work.id)?.id || item.work.id) : chooseRecipient('main')}
                    >
                      {author.name}
                    </button>
                    {author.hint && <small className="swarm-chat-author-hint">{author.hint}</small>}
                    {kind && <span className="swarm-chat-kind" data-kind={item.kind}>{kind}</span>}
                    {item.recipientMemberId && <span className="swarm-chat-to">{t('swarm.chat.toMember', { name: recipientName(item.recipientMemberId) })}</span>}
                  </span>
                  {timestampValue && <Timestamp value={timestampValue} />}
                </header>}
                <div className="swarm-chat-body">
                  {quote && <blockquote className="swarm-chat-quote">
                    {quote.authorName && <span className="swarm-chat-quote-author">{quote.authorName}</span>}
                    <span>{quote.excerpt}</span>
                  </blockquote>}
                  {item.pending && <span className="swarm-note">{t('swarm.managed.deliveryPending')}</span>}
                  <Markdown>{cleaned}</Markdown>
                  {deliverables.length > 0 && <div className="swarm-chat-artifacts">
                    {deliverables.map(artifact => <a
                      key={artifact.id}
                      className="swarm-artifact-chip"
                      href={artifactPreviewHref(artifact.id)}
                      target={phone ? undefined : '_blank'}
                      rel="noopener noreferrer"
                    >
                      <FileTextIcon size={13} />
                      <span>{artifact.name}</span>
                    </a>)}
                  </div>}
                </div>
                <div className="swarm-msg-actions" role="toolbar" aria-label={t('swarm.chat.messageActions')}>
                  {scope === 'group' && !data.archived && mentionHandle && <button
                    type="button"
                    className="swarm-msg-act"
                    onClick={() => insertMention(mentionHandle)}
                  >
                    <AtSignIcon size={13} />
                    <span>{t('swarm.chat.mentionMember')}</span>
                  </button>}
                  {scope === 'group' && !data.archived && <button
                    type="button"
                    className="swarm-msg-act"
                    onClick={() => {
                      setReplyTarget({ postId: item.postId ?? 0, authorName: author.name, excerpt: cleaned.slice(0, 120) })
                      chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')?.focus()
                    }}
                  >
                    <ReplyIcon size={13} />
                    <span>{t('swarm.chat.quoteReply')}</span>
                  </button>}
                  <button
                    type="button"
                    className="swarm-msg-act"
                    onClick={() => void copyMessage(item.id, cleaned)}
                  >
                    {copiedId === item.id ? <CheckIcon size={13} /> : <CopyIcon size={13} />}
                    <span>{t(copiedId === item.id ? 'common.copied' : 'common.copy')}</span>
                  </button>
                  {scope === 'group' && item.work && <button
                    type="button"
                    className="swarm-msg-act"
                    onClick={() => onWork(item.work!)}
                  >
                    <span>{t('swarm.managed.openTask')}</span>
                  </button>}
                </div>
              </div>
            </div>
          )}
        </article>
      })}
    </div>

    {liveActivity && <div className="swarm-chat-live" role="status">
      <span className="swarm-chat-live-dot" aria-hidden="true" />
      <span>{liveActivity}</span>
    </div>}

    {legacyDirect && <p role="status" className="swarm-work-status">{t('swarm.workspace.privateUnavailable')}</p>}

    <div
      className="swarm-composer-wrap"
      onKeyUp={event => {
        const target = event.target as HTMLTextAreaElement
        if (target?.tagName === 'TEXTAREA' && typeof target.selectionStart === 'number') setCursorPos(target.selectionStart)
      }}
      onClick={event => {
        const target = event.target as HTMLTextAreaElement
        if (target?.tagName === 'TEXTAREA' && typeof target.selectionStart === 'number') setCursorPos(target.selectionStart)
      }}
    >
      {mentionOptions.length > 0 && <div className="swarm-mention-popover" role="region" aria-label={t('swarm.chat.mentionSuggestions')}>
        {mentionOptions.map((option, idx) => <button
          type="button"
          key={option.id}
          aria-label={'@' + option.name}
          aria-pressed={idx === mentionIndex}
          className="swarm-mention-option"
          data-active={idx === mentionIndex}
          onMouseDown={event => event.preventDefault()}
          onClick={() => applyMention(option)}
        >
          <span className="tt-agentmark" aria-hidden="true">
            <AgentLogo kind={isAgentKind(option.executor) ? option.executor : 'native'} size={15} />
          </span>
          <strong className="swarm-mention-name">{'@' + option.name}</strong>
          {option.hint && <small className="swarm-mention-hint">{option.hint}</small>}
        </button>)}
      </div>}

      <ConversationComposer
        className="swarm-chat-composer"
        value={draft}
        onChange={value => {
          editDraft(value)
          setDismissedMentionAt(null)
          const textarea = chatSection.current?.querySelector<HTMLTextAreaElement>('textarea')
          setCursorPos(textarea && typeof textarea.selectionStart === 'number' ? textarea.selectionStart : value.length)
        }}
        onKeyDown={event => {
          if (!mentionOptions.length) return
          if (event.key === 'ArrowDown') {
            event.preventDefault()
            setMentionIndex(current => (current + 1) % mentionOptions.length)
          } else if (event.key === 'ArrowUp') {
            event.preventDefault()
            setMentionIndex(current => (current - 1 + mentionOptions.length) % mentionOptions.length)
          } else if (event.key === 'Enter' || event.key === 'Tab') {
            event.preventDefault()
            applyMention(mentionOptions[mentionIndex] || mentionOptions[0])
          } else if (event.key === 'Escape') {
            event.preventDefault()
            if (mentionMatch) setDismissedMentionAt(mentionMatch.start)
          }
        }}
        header={replyTarget && <div className="swarm-reply-bar" role="status">
          <ReplyIcon size={13} />
          <span className="swarm-reply-bar-text">
            <strong>{t('swarm.chat.replyingToAuthor', { name: replyTarget.authorName })}</strong>
            <span>{replyTarget.excerpt}</span>
          </span>
          <button
            type="button"
            className="tt-act swarm-icon-action swarm-reply-close"
            aria-label={t('common.cancel')}
            onClick={() => setReplyTarget(null)}
          >
            <CloseIcon size={13} />
          </button>
        </div>}
        leading={quickMentionItems.length > 0 && <div className="swarm-quick-mentions" role="group" aria-label={t('swarm.chat.quickMentions')}>
          {quickMentionItems.map(item => <button
            key={item.id}
            type="button"
            className="tt-pill swarm-mention-pill"
            aria-label={t('swarm.chat.quickMention', { name: item.label })}
            onMouseDown={event => event.preventDefault()}
            onClick={() => insertMention(item.handle)}
          >
            <span>{item.label}</span>
          </button>)}
        </div>}
        label={t('swarm.managed.messages')}
        placeholder={scope === 'group' ? t('swarm.conversation.groupPlaceholder') : t('chat.sendTo', { name: currentMember?.name || '' })}
        disabled={data.archived}
        maxLength={8000}
        send={{
          label: t('common.send'),
          pending: sending,
          disabled: legacyDirect || unavailableRecipient || unavailableSession || Boolean(currentMember && !currentWork),
          onClick: () => void send(),
        }}
      />
    </div>
  </section>
}
