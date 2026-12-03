import { useLayoutEffect, useMemo, useRef } from 'react'
import { useViewState, useWorkspaceStateStore } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'

type Selection = { recipient: string; handledRequest?: string }

export function useSwarmConversationSelection(key: string, mainRequest?: string) {
  const store = useWorkspaceStateStore()
  const scope = useMemo(() => store.scope('swarm-conversation'), [store])
  const [selection, setSelection] = useViewState<Selection>(key, { recipient: 'group' }, { scope, policy: 'view' })
  const requestKey = key + ':main-request'
  const loaded = useRef(new Set<string>())
  useLayoutEffect(() => {
    if (!loaded.current.has(key)) {
      loaded.current.add(key)
      const stored = { recipient: readPersisted(key) || 'group', handledRequest: readPersisted(requestKey) || undefined }
      if (!mainRequest || stored.handledRequest === mainRequest) { setSelection(stored); return }
      writePersisted(requestKey, mainRequest)
      setSelection({ ...stored, recipient: 'main', handledRequest: mainRequest })
      return
    }
    if (!mainRequest || selection.handledRequest === mainRequest) return
    writePersisted(requestKey, mainRequest)
    setSelection(current => ({ ...current, recipient: 'main', handledRequest: mainRequest }))
  }, [key, requestKey, mainRequest, selection.handledRequest, setSelection])
  const value = mainRequest && selection.handledRequest !== mainRequest ? 'main' : selection.recipient
  const select = (recipient: string) => {
    writePersisted(key, recipient)
    setSelection(current => ({ ...current, recipient }))
  }
  return [value, select] as const
}
