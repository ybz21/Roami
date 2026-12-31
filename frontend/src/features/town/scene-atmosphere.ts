import * as THREE from 'three'

export type AtmosphereKeyframeId = 'dawn' | 'morning' | 'noon' | 'goldenHour' | 'dusk' | 'night'

export interface AtmospherePalette {
  zenith: number
  horizon: number
  shallowWater: number
  midWater: number
  deepWater: number
  sunColor: number
  sunIntensity: number
  hemiSky: number
  hemiGround: number
  hemiIntensity: number
  fillColor: number
  fillIntensity: number
  ambientIntensity: number
  fogDensity: number
  shimmerStrength: number
}

export interface SampledAtmosphereState {
  hour: number
  zenith: THREE.Color
  horizon: THREE.Color
  shallowWater: THREE.Color
  midWater: THREE.Color
  deepWater: THREE.Color
  sunColor: THREE.Color
  sunIntensity: number
  hemiSky: THREE.Color
  hemiGround: THREE.Color
  hemiIntensity: number
  fillColor: THREE.Color
  fillIntensity: number
  ambientIntensity: number
  fogDensity: number
  shimmerStrength: number
  nightGlow: number
  sunDirection: THREE.Vector3
  fillDirection: THREE.Vector3
}

export interface OceanUniforms {
  uTime: { value: number }
  uSunDir: { value: THREE.Vector3 }
  uSunColor: { value: THREE.Color }
  uShallowColor: { value: THREE.Color }
  uMidColor: { value: THREE.Color }
  uDeepColor: { value: THREE.Color }
  uHorizonColor: { value: THREE.Color }
  uShimmerStrength: { value: number }
  uFogDensity: { value: number }
  [uniform: string]: THREE.IUniform<unknown>
}

export interface SkyUniforms {
  uZenithColor: { value: THREE.Color }
  uHorizonColor: { value: THREE.Color }
  uSunDir: { value: THREE.Vector3 }
  uSunColor: { value: THREE.Color }
  [uniform: string]: THREE.IUniform<unknown>
}

export type NightGlowTier = 'auto' | 'window' | 'building'

interface NightGlowBinding {
  baseEmissive: THREE.Color
  baseEmissiveIntensity: number
  targetEmissive: THREE.Color
  peakAddedIntensity: number
}

export interface AtmosphereRig {
  skyMesh: THREE.Mesh
  skyUniforms: SkyUniforms
  oceanMesh: THREE.Mesh
  oceanUniforms: OceanUniforms
  sunLight: THREE.DirectionalLight
  fillLight: THREE.DirectionalLight
  hemiLight: THREE.HemisphereLight
  ambientLight: THREE.AmbientLight
  geometries: THREE.BufferGeometry[]
  materials: THREE.Material[]
  nightGlow: number
  registerNightGlowMaterials: (materials: Iterable<THREE.Material>, tier?: NightGlowTier) => void
  unregisterNightGlowMaterials: (materials: Iterable<THREE.Material>) => void
  stepOceanShimmer: (elapsedSeconds: number) => void
  dispose: () => void
}

/**
 * Six-keyframe 24h coastal atmosphere palette:
 * bright, clean, vibrant daylight, warm golden-hour rim light, crisp twilight
 * blue-amber contrast, and clear moonlit nights.
 */
