(() => {
  const pending = new Map()
  let seq = 0

  function callHost(type, payload) {
    return new Promise((resolve, reject) => {
      const reqId = `req-${++seq}`
      pending.set(reqId, { resolve, reject })
      window.parent.postMessage({ source: 'roami-plugin', type, reqId, payload }, '*')
    })
  }

  function applyContext(ctx) {
    if (!ctx) return
    const root = document.documentElement
    if (ctx.tokens) {
      for (const [k, v] of Object.entries(ctx.tokens)) {
        root.style.setProperty(k, v)
      }
    }
    if (ctx.layout) {
      root.dataset.size = ctx.layout.size || 'large'
      root.dataset.pointer = ctx.layout.pointer || 'fine'
    }
    const meta = document.getElementById('meta')
    if (meta) {
      meta.textContent = `${ctx.pluginId} · ${ctx.theme} · ${ctx.locale} · visible=${ctx.visible}`
    }
  }

  window.addEventListener('message', (event) => {
    const msg = event.data
    if (!msg || msg.source !== 'roami-host') return
    if (msg.type === 'host:init' || msg.type === 'host:context') {
      applyContext(msg.context)
      return
    }
    if (msg.type === 'host:response' && pending.has(msg.reqId)) {
      const { resolve, reject } = pending.get(msg.reqId)
      pending.delete(msg.reqId)
      if (msg.ok) resolve(msg.data)
      else reject(new Error(msg.error || 'HOST_ERROR'))
    }
  })

  const btn = document.getElementById('ping-btn')
  const out = document.getElementById('output')
  if (btn && out) {
    btn.addEventListener('click', async () => {
      try {
        const data = await callHost('plugin:runCommand', { command: 'hello-ui.ping', args: {} })
        out.textContent = JSON.stringify(data, null, 2)
        await callHost('plugin:toast', { level: 'success', text: 'Ping ok' })
      } catch (err) {
        out.textContent = String(err)
      }
    })
  }

  window.parent.postMessage({ source: 'roami-plugin', type: 'plugin:ready' }, '*')
})()
