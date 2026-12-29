// @vitest-environment jsdom
import React from 'react'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import * as THREE from 'three'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.fn()
vi.mock('../../../api', () => ({
  api: (...args: unknown[]) => apiMock(...args),
}))

import { I18nProvider } from '../../../i18n'
import { buildPreviewState, CATEGORY_ORDER, FALLBACK_CATALOG, indexCatalog } from '../catalog'
import type { BuildingInstance, CatalogItem, StashedBuilding, TownState } from '../types'
import {
  applyThemeFilterToScene,
  approveTownBlueprint,
  buildSanitizedPostcardMetadata,
  CODEX_THEME_SETS,
  collectOwnedModelStats,
  computeCodexProgress,
  exportTownPostcard,
  formatBlueprintCountdown,
  getTownThemeFilter,
  POSTCARD_FOOTER_HEIGHT,
  POSTCARD_TARGET_WIDTH,
  rejectTownBlueprint,
  renderTownPostcardCanvas,
  sanitizePostcardCityName,
  TOWN_THEME_FILTER_LIST,
  TOWN_THEME_FILTERS,
  TownBlueprintPanel,
  TownCodexModal,
  type TownBlueprintProposal,
} from './index'

function makePlacement(modelId: string, tier = 1, id = `b-${modelId}`): BuildingInstance {
  return {
    id,
    x: 50,
    z: 50,
    w: 1,
    h: 1,
    modelId,
    tier,
    rot: 0,
    investedCredits: 50,
    builtAt: 1_700_000_000_000,
  }
}

function makeStash(modelId: string, tier = 1, id = `s-${modelId}`): StashedBuilding {
  return {
    id,
    modelId,
    tier,
    investedCredits: 50,
  }
}

function createMock2DCanvas(width: number, height: number) {
  const fillTextCalls: string[] = []
  const drawImageSpy = vi.fn()
  const fillRectSpy = vi.fn()
  const ctx = {
    fillStyle: '',
    font: '',
    textAlign: 'left' as CanvasTextAlign,
    textBaseline: 'alphabetic' as CanvasTextBaseline,
    imageSmoothingEnabled: false,
    imageSmoothingQuality: 'low' as ImageSmoothingQuality,
    fillRect: fillRectSpy,
    drawImage: drawImageSpy,
    fillText: vi.fn((text: string) => {
      fillTextCalls.push(String(text))
    }),
  }
  const fakeBlob = new Blob([new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10])], { type: 'image/png' })
  const canvas = {
    width,
    height,
    getContext: vi.fn((type: string) => (type === '2d' ? ctx : null)),
    toBlob: vi.fn((cb: (blob: Blob | null) => void) => cb(fakeBlob)),
    toDataURL: vi.fn(() => 'data:image/png;base64,iVBORw0KGgo='),
  } as unknown as HTMLCanvasElement
  return { canvas, ctx, fillTextCalls, drawImageSpy, fillRectSpy, fakeBlob }
}