export const ATMOSPHERE_PALETTES: Record<AtmosphereKeyframeId, AtmospherePalette> = {
  dawn: {
    zenith: 0x6492db,
    horizon: 0xffdcc2,
    shallowWater: 0x6adce3,
    midWater: 0x3ba2c7,
    deepWater: 0x226191,
    sunColor: 0xffcca0,
    sunIntensity: 1.85,
    hemiSky: 0xffe8d6,
    hemiGround: 0x617660,
    hemiIntensity: 0.94,
    fillColor: 0xbcd8ff,
    fillIntensity: 0.42,
    ambientIntensity: 0.24,
    fogDensity: 0.0045,
    shimmerStrength: 0.62,
  },
  morning: {
    zenith: 0x54a6e8,
    horizon: 0xe4f4ff,
    shallowWater: 0x5ee8ec,
    midWater: 0x30b6db,
    deepWater: 0x1c78ab,
    sunColor: 0xfff4da,
    sunIntensity: 2.25,
    hemiSky: 0xdaf0ff,
    hemiGround: 0x6e9460,
    hemiIntensity: 1.02,
    fillColor: 0xa4ceff,
    fillIntensity: 0.46,
    ambientIntensity: 0.25,
    fogDensity: 0.0039,
    shimmerStrength: 0.8,
  },
  noon: {
    zenith: 0x4ea2eb,
    horizon: 0xeaf7ff,
    shallowWater: 0x62ecef,
    midWater: 0x2fb9df,
    deepWater: 0x1a77ad,
    sunColor: 0xfff7e6,
    sunIntensity: 2.45,
    hemiSky: 0xe2f4ff,
    hemiGround: 0x749a65,
    hemiIntensity: 1.06,
    fillColor: 0xa0cdff,
    fillIntensity: 0.46,
    ambientIntensity: 0.26,
    fogDensity: 0.0036,
    shimmerStrength: 0.95,
  },
  goldenHour: {
    zenith: 0x4f76ba,
    horizon: 0xffc288,
    shallowWater: 0x65ced4,
    midWater: 0x358cb5,
    deepWater: 0x1d527d,
    sunColor: 0xffa857,
    sunIntensity: 2.25,
    hemiSky: 0xffd7ad,
    hemiGround: 0x615254,
    hemiIntensity: 0.92,
    fillColor: 0xffbc75,
    fillIntensity: 0.56,
    ambientIntensity: 0.24,
    fogDensity: 0.0043,
    shimmerStrength: 1.0,
  },
  dusk: {
    zenith: 0x283c75,
    horizon: 0xf09668,
    shallowWater: 0x469bb3,
    midWater: 0x26638f,
    deepWater: 0x14385c,
    sunColor: 0xff9452,
    sunIntensity: 1.42,
    hemiSky: 0x7a92d4,
    hemiGround: 0x34324a,
    hemiIntensity: 0.74,
    fillColor: 0x76a2ff,
    fillIntensity: 0.44,
    ambientIntensity: 0.22,
    fogDensity: 0.0048,
    shimmerStrength: 0.58,
  },
  night: {
    zenith: 0x0f1c38,
    horizon: 0x21385e,
    shallowWater: 0x236a8a,
    midWater: 0x164666,
    deepWater: 0x0c2540,
    sunColor: 0xa0c8ff,
    sunIntensity: 0.92,
    hemiSky: 0x557cbd,
    hemiGround: 0x1e2c40,
    hemiIntensity: 0.62,
    fillColor: 0x4d76bf,
    fillIntensity: 0.32,
    ambientIntensity: 0.22,
    fogDensity: 0.0049,
    shimmerStrength: 0.38,
  },
}

interface PaletteStop {
  hour: number
  id: AtmosphereKeyframeId
}

// Circular 24h schedule spanning the 6 keyframes; night anchors both 21.75h and 4.25h
// so midnight stays cleanly dark while 0h and 24h wrap identically without a seam.
const PALETTE_STOPS: readonly PaletteStop[] = [
  { hour: 0.0, id: 'night' },
  { hour: 4.25, id: 'night' },
  { hour: 5.75, id: 'dawn' },
  { hour: 8.5, id: 'morning' },
  { hour: 13.0, id: 'noon' },
  { hour: 17.25, id: 'goldenHour' },
  { hour: 19.5, id: 'dusk' },
  { hour: 21.75, id: 'night' },
  { hour: 24.0, id: 'night' },
]

const WINDOW_MATERIAL_RE = /window|janela|vidro|glass|lamp|light|luz|farol|neon|screen|tela|glow|emissiv/i
const WARM_WINDOW_GLOW_COLOR = new THREE.Color(0xffbe6b)

// Scratch colors reused across interpolation to avoid per-frame GC allocations.
const scratchA = new THREE.Color()
const scratchB = new THREE.Color()

export function normalizeHour24(hour: number): number {
  if (!Number.isFinite(hour)) return 12
  const wrapped = ((hour % 24) + 24) % 24
  return wrapped === 24 ? 0 : wrapped
}

function smoothstep01(t: number): number {
  const c = THREE.MathUtils.clamp(t, 0, 1)
  return c * c * (3 - 2 * c)
}

