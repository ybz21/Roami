import * as THREE from 'three'

export const PLACEMENT_SPRING_DURATION_SEC = 0.38
export const UPGRADE_PULSE_DURATION_SEC = 0.45
export const DUST_PUFFS_PER_BURST = 8
export const DUST_POOL_SIZE = 32
export const DUST_DURATION_SEC = 0.42
export const HALO_POOL_SIZE = 6

const FLY_DAMP_RATE = 7.5
const FOLLOW_TARGET_RATE = 6.5
const FOLLOW_CAM_RATE = 4.5
const FOLLOW_HORIZ_DIST = 9.0
const FOLLOW_ELEV_Y = 7.4
const FOLLOW_TARGET_Y_OFFSET = 0.55
const FOLLOW_YAW_DRIFT_RAD_PER_SEC = 0.1

export interface FollowPosition {
  x: number
  y: number
  z: number
  heading?: number
}

export type FollowResolver = () => FollowPosition | null

export type CameraUserInputKind = 'drag' | 'wheel' | 'escape'

export interface SceneGameFeelOptions {
  reducedMotion?: boolean
  onFollowChange?: (entityId: string | null) => void
  minCameraDistance?: number
  maxCameraDistance?: number
}

export interface FlyToOptions {
  minDistance?: number
  maxDistance?: number
}

export interface GameFeelPoolStats {
  dustPoolSize: number
  activeDustCount: number
  haloPoolSize: number
  activeHaloCount: number
  activeScaleCount: number
  isFlying: boolean
  isFollowing: boolean
}

interface ScaleAnim {
  kind: 'placement' | 'upgrade'
  object: THREE.Object3D
  elapsed: number
  duration: number
}

interface DustPuffSlot {
  mesh: THREE.Mesh
  material: THREE.MeshBasicMaterial
  active: boolean
  elapsed: number
  duration: number
  originX: number
  originY: number
  originZ: number
  dirX: number
  dirZ: number
  startRadius: number
  travelRadius: number
  riseY: number
  baseScale: number
}

interface HaloSlot {
  mesh: THREE.Mesh
  material: THREE.MeshBasicMaterial
  active: boolean
  elapsed: number
  duration: number
  originX: number
  originY: number
  originZ: number
  startScale: number
  endScale: number
  riseY: number
}

interface FollowState {
  entityId: string
  resolver: FollowResolver
  yaw: number
}

/**
 * Evaluates a volume-preserving damped squash & stretch spring over normalized time u in [0, 1].
 * Starts squashed on impact (scaleY < 1, scaleXZ > 1), overshoots upward, and lands cleanly at 1.0.
 */
export function evaluatePlacementSpringScale(u: number): { x: number; y: number; z: number } {
  if (u >= 1) return { x: 1, y: 1, z: 1 }
  const clamped = u <= 0 ? 0 : u
  const syOffset = -0.35 * Math.exp(-2.4 * clamped) * Math.cos(clamped * Math.PI * 2.5)
  const y = Math.max(0.55, 1 + syOffset)
  const xz = 1 / Math.sqrt(y)
  return { x: xz, y, z: xz }
}

/**
 * Evaluates a celebratory upward pop & settle curve over normalized time u in [0, 1].
 */
export function evaluateUpgradePopScale(u: number): { x: number; y: number; z: number } {
  if (u <= 0 || u >= 1) return { x: 1, y: 1, z: 1 }
  const syOffset = 0.26 * Math.sin(u * Math.PI * 2.0) * Math.exp(-1.9 * u)
  const y = Math.max(0.85, 1 + syOffset)
  const xz = 1 / Math.sqrt(y)
  return { x: xz, y, z: xz }
}

/**
 * Cohesive Three.js game-feel & camera controller for Roami World:
 * - Volume-preserving building placement squash & stretch spring + zero-allocation pooled dust ring
 * - Building upgrade golden upward halo ring + gentle celebratory scale pop
 * - Frame-rate-independent exponential camera fly-to & cozy aerial citizen follow-cam
 */
export class SceneGameFeel {
  public readonly group = new THREE.Group()

  private camera: THREE.Camera
  private target: THREE.Vector3
  private reducedMotion: boolean
  private onFollowChange?: (entityId: string | null) => void
  private minCameraDistance: number
  private maxCameraDistance: number

  private buildingAnims = new Map<string, ScaleAnim>()
  private dustGeo: THREE.DodecahedronGeometry
  private dustPool: DustPuffSlot[] = []
  private activeDustCount = 0

  private haloGeo: THREE.RingGeometry
  private haloPool: HaloSlot[] = []
  private activeHaloCount = 0

