import { EventEmitter } from 'node:events'

const FORBIDDEN_METHODS = new Set(['Runtime.enable', 'Debugger.enable'])
const HANDSHAKE_TIMEOUT_MS = 10000
const MAX_PAYLOAD_BYTES = 64 * 1024 * 1024

function isBrowserLevelMethod(method) {
  return method.startsWith('Target.') || method.startsWith('Browser.')
}

function isDialogSafeMethod(method) {
  return isBrowserLevelMethod(method)
    || method === 'Page.handleJavaScriptDialog'
    || method === 'Page.setDownloadBehavior'
}

function decodeUnserializable(value) {
  switch (value) {
    case 'NaN': return NaN
    case 'Infinity': return Infinity
    case '-Infinity': return -Infinity
    case '-0': return -0
    default: return value
  }
}

function collectFrameTree(node, out = []) {
  if (!node?.frame) return out
  out.push({
    frameId: node.frame.id,
    parentFrameId: node.frame.parentId ?? null,
    url: node.frame.url ?? '',
  })
  for (const child of node.childFrames ?? []) collectFrameTree(child, out)
  return out
}

// Fallback for test environments without npm-installed `ws`; runtime always resolves `ws` first.
function createNativeWebSocket(wsUrl) {
  const raw = new globalThis.WebSocket(wsUrl)
  const emitter = new EventEmitter()
  emitter.send = data => raw.send(data)
  emitter.close = () => { try { raw.close() } catch { /* ignore */ } }
  raw.addEventListener('message', ev => emitter.emit('message', ev.data))
  raw.addEventListener('close', () => emitter.emit('close'))
  raw.addEventListener('error', ev => {
    if (emitter.listenerCount('error') > 0) {
      emitter.emit('error', ev.error || new Error('CHROME_WEBSOCKET_ERROR'))
    }
  })
  const waitOpen = handshakeTimeoutMs => new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      emitter.close()
      reject(new Error('CHROME_CONNECTION_TIMEOUT'))
    }, handshakeTimeoutMs)
    const cleanup = () => {
      clearTimeout(timer)
      raw.removeEventListener('open', onOpen)
      raw.removeEventListener('error', onError)
      raw.removeEventListener('close', onClose)
    }
    const onOpen = () => { cleanup(); resolve() }
    const onError = ev => { cleanup(); reject(ev.error || new Error('CHROME_WEBSOCKET_ERROR')) }
    const onClose = () => { cleanup(); reject(new Error('CHROME_CONNECTION_CLOSED')) }
    raw.addEventListener('open', onOpen)
    raw.addEventListener('error', onError)
    raw.addEventListener('close', onClose)
  })
  return { socket: emitter, waitOpen }
}

async function createSocket(wsUrl) {
  let WebSocketCtor = null
  try {
    const mod = await import('ws')
    WebSocketCtor = mod.default || mod.WebSocket
  } catch (err) {
    if (err?.code !== 'ERR_MODULE_NOT_FOUND' || typeof globalThis.WebSocket !== 'function') throw err
  }
  if (!WebSocketCtor) return createNativeWebSocket(wsUrl)

  const socket = new WebSocketCtor(wsUrl, {
    handshakeTimeout: HANDSHAKE_TIMEOUT_MS,
    maxPayload: MAX_PAYLOAD_BYTES,
  })
  const waitOpen = () => new Promise((resolve, reject) => {
    const cleanup = () => {
      socket.removeListener('open', onOpen)
      socket.removeListener('error', onError)
      socket.removeListener('close', onClose)
    }
    const onOpen = () => { cleanup(); resolve() }
    const onError = err => { cleanup(); reject(err) }
    const onClose = () => { cleanup(); reject(new Error('CHROME_CONNECTION_CLOSED')) }
    socket.once('open', onOpen)
    socket.once('error', onError)
    socket.once('close', onClose)
  })
  return { socket, waitOpen }
}