function smoothstepRange(edge0: number, edge1: number, x: number): number {
  if (edge1 === edge0) return x >= edge1 ? 1 : 0
  return smoothstep01((x - edge0) / (edge1 - edge0))
}

/**
 * Smooth evening/night window-glow factor in [0, 1].
 * Strictly 0 in daytime (06:15–18:00), ramps smoothly through dusk (18:00–20:00,
 * clearly active by 18:30), holds 1.0 overnight, and fades cleanly across dawn (04:45–06:15).
 */
export function computeNightWindowGlow(hour: number): number {
  const h = normalizeHour24(hour)
  if (h >= 20.0 || h <= 4.75) return 1
  if (h >= 18.0 && h < 20.0) return smoothstepRange(18.0, 20.0, h)
  if (h > 4.75 && h <= 6.25) return 1 - smoothstepRange(4.75, 6.25, h)
  return 0
}

/**
 * Continuous 24h periodic key-light direction (East at 6h -> overhead at 12h -> West at 18h -> moonlit arc overnight).
 * Strictly periodic across 0h / 24h so midnight never snaps shadows or reflections.
 */
export function computeSunDirection(hour: number, target = new THREE.Vector3()): THREE.Vector3 {
  const h = normalizeHour24(hour)
  const phase = ((h - 6) / 24) * Math.PI * 2
  const solarSin = Math.sin(phase)
  const x = Math.cos(phase) * 0.75 + 0.16
  const y = 0.26 + 0.28 * Math.abs(solarSin) + 0.34 * Math.max(0, solarSin)
  const z = 0.46 + 0.12 * solarSin
  return target.set(x, y, z).normalize()
}

function lerpHexInto(target: THREE.Color, hexA: number, hexB: number, t: number): THREE.Color {
  scratchA.setHex(hexA)
  scratchB.setHex(hexB)
  target.lerpColors(scratchA, scratchB, t)
  target.r = THREE.MathUtils.clamp(target.r, 0, 1)
  target.g = THREE.MathUtils.clamp(target.g, 0, 1)
  target.b = THREE.MathUtils.clamp(target.b, 0, 1)
  return target
}

function createSampledState(): SampledAtmosphereState {
  return {
    hour: 12,
    zenith: new THREE.Color(),
    horizon: new THREE.Color(),
    shallowWater: new THREE.Color(),
    midWater: new THREE.Color(),
    deepWater: new THREE.Color(),
    sunColor: new THREE.Color(),
    sunIntensity: ATMOSPHERE_PALETTES.noon.sunIntensity,
    hemiSky: new THREE.Color(),
    hemiGround: new THREE.Color(),
    hemiIntensity: ATMOSPHERE_PALETTES.noon.hemiIntensity,
    fillColor: new THREE.Color(),
    fillIntensity: ATMOSPHERE_PALETTES.noon.fillIntensity,
    ambientIntensity: ATMOSPHERE_PALETTES.noon.ambientIntensity,
    fogDensity: ATMOSPHERE_PALETTES.noon.fogDensity,
    shimmerStrength: ATMOSPHERE_PALETTES.noon.shimmerStrength,
    nightGlow: 0,
    sunDirection: new THREE.Vector3(),
    fillDirection: new THREE.Vector3(),
  }
}

/**
 * Samples smoothly interpolated 24h atmosphere lighting, sky, ocean, fog, and night-glow state.
 * Pass an optional `out` object to reuse allocations in hot loops.
 */
