import * as THREE from 'three'
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { townAssetUrl } from './api'
import { buildProceduralBuildingModel, isProceduralBuildingModel } from './scene-air-transit'
import { COMPUTE_CENTER_MODEL_ID } from './scene-compute-center'
import { TILE_UNIT } from './types'

export interface CachedModelPrototype {
  modelId: string
  scene: THREE.Group
  size: THREE.Vector3
  center: THREE.Vector3
  minY: number
  maxY: number
  sharedGeometries: ReadonlySet<THREE.BufferGeometry>
  sharedMaterials: ReadonlySet<THREE.Material>
  nightGlowEligible: boolean
}

export interface TownModelLoaderOptions {
  resolveUrl?: (modelId: string) => string
  loader?: Pick<GLTFLoader, 'load'>
  onPrototypeLoaded?: (proto: CachedModelPrototype) => void
}

const TEXTURE_SLOTS = [
  'map',
  'normalMap',
  'roughnessMap',
  'metalnessMap',
  'aoMap',
  'emissiveMap',
  'alphaMap',
  'bumpMap',
  'specularMap',
  'lightMap',
] as const

export const WINDOW_HINT_RE = /window|janela|vidro|glass|lamp|light|luz|farol|neon|screen|tela|glow|emissiv/i

/**
 * All 207 GLB models in `kit-cidade-lowpoly` share one unified physical world scale:
 * 2.0 GLB units = 1.0 grid tile (`KIT_UNIFORM_SCALE = 0.5` tiles per GLB unit).
 */
export const KIT_UNIFORM_SCALE = 0.5

export const BUILDING_LOT_FILL_RATIO = 0.96

export function isFlushGroundTileModel(modelId: string): boolean {
  return modelId.startsWith('ruas/') || modelId.startsWith('terreno/')
}

/**
 * Computes prototype Y offset relative to terrain groundY.
 * Models authored with their walking/ground surface at Y=0 and an underground dirt/foundation skirt
 * below Y=0 keep Y=0 flush with terrain (+4mm anti-z-fighting offset) so the skirt stays buried.
 */
export function computePrototypePlacementY(
  _modelId: string,
  minY: number,
  maxY: number,
  scale: number,
): number {
  if (minY < -0.05 && maxY >= -0.001) {
    return 0.004
  }
  const y = -minY * scale
  return y === 0 ? 0 : y
}

/**
 * Returns lot horizontal span cap and unified physical scale cap (`KIT_UNIFORM_SCALE * tileUnit`).
 * Models render at their true authored physical scale instead of stretching to fill the lot,
 * clamping down only when a raw GLB overflows its footprint (`1.0` span for flush ground tiles,
 * `0.96` for buildings/props).
 */
export function getModelScaleBounds(
  modelId: string,
  footprintSpan: number,
  tileUnit: number = TILE_UNIT,
): { maxSpan: number; maxHeight: number; maxScale: number } {
  const maxSpan = isFlushGroundTileModel(modelId)
    ? footprintSpan
    : footprintSpan * BUILDING_LOT_FILL_RATIO
  return {
    maxSpan,
    maxHeight: Number.POSITIVE_INFINITY,
    maxScale: KIT_UNIFORM_SCALE * tileUnit,
  }
}

export function isWindowGlowMaterial(mat: THREE.Material): boolean {
  return WINDOW_HINT_RE.test(mat.name || '')
}

function collectMaterialTextures(mat: THREE.Material, out: Set<THREE.Texture>) {
  const m = mat as unknown as Record<string, unknown>
  for (const key of TEXTURE_SLOTS) {
    const tex = m[key]
    if (tex && typeof (tex as THREE.Texture).dispose === 'function') {
      out.add(tex as THREE.Texture)
    }
  }
}

export function disposeMaterialTextures(mat: THREE.Material, seenTextures?: Set<THREE.Texture>) {
  const textures = new Set<THREE.Texture>()
  collectMaterialTextures(mat, textures)
  for (const tex of textures) {
    if (seenTextures?.has(tex)) continue
    seenTextures?.add(tex)
    tex.dispose()
  }
}

/**
 * Disposes all non-protected GPU geometries, materials, and textures under `root`,
 * deduplicating shared references within the subtree so no resource is double-freed.
 */
