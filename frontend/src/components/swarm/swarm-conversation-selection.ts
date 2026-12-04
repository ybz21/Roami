import { useLayoutEffect, useMemo, useRef } from 'react'
import { useViewState, useWorkspaceStateStore } from '../../view-state'
import { readPersisted, writePersisted } from '../../workspace-state'

type Selection = { recipient: string; handledRequest?: string }

function readSelection(key: string) {
  const versionKey = key + ':v2'
  const saved = readPersisted(key)
  if (readPersisted(versionKey)) return saved || 'group'
  // Earlier builds stored the old Main default before the user chose anything.
  const recipient = saved === 'main' ? 'group' : saved || 'group'
  writePersisted(versionKey, '1')
  writePersisted(key, recipient)
  return recipient
}

export function useSwarmConversationSelection(key: string, mainRequest?: string) {
  const store = useWorkspaceStateStore()
  const scope = useMemo(() => store.scope('swarm-conversation'), [store])
  const hadSelection = scope.has(key)
  const [selection, setSelection] = useViewState<Selection>(key, { recipient: 'group' }, { scope, policy: 'view' })
  const requestKey = key + ':main-request'
  const loaded = useRef(new Set<string>())
  useLayoutEffect(() => {
    if (!loaded.current.has(key)) {
      loaded.current.add(key)
      if (!hadSelection) {
        const stored = { recipient: readSelection(key), handledRequest: readPersisted(requestKey) || undefined }
        if (!mainRequest || stored.handledRequest === mainRequest) { setSelection(stored); return }
        writePersisted(requestKey, mainRequest)
        setSelection({ ...stored, recipient: 'main', handledRequest: mainRequest })
        return
      }
    }
    if (!mainRequest || selection.handledRequest === mainRequest) return
    writePersisted(requestKey, mainRequest)
    setSelection(current => ({ ...current, recipient: 'main', handledRequest: mainRequest }))
  }, [key, requestKey, mainRequest, selection.handledRequest, hadSelection, setSelection])
  const value = mainRequest && selection.handledRequest !== mainRequest ? 'main' : selection.recipient
  const select = (recipient: string) => {
    writePersisted(key, recipient)
    setSelection(current => ({ ...current, recipient }))
  }
  return [value, select] as const
}
