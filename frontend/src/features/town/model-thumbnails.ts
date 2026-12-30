import * as THREE from 'three'
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { townAssetUrl } from './api'
import { buildProceduralBuildingModel, isProceduralBuildingModel } from './scene-air-transit'

const THUMB_SIZE = 120
const MAX_CONCURRENT_FETCH = 4

const thumbCache = new Map<string, string>()
const failedSet = new Set<string>()
const waiters = new Map<string, Set<(url: string | null) => void>>()
const queue: string[] = []
const queuedSet = new Set<string>()

let activeFetches = 0
let rendererBroken = false

interface OffscreenStudio {
  renderer: THREE.WebGLRenderer
  scene: THREE.Scene
  camera: THREE.PerspectiveCamera
  loader: GLTFLoader
}

let studio: OffscreenStudio | null = null

function getStudio(): OffscreenStudio | null {
  if (rendererBroken) return null
  if (studio) return studio
  if (typeof document === 'undefined') {
    rendererBroken = true
    return null
  }
  try {
    const canvas = document.createElement('canvas')
    canvas.width = THUMB_SIZE
    canvas.height = THUMB_SIZE
    const renderer = new THREE.WebGLRenderer({
      canvas,
      antialias: true,
      alpha: true,
      preserveDrawingBuffer: true,
      powerPreference: 'low-power',
    })
    renderer.setSize(THUMB_SIZE, THUMB_SIZE, false)
    renderer.setPixelRatio(1)
    renderer.outputColorSpace = THREE.SRGBColorSpace
    renderer.toneMapping = THREE.ACESFilmicToneMapping
    renderer.toneMappingExposure = 1.12
    renderer.setClearColor(0x000000, 0)

    const scene = new THREE.Scene()
    const hemi = new THREE.HemisphereLight(0xfffcf5, 0x8db2d6, 1.35)
    scene.add(hemi)
    const key = new THREE.DirectionalLight(0xfff7e6, 1.7)
    key.position.set(8, 13, 10)
    scene.add(key)
    const rim = new THREE.DirectionalLight(0xbbe0ff, 0.55)
    rim.position.set(-9, 6, -7)
    scene.add(rim)

    const camera = new THREE.PerspectiveCamera(32, 1, 0.05, 200)
    const loader = new GLTFLoader()
    studio = { renderer, scene, camera, loader }
    return studio
  } catch {
    rendererBroken = true
    return null
  }
}

function disposeObject(root: THREE.Object3D) {
  root.traverse((obj) => {
    const mesh = obj as THREE.Mesh
    if (mesh.geometry) mesh.geometry.dispose()
    if (mesh.material) {
      if (Array.isArray(mesh.material)) {
        for (const m of mesh.material) m.dispose()
      } else {
        mesh.material.dispose()
      }
    }
  })
}

function renderModelToDataUrl(st: OffscreenStudio, root: THREE.Object3D): string {
  // Normalize and frame the model at a crisp 3/4 isometric angle.
  const box = new THREE.Box3().setFromObject(root)
  const size = new THREE.Vector3()
  const center = new THREE.Vector3()
  box.getSize(size)
  box.getCenter(center)

  const maxDim = Math.max(size.x, size.y, size.z, 0.25)
  root.position.sub(center)

  const wrapper = new THREE.Group()
  wrapper.add(root)
  st.scene.add(wrapper)

  // Frame bounding sphere cleanly inside the square viewport.
  const sphere = new THREE.Sphere()
  new THREE.Box3().setFromObject(wrapper).getBoundingSphere(sphere)
  const radius = Math.max(sphere.radius, maxDim * 0.5, 0.2)
  const fovRad = (st.camera.fov * Math.PI) / 180
  const dist = (radius / Math.sin(fovRad / 2)) * 1.06

  // Classic sunny 3/4 architectural angle (front-right, slightly elevated).
  const dir = new THREE.Vector3(0.76, 0.58, 0.82).normalize()
  st.camera.position.copy(dir.multiplyScalar(dist))
  st.camera.lookAt(0, 0, 0)
  st.camera.near = Math.max(0.02, dist * 0.05)
  st.camera.far = dist * 4
  st.camera.updateProjectionMatrix()

  st.renderer.clear()
  st.renderer.render(st.scene, st.camera)
  const dataUrl = st.renderer.domElement.toDataURL('image/png')

  st.scene.remove(wrapper)
  disposeObject(root)
  return dataUrl
}

