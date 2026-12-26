import assert from 'node:assert/strict'
import { EventEmitter } from 'node:events'
import { test } from 'node:test'
import { DirectCdpSession } from './cdp-session.mjs'
import { Session, parseArgs } from './driver.mjs'
import { operationFailureCode } from './operation-receipts.mjs'
import { captureSnapshot, resolveRefPoint } from './page-snapshot.mjs'

function makeFakeDirectSession({ targetId = 'T1', sessionId = 'S_MAIN', handler }) {
  const socket = new EventEmitter()
  const sent = []
  socket.closed = false
  socket.send = raw => {
    const msg = JSON.parse(raw)
    sent.push(msg)
    queueMicrotask(() => {
      if (socket.closed) return
      const res = handler(msg, socket)
      if (res !== undefined) socket.emit('message', JSON.stringify(res))
    })
  }
  socket.close = () => {
    if (socket.closed) return
    socket.closed = true
    socket.emit('close')
  }
  const direct = new DirectCdpSession(socket, { targetId, sessionId, timeoutMs: 5000 })
  return { direct, socket, sent }
}

test('parseArgs preserves --viewport value for screenshot instead of treating it as boolean', () => {
  const parsed = parseArgs(['screenshot', 'out.png', '--viewport', '1280x800', '--interactive'])
  assert.equal(parsed.verb, 'screenshot')
  assert.deepEqual(parsed.pos, ['out.png'])
  assert.equal(parsed.flags.viewport, '1280x800')
  assert.equal(parsed.flags.interactive, true)
})

test('captureSnapshot does not recurse infinitely when an OOPIF contains a same-process child iframe', async () => {
  const session = {
    sessionId: 'S_MAIN',
    async frameSessions() {
      return [
        { frameId: 'F_MAIN', parentFrameId: null, sessionId: 'S_MAIN', isOopif: false },
        { frameId: 'F_OOPIF', parentFrameId: 'F_MAIN', sessionId: 'S_OOPIF', isOopif: true },
        { frameId: 'F_OOPIF_CHILD', parentFrameId: 'F_OOPIF', sessionId: 'S_OOPIF', isOopif: false },
      ]
    },
    async send(method, params, { sessionId } = {}) {
      if (method === 'Accessibility.enable') return {}
      if (method === 'Accessibility.getFullAXTree') {
        if (sessionId === 'S_MAIN') {
          return {
            nodes: [
              { nodeId: '1', role: { value: 'RootWebArea' }, childIds: ['2'] },
              { nodeId: '2', role: { value: 'Iframe' }, name: { value: 'F_OOPIF' }, childIds: [] },
            ],
          }
        }
        return {
          nodes: [
            { nodeId: '10', role: { value: 'RootWebArea' }, childIds: ['11', '12'] },
            { nodeId: '11', role: { value: 'Iframe' }, name: { value: 'F_OOPIF_CHILD' }, childIds: [] },
            { nodeId: '12', role: { value: 'button' }, name: { value: 'Pay Now' }, backendDOMNodeId: 77, childIds: [] },
          ],
        }
      }
      return {}
    },
  }

  const snap = await captureSnapshot(session)
  assert.match(snap.content, /button "Pay Now" \[ref=1\]/)
  assert.equal(snap.refs.size, 1)
  assert.equal(snap.refs.get(1).sessionId, 'S_OOPIF')
})