export function disposeObject3DResources(
  root: THREE.Object3D,
  protectedGeometries?: ReadonlySet<THREE.BufferGeometry>,
  protectedMaterials?: ReadonlySet<THREE.Material>,
) {
  const disposedGeos = new Set<THREE.BufferGeometry>()
  const disposedMats = new Set<THREE.Material>()
  const disposedTexs = new Set<THREE.Texture>()

  root.traverse((obj) => {
    const mesh = obj as THREE.Mesh
    if (mesh.geometry && !protectedGeometries?.has(mesh.geometry) && !disposedGeos.has(mesh.geometry)) {
      disposedGeos.add(mesh.geometry)
      mesh.geometry.dispose()
    }
    if (mesh.material) {
      const mats = Array.isArray(mesh.material) ? mesh.material : [mesh.material]
      for (const m of mats) {
        if (!m || protectedMaterials?.has(m) || disposedMats.has(m)) continue
        disposedMats.add(m)
        disposeMaterialTextures(m, disposedTexs)
        m.dispose()
      }
    }
  })
}

export function isNightGlowEligible(_modelId: string, materials: ReadonlySet<THREE.Material>): boolean {
  for (const m of materials) {
    if (isWindowGlowMaterial(m)) return true
  }
  return false
}

function buildPrototypeFromRoot(modelId: string, loadedRoot: THREE.Object3D): CachedModelPrototype {
  // Wrap in an identity-transform Group so cached bounds and instance scaling preserve any baked glTF root transform.
  const wrapper = new THREE.Group()
  wrapper.name = `proto-${modelId}`
  wrapper.add(loadedRoot)
  wrapper.updateMatrixWorld(true)

  const sharedGeometries = new Set<THREE.BufferGeometry>()
  const sharedMaterials = new Set<THREE.Material>()

  wrapper.traverse((obj) => {
    const mesh = obj as THREE.Mesh
    if (!mesh.isMesh) return
    if (mesh.geometry) sharedGeometries.add(mesh.geometry)
    const mats = Array.isArray(mesh.material) ? mesh.material : mesh.material ? [mesh.material] : []
    for (const mat of mats) {
      sharedMaterials.add(mat)
      const std = mat as THREE.MeshStandardMaterial
      if (std.map && std.map.colorSpace !== THREE.SRGBColorSpace) {
        std.map.colorSpace = THREE.SRGBColorSpace
      }
      if (std.emissiveMap && std.emissiveMap.colorSpace !== THREE.SRGBColorSpace) {
        std.emissiveMap.colorSpace = THREE.SRGBColorSpace
      }
    }
  })

  const box = new THREE.Box3().setFromObject(wrapper)
  const size = new THREE.Vector3()
  const center = new THREE.Vector3()
  if (box.isEmpty()) {
    size.set(1, 1, 1)
    center.set(0, 0.5, 0)
  } else {
    box.getSize(size)
    box.getCenter(center)
  }

  return {
    modelId,
    scene: wrapper,
    size,
    center,
    minY: box.isEmpty() ? 0 : box.min.y,
    maxY: box.isEmpty() ? 1 : box.max.y,
    sharedGeometries,
    sharedMaterials,
    nightGlowEligible: isNightGlowEligible(modelId, sharedMaterials),
  }
}

/**
 * Instantiates a lightweight clone of a cached prototype that shares all BufferGeometry
 * and Material references directly with the prototype (zero deep-cloning, zero per-instance Box3 scans).
 */
export function instantiateSharedPrototype(
  proto: CachedModelPrototype,
  footprintSpan: number,
  buildingId: string,
  originalMaterials: WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>,
  options?: { castShadow?: boolean; tileUnit?: number },
): THREE.Group {
  const clone = proto.scene.clone(true)
  const maxXZ = Math.max(proto.size.x, proto.size.z, 0.01)
  const maxY = Math.max(proto.size.y, 0.01)
  const bounds = getModelScaleBounds(proto.modelId, footprintSpan, options?.tileUnit ?? TILE_UNIT)
  const scale = Math.min(bounds.maxScale, bounds.maxSpan / maxXZ, bounds.maxHeight / maxY)
  clone.scale.setScalar(scale)
  clone.position.set(
    -proto.center.x * scale,
    computePrototypePlacementY(proto.modelId, proto.minY, proto.maxY, scale),
    -proto.center.z * scale,
  )

  const defaultCastShadow = options?.castShadow ?? true
  clone.traverse((obj) => {
    const mesh = obj as THREE.Mesh
    if (!mesh.isMesh) return
    mesh.castShadow = defaultCastShadow && !mesh.userData.disableCastShadow
    mesh.receiveShadow = true
    mesh.userData.buildingId = buildingId
    originalMaterials.set(mesh, mesh.material)
  })
  return clone
}

/**
 * Centralized GLB, procedural, and placeholder model prototype cache for Roami World.
 * Guarantees geometry & material reference sharing across 855+ buildings and single-pass
 * non-double-freeing GPU cleanup on unmount.
 */
