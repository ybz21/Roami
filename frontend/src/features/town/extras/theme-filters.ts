import * as THREE from 'three'

export type TownThemeFilterId = 'clear' | 'autumn' | 'rainy'

export interface TownThemeFilterLighting {
  ambientColor: number
  ambientIntensity: number
  hemiSkyColor: number
  hemiGroundColor: number
  hemiIntensity: number
  sunColor: number
  sunIntensity: number
  sunPosition: readonly [number, number, number]
  colorTemperatureK: number
}

export interface TownThemeFilterFog {
  color: number
  near: number
  far: number
}

export interface TownThemeFilterAtmosphere {
  skyColor: number
  skyHorizonColor: number
  exposure: number
  /** 0 = dry, 0..1 = precipitation density for optional Three.js rain streaks. */
  rainIntensity: number
  /** Multiplier applied to ground/road roughness for wet-puddle reflections (CC0 cidade-br-raytracing style). */
  puddleRoughnessScale: number
  /** 0..1 opacity for night/twilight sky stars. */
  starfieldOpacity: number
}

export interface TownThemeFilterVariant {
  lighting: TownThemeFilterLighting
  fog: TownThemeFilterFog
  atmosphere: TownThemeFilterAtmosphere
}

export interface TownThemeFilterConfig {
  id: TownThemeFilterId
  unlockSetId: string
  /** Default (dark-shell) parameters for direct Three.js consumption. */
  lighting: TownThemeFilterLighting
  fog: TownThemeFilterFog
  atmosphere: TownThemeFilterAtmosphere
  /** Explicit dark/light shell presets so light mode stays balanced. */
  variants: Record<'dark' | 'light', TownThemeFilterVariant>
}

export interface CodexThemeSetDefinition {
  id: string
  filterId: TownThemeFilterId
  requiredModelIds: readonly string[]
}

/**
 * Curated themed collection sets that permanently unlock the 3 city appearance filters.
 * Every modelId matches an entry in catalog-data.json.
 */
export const CODEX_THEME_SETS: readonly CodexThemeSetDefinition[] = [
  {
    id: 'set_lakeside_clear',
    filterId: 'clear',
    requiredModelIds: [
      'residencial/casa_simples',
      'comercial/loja_simples',
      'beira_rio/trapiche',
    ],
  },
  {
    id: 'set_golden_autumn',
    filterId: 'autumn',
    requiredModelIds: [
      'parques/parede_verde',
      'parques/parque_linear',
      'lazer/parque_diversoes',
      'publicos/prefeitura',
      'publicos/biblioteca',
    ],
  },
  {
    id: 'set_rainy_starlight',
    filterId: 'rainy',
    requiredModelIds: [
      'comercial/escritorio',
      'comercial/hotel',
      'energia/torre_celular',
      'agua/estacao_filtragem',
      'transporte/estacao_trem',
    ],
  },
] as const

const CLEAR_DARK: TownThemeFilterVariant = {
  lighting: {
    ambientColor: 0xffffff,
    ambientIntensity: 0.55,
    hemiSkyColor: 0xdceeff,
    hemiGroundColor: 0x3b4d3b,
    hemiIntensity: 0.65,
    sunColor: 0xfff6e5,
    sunIntensity: 1.35,
    sunPosition: [24, 38, 18],
    colorTemperatureK: 5800,
  },
  fog: {
    color: 0x101824,
    near: 68,
    far: 195,
  },
  atmosphere: {
    skyColor: 0x101824,
    skyHorizonColor: 0x263c59,
    exposure: 1.0,
    rainIntensity: 0,
    puddleRoughnessScale: 1.0,
    starfieldOpacity: 0,
  },
}

