// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import type { OverviewItem } from '../../session-overview'
import { buildPreviewState, FALLBACK_CATALOG } from './catalog'
import {
  BuildingEntityProjection,
  DistrictProjectionPlaque,
  MAX_BUILDING_SESSIONS,
  selectBuildingSessions,
} from './EntityProjectionPanel'
import TownHud, { formatSimClockTime, TownSimDock } from './TownHud'
import TownInspector from './TownInspector'
import type { CityMetrics, WorldClockState } from './sim'
import type { BuildingInstance, TownState } from './types'

afterEach(() => {
  cleanup()
})

function makeSession(overrides: Partial<OverviewItem> & { name: string }): OverviewItem {
  return {
    label: overrides.name,
    lastActivity: 1000,
    dormant: false,
    running: false,
    waiting: false,
    agent: 'claude',
    ...overrides,
  }
}

describe('selectBuildingSessions', () => {
  it('caps production building sessions at 4, filters exited/dormant, and prioritizes running > waiting', () => {
    const sessions: OverviewItem[] = [
      makeSession({ name: 's-idle-1', lastActivity: 500 }),
      makeSession({ name: 's-exited', exited: true, running: true }),
      makeSession({ name: 's-dormant', dormant: true, running: false, waiting: false }),
      makeSession({ name: 's-wait-1', waiting: true, lastActivity: 200 }),
      makeSession({ name: 's-run-1', running: true, lastActivity: 100 }),
      makeSession({ name: 's-run-2', running: true, lastActivity: 300 }),
      makeSession({ name: 's-wait-2', waiting: true, lastActivity: 400 }),
      makeSession({ name: 's-idle-2', lastActivity: 600 }),
    ]

    const picked = selectBuildingSessions(sessions, {})
    expect(picked).toHaveLength(MAX_BUILDING_SESSIONS)
    expect(picked.map((s) => s.name)).toEqual(['s-run-2', 's-run-1', 's-wait-2', 's-wait-1'])
  })

  it('filters sessions by bound building or district projectKey', () => {
    const sessions: OverviewItem[] = [
      makeSession({ name: 's-a', projectKey: 'proj-a', running: true }),
      makeSession({ name: 's-b', projectKey: 'proj-b', running: true }),
    ]
    expect(selectBuildingSessions(sessions, { districtProjectId: 'proj-a' }).map((s) => s.name)).toEqual(['s-a'])
    expect(selectBuildingSessions(sessions, { buildingProjectId: 'proj-b', districtProjectId: 'proj-a' }).map((s) => s.name)).toEqual(['s-b'])
  })
})

describe('DistrictProjectionPlaque', () => {
  it('shows bound project name, navigates on click, and binds/unbinds districts', () => {
    const baseState: TownState = {
      ...buildPreviewState(),
      districtBindings: { chunk_3_3: 'proj-alpha' },
    }
    const onBindDistrict = vi.fn()
    const onNavigate = vi.fn()

    render(
      <I18nProvider>
        <DistrictProjectionPlaque
          state={baseState}
          focusCx={3}
          focusCz={3}
          projects={[
            { key: 'proj-alpha', name: 'Alpha Repo' },
            { key: 'proj-beta', name: 'Beta Repo' },
          ]}
          busy={false}
          previewMode={false}
          onBindDistrict={onBindDistrict}
          onNavigate={onNavigate}
        />
      </I18nProvider>,
    )

    // Clicking the bound project plaque navigates to #/projects/:id
    const openBtn = screen.getByRole('button', { name: /Alpha Repo/ })
    fireEvent.click(openBtn)
    expect(onNavigate).toHaveBeenCalledWith('#/projects/proj-alpha')

    // Open district binding popover and rebind to Beta Repo, then unbind
    fireEvent.click(screen.getByRole('button', { name: /片区项目投影|District Projections/ }))
    const select = screen.getByRole('combobox')
    fireEvent.change(select, { target: { value: 'proj-beta' } })
    fireEvent.click(screen.getByRole('button', { name: /^绑定项目$|^Bind Project$/ }))
    expect(onBindDistrict).toHaveBeenCalledWith('chunk_3_3', 'proj-beta')

    fireEvent.click(screen.getByRole('button', { name: /解绑项目|Unbind/ }))
    expect(onBindDistrict).toHaveBeenCalledWith('chunk_3_3', null)
  })
})