test('resolveRefPoint translates OOPIF coordinates to root viewport and maps CDP errors to stable codes', async () => {
  const session = {
    sessionId: 'S_MAIN',
    async frameSessions() {
      return [
        { frameId: 'F_MAIN', parentFrameId: null, sessionId: 'S_MAIN', isOopif: false },
        { frameId: 'F_OOPIF', parentFrameId: 'F_MAIN', sessionId: 'S_OOPIF', isOopif: true },
      ]
    },
    async send(method, params, { sessionId } = {}) {
      if (method === 'DOM.resolveNode' && params.backendNodeId === 999) {
        throw new Error('No node with given id found')
      }
      if (method === 'DOM.resolveNode' && params.backendNodeId === 888) {
        return { object: { objectId: 'obj-hidden' } }
      }
      if (method === 'DOM.getBoxModel' && params.objectId === 'obj-hidden') {
        throw new Error('Could not compute box model')
      }
      if (method === 'DOM.resolveNode' && sessionId === 'S_OOPIF' && params.backendNodeId === 42) {
        return { object: { objectId: 'obj-btn' } }
      }
      if (method === 'DOM.getBoxModel' && sessionId === 'S_OOPIF' && params.objectId === 'obj-btn') {
        return { model: { content: [10, 20, 30, 20, 30, 40, 10, 40] } } // local center (20, 30)
      }
      if (method === 'DOM.getFrameOwner' && sessionId === 'S_MAIN' && params.frameId === 'F_OOPIF') {
        return { backendNodeId: 500 }
      }
      if (method === 'DOM.getBoxModel' && sessionId === 'S_MAIN' && params.backendNodeId === 500) {
        return { model: { content: [100, 200, 400, 200, 400, 500, 100, 500] } } // iframe top-left (100, 200)
      }
      return {}
    },
  }

  const point = await resolveRefPoint(session, {
    frameId: 'F_OOPIF',
    sessionId: 'S_OOPIF',
    isOopif: true,
    backendNodeId: 42,
  })
  assert.equal(point.x, 120)
  assert.equal(point.y, 230)
  assert.equal(point.dispatchSessionId, 'S_MAIN')

  await assert.rejects(
    () => resolveRefPoint(session, { frameId: 'F_MAIN', sessionId: 'S_MAIN', isOopif: false, backendNodeId: 999 }),
    /CHROME_REF_STALE/,
  )
  await assert.rejects(
    () => resolveRefPoint(session, { frameId: 'F_MAIN', sessionId: 'S_MAIN', isOopif: false, backendNodeId: 888 }),
    /CHROME_REF_NOT_VISIBLE/,
  )
})

test('Session direct routing handles snapshot -> click @1, bringToFront, dialog, nav invalidation, and allowlist', async () => {
  const prevEnv = process.env.ROAMI_CHROME_DIRECT_VERBS
  process.env.ROAMI_CHROME_DIRECT_VERBS = 'observe,click,goto'
  try {
    const { direct, socket, sent } = makeFakeDirectSession({
      handler(msg) {
        if (msg.method === 'Page.getFrameTree') {
          return { id: msg.id, result: { frameTree: { frame: { id: 'F_MAIN', url: 'https://example.com/' }, childFrames: [] } } }
        }
        if (msg.method === 'Target.getTargets') {
          return { id: msg.id, result: { targetInfos: [{ targetId: 'T1', type: 'page', url: 'https://example.com/' }] } }
        }
        if (msg.method === 'Accessibility.getFullAXTree') {
          return {
            id: msg.id,
            result: {
              nodes: [
                { nodeId: '1', role: { value: 'RootWebArea' }, childIds: ['2'] },
                { nodeId: '2', role: { value: 'button' }, name: { value: 'Continue' }, backendDOMNodeId: 17, childIds: [] },
              ],
            },
          }
        }
        if (msg.method === 'DOM.resolveNode') return { id: msg.id, result: { object: { objectId: 'obj-17' } } }
        if (msg.method === 'DOM.getBoxModel') return { id: msg.id, result: { model: { content: [10, 10, 50, 10, 50, 30, 10, 30] } } }
        return { id: msg.id, result: {} }
      },
    })

    const control = {
      async request(method) {
        if (method === 'Target.getTargets') return { targetInfos: [{ targetId: 'T1', type: 'page', url: 'https://example.com/', title: 'Ex' }] }
        return {}
      },
      close() {},
    }

    const session = new Session({
      discover: async () => ({ id: 'browser-1', websocketUrl: 'ws://127.0.0.1:9222/devtools/browser/browser-1' }),
      control: async () => control,
      connectDirect: async () => direct,
    })

    // Allowlist allows CSS selectors when explicitly enabled, while keeping Playwright-only selectors on Playwright.
    assert.equal(session.shouldUseDirect('click', ['#css']), true)
    assert.equal(session.shouldUseDirect('click', ['text=Submit']), false)
    assert.equal(session.shouldUseDirect('goto', ['https://example.com']), true)
    assert.equal(session.shouldUseDirect('click', ['@1']), true)
    assert.equal(session.shouldUseDirect('fill', ['@1', 'hello']), true)
    assert.equal(session.shouldUseDirect('snapshot', []), true)
    assert.equal(session.shouldUseDirect('batch', []), true)

    const snapLines = []
    await session.run('snapshot', { target: 'T1' }, [], 5000, { log: x => snapLines.push(x) }, '')
    assert.equal(snapLines.length, 1)
    assert.equal(snapLines[0].refCount, 1)
    assert.ok(sent.some(m => m.method === 'Page.bringToFront'))

    // Invalid expected-scene fails with CHROME_SCENE_INVALID before observing.
    await assert.rejects(
      () => session.run('click', { target: 'T1', 'expected-scene': 'not-a-sha256' }, ['@1'], 5000, { log: () => {} }, ''),
      /CHROME_SCENE_INVALID/,
    )

    const clickLines = []
    await session.run('click', { target: 'T1' }, ['@1'], 5000, { log: x => clickLines.push(x) }, '')
    assert.deepEqual(clickLines, ['ok'])
    assert.ok(sent.some(m => m.method === 'Input.dispatchMouseEvent' && m.params.type === 'mousePressed' && m.params.x === 30 && m.params.y === 20))

    // Main-frame navigation invalidates cached @refs.
    socket.emit('message', JSON.stringify({ method: 'Page.frameNavigated', params: { frame: { id: 'F_MAIN' } }, sessionId: 'S_MAIN' }))
    await assert.rejects(
      () => session.run('click', { target: 'T1' }, ['@1'], 5000, { log: () => {} }, ''),
      /CHROME_REF_STALE/,
    )

    // Dialog verb routes directly without Playwright.
    const dialogLines = []
    await session.run('dialog', { target: 'T1' }, ['dismiss'], 5000, { log: x => dialogLines.push(x) }, '')
    assert.deepEqual(dialogLines, ['ok'])
    assert.ok(sent.some(m => m.method === 'Page.handleJavaScriptDialog' && m.params.accept === false))

    await session.close()
  } finally {
    if (prevEnv === undefined) delete process.env.ROAMI_CHROME_DIRECT_VERBS
    else process.env.ROAMI_CHROME_DIRECT_VERBS = prevEnv
  }
})