describe('Phase 6 Town Extras', () => {
  beforeEach(() => {
    apiMock.mockReset()
  })

  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
  })

  describe('207-model Codex progress & 18-category tracking', () => {
    it('computes 0% progress on empty state and tracks all 18 categories across 207 models', () => {
      const progress = computeCodexProgress(FALLBACK_CATALOG.items, {
        placements: [],
        inventory: [],
      })

      expect(progress.totalModels).toBe(207)
      expect(progress.collectedModels).toBe(0)
      expect(progress.completionPct).toBe(0)
      expect(progress.categories).toHaveLength(18)
      expect(progress.categories.map((c) => c.category)).toEqual([...CATEGORY_ORDER])
      expect(progress.unlockedFilterIds).toEqual([])
    })

    it('deduplicates owned models across placements and inventory while tracking max tiers', () => {
      const placements: BuildingInstance[] = [
        makePlacement('residencial/casa_simples', 1, 'b-1'),
        makePlacement('residencial/casa_simples', 2, 'b-2'),
        makePlacement('comercial/escritorio', 3, 'b-3'),
      ]
      const inventory: StashedBuilding[] = [
        makeStash('residencial/casa_simples', 1, 's-1'),
        makeStash('beira_rio/trapiche', 2, 's-2'),
      ]

      const owned = collectOwnedModelStats({ placements, inventory })
      expect(owned.get('residencial/casa_simples')).toEqual({
        modelId: 'residencial/casa_simples',
        count: 3,
        placedCount: 2,
        stashedCount: 1,
        maxTier: 2,
      })

      const progress = computeCodexProgress(FALLBACK_CATALOG.items, { placements, inventory })
      expect(progress.collectedModels).toBe(3)
      expect(progress.tier2Models).toBe(3)
      expect(progress.tier3Models).toBe(1)

      const resCat = progress.categories.find((c) => c.category === 'residencial')!
      expect(resCat.collected).toBe(1)
      expect(resCat.total).toBe(27)

      const riverCat = progress.categories.find((c) => c.category === 'beira_rio')!
      expect(riverCat.collected).toBe(1)
      expect(riverCat.total).toBe(6)
    })

    it('reaches 100% when all 207 models are owned and preserves hot-plugged extension categories', () => {
      const extensionItem: CatalogItem = {
        ...FALLBACK_CATALOG.items[0],
        modelId: 'landmarks/christ_redeemer',
        category: 'landmarks',
        categoryZh: '地标奇观',
        nameZh: '山海观景地标',
      }
      const extendedCatalog = [...FALLBACK_CATALOG.items, extensionItem]
      const placements = extendedCatalog.map((item, idx) => makePlacement(item.modelId, 1, `b-${idx}`))

      const progress = computeCodexProgress(extendedCatalog, { placements, inventory: [] })
      expect(progress.totalModels).toBe(208)
      expect(progress.collectedModels).toBe(208)
      expect(progress.completionPct).toBe(100)
      expect(progress.categories).toHaveLength(19)
      expect(progress.categories[18].category).toBe('landmarks')
      expect(progress.categories[18].pct).toBe(100)
      expect(progress.unlockedFilterIds).toEqual(['clear', 'autumn', 'rainy'])
    })

    it('renders TownCodexModal, switches categories, and applies unlocked filter', () => {
      const state = buildPreviewState()
      const onSelectFilter = vi.fn()
      const onClose = vi.fn()

      render(
        React.createElement(
          I18nProvider,
          null,
          React.createElement(TownCodexModal, {
            open: true,
            items: FALLBACK_CATALOG.items,
            state,
            activeFilter: 'clear',
            onSelectFilter,
            onClose,
          }),
        ),
      )

      expect(screen.getByRole('dialog')).toBeTruthy()
      // Preview state owns 5 unique models (4 placed + 1 stashed) across 207 total.
      expect(screen.getByText(/5 \/ 207/)).toBeTruthy()

      // Clear Sky starter set is unlocked by buildPreviewState; Autumn and Rainy remain locked.
      const clearCard = document.querySelector('[data-filter-id="clear"]')!
      const autumnCard = document.querySelector('[data-filter-id="autumn"]')!
      const rainyCard = document.querySelector('[data-filter-id="rainy"]')!
      expect(clearCard.classList.contains('unlocked')).toBe(true)
      expect(autumnCard.classList.contains('unlocked')).toBe(false)
      expect(rainyCard.classList.contains('unlocked')).toBe(false)

      const autumnBtn = autumnCard.querySelector('button')!
      expect(autumnBtn.disabled).toBe(true)

      const clearBtn = clearCard.querySelector('button')!
      expect(clearBtn.disabled).toBe(false)
      fireEvent.click(clearBtn)
      expect(onSelectFilter).toHaveBeenCalledWith('clear')

      fireEvent.keyDown(window, { key: 'Escape' })
      expect(onClose).toHaveBeenCalledTimes(1)
    })
  })

  describe('Theme filter set unlocks & Three.js scene integration', () => {
    it('references only valid catalog models in all 3 themed sets and unlocks each filter strictly on completion', () => {
      const catalogMap = indexCatalog(FALLBACK_CATALOG.items)
      expect(CODEX_THEME_SETS).toHaveLength(3)
      expect(TOWN_THEME_FILTER_LIST.map((f) => f.id)).toEqual(['clear', 'autumn', 'rainy'])

      for (const setDef of CODEX_THEME_SETS) {
        for (const modelId of setDef.requiredModelIds) {
          expect(catalogMap.has(modelId)).toBe(true)
        }

        // Owning all but the last required model keeps the filter locked.
        const partial = setDef.requiredModelIds.slice(0, -1).map((id) => makePlacement(id))
        const partialProgress = computeCodexProgress(FALLBACK_CATALOG.items, {
          placements: partial,
          inventory: [],
        })
        const partialSet = partialProgress.themeSets.find((s) => s.filterId === setDef.filterId)!
        expect(partialSet.unlocked).toBe(false)
        expect(partialSet.missingModelIds).toEqual([setDef.requiredModelIds[setDef.requiredModelIds.length - 1]])

        // Owning the missing model in inventory completes the set and unlocks the filter.
        const lastId = setDef.requiredModelIds[setDef.requiredModelIds.length - 1]
        const fullProgress = computeCodexProgress(FALLBACK_CATALOG.items, {
          placements: partial,
          inventory: [makeStash(lastId)],
        })
        const fullSet = fullProgress.themeSets.find((s) => s.filterId === setDef.filterId)!
        expect(fullSet.unlocked).toBe(true)
        expect(fullSet.missingModelIds).toEqual([])
        expect(fullProgress.unlockedFilterIds).toContain(setDef.filterId)
      }
    })

    it('applies clear, autumn, and rainy lighting/fog/sky configs safely to Three.js targets', () => {
      expect(getTownThemeFilter('unknown').id).toBe('clear')
      expect(TOWN_THEME_FILTERS.autumn.lighting.colorTemperatureK).toBeLessThan(4000)
      expect(TOWN_THEME_FILTERS.rainy.atmosphere.rainIntensity).toBeGreaterThan(0.5)
      expect(TOWN_THEME_FILTERS.rainy.atmosphere.puddleRoughnessScale).toBeLessThan(0.5)
      expect(TOWN_THEME_FILTERS.rainy.atmosphere.starfieldOpacity).toBeGreaterThan(0.5)

      const scene = new THREE.Scene()
      const ambientLight = new THREE.AmbientLight()
      const hemiLight = new THREE.HemisphereLight()
      const sunLight = new THREE.DirectionalLight()
      const renderer = { toneMappingExposure: 1 }

      const rainyVariant = applyThemeFilterToScene(
        { scene, ambientLight, hemiLight, sunLight, renderer },
        'rainy',
        'dark',
      )

      expect((scene.background as THREE.Color).getHex()).toBe(rainyVariant.atmosphere.skyColor)
      expect((scene.fog as THREE.Fog).color.getHex()).toBe(rainyVariant.fog.color)
      expect((scene.fog as THREE.Fog).near).toBe(rainyVariant.fog.near)
      expect((scene.fog as THREE.Fog).far).toBe(rainyVariant.fog.far)
      expect(sunLight.color.getHex()).toBe(rainyVariant.lighting.sunColor)
      expect(sunLight.intensity).toBe(rainyVariant.lighting.sunIntensity)
      expect(renderer.toneMappingExposure).toBe(rainyVariant.atmosphere.exposure)

      // Minimal target with only scene does not throw.
      const minimalScene = new THREE.Scene()
      const autumnLight = applyThemeFilterToScene({ scene: minimalScene }, 'autumn', 'light')
      expect((minimalScene.background as THREE.Color).getHex()).toBe(autumnLight.atmosphere.skyColor)
    })
  })

  describe('Redacted 2048px aerial PNG postcard exporter', () => {
    it('strips project names, PR titles, session names, repo slugs, and private bindings from metadata and rendered canvas text', async () => {
      const sourceCanvas = document.createElement('canvas')
      sourceCanvas.width = 1600
      sourceCanvas.height = 900

      let mockCanvasBundle: ReturnType<typeof createMock2DCanvas> | null = null
      const beforeCapture = vi.fn()
      const createObjectURLSpy = vi.fn(() => 'blob:roami-postcard-test')
      const revokeObjectURLSpy = vi.fn()
      vi.stubGlobal('URL', {
        ...URL,
        createObjectURL: createObjectURLSpy,
        revokeObjectURL: revokeObjectURLSpy,
      })
      const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

      const sensitiveProject = 'secret-billing-core'
      const sensitivePr = 'PR #1610 Fix OAuth Token Leak'
      const sensitiveSession = 'session-prod-hotfix-99'
      const sensitiveSwarm = 'swarm-release-ops'
      const sensitiveRepo = 'acme-corp/internal-ledger'

      // Intentionally pass private fields alongside dirty cityName to prove forced default redaction.
      const dirtyOptions = {
        sourceCanvas,
        cityName: `Cloud Lake ${sensitiveProject} ${sensitivePr} ${sensitiveRepo} project:alpha session:beta`,
        cityLevel: 12,
        livability: 92,
        filterId: 'autumn' as const,
        locale: 'zh-CN',
        capturedAt: new Date(2026, 11, 29),
        redactStrings: [sensitiveSession],
        projectName: sensitiveProject,
        prTitle: sensitivePr,
        sessionName: sensitiveSession,
        swarmName: sensitiveSwarm,
        districtBindings: { chunk_3_3: sensitiveProject },
        buildingBindings: { 'b-1': sensitiveSwarm },
        beforeCapture,
        createCanvas: (w: number, h: number) => {
          mockCanvasBundle = createMock2DCanvas(w, h)
          return mockCanvasBundle.canvas
        },
      }

      const result = await exportTownPostcard(dirtyOptions)

      expect(beforeCapture).toHaveBeenCalledTimes(1)
      expect(result.width).toBe(POSTCARD_TARGET_WIDTH)
      expect(result.height).toBe(1152 + POSTCARD_FOOTER_HEIGHT)
      expect(result.filename).toBe('roami-city-lv12-2026-12-29.png')
      expect(result.byteSize).toBeGreaterThan(0)
      expect(mockCanvasBundle!.drawImageSpy).toHaveBeenCalledWith(sourceCanvas, 0, 0, 2048, 1152)
      expect(clickSpy).toHaveBeenCalledTimes(1)
      expect(createObjectURLSpy).toHaveBeenCalledTimes(1)
      expect(revokeObjectURLSpy).toHaveBeenCalledWith('blob:roami-postcard-test')

      const allEmittedText = [
        result.filename,
        JSON.stringify(result.metadata),
        JSON.stringify(result.footer),
        ...result.renderedTexts,
        ...mockCanvasBundle!.fillTextCalls,
      ].join(' | ')

      for (const forbidden of [
        sensitiveProject,
        'PR #1610',
        'Fix OAuth Token Leak',
        sensitiveSession,
        sensitiveSwarm,
        sensitiveRepo,
        'project:alpha',
        'session:beta',
        'chunk_3_3',
      ]) {
        expect(allEmittedText).not.toContain(forbidden)
      }

      expect(result.footer.title).toBe('Cloud Lake')
      expect(result.footer.subtitle).toContain('Lv.12')
      expect(result.footer.subtitle).toContain('92%')
      expect(result.footer.watermark).toBe('Roami City · 2026-12-29')
    })

    it('falls back safely to Roami City when cityName contains only private/sensitive tokens and clamps extreme aspect ratios', () => {
      const sanitized = sanitizePostcardCityName('https://github.com/org/repo PR #42 /home/user/secret')
      expect(sanitized).toBe('Roami City')

      const meta = buildSanitizedPostcardMetadata({
        cityName: 'project:secret-x session:s1',
        cityLevel: 200,
        livability: -10,
        filterId: 'rainy',
        capturedAt: new Date(2026, 0, 5),
      })
      expect(meta.cityName).toBe('Roami City')
      expect(meta.cityLevel).toBe(99)
      expect(meta.livability).toBe(0)

      const ultraWideSource = document.createElement('canvas')
      ultraWideSource.width = 4000
      ultraWideSource.height = 500
      const rendered = renderTownPostcardCanvas({
        sourceCanvas: ultraWideSource,
        cityLevel: 5,
        livability: 80,
        createCanvas: (w, h) => createMock2DCanvas(w, h).canvas,
      })
      expect(rendered.width).toBe(2048)
      expect(rendered.height).toBe(768 + POSTCARD_FOOTER_HEIGHT)
    })
  })

  describe('Agent Blueprint proposal review & approval panel', () => {
    const baseNowMs = 1_767_000_000_000

    const sampleBlueprints: TownBlueprintProposal[] = [
      {
        id: 'bp-bus-hub',
        summary: '腾出老城 2x2 建设长途客运总站，无损搬迁小宅至东区',
        planner: 'roami-planner-agent',
        baseVersion: 5,
        expiresAt: baseNowMs + 3_720_000, // 1h 02m remaining
        budget: { credits: 220, compute: 25 },
        ops: [
          {
            kind: 'move',
            buildingId: 'b-home-1',
            modelId: 'residencial/casa_simples',
            fromX: 55,
            fromZ: 55,
            x: 60,
            z: 52,
            rot: 0,
          },
          {
            kind: 'buy',
            modelId: 'transporte/rodoviaria',
            x: 55,
            z: 55,
            rot: 0,
            credits: 220,
            compute: 25,
          },
        ],
      },
      {
        id: 'bp-expired',
        summary: '已过期旧规划方案',
        baseVersion: 4,
        expiresAt: Math.floor((baseNowMs - 60_000) / 1000), // Unix seconds in the past
        budget: { credits: 80, compute: 0 },
        ops: [{ kind: 'buy', modelId: 'comercial/loja_simples', x: 52, z: 54 }],
      },
    ]

    it('formats countdowns for seconds, milliseconds, and expired timestamps', () => {
      const hourLeft = formatBlueprintCountdown(baseNowMs + 5_400_000, baseNowMs)
      expect(hourLeft.expired).toBe(false)
      expect(hourLeft.text).toBe('1h 30m')

      const secLeft = formatBlueprintCountdown(Math.floor((baseNowMs + 125_000) / 1000), baseNowMs)
      expect(secLeft.expired).toBe(false)
      expect(secLeft.text).toBe('02m 05s')

      const expired = formatBlueprintCountdown(baseNowMs - 1000, baseNowMs)
      expect(expired.expired).toBe(true)
      expect(expired.remainingMs).toBe(0)
    })

    it('calls /town/blueprints/:id/approve and /reject endpoints and triggers callbacks', async () => {
      const updatedState: TownState = { ...buildPreviewState(), version: 6 }
      apiMock.mockResolvedValueOnce({ data: { state: updatedState } })

      const approved = await approveTownBlueprint('bp/1', 5)
      expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/blueprints/bp%2F1/approve', { version: 5 })
      expect(approved.version).toBe(6)

      apiMock.mockResolvedValueOnce({ data: { state: { ...updatedState, version: 7 } } })
      const rejected = await rejectTownBlueprint('bp-2', 6, 'not now')
      expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/blueprints/bp-2/reject', {
        version: 6,
        reason: 'not now',
      })
      expect(rejected.version).toBe(7)
    })

    it('renders proposals, toggles preview highlight, approves/rejects, and handles 409 conflicts', async () => {
      const onPreview = vi.fn()
      const onApproved = vi.fn()
      const onRejected = vi.fn()
      const nextState: TownState = { ...buildPreviewState(), version: 6 }
      apiMock.mockResolvedValueOnce({ data: { state: nextState } })

      const catalogMap = indexCatalog(FALLBACK_CATALOG.items)

      const { rerender } = render(
        React.createElement(
          I18nProvider,
          null,
          React.createElement(TownBlueprintPanel, {
            blueprints: sampleBlueprints,
            stateVersion: 5,
            balance: { credits: 400, compute: 60, reputation: 10 },
            catalogMap,
            previewingBlueprintId: null,
            nowMs: baseNowMs,
            onPreviewBlueprint: onPreview,
            onApproved,
            onRejected,
          }),
        ),
      )

      const activeCard = document.querySelector('[data-blueprint-id="bp-bus-hub"]')!
      const expiredCard = document.querySelector('[data-blueprint-id="bp-expired"]')!
      expect(activeCard.textContent).toContain('1h 02m')
      expect(activeCard.textContent).toContain('220')
      expect(activeCard.textContent).toContain('(55,55) -> (60,52)')

      // Expired blueprint cannot be previewed or approved, but can still be rejected/cleared.
      const expiredApproveBtn = expiredCard.querySelector('.town-extras-btn.ok') as HTMLButtonElement
      const expiredRejectBtn = expiredCard.querySelector('.town-extras-btn.danger') as HTMLButtonElement
      expect(expiredApproveBtn.disabled).toBe(true)
      expect(expiredRejectBtn.disabled).toBe(false)

      // Preview toggle callback
      const previewBtn = activeCard.querySelector('button[aria-pressed]') as HTMLButtonElement
      fireEvent.click(previewBtn)
      expect(onPreview).toHaveBeenCalledWith(sampleBlueprints[0])

      // Approve triggers POST /town/blueprints/bp-bus-hub/approve and calls onApproved
      const approveBtn = activeCard.querySelector('.town-extras-btn.ok') as HTMLButtonElement
      fireEvent.click(approveBtn)
      await waitFor(() => {
        expect(onApproved).toHaveBeenCalledWith(nextState, sampleBlueprints[0])
      })
      expect(apiMock).toHaveBeenCalledWith('POST', '/town/blueprints/bp-bus-hub/approve', { version: 5 })

      // Clicking preview when already active clears preview (passes null)
      rerender(
        React.createElement(
          I18nProvider,
          null,
          React.createElement(TownBlueprintPanel, {
            blueprints: sampleBlueprints,
            stateVersion: 5,
            balance: { credits: 400, compute: 60, reputation: 10 },
            catalogMap,
            previewingBlueprintId: 'bp-bus-hub',
            nowMs: baseNowMs,
            onPreviewBlueprint: onPreview,
            onApproved,
            onRejected,
          }),
        ),
      )
      const activePreviewBtn = document.querySelector(
        '[data-blueprint-id="bp-bus-hub"] button[aria-pressed="true"]',
      ) as HTMLButtonElement
      fireEvent.click(activePreviewBtn)
      expect(onPreview).toHaveBeenLastCalledWith(null)

      // 409 conflict surfaces an inline alert without calling onRejected
      apiMock.mockRejectedValueOnce(Object.assign(new Error('Version conflict'), { status: 409 }))
      const rejectBtn = document.querySelector(
        '[data-blueprint-id="bp-bus-hub"] .town-extras-btn.danger',
      ) as HTMLButtonElement
      fireEvent.click(rejectBtn)
      await waitFor(() => {
        expect(screen.getByRole('alert')).toBeTruthy()
      })
      expect(onRejected).not.toHaveBeenCalled()

      // Reject success path
      apiMock.mockResolvedValueOnce({ data: { state: nextState } })
      fireEvent.click(rejectBtn)
      await waitFor(() => {
        expect(onRejected).toHaveBeenCalledWith(nextState, sampleBlueprints[0])
      })
      expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/blueprints/bp-bus-hub/reject', { version: 5 })
    })
  })
})
