import * as THREE from 'three'
import { describe, expect, it, vi } from 'vitest'
import {
  KIT_UNIFORM_SCALE,
  TownModelLoader,
  computePrototypePlacementY,
  getModelScaleBounds,
  instantiateSharedPrototype,
  isFlushGroundTileModel,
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

  it('applies unified physical kit scale (KIT_UNIFORM_SCALE = 0.5 tiles/GLB unit) without stretching small models', () => {
    expect(KIT_UNIFORM_SCALE).toBe(0.5)

    // In tile space (tileUnit=1), maxScale is 0.5; in Roami World space (TILE_UNIT=2), maxScale is 1.0.
    expect(getModelScaleBounds('ruas/calcada', 1.0, 1)).toEqual({
      maxSpan: 1.0,
      maxHeight: Number.POSITIVE_INFINITY,
      maxScale: 0.5,
    })
    expect(getModelScaleBounds('ruas/calcada', 2.0, 2)).toEqual({
      maxSpan: 2.0,
      maxHeight: Number.POSITIVE_INFINITY,
      maxScale: 1.0,
    })
    expect(getModelScaleBounds('residencial/casa_simples', 2.0, 2)).toEqual({
      maxSpan: 1.92,
      maxHeight: Number.POSITIVE_INFINITY,
      maxScale: 1.0,
    })

    const loader = new TownModelLoader()
    const origMap = new WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>()
    const makeBoxProto = (modelId: string, w: number, h: number, d: number, minY = 0, matName = 'Mat') => {
      const geo = new THREE.BoxGeometry(w, h, d)
      const mat = new THREE.MeshStandardMaterial({ name: matName })
      const mesh = new THREE.Mesh(geo, mat)
      mesh.position.y = minY + h / 2
      const root = new THREE.Group()
      root.add(mesh)
      return loader.registerPrototype(modelId, root)
    }

    // Verify true relative physical proportions in tile space (tileUnit=1 -> scale=0.5):
    // 1. Hydrant (raw 0.24w x 0.32h) renders at ~0.12w x 0.16h tiles, way shorter than a house (~0.90h).
    const hydrantProto = makeBoxProto('mobiliario/hidrante', 0.24, 0.32, 0.24)
    const houseProto = makeBoxProto('residencial/casa_simples_a', 1.8, 1.8, 1.8)
    const hydrantClone = instantiateSharedPrototype(hydrantProto, 1.0, 'prop-1', origMap, { tileUnit: 1 })
    const houseClone = instantiateSharedPrototype(houseProto, 1.0, 'house-1', origMap, { tileUnit: 1 })
    expect(hydrantProto.size.y * hydrantClone.scale.y).toBeCloseTo(0.16, 4)
    expect(hydrantProto.size.y * hydrantClone.scale.y).toBeLessThan(houseProto.size.y * houseClone.scale.y * 0.25)

    // 2. Vehicles keep true size ordering: bicicleta (~0.18h) < carro (~0.19h) < onibus (~0.33h).
    const bikeProto = makeBoxProto('veiculos/bicicleta', 0.16, 0.36, 0.62)
    const carProto = makeBoxProto('veiculos/carro', 0.48, 0.38, 0.92)
    const busProto = makeBoxProto('veiculos/onibus', 0.56, 0.66, 1.83)
    const bikeClone = instantiateSharedPrototype(bikeProto, 1.0, 'v-bike', origMap, { tileUnit: 1 })
    const carClone = instantiateSharedPrototype(carProto, 1.0, 'v-car', origMap, { tileUnit: 1 })
    const busClone = instantiateSharedPrototype(busProto, 1.0, 'v-bus', origMap, { tileUnit: 1 })
    const bikeH = bikeProto.size.y * bikeClone.scale.y
    const carH = carProto.size.y * carClone.scale.y
    const busH = busProto.size.y * busClone.scale.y
    expect(bikeH).toBeCloseTo(0.18, 4)
    expect(carH).toBeCloseTo(0.19, 4)
    expect(busH).toBeCloseTo(0.33, 4)
    expect(bikeH).toBeLessThan(busH)

    // 3. Pools preserve size progression: piscina_pequena (0.50w) < piscina_media (0.75w) < piscina_grande (~0.96w).
    const poolSmall = makeBoxProto('lazer/piscina_pequena', 1.0, 0.2, 1.0)
    const poolMed = makeBoxProto('lazer/piscina_media', 1.5, 0.2, 1.5)
    const poolLarge = makeBoxProto('lazer/piscina_grande', 2.0, 0.2, 2.0)
    const psW = poolSmall.size.x * instantiateSharedPrototype(poolSmall, 1.0, 'ps', origMap, { tileUnit: 1 }).scale.x
    const pmW = poolMed.size.x * instantiateSharedPrototype(poolMed, 1.0, 'pm', origMap, { tileUnit: 1 }).scale.x
    const plW = poolLarge.size.x * instantiateSharedPrototype(poolLarge, 1.0, 'pl', origMap, { tileUnit: 1 }).scale.x
    expect(psW).toBeCloseTo(0.5, 4)
    expect(pmW).toBeCloseTo(0.75, 4)
    expect(psW).toBeLessThan(pmW)
    expect(pmW).toBeLessThan(plW)

    // 4. Wildlife stays tiny (garca heron raw 0.38w x 0.66h -> 0.19w x 0.33h tiles, NOT stretched to ~0.86w).
    const heronProto = makeBoxProto('beira_rio/garca', 0.38, 0.66, 0.38)
    const heronClone = instantiateSharedPrototype(heronProto, 1.0, 'heron-1', origMap, { tileUnit: 1 })
    expect(heronProto.size.x * heronClone.scale.x).toBeCloseTo(0.19, 4)
    expect(heronProto.size.y * heronClone.scale.y).toBeCloseTo(0.33, 4)

    // 5. Oversized outlier (industrial/canteiro_obras_grande, raw 4.50 on 2x2) clamps cleanly inside its 2x2 lot.
    const siteProto = makeBoxProto('industrial/canteiro_obras_grande', 4.5, 1.4, 4.5)
    const siteTileClone = instantiateSharedPrototype(siteProto, 2.0, 'site-1', origMap, { tileUnit: 1 })
    expect(siteTileClone.scale.x).toBeCloseTo(1.92 / 4.5, 5)
    expect(siteProto.size.x * siteTileClone.scale.x).toBeCloseTo(1.92, 4)

    const siteWorldClone = instantiateSharedPrototype(siteProto, 4.0, 'site-2', origMap)
    expect(siteWorldClone.scale.x).toBeCloseTo(3.84 / 4.5, 5)
    expect(siteProto.size.x * siteWorldClone.scale.x).toBeCloseTo(3.84, 4)

    // 6. Night glow flag still detects lamp materials on street poles.
    const poleProto = makeBoxProto('mobiliario/poste_luz', 0.64, 1.72, 0.64, 0, 'Lamp_Bulb')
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

  it('sinks underground dirt skirts on ground/sidewalk GLBs and snaps flush ground tiles to full seamless span', () => {
    // Models authored with Y=0 walking surface and negative dirt skirt stay flush at +0.004 instead of lifting.
    expect(computePrototypePlacementY('ruas/calcada', -0.3, 0.073, 0.5)).toBe(0.004)
    expect(computePrototypePlacementY('terreno/grama', -0.3, 0.0, 0.5)).toBe(0.004)

    // Standard buildings & props rest their minY cleanly on groundY (never returning -0).
    const houseY = computePrototypePlacementY('residencial/casa_simples_a', 0.0, 1.8, 0.43)
    expect(Object.is(houseY, 0)).toBe(true)
    expect(computePrototypePlacementY('mobiliario/hidrante', 0.02, 0.8, 0.3)).toBeCloseTo(-0.006, 6)

    // Flush ground tile classification.
    expect(isFlushGroundTileModel('ruas/calcada')).toBe(true)
    expect(isFlushGroundTileModel('ruas/praca')).toBe(true)
    expect(isFlushGroundTileModel('terreno/grama')).toBe(true)
    expect(isFlushGroundTileModel('residencial/casa_simples_a')).toBe(false)
    expect(isFlushGroundTileModel('mobiliario/hidrante')).toBe(false)

    // End-to-end instantiation of raw 2.00 x 2.00 ruas/calcada with minY=-0.300, maxY=+0.073:
    // - In tile space (tileUnit=1): renders at 1.00 x 1.00 seamless span with posY=0.004.
    // - In world space (TILE_UNIT=2): renders at 2.00 x 2.00 seamless span with posY=0.004.
    const loader = new TownModelLoader()
    const slabGeo = new THREE.BoxGeometry(2.0, 0.373, 2.0)
    const slabMat = new THREE.MeshStandardMaterial({ name: 'StoneSlab' })
    const slabMesh = new THREE.Mesh(slabGeo, slabMat)
    slabMesh.position.y = (-0.3 + 0.073) / 2
    const slabRoot = new THREE.Group()
    slabRoot.add(slabMesh)

    const slabProto = loader.registerPrototype('ruas/calcada', slabRoot)
    expect(slabProto.minY).toBeCloseTo(-0.3, 5)
    expect(slabProto.maxY).toBeCloseTo(0.073, 5)

    const origMap = new WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>()
    const slabTileClone = instantiateSharedPrototype(slabProto, 1.0, 'sidewalk-tile', origMap, { tileUnit: 1 })
    expect(slabTileClone.scale.x).toBeCloseTo(0.5, 5)
    expect(slabProto.size.x * slabTileClone.scale.x).toBeCloseTo(1.0, 5)
    expect(slabTileClone.position.y).toBe(0.004)

    const slabWorldClone = instantiateSharedPrototype(slabProto, 2.0, 'sidewalk-world', origMap)
    expect(slabWorldClone.scale.x).toBeCloseTo(1.0, 5)
    expect(slabProto.size.x * slabWorldClone.scale.x).toBeCloseTo(2.0, 5)
    expect(slabWorldClone.position.y).toBe(0.004)

    // Normal building resting at Y=0..1.8 keeps true physical scale and rests on groundY.
    const houseGeo = new THREE.BoxGeometry(1.8, 1.8, 1.8)
    const houseMat = new THREE.MeshStandardMaterial({ name: 'PlasterWall' })
    const houseMesh = new THREE.Mesh(houseGeo, houseMat)
    houseMesh.position.y = 0.9
    const houseRoot = new THREE.Group()
    houseRoot.add(houseMesh)

    const houseProto = loader.registerPrototype('residencial/casa_simples_a', houseRoot)
    const houseClone = instantiateSharedPrototype(houseProto, 2.0, 'house-1', origMap)
    expect(houseProto.size.x * houseClone.scale.x).toBeCloseTo(1.8, 5)
    expect(houseClone.position.y).toBeCloseTo(0, 5)

    loader.dispose()
  })
})
