import { useCallback, useEffect, useState } from 'react'
import type { ConnectionProbe, RemoteEndpoint } from '../client'
import { useRoamiContext } from './provider'

export interface RemoteConnectionState {
  endpoint: RemoteEndpoint
  status: 'idle' | 'checking' | 'connected' | 'error'
  probe: ConnectionProbe | null
  check: () => Promise<ConnectionProbe>
  configure: (next: Partial<RemoteEndpoint>) => Promise<ConnectionProbe>
}

/** Monitors and reconfigures the remote Roami server URL, Hub nodeId, and token at runtime. */
export function useRemoteConnection(autoProbe = true): RemoteConnectionState {
  const { client, endpoint } = useRoamiContext()
  const [status, setStatus] = useState<'idle' | 'checking' | 'connected' | 'error'>('idle')
  const [probe, setProbe] = useState<ConnectionProbe | null>(null)

  const check = useCallback(async () => {
    setStatus('checking')
    const result = await client.probeConnection()
    setProbe(result)
    setStatus(result.ok ? 'connected' : 'error')
    return result
  }, [client])

  const configure = useCallback(async (next: Partial<RemoteEndpoint>) => {
    client.setEndpoint(next)
    return check()
  }, [client, check])

  useEffect(() => {
    if (!autoProbe) return
    void check()
  }, [autoProbe, endpoint.serverUrl, endpoint.nodeId, check])

  return { endpoint, status, probe, check, configure }
}