  private flyActive = false
  private flyGoalTarget = new THREE.Vector3()
  private flyGoalCam = new THREE.Vector3()
  private followState: FollowState | null = null

  // Reusable scratch vectors to guarantee zero per-frame allocations.
  private tmpOffset = new THREE.Vector3()
  private tmpGoalTarget = new THREE.Vector3()
  private tmpGoalCam = new THREE.Vector3()
  private disposed = false

  constructor(camera: THREE.Camera, target: THREE.Vector3, options: SceneGameFeelOptions = {}) {
    this.camera = camera
    this.target = target
    this.reducedMotion = Boolean(options.reducedMotion)
    this.onFollowChange = options.onFollowChange
    this.minCameraDistance = options.minCameraDistance ?? 8
    this.maxCameraDistance = options.maxCameraDistance ?? 90
    this.group.name = 'town-game-feel'

    this.dustGeo = new THREE.DodecahedronGeometry(0.22, 0)
    for (let i = 0; i < DUST_POOL_SIZE; i++) {
      const material = new THREE.MeshBasicMaterial({
        color: 0xe6dfd1,
        transparent: true,
        opacity: 0,
        depthWrite: false,
      })
      const mesh = new THREE.Mesh(this.dustGeo, material)
      mesh.visible = false
      mesh.castShadow = false
      mesh.receiveShadow = false
      mesh.name = `dust-puff-${i}`
      this.group.add(mesh)
      this.dustPool.push({
        mesh,
        material,
        active: false,
        elapsed: 0,
        duration: DUST_DURATION_SEC,
        originX: 0,
        originY: 0,
        originZ: 0,
        dirX: 1,
        dirZ: 0,
        startRadius: 0.8,
        travelRadius: 0.9,
        riseY: 0.45,
        baseScale: 1,
      })
    }

    this.haloGeo = new THREE.RingGeometry(0.72, 1.0, 28)
    this.haloGeo.rotateX(-Math.PI / 2)
    for (let i = 0; i < HALO_POOL_SIZE; i++) {
      const material = new THREE.MeshBasicMaterial({
        color: 0xf6c945,
        transparent: true,
        opacity: 0,
        side: THREE.DoubleSide,
        depthWrite: false,
      })
      const mesh = new THREE.Mesh(this.haloGeo, material)
      mesh.visible = false
      mesh.castShadow = false
      mesh.receiveShadow = false
      mesh.name = `upgrade-halo-${i}`
      this.group.add(mesh)
      this.haloPool.push({
        mesh,
        material,
        active: false,
        elapsed: 0,
        duration: UPGRADE_PULSE_DURATION_SEC,
        originX: 0,
        originY: 0,
        originZ: 0,
        startScale: 1,
        endScale: 2,
        riseY: 2.3,
      })
    }
  }

  public setReducedMotion(reduced: boolean) {
    this.reducedMotion = reduced
    if (!reduced) return

    // Snap active scale effects back to rest and hide pooled particles cleanly.
    for (const anim of this.buildingAnims.values()) {
      anim.object.scale.set(1, 1, 1)
    }
    this.buildingAnims.clear()

    for (let i = 0; i < this.dustPool.length; i++) {
      const slot = this.dustPool[i]
      if (!slot.active) continue
      slot.active = false
      slot.mesh.visible = false
      slot.material.opacity = 0
    }
    this.activeDustCount = 0

    for (let i = 0; i < this.haloPool.length; i++) {
      const slot = this.haloPool[i]
      if (!slot.active) continue
      slot.active = false
      slot.mesh.visible = false
      slot.material.opacity = 0
    }
    this.activeHaloCount = 0

    if (this.flyActive) {
      this.target.copy(this.flyGoalTarget)
      this.camera.position.copy(this.flyGoalCam)
      this.flyActive = false
    }
  }

  public isActive(): boolean {
    return (
      !this.disposed
      && (
        this.buildingAnims.size > 0
        || this.activeDustCount > 0
        || this.activeHaloCount > 0
        || this.flyActive
        || this.followState !== null
      )
    )
  }

  public isFollowing(): boolean {
    return this.followState !== null
  }

  public getFollowedEntityId(): string | null {
    return this.followState?.entityId ?? null
  }

  public isFlying(): boolean {
    return this.flyActive
  }

  public getPoolStats(): GameFeelPoolStats {
    return {
      dustPoolSize: this.dustPool.length,
      activeDustCount: this.activeDustCount,
      haloPoolSize: this.haloPool.length,
      activeHaloCount: this.activeHaloCount,
      activeScaleCount: this.buildingAnims.size,
      isFlying: this.flyActive,
      isFollowing: this.followState !== null,
    }
  }

