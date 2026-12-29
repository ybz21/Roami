import * as THREE from 'three'
import { tileToWorldCenterGlobal } from './chunk-streamer'
import { CHUNK_SIZE, TILE_UNIT, type TerrainCell, type TerrainChunk } from './types'

export interface SculptedTerrainRefs {
  forestCrowns: THREE.InstancedMesh[]
  shoreFoam: THREE.InstancedMesh | null
}

function hash2D(x: number, z: number): number {
  let h = (Math.imul(x, 374761393) ^ Math.imul(z, 668265263)) >>> 0
  h = Math.imul(h ^ (h >>> 13), 1274126177) >>> 0
  return (h ^ (h >>> 16)) >>> 0
}

function cellTargetHeight(cell: TerrainCell | undefined, gx: number, gz: number): number {
  if (!cell) return -1.35
  const h = hash2D(gx, gz)
  const micro = ((h % 100) / 100 - 0.5) * 0.06
  switch (cell.terrain) {
    case 'water':
      return -1.15 - ((h >> 8) % 45) / 100
    case 'sand':
      return -0.05 + micro * 0.4
    case 'hill': {
      // Multi-tiered sculpted alpine ridges with organic peak variation.
      const ridgeBoost = 1.35 + Math.max(0, cell.elevation - 0.6) * 1.65
      const peakNoise = ((h >> 4) % 100) / 100 * 1.35
      return ridgeBoost + peakNoise
    }
    case 'ramp':
      return 0.42 + micro
    case 'forest':
      return 0.04 + micro * 0.6
    case 'grass':
    default:
      return 0.0 + micro * 0.25
  }
}

function chooseFacetColor(avgY: number, slopeY: number, hasSand: boolean, hasWater: boolean, hasForest: boolean, seed: number): THREE.Color {
  const c = new THREE.Color()
  const jitter = ((seed % 20) - 10) / 1000

  // Underwater sculpted sandy seabed (shines turquoise through translucent ocean shader).
  if (avgY < -0.35 || (hasWater && avgY < -0.18)) {
    c.setHex(avgY < -0.95 ? 0x3b8ca8 : 0x76ced6)
    c.offsetHSL(0, 0, jitter)
    return c
  }

  // Steep rocky cliff faces on hills/mountains (classic Dorfromantik/Islanders stratified stone).
  if (avgY > 0.45 && slopeY < 0.78) {
    c.setHex(avgY > 2.2 ? 0x8d9aa3 : 0x9e9585)
    c.offsetHSL(0, 0, jitter * 1.4)
    return c
  }

  // Sunlit alpine peaks & upper mountain meadows.
  if (avgY > 2.95) {
    c.setHex(0xd8e2e8)
    c.offsetHSL(0, 0, jitter)
    return c
  }
  if (avgY > 1.1) {
    c.setHex(seed % 2 === 0 ? 0x6cb064 : 0x78ba6b)
    c.offsetHSL(0, 0, jitter * 1.3)
    return c
  }

  // Warm golden coastal beaches.
  if (hasSand || avgY < -0.015) {
    c.setHex(seed % 2 === 0 ? 0xf2e1b6 : 0xe9d5a3)
    c.offsetHSL(0, 0, jitter)
    return c
  }

  // Sunlit spring meadow & rich woodland floor.
  if (hasForest) {
    c.setHex(seed % 2 === 0 ? 0x7dc26e : 0x71b865)
  } else {
    c.setHex(seed % 3 === 0 ? 0x96d682 : seed % 3 === 1 ? 0x8dce7a : 0x9edc88)
  }
  c.offsetHSL(0, 0, jitter * 1.2)
  return c
}

/**
 * Builds a continuous, flat-shaded low-poly heightfield mesh across the active 3x3 chunk window
 * with sculpted cliffs, sandy beaches, underwater lagoon seabed, animated shoreline foam,
 * multi-tier stylized pine woodlands, and coastal boulders.
 */