test('operationFailureCode recognizes direct CDP pre-execution failure codes', () => {
  assert.equal(operationFailureCode('CHROME_REF_STALE'), 'CHROME_REF_STALE')
  assert.equal(operationFailureCode('CHROME_REF_NOT_VISIBLE'), 'CHROME_REF_NOT_VISIBLE')
  assert.equal(operationFailureCode('CHROME_SCENE_INVALID'), 'CHROME_SCENE_INVALID')
  assert.equal(operationFailureCode('CHROME_USER_IN_CONTROL'), 'CHROME_USER_IN_CONTROL')
  assert.equal(operationFailureCode('CHROME_USER_IN_CONTROL:captcha_challenge'), 'CHROME_USER_IN_CONTROL:captcha_challenge')
})

test('Session batch verb executes declarative multi-step JSON via stdin without node:vm', async () => {
  const { direct, sent } = makeFakeDirectSession({
    handler(msg) {
      if (msg.method === 'Page.getFrameTree') {
        return { id: msg.id, result: { frameTree: { frame: { id: 'F_MAIN', url: 'https://example.com/form' }, childFrames: [] } } }
      }
      if (msg.method === 'Target.getTargets') {
        return { id: msg.id, result: { targetInfos: [{ targetId: 'T1', type: 'page', url: 'https://example.com/form' }] } }
      }
      if (msg.method === 'Accessibility.getFullAXTree') {
        return {
          id: msg.id,
          result: {
            nodes: [
              { nodeId: '1', role: { value: 'RootWebArea' }, childIds: ['2', '3'] },
              { nodeId: '2', role: { value: 'textbox' }, name: { value: 'Query' }, backendDOMNodeId: 21, childIds: [] },
              { nodeId: '3', role: { value: 'button' }, name: { value: 'Search' }, backendDOMNodeId: 22, childIds: [] },
            ],
          },
        }
      }
      if (msg.method === 'DOM.resolveNode') return { id: msg.id, result: { object: { objectId: `obj-${msg.params.backendNodeId}` } } }
      if (msg.method === 'DOM.getBoxModel') return { id: msg.id, result: { model: { content: [10, 10, 50, 10, 50, 30, 10, 30] } } }
      if (msg.method === 'Runtime.callFunctionOn') return { id: msg.id, result: { result: { type: 'object', value: { ok: true } } } }
      if (msg.method === 'Runtime.evaluate' && msg.params?.expression === 'location.href') {
        return { id: msg.id, result: { result: { type: 'string', value: 'https://example.com/results' } } }
      }
      return { id: msg.id, result: {} }
    },
  })

  const control = {
    async request(method) {
      if (method === 'Target.getTargets') return { targetInfos: [{ targetId: 'T1', type: 'page', url: 'https://example.com/form', title: 'Form' }] }
      return {}
    },
    close() {},
  }

  const session = new Session({
    discover: async () => ({ id: 'browser-1', websocketUrl: 'ws://127.0.0.1:9222/devtools/browser/browser-1' }),
    control: async () => control,
    connectDirect: async () => direct,
  })

  const stepsJson = JSON.stringify([
    { op: 'snapshot', interactive: true, as: 'initial' },
    { op: 'fill', target: '@1', value: 'roami' },
    { op: 'click', target: '@2' },
    { op: 'url', as: 'finalUrl' },
  ])

  const out = []
  await session.run('batch', { target: 'T1' }, [], 15000, { log: x => out.push(x) }, '', stepsJson)
  assert.equal(out.length, 1)
  assert.equal(out[0].ok, true)
  assert.equal(out[0].completedSteps, 4)
  assert.equal(out[0].results[0].as, 'initial')
  assert.equal(out[0].results[0].result.refCount, 2)
  assert.equal(out[0].results[3].as, 'finalUrl')
  assert.equal(out[0].results[3].result, 'https://example.com/results')
  assert.ok(sent.some(m => m.method === 'Runtime.callFunctionOn'))
  assert.ok(sent.some(m => m.method === 'Input.dispatchMouseEvent' && m.params.type === 'mousePressed'))

  await assert.rejects(
    () => session.run('batch', { target: 'T1' }, [], 5000, { log: () => {} }, '', '[{"op":"eval","code":"1+1"}]'),
    /CHROME_BATCH_INVALID/,
  )

  // Handoff and takeover verbs validate reason and return structured control state.
  const handoffOut = []
  await session.run('handoff', { target: 'T1', reason: 'captcha_challenge' }, [], 5000, { log: x => handoffOut.push(x) }, '')
  assert.deepEqual(handoffOut, [{ ok: true, targetId: 'T1', controlState: 'user_in_control', controlReason: 'captcha_challenge' }])

  await assert.rejects(
    () => session.run('handoff', { target: 'T1', reason: 'invalid_reason' }, [], 5000, { log: () => {} }, ''),
    /INVALID_BROWSER_TAB_METADATA/,
  )

  const takeoverOut = []
  await session.run('takeover', { target: 'T1' }, [], 5000, { log: x => takeoverOut.push(x) }, '')
  assert.deepEqual(takeoverOut, [{ ok: true, targetId: 'T1', controlState: 'agent', controlReason: '' }])

  await session.close()
})