  /** Plays a damped placement squash & stretch spring plus a pooled ring of 8 dust puffs. */
  public triggerPlacementPop(buildingId: string, object: THREE.Object3D, footprintSpan = 2) {
    if (this.disposed) return
    if (this.reducedMotion) {
      object.scale.set(1, 1, 1)
      return
    }

    const initial = evaluatePlacementSpringScale(0)
    object.scale.set(initial.x, initial.y, initial.z)
    this.buildingAnims.set(buildingId, {
      kind: 'placement',
      object,
      elapsed: 0,
      duration: PLACEMENT_SPRING_DURATION_SEC,
    })

    const span = Math.max(1.2, footprintSpan)
    const startRadius = span * 0.42
    const travelRadius = Math.max(0.65, span * 0.36)
    const baseScale = THREE.MathUtils.clamp(span * 0.38, 0.75, 1.45)
    const originX = object.position.x
    const originY = object.position.y + 0.14
    const originZ = object.position.z

    for (let i = 0; i < DUST_PUFFS_PER_BURST; i++) {
      const slot = this.acquireDustSlot()
      const angle = (i / DUST_PUFFS_PER_BURST) * Math.PI * 2 + (i % 2) * 0.14
      const dirX = Math.cos(angle)
      const dirZ = Math.sin(angle)

      if (!slot.active) this.activeDustCount++
      slot.active = true
      slot.elapsed = 0
      slot.duration = DUST_DURATION_SEC * (0.9 + (i % 3) * 0.08)
      slot.originX = originX
      slot.originY = originY
      slot.originZ = originZ
      slot.dirX = dirX
      slot.dirZ = dirZ
      slot.startRadius = startRadius
      slot.travelRadius = travelRadius * (0.92 + (i % 2) * 0.16)
      slot.riseY = 0.38 + (i % 3) * 0.09
      slot.baseScale = baseScale * (0.88 + (i % 3) * 0.12)

      slot.mesh.position.set(originX + dirX * startRadius, originY, originZ + dirZ * startRadius)
      slot.mesh.scale.setScalar(slot.baseScale * 0.55)
      slot.mesh.rotation.set(i * 0.7, angle, i * 0.4)
      slot.material.opacity = 0.62
      slot.mesh.visible = true
    }
  }

  /** Plays a celebratory upward golden halo ring and gentle scale pop when a building upgrades. */
  public triggerUpgradePulse(buildingId: string, object: THREE.Object3D, footprintSpan = 2) {
    if (this.disposed) return
    if (this.reducedMotion) {
      object.scale.set(1, 1, 1)
      return
    }

    object.scale.set(1, 1, 1)
    this.buildingAnims.set(buildingId, {
      kind: 'upgrade',
      object,
      elapsed: 0,
      duration: UPGRADE_PULSE_DURATION_SEC,
    })

    const span = Math.max(1.2, footprintSpan)
    const slot = this.acquireHaloSlot()
    if (!slot.active) this.activeHaloCount++
    slot.active = true
    slot.elapsed = 0
    slot.duration = UPGRADE_PULSE_DURATION_SEC
    slot.originX = object.position.x
    slot.originY = object.position.y
    slot.originZ = object.position.z
    slot.startScale = span * 0.46
    slot.endScale = span * 0.88
    slot.riseY = Math.max(2.0, Math.min(3.4, span * 0.75 + 0.9))

    slot.mesh.position.set(slot.originX, slot.originY + 0.12, slot.originZ)
    slot.mesh.scale.setScalar(slot.startScale)
    slot.material.opacity = 0.2
    slot.mesh.visible = true
  }

  /** Stops tracking a building's scale animation (e.g., before removal/disposal). */
  public cancelBuildingEffect(buildingId: string) {
    const anim = this.buildingAnims.get(buildingId)
    if (!anim) return
    anim.object.scale.set(1, 1, 1)
    this.buildingAnims.delete(buildingId)
  }