export function sampleAtmosphereState(hour: number, out: SampledAtmosphereState = createSampledState()): SampledAtmosphereState {
  const h = normalizeHour24(hour)

  let lo = PALETTE_STOPS[0]
  let hi = PALETTE_STOPS[PALETTE_STOPS.length - 1]
  for (let i = 0; i < PALETTE_STOPS.length - 1; i++) {
    const a = PALETTE_STOPS[i]
    const b = PALETTE_STOPS[i + 1]
    if (h >= a.hour && h <= b.hour) {
      lo = a
      hi = b
      break
    }
  }

  const span = hi.hour - lo.hour
  const t = span > 0 ? smoothstep01((h - lo.hour) / span) : 0
  const palA = ATMOSPHERE_PALETTES[lo.id]
  const palB = ATMOSPHERE_PALETTES[hi.id]

  out.hour = h
  lerpHexInto(out.zenith, palA.zenith, palB.zenith, t)
  lerpHexInto(out.horizon, palA.horizon, palB.horizon, t)
  lerpHexInto(out.shallowWater, palA.shallowWater, palB.shallowWater, t)
  lerpHexInto(out.midWater, palA.midWater, palB.midWater, t)
  lerpHexInto(out.deepWater, palA.deepWater, palB.deepWater, t)
  lerpHexInto(out.sunColor, palA.sunColor, palB.sunColor, t)
  lerpHexInto(out.hemiSky, palA.hemiSky, palB.hemiSky, t)
  lerpHexInto(out.hemiGround, palA.hemiGround, palB.hemiGround, t)
  lerpHexInto(out.fillColor, palA.fillColor, palB.fillColor, t)

  out.sunIntensity = THREE.MathUtils.lerp(palA.sunIntensity, palB.sunIntensity, t)
  out.hemiIntensity = THREE.MathUtils.lerp(palA.hemiIntensity, palB.hemiIntensity, t)
  out.fillIntensity = THREE.MathUtils.lerp(palA.fillIntensity, palB.fillIntensity, t)
  out.ambientIntensity = THREE.MathUtils.lerp(palA.ambientIntensity, palB.ambientIntensity, t)
  out.fogDensity = THREE.MathUtils.lerp(palA.fogDensity, palB.fogDensity, t)
  out.shimmerStrength = THREE.MathUtils.lerp(palA.shimmerStrength, palB.shimmerStrength, t)
  out.nightGlow = computeNightWindowGlow(h)

  computeSunDirection(h, out.sunDirection)
  // Opposing rim/fill light catches shaded building edges during golden hour and twilight.
  out.fillDirection.set(-out.sunDirection.x * 0.9, 0.55, -out.sunDirection.z * 0.9).normalize()

  return out
}

const rigStates = new WeakMap<AtmosphereRig, {
  sampled: SampledAtmosphereState
  nightGlowBindings: Map<THREE.MeshStandardMaterial, NightGlowBinding>
  disposed: boolean
}>()

function applyBindingGlow(mat: THREE.MeshStandardMaterial, binding: NightGlowBinding, nightGlow: number) {
  const g = THREE.MathUtils.clamp(nightGlow, 0, 1)
  if (g <= 0.0001) {
    mat.emissive.copy(binding.baseEmissive)
    mat.emissiveIntensity = binding.baseEmissiveIntensity
    return
  }
  mat.emissive.lerpColors(binding.baseEmissive, binding.targetEmissive, g)
  mat.emissiveIntensity = binding.baseEmissiveIntensity + binding.peakAddedIntensity * g
}

