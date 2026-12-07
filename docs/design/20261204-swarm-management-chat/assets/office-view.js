const studio = (() => {
  let scene
  let stage
  let coarse
  let nodesKey = ''
  let labelsKey = ''
  let error = false
  let motion = localStorage.getItem('roami.design.swarm.motion') !== 'off'

  function dispose() {
    scene?.dispose()
    scene = undefined
    stage = undefined
    nodesKey = ''
    labelsKey = ''
    error = false
  }

  function mount(placeholder, previous, nodes, selected, select) {
    if (!placeholder) {
      dispose()
      return
    }
    const { coarse: nextCoarse, reducedMotion } = window.RoamiOffice.getLayout()
    if (nextCoarse !== coarse) dispose()
    coarse = nextCoarse
    if (stage && stage === previous) placeholder.replaceWith(stage)
    else stage = placeholder

    const labels = stage.querySelector('.swarm-labels')
    const fallback = stage.querySelector('.swarm-scene-fallback')
    const toggle = document.querySelector('[data-action="motion"]')
    toggle.setAttribute('aria-pressed', String(motion && !reducedMotion))
    toggle.disabled = reducedMotion
    toggle.textContent = reducedMotion ? '已减少动效' : motion ? '动画开启' : '动画关闭'

    const showFallback = () => {
      error = true
      labels.hidden = true
      fallback.hidden = false
      const canvas = stage.querySelector('canvas')
      if (canvas) canvas.hidden = true
    }
    if (!scene && !error) {
      try {
        scene = window.RoamiOffice.createStudio(stage, labels, select, coarse, showFallback)
      } catch {
        showFallback()
      }
    }
    if (error) return

    const nextLabelsKey = nodes.map(({ id }) => id).join(',')
    if (labelsKey !== nextLabelsKey) {
      labels.replaceChildren(...nodes.slice(0, 24).map(node => {
        const label = document.createElement('button')
        label.type = 'button'
        label.className = 'swarm-studio-label'
        label.dataset.studioId = node.id
        label.dataset.action = 'select-member'
        label.dataset.key = node.id
        label.textContent = node.name
        return label
      }))
      if (labelsKey) scene.update([])
      labelsKey = nextLabelsKey
    }
    const nextNodesKey = JSON.stringify(nodes)
    if (nodesKey !== nextNodesKey) {
      scene.update(nodes)
      nodesKey = nextNodesKey
    }
    for (const label of labels.children) label.setAttribute('aria-pressed', String(label.dataset.studioId === selected))
    scene.select(selected)
    scene.motion(motion, reducedMotion)
  }

  function toggle() {
    motion = !motion
    localStorage.setItem('roami.design.swarm.motion', motion ? 'on' : 'off')
  }

  return { mount, toggle, retry: dispose }
})()