export class TownModelLoader {
  private loader: Pick<GLTFLoader, 'load'>
  private resolveUrl: (modelId: string) => string
  private onPrototypeLoaded?: (proto: CachedModelPrototype) => void

  private prototypes = new Map<string, CachedModelPrototype | null>()
  private pending = new Map<string, Promise<CachedModelPrototype | null>>()
  private proceduralPrototypes = new Map<string, CachedModelPrototype | null>()

  // Shared unit geometry + per-category materials for instant placeholders before GLBs arrive.
  private unitBoxGeo: THREE.BoxGeometry
  private placeholderRoofMat: THREE.MeshStandardMaterial
  private placeholderBodyMats = new Map<number, THREE.MeshStandardMaterial>()

  public readonly protectedGeometries = new Set<THREE.BufferGeometry>()
  public readonly protectedMaterials = new Set<THREE.Material>()

  private disposed = false

  constructor(options: TownModelLoaderOptions = {}) {
    this.loader = options.loader ?? new GLTFLoader()
    this.resolveUrl = options.resolveUrl ?? townAssetUrl
    this.onPrototypeLoaded = options.onPrototypeLoaded

    this.unitBoxGeo = new THREE.BoxGeometry(1, 1, 1)
    this.placeholderRoofMat = new THREE.MeshStandardMaterial({
      color: 0xe6edf3,
      roughness: 0.65,
      metalness: 0.05,
    })
    this.protectedGeometries.add(this.unitBoxGeo)
    this.protectedMaterials.add(this.placeholderRoofMat)
  }

  /** Registers an externally constructed prototype (useful for tests or preloaded scenes). */
  public registerPrototype(modelId: string, root: THREE.Object3D): CachedModelPrototype {
    const proto = buildPrototypeFromRoot(modelId, root)
    this.trackPrototypeResources(proto)
    this.prototypes.set(modelId, proto)
    this.onPrototypeLoaded?.(proto)
    return proto
  }

  public getCachedPrototype(modelId: string): CachedModelPrototype | null | undefined {
    return this.prototypes.get(modelId)
  }

  public getProceduralPrototype(modelId: string, tier = 1): CachedModelPrototype | null {
    if (this.disposed || !isProceduralBuildingModel(modelId)) return null
    const clampedTier = !Number.isFinite(tier) || tier <= 1 ? 1 : tier === 2 ? 2 : 3
    const cacheKey = modelId === COMPUTE_CENTER_MODEL_ID ? `${modelId}@t${clampedTier}` : modelId
    if (this.proceduralPrototypes.has(cacheKey)) {
      return this.proceduralPrototypes.get(cacheKey) ?? null
    }
    const built = buildProceduralBuildingModel(modelId, clampedTier)
    if (!built) {
      this.proceduralPrototypes.set(cacheKey, null)
      return null
    }
    const proto = buildPrototypeFromRoot(cacheKey, built)
    proto.scene.userData.disableCastShadow = Boolean(built.userData.disableCastShadow)
    this.trackPrototypeResources(proto)
    this.proceduralPrototypes.set(cacheKey, proto)
    return proto
  }

  /** Instantiates a procedural building sharing prototype geometry & material buffers. */
  public instantiateProcedural(
    modelId: string,
    buildingId: string,
    originalMaterials: WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>,
    tier = 1,
  ): THREE.Group | null {
    const proto = this.getProceduralPrototype(modelId, tier)
    if (!proto) return null
    const clone = proto.scene.clone(true)
    const disableCastShadow = Boolean(proto.scene.userData.disableCastShadow)
    clone.traverse((obj) => {
      const mesh = obj as THREE.Mesh
      if (!mesh.isMesh) return
      mesh.castShadow = !(disableCastShadow || mesh.userData.disableCastShadow)
      mesh.receiveShadow = true
      mesh.userData.buildingId = buildingId
      originalMaterials.set(mesh, mesh.material)
    })
    return clone
  }