export function createAtmosphereRig(): AtmosphereRig {
  const geometries: THREE.BufferGeometry[] = []
  const materials: THREE.Material[] = []
  const initial = sampleAtmosphereState(12)

  const ambientLight = new THREE.AmbientLight(0xffffff, initial.ambientIntensity)
  const hemiLight = new THREE.HemisphereLight(
    initial.hemiSky.getHex(),
    initial.hemiGround.getHex(),
    initial.hemiIntensity,
  )

  const sunLight = new THREE.DirectionalLight(initial.sunColor.getHex(), initial.sunIntensity)
  sunLight.position.set(28, 42, 22)
  sunLight.castShadow = true
  sunLight.shadow.mapSize.set(1024, 1024)
  sunLight.shadow.camera.near = 4
  sunLight.shadow.camera.far = 130
  sunLight.shadow.camera.left = -38
  sunLight.shadow.camera.right = 38
  sunLight.shadow.camera.top = 38
  sunLight.shadow.camera.bottom = -38
  sunLight.shadow.bias = -0.0004
  sunLight.shadow.normalBias = 0.03

  const fillLight = new THREE.DirectionalLight(initial.fillColor.getHex(), initial.fillIntensity)
  fillLight.position.set(-28, 20, -24)

  // 1. Procedural atmospheric gradient Sky Dome with sunlit halo and clean horizon band.
  const skyGeo = new THREE.SphereGeometry(420, 32, 20)
  const skyUniforms: SkyUniforms = {
    uZenithColor: { value: initial.zenith.clone() },
    uHorizonColor: { value: initial.horizon.clone() },
    uSunDir: { value: initial.sunDirection.clone() },
    uSunColor: { value: initial.sunColor.clone() },
  }
  const skyMat = new THREE.ShaderMaterial({
    side: THREE.BackSide,
    depthWrite: false,
    uniforms: skyUniforms,
    vertexShader: `
      varying vec3 vWorldDir;
      void main() {
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vWorldDir = normalize(wp.xyz);
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: `
      uniform vec3 uZenithColor;
      uniform vec3 uHorizonColor;
      uniform vec3 uSunDir;
      uniform vec3 uSunColor;
      varying vec3 vWorldDir;
      void main() {
        vec3 dir = normalize(vWorldDir);
        float h = clamp(dir.y, 0.0, 1.0);
        vec3 col = mix(uHorizonColor, uZenithColor, pow(h, 0.52));
        float sunAmt = max(dot(dir, normalize(uSunDir)), 0.0);
        col += uSunColor * pow(sunAmt, 12.0) * 0.30;
        col += vec3(1.0, 0.99, 0.94) * smoothstep(0.9965, 0.9992, sunAmt) * 0.85;
        gl_FragColor = vec4(col, 1.0);
      }
    `,
  })
  const skyMesh = new THREE.Mesh(skyGeo, skyMat)
  skyMesh.name = 'procedural-sky-dome'
  geometries.push(skyGeo)
  materials.push(skyMat)

  // 2. Translucent layered Coastal Ocean Shader with non-flooding swells (capped <= ±0.077 at y=-0.46),
  // analytic wave normals, Fresnel sky reflection, and low-cost animated specular sun-glint shimmer.
  const oceanGeo = new THREE.PlaneGeometry(820, 820, 80, 80)
  oceanGeo.rotateX(-Math.PI / 2)
  const oceanUniforms: OceanUniforms = {
    uTime: { value: 0 },
    uSunDir: { value: initial.sunDirection.clone() },
    uSunColor: { value: initial.sunColor.clone() },
    uShallowColor: { value: initial.shallowWater.clone() },
    uMidColor: { value: initial.midWater.clone() },
    uDeepColor: { value: initial.deepWater.clone() },
    uHorizonColor: { value: initial.horizon.clone() },
    uShimmerStrength: { value: initial.shimmerStrength },
    uFogDensity: { value: initial.fogDensity },
  }
  const oceanMat = new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: true,
    uniforms: oceanUniforms,
    vertexShader: `
      uniform float uTime;
      varying vec3 vWorldPos;
      varying vec3 vNormal;
      varying float vCrest;
      void main() {
        vec4 wp = modelMatrix * vec4(position, 1.0);
        float px = wp.x;
        float pz = wp.z;

        // Gentle coastal swells capped to ±0.077 so waves NEVER flood over land or beaches (sea sits at y=-0.46).
        float p1 = px * 0.12 + pz * 0.06 + uTime * 1.05;
        float p2 = px * 0.07 - pz * 0.11 + uTime * 0.82;
        float p3 = (px + pz) * 0.18 - uTime * 1.25;

        float h = sin(p1) * 0.04 + cos(p2) * 0.025 + sin(p3) * 0.012;
        float dhdx = cos(p1) * 0.04 * 0.12 - sin(p2) * 0.025 * 0.07 + cos(p3) * 0.012 * 0.18;
        float dhdz = cos(p1) * 0.04 * 0.06 + sin(p2) * 0.025 * 0.11 + cos(p3) * 0.012 * 0.18;

        wp.y += h;
        vNormal = normalize(vec3(-dhdx * 3.0, 1.0, -dhdz * 3.0));
        vCrest = h;
        vWorldPos = wp.xyz;
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: `
      uniform float uTime;
      uniform vec3 uSunDir;
      uniform vec3 uSunColor;
      uniform vec3 uShallowColor;
      uniform vec3 uMidColor;
      uniform vec3 uDeepColor;
      uniform vec3 uHorizonColor;
      uniform float uShimmerStrength;
      uniform float uFogDensity;
      varying vec3 vWorldPos;
      varying vec3 vNormal;
      varying float vCrest;

      void main() {
        vec3 N = normalize(vNormal);
        vec3 V = normalize(cameraPosition - vWorldPos);
        vec3 L = normalize(uSunDir);

        // Smooth depth gradient moving southward into the open ocean (clean, zero blotchy spots).
        float seaDist = max(0.0, vWorldPos.z - 12.0);
        float nearMix = smoothstep(0.0, 38.0, seaDist);
        float farMix = smoothstep(38.0, 145.0, seaDist);
        vec3 baseCol = mix(uShallowColor, uMidColor, nearMix);
        baseCol = mix(baseCol, uDeepColor, farMix);

        // Soft diffuse wave shading + Fresnel sky bounce.
        float ndl = max(dot(N, L), 0.0);
        float fresnel = pow(1.0 - max(dot(N, V), 0.0), 3.4);
        vec3 col = baseCol * (0.88 + 0.20 * ndl);
        col = mix(col, uHorizonColor, fresnel * 0.30);

        // Gentle coastal specular sun-glint shimmer: fragment-only micro-ripple tilt (zero displacement, zero noise dots).
        float dist = length(vWorldPos.xz);
        float shimmerFade = 1.0 - smoothstep(95.0, 240.0, dist);
        float g1 = sin(vWorldPos.x * 0.62 + vWorldPos.z * 0.38 + uTime * 1.45);
        float g2 = cos(vWorldPos.x * 0.44 - vWorldPos.z * 0.58 - uTime * 1.15);
        vec3 glintN = normalize(N + vec3(g1 * 0.055, 0.0, g2 * 0.055) * shimmerFade);
        vec3 H = normalize(L + V);
        float specBroad = pow(max(dot(N, H), 0.0), 64.0) * 0.36;
        float specGlint = pow(max(dot(glintN, H), 0.0), 148.0) * (0.42 + 0.18 * (0.5 + 0.5 * g1 * g2));
        col += uSunColor * (specBroad + specGlint * shimmerFade) * uShimmerStrength;

        // Soft continuous wind-wave sheen.
        float sheen = smoothstep(0.035, 0.072, vCrest);
        col = mix(col, vec3(0.92, 0.98, 1.0), sheen * 0.15);

        // Seamless horizon haze blend matched to scene fog density.
        float fog = 1.0 - exp(-pow(dist * uFogDensity * 0.88, 2.0));
        col = mix(col, uHorizonColor, clamp(fog, 0.0, 0.94));

        // Slightly translucent near shore so smooth sandy seabed glows through, opaque offshore.
        float alpha = mix(0.84, 0.98, nearMix);
        gl_FragColor = vec4(col, alpha);
      }
    `,
  })
  const oceanMesh = new THREE.Mesh(oceanGeo, oceanMat)
  oceanMesh.position.set(0, -0.46, 0)
  oceanMesh.renderOrder = 2
  oceanMesh.name = 'animated-coastal-ocean'
  geometries.push(oceanGeo)
  materials.push(oceanMat)

  const state = {
    sampled: initial,
    nightGlowBindings: new Map<THREE.MeshStandardMaterial, NightGlowBinding>(),
    disposed: false,
  }

  const rig: AtmosphereRig = {
    skyMesh,
    skyUniforms,
    oceanMesh,
    oceanUniforms,
    sunLight,
    fillLight,
    hemiLight,
    ambientLight,
    geometries,
    materials,
    nightGlow: initial.nightGlow,
    registerNightGlowMaterials(mats: Iterable<THREE.Material>, tier: NightGlowTier = 'auto') {
      if (state.disposed) return
      for (const m of mats) {
        if (!(m instanceof THREE.MeshStandardMaterial)) continue
        if (state.nightGlowBindings.has(m)) continue
        const isWindow = tier === 'window' || (tier === 'auto' && WINDOW_MATERIAL_RE.test(m.name || ''))
        // Only glow explicit window/glass/lamp materials; leave opaque walls and roofs un-emissive under moonlight.
        if (!isWindow) continue
        const binding: NightGlowBinding = {
          baseEmissive: m.emissive.clone(),
          baseEmissiveIntensity: m.emissiveIntensity,
          targetEmissive: WARM_WINDOW_GLOW_COLOR,
          peakAddedIntensity: 0.85,
        }
        state.nightGlowBindings.set(m, binding)
        applyBindingGlow(m, binding, rig.nightGlow)
      }
    },
    unregisterNightGlowMaterials(mats: Iterable<THREE.Material>) {
      for (const m of mats) {
        if (!(m instanceof THREE.MeshStandardMaterial)) continue
        const binding = state.nightGlowBindings.get(m)
        if (!binding) continue
        // Restore shared prototype material cleanly before dropping reference.
        m.emissive.copy(binding.baseEmissive)
        m.emissiveIntensity = binding.baseEmissiveIntensity
        state.nightGlowBindings.delete(m)
      }
    },
    stepOceanShimmer(elapsedSeconds: number) {
      if (state.disposed || !Number.isFinite(elapsedSeconds)) return
      oceanUniforms.uTime.value = elapsedSeconds
    },
    dispose() {
      if (state.disposed) return
      state.disposed = true
      for (const [mat, binding] of state.nightGlowBindings.entries()) {
        mat.emissive.copy(binding.baseEmissive)
        mat.emissiveIntensity = binding.baseEmissiveIntensity
      }
      state.nightGlowBindings.clear()
      for (const geo of geometries) geo.dispose()
      for (const mat of materials) mat.dispose()
      geometries.length = 0
      materials.length = 0
    },
  }

  rigStates.set(rig, state)
  return rig
}

export function applyAtmosphereHour(rig: AtmosphereRig, scene: THREE.Scene, hour: number): SampledAtmosphereState {
  const internal = rigStates.get(rig)
  const sampled = sampleAtmosphereState(hour, internal?.sampled)
  rig.nightGlow = sampled.nightGlow

  if (scene.background instanceof THREE.Color) {
    scene.background.copy(sampled.horizon)
  } else {
    scene.background = sampled.horizon.clone()
  }

  if (scene.fog instanceof THREE.FogExp2) {
    scene.fog.color.copy(sampled.horizon)
    scene.fog.density = sampled.fogDensity
  } else {
    scene.fog = new THREE.FogExp2(sampled.horizon.getHex(), sampled.fogDensity)
  }

  rig.skyUniforms.uZenithColor.value.copy(sampled.zenith)
  rig.skyUniforms.uHorizonColor.value.copy(sampled.horizon)
  rig.skyUniforms.uSunColor.value.copy(sampled.sunColor)
  rig.skyUniforms.uSunDir.value.copy(sampled.sunDirection)

  rig.oceanUniforms.uShallowColor.value.copy(sampled.shallowWater)
  rig.oceanUniforms.uMidColor.value.copy(sampled.midWater)
  rig.oceanUniforms.uDeepColor.value.copy(sampled.deepWater)
  rig.oceanUniforms.uHorizonColor.value.copy(sampled.horizon)
  rig.oceanUniforms.uSunColor.value.copy(sampled.sunColor)
  rig.oceanUniforms.uSunDir.value.copy(sampled.sunDirection)
  rig.oceanUniforms.uShimmerStrength.value = sampled.shimmerStrength
  rig.oceanUniforms.uFogDensity.value = sampled.fogDensity

  rig.sunLight.color.copy(sampled.sunColor)
  rig.sunLight.intensity = sampled.sunIntensity
  rig.hemiLight.color.copy(sampled.hemiSky)
  rig.hemiLight.groundColor.copy(sampled.hemiGround)
  rig.hemiLight.intensity = sampled.hemiIntensity
  rig.fillLight.color.copy(sampled.fillColor)
  rig.fillLight.intensity = sampled.fillIntensity
  rig.fillLight.position.set(
    sampled.fillDirection.x * 36,
    sampled.fillDirection.y * 36,
    sampled.fillDirection.z * 36,
  )
  rig.ambientLight.intensity = sampled.ambientIntensity

  if (internal && !internal.disposed) {
    for (const [mat, binding] of internal.nightGlowBindings.entries()) {
      applyBindingGlow(mat, binding, sampled.nightGlow)
    }
  }

  return sampled
}