describe('BuildingEntityProjection & TownInspector', () => {
  const prodItem = FALLBACK_CATALOG.items.find((it) => it.prod) || FALLBACK_CATALOG.items[0]
  const building: BuildingInstance = {
    id: 'b-prod-1',
    x: 54,
    z: 54,
    w: prodItem.w,
    h: prodItem.h,
    modelId: prodItem.modelId,
    tier: 1,
    rot: 0,
    investedCredits: 120,
    builtAt: 1700000000,
  }

  it('shows up to 4 active sessions on production buildings and navigates to session on click', () => {
    const state: TownState = { ...buildPreviewState(), placements: [building] }
    const onNavigate = vi.fn()
    const onBindBuilding = vi.fn()
    const sessions = [
      makeSession({ name: 'sess-1', label: 'Fix Auth', agent: 'claude', running: true }),
      makeSession({ name: 'sess-2', label: 'Review PR', agent: 'codex', waiting: true }),
      makeSession({ name: 'sess-3', label: 'Build UI', agent: 'native', running: true }),
      makeSession({ name: 'sess-4', label: 'Run Tests', agent: 'claude', running: false }),
      makeSession({ name: 'sess-5', label: 'Overflow', agent: 'codex', running: false }),
    ]

    render(
      <I18nProvider>
        <TownInspector
          building={building}
          item={prodItem}
          state={state}
          projects={[]}
          swarms={[{ id: 'sw-1', name: 'Core Team', memberCount: 4, workingCount: 2 }]}
          sessions={sessions}
          busy={false}
          previewMode={false}
          onRelocate={vi.fn()}
          onRotate={vi.fn()}
          onStash={vi.fn()}
          onToggleLock={vi.fn()}
          onDemolish={vi.fn()}
          onBindBuilding={onBindBuilding}
          onNavigate={onNavigate}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    )

    expect(screen.getByText(/4\/4/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /Fix Auth/ }))
    expect(onNavigate).toHaveBeenCalledWith('#/inbox/sess-1')

    // Bind building to Swarm
    fireEvent.click(screen.getByRole('button', { name: /^绑定$|^Bind$/ }))
    expect(onBindBuilding).toHaveBeenCalledWith('b-prod-1', 'swarm', 'sw-1')
  })

  it('renders active Swarm HQ link and switches to Historical Monument when Swarm ends', () => {
    const state: TownState = {
      ...buildPreviewState(),
      placements: [building],
      buildingBindings: { 'b-prod-1': 'swarm:sw-archived' },
    }
    const onNavigate = vi.fn()
    const onBindBuilding = vi.fn()

    render(
      <I18nProvider>
        <BuildingEntityProjection
          building={building}
          item={prodItem}
          state={state}
          projects={[]}
          swarms={[{ id: 'sw-archived', name: 'Launch Squad', archived: true }]}
          sessions={[]}
          busy={false}
          previewMode={false}
          onBindBuilding={onBindBuilding}
          onNavigate={onNavigate}
        />
      </I18nProvider>,
    )

    expect(screen.getByText(/^(历史纪念碑|Historical Monument)$/)).toBeTruthy()
    expect(screen.getByText('Launch Squad')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: /进入 Swarm 群聊|Open Swarm Chat/ }))
    expect(onNavigate).toHaveBeenCalledWith('#/swarm/sw-archived')

    fireEvent.click(screen.getByRole('button', { name: /^解绑$|^Unbind$/ }))
    expect(onBindBuilding).toHaveBeenCalledWith('b-prod-1', '', '')
  })

  it('previews next evolution stage on the TownInspector upgrade button across Tier 1 -> 2 -> 3', () => {
    const powerItem = FALLBACK_CATALOG.items.find((it) => it.modelId === 'energia/subestacao')!
    const state: TownState = {
      ...buildPreviewState(),
      balance: { credits: 500, compute: 60, reputation: 15 },
    }
    const onUpgrade = vi.fn()

    const powerT1: BuildingInstance = {
      id: 'b-power-1',
      x: 52,
      z: 52,
      w: 2,
      h: 2,
      modelId: 'energia/subestacao',
      tier: 1,
      rot: 0,
      investedCredits: 45,
      builtAt: 1700000000,
    }

    const { rerender } = render(
      <I18nProvider>
        <TownInspector
          building={powerT1}
          item={powerItem}
          state={state}
          busy={false}
          previewMode={false}
          onRelocate={vi.fn()}
          onRotate={vi.fn()}
          onStash={vi.fn()}
          onToggleLock={vi.fn()}
          onUpgrade={onUpgrade}
          onDemolish={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    )

    const upgradeT2Btn = screen.getByRole('button', { name: /升级 T2 · 清洁燃气电站|Upgrade T2 · Clean Gas Power Plant/ })
    fireEvent.click(upgradeT2Btn)
    expect(onUpgrade).toHaveBeenCalledTimes(1)

    rerender(
      <I18nProvider>
        <TownInspector
          building={{ ...powerT1, tier: 2, investedCredits: 113 }}
          item={powerItem}
          state={state}
          busy={false}
          previewMode={false}
          onRelocate={vi.fn()}
          onRotate={vi.fn()}
          onStash={vi.fn()}
          onToggleLock={vi.fn()}
          onUpgrade={onUpgrade}
          onDemolish={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    )

    expect(screen.getByText(/^(清洁燃气电站|Clean Gas Power Plant)$/)).toBeTruthy()
    expect(
      screen.getByRole('button', { name: /升级 T3 · 山脊风力清洁电站|Upgrade T3 · Clean Wind Power Farm/ }),
    ).toBeTruthy()

    rerender(
      <I18nProvider>
        <TownInspector
          building={{ ...powerT1, tier: 3, investedCredits: 248 }}
          item={powerItem}
          state={state}
          busy={false}
          previewMode={false}
          onRelocate={vi.fn()}
          onRotate={vi.fn()}
          onStash={vi.fn()}
          onToggleLock={vi.fn()}
          onUpgrade={onUpgrade}
          onDemolish={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    )

    expect(screen.getByText(/^(山脊风力清洁电站|Clean Wind Power Farm)$/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /升级 T|Upgrade T/ })).toBeNull()
  })
})

