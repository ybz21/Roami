// @vitest-environment jsdom
import React from 'react'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.fn()
vi.mock('../../../api', () => ({
  api: (...args: unknown[]) => apiMock(...args),
}))

let mockPhone = false
vi.mock('../../../layout', () => ({
  useLayout: () => ({
    size: mockPhone ? 'compact' : 'large',
    phone: mockPhone,
    desktop: !mockPhone,
    landscape: false,
    coarse: mockPhone,
    keyboard: 0,
    reducedMotion: false,
  }),
}))

vi.mock('../../../theme', () => ({
  useThemeMode: () => ({ mode: 'dark', setMode: vi.fn() }),
}))

import { I18nProvider } from '../../../i18n'
import type { TownSceneCallbacks, TownSceneController } from '../town-scene'
import {
  applyCityDelta,
  buildVisitWsUrl,
  CityPlazaModal,
  findPrivateFields,
  generateInviteCode,
  hasPrivateFields,
  sanitizePublicPlacement,
  sanitizePublicSnapshot,
  toReadonlyTownState,
  TownVisitClient,
  TownVisitView,
  VisitingSettingsModal,
  type PublicCitySnapshot,
  type PublicCitySummary,
  type VisitConnectionState,
  type VisitingConfig,
  type WebSocketLike,
} from './index'

class MockWebSocket implements WebSocketLike {
  public readyState = 0 // CONNECTING
  public readonly url: string
  public sent: string[] = []
  public closedWith: { code?: number; reason?: string } | null = null
  private listeners = new Map<string, Set<(ev: any) => void>>()

  constructor(url: string) {
    this.url = url
  }

  addEventListener(type: string, listener: (ev: any) => void): void {
    let set = this.listeners.get(type)
    if (!set) {
      set = new Set()
      this.listeners.set(type, set)
    }
    set.add(listener)
  }

  removeEventListener(type: string, listener: (ev: any) => void): void {
    this.listeners.get(type)?.delete(listener)
  }

  send(data: string): void {
    this.sent.push(data)
  }

  close(code?: number, reason?: string): void {
    this.readyState = 3 // CLOSED
    this.closedWith = { code, reason }
  }

  listenerCount(type: string): number {
    return this.listeners.get(type)?.size ?? 0
  }

  emitOpen(): void {
    this.readyState = 1 // OPEN
    for (const fn of Array.from(this.listeners.get('open') ?? [])) fn({})
  }

  emitMessage(payload: unknown): void {
    const data = typeof payload === 'string' ? payload : JSON.stringify(payload)
    for (const fn of Array.from(this.listeners.get('message') ?? [])) fn({ data })
  }

  emitClose(code = 1006, reason = ''): void {
    this.readyState = 3
    for (const fn of Array.from(this.listeners.get('close') ?? [])) fn({ code, reason })
  }
}

function makeRawSnapshotWithSecrets(): Record<string, unknown> {
  return {
    cityId: 'city-alpha',
    cityName: 'Cloud Harbor project:secret-repo PR #999 /home/ai/private',
    handle: '@alice_dev!',
    seed: 20261226,
    version: 5,
    level: 7,
    livability: 84,
    unlockedDistricts: ['chunk_3_3', 'chunk_4_3', 'invalid_district'],
    roads: [
      { x: 52, z: 52, kind: 'asphalt' },
      { x: 53, z: 52, kind: 'bridge' },
    ],
    placements: [
      {
        id: 'b-1',
        x: 50,
        z: 50,
        w: 1,
        h: 1,
        modelId: 'residencial/casa_simples',
        tier: 2,
        rot: 1,
        builtAt: 1700000000000,
        // Private host fields that must be stripped:
        label: 'Secret Session HQ',
        investedCredits: 999,
        locked: true,
        buildingBindings: { 'b-1': 'swarm:secret-swarm' },
      },
    ],
    // Forbidden host-private sections:
    districtBindings: { chunk_3_3: 'proj-secret-wallet' },
    buildingBindings: { 'b-1': 'session:abc-123' },
    settledDays: { '2026-12-29': { commits: 12, creditsEarned: 150 } },
    balance: { credits: 5000, compute: 300, reputation: 80 },
    inventory: [{ id: 's-1', modelId: 'comercial/escritorio', tier: 1, investedCredits: 100 }],
    pendingBlueprints: [{ id: 'bp-1', summary: 'secret plan' }],
    commits: ['fix secret key'],
    visitorCount: 3,
  }
}