export class CdpDialogOpenedError extends Error {
  constructor(method, dialog = {}) {
    const type = dialog?.type ? `${dialog.type} ` : ''
    const detail = dialog?.message ? `: ${dialog.message}` : ''
    super(`CHROME_DIALOG_OPENED (${type}dialog blocked ${method}${detail})`)
    this.name = 'CdpDialogOpenedError'
    this.code = 'CHROME_DIALOG_OPENED'
    this.dialog = { ...dialog }
    this.outcomeKnown = false
  }
}

export class DirectCdpSession {
  constructor(socket, { targetId, sessionId = null, timeoutMs = 15000 } = {}) {
    this.socket = socket
    this.targetId = targetId ?? null
    this.sessionId = sessionId
    this.timeoutMs = timeoutMs
    this._nextId = 1
    this._pending = new Map()
    this._listeners = new Map()
    this._childSessions = new Map()
    this._pendingDialog = null
    this._closed = false

    socket.on('message', data => this._onMessage(data))
    socket.on('close', () => this._onClose())
    socket.on('error', () => this.close())
  }

  static async connect(wsUrl, { targetId, timeoutMs = 15000 } = {}) {
    const { socket, waitOpen } = await createSocket(wsUrl)
    // Attach error/close listeners before awaiting open so handshake failures never crash the process.
    const session = new DirectCdpSession(socket, { targetId, timeoutMs })
    try {
      await waitOpen(HANDSHAKE_TIMEOUT_MS)
      if (!targetId) return session
      const attached = await session.send(
        'Target.attachToTarget',
        { targetId, flatten: true },
        { sessionId: null, timeoutMs },
      )
      session.sessionId = attached.sessionId
      // Best-effort domain setup; intentionally never enables Runtime or Debugger.
      await session.send('Page.enable', {}, { sessionId: session.sessionId, timeoutMs }).catch(() => {})
      await session.send(
        'Target.setAutoAttach',
        { autoAttach: true, waitForDebuggerOnStart: false, flatten: true, filter: [{ type: 'iframe' }] },
        { sessionId: session.sessionId, timeoutMs },
      ).catch(() => {})
      return session
    } catch (err) {
      session.close()
      throw err
    }
  }

  get pendingDialog() {
    return this._pendingDialog ? { ...this._pendingDialog } : null
  }

  on(method, handler) {
    let set = this._listeners.get(method)
    if (!set) {
      set = new Set()
      this._listeners.set(method, set)
    }
    set.add(handler)
  }

  off(method, handler) {
    const set = this._listeners.get(method)
    if (!set) return
    set.delete(handler)
    if (set.size === 0) this._listeners.delete(method)
  }

  async send(method, params = {}, options = {}) {
    if (this._closed) throw new Error('CHROME_CONNECTION_CLOSED')
    if (FORBIDDEN_METHODS.has(method)) {
      throw new Error(`CHROME_CDP_FORBIDDEN_METHOD: ${method}`)
    }
    if (this._pendingDialog && !isDialogSafeMethod(method)) {
      throw new CdpDialogOpenedError(method, this._pendingDialog)
    }

    const hasExplicitSession = Object.prototype.hasOwnProperty.call(options, 'sessionId')
    const effectiveSessionId = hasExplicitSession
      ? options.sessionId
      : (isBrowserLevelMethod(method) ? null : this.sessionId)
    const timeoutMs = options.timeoutMs ?? this.timeoutMs
    const id = this._nextId++
    const payload = effectiveSessionId
      ? { id, method, params, sessionId: effectiveSessionId }
      : { id, method, params }

    return new Promise((resolve, reject) => {
      const timer = timeoutMs > 0
        ? setTimeout(() => {
            this._pending.delete(id)
            reject(new Error('CHROME_CDP_TIMEOUT'))
          }, timeoutMs)
        : null
      this._pending.set(id, { method, sessionId: effectiveSessionId, resolve, reject, timer })
      try {
        this.socket.send(JSON.stringify(payload))
      } catch (err) {
        if (timer) clearTimeout(timer)
        this._pending.delete(id)
        reject(err)
      }
    })
  }