function notifyWaiters(modelId: string, url: string | null) {
  const set = waiters.get(modelId)
  if (!set) return
  waiters.delete(modelId)
  for (const fn of set) fn(url)
}

function pumpQueue() {
  while (activeFetches < MAX_CONCURRENT_FETCH && queue.length > 0) {
    const modelId = queue.shift()!
    queuedSet.delete(modelId)

    if (thumbCache.has(modelId)) {
      notifyWaiters(modelId, thumbCache.get(modelId) || null)
      continue
    }

    const st = getStudio()
    if (!st) {
      notifyWaiters(modelId, null)
      while (queue.length > 0) {
        const id = queue.shift()!
        queuedSet.delete(id)
        notifyWaiters(id, null)
      }
      return
    }

    if (isProceduralBuildingModel(modelId)) {
      try {
        const procedural = buildProceduralBuildingModel(modelId)
        if (procedural) {
          const dataUrl = renderModelToDataUrl(st, procedural)
          thumbCache.set(modelId, dataUrl)
          notifyWaiters(modelId, dataUrl)
        } else {
          failedSet.add(modelId)
          notifyWaiters(modelId, null)
        }
      } catch {
        failedSet.add(modelId)
        notifyWaiters(modelId, null)
      }
      continue
    }

    activeFetches++
    const url = townAssetUrl(modelId)
    st.loader.load(
      url,
      (gltf) => {
        try {
          const dataUrl = renderModelToDataUrl(st, gltf.scene)
          thumbCache.set(modelId, dataUrl)
          notifyWaiters(modelId, dataUrl)
        } catch {
          failedSet.add(modelId)
          notifyWaiters(modelId, null)
        }
        activeFetches--
        if (queue.length > 0) setTimeout(pumpQueue, 0)
      },
      undefined,
      () => {
        failedSet.add(modelId)
        notifyWaiters(modelId, null)
        activeFetches--
        if (queue.length > 0) setTimeout(pumpQueue, 0)
      },
    )
  }
}

export function getCachedModelThumbnail(modelId: string): string | null {
  return thumbCache.get(modelId) ?? null
}

/**
 * Subscribe to a lazily rendered 3D isometric thumbnail for the given GLB modelId.
 * Returns an unsubscribe function so scrolled-away cards don't leak callbacks.
 */
export function subscribeModelThumbnail(
  modelId: string,
  onReady: (dataUrl: string | null) => void,
): () => void {
  const cached = thumbCache.get(modelId)
  if (cached) {
    onReady(cached)
    return () => {}
  }
  if (failedSet.has(modelId) || rendererBroken) {
    onReady(null)
    return () => {}
  }

  let set = waiters.get(modelId)
  if (!set) {
    set = new Set()
    waiters.set(modelId, set)
  }
  set.add(onReady)

  if (!queuedSet.has(modelId)) {
    queuedSet.add(modelId)
    queue.push(modelId)
    setTimeout(pumpQueue, 0)
  }

  return () => {
    const cur = waiters.get(modelId)
    if (!cur) return
    cur.delete(onReady)
    if (cur.size === 0) {
      waiters.delete(modelId)
      // Remove from pending queue if not yet started so visible cards render first.
      const idx = queue.indexOf(modelId)
      if (idx >= 0) {
        queue.splice(idx, 1)
        queuedSet.delete(modelId)
      }
    }
  }
}
