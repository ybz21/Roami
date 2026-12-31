import * as THREE from 'three'
import { describe, expect, it, vi } from 'vitest'
import {
  TownModelLoader,
  getModelScaleBounds,
  instantiateSharedPrototype,
  isNightGlowEligible,
} from './model-loader'
import {
  ATMOSPHERE_PALETTES,
  applyAtmosphereHour,
  computeNightWindowGlow,
  computeSunDirection,
  createAtmosphereRig,
  normalizeHour24,
  sampleAtmosphereState,
} from './scene-atmosphere'

function assertValidColor(c: THREE.Color, label: string) {
  expect(Number.isFinite(c.r), `${label}.r finite`).toBe(true)
  expect(Number.isFinite(c.g), `${label}.g finite`).toBe(true)
  expect(Number.isFinite(c.b), `${label}.b finite`).toBe(true)
  expect(c.r, `${label}.r in [0,1]`).toBeGreaterThanOrEqual(0)
  expect(c.r, `${label}.r in [0,1]`).toBeLessThanOrEqual(1)
  expect(c.g, `${label}.g in [0,1]`).toBeGreaterThanOrEqual(0)
  expect(c.g, `${label}.g in [0,1]`).toBeLessThanOrEqual(1)
  expect(c.b, `${label}.b in [0,1]`).toBeGreaterThanOrEqual(0)
  expect(c.b, `${label}.b in [0,1]`).toBeLessThanOrEqual(1)
}

function colorDist(a: THREE.Color, b: THREE.Color): number {
  return Math.hypot(a.r - b.r, a.g - b.g, a.b - b.b)
}