  async evaluate(expression, { sessionId = this.sessionId, awaitPromise = true, returnByValue = true, timeoutMs = this.timeoutMs } = {}) {
    const res = await this.send(
      'Runtime.evaluate',
      { expression, awaitPromise, returnByValue },
      { sessionId, timeoutMs },
    )
    if (res?.exceptionDetails) {
      const details = res.exceptionDetails
      const text = details.exception?.description || details.text || 'Evaluation failed'
      const loc = details.lineNumber != null
        ? ` (line ${details.lineNumber + 1}${details.columnNumber != null ? `:${details.columnNumber + 1}` : ''})`
        : ''
      const err = new Error(`CHROME_EVAL_EXCEPTION: ${text}${loc}`)
      err.exceptionDetails = details
      throw err
    }
    const result = res?.result
    if (!result) return undefined
    if (Object.prototype.hasOwnProperty.call(result, 'unserializableValue')) {
      return decodeUnserializable(result.unserializableValue)
    }
    return returnByValue ? result.value : result
  }

  async frameSessions({ timeoutMs = this.timeoutMs } = {}) {
    const [treeRes, targetsRes] = await Promise.all([
      this.send('Page.getFrameTree', {}, { sessionId: this.sessionId, timeoutMs }),
      this.send('Target.getTargets', {}, { sessionId: null, timeoutMs }),
    ])

    const mainFrames = collectFrameTree(treeRes?.frameTree)
    const iframeTargets = new Map()
    for (const info of targetsRes?.targetInfos ?? []) {
      if (info.type === 'iframe' && info.targetId) iframeTargets.set(info.targetId, info)
    }

    const sessionByTarget = new Map()
    for (const child of this._childSessions.values()) {
      if (child.targetId) sessionByTarget.set(child.targetId, child.sessionId)
    }

    const attachOopif = async targetId => {
      if (sessionByTarget.has(targetId)) return sessionByTarget.get(targetId)
      const attached = await this.send(
        'Target.attachToTarget',
        { targetId, flatten: true },
        { sessionId: null, timeoutMs },
      )
      const childSessionId = attached.sessionId
      const targetInfo = iframeTargets.get(targetId) ?? { targetId, type: 'iframe' }
      this._childSessions.set(childSessionId, { sessionId: childSessionId, targetId, targetInfo })
      sessionByTarget.set(targetId, childSessionId)
      return childSessionId
    }

    const byFrameId = new Map()
    const mainFrameId = mainFrames[0]?.frameId ?? null

    for (const frame of mainFrames) {
      const isOopif = frame.frameId !== mainFrameId
        && (iframeTargets.has(frame.frameId) || sessionByTarget.has(frame.frameId))
      let frameSessionId = this.sessionId
      if (isOopif) {
        try {
          frameSessionId = await attachOopif(frame.frameId)
        } catch {
          continue
        }
      }
      byFrameId.set(frame.frameId, {
        frameId: frame.frameId,
        parentFrameId: frame.frameId === mainFrameId ? null : frame.parentFrameId,
        sessionId: frameSessionId,
        isOopif,
        url: frame.url || iframeTargets.get(frame.frameId)?.url || '',
      })
    }

    // Include any auto-attached OOPIFs not listed in the main frame tree, and walk nested OOPIF trees.
    for (const child of [...this._childSessions.values()]) {
      if (child.targetId && !byFrameId.has(child.targetId)) {
        byFrameId.set(child.targetId, {
          frameId: child.targetId,
          parentFrameId: mainFrameId,
          sessionId: child.sessionId,
          isOopif: true,
          url: child.targetInfo?.url || iframeTargets.get(child.targetId)?.url || '',
        })
      }
    }

    const seenOopifSessions = new Set()
    const queue = [...byFrameId.values()]
    while (queue.length > 0) {
      const entry = queue.shift()
      if (!entry.isOopif || seenOopifSessions.has(entry.sessionId)) continue
      seenOopifSessions.add(entry.sessionId)
      const subTree = await this.send('Page.getFrameTree', {}, { sessionId: entry.sessionId, timeoutMs }).catch(() => null)
      for (const sub of collectFrameTree(subTree?.frameTree)) {
        if (byFrameId.has(sub.frameId)) continue
        const nestedOopif = iframeTargets.has(sub.frameId) || sessionByTarget.has(sub.frameId)
        let subSessionId = entry.sessionId
        if (nestedOopif) {
          try { subSessionId = await attachOopif(sub.frameId) } catch { continue }
        }
        const added = {
          frameId: sub.frameId,
          parentFrameId: sub.parentFrameId ?? entry.frameId,
          sessionId: subSessionId,
          isOopif: nestedOopif,
          url: sub.url || iframeTargets.get(sub.frameId)?.url || '',
        }
        byFrameId.set(sub.frameId, added)
        if (nestedOopif) queue.push(added)
      }
    }

    const result = [...byFrameId.values()]
    result.sort((a, b) => (a.parentFrameId === null ? -1 : b.parentFrameId === null ? 1 : 0))
    return result
  }

