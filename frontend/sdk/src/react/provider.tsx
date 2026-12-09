import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { RoamiClient, type RemoteEndpoint, type TokenProvider } from '../client'

export type SdkTheme = 'dark' | 'light' | 'auto'
export type SdkLocale = 'zh-CN' | 'en-US'

export interface RoamiContextValue {
  client: RoamiClient
  endpoint: RemoteEndpoint
  theme: SdkTheme
  locale: SdkLocale
}

const RoamiContext = createContext<RoamiContextValue | null>(null)

export interface RoamiProviderProps {
  /** Pre-configured RoamiClient instance (takes precedence over serverUrl/nodeId/token). */
  client?: RoamiClient
  /** Remote Roami server address, e.g. "https://roami.example.com:13579". */
  serverUrl?: string
  /** Optional Hub cluster node ID. */
  nodeId?: string
  /** Static EmbedToken or async token getter. */
  token?: TokenProvider
  credentials?: RequestCredentials
  theme?: SdkTheme
  locale?: SdkLocale
  children: ReactNode
}

export function RoamiProvider({
  client: providedClient,
  serverUrl,
  nodeId,
  token,
  credentials,
  theme = 'dark',
  locale = 'zh-CN',
  children,
}: RoamiProviderProps) {
  const client = useMemo(() => {
    if (providedClient) return providedClient
    if (!serverUrl) {
      throw new Error('RoamiProvider requires either `client` or `serverUrl`.')
    }
    return new RoamiClient({ serverUrl, nodeId, token, credentials })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [providedClient])

  useEffect(() => {
    if (providedClient || !serverUrl) return
    client.setEndpoint({ serverUrl, nodeId, token })
  }, [client, providedClient, serverUrl, nodeId, token])

  const [endpoint, setEndpoint] = useState<RemoteEndpoint>(() => client.getEndpoint())
  useEffect(() => {
    setEndpoint(client.getEndpoint())
    return client.subscribeEndpoint(setEndpoint)
  }, [client])

  const value = useMemo<RoamiContextValue>(
    () => ({ client, endpoint, theme, locale }),
    [client, endpoint, theme, locale],
  )

  return <RoamiContext.Provider value={value}>{children}</RoamiContext.Provider>
}

export function useRoamiContext(): RoamiContextValue {
  const ctx = useContext(RoamiContext)
  if (!ctx) {
    throw new Error('useRoamiContext must be used inside <RoamiProvider>.')
  }
  return ctx
}

export function useRoamiClient(): RoamiClient {
  return useRoamiContext().client
}
