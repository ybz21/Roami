import { useEffect, useRef, useState } from 'react'
import { api } from '../../api'
import { nodeApi } from '../cluster/node-url'
import { useAgentData } from '../agent/workspace/useAgentData'

export type PrivateSwarmMessage = {
  id: number
  text: string
  createdMs: number
  workId: string | null
  taskRevision: number | null
  taskId: string | null
  recipientMemberId: string
  author?: string
  authorKind?: string
  authorMemberId?: string | null
  recipientName?: string | null
}
type PrivatePage = { items: PrivateSwarmMessage[]; nextBefore: number | null }

export function useSwarmPrivateMessages(swarmId: string, memberId: string) {
  const path = `/agent/swarms/${encodeURIComponent(swarmId)}/members/${encodeURIComponent(memberId)}/messages?limit=30`
  const scope = nodeApi(path)
  const first = useAgentData<PrivatePage>(path, 0)
  const [older, setOlder] = useState<PrivateSwarmMessage[]>([])
  const [cursor, setCursor] = useState<number | null | undefined>()
  const [loadingMore, setLoadingMore] = useState(false)
  const [moreFailed, setMoreFailed] = useState(false)
  const pending = useRef<AbortController>()
  useEffect(() => () => pending.current?.abort(), [scope])
  const supported = !first.failed && Array.isArray(first.value?.items)
  const before = cursor === undefined ? first.value?.nextBefore : cursor
  const loadEarlier = async () => {
    if (!before || pending.current || !supported) return
    const controller = new AbortController()
    pending.current = controller
    setLoadingMore(true); setMoreFailed(false)
    try {
      const result = await api('GET', path + '&before=' + encodeURIComponent(before), undefined, { signal: controller.signal })
      if (!controller.signal.aborted && nodeApi(path) === scope) {
        const page = result.data as PrivatePage
        setOlder(current => [...current, ...page.items])
        setCursor(page.nextBefore === before ? null : page.nextBefore)
      }
    } catch { if (!controller.signal.aborted && nodeApi(path) === scope) setMoreFailed(true) }
    finally {
      if (pending.current === controller) {
        pending.current = undefined
        if (!controller.signal.aborted) setLoadingMore(false)
      }
    }
  }
  const current = Array.isArray(first.value?.items) ? first.value.items : []
  const records = [...new Map([...older, ...current].filter(item =>
    (item?.recipientMemberId === memberId || item?.authorMemberId === memberId)
    && Number.isSafeInteger(item.id)
    && typeof item.text === 'string' && Number.isFinite(new Date(item.createdMs).getTime()))
    .map(item => [item.id, item])).values()].sort((a, b) => a.id - b.id)
  return { supported, loading: first.loading, records, hasEarlier: !!before, loadingMore, moreFailed, loadEarlier, refresh: first.refresh }
}