test('Session reports activity for read verbs and updates navigated url/title on goto finish', async () => {
  const events = []
  const { direct } = makeFakeDirectSession({
    handler(msg) {
      if (msg.method === 'Runtime.evaluate' && msg.params?.expression === '({ url: location.href, title: document.title })') {
        return { id: msg.id, result: { result: { type: 'object', value: { url: 'https://example.com/after', title: 'After Title' } } } }
      }
      if (msg.method === 'Runtime.evaluate' && msg.params?.expression === 'location.href') {
        return { id: msg.id, result: { result: { type: 'string', value: 'https://example.com/after' } } }
      }
      if (msg.method === 'Runtime.evaluate' && msg.params?.expression === 'document.title') {
        return { id: msg.id, result: { result: { type: 'string', value: 'After Title' } } }
      }
      if (msg.method === 'Runtime.evaluate' && msg.params?.expression === 'document.readyState') {
        return { id: msg.id, result: { result: { type: 'string', value: 'complete' } } }
      }
      if (msg.method === 'Page.navigate') {
        return { id: msg.id, result: { frameId: 'F1' } }
      }
      return { id: msg.id, result: {} }
    },
  })

  const control = {
    async request(method) {
      if (method === 'Target.getTargets') return { targetInfos: [{ targetId: 'T1', type: 'page', url: 'https://example.com/before', title: 'Before Title' }] }
      return {}
    },
    close() {},
  }

  const session = new Session({
    discover: async () => ({ id: 'browser-1', websocketUrl: 'ws://127.0.0.1:9222/devtools/browser/browser-1' }),
    control: async () => control,
    connectDirect: async () => direct,
    catalog: async (ev) => {
      events.push(ev)
      return { entries: {}, policies: { agent: { maxTabs: 20 }, human: { maxTabs: 0 } } }
    },
  })

  await session.run('url', { target: 'T1' }, [], 5000, { log: () => {} }, '2026-1226-1005-w06u')
  const urlStart = events.find(e => e.action === 'start')
  assert.equal(urlStart.sessionId, '2026-1226-1005-w06u')
  assert.equal(urlStart.actionSummary, 'url')

  events.length = 0
  await session.run('goto', { target: 'T1', waitUntil: 'none' }, ['https://example.com/after'], 5000, { log: () => {} }, '2026-1226-1005-w06u')
  const gotoFinish = events.find(e => e.action === 'finish')
  assert.equal(gotoFinish.sessionId, '2026-1226-1005-w06u')
  assert.equal(gotoFinish.url, 'https://example.com/after')
  assert.equal(gotoFinish.title, 'After Title')

  await session.close()
})
