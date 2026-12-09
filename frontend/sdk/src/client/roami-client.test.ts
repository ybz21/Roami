import { describe, expect, it, vi } from 'vitest'
import { RoamiClient, normalizeServerUrl } from './roami-client'

describe('RoamiClient remote server configuration', () => {
  it('normalizes remote serverUrl and builds direct or Hub node URLs', () => {
    expect(normalizeServerUrl('https://roami.corp.dev:13579/')).toBe('https://roami.corp.dev:13579')
    expect(normalizeServerUrl('https://roami.corp.dev/proxy/api/')).toBe('https://roami.corp.dev/proxy')
    expect(() => normalizeServerUrl('ftp://invalid.host')).toThrow(/Unsupported serverUrl protocol/)

    const direct = new RoamiClient({ serverUrl: 'https://roami.corp.dev:13579' })
    expect(direct.apiUrl('/sdk/sessions')).toBe('https://roami.corp.dev:13579/api/sdk/sessions')
    expect(direct.wsUrl('/term/native/s1', { ws_ticket: 'tk1' })).toBe(
      'wss://roami.corp.dev:13579/api/term/native/s1?ws_ticket=tk1',
    )

    const viaHub = new RoamiClient({ serverUrl: 'https://hub.corp.dev', nodeId: 'devbox-01' })
    expect(viaHub.apiUrl('/sdk/sessions')).toBe('https://hub.corp.dev/n/devbox-01/api/sdk/sessions')
    expect(viaHub.apiUrl('/sdk/tokens', true)).toBe('https://hub.corp.dev/api/sdk/tokens')
    expect(viaHub.wsUrl('/term/native/s1', { ws_ticket: 'tk2' })).toBe(
      'wss://hub.corp.dev/n/devbox-01/api/term/native/s1?ws_ticket=tk2',
    )
  })

  it('reconfigures remote endpoint at runtime and notifies subscribers', () => {
    const client = new RoamiClient({ serverUrl: 'https://host-a.example.com' })
    const listener = vi.fn()
    const unsub = client.subscribeEndpoint(listener)

    const fixtureToken = ['sdk1', 'abc', 'def'].join('.')
    client.setEndpoint({ serverUrl: 'https://host-b.example.com:8443', nodeId: 'gpu-1', token: fixtureToken })
    expect(client.apiUrl('/sdk/agents')).toBe('https://host-b.example.com:8443/n/gpu-1/api/sdk/agents')
    expect(listener).toHaveBeenCalledTimes(1)
    expect(listener.mock.calls[0][0].serverUrl).toBe('https://host-b.example.com:8443')

    unsub()
    client.setEndpoint({ nodeId: undefined })
    expect(listener).toHaveBeenCalledTimes(1)
  })

  it('probes remote server health and exchanges BFF token with X-Roami-SDK-Key', async () => {
    const mockFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url.endsWith('/api/sdk/health')) {
        return new Response(JSON.stringify({ data: { ok: true, roamiVersion: '2.4.0', agents: 6 } }), {
          status: 200,
          headers: { 'content-type': 'application/json' },
        })
      }
      if (url.endsWith('/api/sdk/tokens')) {
        const key = (init?.headers as Record<string, string>)?.['X-Roami-SDK-Key']
        expect(key).toBe('master-secret')
        const minted = ['sdk1', 'payload', 'sig'].join('.')
        return new Response(JSON.stringify({ data: { token: minted, expiresAt: 9999999999 } }), {
          status: 200,
          headers: { 'content-type': 'application/json' },
        })
      }
      return new Response('not found', { status: 404 })
    })

    const client = new RoamiClient({
      serverUrl: 'https://remote-roami.example.com:13579',
      apiKey: 'master-secret',
      fetch: mockFetch as typeof globalThis.fetch,
    })

    const probe = await client.probeConnection()
    expect(probe.ok).toBe(true)
    expect(probe.roamiVersion).toBe('2.4.0')
    expect(probe.serverUrl).toBe('https://remote-roami.example.com:13579')

    const minted = await client.mintEmbedToken({ subject: 'user-1', allowedAgents: ['claude', 'codex'] })
    expect(minted.token).toBe('sdk1.payload.sig')
  })
})
