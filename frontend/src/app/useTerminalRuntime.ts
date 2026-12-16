import { useEffect, useMemo, useRef, useState } from 'react'
import { useNativeSessionList } from '../components/sessions/native-session-list'
import { nativeSessionRecord, nativeSessionId, unmanagedNativeSessions } from '../components/sessions/session-record'
import { useSessionNativeId } from '../components/sessions/session-label'
import { api } from '../api'
import type { useAgentKindInventory } from '../agent-kind'
import { currentNodeId, useCurrentNodeId } from '../components/cluster/node-url'
import { usePageEffect } from '../page-activity'
import { pollWhileVisible } from '../visible-poll'
import type { ClaudeInfo } from '../components/terminal/claude-info'
import { TermHandle, TermStatus } from '../components/terminal/Terminal'
import { useSessionOverview } from '../session-overview'

function sameProbe(a: ClaudeInfo | undefined, b: ClaudeInfo | undefined): boolean {
  if (a === b) return true
  if (!a || !b) return false
  const ks = new Set([...Object.keys(a), ...Object.keys(b)])
  for (const k of ks) if (a[k] !== b[k]) return false
  return true
}

const EMPTY_DETAILS: Record<string, ClaudeInfo> = {}

export function useTerminalRuntime(visible: string | null, inventory: ReturnType<typeof useAgentKindInventory>, { workspaceActivity = true } = {}) {
  const node = useCurrentNodeId()
  const [detailNode, setDetailNode] = useState(node)
  const [fontSize, setFontSize] = useState(13)
  const [statusMap, setStatusMap] = useState<Record<string, TermStatus>>({})
  const nativePrefixVisible = !!(visible && nativeSessionId(visible))
  const sessionOverview = useSessionOverview(workspaceActivity || (!!visible && !nativePrefixVisible))
  const session = visible ? sessionOverview.value.find(item => item.name === visible) : undefined
  const visibleNativeId = useSessionNativeId(visible) || session?.nativeSessionId || null
  const nativeVisible = !!(visible && visibleNativeId)
  const native = useNativeSessionList(workspaceActivity || nativePrefixVisible)
  const activityMap = useMemo(() => Object.fromEntries([...sessionOverview.value, ...unmanagedNativeSessions(native.value, sessionOverview.value).map(nativeSessionRecord)].map(item =>
    [item.name, { running: item.running, waiting: item.waiting, identity: 'identity' in item ? item.identity as string | undefined : undefined }])), [sessionOverview.value, native.value])
  const termRefs = useRef<Record<string, TermHandle | null>>({})
  const [claudeMap, setClaudeMap] = useState<Record<string, ClaudeInfo>>({})
  const [codexMap, setCodexMap] = useState<Record<string, ClaudeInfo>>({})
  const [openCodeMap, setOpenCodeMap] = useState<Record<string, ClaudeInfo>>({})

  if (detailNode !== node) {
    setDetailNode(node)
    setClaudeMap(EMPTY_DETAILS); setCodexMap(EMPTY_DETAILS); setOpenCodeMap(EMPTY_DETAILS)
  }

  const details = {
    claude: setClaudeMap,
    codex: setCodexMap,
    opencode: setOpenCodeMap,
  }
  const detailRefs = useRef(details)
  detailRefs.current = details
  const primary = visible ? inventory.value.kinds[visible] || (!inventory.loaded || inventory.failed ? session?.agent : undefined) : undefined
  const providers = visible && primary ? [primary, ...(inventory.value.alternatives[visible] || [])].join(' ') : ''
  const identity = session?.identity
  const confirmed = inventory.loaded && !inventory.failed
  const remembered = useRef(new Map<string, string>())
  useEffect(() => {
    if (!visible || nativeVisible) return
    const names = new Set(providers.split(' '))
    const previous = remembered.current.get(visible)
    const replaced = !!identity && !!previous && previous !== identity
    if (identity) remembered.current.set(visible, identity)
    for (const [kind, setMap] of Object.entries(detailRefs.current)) {
      if (replaced || (confirmed && !names.has(kind))) setMap(map => {
        if (!(visible in map)) return map
        const next = { ...map }; delete next[visible]
        return next
      })
    }
  }, [visible, nativeVisible, identity, providers, confirmed])

  usePageEffect(() => {
    if (!visible || nativeVisible || !providers) return
    const names = providers.split(' ').filter((kind): kind is keyof typeof details =>
      kind === 'claude' || kind === 'codex' || kind === 'opencode')
    if (!names.length) return
    const load = pollWhileVisible(async signal => {
      for (const kind of names) {
        if (signal.aborted || currentNodeId() !== node) return
        const setMap = detailRefs.current[kind]
        const { data } = await api('GET', `/sessions/${encodeURIComponent(visible)}/${kind}`, undefined, { signal })
        if (signal.aborted || currentNodeId() !== node || !data) return
        setMap(m => sameProbe(m[visible], data) ? m : { ...m, [visible]: data })
      }
    }, 5000)
    return load.stop
  }, [visible, nativeVisible, providers, node, identity])

  const rename = (oldName: string, newName: string) => {
    setStatusMap((m) => {
      if (!(oldName in m)) return m
      const { [oldName]: oldValue, ...rest } = m
      return { ...rest, [newName]: oldValue }
    })
    setClaudeMap((m) => {
      if (!(oldName in m)) return m
      const { [oldName]: oldValue, ...rest } = m
      return { ...rest, [newName]: oldValue }
    })
    setCodexMap((m) => {
      if (!(oldName in m)) return m
      const { [oldName]: oldValue, ...rest } = m
      return { ...rest, [newName]: oldValue }
    })
    setOpenCodeMap((m) => {
      if (!(oldName in m)) return m
      const { [oldName]: oldValue, ...rest } = m
      return { ...rest, [newName]: oldValue }
    })
    if (termRefs.current[oldName]) {
      termRefs.current[newName] = termRefs.current[oldName]
      delete termRefs.current[oldName]
    }
  }
  const setStatus = (name: string, status: TermStatus) => setStatusMap((m) => ({ ...m, [name]: status }))
  return { fontSize, setFontSize, statusMap, setStatus, activityMap, termRefs, claudeMap, codexMap, openCodeMap, rename }
}
