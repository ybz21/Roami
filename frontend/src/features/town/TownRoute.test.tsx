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

const mockDispose = vi.fn()
const mockSetHighlightProduction = vi.fn()
vi.mock('./town-scene', () => ({
  tileToWorldCenter: () => ({ x: 0, z: 0 }),
  TownSceneController: vi.fn().mockImplementation(() => ({
    setThemeMode: vi.fn(),
    setCatalog: vi.fn(),
    setTerrain: vi.fn(),
    setRoads: vi.fn(),
    setPlacements: vi.fn(),
    setSelectedBuilding: vi.fn(),
    setPickBuildings: vi.fn(),
    setHighlightProduction: mockSetHighlightProduction,
    setGhostPreview: vi.fn(),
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

    // Full 207-item catalog tab is rendered in preview fallback mode.
    expect(screen.getByRole('tab', { name: /207/ })).toBeTruthy()

    const highlightBtn = screen.getByRole('button', { name: /高亮生产楼|Highlight Production/ })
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

    unmount()
    expect(mockDispose).toHaveBeenCalledTimes(1)
  })
})