  /** Smoothly glides the camera to world coordinate (x, z) using frame-rate-independent damping. */
  public flyTo(x: number, z: number, distance?: number, options?: FlyToOptions) {
    if (this.disposed) return
    this.stopFollow()

    this.tmpOffset.copy(this.camera.position).sub(this.target)
    if (this.tmpOffset.lengthSq() < 1) {
      this.tmpOffset.set(22, 24, 24)
    }

    if (typeof distance === 'number' && Number.isFinite(distance)) {
      const clamped = THREE.MathUtils.clamp(distance, this.minCameraDistance, this.maxCameraDistance)
      this.tmpOffset.setLength(clamped)
    } else if (options && (options.minDistance !== undefined || options.maxDistance !== undefined)) {
      const minD = options.minDistance ?? this.minCameraDistance
      const maxD = options.maxDistance ?? this.maxCameraDistance
      this.tmpOffset.setLength(THREE.MathUtils.clamp(this.tmpOffset.length(), minD, maxD))
    }

    this.flyGoalTarget.set(x, 0, z)
    this.flyGoalCam.copy(this.flyGoalTarget).add(this.tmpOffset)

    if (this.reducedMotion) {
      this.target.copy(this.flyGoalTarget)
      this.camera.position.copy(this.flyGoalCam)
      this.flyActive = false
      return
    }
    this.flyActive = true
  }

  public cancelFlyTo() {
    this.flyActive = false
  }

  /** Smoothly engages aerial sightseeing follow-cam on a world entity. */
  public followEntity(entityId: string, resolver: FollowResolver): boolean {
    if (this.disposed) return false
    const pos = resolver()
    if (!pos) {
      this.stopFollow()
      return false
    }

    this.flyActive = false
    const prevId = this.followState?.entityId ?? null
    // Preserve current viewing azimuth so follow-cam glides in from the user's current angle without whipping.
    const dx = this.camera.position.x - pos.x
    const dz = this.camera.position.z - pos.z
    const yaw = dx * dx + dz * dz > 0.01 ? Math.atan2(dx, dz) : 0.72

    this.followState = { entityId, resolver, yaw }
    if (prevId !== entityId) {
      this.onFollowChange?.(entityId)
    }
    return true
  }

  /** Smoothly releases follow-cam back to free orbit without changing current camera pose. */
  public stopFollow() {
    if (!this.followState) return
    this.followState = null
    if (!this.disposed) {
      this.onFollowChange?.(null)
    }
  }

  /** Releases camera automation cleanly on manual user input (drag, wheel zoom, or Escape). */
  public handleUserInput(kind: CameraUserInputKind) {
    if (kind === 'drag' || kind === 'wheel') {
      this.flyActive = false
    }
    if (this.followState) {
      this.stopFollow()
    }
  }

  /** Advances all active springs, pooled particles, halos, fly-to glides, and follow-cam tracking. */
  public step(dtSec: number) {
    if (this.disposed || dtSec <= 0) return
    const dt = Math.min(dtSec, 0.1)

    if (this.buildingAnims.size > 0) {
      this.stepBuildingAnims(dt)
    }
    if (this.activeDustCount > 0) {
      this.stepDustPool(dt)
    }
    if (this.activeHaloCount > 0) {
      this.stepHaloPool(dt)
    }
    if (this.flyActive) {
      this.stepFlyTo(dt)
    } else if (this.followState) {
      this.stepFollow(dt)
    }
  }

  public dispose() {
    if (this.disposed) return
    this.disposed = true

    for (const anim of this.buildingAnims.values()) {
      anim.object.scale.set(1, 1, 1)
    }
    this.buildingAnims.clear()
    this.followState = null
    this.flyActive = false

    for (let i = 0; i < this.dustPool.length; i++) {
      const slot = this.dustPool[i]
      slot.active = false
      slot.mesh.visible = false
      this.group.remove(slot.mesh)
      slot.material.dispose()
    }
    this.dustPool = []
    this.activeDustCount = 0
    this.dustGeo.dispose()

    for (let i = 0; i < this.haloPool.length; i++) {
      const slot = this.haloPool[i]
      slot.active = false
      slot.mesh.visible = false
      this.group.remove(slot.mesh)
      slot.material.dispose()
    }
    this.haloPool = []
    this.activeHaloCount = 0
    this.haloGeo.dispose()
  }

  private acquireDustSlot(): DustPuffSlot {
    let oldest = this.dustPool[0]
    let oldestProgress = -1
    for (let i = 0; i < this.dustPool.length; i++) {
      const slot = this.dustPool[i]
      if (!slot.active) return slot
      const progress = slot.elapsed / slot.duration
      if (progress > oldestProgress) {
        oldestProgress = progress
        oldest = slot
      }
    }
    return oldest
  }

  private acquireHaloSlot(): HaloSlot {
    let oldest = this.haloPool[0]
    let oldestProgress = -1
    for (let i = 0; i < this.haloPool.length; i++) {
      const slot = this.haloPool[i]
      if (!slot.active) return slot
      const progress = slot.elapsed / slot.duration
      if (progress > oldestProgress) {
        oldestProgress = progress
        oldest = slot
      }
    }
    return oldest
  }

