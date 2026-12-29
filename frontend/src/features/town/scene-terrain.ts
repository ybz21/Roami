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
  switch (cell.terrain) {
    case 'water':
      return -1.25
    case 'sand':
      // Gentle beach bank well above sea level (-0.46) so waves NEVER flood over sand.
      return -0.08
    case 'hill': {
      const ridgeBoost = 1.45 + Math.max(0, cell.elevation - 0.6) * 1.55
      const peakNoise = (((h >> 4) % 100) / 100) * 1.1
      return ridgeBoost + peakNoise
    }
    case 'ramp':
      return 0.42
    case 'forest':
      return 0.02
    case 'grass':
    default:
      return 0.0
  }
}

function smoothVertexColor(y: number, gx: number, gz: number, isSand: boolean, isForest: boolean): THREE.Color {
  const c = new THREE.Color()
  // Low-frequency organic meadow variation (smooth across many tiles — ZERO checkerboard/triangle grid!).
  const macro = Math.sin(gx * 0.14) * Math.cos(gz * 0.12) * 0.022

  if (y < -0.42) {
    c.setHex(0x69c7d4)
    return c
  }
  if (y > 2.8) {
    c.setHex(0xd4dee4)
    return c
  }
  if (y > 1.25) {
    c.setHex(0x74ad68)
    c.offsetHSL(0, 0, macro)
    return c
  }
  if (y > 0.35) {
    c.setHex(0x88b874)
    c.offsetHSL(0, 0, macro)
    return c
  }
  if (isSand || y < -0.05) {
    c.setHex(0xefe0b6)
    return c
  }
  if (isForest) {
    c.setHex(0x84c675)
    c.offsetHSL(0, 0, macro)
    return c
  }
  c.setHex(0x96d583)
  c.offsetHSL(0, 0, macro)
  return c
}

/**
 * Builds a smooth, grid-free indexed coastal mainland terrain mesh (silky meadows, smooth golden beaches,
 * sculpted northern mountains, zero triangle checkerboard, zero blotchy spots) plus multi-tier swaying pines.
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

  const vxCount = cols + 1
  const vzCount = rows + 1
  const vertTotal = vxCount * vzCount
  const positions = new Float32Array(vertTotal * 3)
  const colors = new Float32Array(vertTotal * 3)

  for (let iz = 0; iz < vzCount; iz++) {
    for (let ix = 0; ix < vxCount; ix++) {
      const gx = minX + ix
      const gz = minZ + iz
      let sum = 0
      let count = 0
      let anyFlat = false
      let anyHill = false
      let sandVotes = 0
      let forestVotes = 0
      for (const [dx, dz] of [[-1, -1], [0, -1], [-1, 0], [0, 0]] as const) {
        const cell = terrainMap.get(`${gx + dx},${gz + dz}`)
        if (cell) {
          sum += cellTargetHeight(cell, gx + dx, gz + dz)
          count++
          if (cell.terrain === 'grass' || cell.terrain === 'forest') anyFlat = true
          if (cell.terrain === 'hill') anyHill = true
          if (cell.terrain === 'sand') sandVotes++
          if (cell.terrain === 'forest') forestVotes++
        }
      }
      let h = count > 0 ? sum / count : -1.25
      if (anyFlat && !anyHill && h > -0.15 && h < 0.12) {
        h = 0.0
      }

      const corner = tileToWorldCenterGlobal(gx, gz)
      const vi = iz * vxCount + ix
      positions[vi * 3] = corner.x - TILE_UNIT / 2
      positions[vi * 3 + 1] = h
      positions[vi * 3 + 2] = corner.z - TILE_UNIT / 2

      const col = smoothVertexColor(h, gx, gz, sandVotes >= 2, forestVotes >= 2)
      colors[vi * 3] = col.r
      colors[vi * 3 + 1] = col.g
      colors[vi * 3 + 2] = col.b
    }
  }

  const indices: number[] = []
  for (let iz = 0; iz < rows; iz++) {
    for (let ix = 0; ix < cols; ix++) {
      const i00 = iz * vxCount + ix
      const i10 = i00 + 1
      const i01 = i00 + vxCount
      const i11 = i01 + 1
      indices.push(i00, i01, i10, i10, i01, i11)
    }
  }

  const terrainGeo = new THREE.BufferGeometry()
  terrainGeo.setAttribute('position', new THREE.BufferAttribute(positions, 3))
  terrainGeo.setAttribute('color', new THREE.BufferAttribute(colors, 3))
  terrainGeo.setIndex(indices)
  terrainGeo.computeVertexNormals()

  // Smooth shading eliminates all checkerboard/triangle-grid lines on flat meadows & beaches.
  const terrainMat = new THREE.MeshStandardMaterial({
    vertexColors: true,
    roughness: 0.88,
    metalness: 0.01,
    flatShading: false,
  })
  const terrainMesh = new THREE.Mesh(terrainGeo, terrainMat)
  terrainMesh.receiveShadow = true
  terrainMesh.castShadow = true
  terrainMesh.name = 'sculpted-smooth-terrain'
  targetGroup.add(terrainMesh)

  // Collect forest cells for multi-tier stylized pine woodlands.
  const forestCells: TerrainCell[] = []
  for (const ch of chunks) {
    for (const cell of ch.cells) {
      if (cell.terrain === 'forest') forestCells.push(cell)
    }
  }

  if (forestCells.length > 0) {
    const dummy = new THREE.Object3D()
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

  return refs
}