describe('TownHud Phase 4 simulation bar', () => {
  it('formats clock time and wires speed, pause, metrics, and heatmap switcher', () => {
    expect(formatSimClockTime(14.5)).toBe('14:30')
    expect(formatSimClockTime(0)).toBe('00:00')

    const state = buildPreviewState()
    const clock: WorldClockState = {
      day: 3,
      timeOfDay: 0.604,
      hour: 14.5,
      phase: 'day',
      sunElevation: 0.8,
      daylight: 0.9,
      totalGameMinutes: 3750,
      speed: 2,
      paused: false,
      lastRealMs: 0,
    }
    const metrics: CityMetrics = {
      population: 128,
      jobs: 96,
      powerSupply: 120,
      powerDemand: 80,
      waterSupply: 100,
      waterDemand: 70,
      computeSupply: 90,
      computeDemand: 60,
      commsSupply: 55,
      commsDemand: 40,
      wasteCapacity: 80,
      wasteDemand: 40,
      utilities: {
        power: { supply: 120, demand: 80, ratio: 1.5, status: 'ok' },
        computeGrid: { supply: 90, demand: 60, ratio: 1.5, status: 'ok' },
        comms: { supply: 55, demand: 40, ratio: 1.375, status: 'ok' },
        water: { supply: 100, demand: 70, ratio: 1.429, status: 'ok' },
      },
      livability: 84,
      congestion: 0.18,
      roadCoverage: 0.95,
      powerCoverage: 0.92,
      waterCoverage: 0.9,
      prosperityMultiplier: 1.35,
      rotorSpeedFactor: 1.1,
      alerts: [],
    }
    const onSelectHeatmap = vi.fn()

    const onSelectUtility = vi.fn()
    render(
      <I18nProvider>
        <TownHud
          state={state}
          highlightProd={false}
          onToggleHighlightProd={vi.fn()}
          layoutMode={false}
          onToggleLayoutMode={vi.fn()}
          mapOpen={false}
          onToggleMap={vi.fn()}
          onUndo={vi.fn()}
          canUndo={false}
          busy={false}
          previewMode={false}
          catalogOpen={true}
          onToggleCatalog={vi.fn()}
          onOpenInventory={vi.fn()}
        />
        <TownSimDock
          simClock={clock}
          simMetrics={metrics}
          heatmapLayer="power"
          onSelectHeatmap={onSelectHeatmap}
          onSelectUtility={onSelectUtility}
        />
      </I18nProvider>,
    )

    expect(screen.getByText(/^14:30\s+UTC([+-]\d+(?::\d{2})?)?$/)).toBeTruthy()
    expect(screen.getByText('128')).toBeTruthy()
    expect(screen.getByText('84%')).toBeTruthy()
    expect(screen.getByText('1.35×')).toBeTruthy()

    const pair = document.querySelector('.town-utility-pair')
    expect(pair).toBeTruthy()
    const powerBtn = pair?.querySelector('button[data-utility="power"]')
    const computeBtn = pair?.querySelector('button[data-utility="computeGrid"]')
    const commsBtn = document.querySelector('button[data-utility="comms"]')
    const waterBtn = document.querySelector('button[data-utility="water"]')
    expect(powerBtn?.getAttribute('data-status')).toBe('ok')
    expect(computeBtn?.getAttribute('data-status')).toBe('ok')
    expect(commsBtn?.getAttribute('data-status')).toBe('ok')
    expect(waterBtn?.getAttribute('data-status')).toBe('ok')

    fireEvent.click(powerBtn!)
    fireEvent.click(computeBtn!)
    fireEvent.click(commsBtn!)
    fireEvent.click(waterBtn!)
    expect(onSelectUtility).toHaveBeenNthCalledWith(1, 'power')
    expect(onSelectUtility).toHaveBeenNthCalledWith(2, 'computeGrid')
    expect(onSelectUtility).toHaveBeenNthCalledWith(3, 'comms')
    expect(onSelectUtility).toHaveBeenNthCalledWith(4, 'water')

    // Real-time dock exposes no manual pause or speed-multiplier controls.
    expect(screen.queryByRole('button', { name: '1×' })).toBeNull()
    expect(screen.queryByRole('button', { name: '2×' })).toBeNull()
    expect(screen.queryByRole('button', { name: '4×' })).toBeNull()
    expect(screen.queryByRole('button', { name: /暂停|Pause/ })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: /^电力$|^Power$/ }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /交通|Traffic/ }))
    expect(onSelectHeatmap).toHaveBeenCalledWith('traffic')
  })

  it('displays local real-time with timezone offset and full IANA tooltip when in realtime mode', () => {
    const sampleDate = new Date(2026, 11, 30, 11, 29, 0)
    const realtimeClock: WorldClockState = {
      day: 1,
      timeOfDay: (11 + 29 / 60) / 24,
      hour: Number((11 + 29 / 60).toFixed(6)),
      phase: 'day',
      sunElevation: 0.95,
      daylight: 1,
      totalGameMinutes: 689,
      speed: 1,
      paused: false,
      lastRealMs: sampleDate.getTime(),
      realtime: true,
    }

    render(
      <I18nProvider>
        <TownSimDock simClock={realtimeClock} />
      </I18nProvider>,
    )

    const clockText = screen.getByText(/^11:29\s+UTC([+-]\d+(?::\d{2})?)?$/)
    expect(clockText).toBeTruthy()
    const clockPill = clockText.closest('.town-sim-clock')
    expect(clockPill?.getAttribute('title')).toMatch(/UTC/)
  })
})