  private stepBuildingAnims(dt: number) {
    for (const [id, anim] of this.buildingAnims.entries()) {
      anim.elapsed += dt
      const u = anim.elapsed / anim.duration
      if (u >= 1) {
        anim.object.scale.set(1, 1, 1)
        this.buildingAnims.delete(id)
        continue
      }
      const s =
        anim.kind === 'placement'
          ? evaluatePlacementSpringScale(u)
          : evaluateUpgradePopScale(u)
      anim.object.scale.set(s.x, s.y, s.z)
    }
  }

  private stepDustPool(dt: number) {
    for (let i = 0; i < this.dustPool.length; i++) {
      const slot = this.dustPool[i]
      if (!slot.active) continue
      slot.elapsed += dt
      const u = slot.elapsed / slot.duration
      if (u >= 1) {
        slot.active = false
        slot.mesh.visible = false
        slot.material.opacity = 0
        this.activeDustCount = Math.max(0, this.activeDustCount - 1)
        continue
      }

      const easeOut = 1 - (1 - u) * (1 - u)
      const r = slot.startRadius + slot.travelRadius * easeOut
      slot.mesh.position.set(
        slot.originX + slot.dirX * r,
        slot.originY + slot.riseY * easeOut,
        slot.originZ + slot.dirZ * r,
      )
      const scaleCurve =
        u < 0.25
          ? 0.55 + (u / 0.25) * 0.65
          : 1.2 - ((u - 0.25) / 0.75) * 0.85
      slot.mesh.scale.setScalar(slot.baseScale * Math.max(0.1, scaleCurve))
      slot.material.opacity = 0.62 * (1 - u) * (1 - u)
    }
  }

  private stepHaloPool(dt: number) {
    for (let i = 0; i < this.haloPool.length; i++) {
      const slot = this.haloPool[i]
      if (!slot.active) continue
      slot.elapsed += dt
      const u = slot.elapsed / slot.duration
      if (u >= 1) {
        slot.active = false
        slot.mesh.visible = false
        slot.material.opacity = 0
        this.activeHaloCount = Math.max(0, this.activeHaloCount - 1)
        continue
      }

      const easeOut = 1 - (1 - u) * (1 - u)
      slot.mesh.position.set(
        slot.originX,
        slot.originY + 0.12 + slot.riseY * easeOut,
        slot.originZ,
      )
      const scale = slot.startScale + (slot.endScale - slot.startScale) * easeOut
      slot.mesh.scale.setScalar(scale)

      const fade =
        u < 0.15
          ? (u / 0.15) * 0.85
          : 0.85 * Math.pow(1 - (u - 0.15) / 0.85, 2)
      slot.material.opacity = Math.max(0, fade)
    }
  }

  private stepFlyTo(dt: number) {
    const alpha = 1 - Math.exp(-FLY_DAMP_RATE * dt)
    this.target.lerp(this.flyGoalTarget, alpha)
    this.camera.position.lerp(this.flyGoalCam, alpha)

    if (
      this.target.distanceToSquared(this.flyGoalTarget) < 0.04 * 0.04
      && this.camera.position.distanceToSquared(this.flyGoalCam) < 0.08 * 0.08
    ) {
      this.target.copy(this.flyGoalTarget)
      this.camera.position.copy(this.flyGoalCam)
      this.flyActive = false
    }
  }

  private stepFollow(dt: number) {
    const state = this.followState
    if (!state) return
    const pos = state.resolver()
    if (!pos) {
      this.stopFollow()
      return
    }

    if (!this.reducedMotion) {
      state.yaw += FOLLOW_YAW_DRIFT_RAD_PER_SEC * dt
    }

    this.tmpGoalTarget.set(pos.x, pos.y + FOLLOW_TARGET_Y_OFFSET, pos.z)
    this.tmpGoalCam.set(
      this.tmpGoalTarget.x + Math.sin(state.yaw) * FOLLOW_HORIZ_DIST,
      this.tmpGoalTarget.y + FOLLOW_ELEV_Y,
      this.tmpGoalTarget.z + Math.cos(state.yaw) * FOLLOW_HORIZ_DIST,
    )

    const targetAlpha = 1 - Math.exp(-FOLLOW_TARGET_RATE * dt)
    const camAlpha = 1 - Math.exp(-FOLLOW_CAM_RATE * dt)
    this.target.lerp(this.tmpGoalTarget, targetAlpha)
    this.camera.position.lerp(this.tmpGoalCam, camAlpha)
  }
}