const CLEAR_LIGHT: TownThemeFilterVariant = {
  lighting: {
    ambientColor: 0xffffff,
    ambientIntensity: 0.72,
    hemiSkyColor: 0xe6f3ff,
    hemiGroundColor: 0x4b5f4b,
    hemiIntensity: 0.75,
    sunColor: 0xfff8eb,
    sunIntensity: 1.48,
    sunPosition: [24, 38, 18],
    colorTemperatureK: 6000,
  },
  fog: {
    color: 0xdceaf7,
    near: 72,
    far: 205,
  },
  atmosphere: {
    skyColor: 0xdceaf7,
    skyHorizonColor: 0xf4f8fc,
    exposure: 1.05,
    rainIntensity: 0,
    puddleRoughnessScale: 1.0,
    starfieldOpacity: 0,
  },
}

const AUTUMN_DARK: TownThemeFilterVariant = {
  lighting: {
    ambientColor: 0xffd7b5,
    ambientIntensity: 0.5,
    hemiSkyColor: 0xffb36b,
    hemiGroundColor: 0x4a3428,
    hemiIntensity: 0.62,
    sunColor: 0xff9b4a,
    sunIntensity: 1.5,
    sunPosition: [-32, 19, 22],
    colorTemperatureK: 3400,
  },
  fog: {
    color: 0x2a1d1c,
    near: 58,
    far: 175,
  },
  atmosphere: {
    skyColor: 0x2a1d1c,
    skyHorizonColor: 0xc26d3a,
    exposure: 1.04,
    rainIntensity: 0,
    puddleRoughnessScale: 0.92,
    starfieldOpacity: 0.15,
  },
}

const AUTUMN_LIGHT: TownThemeFilterVariant = {
  lighting: {
    ambientColor: 0xffe4c7,
    ambientIntensity: 0.66,
    hemiSkyColor: 0xffcfa0,
    hemiGroundColor: 0x6b4e3d,
    hemiIntensity: 0.7,
    sunColor: 0xffa657,
    sunIntensity: 1.55,
    sunPosition: [-32, 19, 22],
    colorTemperatureK: 3600,
  },
  fog: {
    color: 0xf2d4b7,
    near: 62,
    far: 185,
  },
  atmosphere: {
    skyColor: 0xf2d4b7,
    skyHorizonColor: 0xfbe6ce,
    exposure: 1.06,
    rainIntensity: 0,
    puddleRoughnessScale: 0.92,
    starfieldOpacity: 0.05,
  },
}

const RAINY_DARK: TownThemeFilterVariant = {
  lighting: {
    ambientColor: 0x8fb4e0,
    ambientIntensity: 0.36,
    hemiSkyColor: 0x4a6fa5,
    hemiGroundColor: 0x162030,
    hemiIntensity: 0.54,
    sunColor: 0x9ec5ff,
    sunIntensity: 0.85,
    sunPosition: [-18, 30, -24],
    colorTemperatureK: 7800,
  },
  fog: {
    color: 0x0b1322,
    near: 46,
    far: 152,
  },
  atmosphere: {
    skyColor: 0x0b1322,
    skyHorizonColor: 0x1a2d4c,
    exposure: 0.92,
    rainIntensity: 0.68,
    puddleRoughnessScale: 0.35,
    starfieldOpacity: 0.85,
  },
}

const RAINY_LIGHT: TownThemeFilterVariant = {
  lighting: {
    ambientColor: 0xaac6e8,
    ambientIntensity: 0.48,
    hemiSkyColor: 0x7096c8,
    hemiGroundColor: 0x2a374a,
    hemiIntensity: 0.62,
    sunColor: 0xb7d4ff,
    sunIntensity: 0.96,
    sunPosition: [-18, 30, -24],
    colorTemperatureK: 7600,
  },
  fog: {
    color: 0x1c2b42,
    near: 50,
    far: 162,
  },
  atmosphere: {
    skyColor: 0x1c2b42,
    skyHorizonColor: 0x324b6e,
    exposure: 0.96,
    rainIntensity: 0.62,
    puddleRoughnessScale: 0.38,
    starfieldOpacity: 0.65,
  },
}

