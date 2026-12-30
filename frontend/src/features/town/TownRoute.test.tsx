// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

let mockPhone = false
vi.mock('../../layout', () => ({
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

vi.mock('../../theme', () => ({
  useThemeMode: () => ({ mode: 'dark', setMode: vi.fn() }),
}))

vi.mock('../../session-overview', () => ({
  useSessionOverview: () => ({ value: [], loaded: true, error: null, refresh: vi.fn(), closingNames: new Set() }),
}))

const mockDispose = vi.fn()
const mockSetHighlightProduction = vi.fn()
const mockSetCityLevel = vi.fn()
const mockFlyToDistrict = vi.fn()
const mockSetWorldHour = vi.fn()
vi.mock('./town-scene', () => ({
  tileToWorldCenter: () => ({ x: 0, z: 0 }),
  TownSceneController: vi.fn().mockImplementation(() => ({
    setThemeMode: vi.fn(),
    setReducedMotion: vi.fn(),
    setCatalog: vi.fn(),
    setTerrain: vi.fn(),
    setChunks: vi.fn(),
    setRoads: vi.fn(),
    setPlacements: vi.fn(),
    setCityLevel: mockSetCityLevel,
    setSelectedBuilding: vi.fn(),
    setPickBuildings: vi.fn(),
    setHighlightProduction: mockSetHighlightProduction,
    setWorldHour: mockSetWorldHour,
    setGhostPreview: vi.fn(),
    flyToDistrict: mockFlyToDistrict,
    getViewportBounds: () => ({
      minTileX: 48,
      maxTileX: 64,
      minTileZ: 48,
      maxTileZ: 64,
      focusTileX: 56,
      focusTileZ: 56,
      focusCx: 3,
      focusCz: 3,
      distance: 28,
      zoomTier: 'street',
    }),
    projectWorldToScreen: () => ({ x: 100, y: 100, visible: true }),
    getCameraSnapshot: () => ({ pos: [22, 24, 24], target: [0, 0, 0] }),
    dispose: mockDispose,
  })),
}))

vi.mock('../../api', () => ({
  api: vi.fn().mockRejectedValue(Object.assign(new Error('HTTP 404'), { status: 404 })),
}))

import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider } from '../../view-state'
import TownRoute from './TownRoute'
import { TownSceneController } from './town-scene'

describe('TownRoute desktop gate and workspace', () => {
  beforeEach(() => {
    mockPhone = false
    mockDispose.mockClear()
    mockSetHighlightProduction.mockClear()
    mockSetCityLevel.mockClear()
    mockSetWorldHour.mockClear()
    vi.mocked(TownSceneController).mockClear()
  })

  afterEach(() => {
    cleanup()
  })

  it('renders desktop-only notice on phones without initializing Three.js', () => {
    mockPhone = true
    render(
      <I18nProvider>
        <WorkspaceStateProvider>
          <TownRoute />
        </WorkspaceStateProvider>
      </I18nProvider>,
    )

    expect(screen.getByTestId('town-phone-gate')).toBeTruthy()
    expect(TownSceneController).not.toHaveBeenCalled()
  })

  it('mounts 3D workspace on desktop, toggles highlight production, and disposes on unmount', async () => {
    mockPhone = false
    const { unmount } = render(
      <I18nProvider>
        <WorkspaceStateProvider>
          <TownRoute />
        </WorkspaceStateProvider>
      </I18nProvider>,
    )

    await waitFor(() => {
      expect(TownSceneController).toHaveBeenCalledTimes(1)
    })

    // Full 209-item catalog tab is rendered in preview fallback mode.
    expect(screen.getByRole('tab', { name: /209/ })).toBeTruthy()
    expect(mockSetCityLevel).toHaveBeenCalledWith(4)

    // Plan A wallet: only 2 topbar chips (Funds + Reputation), zero wallet Compute chip or catalog compute price.
    expect(document.querySelectorAll('.town-topbar-center .town-resource-chip')).toHaveLength(2)
    expect(document.querySelector('.town-resource-chip.credits')).toBeTruthy()
    expect(document.querySelector('.town-resource-chip.reputation')).toBeTruthy()
    expect(document.querySelector('.town-resource-chip.compute')).toBeNull()
    expect(document.querySelector('.town-item-cost-compute')).toBeNull()

    // 4 utilities: Power + Compute paired inside .town-utility-pair, followed by Comms and Water.
    const pair = document.querySelector('.town-utility-pair')
    expect(pair).toBeTruthy()
    const powerUtilityBtn = pair?.querySelector('button[data-utility="power"]')
    const computeUtilityBtn = pair?.querySelector('button[data-utility="computeGrid"]')
    const commsUtilityBtn = document.querySelector('button[data-utility="comms"]')
    const waterUtilityBtn = document.querySelector('button[data-utility="water"]')
    expect(powerUtilityBtn).toBeTruthy()
    expect(computeUtilityBtn).toBeTruthy()
    expect(pair?.querySelector('.town-utility-pair-sep')).toBeTruthy()
    expect(commsUtilityBtn).toBeTruthy()
    expect(waterUtilityBtn).toBeTruthy()

    // Clicking utility status buttons jumps the build shop directly to the corresponding category.
    fireEvent.click(waterUtilityBtn!)
    const catSelect = document.querySelector('.town-cat-select') as HTMLSelectElement | null
    expect(catSelect?.value).toBe('agua')
    fireEvent.click(powerUtilityBtn!)
    expect(catSelect?.value).toBe('energia')
    fireEvent.change(catSelect!, { target: { value: 'all' } })

    fireEvent.click(screen.getByRole('button', { name: /更多|More/ }))
    const highlightBtn = screen.getByRole('menuitemcheckbox', { name: /高亮生产楼|Highlight Production/ })
    fireEvent.click(highlightBtn)
    expect(mockSetHighlightProduction).toHaveBeenCalledWith(true)

    // Pick an unlocked catalog item to enter placement mode, rotate with R, and verify R is ignored when search input is focused.
    const itemBtn = screen.getByRole('button', { name: /红瓦温馨小宅|Casa Simples/ })
    fireEvent.click(itemBtn)
    expect(screen.getByText(/正在放置.*0°|Placing.*0°/)).toBeTruthy()
    fireEvent.keyDown(window, { key: 'r' })
    expect(screen.getByText(/正在放置.*90°|Placing.*90°/)).toBeTruthy()

    const searchInput = screen.getByRole('searchbox')
    searchInput.focus()
    fireEvent.keyDown(searchInput, { key: 'r' })
    expect(screen.getByText(/正在放置.*90°|Placing.*90°/)).toBeTruthy()
    searchInput.blur()

    // M shortcut opens the 128x128 strategic map showing all 64 districts; Esc closes it.
    fireEvent.keyDown(window, { key: 'm' })
    expect(screen.getByRole('dialog', { name: /全市战略大地图|City Strategic Map/ })).toBeTruthy()
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByRole('dialog', { name: /全市战略大地图|City Strategic Map/ })).toBeNull()

    // Enter and discard Layout Mode.
    const layoutBtn = screen.getByRole('button', { name: /整理模式|Layout Mode/ })
    fireEvent.click(layoutBtn)
    expect(screen.getByRole('region', { name: /规划整理草稿态|Layout Draft Mode/ })).toBeTruthy()
    const discardBtn = screen.getByRole('button', { name: /放弃草稿|Discard Draft/ })
    fireEvent.click(discardBtn)
    expect(screen.queryByRole('region', { name: /规划整理草稿态|Layout Draft Mode/ })).toBeNull()

    // Real-time local clock HUD & Heatmap toggle (strictly 1:1 local real-time, no manual pause/speed buttons).
    expect(screen.getByText(/^\d{2}:\d{2}\s+UTC([+-]\d+(?::\d{2})?)?$/)).toBeTruthy()
    expect(mockSetWorldHour).toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: '1×' })).toBeNull()
    expect(screen.queryByRole('button', { name: '2×' })).toBeNull()
    expect(screen.queryByRole('button', { name: '4×' })).toBeNull()
    expect(screen.queryByRole('button', { name: /暂停|Pause/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /热力图层|Heatmap/ }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /^电力$|^Power$/ }))
    expect(screen.getByRole('region', { name: /热力图层 · 电力|Heatmap · Power/ })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /^电力$|^Power$/ }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /^无$|^Off$/ }))
    expect(screen.queryByRole('region', { name: /热力图层 · 电力|Heatmap · Power/ })).toBeNull()

    unmount()
    expect(mockDispose).toHaveBeenCalledTimes(1)
  })
})