export function buildSculptedTerrainGroup(
  chunks: TerrainChunk[],
  terrainMap: Map<string, TerrainCell>,
  targetGroup: THREE.Group,
): SculptedTerrainRefs {
  const refs: SculptedTerrainRefs = { forestCrowns: [], shoreFoam: null }
  if (!chunks.length) return refs

  let minX = Infinity
  let maxX = -Infinity
  let minZ = Infinity
  let maxZ = -Infinity
  for (const ch of chunks) {
    const x0 = ch.cx * CHUNK_SIZE
    const z0 = ch.cz * CHUNK_SIZE
    if (x0 < minX) minX = x0
    if (x0 + CHUNK_SIZE > maxX) maxX = x0 + CHUNK_SIZE
    if (z0 < minZ) minZ = z0
    if (z0 + CHUNK_SIZE > maxZ) maxZ = z0 + CHUNK_SIZE
  }

  const cols = maxX - minX
  const rows = maxZ - minZ
  if (cols <= 0 || rows <= 0 || cols > 96 || rows > 96) return refs

  // Compute smooth corner heights by averaging the 4 adjacent tile target heights.
  const vxCount = cols + 1
  const vzCount = rows + 1
  const heights = new Float32Array(vxCount * vzCount)

  for (let iz = 0; iz < vzCount; iz++) {
    for (let ix = 0; ix < vxCount; ix++) {
      const gx = minX + ix
      const gz = minZ + iz
      let sum = 0
      let count = 0
      let anyFlatLand = false
      let anyHill = false
      for (const [dx, dz] of [[-1, -1], [0, -1], [-1, 0], [0, 0]] as const) {
        const cell = terrainMap.get(`${gx + dx},${gz + dz}`)
        if (cell) {
          sum += cellTargetHeight(cell, gx + dx, gz + dz)
          count++
          if (cell.terrain === 'grass' || cell.terrain === 'forest') anyFlatLand = true
          if (cell.terrain === 'hill') anyHill = true
        }
      }
      let h = count > 0 ? sum / count : -1.25
      // Keep flat buildable grass interiors level at 0.0 so buildings and roads sit flush without gaps.
      if (anyFlatLand && !anyHill && h > -0.18 && h < 0.14) {
        h = Math.max(-0.02, Math.min(0.02, h * 0.25))
      }
      heights[iz * vxCount + ix] = h
    }
  }

  // Emit non-indexed triangles for crisp, faceted low-poly lighting & per-triangle vertex colors.
  const triCount = cols * rows * 2
  const positions = new Float32Array(triCount * 9)
  const colors = new Float32Array(triCount * 9)
  let ptr = 0

  const pA = new THREE.Vector3()
  const pB = new THREE.Vector3()
  const pC = new THREE.Vector3()
  const e1 = new THREE.Vector3()
  const e2 = new THREE.Vector3()
  const norm = new THREE.Vector3()

  const worldCorner = (gx: number, gz: number, y: number, out: THREE.Vector3) => {
    const c = tileToWorldCenterGlobal(gx, gz)
    out.set(c.x - TILE_UNIT / 2, y, c.z - TILE_UNIT / 2)
  }

  const pushTri = (
    a: THREE.Vector3,
    b: THREE.Vector3,
    c: THREE.Vector3,
    hasSand: boolean,
    hasWater: boolean,
    hasForest: boolean,
    seed: number,
  ) => {
    e1.subVectors(b, a)
    e2.subVectors(c, a)
    norm.crossVectors(e1, e2).normalize()
    const avgY = (a.y + b.y + c.y) / 3
    const col = chooseFacetColor(avgY, Math.abs(norm.y), hasSand, hasWater, hasForest, seed)

    positions[ptr] = a.x
    positions[ptr + 1] = a.y
    positions[ptr + 2] = a.z
    positions[ptr + 3] = b.x
    positions[ptr + 4] = b.y
    positions[ptr + 5] = b.z
    positions[ptr + 6] = c.x
    positions[ptr + 7] = c.y
    positions[ptr + 8] = c.z

    for (let k = 0; k < 3; k++) {
      colors[ptr + k * 3] = col.r
      colors[ptr + k * 3 + 1] = col.g
      colors[ptr + k * 3 + 2] = col.b
    }
    ptr += 9
  }

  const forestCells: TerrainCell[] = []
  const shoreFoamTiles: Array<{ x: number; z: number; rot: number }> = []
  const boulderSpots: Array<{ x: number; z: number; elev: number; seed: number }> = []

  for (let iz = 0; iz < rows; iz++) {
    for (let ix = 0; ix < cols; ix++) {
      const gx = minX + ix
      const gz = minZ + iz
      const cell = terrainMap.get(`${gx},${gz}`)
      const h00 = heights[iz * vxCount + ix]
      const h10 = heights[iz * vxCount + ix + 1]
      const h01 = heights[(iz + 1) * vxCount + ix]
      const h11 = heights[(iz + 1) * vxCount + ix + 1]

      const hasSand = cell?.terrain === 'sand'
      const hasWater = !cell || cell.terrain === 'water'
      const hasForest = cell?.terrain === 'forest'
      const seed = hash2D(gx, gz)

      // Alternate quad diagonal by parity for organic low-poly facet rhythm.
      const v00 = new THREE.Vector3()
      const v10 = new THREE.Vector3()
      const v01 = new THREE.Vector3()
      const v11 = new THREE.Vector3()
      worldCorner(gx, gz, h00, v00)
      worldCorner(gx + 1, gz, h10, v10)
      worldCorner(gx, gz + 1, h01, v01)
      worldCorner(gx + 1, gz + 1, h11, v11)

      if ((gx + gz) % 2 === 0) {
        pA.copy(v00); pB.copy(v01); pC.copy(v10)
        pushTri(pA, pB, pC, hasSand, hasWater, hasForest, seed)
        pA.copy(v10); pB.copy(v01); pC.copy(v11)
        pushTri(pA, pB, pC, hasSand, hasWater, hasForest, seed ^ 0x55)
      } else {
        pA.copy(v00); pB.copy(v01); pC.copy(v11)
        pushTri(pA, pB, pC, hasSand, hasWater, hasForest, seed)
        pA.copy(v00); pB.copy(v11); pC.copy(v10)
        pushTri(pA, pB, pC, hasSand, hasWater, hasForest, seed ^ 0x55)
      }

      if (cell) {
        if (cell.terrain === 'forest') forestCells.push(cell)
        // Collect coastal shoreline edges for animated white surf foam & decorative stones.
        if (cell.terrain === 'water') {
          const dirs = [
            { dx: 0, dz: -1, rot: 0 },
            { dx: 1, dz: 0, rot: Math.PI / 2 },
            { dx: 0, dz: 1, rot: Math.PI },
            { dx: -1, dz: 0, rot: -Math.PI / 2 },
          ]
          for (const d of dirs) {
            const nb = terrainMap.get(`${gx + d.dx},${gz + d.dz}`)
            if (nb && nb.terrain !== 'water') {
              shoreFoamTiles.push({ x: gx, z: gz, rot: d.rot })
              break
            }
          }
        } else if ((cell.terrain === 'sand' || cell.terrain === 'hill') && seed % 7 === 0) {
          boulderSpots.push({ x: gx, z: gz, elev: Math.max(0, (h00 + h10 + h01 + h11) * 0.25), seed })
        }
      }
    }
  }

  const terrainGeo = new THREE.BufferGeometry()
  terrainGeo.setAttribute('position', new THREE.BufferAttribute(positions, 3))
  terrainGeo.setAttribute('color', new THREE.BufferAttribute(colors, 3))
  terrainGeo.computeVertexNormals()

  const terrainMat = new THREE.MeshStandardMaterial({
    vertexColors: true,
    roughness: 0.86,
    metalness: 0.02,
    flatShading: true,
  })
  const terrainMesh = new THREE.Mesh(terrainGeo, terrainMat)
  terrainMesh.receiveShadow = true
  terrainMesh.castShadow = true
  terrainMesh.name = 'sculpted-lowpoly-terrain'
  targetGroup.add(terrainMesh)

  const dummy = new THREE.Object3D()

  // Stylized animated white shoreline surf foam hugging land-meets-water edges (1 draw call).
  if (shoreFoamTiles.length > 0) {
    const foamGeo = new THREE.PlaneGeometry(TILE_UNIT * 0.92, 0.34)
    foamGeo.rotateX(-Math.PI / 2)
    const foamMat = new THREE.MeshBasicMaterial({
      color: 0xf4fcff,
      transparent: true,
      opacity: 0.56,
      depthWrite: false,
    })
    const foamInst = new THREE.InstancedMesh(foamGeo, foamMat, shoreFoamTiles.length)
    foamInst.renderOrder = 3
    foamInst.name = 'shoreline-surf-foam'
    shoreFoamTiles.forEach((f, idx) => {
      const pos = tileToWorldCenterGlobal(f.x, f.z)
      dummy.position.set(pos.x, -0.17, pos.z)
      dummy.rotation.set(0, f.rot, 0)
      dummy.scale.set(1, 1, 1)
      dummy.updateMatrix()
      foamInst.setMatrixAt(idx, dummy.matrix)
    })
    foamInst.instanceMatrix.needsUpdate = true
    refs.shoreFoam = foamInst
    targetGroup.add(foamInst)
  }

  // Stylized 3-tiered low-poly pine clusters on forest tiles (trunks + 2 layered crowns = 3 draw calls total).
  if (forestCells.length > 0) {
    const trunkGeo = new THREE.CylinderGeometry(0.09, 0.14, 0.55, 5)
    const trunkMat = new THREE.MeshStandardMaterial({ color: 0x7a573d, roughness: 0.94, flatShading: true })
    const lowerCrownGeo = new THREE.ConeGeometry(0.58, 1.05, 6)
    const upperCrownGeo = new THREE.ConeGeometry(0.42, 0.95, 6)
    const crownMat = new THREE.MeshStandardMaterial({ color: 0xffffff, roughness: 0.82, flatShading: true })

    const trunkInst = new THREE.InstancedMesh(trunkGeo, trunkMat, forestCells.length)
    const lowerInst = new THREE.InstancedMesh(lowerCrownGeo, crownMat, forestCells.length)
    const upperInst = new THREE.InstancedMesh(upperCrownGeo, crownMat.clone(), forestCells.length)
    lowerInst.castShadow = true
    lowerInst.receiveShadow = true
    upperInst.castShadow = true
    trunkInst.name = 'forest-trunks'
    lowerInst.name = 'forest-crowns-lower'
    upperInst.name = 'forest-crowns-upper'

    const treeCol = new THREE.Color()
    const palette = [0x469e58, 0x56b364, 0x3c8f52, 0x67bd69]
    forestCells.forEach((cell, idx) => {
      const pos = tileToWorldCenterGlobal(cell.x, cell.z)
      const h = hash2D(cell.x, cell.z)
      const ox = ((h % 46) - 23) / 100
      const oz = (((h >> 6) % 46) - 23) / 100
      const s = 0.78 + ((h >> 12) % 48) / 100
      const yaw = ((h % 6) * Math.PI) / 3

      dummy.position.set(pos.x + ox, 0.25 * s, pos.z + oz)
      dummy.rotation.set(0, yaw, 0)
      dummy.scale.set(s, s, s)
      dummy.updateMatrix()
      trunkInst.setMatrixAt(idx, dummy.matrix)

      dummy.position.set(pos.x + ox, 0.88 * s, pos.z + oz)
      dummy.updateMatrix()
      lowerInst.setMatrixAt(idx, dummy.matrix)

      dummy.position.set(pos.x + ox, 1.48 * s, pos.z + oz)
      dummy.rotation.set(0, yaw + 0.5, 0)
      dummy.updateMatrix()
      upperInst.setMatrixAt(idx, dummy.matrix)

      treeCol.setHex(palette[h % palette.length])
      lowerInst.setColorAt(idx, treeCol)
      treeCol.offsetHSL(0.01, 0.03, 0.05)
      upperInst.setColorAt(idx, treeCol)
    })
    trunkInst.instanceMatrix.needsUpdate = true
    lowerInst.instanceMatrix.needsUpdate = true
    upperInst.instanceMatrix.needsUpdate = true
    if (lowerInst.instanceColor) lowerInst.instanceColor.needsUpdate = true
    if (upperInst.instanceColor) upperInst.instanceColor.needsUpdate = true

    refs.forestCrowns.push(lowerInst, upperInst)
    targetGroup.add(trunkInst, lowerInst, upperInst)
  }

  // Stylized coastal rocks & mountain boulders (1 draw call).
  if (boulderSpots.length > 0) {
    const rockGeo = new THREE.DodecahedronGeometry(0.38, 0)
    const rockMat = new THREE.MeshStandardMaterial({ color: 0x9fa6ab, roughness: 0.9, flatShading: true })
    const rockInst = new THREE.InstancedMesh(rockGeo, rockMat, boulderSpots.length)
    rockInst.castShadow = true
    rockInst.receiveShadow = true
    rockInst.name = 'coastal-boulders'

    boulderSpots.forEach((b, idx) => {
      const pos = tileToWorldCenterGlobal(b.x, b.z)
      const ox = ((b.seed % 60) - 30) / 100
      const oz = (((b.seed >> 5) % 60) - 30) / 100
      const sx = 0.7 + ((b.seed >> 10) % 60) / 100
      const sy = 0.45 + ((b.seed >> 14) % 45) / 100
      const sz = 0.7 + ((b.seed >> 18) % 60) / 100
      dummy.position.set(pos.x + ox, b.elev + sy * 0.14, pos.z + oz)
      dummy.rotation.set((b.seed % 5) * 0.2, (b.seed % 7) * 0.8, 0)
      dummy.scale.set(sx, sy, sz)
      dummy.updateMatrix()
      rockInst.setMatrixAt(idx, dummy.matrix)
    })
    rockInst.instanceMatrix.needsUpdate = true
    targetGroup.add(rockInst)
  }

  return refs
}