export const TOWN_THEME_FILTERS: Record<TownThemeFilterId, TownThemeFilterConfig> = {
  clear: {
    id: 'clear',
    unlockSetId: 'set_lakeside_clear',
    lighting: CLEAR_DARK.lighting,
    fog: CLEAR_DARK.fog,
    atmosphere: CLEAR_DARK.atmosphere,
    variants: { dark: CLEAR_DARK, light: CLEAR_LIGHT },
  },
  autumn: {
    id: 'autumn',
    unlockSetId: 'set_golden_autumn',
    lighting: AUTUMN_DARK.lighting,
    fog: AUTUMN_DARK.fog,
    atmosphere: AUTUMN_DARK.atmosphere,
    variants: { dark: AUTUMN_DARK, light: AUTUMN_LIGHT },
  },
  rainy: {
    id: 'rainy',
    unlockSetId: 'set_rainy_starlight',
    lighting: RAINY_DARK.lighting,
    fog: RAINY_DARK.fog,
    atmosphere: RAINY_DARK.atmosphere,
    variants: { dark: RAINY_DARK, light: RAINY_LIGHT },
  },
}

export const TOWN_THEME_FILTER_LIST: readonly TownThemeFilterConfig[] = [
  TOWN_THEME_FILTERS.clear,
  TOWN_THEME_FILTERS.autumn,
  TOWN_THEME_FILTERS.rainy,
]

export function isTownThemeFilterId(value: unknown): value is TownThemeFilterId {
  return value === 'clear' || value === 'autumn' || value === 'rainy'
}

export function getTownThemeFilter(id: TownThemeFilterId | string | undefined): TownThemeFilterConfig {
  if (isTownThemeFilterId(id)) return TOWN_THEME_FILTERS[id]
  return TOWN_THEME_FILTERS.clear
}

export function getTownThemeFilterVariant(
  id: TownThemeFilterId | string | undefined,
  mode: 'dark' | 'light' = 'dark',
): TownThemeFilterVariant {
  return getTownThemeFilter(id).variants[mode]
}

export interface ThreeSceneFilterTarget {
  scene: Pick<THREE.Scene, 'background' | 'fog'>
  ambientLight?: Pick<THREE.AmbientLight, 'color' | 'intensity'>
  hemiLight?: Pick<THREE.HemisphereLight, 'color' | 'groundColor' | 'intensity'>
  sunLight?: Pick<THREE.DirectionalLight, 'color' | 'intensity' | 'position'>
  renderer?: Pick<THREE.WebGLRenderer, 'toneMappingExposure'>
}

/**
 * Safely applies a permanent appearance filter to a Three.js scene without throwing
 * when optional lights or renderer handles are omitted.
 */
export function applyThemeFilterToScene(
  target: ThreeSceneFilterTarget,
  filterId: TownThemeFilterId | string | undefined,
  mode: 'dark' | 'light' = 'dark',
): TownThemeFilterVariant {
  const variant = getTownThemeFilterVariant(filterId, mode)
  target.scene.background = new THREE.Color(variant.atmosphere.skyColor)
  target.scene.fog = new THREE.Fog(variant.fog.color, variant.fog.near, variant.fog.far)

  if (target.ambientLight) {
    target.ambientLight.color.setHex(variant.lighting.ambientColor)
    target.ambientLight.intensity = variant.lighting.ambientIntensity
  }
  if (target.hemiLight) {
    target.hemiLight.color.setHex(variant.lighting.hemiSkyColor)
    target.hemiLight.groundColor.setHex(variant.lighting.hemiGroundColor)
    target.hemiLight.intensity = variant.lighting.hemiIntensity
  }
  if (target.sunLight) {
    target.sunLight.color.setHex(variant.lighting.sunColor)
    target.sunLight.intensity = variant.lighting.sunIntensity
    target.sunLight.position.set(
      variant.lighting.sunPosition[0],
      variant.lighting.sunPosition[1],
      variant.lighting.sunPosition[2],
    )
  }
  if (target.renderer) {
    target.renderer.toneMappingExposure = variant.atmosphere.exposure
  }
  return variant
}