describe('scene-atmosphere 24h lighting & coastal visuals', () => {
  it('defines all 6 keyframes with vibrant daylight and zero NaN/out-of-range values across 24h', () => {
    expect(Object.keys(ATMOSPHERE_PALETTES).sort()).toEqual([
      'dawn',
      'dusk',
      'goldenHour',
      'morning',
      'night',
      'noon',
    ])

    // Sweep every 6 minutes across 0..24 plus edge inputs.
    const testHours: number[] = []
    for (let i = 0; i <= 240; i++) testHours.push(i * 0.1)
    testHours.push(-5, -0.01, 24.01, 48, Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY)

    for (const h of testHours) {
      const s = sampleAtmosphereState(h)
      assertValidColor(s.zenith, `zenith@${h}`)
      assertValidColor(s.horizon, `horizon@${h}`)
      assertValidColor(s.shallowWater, `shallowWater@${h}`)
      assertValidColor(s.midWater, `midWater@${h}`)
      assertValidColor(s.deepWater, `deepWater@${h}`)
      assertValidColor(s.sunColor, `sunColor@${h}`)
      assertValidColor(s.hemiSky, `hemiSky@${h}`)
      assertValidColor(s.hemiGround, `hemiGround@${h}`)
      assertValidColor(s.fillColor, `fillColor@${h}`)

      expect(Number.isFinite(s.sunIntensity) && s.sunIntensity > 0).toBe(true)
      expect(Number.isFinite(s.hemiIntensity) && s.hemiIntensity > 0).toBe(true)
      expect(Number.isFinite(s.fillIntensity) && s.fillIntensity > 0).toBe(true)
      expect(Number.isFinite(s.ambientIntensity) && s.ambientIntensity > 0).toBe(true)
      expect(Number.isFinite(s.fogDensity) && s.fogDensity > 0 && s.fogDensity < 0.02).toBe(true)
      expect(Number.isFinite(s.shimmerStrength) && s.shimmerStrength >= 0 && s.shimmerStrength <= 1.5).toBe(true)
      expect(Number.isFinite(s.nightGlow) && s.nightGlow >= 0 && s.nightGlow <= 1).toBe(true)
      expect(s.sunDirection.length()).toBeCloseTo(1, 5)
      expect(s.sunDirection.y).toBeGreaterThan(0.2)
      expect(s.fillDirection.length()).toBeCloseTo(1, 5)
    }

    // Noon daylight stays bright, crisp, and blue-skied (never muddy or gloomy).
    const noon = sampleAtmosphereState(13.0)
    expect(noon.sunIntensity).toBeGreaterThanOrEqual(2.3)
    expect(noon.horizon.r + noon.horizon.g + noon.horizon.b).toBeGreaterThan(2.2)
    expect(noon.zenith.b).toBeGreaterThan(noon.zenith.r)
  })

  it('interpolates continuously across 24h and wraps smoothly from 24h to 0h', () => {
    const s0 = sampleAtmosphereState(0)
    const s24 = sampleAtmosphereState(24)
    const sNeg24 = sampleAtmosphereState(-24)

    expect(normalizeHour24(24)).toBe(0)
    expect(colorDist(s0.zenith, s24.zenith)).toBeCloseTo(0, 6)
    expect(colorDist(s0.horizon, s24.horizon)).toBeCloseTo(0, 6)
    expect(colorDist(s0.sunColor, s24.sunColor)).toBeCloseTo(0, 6)
    expect(colorDist(s0.fillColor, s24.fillColor)).toBeCloseTo(0, 6)
    expect(s0.sunIntensity).toBeCloseTo(s24.sunIntensity, 6)
    expect(s0.fogDensity).toBeCloseTo(s24.fogDensity, 6)
    expect(s0.nightGlow).toBeCloseTo(s24.nightGlow, 6)
    expect(s0.sunDirection.distanceTo(s24.sunDirection)).toBeCloseTo(0, 6)
    expect(s0.sunDirection.distanceTo(sNeg24.sunDirection)).toBeCloseTo(0, 6)

    // Verify smooth step-to-step continuity with zero abrupt hard snaps anywhere on the 24h ring.
    const step = 0.05
    let prev = sampleAtmosphereState(0)
    for (let i = 1; i <= 480; i++) {
      const curr = sampleAtmosphereState(i * step)
      expect(colorDist(prev.zenith, curr.zenith)).toBeLessThan(0.05)
      expect(colorDist(prev.horizon, curr.horizon)).toBeLessThan(0.08)
      expect(colorDist(prev.sunColor, curr.sunColor)).toBeLessThan(0.05)
      expect(Math.abs(prev.sunIntensity - curr.sunIntensity)).toBeLessThan(0.06)
      expect(Math.abs(prev.nightGlow - curr.nightGlow)).toBeLessThan(0.05)
      expect(prev.sunDirection.distanceTo(curr.sunDirection)).toBeLessThan(0.03)
      prev = curr
    }

    // Wrap across midnight boundary (23.95h -> 0.05h).
    const beforeMidnight = sampleAtmosphereState(23.95)
    const afterMidnight = sampleAtmosphereState(0.05)
    expect(colorDist(beforeMidnight.horizon, afterMidnight.horizon)).toBeLessThan(0.01)
    expect(beforeMidnight.sunDirection.distanceTo(afterMidnight.sunDirection)).toBeLessThan(0.06)
    expect(computeSunDirection(0).distanceTo(computeSunDirection(24))).toBeCloseTo(0, 6)
  })

  it('produces warm golden-hour rim light and crisp twilight blue-amber contrast at dusk', () => {
    const noon = sampleAtmosphereState(13.0)
    const golden = sampleAtmosphereState(17.25)
    const dusk = sampleAtmosphereState(19.5)

    // Golden hour sun and rim/fill light are distinctly warmer than noon (strong red/amber dominance).
    expect(golden.sunColor.r).toBeGreaterThan(golden.sunColor.b * 2.5)
    expect(golden.sunColor.r - golden.sunColor.b).toBeGreaterThan(noon.sunColor.r - noon.sunColor.b)
    expect(golden.fillColor.r).toBeGreaterThan(golden.fillColor.b * 1.8)
    expect(golden.fillIntensity).toBeGreaterThan(noon.fillIntensity)
    expect(golden.shimmerStrength).toBeGreaterThanOrEqual(0.95)

    // Dusk exhibits crisp blue-amber contrast: cool blue zenith & cool twilight fill vs warm amber horizon.
    expect(dusk.zenith.b).toBeGreaterThan(dusk.zenith.r * 1.5)
    expect(dusk.horizon.r).toBeGreaterThan(dusk.horizon.b * 1.8)
    expect(dusk.fillColor.b).toBeGreaterThan(dusk.fillColor.r)
  })

  it('follows a smooth evening/night window-glow curve active across 18:30-06:00 and off at midday', () => {
    expect(computeNightWindowGlow(12.0)).toBe(0)
    expect(computeNightWindowGlow(9.0)).toBe(0)
    expect(computeNightWindowGlow(17.5)).toBe(0)

    // Ramping up by 18:30, mid-transition at 19:00, full glow overnight, still active at 05:30-06:00, off by 06:30.
    const glow1830 = computeNightWindowGlow(18.5)
    const glow1900 = computeNightWindowGlow(19.0)
    const glow2100 = computeNightWindowGlow(21.0)
    const glow0000 = computeNightWindowGlow(0.0)
    const glow2400 = computeNightWindowGlow(24.0)
    const glow0530 = computeNightWindowGlow(5.5)
    const glow0600 = computeNightWindowGlow(6.0)
    const glow0630 = computeNightWindowGlow(6.5)

    expect(glow1830).toBeGreaterThan(0.1)
    expect(glow1900).toBeGreaterThan(glow1830)
    expect(glow2100).toBe(1)
    expect(glow0000).toBe(1)
    expect(glow2400).toBe(1)
    expect(glow0530).toBeGreaterThan(0.3)
    expect(glow0600).toBeGreaterThan(0)
    expect(glow0600).toBeLessThan(glow0530)
    expect(glow0630).toBe(0)
  })

  it('modulates shared night window-glow materials in-place without cloning and disposes cleanly', () => {
    const rig = createAtmosphereRig()
    const scene = new THREE.Scene()

    // Ocean sits safely at y=-0.46 so capped vertex swells never flood beaches/land.
    expect(rig.oceanMesh.position.y).toBeCloseTo(-0.46, 5)
    rig.stepOceanShimmer(4.25)
    expect(rig.oceanUniforms.uTime.value).toBeCloseTo(4.25, 5)

    const windowMat = new THREE.MeshStandardMaterial({
      name: 'Building_Window_Glass',
      color: 0x334455,
      emissive: 0x000000,
      emissiveIntensity: 0,
    })
    const wallMat = new THREE.MeshStandardMaterial({
      name: 'Facade_Plaster',
      color: 0xdddddd,
      emissive: 0x000000,
      emissiveIntensity: 0,
    })

    rig.registerNightGlowMaterials([windowMat, wallMat])

    // Daytime: zero added emissive glow.
    applyAtmosphereHour(rig, scene, 12.0)
    expect(windowMat.emissiveIntensity).toBeCloseTo(0, 5)
    expect(wallMat.emissiveIntensity).toBeCloseTo(0, 5)
    expect(rig.oceanUniforms.uShimmerStrength.value).toBeGreaterThan(0.8)

    // Night: shared window material glows brightly; opaque architectural walls stay un-emissive under moonlight.
    applyAtmosphereHour(rig, scene, 22.0)
    expect(windowMat.emissiveIntensity).toBeGreaterThan(0.75)
    expect(wallMat.emissiveIntensity).toBeCloseTo(0, 5)
    expect(wallMat.emissive.getHex()).toBe(0x000000)
    expect(windowMat.emissive.r).toBeGreaterThan(windowMat.emissive.b)

    // Back to midday: restores original base emissive exactly.
    applyAtmosphereHour(rig, scene, 13.0)
    expect(windowMat.emissiveIntensity).toBeCloseTo(0, 5)
    expect(windowMat.emissive.getHex()).toBe(0x000000)

    // Dispose frees atmosphere GPU resources idempotently and restores registered materials.
    applyAtmosphereHour(rig, scene, 23.0)
    expect(windowMat.emissiveIntensity).toBeGreaterThan(0.75)

    const geoDisposes = rig.geometries.map((g) => vi.spyOn(g, 'dispose'))
    const matDisposes = rig.materials.map((m) => vi.spyOn(m, 'dispose'))

    rig.dispose()
    rig.dispose() // idempotent second call must not double-dispose

    for (const spy of geoDisposes) expect(spy).toHaveBeenCalledTimes(1)
    for (const spy of matDisposes) expect(spy).toHaveBeenCalledTimes(1)
    expect(windowMat.emissiveIntensity).toBeCloseTo(0, 5)

    windowMat.dispose()
    wallMat.dispose()
  })
})

