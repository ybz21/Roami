import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { usePersistedViewState, useWorkspaceStateStore } from '../../view-state'
import { writePersisted } from '../../workspace-state'
import { useCurrentNodeId, nodeApi } from '../cluster/node-url'
import { useAgentThread } from '../agent/chat/useAgentThread'
import NativeConversation from '../agent/native/NativeConversation'
import ConversationComposer from '../chat/ConversationComposer'

type PendingMessage = { text: string; key: string }
function pendingMessage(raw: string | null): PendingMessage | null {
  try {
    const value = JSON.parse(raw || 'null')
    return value && typeof value.text === 'string' && typeof value.key === 'string' ? value : null
  } catch { return null }
}

export default function SwarmMainChat({ conversationId, projectId, identityKind, onSent, workPaused = false }: {
  conversationId: string; projectId?: string; identityKind?: string; onSent: () => Promise<void>; workPaused?: boolean
}) {
  const { t } = useI18n(), node = useCurrentNodeId()
  const scope = nodeApi('/agent/conversations/' + encodeURIComponent(conversationId))
  const thread = useAgentThread(conversationId, '', node)
  const draftKey = 'roami.swarm.main.draft:' + scope
  const [draft, setDraft] = usePersistedViewState('swarm.main.draft:' + scope, draftKey, '', { policy: value => value ? 'draft' : 'view', parse: raw => raw, serialize: value => value || null })
  const pendingKey = 'roami.swarm.main.pending:' + scope
  const [pending, setPending] = usePersistedViewState<PendingMessage | null>('swarm.main.pending:' + scope, pendingKey, null, { policy: 'view', parse: pendingMessage })
  const pendingRef = useRef(pending); pendingRef.current = pending
  const [sending, setSending] = useState(false), [failed, setFailed] = useState(false)
  const alive = useRef(true), busy = useRef(false), latest = useRef({ scope, draft, projectId })
  latest.current = { scope, draft, projectId }
  const scroll = useRef<HTMLDivElement>(null), followLatest = useRef(true)
  const store = useWorkspaceStateStore()
  const view = useMemo(() => store.node(node).child('page', 'swarm.main', 'resource', conversationId), [store, node, conversationId])
  const position = useRef(view.get<number>('scroll'))
  const restored = useRef(false)
  const current = () => alive.current && latest.current.scope === scope && latest.current.projectId === projectId && nodeApi('/agent/conversations/' + encodeURIComponent(conversationId)) === scope
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  useLayoutEffect(() => {
    const pane = scroll.current
    return () => { if (pane && restored.current) view.set('scroll', pane.scrollTop, 'view') }
  }, [view])
  useLayoutEffect(() => {
    const pane = scroll.current
    if (!pane || !thread.view) return
    if (!restored.current && position.current != null) {
      pane.scrollTop = position.current
      followLatest.current = pane.scrollHeight - pane.scrollTop - pane.clientHeight < pane.clientHeight * 0.1
    } else if (followLatest.current) pane.scrollTop = pane.scrollHeight
    restored.current = true
  }, [thread.view])
  const send = async (text = draft, consumeDraft = true) => {
    const body = text.trim()
    if (!body || workPaused || busy.current || !conversationId || !current()) return false
    if (!pendingRef.current || pendingRef.current.text !== body) {
      pendingRef.current = { text: body, key: crypto.randomUUID() }
      setPending(pendingRef.current)
    }
    const request = pendingRef.current
    writePersisted(pendingKey, JSON.stringify(request))
    busy.current = true; setSending(true); setFailed(false)
    try {
      if (projectId) {
        const response = await api('GET', '/agent/conversations/' + encodeURIComponent(conversationId) + '/identity')
        const identity = response.data
        if (identityKind && identity?.kind !== identityKind || identity?.projectId !== projectId || identity?.conversationId !== conversationId) throw new Error('Main conversation changed')
      }
      if (!current()) return false
      await api('POST', '/agent/conversations/' + encodeURIComponent(conversationId) + '/messages', { requestKey: request.key, text: request.text, attachmentIds: [] })
      if (!current()) return false
      pendingRef.current = null; setPending(null); writePersisted(pendingKey, null)
      followLatest.current = true
      if (consumeDraft && latest.current.draft.trim() === body) setDraft('')
      thread.refresh(); void onSent().catch(() => {})
      return true
    } catch { if (current()) setFailed(true); return false }
    finally { busy.current = false; if (current()) setSending(false) }
  }
  const messages = thread.view?.messages || []
  const running = !!thread.view?.turns.some(turn => ['queued', 'running'].includes(turn.state))
  return <section className="swarm-chat swarm-main-conversation">
    <div className="swarm-chat-log" ref={scroll} onScroll={event => {
      const pane = event.currentTarget
      followLatest.current = pane.scrollHeight - pane.scrollTop - pane.clientHeight < pane.clientHeight * 0.1
    }}>
      <div className="swarm-conversation-messages">
      {thread.view?.page?.hasMore && <button type="button" className="tt-act" disabled={thread.loadingOlder} onClick={() => void thread.loadOlder()}>{t('swarm.conversation.earlierMessages')}</button>}
      <NativeConversation messages={messages} active={running} node={node} canAnswer={!sending && !workPaused} answer={text => send(text, false)} />
      {!messages.length && !thread.loading && <p className="swarm-note">{t('swarm.conversation.mainEmpty')}</p>}
      {(failed || thread.failed) && <p role="alert">{t('agent.requestFailed')}</p>}
      </div>
    </div>
    <ConversationComposer className="swarm-chat-composer" value={draft} onChange={setDraft} label={t('agent.message')} placeholder={t('swarm.conversation.mainPlaceholder')} disabled={!conversationId} send={{ label: t('common.send'), pending: sending, disabled: workPaused, onClick: () => void send() }} />
  </section>
}
