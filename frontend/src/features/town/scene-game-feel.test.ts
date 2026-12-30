import * as THREE from 'three'
import { describe, expect, it, vi } from 'vitest'
import {
  DUST_DURATION_SEC,
  DUST_POOL_SIZE,
  DUST_PUFFS_PER_BURST,
  HALO_POOL_SIZE,
  PLACEMENT_SPRING_DURATION_SEC,
  SceneGameFeel,
  UPGRADE_PULSE_DURATION_SEC,
  evaluatePlacementSpringScale,
  evaluateUpgradePopScale,
} from './scene-game-feel'

function makeCameraRig(camPos: [number, number, number] = [14, 24, 34], targetPos: [number, number, number] = [0, 0, 4]) {
  const camera = new THREE.PerspectiveCamera(42, 16 / 9, 0.5, 360)
  camera.position.set(...camPos)
  const target = new THREE.Vector3(...targetPos)
  return { camera, target }
}

function stepFor(feel: SceneGameFeel, totalSec: number, dt = 1 / 60) {
  let remaining = totalSec
  while (remaining > 1e-6) {
    const step = Math.min(dt, remaining)
    feel.step(step)
    remaining -= step
  }
}

describe('SceneGameFeel building juice and camera controller', () => {
  it('animates placement squash-and-stretch spring and settles cleanly to 1.0 without drift', () => {
    const { camera, target } = makeCameraRig()
    const feel = new SceneGameFeel(camera, target)
    const building = new THREE.Group()
    building.position.set(4, 0, -6)

    expect(feel.isActive()).toBe(false)
    feel.triggerPlacementPop('b1', building, 4)

    expect(feel.isActive()).toBe(true)
    // Immediate impact squash: lower Y, wider X/Z.
    expect(building.scale.y).toBeLessThan(0.8)
    expect(building.scale.x).toBeGreaterThan(1.1)
    expect(building.scale.z).toBeCloseTo(building.scale.x, 5)

    // Overshoot peak around ~150ms (u ~ 0.4).
    stepFor(feel, 0.15, 1 / 60)
    expect(building.scale.y).toBeGreaterThan(1.05)
    expect(building.scale.x).toBeLessThan(1.0)

    // Overlapping re-trigger 30ms later must still settle to exact (1, 1, 1) with no drift.
    stepFor(feel, 0.03, 1 / 60)
    feel.triggerPlacementPop('b1', building, 4)
    stepFor(feel, PLACEMENT_SPRING_DURATION_SEC + 0.05, 1 / 60)

    expect(building.scale.x).toBe(1)
    expect(building.scale.y).toBe(1)
    expect(building.scale.z).toBe(1)
    expect(feel.getPoolStats().activeScaleCount).toBe(0)

    // Once dust puffs finish too, controller returns to idle (0 active work).
    stepFor(feel, DUST_DURATION_SEC + 0.15, 1 / 60)
    expect(feel.isActive()).toBe(false)

    // Pure curve boundary checks.
    expect(evaluatePlacementSpringScale(1)).toEqual({ x: 1, y: 1, z: 1 })
    expect(evaluateUpgradePopScale(1)).toEqual({ x: 1, y: 1, z: 1 })
    feel.dispose()
  })

  it('strictly reuses pooled dust puffs and disposes all pooled geometries and materials', () => {
    const { camera, target } = makeCameraRig()
    const feel = new SceneGameFeel(camera, target)
    const initialChildCount = feel.group.children.length
    expect(initialChildCount).toBe(DUST_POOL_SIZE + HALO_POOL_SIZE)

    // Collect geometry & material references to verify dispose() calls.
    const materials = new Set<THREE.Material>()
    const geometries = new Set<THREE.BufferGeometry>()
    for (const child of feel.group.children) {
      const mesh = child as THREE.Mesh
      geometries.add(mesh.geometry)
      materials.add(mesh.material as THREE.Material)
    }
    expect(geometries.size).toBe(2) // 1 shared dust geo + 1 shared halo geo
    expect(materials.size).toBe(DUST_POOL_SIZE + HALO_POOL_SIZE)

    const geoSpies = Array.from(geometries).map((g) => vi.spyOn(g, 'dispose'))
    const matSpies = Array.from(materials).map((m) => vi.spyOn(m, 'dispose'))

    // Single placement activates exactly DUST_PUFFS_PER_BURST (8) puffs.
    const b0 = new THREE.Group()
    b0.position.set(0, 0, 0)
    feel.triggerPlacementPop('b0', b0, 2)
    expect(feel.getPoolStats().activeDustCount).toBe(DUST_PUFFS_PER_BURST)

    // Rapid-fire 6 placements (48 puffs requested > 32 pool size): pool recycles oldest slots, never allocates.
    for (let i = 1; i <= 5; i++) {
      stepFor(feel, 0.04, 1 / 60)
      const b = new THREE.Group()
      b.position.set(i * 4, 0, i * 2)
      feel.triggerPlacementPop(`b${i}`, b, 2)
    }
    expect(feel.group.children.length).toBe(initialChildCount)
    expect(feel.getPoolStats().dustPoolSize).toBe(DUST_POOL_SIZE)
    expect(feel.getPoolStats().activeDustCount).toBeLessThanOrEqual(DUST_POOL_SIZE)

    // After full dust duration, every pooled puff returns to hidden inactive state.
    stepFor(feel, DUST_DURATION_SEC + 0.2, 1 / 60)
    expect(feel.getPoolStats().activeDustCount).toBe(0)
    for (const child of feel.group.children) {
      expect(child.visible).toBe(false)
    }

    feel.dispose()
    expect(feel.group.children.length).toBe(0)
    for (const spy of geoSpies) expect(spy).toHaveBeenCalledTimes(1)
    for (const spy of matSpies) expect(spy).toHaveBeenCalledTimes(1)
  })

  it('plays upgrade golden halo rising animation and scale pop settling cleanly to 1.0', () => {
    const { camera, target } = makeCameraRig()
    const feel = new SceneGameFeel(camera, target)
    const building = new THREE.Group()
    building.position.set(-8, 0.2, 10)

    feel.triggerUpgradePulse('u1', building, 4)
    expect(feel.getPoolStats().activeHaloCount).toBe(1)
    expect(feel.getPoolStats().activeScaleCount).toBe(1)

    const haloMesh = feel.group.children.find((c) => c.name === 'upgrade-halo-0') as THREE.Mesh
    expect(haloMesh.visible).toBe(true)
    const startY = haloMesh.position.y

    stepFor(feel, 0.12, 1 / 60)
    expect(building.scale.y).toBeGreaterThan(1.08)
    expect(haloMesh.position.y).toBeGreaterThan(startY + 0.5)

    stepFor(feel, UPGRADE_PULSE_DURATION_SEC, 1 / 60)
    expect(building.scale.x).toBe(1)
    expect(building.scale.y).toBe(1)
    expect(building.scale.z).toBe(1)
    expect(feel.getPoolStats().activeHaloCount).toBe(0)
    expect(haloMesh.visible).toBe(false)
    expect(feel.isActive()).toBe(false)
    feel.dispose()
  })

  it('glides camera smoothly via flyTo with frame-rate-independent exponential damping', () => {
    const rig30 = makeCameraRig([14, 24, 34], [0, 0, 4])
    const rig144 = makeCameraRig([14, 24, 34], [0, 0, 4])
    const feel30 = new SceneGameFeel(rig30.camera, rig30.target)
    const feel144 = new SceneGameFeel(rig144.camera, rig144.target)

    feel30.flyTo(30, -20, 26)
    feel144.flyTo(30, -20, 26)

    stepFor(feel30, 0.25, 1 / 30)
    stepFor(feel144, 0.25, 1 / 144)

    // Both frame rates should reach virtually the same intermediate position (within ~1.5 units out of 38).
    expect(rig30.target.distanceTo(rig144.target)).toBeLessThan(1.5)
    expect(rig30.camera.position.distanceTo(rig144.camera.position)).toBeLessThan(1.5)

    // Complete the glide and verify exact arrival & idle deactivation.
    stepFor(feel30, 1.5, 1 / 60)
    expect(feel30.isFlying()).toBe(false)
    expect(feel30.isActive()).toBe(false)
    expect(rig30.target.x).toBeCloseTo(30, 2)
    expect(rig30.target.z).toBeCloseTo(-20, 2)
    expect(rig30.camera.position.distanceTo(rig30.target)).toBeCloseTo(26, 1)

    feel30.dispose()
    feel144.dispose()
  })

  it('engages citizen follow-cam smoothly and releases without jumps on drag, wheel, escape, or despawn', () => {
    const { camera, target } = makeCameraRig([20, 24, 32], [0, 0, 0])
    const onFollowChange = vi.fn()
    const feel = new SceneGameFeel(camera, target, { onFollowChange })

    let citizenPos: { x: number; y: number; z: number } | null = { x: 10, y: 0.08, z: -4 }
    expect(feel.followEntity('citizen_7', () => citizenPos)).toBe(true)
    expect(feel.isFollowing()).toBe(true)
    expect(feel.getFollowedEntityId()).toBe('citizen_7')
    expect(onFollowChange).toHaveBeenLastCalledWith('citizen_7')

    // Move citizen along sidewalk while stepping follow-cam.
    for (let i = 0; i < 60; i++) {
      citizenPos = { x: 10 + i * 0.05, y: 0.08, z: -4 + i * 0.02 }
      feel.step(1 / 60)
    }
    expect(target.distanceTo(new THREE.Vector3(citizenPos!.x, citizenPos!.y + 0.55, citizenPos!.z))).toBeLessThan(0.6)
    const dist = camera.position.distanceTo(target)
    expect(dist).toBeGreaterThan(9.5)
    expect(dist).toBeLessThan(14.0)

    // Manual pointer drag releases follow-cam cleanly with zero camera jump.
    const posBeforeDrag = camera.position.clone()
    const targetBeforeDrag = target.clone()
    feel.handleUserInput('drag')
    expect(feel.isFollowing()).toBe(false)
    expect(feel.getFollowedEntityId()).toBeNull()
    expect(onFollowChange).toHaveBeenLastCalledWith(null)
    expect(camera.position.equals(posBeforeDrag)).toBe(true)
    expect(target.equals(targetBeforeDrag)).toBe(true)

    // Wheel zoom release.
    feel.followEntity('citizen_7', () => citizenPos)
    feel.handleUserInput('wheel')
    expect(feel.isFollowing()).toBe(false)

    // Escape key release.
    feel.followEntity('citizen_7', () => citizenPos)
    feel.handleUserInput('escape')
    expect(feel.isFollowing()).toBe(false)

    // Despawned entity cleanly stops follow on next step.
    feel.followEntity('citizen_7', () => citizenPos)
    citizenPos = null
    feel.step(1 / 60)
    expect(feel.isFollowing()).toBe(false)
    expect(onFollowChange).toHaveBeenLastCalledWith(null)

    feel.dispose()
  })

  it('respects prefers-reduced-motion by bypassing springs, particles, halos, and fly-to easing', () => {
    const { camera, target } = makeCameraRig([14, 24, 34], [0, 0, 4])
    const feel = new SceneGameFeel(camera, target, { reducedMotion: true })
    const building = new THREE.Group()
    building.position.set(2, 0, 2)

    feel.triggerPlacementPop('rm1', building, 4)
    expect(building.scale.x).toBe(1)
    expect(building.scale.y).toBe(1)
    expect(building.scale.z).toBe(1)
    expect(feel.getPoolStats().activeDustCount).toBe(0)
    expect(feel.isActive()).toBe(false)

    feel.triggerUpgradePulse('rm1', building, 4)
    expect(feel.getPoolStats().activeHaloCount).toBe(0)
    expect(feel.isActive()).toBe(false)

    // flyTo snaps immediately in reduced-motion mode.
    feel.flyTo(-18, 12, 24)
    expect(feel.isFlying()).toBe(false)
    expect(target.x).toBeCloseTo(-18, 4)
    expect(target.z).toBeCloseTo(12, 4)

    // Toggling reducedMotion mid-effect snaps in-flight springs & particles back to rest immediately.
    feel.setReducedMotion(false)
    feel.triggerPlacementPop('rm2', building, 4)
    feel.triggerUpgradePulse('rm3', building, 4)
    feel.flyTo(40, 40)
    expect(feel.isActive()).toBe(true)

    feel.setReducedMotion(true)
    expect(building.scale.x).toBe(1)
    expect(building.scale.y).toBe(1)
    expect(building.scale.z).toBe(1)
    expect(feel.getPoolStats().activeDustCount).toBe(0)
    expect(feel.getPoolStats().activeHaloCount).toBe(0)
    expect(feel.isFlying()).toBe(false)
    expect(target.x).toBeCloseTo(40, 4)
    expect(target.z).toBeCloseTo(40, 4)

    // Follow-cam under reducedMotion still tracks without yaw drift.
    const pos = { x: 40, y: 0.08, z: 40 }
    feel.followEntity('citizen_rm', () => pos)
    stepFor(feel, 2.0, 1 / 60)
    const yawAfterSettle = Math.atan2(camera.position.x - pos.x, camera.position.z - pos.z)
    stepFor(feel, 1.0, 1 / 60)
    const yawLater = Math.atan2(camera.position.x - pos.x, camera.position.z - pos.z)
    expect(Math.abs(yawLater - yawAfterSettle)).toBeLessThan(0.01)

    feel.dispose()
  })
})