  /** Creates a zero-allocation-geometry placeholder building sharing unit BoxGeometry & category materials. */
  public createPlaceholderBuilding(
    width: number,
    height: number,
    depth: number,
    colorHex: number,
    buildingId: string,
    originalMaterials: WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>,
  ): THREE.Group {
    let bodyMat = this.placeholderBodyMats.get(colorHex)
    if (!bodyMat) {
      bodyMat = new THREE.MeshStandardMaterial({ color: colorHex, roughness: 0.72, metalness: 0.08 })
      this.placeholderBodyMats.set(colorHex, bodyMat)
      this.protectedMaterials.add(bodyMat)
    }

    const holder = new THREE.Group()
    holder.name = 'placeholder-building'

    const body = new THREE.Mesh(this.unitBoxGeo, bodyMat)
    body.scale.set(width, height, depth)
    body.position.y = height / 2
    body.castShadow = true
    body.receiveShadow = true
    body.userData.buildingId = buildingId
    originalMaterials.set(body, bodyMat)
    holder.add(body)

    const roof = new THREE.Mesh(this.unitBoxGeo, this.placeholderRoofMat)
    roof.scale.set(width * 1.077, 0.16, depth * 1.077)
    roof.position.y = height + 0.08
    roof.castShadow = true
    roof.userData.buildingId = buildingId
    originalMaterials.set(roof, this.placeholderRoofMat)
    holder.add(roof)

    return holder
  }

  public loadGlbPrototype(modelId: string): Promise<CachedModelPrototype | null> {
    if (this.disposed) return Promise.resolve(null)
    if (this.prototypes.has(modelId)) {
      return Promise.resolve(this.prototypes.get(modelId) ?? null)
    }
    const existing = this.pending.get(modelId)
    if (existing) return existing

    const url = this.resolveUrl(modelId)
    const promise = new Promise<CachedModelPrototype | null>((resolve) => {
      this.loader.load(
        url,
        (gltf) => {
          this.pending.delete(modelId)
          if (this.disposed) {
            disposeObject3DResources(gltf.scene)
            resolve(null)
            return
          }
          const proto = buildPrototypeFromRoot(modelId, gltf.scene)
          this.trackPrototypeResources(proto)
          this.prototypes.set(modelId, proto)
          this.onPrototypeLoaded?.(proto)
          resolve(proto)
        },
        undefined,
        () => {
          this.pending.delete(modelId)
          if (!this.disposed) {
            this.prototypes.set(modelId, null)
          }
          resolve(null)
        },
      )
    })
    this.pending.set(modelId, promise)
    return promise
  }

  public isProtectedGeometry(geo: THREE.BufferGeometry): boolean {
    return this.protectedGeometries.has(geo)
  }

  public isProtectedMaterial(mat: THREE.Material): boolean {
    return this.protectedMaterials.has(mat)
  }

  /**
   * Disposes only instance-owned GPU resources under `root`, preserving all shared
   * loader prototype geometries/materials as well as optional scene-level protected sets.
   */
  public disposeInstance(
    root: THREE.Object3D,
    extraProtectedGeometries?: ReadonlySet<THREE.BufferGeometry>,
    extraProtectedMaterials?: ReadonlySet<THREE.Material>,
  ) {
    const disposedGeos = new Set<THREE.BufferGeometry>()
    const disposedMats = new Set<THREE.Material>()
    const disposedTexs = new Set<THREE.Texture>()

    root.traverse((obj) => {
      const mesh = obj as THREE.Mesh
      const geo = mesh.geometry
      if (
        geo
        && !this.protectedGeometries.has(geo)
        && !extraProtectedGeometries?.has(geo)
        && !disposedGeos.has(geo)
      ) {
        disposedGeos.add(geo)
        geo.dispose()
      }
      if (mesh.material) {
        const mats = Array.isArray(mesh.material) ? mesh.material : [mesh.material]
        for (const m of mats) {
          if (
            !m
            || this.protectedMaterials.has(m)
            || extraProtectedMaterials?.has(m)
            || disposedMats.has(m)
          ) {
            continue
          }
          disposedMats.add(m)
          disposeMaterialTextures(m, disposedTexs)
          m.dispose()
        }
      }
    })
  }

  /**
   * Disposes all cached prototype geometries, materials, and textures exactly once.
   * Safe to call multiple times (idempotent).
   */
  public dispose() {
    if (this.disposed) return
    this.disposed = true

    const seenTexs = new Set<THREE.Texture>()
    for (const geo of this.protectedGeometries) {
      geo.dispose()
    }
    for (const mat of this.protectedMaterials) {
      disposeMaterialTextures(mat, seenTexs)
      mat.dispose()
    }

    this.protectedGeometries.clear()
    this.protectedMaterials.clear()
    this.prototypes.clear()
    this.pending.clear()
    this.proceduralPrototypes.clear()
    this.placeholderBodyMats.clear()
  }

  private trackPrototypeResources(proto: CachedModelPrototype) {
    for (const g of proto.sharedGeometries) this.protectedGeometries.add(g)
    for (const m of proto.sharedMaterials) this.protectedMaterials.add(m)
  }
}
