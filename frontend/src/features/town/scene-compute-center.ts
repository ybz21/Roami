import * as THREE from 'three'

/** Dedicated procedural futuristic AI Compute Center (energia/compute_center). */
export const COMPUTE_CENTER_MODEL_ID = 'energia/compute_center'

/**
 * Procedural futuristic AI Compute Center (2×2 tiles ≈ 3.48×3.48 world units).
 * Evolves visually across Tier 1..3:
 * - Tier 1: compact single-deck AI compute node
 * - Tier 2: double-deck server core + brighter cyan matrix glow
 * - Tier 3: towering quantum compute dome with golden-cyan halo ring
 * Night LED bands brighten dynamically via `userData.computeNightGlow`;
 * `castShadow` is disabled across all meshes to keep CPU/GPU shadow cost low.
 */
export function buildComputeCenterModel(tier = 1): THREE.Group {
  const clampedTier: 1 | 2 | 3 = !Number.isFinite(tier) || tier <= 1 ? 1 : tier === 2 ? 2 : 3
  const root = new THREE.Group()
  root.name = `procedural-compute-center-t${clampedTier}`
  root.userData.disableCastShadow = true
  root.userData.tier = clampedTier

  const baseDarkMat = new THREE.MeshStandardMaterial({ color: 0x263140, roughness: 0.62, metalness: 0.42 })
  const baseSilverMat = new THREE.MeshStandardMaterial({ color: 0x4b5b6e, roughness: 0.46, metalness: 0.5 })
  const trimLightMat = new THREE.MeshStandardMaterial({ color: 0xb6c6d8, roughness: 0.34, metalness: 0.58 })
  const chassisMat = new THREE.MeshStandardMaterial({ color: 0x334154, roughness: 0.42, metalness: 0.54 })
  const darkBayMat = new THREE.MeshStandardMaterial({ color: 0x16202c, roughness: 0.32, metalness: 0.48 })
  const shroudMat = new THREE.MeshStandardMaterial({ color: 0xd2dfec, roughness: 0.3, metalness: 0.52 })

  const glowBoost = clampedTier === 1 ? 0 : clampedTier === 2 ? 0.22 : 0.35

  const rackCyanGlowMat = new THREE.MeshStandardMaterial({
    color: clampedTier >= 2 ? 0x7ef8ff : 0x62f4ff,
    emissive: 0x14d4ff,
    emissiveIntensity: 0.85 + glowBoost,
    roughness: 0.2,
    metalness: 0.12,
  })
  const rackBlueGlowMat = new THREE.MeshStandardMaterial({
    color: clampedTier >= 2 ? 0x78c4ff : 0x5caeff,
    emissive: 0x2278ff,
    emissiveIntensity: 0.8 + glowBoost,
    roughness: 0.22,
    metalness: 0.14,
  })
  const coolingGlowMat = new THREE.MeshStandardMaterial({
    color: clampedTier >= 2 ? 0x74fbff : 0x4ef6ff,
    emissive: 0x0bc6f4,
    emissiveIntensity: 0.78 + glowBoost,
    roughness: 0.18,
    metalness: 0.1,
  })
  const antennaGlowMat = new THREE.MeshStandardMaterial({
    color: 0x8ef9ff,
    emissive: 0x1ee2ff,
    emissiveIntensity: 0.82 + glowBoost,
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

  // 3. Tier 2+ double-deck server core extension with brighter cyan matrix arrays.
  const deckOffsetY = clampedTier >= 2 ? 1.02 : 0
  if (clampedTier >= 2) {
    const midDeckPlate = new THREE.Mesh(new THREE.BoxGeometry(2.74, 0.1, 2.48), baseDarkMat)
    midDeckPlate.position.set(0, 1.92, 0)
    root.add(midDeckPlate)

    const midAccentTrim = new THREE.Mesh(new THREE.BoxGeometry(2.8, 0.03, 2.54), rackCyanGlowMat)
    midAccentTrim.position.set(0, 1.975, 0)
    midAccentTrim.userData.computeNightGlow = 'rack'
    root.add(midAccentTrim)

    const upperTowerGeo = new THREE.BoxGeometry(0.86, 0.92, 2.18)
    const upperMatrixGeo = new THREE.BoxGeometry(0.9, 0.16, 1.92)
    const upperSpineGeo = new THREE.BoxGeometry(0.06, 0.84, 0.18)

    for (const side of [-1, 1]) {
      const cx = side * 0.76
      const upperBody = new THREE.Mesh(upperTowerGeo, chassisMat)
      upperBody.position.set(cx, 2.44, 0)
      root.add(upperBody)

      // Dual bright cyan matrix bands wrapping each upper server tower.
      for (const my of [2.24, 2.62]) {
        const matrixBand = new THREE.Mesh(upperMatrixGeo, rackCyanGlowMat)
        matrixBand.position.set(cx, my, 0)
        matrixBand.userData.computeNightGlow = 'rack'
        root.add(matrixBand)
      }

      // Vertical optical matrix fins along the outer edges.
      for (const rz of [-0.66, 0, 0.66]) {
        const spine = new THREE.Mesh(upperSpineGeo, rackBlueGlowMat)
        spine.position.set(cx + side * 0.44, 2.44, rz)
        spine.userData.computeNightGlow = 'rack'
        root.add(spine)
      }
    }

    // Central luminous optical data core bridging the upper server deck.
    const corePillar = new THREE.Mesh(new THREE.CylinderGeometry(0.24, 0.28, 0.92, 16), darkBayMat)
    corePillar.position.set(0, 2.44, 0)
    root.add(corePillar)

    const coreRing = new THREE.Mesh(new THREE.TorusGeometry(0.32, 0.036, 8, 24), rackCyanGlowMat)
    coreRing.rotation.x = Math.PI / 2
    coreRing.position.set(0, 2.44, 0)
    coreRing.userData.computeNightGlow = 'rack'
    root.add(coreRing)
  }

  // 4. Top circular liquid-cooling shroud & thermal manifold.
  const crownPlatform = new THREE.Mesh(new THREE.BoxGeometry(2.54, 0.1, 2.26), baseDarkMat)
  crownPlatform.position.set(0, 1.92 + deckOffsetY, 0)
  root.add(crownPlatform)

  const shroudOuter = new THREE.Mesh(new THREE.CylinderGeometry(0.98, 1.06, 0.32, 24), shroudMat)
  shroudOuter.position.set(0, 2.13 + deckOffsetY, 0.06)
  root.add(shroudOuter)

  const shroudCore = new THREE.Mesh(new THREE.CylinderGeometry(0.72, 0.72, 0.34, 20), darkBayMat)
  shroudCore.position.set(0, 2.135 + deckOffsetY, 0.06)
  root.add(shroudCore)

  // Glowing circular liquid-cooling halo rings (upper lip + recessed inner ring).
  const outerCoolRing = new THREE.Mesh(new THREE.TorusGeometry(0.84, 0.048, 10, 32), coolingGlowMat)
  outerCoolRing.rotation.x = Math.PI / 2
  outerCoolRing.position.set(0, 2.305 + deckOffsetY, 0.06)
  outerCoolRing.userData.computeNightGlow = 'cooling'
  root.add(outerCoolRing)

  const innerCoolRing = new THREE.Mesh(new THREE.TorusGeometry(0.46, 0.032, 8, 24), coolingGlowMat)
  innerCoolRing.rotation.x = Math.PI / 2
  innerCoolRing.position.set(0, 2.31 + deckOffsetY, 0.06)
  innerCoolRing.userData.computeNightGlow = 'cooling'
  root.add(innerCoolRing)

  // Central rotor hub & 4 radial heat-exchanger struts across the circular cooler.
  const coolerHub = new THREE.Mesh(new THREE.CylinderGeometry(0.18, 0.22, 0.12, 12), trimLightMat)
  coolerHub.position.set(0, 2.28 + deckOffsetY, 0.06)
  root.add(coolerHub)

  const spokeGeo = new THREE.BoxGeometry(1.44, 0.04, 0.07)
  for (let i = 0; i < 4; i++) {
    const spoke = new THREE.Mesh(spokeGeo, trimLightMat)
    spoke.position.set(0, 2.26 + deckOffsetY, 0.06)
    spoke.rotation.y = (i * Math.PI) / 4
    root.add(spoke)
  }

  // Twin side coolant manifold pipes feeding the circular shroud from the server towers.
  const pipeGeo = new THREE.CylinderGeometry(0.065, 0.065, 0.44, 10)
  for (const side of [-1, 1]) {
    const pipe = new THREE.Mesh(pipeGeo, trimLightMat)
    pipe.position.set(side * 1.06, 2.08 + deckOffsetY, 0.06)
    pipe.rotation.z = side * 0.42
    root.add(pipe)
  }

  // 5. Tier 3 towering quantum compute dome with golden-cyan halo rings.
  if (clampedTier >= 3) {
    const goldFrameMat = new THREE.MeshStandardMaterial({
      color: 0xf4c762,
      emissive: 0xd9921e,
      emissiveIntensity: 0.48,
      roughness: 0.26,
      metalness: 0.72,
    })
    const goldHaloMat = new THREE.MeshStandardMaterial({
      color: 0xffe08a,
      emissive: 0xffb838,
      emissiveIntensity: 1.15,
      roughness: 0.18,
      metalness: 0.3,
    })
    const quantumDomeMat = new THREE.MeshStandardMaterial({
      color: 0x7ff6ff,
      emissive: 0x16c8f5,
      emissiveIntensity: 0.72,
      roughness: 0.12,
      metalness: 0.18,
      transparent: true,
      opacity: 0.76,
    })

    const domeCenterY = 3.84
    const domeBase = new THREE.Mesh(new THREE.CylinderGeometry(0.76, 0.88, 0.18, 24), goldFrameMat)
    domeBase.position.set(0, 3.36, 0.06)
    root.add(domeBase)

    const quantumDome = new THREE.Mesh(new THREE.SphereGeometry(0.74, 20, 14), quantumDomeMat)
    quantumDome.position.set(0, domeCenterY, 0.06)
    quantumDome.userData.computeNightGlow = 'cooling'
    root.add(quantumDome)

    const quantumCore = new THREE.Mesh(new THREE.OctahedronGeometry(0.34, 0), goldHaloMat)
    quantumCore.position.set(0, domeCenterY, 0.06)
    quantumCore.userData.computeNightGlow = 'antenna'
    root.add(quantumCore)

    // Counter-tilted golden & cyan orbital halo rings encircling the quantum dome.
    const goldHalo = new THREE.Mesh(new THREE.TorusGeometry(1.16, 0.052, 10, 36), goldHaloMat)
    goldHalo.position.set(0, domeCenterY + 0.06, 0.06)
    goldHalo.rotation.set(Math.PI / 2 - 0.28, 0, 0.22)
    goldHalo.userData.computeNightGlow = 'cooling'
    root.add(goldHalo)

    const cyanHalo = new THREE.Mesh(new THREE.TorusGeometry(1.02, 0.036, 8, 32), coolingGlowMat)
    cyanHalo.position.set(0, domeCenterY + 0.06, 0.06)
    cyanHalo.rotation.set(Math.PI / 2 + 0.26, 0, -0.24)
    cyanHalo.userData.computeNightGlow = 'cooling'
    root.add(cyanHalo)

    const crownFinial = new THREE.Mesh(new THREE.ConeGeometry(0.14, 0.44, 8), goldFrameMat)
    crownFinial.position.set(0, domeCenterY + 0.9, 0.06)
    root.add(crownFinial)

    // Quad corner quantum relay pylons flanking the dome.
    const pylonGeo = new THREE.CylinderGeometry(0.034, 0.056, 1.06, 8)
    const pylonTipGeo = new THREE.SphereGeometry(0.058, 10, 8)
    for (const sx of [-1.06, 1.06]) {
      for (const sz of [-0.94, 0.94]) {
        const pylon = new THREE.Mesh(pylonGeo, goldFrameMat)
        pylon.position.set(sx, 3.52, sz)
        root.add(pylon)

        const tip = new THREE.Mesh(pylonTipGeo, goldHaloMat)
        tip.position.set(sx, 4.08, sz)
        tip.userData.computeNightGlow = 'antenna'
        root.add(tip)
      }
    }
  }

  // 6. Micro-comms antenna array on the rear upper crown.
  const mastBase = new THREE.Mesh(new THREE.BoxGeometry(0.86, 0.12, 0.34), baseSilverMat)
  mastBase.position.set(0, 2.03 + deckOffsetY, -0.96)
  root.add(mastBase)

  const mastHeight = clampedTier === 1 ? 0.84 : clampedTier === 2 ? 1.02 : 1.18
  const mainMast = new THREE.Mesh(new THREE.CylinderGeometry(0.032, 0.055, mastHeight, 8), trimLightMat)
  mainMast.position.set(0, 2.07 + deckOffsetY + mastHeight * 0.5, -0.96)
  root.add(mainMast)

  const commsRing = new THREE.Mesh(new THREE.TorusGeometry(0.15, 0.022, 8, 18), antennaGlowMat)
  commsRing.rotation.x = Math.PI / 2
  commsRing.position.set(0, 2.07 + deckOffsetY + mastHeight * 0.65, -0.96)
  commsRing.userData.computeNightGlow = 'antenna'
  root.add(commsRing)

  const mainTip = new THREE.Mesh(new THREE.SphereGeometry(0.055, 10, 8), antennaGlowMat)
  mainTip.position.set(0, 2.09 + deckOffsetY + mastHeight, -0.96)
  mainTip.userData.computeNightGlow = 'antenna'
  root.add(mainTip)

  const sideSpireGeo = new THREE.CylinderGeometry(0.02, 0.034, 0.54, 8)
  const sideTipGeo = new THREE.SphereGeometry(0.036, 8, 6)
  for (const side of [-1, 1]) {
    const spire = new THREE.Mesh(sideSpireGeo, trimLightMat)
    spire.position.set(side * 0.32, 2.34 + deckOffsetY, -0.96)
    root.add(spire)

    const tip = new THREE.Mesh(sideTipGeo, antennaGlowMat)
    tip.position.set(side * 0.32, 2.63 + deckOffsetY, -0.96)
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

/** Alias kept for clarity when instantiating tier-evolved compute center groups. */
export const createComputeCenterGroup = buildComputeCenterModel