  async handleDialog(accept, promptText = '', { timeoutMs = this.timeoutMs } = {}) {
    try {
      await this.send('Page.handleJavaScriptDialog', {
        accept: Boolean(accept),
        promptText: String(promptText ?? ''),
      }, { timeoutMs })
      this._pendingDialog = null
    } catch (err) {
      if (/No dialog is showing/i.test(err?.message || '')) this._pendingDialog = null
      throw err
    }
  }

  close() {
    if (!this._closed) {
      this._closed = true
      this._rejectAllPending(new Error('CHROME_CONNECTION_CLOSED'))
      this._childSessions.clear()
    }
    try { this.socket.close() } catch { /* ignore */ }
  }

  _onClose() {
    if (this._closed) return
    this._closed = true
    this._rejectAllPending(new Error('CHROME_CONNECTION_CLOSED'))
    this._childSessions.clear()
  }

  _rejectAllPending(error) {
    for (const entry of this._pending.values()) {
      clearTimeout(entry.timer)
      entry.reject(error)
    }
    this._pending.clear()
  }

  _onMessage(rawData) {
    if (this._closed) return
    let message
    try {
      const text = typeof rawData === 'string' ? rawData : rawData.toString('utf8')
      message = JSON.parse(text)
    } catch {
      return
    }

    if (message.id != null) {
      const entry = this._pending.get(message.id)
      if (!entry) return
      clearTimeout(entry.timer)
      this._pending.delete(message.id)
      if (message.error) {
        const err = new Error(message.error.message || 'CHROME_CDP_ERROR')
        err.cdpCode = message.error.code
        entry.reject(err)
      } else {
        entry.resolve(message.result ?? {})
      }
      return
    }

    const { method, params = {}, sessionId = null } = message
    if (!method) return

    if (method === 'Page.javascriptDialogOpening') {
      this._pendingDialog = { ...params }
      for (const [id, entry] of [...this._pending.entries()]) {
        if (isDialogSafeMethod(entry.method)) continue
        clearTimeout(entry.timer)
        this._pending.delete(id)
        entry.reject(new CdpDialogOpenedError(entry.method, this._pendingDialog))
      }
    } else if (method === 'Page.javascriptDialogClosed') {
      this._pendingDialog = null
    } else if (method === 'Target.attachedToTarget') {
      if (params.sessionId && params.sessionId !== this.sessionId && params.targetInfo?.type === 'iframe') {
        this._childSessions.set(params.sessionId, {
          sessionId: params.sessionId,
          targetId: params.targetInfo?.targetId ?? null,
          targetInfo: params.targetInfo ?? null,
        })
      }
    } else if (method === 'Target.detachedFromTarget') {
      if (params.sessionId) this._childSessions.delete(params.sessionId)
      if (params.targetId) {
        for (const [sid, child] of [...this._childSessions.entries()]) {
          if (child.targetId === params.targetId) this._childSessions.delete(sid)
        }
      }
    } else if (method === 'Target.targetDestroyed') {
      if (params.targetId) {
        for (const [sid, child] of [...this._childSessions.entries()]) {
          if (child.targetId === params.targetId) this._childSessions.delete(sid)
        }
      }
    }

    const handlers = this._listeners.get(method)
    if (handlers) {
      const event = { method, params, sessionId }
      for (const handler of [...handlers]) {
        try { handler(event) } catch { /* Listener errors must not disrupt CDP dispatch. */ }
      }
    }
  }
}