describe('TownModelLoader shared geometry/material cloning and safe disposal', () => {
  it('shares prototype BufferGeometry and Material references across cloned instances without deep-cloning', () => {
    const loader = new TownModelLoader()
    const tex = new THREE.DataTexture(new Uint8Array([255, 255, 255, 255]), 1, 1)
    const protoGeo = new THREE.BoxGeometry(2, 3, 2)
    const protoMat = new THREE.MeshStandardMaterial({ name: 'House_Window', map: tex })
    const glbRoot = new THREE.Group()
    glbRoot.add(new THREE.Mesh(protoGeo, protoMat))

    const proto = loader.registerPrototype('residencial/casa_teste', glbRoot)
    expect(proto.nightGlowEligible).toBe(true)
    expect(tex.colorSpace).toBe(THREE.SRGBColorSpace)

    const originalMaterials = new WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>()
    const clones = Array.from({ length: 25 }, (_, i) =>
      instantiateSharedPrototype(proto, 1.76, `b_${i}`, originalMaterials),
    )

    for (const clone of clones) {
      let meshCount = 0
      clone.traverse((obj) => {
        const mesh = obj as THREE.Mesh
        if (!mesh.isMesh) return
        meshCount++
        expect(mesh.geometry).toBe(protoGeo)
        expect(mesh.material).toBe(protoMat)
        expect(originalMaterials.get(mesh)).toBe(protoMat)
      })
      expect(meshCount).toBe(1)
    }

    const geoSpy = vi.spyOn(protoGeo, 'dispose')
    const matSpy = vi.spyOn(protoMat, 'dispose')
    const texSpy = vi.spyOn(tex, 'dispose')

    // Demolishing individual instances must NEVER dispose shared prototype GPU assets.
    loader.disposeInstance(clones[0])
    loader.disposeInstance(clones[1])
    expect(geoSpy).not.toHaveBeenCalled()
    expect(matSpy).not.toHaveBeenCalled()
    expect(texSpy).not.toHaveBeenCalled()

    // Disposing the loader frees each shared geometry, material, and texture exactly once.
    loader.dispose()
    loader.dispose()
    expect(geoSpy).toHaveBeenCalledTimes(1)
    expect(matSpy).toHaveBeenCalledTimes(1)
    expect(texSpy).toHaveBeenCalledTimes(1)
  })

  it('shares unit placeholder geometry and per-category materials across many placeholder buildings', () => {
    const loader = new TownModelLoader()
    const origMap = new WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>()

    const p1 = loader.createPlaceholderBuilding(1.5, 2.0, 1.5, 0xd88c6a, 'p1', origMap)
    const p2 = loader.createPlaceholderBuilding(2.5, 3.0, 2.5, 0xd88c6a, 'p2', origMap)

    const meshes1 = p1.children as THREE.Mesh[]
    const meshes2 = p2.children as THREE.Mesh[]
    expect(meshes1).toHaveLength(2)
    expect(meshes2).toHaveLength(2)
    expect(meshes1[0].geometry).toBe(meshes2[0].geometry)
    expect(meshes1[1].geometry).toBe(meshes2[1].geometry)
    expect(meshes1[0].geometry).toBe(meshes1[1].geometry)
    expect(meshes1[0].material).toBe(meshes2[0].material)
    expect(meshes1[1].material).toBe(meshes2[1].material)

    const geoSpy = vi.spyOn(meshes1[0].geometry, 'dispose')
    const bodyMatSpy = vi.spyOn(meshes1[0].material as THREE.Material, 'dispose')
    const roofMatSpy = vi.spyOn(meshes1[1].material as THREE.Material, 'dispose')

    // Removing one placeholder does not destroy shared placeholder assets.
    loader.disposeInstance(p1)
    expect(geoSpy).not.toHaveBeenCalled()
    expect(bodyMatSpy).not.toHaveBeenCalled()
    expect(roofMatSpy).not.toHaveBeenCalled()

    loader.dispose()
    expect(geoSpy).toHaveBeenCalledTimes(1)
    expect(bodyMatSpy).toHaveBeenCalledTimes(1)
    expect(roofMatSpy).toHaveBeenCalledTimes(1)
  })

  it('caps street prop horizontal span and height via getModelScaleBounds while preserving building height', () => {
    expect(getModelScaleBounds('mobiliario/hidrante', 1.76)).toEqual({ maxSpan: 0.24, maxHeight: 0.28 })
    expect(getModelScaleBounds('mobiliario/bebedouro', 1.76)).toEqual({ maxSpan: 0.24, maxHeight: 0.28 })
    expect(getModelScaleBounds('mobiliario/orelhao', 1.76)).toEqual({ maxSpan: 0.38, maxHeight: 0.44 })
    expect(getModelScaleBounds('mobiliario/banco_praca', 1.76)).toEqual({ maxSpan: 0.38, maxHeight: 0.44 })
    expect(getModelScaleBounds('mobiliario/ponto_onibus', 1.76)).toEqual({ maxSpan: 0.5, maxHeight: 0.52 })
    expect(getModelScaleBounds('mobiliario/poste_luz', 1.76)).toEqual({ maxSpan: 0.26, maxHeight: 0.72 })
    expect(getModelScaleBounds('residencial/casa_simples', 1.76)).toEqual({
      maxSpan: 1.76,
      maxHeight: Number.POSITIVE_INFINITY,
    })

    // A tall narrow hydrant (0.2 wide x 1.0 tall) must be clamped by maxHeight=0.28, not stretched to 1.76 width!
    const loader = new TownModelLoader()
    const hydrantGeo = new THREE.BoxGeometry(0.2, 1.0, 0.2)
    const hydrantMat = new THREE.MeshStandardMaterial({ name: 'RedPaint' })
    const hydrantRoot = new THREE.Group()
    hydrantRoot.add(new THREE.Mesh(hydrantGeo, hydrantMat))
    const hydrantProto = loader.registerPrototype('mobiliario/hidrante', hydrantRoot)

    const origMap = new WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>()
    const hydrantClone = instantiateSharedPrototype(hydrantProto, 1.76, 'prop-1', origMap)
    const finalHeight = hydrantProto.size.y * hydrantClone.scale.y
    const finalSpan = Math.max(hydrantProto.size.x, hydrantProto.size.z) * hydrantClone.scale.x
    expect(finalHeight).toBeLessThanOrEqual(0.28 + 1e-6)
    expect(finalSpan).toBeLessThanOrEqual(0.24 + 1e-6)

    // A tall slender streetlight (0.3 wide x 4.0 tall) must be clamped to maxHeight=0.72.
    const poleGeo = new THREE.BoxGeometry(0.3, 4.0, 0.3)
    const poleMat = new THREE.MeshStandardMaterial({ name: 'Lamp_Bulb' })
    const poleRoot = new THREE.Group()
    poleRoot.add(new THREE.Mesh(poleGeo, poleMat))
    const poleProto = loader.registerPrototype('mobiliario/poste_luz', poleRoot)
    const poleClone = instantiateSharedPrototype(poleProto, 1.76, 'prop-2', origMap)
    expect(poleProto.size.y * poleClone.scale.y).toBeCloseTo(0.72, 5)
    expect(poleProto.nightGlowEligible).toBe(true)

    loader.dispose()
  })

  it('marks nightGlowEligible true only when a model has explicit window/glass/lamp materials', () => {
    const wallMat = new THREE.MeshStandardMaterial({ name: 'BrickWall' })
    const roofMat = new THREE.MeshStandardMaterial({ name: 'ClayRoof' })
    const windowMat = new THREE.MeshStandardMaterial({ name: 'Janela_Vidro' })

    expect(isNightGlowEligible('residencial/casa_simples', new Set([wallMat, roofMat]))).toBe(false)
    expect(isNightGlowEligible('residencial/casa_simples', new Set([wallMat, windowMat]))).toBe(true)
    expect(isNightGlowEligible('mobiliario/poste_luz', new Set([wallMat]))).toBe(false)

    wallMat.dispose()
    roofMat.dispose()
    windowMat.dispose()
  })
})
