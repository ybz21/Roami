import * as T from 'three'
import { swarmStateToken, type StudioNode, type StudioTraffic } from '../swarm-protocol'

type Rig = {
  node: StudioNode
  group: T.Group
  robot: T.Group
  head: T.Group
  hands: T.Object3D[]
  bars: T.Mesh[]
  status: T.MeshStandardMaterial
  selected: T.Mesh
  hit: T.Mesh
  position: T.Vector3
}

type TrafficArc = {
  flow: StudioTraffic
  curve: T.QuadraticBezierCurve3
  line: T.Line
  lineMat: T.LineBasicMaterial
  particles: T.Mesh[]
  particleMat: T.MeshStandardMaterial
}

export function createStudio(
  host: HTMLDivElement,
  labels: HTMLDivElement,
  select: (id: string) => void,
  coarse: boolean,
  onLost: () => void,
) {
  const root = document.documentElement
  const tokens = new Map<string, string>()
  const css = (name: string) => {
    if (!tokens.has(name)) tokens.set(name, getComputedStyle(root).getPropertyValue(name).trim())
    return tokens.get(name)!
  }
  const color = (name: string) => {
    const raw = css(name)
    return raw ? new T.Color(raw) : new T.Color()
  }
  const stateColors = new Map<string, T.Color>()
  const stateColor = (token: string) => {
    if (!stateColors.has(token)) stateColors.set(token, color(token))
    return stateColors.get(token)!
  }
  const light = () => color('--text-bright').getHSL({ h: 0, s: 0, l: 0 }).l < 0.5

  const renderer = new T.WebGLRenderer({ antialias: true, alpha: true })
  renderer.setPixelRatio(Math.min(devicePixelRatio, coarse ? 1 : 1.5))
  renderer.toneMapping = T.ACESFilmicToneMapping
  renderer.toneMappingExposure = 0.95
  renderer.shadowMap.enabled = !coarse
  renderer.shadowMap.type = T.PCFSoftShadowMap
  renderer.domElement.setAttribute('aria-hidden', 'true')
  host.prepend(renderer.domElement)

  const scene = new T.Scene()
  const camera = new T.OrthographicCamera(-10, 10, 7, -7, 0.1, 100)
  camera.position.set(10.5, 16.5, 14.5)
  camera.lookAt(0, 0.2, 0)

  const fill = new T.HemisphereLight(color('--text-bright'), color('--bg-base'), 2.4)
  const sun = new T.DirectionalLight(color('--text-bright'), 3)
  sun.position.set(-5, 12, 6)
  sun.castShadow = !coarse
  sun.shadow.mapSize.set(1024, 1024)
  Object.assign(sun.shadow.camera, { left: -12, right: 12, top: 12, bottom: -12, near: 0.5, far: 40 })
  sun.shadow.bias = -0.001
  scene.add(fill, sun)

  const materials: T.Material[] = []
  const geometries = new Set<T.BufferGeometry>()
  const mat = (token: string, emissive = false) => {
    const material = new T.MeshStandardMaterial({
      color: color(token),
      roughness: 0.65,
      metalness: 0.12,
      ...(emissive ? { emissive: color(token), emissiveIntensity: 0.28 } : {}),
    })
    material.userData.token = token
    materials.push(material)
    return material
  }

  const floorMat = mat('--bg-container')
  const deskMat = mat('--border')
  const bodyMat = mat('--text-bright')
  const darkMat = mat('--bg-base')
  const edgeMat = mat('--border')
  const baseMat = mat('--bg-elevated')
  const accentMat = mat('--accent', true)

  const boxGeo = new T.BoxGeometry(1, 1, 1)
  const ballGeo = new T.SphereGeometry(1, 12, 8)
  const ringGeo = new T.TorusGeometry(1.15, 0.024, 6, 48)
  geometries.add(boxGeo)
  geometries.add(ballGeo)
  geometries.add(ringGeo)

  const mesh = (
    parent: T.Object3D,
    geometry: T.BufferGeometry,
    material: T.Material,
    position: number[],
    scale?: number[],
  ) => {
    const value = new T.Mesh(geometry, material)
    value.position.set(position[0], position[1], position[2])
    if (scale) value.scale.set(scale[0], scale[1], scale[2])
    value.castShadow = true
    value.receiveShadow = true
    parent.add(value)
    return value
  }
  const box = (parent: T.Object3D, size: number[], at: number[], material: T.Material) =>
    mesh(parent, boxGeo, material, at, size)
  const rounded = (parent: T.Object3D, size: number[], at: number[], material: T.Material) => {
    const [w, h, d] = size
    const r = Math.min(w, h, d) * 0.2
    const shape = new T.Shape()
    shape.moveTo(-w / 2 + r, -h / 2)
    shape.lineTo(w / 2 - r, -h / 2)
    shape.quadraticCurveTo(w / 2, -h / 2, w / 2, -h / 2 + r)
    shape.lineTo(w / 2, h / 2 - r)
    shape.quadraticCurveTo(w / 2, h / 2, w / 2 - r, h / 2)
    shape.lineTo(-w / 2 + r, h / 2)
    shape.quadraticCurveTo(-w / 2, h / 2, -w / 2, h / 2 - r)
    shape.lineTo(-w / 2, -h / 2 + r)
    shape.quadraticCurveTo(-w / 2, -h / 2, -w / 2 + r, -h / 2)
    const geometry = new T.ExtrudeGeometry(shape, {
      depth: d,
      bevelEnabled: true,
      bevelThickness: r * 0.25,
      bevelSize: r * 0.2,
      bevelSegments: 2,
      steps: 1,
      curveSegments: 4,
    })
    geometry.translate(0, 0, -d / 2)
    geometries.add(geometry)
    return mesh(parent, geometry, material, at)
  }

  const floorGeo = new T.CylinderGeometry(6.9, 6.9, 0.22, 6)
  geometries.add(floorGeo)
  const floor = mesh(scene, floorGeo, floorMat, [0, -0.2, 0])
  floor.rotation.y = Math.PI / 6

  let rigs: Rig[] = []
  let arcs: TrafficArc[] = []
  let latestTraffic: StudioTraffic[] = []
  let selected = 'main'
  let highlightedFlow: string | null = null
  let motion = true
  let reduced = false
  let disposed = false
  let lost = false
  let elapsed = 0
  let lastFrame = 0

  function buildRig(node: StudioNode, index: number, total: number): Rig {
    const position = new T.Vector3()
    if (!node.main) {
      const order = [Math.PI, 0, Math.PI / 2, -Math.PI / 2]
      const memberIndex = Math.max(0, index - 1)
      const angle = total <= 4 ? order[memberIndex] : (memberIndex * Math.PI * 2) / Math.min(total, 12)
      const radius = total <= 4 ? 3.8 : index <= 12 ? 4.5 : 7.3
      position.set(Math.cos(angle) * radius, 0, Math.sin(angle) * radius)
    }
    const group = new T.Group()
    group.position.copy(position)
    scene.add(group)
    if (node.main) group.scale.setScalar(1.13)

    const status = mat(swarmStateToken(node.state), true)
    const ring = mesh(group, ringGeo, status, [0, 0.1, 0])
    ring.rotation.x = Math.PI / 2
    const selectedRing = mesh(group, ringGeo, accentMat, [0, 0.12, 0], [1.12, 1.12, 1.12])
    selectedRing.rotation.x = Math.PI / 2

    rounded(group, [1.85, 0.13, 1], [0, 0.92, -0.4], deskMat)
    box(group, [0.1, 0.76, 0.65], [-0.76, 0.49, -0.4], edgeMat)
    box(group, [0.1, 0.76, 0.65], [0.76, 0.49, -0.4], edgeMat)
    box(group, [0.1, 0.35, 0.1], [0, 1.2, -0.73], edgeMat)
    rounded(group, [1.18, 0.7, 0.1], [0, 1.65, -0.76], darkMat)
    const bars = Array.from({ length: 4 }, (_, i) =>
      box(group, [0.45 + (i % 2) * 0.3, 0.026, 0.025], [-0.12, 1.8 - i * 0.1, -0.69], i === 0 ? status : edgeMat),
    )
    box(group, [0.7, 0.04, 0.28], [0, 1.03, -0.15], edgeMat)
    rounded(group, [0.7, 0.5, 0.12], [0, 0.7, 1.02], baseMat)

    const robot = new T.Group()
    robot.position.set(0, 0, 0.58)
    group.add(robot)
    rounded(robot, [0.53, 0.48, 0.42], [0, 0.83, 0], bodyMat)
    const head = new T.Group()
    head.position.y = 1.36
    robot.add(head)
    rounded(head, [0.77, 0.57, 0.58], [0, 0, 0], bodyMat)
    rounded(head, [0.61, 0.25, 0.025], [0, -0.01, 0.304], darkMat)
    for (const x of [-0.14, 0.14]) box(head, [0.07, 0.085, 0.025], [x, 0, 0.33], status)
    box(head, [0.03, 0.19, 0.03], [0, 0.4, 0], edgeMat)
    mesh(head, ballGeo, status, [0, 0.51, 0], [0.064, 0.064, 0.064])
    for (const x of [-0.16, 0.16]) box(robot, [0.18, 0.25, 0.2], [x, 0.5, 0.03], edgeMat)
    const hands = [-0.39, 0.39].map(x => rounded(robot, [0.14, 0.15, 0.37], [x, 0.98, -0.16], bodyMat))

    const invisible = new T.MeshBasicMaterial({ visible: false })
    materials.push(invisible)
    const hitGeo = new T.CylinderGeometry(1.2, 1.2, 2.3, 12)
    geometries.add(hitGeo)
    const hit = mesh(group, hitGeo, invisible, [0, 1, 0])
    hit.userData.id = node.id
    return { node, group, robot, head, hands, bars, status, selected: selectedRing, hit, position }
  }

  function clearArcs() {
    for (const arc of arcs) {
      scene.remove(arc.line)
      arc.line.geometry.dispose()
      arc.lineMat.dispose()
      for (const p of arc.particles) scene.remove(p)
      arc.particleMat.dispose()
    }
    arcs = []
  }

  function rebuildArcs() {
    clearArcs()
    const rigById = new Map(rigs.map(rig => [rig.node.id, rig]))
    for (const flow of latestTraffic) {
      const fromRig = rigById.get(flow.fromId)
      const toRig = rigById.get(flow.toId)
      if (!fromRig || !toRig) continue
      const start = fromRig.position.clone().add(new T.Vector3(0, 1.35, 0))
      const end = toRig.position.clone().add(new T.Vector3(0, 1.35, 0))
      const mid = start.clone().add(end).multiplyScalar(0.5)
      const dist = start.distanceTo(end)
      mid.y += Math.max(1.1, Math.min(2.6, dist * 0.36))
      // Offset private DMs slightly higher so overlapping group/DM arcs stay distinct
      if (flow.audience === 'member') mid.y += 0.45
      const curve = new T.QuadraticBezierCurve3(start, mid, end)
      const token = flow.audience === 'member' ? '--ok' : '--accent'
      const c = color(token)
      const lineGeo = new T.BufferGeometry().setFromPoints(curve.getPoints(28))
      const lineMat = new T.LineBasicMaterial({ color: c, transparent: true, opacity: 0.42 })
      const line = new T.Line(lineGeo, lineMat)
      scene.add(line)

      const particleMat = new T.MeshStandardMaterial({
        color: c,
        emissive: c,
        emissiveIntensity: 0.7,
        roughness: 0.3,
        metalness: 0.1,
      })
      const particles = [0, 1, 2].map(() => {
        const p = new T.Mesh(ballGeo, particleMat)
        p.scale.setScalar(0.11)
        scene.add(p)
        return p
      })
      arcs.push({ flow, curve, line, lineMat, particles, particleMat })
    }
  }

  function isWorking(node: StudioNode) {
    return node.chatState === 'working' || ['running', 'preparing', 'queued'].includes(node.state)
  }

  function render() {
    if (disposed || lost || document.hidden || !host.clientWidth || !host.clientHeight) return
    const labelsById = new Map<string, HTMLElement>()
    for (const child of labels.children) {
      const element = child as HTMLElement
      if (element.dataset.studioId) labelsById.set(element.dataset.studioId, element)
    }
    const highlightedArc = highlightedFlow ? arcs.find(a => a.flow.id === highlightedFlow) : null

    for (const rig of rigs) {
      const working = motion && !reduced && isWorking(rig.node)
      const idle = motion && !reduced && rig.node.chatState !== 'offline' && !working
      rig.head.rotation.y = working
        ? Math.sin(elapsed * 1.9 + rig.position.x) * 0.16
        : idle
          ? Math.sin(elapsed * 0.7 + rig.position.x) * 0.05
          : 0
      rig.robot.position.y = working ? Math.sin(elapsed * 2.6 + rig.position.z) * 0.022 : 0
      rig.hands.forEach((hand, i) => {
        hand.position.y = 0.98 + (working ? Math.sin(elapsed * 12 + i * Math.PI) * 0.04 : 0)
      })
      rig.bars.forEach((bar, i) => {
        bar.scale.x = working ? 0.6 + Math.sin(elapsed * 2.5 + i) * 0.25 : 1
      })
      const isHighlightedNode = highlightedArc
        ? rig.node.id === highlightedArc.flow.fromId || rig.node.id === highlightedArc.flow.toId
        : false
      rig.selected.visible = rig.node.id === selected || isHighlightedNode
      rig.status.color.copy(stateColor(swarmStateToken(rig.node.state)))
      rig.status.emissive.copy(rig.status.color)

      const label = labelsById.get(rig.node.id)
      if (label) {
        const point = rig.position.clone().add(new T.Vector3(0.42, -0.05, 1.18)).project(camera)
        label.style.left = `${((point.x + 1) * host.clientWidth) / 2}px`
        label.style.top = `${((1 - point.y) * host.clientHeight) / 2}px`
      }
    }

    for (let idx = 0; idx < arcs.length; idx++) {
      const arc = arcs[idx]
      const isBoosted = highlightedFlow === arc.flow.id
      const isDimmed = Boolean(highlightedFlow && !isBoosted)
      arc.lineMat.opacity = isBoosted ? 0.95 : isDimmed ? 0.14 : idx === 0 ? 0.65 : 0.34
      const speed = arc.flow.audience === 'member' ? 0.55 : 0.45
      arc.particles.forEach((particle, i) => {
        const show = motion && !reduced && !isDimmed
        particle.visible = show
        if (!show) return
        const p = (elapsed * speed + i / 3 + idx * 0.13) % 1
        particle.position.copy(arc.curve.getPoint(p))
        particle.scale.setScalar(isBoosted ? 0.14 : idx === 0 ? 0.115 : 0.09)
      })
    }

    renderer.render(scene, camera)
  }

  function animate(time: number) {
    if (time - lastFrame < (coarse ? 1000 / 30 : 1000 / 60) - 1) return
    elapsed += lastFrame ? Math.min((time - lastFrame) / 1000, 0.1) : 0
    lastFrame = time
    render()
    schedule()
  }

  function schedule() {
    const hasActiveAnim = motion && !reduced && (arcs.length > 0 || rigs.some(rig => rig.node.chatState !== 'offline'))
    renderer.setAnimationLoop(
      !document.hidden && host.clientWidth > 0 && host.clientHeight > 0 && !lost && hasActiveAnim ? animate : null,
    )
  }

  function resize() {
    if (disposed) return
    if (!host.clientWidth || !host.clientHeight) {
      schedule()
      return
    }
    renderer.setSize(host.clientWidth, host.clientHeight, false)
    const aspect = host.clientWidth / host.clientHeight
    // Fit 5–24 nodes snugly into ~75% of the limiting stage dimension, leaving room for HUD & caption.
    const worldRadius = rigs.length > 13 ? 9.8 : rigs.length > 5 ? 6.6 : 5.6
    const halfFromWidth = (worldRadius / 0.8) / Math.max(aspect, 0.35)
    const halfFromHeight = (worldRadius * 0.72 + 1.55) / 0.75
    const half = Math.max(halfFromWidth, halfFromHeight)
    camera.left = -half * aspect
    camera.right = half * aspect
    camera.top = half
    camera.bottom = -half
    camera.updateProjectionMatrix()
    render()
    schedule()
  }

  function theme() {
    const style = getComputedStyle(root)
    for (const name of tokens.keys()) tokens.set(name, style.getPropertyValue(name).trim())
    for (const [token, value] of stateColors) value.set(css(token))
    bodyMat.userData.token = light() ? '--border' : '--text-bright'
    darkMat.userData.token = light() ? '--text-bright' : '--bg-base'
    floorMat.userData.token = light() ? '--border-subtle' : '--bg-container'
    deskMat.userData.token = light() ? '--text-dim' : '--border'
    for (const material of materials) {
      if (material instanceof T.MeshStandardMaterial && material.userData.token) {
        material.color.copy(color(material.userData.token))
        if (material.emissiveIntensity) material.emissive.copy(material.color)
      }
    }
    for (const arc of arcs) {
      const c = color(arc.flow.audience === 'member' ? '--ok' : '--accent')
      arc.lineMat.color.copy(c)
      arc.particleMat.color.copy(c)
      arc.particleMat.emissive.copy(c)
    }
    fill.color.copy(color(light() ? '--bg-container' : '--text-bright'))
    sun.color.copy(fill.color)
    fill.intensity = light() ? 1.6 : 2.4
    sun.intensity = light() ? 1.8 : 3
    render()
  }

  const observer = new ResizeObserver(resize)
  observer.observe(host)
  const themeObserver = new MutationObserver(theme)
  themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style', 'data-theme'] })
  const visibility = () => {
    lastFrame = 0
    render()
    schedule()
  }
  document.addEventListener('visibilitychange', visibility)

  const raycaster = new T.Raycaster()
  let down: { x: number; y: number; id: number } | null = null
  const targetAt = (event: PointerEvent) => {
    const r = renderer.domElement.getBoundingClientRect()
    if (!r.width || !r.height) return
    raycaster.setFromCamera(
      new T.Vector2(((event.clientX - r.left) / r.width) * 2 - 1, -((event.clientY - r.top) / r.height) * 2 + 1),
      camera,
    )
    return raycaster.intersectObjects(rigs.map(rig => rig.hit))[0]?.object.userData.id as string | undefined
  }
  const pointerDown = (event: PointerEvent) => {
    down = event.button === 0 ? { x: event.clientX, y: event.clientY, id: event.pointerId } : null
  }
  const pointerCancel = () => {
    down = null
  }
  const pointerMove = (event: PointerEvent) => {
    renderer.domElement.style.cursor = targetAt(event) ? 'pointer' : ''
  }
  const pointerUp = (event: PointerEvent) => {
    const pressed = down
    down = null
    if (!pressed || event.pointerId !== pressed.id || Math.hypot(event.clientX - pressed.x, event.clientY - pressed.y) > 8) return
    const id = targetAt(event)
    if (id) select(id)
  }
  renderer.domElement.addEventListener('pointerdown', pointerDown)
  renderer.domElement.addEventListener('pointerup', pointerUp)
  renderer.domElement.addEventListener('pointercancel', pointerCancel)
  renderer.domElement.addEventListener('pointermove', pointerMove)
  const contextLost = (event: Event) => {
    event.preventDefault()
    lost = true
    schedule()
    onLost()
  }
  renderer.domElement.addEventListener('webglcontextlost', contextLost)

  return {
    update(nodes: StudioNode[], traffic: StudioTraffic[]) {
      const shown = nodes.slice(0, 24)
      const nodesChanged = shown.map(n => n.id).join() !== rigs.map(r => r.node.id).join()
      if (nodesChanged) {
        const keep = new Set(shown.map(n => n.id))
        for (const rig of rigs.filter(item => !keep.has(item.node.id))) {
          scene.remove(rig.group)
          for (const material of [rig.status, rig.hit.material as T.Material]) {
            material.dispose()
            const index = materials.indexOf(material)
            if (index >= 0) materials.splice(index, 1)
          }
        }
        const previous = new Map(rigs.filter(rig => keep.has(rig.node.id)).map(rig => [rig.node.id, rig]))
        rigs = shown.map((node, i) => {
          const rig = previous.get(node.id) || buildRig(node, shown[0]?.main ? i : i + 1, shown.length - (shown[0]?.main ? 1 : 0))
          rig.node = node
          return rig
        })
        floor.scale.setScalar(shown.length > 13 ? 1.48 : shown.length > 5 ? 1 : 0.86)
      } else {
        for (const rig of rigs) {
          const next = shown.find(node => node.id === rig.node.id)
          if (next) rig.node = next
        }
      }
      const trafficSig = traffic.map(t => `${t.id}:${t.fromId}:${t.toId}:${t.audience}`).join('|')
      const prevSig = latestTraffic.map(t => `${t.id}:${t.fromId}:${t.toId}:${t.audience}`).join('|')
      if (nodesChanged || trafficSig !== prevSig) {
        latestTraffic = traffic
        rebuildArcs()
      }
      theme()
      resize()
      schedule()
      requestAnimationFrame(resize)
    },
    select(id: string) {
      selected = id
      render()
    },
    highlight(flowId: string | null) {
      highlightedFlow = flowId
      render()
    },
    motion(value: boolean, reduce: boolean) {
      motion = value
      reduced = reduce
      render()
      schedule()
    },
    dispose() {
      disposed = true
      renderer.setAnimationLoop(null)
      observer.disconnect()
      themeObserver.disconnect()
      document.removeEventListener('visibilitychange', visibility)
      renderer.domElement.removeEventListener('pointerdown', pointerDown)
      renderer.domElement.removeEventListener('pointerup', pointerUp)
      renderer.domElement.removeEventListener('pointercancel', pointerCancel)
      renderer.domElement.removeEventListener('pointermove', pointerMove)
      renderer.domElement.removeEventListener('webglcontextlost', contextLost)
      clearArcs()
      geometries.forEach(g => g.dispose())
      materials.forEach(m => m.dispose())
      renderer.dispose()
      renderer.domElement.remove()
    },
  }
}