function makeCleanSnapshot(): PublicCitySnapshot {
  return {
    cityId: 'city-alpha',
    cityName: 'Cloud Harbor',
    handle: 'alice',
    seed: 20261226,
    version: 5,
    mapSize: 128,
    chunkSize: 16,
    level: 7,
    livability: 84,
    unlockedDistricts: ['chunk_3_3'],
    roads: [{ x: 52, z: 52, kind: 'asphalt' }],
    placements: [
      {
        id: 'b-1',
        x: 50,
        z: 50,
        w: 1,
        h: 1,
        modelId: 'residencial/casa_simples',
        tier: 1,
        rot: 0,
      },
    ],
    visitorCount: 2,
  }
}

function renderWithProviders(node: React.ReactElement) {
  return render(React.createElement(I18nProvider, null, node))
}

describe('Phase 7 City Visiting', () => {
  beforeEach(() => {
    mockPhone = false
    apiMock.mockReset()
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  describe('Sanitization & privacy boundary', () => {
    it('strips all forbidden host private fields from snapshots and placements', () => {
      const raw = makeRawSnapshotWithSecrets()
      expect(hasPrivateFields(raw)).toBe(true)
      expect(findPrivateFields(raw)).toEqual(
        expect.arrayContaining([
          'districtBindings',
          'buildingBindings',
          'settledDays',
          'balance',
          'inventory',
          'pendingBlueprints',
          'commits',
          'placements[0].label',
          'placements[0].investedCredits',
          'placements[0].locked',
        ]),
      )

      const sanitized = sanitizePublicSnapshot(raw)
      expect(hasPrivateFields(sanitized)).toBe(false)
      expect(findPrivateFields(sanitized)).toEqual([])

      expect(sanitized.cityId).toBe('city-alpha')
      expect(sanitized.cityName).toBe('Cloud Harbor')
      expect(sanitized.cityName).not.toContain('secret-repo')
      expect(sanitized.cityName).not.toContain('999')
      expect(sanitized.cityName).not.toContain('/home/ai')
      expect(sanitized.handle).toBe('alice_dev')
      expect(sanitized.unlockedDistricts).toEqual(['chunk_3_3', 'chunk_4_3'])
      expect(sanitized.placements).toHaveLength(1)
      expect(sanitized.placements[0]).toEqual({
        id: 'b-1',
        x: 50,
        z: 50,
        w: 1,
        h: 1,
        modelId: 'residencial/casa_simples',
        tier: 2,
        rot: 1,
      })

      const rawPlacementOnly = sanitizePublicPlacement({
        id: 'b-2',
        x: 51,
        z: 51,
        w: 2,
        h: 2,
        modelId: 'comercial/escritorio',
        tier: 3,
        rot: 2,
        label: 'Private Swarm Name',
        investedCredits: 500,
        locked: true,
      })
      expect(rawPlacementOnly).not.toBeNull()
      expect(hasPrivateFields(rawPlacementOnly)).toBe(false)
    })

    it('projects sanitized snapshot to read-only TownState with zeroed private ledgers', () => {
      const state = toReadonlyTownState(makeCleanSnapshot())
      expect(state.balance).toEqual({ credits: 0, compute: 0, reputation: 0 })
      expect(state.settledDays).toEqual({})
      expect(state.inventory).toEqual([])
      expect(state.districtBindings).toBeUndefined()
      expect(state.buildingBindings).toBeUndefined()
      expect(state.placements[0].label).toBeUndefined()
      expect(state.placements[0].investedCredits).toBe(0)
    })
  })

  describe('TownVisitClient WebSocket lifecycle', () => {
    it('builds default and custom relay WebSocket URLs with optional invite code', () => {
      const defaultUrl = buildVisitWsUrl('city 1', { invite: 'AB12' })
      expect(defaultUrl).toContain('/api/city-relay/visit/city%201?inviteCode=AB12')

      const customHttps = buildVisitWsUrl('city-9', {
        relayBaseUrl: 'https://relay.roami.dev/',
        invite: 'XYZ9',
      })
      expect(customHttps).toBe('wss://relay.roami.dev/api/city-relay/visit/city-9?inviteCode=XYZ9')

      const customWs = buildVisitWsUrl('city-9', {
        relayBaseUrl: 'wss://relay.roami.dev/api/city-relay',
      })
      expect(customWs).toBe('wss://relay.roami.dev/api/city-relay/visit/city-9')
    })

    it('receives city.snapshot, merges live city.delta events, sends visit.react, and cleans up on close()', () => {
      const sockets: MockWebSocket[] = []
      const states: VisitConnectionState[] = []
      const snapshots: PublicCitySnapshot[] = []
      const deltas: Array<{ op: string; count: number; version: number }> = []

      const client = new TownVisitClient({
        cityId: 'city-alpha',
        invite: 'INV123',
        wsFactory: (url) => {
          const ws = new MockWebSocket(url)
          sockets.push(ws)
          return ws
        },
        reactCooldownMs: 1000,
        callbacks: {
          onStateChange: (st) => states.push(st),
          onSnapshot: (snap) => snapshots.push(snap),
          onDelta: (delta, next) =>
            deltas.push({ op: delta.op, count: next.placements.length, version: next.version }),
        },
      })

      client.connect()
      expect(sockets).toHaveLength(1)
      expect(sockets[0].url).toContain('/api/city-relay/visit/city-alpha?inviteCode=INV123')

      sockets[0].emitOpen()
      expect(states).toContain('connected')
      expect(JSON.parse(sockets[0].sent[0])).toEqual({
        type: 'visit.join',
        cityId: 'city-alpha',
        inviteCode: 'INV123',
      })

      // Snapshot arrives with private fields -> stripped automatically.
      sockets[0].emitMessage({ type: 'city.snapshot', data: makeRawSnapshotWithSecrets() })
      expect(snapshots).toHaveLength(1)
      expect(hasPrivateFields(snapshots[0])).toBe(false)
      expect(client.getSnapshot()?.placements).toHaveLength(1)

      // Live delta: place new building
      sockets[0].emitMessage({
        type: 'city.delta',
        data: {
          version: 6,
          op: 'place',
          placement: {
            id: 'b-2',
            x: 54,
            z: 54,
            w: 2,
            h: 2,
            modelId: 'comercial/escritorio',
            tier: 1,
            rot: 0,
            label: 'Must be stripped',
          },
          ts: 1700000001000,
        },
      })
      expect(client.getSnapshot()?.placements).toHaveLength(2)
      expect(hasPrivateFields(client.getSnapshot())).toBe(false)
      expect(deltas[0]).toEqual({ op: 'place', count: 2, version: 6 })

      // Live delta: move + upgrade + unlock district + road + remove
      sockets[0].emitMessage({
        type: 'city.delta',
        data: { version: 7, op: 'move', buildingId: 'b-2', x: 55, z: 56, rot: 2, ts: 1700000002000 },
      })
      expect(client.getSnapshot()?.placements.find((p) => p.id === 'b-2')).toMatchObject({
        x: 55,
        z: 56,
        rot: 2,
      })

      // Backend batch-style city.delta contract test (addedPlacements / removedPlacementIds / addedRoads / unlockedDistricts / cityLevel)
      sockets[0].emitMessage({
        type: 'city.delta',
        version: 8,
        cityLevel: 5,
        livability: 84,
        unlockedDistricts: ['chunk_2_3'],
        addedPlacements: [
          { id: 'b-batch', x: 58, z: 58, w: 1, h: 1, modelId: 'residencial/casa_simples', tier: 1, rot: 0, builtAt: 999 },
        ],
        addedRoads: [{ x: 58, z: 57, kind: 'asphalt' }],
        ts: 1700000002500,
      })
      expect(client.getSnapshot()?.version).toBe(8)
      expect(client.getSnapshot()?.level).toBe(5)
      expect(client.getSnapshot()?.unlockedDistricts).toContain('chunk_2_3')
      expect(client.getSnapshot()?.placements.some((p) => p.id === 'b-batch')).toBe(true)
      expect(hasPrivateFields(client.getSnapshot())).toBe(false)

      sockets[0].emitMessage({
        type: 'city.delta',
        data: { version: 8, op: 'upgrade', buildingId: 'b-2', tier: 3, ts: 1700000003000 },
      })
      expect(client.getSnapshot()?.placements.find((p) => p.id === 'b-2')?.tier).toBe(3)

      sockets[0].emitMessage({
        type: 'city.delta',
        data: {
          version: 9,
          op: 'road',
          roadsAdd: [{ x: 58, z: 58, kind: 'asphalt' }],
          roadsRemove: [{ x: 52, z: 52 }],
          ts: 1700000004000,
        },
      })
      expect(client.getSnapshot()?.roads).toEqual([
        { x: 53, z: 52, kind: 'bridge' },
        { x: 58, z: 57, kind: 'asphalt' },
        { x: 58, z: 58, kind: 'asphalt' },
      ])

      sockets[0].emitMessage({
        type: 'city.delta',
        data: { version: 10, op: 'unlock_district', districtId: 'chunk_3_4', ts: 1700000005000 },
      })
      expect(client.getSnapshot()?.unlockedDistricts).toContain('chunk_3_4')

      sockets[0].emitMessage({
        type: 'city.delta',
        data: { version: 11, op: 'remove', buildingId: 'b-2', ts: 1700000006000 },
      })
      expect(client.getSnapshot()?.placements).toHaveLength(2)

      // Send visit.react (succeeds once, throttled on immediate retry)
      expect(client.sendReact('sparkle')).toBe(true)
      expect(client.sendReact('heart')).toBe(false)
      const reactMsg = JSON.parse(sockets[0].sent[1])
      expect(reactMsg.type).toBe('visit.react')
      expect(reactMsg.cityId).toBe('city-alpha')
      expect(reactMsg.kind).toBe('sparkle')

      // close() detaches listeners, closes socket with 1000, and ignores later events
      client.close()
      expect(client.getState()).toBe('closed')
      expect(sockets[0].closedWith).toEqual({ code: 1000, reason: 'visitor_closed' })
      expect(sockets[0].listenerCount('message')).toBe(0)
      expect(sockets[0].listenerCount('close')).toBe(0)
      expect(client.sendReact('applause')).toBe(false)
    })

    it('reconnects with exponential backoff on abnormal close and cancels timer on close()', () => {
      vi.useFakeTimers()
      const sockets: MockWebSocket[] = []

      const client = new TownVisitClient({
        cityId: 'city-beta',
        reconnectBaseMs: 500,
        reconnectMaxMs: 4000,
        maxReconnectAttempts: 5,
        wsFactory: (url) => {
          const ws = new MockWebSocket(url)
          sockets.push(ws)
          return ws
        },
      })

      client.connect()
      expect(sockets).toHaveLength(1)

      // First drop -> 500ms delay
      sockets[0].emitClose(1006)
      expect(client.getState()).toBe('reconnecting')
      vi.advanceTimersByTime(499)
      expect(sockets).toHaveLength(1)
      vi.advanceTimersByTime(1)
      expect(sockets).toHaveLength(2)

      // Second drop -> 1000ms delay
      sockets[1].emitClose(1006)
      vi.advanceTimersByTime(999)
      expect(sockets).toHaveLength(2)
      vi.advanceTimersByTime(1)
      expect(sockets).toHaveLength(3)

      // Third drop -> cancel before 2000ms fires
      sockets[2].emitClose(1006)
      client.close()
      vi.advanceTimersByTime(10_000)
      expect(sockets).toHaveLength(3)
      expect(client.getState()).toBe('closed')
    })

    it('does not reconnect when relay rejects with fatal code 4003 (invalid invite)', () => {
      vi.useFakeTimers()
      const sockets: MockWebSocket[] = []
      const errors: string[] = []

      const client = new TownVisitClient({
        cityId: 'city-private',
        invite: 'WRONG',
        wsFactory: (url) => {
          const ws = new MockWebSocket(url)
          sockets.push(ws)
          return ws
        },
        callbacks: {
          onError: (code) => errors.push(code),
        },
      })

      client.connect()
      sockets[0].emitClose(4003, 'bad invite')
      vi.advanceTimersByTime(10_000)

      expect(sockets).toHaveLength(1)
      expect(client.getState()).toBe('error')
      expect(errors).toContain('INVITE_REJECTED')
    })

    it('applyCityDelta merges meta updates cleanly', () => {
      const next = applyCityDelta(makeCleanSnapshot(), {
        version: 12,
        op: 'meta',
        level: 9,
        livability: 92,
        visitorCount: 5,
        ts: 1700000010000,
      })
      expect(next.version).toBe(12)
      expect(next.level).toBe(9)
      expect(next.livability).toBe(92)
      expect(next.visitorCount).toBe(5)
    })
  })

  describe('VisitingSettingsModal three-tier switch', () => {
    it('loads config, toggles off -> invite -> public, generates invite code, and saves via PUT', async () => {
      const initial: VisitingConfig = {
        mode: 'off',
        cityName: 'Cloud Harbor',
        handle: 'alice',
        relayUrl: '',
        inviteCode: '',
        maxVisitors: 20,
        cityId: 'city-alpha',
        online: false,
        status: 'offline',
        visitorCount: 0,
      }

      const fetchConfig = vi.fn().mockResolvedValue(initial)
      const saveConfig = vi.fn().mockImplementation(async (draft) => ({
        ...initial,
        ...draft,
        online: draft.mode !== 'off',
        status: draft.mode !== 'off' ? 'online' : 'offline',
      }))
      const onSaved = vi.fn()
      const onClose = vi.fn()

      renderWithProviders(
        React.createElement(VisitingSettingsModal, {
          open: true,
          onClose,
          onSaved,
          fetchConfig,
          saveConfig,
        }),
      )

      await waitFor(() => expect(fetchConfig).toHaveBeenCalledTimes(1))

      const offRadio = document.querySelector('[data-mode="off"]') as HTMLButtonElement
      const inviteRadio = document.querySelector('[data-mode="invite"]') as HTMLButtonElement
      const publicRadio = document.querySelector('[data-mode="public"]') as HTMLButtonElement

      expect(offRadio.getAttribute('aria-checked')).toBe('true')
      expect(inviteRadio.getAttribute('aria-checked')).toBe('false')
      expect(publicRadio.getAttribute('aria-checked')).toBe('false')

      // Switch to invite mode -> auto-generates invite code and reveals invite controls
      fireEvent.click(inviteRadio)
      expect(inviteRadio.getAttribute('aria-checked')).toBe('true')

      const inputs = screen.getAllByRole('textbox') as HTMLInputElement[]
      // cityName, handle, relayUrl, inviteCode
      expect(inputs).toHaveLength(4)
      const firstCode = inputs[3].value
      expect(firstCode.length).toBeGreaterThanOrEqual(6)

      // Update city name & relay URL, switch to public mode, then save
      fireEvent.change(inputs[0], { target: { value: 'Starlight Bay' } })
      fireEvent.change(inputs[2], { target: { value: 'wss://relay.example.com' } })
      fireEvent.click(publicRadio)
      expect(publicRadio.getAttribute('aria-checked')).toBe('true')

      const saveBtn = document.querySelector('.town-visit-btn.primary') as HTMLButtonElement
      fireEvent.click(saveBtn)

      await waitFor(() => expect(saveConfig).toHaveBeenCalledTimes(1))
      expect(saveConfig).toHaveBeenCalledWith(
        expect.objectContaining({
          mode: 'public',
          cityName: 'Starlight Bay',
          handle: 'alice',
          relayUrl: 'wss://relay.example.com',
          inviteCode: firstCode,
          maxVisitors: 20,
        }),
      )
      expect(onSaved).toHaveBeenCalledTimes(1)
    })

    it('generates non-ambiguous invite codes of requested length', () => {
      const code = generateInviteCode(10)
      expect(code).toHaveLength(10)
      expect(/^[A-HJ-NP-Z2-9]{10}$/.test(code)).toBe(true)
    })
  })

  describe('CityPlazaModal online directory & direct join', () => {
    it('loads public cities, filters by query, and enters city on click or direct join', async () => {
      const cities: PublicCitySummary[] = [
        {
          cityId: 'city-1',
          cityName: 'Cloud Harbor',
          handle: 'alice',
          level: 8,
          livability: 91,
          visitorCount: 4,
          maxVisitors: 20,
          buildingCount: 42,
          online: true,
        },
        {
          cityId: 'city-2',
          cityName: 'Pine Valley',
          handle: 'bob',
          level: 3,
          livability: 76,
          visitorCount: 1,
          maxVisitors: 10,
          online: true,
        },
      ]

      const fetchCities = vi.fn().mockResolvedValue(cities)
      const onEnterCity = vi.fn()
      const onClose = vi.fn()

      renderWithProviders(
        React.createElement(CityPlazaModal, {
          open: true,
          onClose,
          onEnterCity,
          fetchCities,
        }),
      )

      await waitFor(() => expect(screen.getByText('Cloud Harbor')).toBeTruthy())
      expect(screen.getByText('Pine Valley')).toBeTruthy()

      // Search filters the list
      const searchInput = screen.getByRole('searchbox')
      fireEvent.change(searchInput, { target: { value: 'Pine' } })
      expect(screen.queryByText('Cloud Harbor')).toBeNull()
      expect(screen.getByText('Pine Valley')).toBeTruthy()

      // Click visit on Pine Valley
      const row = document.querySelector('[data-city-id="city-2"]')!
      const visitBtn = row.querySelector('button') as HTMLButtonElement
      fireEvent.click(visitBtn)
      expect(onEnterCity).toHaveBeenCalledWith('city-2', undefined)
      expect(onClose).toHaveBeenCalledTimes(1)
    })

    it('submits direct cityId and invite code', async () => {
      const fetchCities = vi.fn().mockResolvedValue([])
      const onEnterCity = vi.fn()
      const onClose = vi.fn()

      renderWithProviders(
        React.createElement(CityPlazaModal, {
          open: true,
          onClose,
          onEnterCity,
          fetchCities,
        }),
      )

      await waitFor(() => expect(fetchCities).toHaveBeenCalled())
      const [cityInput, inviteInput] = screen.getAllByRole('textbox')
      fireEvent.change(cityInput, { target: { value: 'city-secret' } })
      fireEvent.change(inviteInput, { target: { value: 'KEY777' } })

      const form = document.querySelector('form.town-plaza-direct') as HTMLFormElement
      fireEvent.submit(form)

      expect(onEnterCity).toHaveBeenCalledWith('city-secret', 'KEY777')
    })
  })

  describe('TownVisitView read-only 3D visiting viewport', () => {
    it('renders read-only HUD, merges live delta with fly-to, sends react, and disposes cleanly on unmount', async () => {
      const sockets: MockWebSocket[] = []
      const sceneDispose = vi.fn()
      const sceneSetRoads = vi.fn()
      const sceneSetPlacements = vi.fn()
      const sceneFlyToTile = vi.fn()
      let capturedCallbacks: TownSceneCallbacks | null = null

      const fakeScene = {
        setThemeMode: vi.fn(),
        setReducedMotion: vi.fn(),
        setCatalog: vi.fn(),
        setChunks: vi.fn(),
        setTerrain: vi.fn(),
        setRoads: sceneSetRoads,
        setPlacements: sceneSetPlacements,
        setSelectedBuilding: vi.fn(),
        setPickBuildings: vi.fn(),
        setGhostPreview: vi.fn(),
        flyToDistrict: vi.fn(),
        flyToTile: sceneFlyToTile,
        getViewportBounds: vi.fn(),
        dispose: sceneDispose,
      } as unknown as TownSceneController

      const { unmount } = renderWithProviders(
        React.createElement(TownVisitView, {
          cityId: 'city-alpha',
          inviteCode: 'PASS99',
          wsFactory: (url) => {
            const ws = new MockWebSocket(url)
            sockets.push(ws)
            return ws
          },
          sceneFactory: (_container, callbacks) => {
            capturedCallbacks = callbacks
            return fakeScene
          },
        }),
      )

      expect(sockets).toHaveLength(1)
      expect(screen.getByTestId('visit-readonly-badge')).toBeTruthy()
      // Confirm no editing/build/shop/demolish/ledger UI exists.
      expect(document.querySelector('.town-catalog-sidebar')).toBeNull()
      expect(document.querySelector('.town-layout-bar')).toBeNull()

      act(() => {
        sockets[0].emitOpen()
        sockets[0].emitMessage({ type: 'city.snapshot', data: makeRawSnapshotWithSecrets() })
      })

      await waitFor(() => expect(screen.getByText('Cloud Harbor')).toBeTruthy())
      expect(sceneSetPlacements).toHaveBeenCalled()
      expect(sceneSetRoads).toHaveBeenCalled()

      // Selecting a building shows read-only inspector without private label
      act(() => {
        capturedCallbacks?.onSelectBuilding('b-1')
      })
      const inspector = screen.getByTestId('visit-building-inspector')
      expect(inspector.textContent).not.toContain('Secret Session HQ')

      // Live delta renders activity toast and fly-to button triggers scene.flyToTile
      act(() => {
        sockets[0].emitMessage({
          type: 'city.delta',
          data: {
            version: 6,
            op: 'place',
            placement: {
              id: 'b-new',
              x: 56,
              z: 57,
              w: 1,
              h: 1,
              modelId: 'comercial/loja_simples',
              tier: 1,
              rot: 0,
            },
            ts: Date.now(),
          },
        })
      })

      const deltaFeed = screen.getByTestId('visit-delta-feed')
      const flyBtn = deltaFeed.querySelector('button') as HTMLButtonElement
      fireEvent.click(flyBtn)
      expect(sceneFlyToTile).toHaveBeenCalledWith(56, 57)

      // Send a lightweight reaction
      const reactDock = screen.getByTestId('visit-react-dock')
      const firstReactBtn = reactDock.querySelector('button') as HTMLButtonElement
      fireEvent.click(firstReactBtn)
      expect(sockets[0].sent.some((raw) => raw.includes('"visit.react"'))).toBe(true)

      // Unmount cleans up WebSocket and 3D scene completely
      unmount()
      expect(sockets[0].closedWith).toEqual({ code: 1000, reason: 'visitor_closed' })
      expect(sceneDispose).toHaveBeenCalledTimes(1)
    })

    it('renders desktop-only phone gate without connecting WebSocket or initializing WebGL on phones', () => {
      mockPhone = true
      const wsFactory = vi.fn()
      const sceneFactory = vi.fn()

      renderWithProviders(
        React.createElement(TownVisitView, {
          cityId: 'city-alpha',
          wsFactory,
          sceneFactory,
        }),
      )

      expect(screen.getByTestId('town-visit-phone-gate')).toBeTruthy()
      expect(wsFactory).not.toHaveBeenCalled()
      expect(sceneFactory).not.toHaveBeenCalled()
    })
  })
})
