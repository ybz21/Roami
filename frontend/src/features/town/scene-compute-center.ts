import * as THREE from 'three'

/** Dedicated procedural futuristic AI Compute Center (energia/compute_center). */
export const COMPUTE_CENTER_MODEL_ID = 'energia/compute_center'

/**
 * Procedural futuristic AI Compute Center (2×2 tiles ≈ 3.48×3.48 world units).
 * Features a deep silver-grey tech plinth, dual-column cyan-blue glowing server
 * array towers, a circular liquid-cooling radiator shroud on top, and micro-comms
 * antenna spires. Night LED bands brighten dynamically via `userData.computeNightGlow`;
 * `castShadow` is disabled across all meshes to keep CPU/GPU shadow cost low.
 */
export function buildComputeCenterModel(): THREE.Group {
  const root = new THREE.Group()
  root.name = 'procedural-compute-center'
  root.userData.disableCastShadow = true

  const baseDarkMat = new THREE.MeshStandardMaterial({ color: 0x263140, roughness: 0.62, metalness: 0.42 })
  const baseSilverMat = new THREE.MeshStandardMaterial({ color: 0x4b5b6e, roughness: 0.46, metalness: 0.5 })
  const trimLightMat = new THREE.MeshStandardMaterial({ color: 0xb6c6d8, roughness: 0.34, metalness: 0.58 })
  const chassisMat = new THREE.MeshStandardMaterial({ color: 0x334154, roughness: 0.42, metalness: 0.54 })
  const darkBayMat = new THREE.MeshStandardMaterial({ color: 0x16202c, roughness: 0.32, metalness: 0.48 })
  const shroudMat = new THREE.MeshStandardMaterial({ color: 0xd2dfec, roughness: 0.3, metalness: 0.52 })

  const rackCyanGlowMat = new THREE.MeshStandardMaterial({
    color: 0x62f4ff,
    emissive: 0x14d4ff,
    emissiveIntensity: 0.85,
    roughness: 0.2,
    metalness: 0.12,
  })
  const rackBlueGlowMat = new THREE.MeshStandardMaterial({
    color: 0x5caeff,
    emissive: 0x2278ff,
    emissiveIntensity: 0.8,
    roughness: 0.22,
    metalness: 0.14,
  })
  const coolingGlowMat = new THREE.MeshStandardMaterial({
    color: 0x4ef6ff,
    emissive: 0x0bc6f4,
    emissiveIntensity: 0.78,
    roughness: 0.18,
    metalness: 0.1,
  })
  const antennaGlowMat = new THREE.MeshStandardMaterial({
    color: 0x8ef9ff,
    emissive: 0x1ee2ff,
    emissiveIntensity: 0.82,
    roughness: 0.18,
    metalness: 0.1,
  })

  // 1. Deep silver-grey stepped tech plinth & illuminated perimeter data bus.
  const lowerPlinth = new THREE.Mesh(new THREE.BoxGeometry(3.48, 0.14, 3.48), baseDarkMat)
  lowerPlinth.position.y = 0.07
  root.add(lowerPlinth)

  const upperPlinth = new THREE.Mesh(new THREE.BoxGeometry(3.24, 0.14, 3.24), baseSilverMat)
  upperPlinth.position.y = 0.21
  root.add(upperPlinth)

  const trimGeoX = new THREE.BoxGeometry(3.32, 0.035, 0.08)
  const trimGeoZ = new THREE.BoxGeometry(0.08, 0.035, 3.32)
  for (const s of [-1, 1]) {
    const railZ = new THREE.Mesh(trimGeoX, trimLightMat)
    railZ.position.set(0, 0.285, s * 1.58)
    root.add(railZ)

    const railX = new THREE.Mesh(trimGeoZ, trimLightMat)
    railX.position.set(s * 1.58, 0.285, 0)
    root.add(railX)

    const busBar = new THREE.Mesh(new THREE.BoxGeometry(2.1, 0.024, 0.06), rackCyanGlowMat)
    busBar.position.set(0, 0.292, s * 1.48)
    busBar.userData.computeNightGlow = 'rack'
    root.add(busBar)
  }

  // Central chilled-water floor channel between the twin server columns.
  const floorTrench = new THREE.Mesh(new THREE.BoxGeometry(0.56, 0.04, 2.52), darkBayMat)
  floorTrench.position.set(0, 0.29, 0)
  root.add(floorTrench)

  const centerConduit = new THREE.Mesh(new THREE.BoxGeometry(0.1, 0.035, 2.38), rackBlueGlowMat)
  centerConduit.position.set(0, 0.315, 0)
  centerConduit.userData.computeNightGlow = 'rack'
  root.add(centerConduit)

  // 2. Dual-column cyan-blue glowing server array towers (left & right).
  const towerBodyGeo = new THREE.BoxGeometry(0.96, 1.52, 2.42)
  const towerCapGeo = new THREE.BoxGeometry(1.04, 0.08, 2.5)
  const cornerRibGeo = new THREE.BoxGeometry(0.09, 1.58, 0.09)
  const louverGeo = new THREE.BoxGeometry(1.0, 0.06, 2.26)
  const vertStripGeo = new THREE.BoxGeometry(0.045, 1.32, 0.14)
  const bladeBandGeo = new THREE.BoxGeometry(1.01, 0.045, 0.22)
  const endCoreGeo = new THREE.BoxGeometry(0.58, 1.24, 0.05)

  for (const side of [-1, 1]) {
    const cx = side * 0.82

    const body = new THREE.Mesh(towerBodyGeo, chassisMat)
    body.position.set(cx, 1.04, 0)
    root.add(body)

    const cap = new THREE.Mesh(towerCapGeo, trimLightMat)
    cap.position.set(cx, 1.84, 0)
    root.add(cap)

    // Brushed titanium structural corner ribs.
    for (const rx of [-0.46, 0.46]) {
      for (const rz of [-1.18, 1.18]) {
        const rib = new THREE.Mesh(cornerRibGeo, trimLightMat)
        rib.position.set(cx + rx, 1.06, rz)
        root.add(rib)
      }
    }

    // Recessed dark ventilation louvers along the server bays.
    for (const ly of [0.56, 0.9, 1.24, 1.58]) {
      const louver = new THREE.Mesh(louverGeo, darkBayMat)
      louver.position.set(cx, ly, 0)
      root.add(louver)
    }

    // Three modular server rack slices per column with vertical cyan LED strips & blue core blades.
    for (const rz of [-0.74, 0, 0.74]) {
      const outerStrip = new THREE.Mesh(vertStripGeo, rackCyanGlowMat)
      outerStrip.position.set(cx + side * 0.485, 1.04, rz)
      outerStrip.userData.computeNightGlow = 'rack'
      root.add(outerStrip)

      const innerStrip = new THREE.Mesh(vertStripGeo, rackBlueGlowMat)
      innerStrip.position.set(cx - side * 0.485, 1.04, rz)
      innerStrip.userData.computeNightGlow = 'rack'
      root.add(innerStrip)

      for (const by of [0.72, 1.08, 1.42]) {
        const blade = new THREE.Mesh(bladeBandGeo, rackCyanGlowMat)
        blade.position.set(cx, by, rz)
        blade.userData.computeNightGlow = 'rack'
        root.add(blade)
      }
    }

    // Front & rear recessed dark-glass compute core windows with blue optical strips.
    for (const zDir of [-1, 1]) {
      const corePanel = new THREE.Mesh(endCoreGeo, darkBayMat)
      corePanel.position.set(cx, 1.04, zDir * 1.215)
      root.add(corePanel)

      const coreGlow = new THREE.Mesh(new THREE.BoxGeometry(0.14, 1.12, 0.055), rackBlueGlowMat)
      coreGlow.position.set(cx, 1.04, zDir * 1.225)
      coreGlow.userData.computeNightGlow = 'rack'
      root.add(coreGlow)
    }
  }

  // Twin upper fiber-optic bridge decks linking the two server array towers.
  for (const bz of [-0.56, 0.56]) {
    const bridge = new THREE.Mesh(new THREE.BoxGeometry(0.84, 0.16, 0.34), baseSilverMat)
    bridge.position.set(0, 1.56, bz)
    root.add(bridge)

    const optic = new THREE.Mesh(new THREE.BoxGeometry(0.88, 0.05, 0.08), rackCyanGlowMat)
    optic.position.set(0, 1.56, bz)
    optic.userData.computeNightGlow = 'rack'
    root.add(optic)
  }

  // 3. Top circular liquid-cooling shroud & thermal manifold.
  const crownPlatform = new THREE.Mesh(new THREE.BoxGeometry(2.54, 0.1, 2.26), baseDarkMat)
  crownPlatform.position.set(0, 1.92, 0)
  root.add(crownPlatform)

  const shroudOuter = new THREE.Mesh(new THREE.CylinderGeometry(0.98, 1.06, 0.32, 24), shroudMat)
  shroudOuter.position.set(0, 2.13, 0.06)
  root.add(shroudOuter)

  const shroudCore = new THREE.Mesh(new THREE.CylinderGeometry(0.72, 0.72, 0.34, 20), darkBayMat)
  shroudCore.position.set(0, 2.135, 0.06)
  root.add(shroudCore)

  // Glowing circular liquid-cooling halo rings (upper lip + recessed inner ring).
  const outerCoolRing = new THREE.Mesh(new THREE.TorusGeometry(0.84, 0.048, 10, 32), coolingGlowMat)
  outerCoolRing.rotation.x = Math.PI / 2
  outerCoolRing.position.set(0, 2.305, 0.06)
  outerCoolRing.userData.computeNightGlow = 'cooling'
  root.add(outerCoolRing)

  const innerCoolRing = new THREE.Mesh(new THREE.TorusGeometry(0.46, 0.032, 8, 24), coolingGlowMat)
  innerCoolRing.rotation.x = Math.PI / 2
  innerCoolRing.position.set(0, 2.31, 0.06)
  innerCoolRing.userData.computeNightGlow = 'cooling'
  root.add(innerCoolRing)

  // Central rotor hub & 4 radial heat-exchanger struts across the circular cooler.
  const coolerHub = new THREE.Mesh(new THREE.CylinderGeometry(0.18, 0.22, 0.12, 12), trimLightMat)
  coolerHub.position.set(0, 2.28, 0.06)
  root.add(coolerHub)

  const spokeGeo = new THREE.BoxGeometry(1.44, 0.04, 0.07)
  for (let i = 0; i < 4; i++) {
    const spoke = new THREE.Mesh(spokeGeo, trimLightMat)
    spoke.position.set(0, 2.26, 0.06)
    spoke.rotation.y = (i * Math.PI) / 4
    root.add(spoke)
  }

  // Twin side coolant manifold pipes feeding the circular shroud from the server towers.
  const pipeGeo = new THREE.CylinderGeometry(0.065, 0.065, 0.44, 10)
  for (const side of [-1, 1]) {
    const pipe = new THREE.Mesh(pipeGeo, trimLightMat)
    pipe.position.set(side * 1.06, 2.08, 0.06)
    pipe.rotation.z = side * 0.42
    root.add(pipe)
  }

  // 4. Micro-comms antenna array on the rear upper crown.
  const mastBase = new THREE.Mesh(new THREE.BoxGeometry(0.86, 0.12, 0.34), baseSilverMat)
  mastBase.position.set(0, 2.03, -0.96)
  root.add(mastBase)

  const mainMast = new THREE.Mesh(new THREE.CylinderGeometry(0.032, 0.055, 0.84, 8), trimLightMat)
  mainMast.position.set(0, 2.49, -0.96)
  root.add(mainMast)

  const commsRing = new THREE.Mesh(new THREE.TorusGeometry(0.15, 0.022, 8, 18), antennaGlowMat)
  commsRing.rotation.x = Math.PI / 2
  commsRing.position.set(0, 2.62, -0.96)
  commsRing.userData.computeNightGlow = 'antenna'
  root.add(commsRing)

  const mainTip = new THREE.Mesh(new THREE.SphereGeometry(0.055, 10, 8), antennaGlowMat)
  mainTip.position.set(0, 2.93, -0.96)
  mainTip.userData.computeNightGlow = 'antenna'
  root.add(mainTip)

  const sideSpireGeo = new THREE.CylinderGeometry(0.02, 0.034, 0.54, 8)
  const sideTipGeo = new THREE.SphereGeometry(0.036, 8, 6)
  for (const side of [-1, 1]) {
    const spire = new THREE.Mesh(sideSpireGeo, trimLightMat)
    spire.position.set(side * 0.32, 2.34, -0.96)
    root.add(spire)

    const tip = new THREE.Mesh(sideTipGeo, antennaGlowMat)
    tip.position.set(side * 0.32, 2.63, -0.96)
    tip.userData.computeNightGlow = 'antenna'
    root.add(tip)
  }

  // Disable castShadow across all meshes for low CPU/GPU shadow cost.
  root.traverse((obj) => {
    const mesh = obj as THREE.Mesh
    if (mesh.isMesh) {
      mesh.castShadow = false
      mesh.receiveShadow = true
      mesh.userData.disableCastShadow = true
    }
  })

  return root
}
