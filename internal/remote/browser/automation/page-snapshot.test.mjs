import test from 'node:test'
import assert from 'node:assert/strict'

import {
  pruneAxTree,
  captureSnapshot,
  RefRegistry,
  resolveRefPoint,
} from './page-snapshot.mjs'

function axNode(nodeId, role, {
  name = '',
  value,
  ignored = false,
  childIds = [],
  parentId,
  backendDOMNodeId,
  frameId,
  properties,
} = {}) {
  const node = {
    nodeId: String(nodeId),
    ignored,
    role: { type: 'role', value: role },
    name: { type: 'computedString', value: name },
    childIds: childIds.map(String),
  }
  if (value !== undefined) node.value = { type: 'string', value }
  if (parentId !== undefined) node.parentId = String(parentId)
  if (backendDOMNodeId !== undefined) node.backendDOMNodeId = backendDOMNodeId
  if (frameId !== undefined) node.frameId = frameId
  if (properties !== undefined) node.properties = properties
  return node
}

test('pruneAxTree drops ignored nodes, whitespace/NBSP/zero-width text, and lifts valid children', () => {
  const nodes = [
    axNode('root', 'RootWebArea', { name: 'Page', childIds: ['ig', 't1', 't2', 't3', 't4'] }),
    axNode('ig', 'generic', { ignored: true, childIds: ['btn'] }),
    axNode('btn', 'button', { name: 'Save', backendDOMNodeId: 10 }),
    axNode('t1', 'StaticText', { name: '   \n\t  ' }),
    axNode('t2', 'StaticText', { name: '\u00a0\u00a0' }),
    axNode('t3', 'StaticText', { name: '\u200b\u200c\u200d\ufeff' }),
    axNode('t4', 'StaticText', { name: ' \u200bHello\u00a0World\ufeff ' }),
  ]

  const tree = pruneAxTree(nodes)
  assert.equal(tree.length, 1)
  assert.equal(tree[0].role, 'RootWebArea')
  assert.equal(tree[0].children.length, 2)
  assert.equal(tree[0].children[0].role, 'button')
  assert.equal(tree[0].children[0].name, 'Save')
  assert.equal(tree[0].children[1].role, 'StaticText')
  assert.equal(tree[0].children[1].name, 'Hello World')
})

test('pruneAxTree removes empty unnamed containers, collapses single-child containers, and keeps multi-child grouping', () => {
  const nodes = [
    axNode('root', 'RootWebArea', { name: 'App', childIds: ['emptyGen', 'singleChain', 'multiGen', 'namedGen'] }),
    // Empty after dropping NBSP text
    axNode('emptyGen', 'generic', { childIds: ['nbsp'] }),
    axNode('nbsp', 'StaticText', { name: '\u00a0' }),
    // Nested unnamed single-child containers collapse to the leaf button
    axNode('singleChain', 'none', { childIds: ['innerContainer'] }),
    axNode('innerContainer', 'container', { childIds: ['onlyBtn'] }),
    axNode('onlyBtn', 'button', { name: 'Only', backendDOMNodeId: 21 }),
    // Multi-child unnamed container preserved for grouping
    axNode('multiGen', 'generic', { childIds: ['b1', 'b2'] }),
    axNode('b1', 'button', { name: 'OK', backendDOMNodeId: 22 }),
    axNode('b2', 'button', { name: 'Cancel', backendDOMNodeId: 23 }),
    // Named generic container preserved even when empty
    axNode('namedGen', 'generic', { name: 'StatusRegion' }),
  ]

  const tree = pruneAxTree(nodes)
  assert.equal(tree.length, 1)
  const children = tree[0].children
  assert.equal(children.length, 3)

  assert.equal(children[0].role, 'button')
  assert.equal(children[0].name, 'Only')

  assert.equal(children[1].role, 'generic')
  assert.equal(children[1].children.length, 2)
  assert.deepEqual(children[1].children.map(c => c.name), ['OK', 'Cancel'])

  assert.equal(children[2].role, 'generic')
  assert.equal(children[2].name, 'StatusRegion')
})

test('pruneAxTree preserves all semantic roles even when unnamed and childless', () => {
  const semanticRoles = [
    'iframe', 'Iframe', 'image', 'img', 'canvas', 'svg',
    'listitem', 'cell', 'row', 'heading', 'link', 'button',
    'textbox', 'checkbox', 'radio', 'combobox', 'listbox',
    'menuitem', 'tab', 'switch', 'slider', 'searchbox', 'spinbutton', 'option',
  ]
  const nodes = [
    axNode('root', 'RootWebArea', { name: 'Semantics', childIds: semanticRoles.map((_, i) => `s${i}`) }),
    ...semanticRoles.map((role, i) => axNode(`s${i}`, role)),
  ]

  const tree = pruneAxTree(nodes)
  assert.equal(tree[0].children.length, semanticRoles.length)
  assert.deepEqual(tree[0].children.map(n => n.role), semanticRoles)
})

test('pruneAxTree interactiveOnly keeps only interactive nodes and iframe boundaries', () => {
  const nodes = [
    axNode('root', 'RootWebArea', { name: 'Form', childIds: ['h1', 'img1', 'wrap', 'frame1'] }),
    axNode('h1', 'heading', { name: 'Title', childIds: ['hText', 'hLink'] }),
    axNode('hText', 'StaticText', { name: 'Title' }),
    axNode('hLink', 'link', { name: 'Help', backendDOMNodeId: 1 }),
    axNode('img1', 'image', { name: 'Logo' }),
    axNode('wrap', 'generic', { childIds: ['txt', 'input1'] }),
    axNode('txt', 'StaticText', { name: 'Email' }),
    axNode('input1', 'textbox', { name: 'Email', backendDOMNodeId: 2 }),
    axNode('frame1', 'Iframe', { name: 'Payment', childIds: ['fRoot'] }),
    axNode('fRoot', 'RootWebArea', { name: 'Pay', childIds: ['fText', 'fBtn'] }),
    axNode('fText', 'StaticText', { name: 'Total' }),
    axNode('fBtn', 'button', { name: 'Pay Now', backendDOMNodeId: 3 }),
  ]

  const tree = pruneAxTree(nodes, { interactiveOnly: true })
  assert.equal(tree.length, 3)
  assert.equal(tree[0].role, 'link')
  assert.equal(tree[0].name, 'Help')
  assert.equal(tree[1].role, 'textbox')
  assert.equal(tree[1].name, 'Email')
  assert.equal(tree[2].role, 'Iframe')
  assert.equal(tree[2].name, 'Payment')
  assert.equal(tree[2].children.length, 1)
  assert.equal(tree[2].children[0].role, 'button')
  assert.equal(tree[2].children[0].name, 'Pay Now')
})

test('captureSnapshot handles main frame, same-origin iframe, and OOPIF with repeated backendDOMNodeId', async () => {
  const calls = []
  const session = {
    sessionId: 'sess-main',
    async frameSessions() {
      return [
        { frameId: 'frame-main', parentFrameId: null, sessionId: 'sess-main', isOopif: false },
        { frameId: 'frame-same', parentFrameId: 'frame-main', sessionId: 'sess-main', isOopif: false },
        { frameId: 'frame-oopif', parentFrameId: 'frame-main', sessionId: 'sess-oopif', isOopif: true },
        { frameId: 'frame-orphan', parentFrameId: 'frame-main', sessionId: 'sess-orphan', isOopif: true },
      ]
    },
    async send(method, params, opts) {
      calls.push({ method, sessionId: opts?.sessionId })
      if (method === 'Accessibility.enable') return {}
      if (method === 'Accessibility.getFullAXTree') {
        if (opts.sessionId === 'sess-main') {
          return {
            nodes: [
              axNode('m-root', 'RootWebArea', {
                name: 'MainPage',
                frameId: 'frame-main',
                childIds: ['m-btn', 'same-iframe', 'oopif-iframe'],
              }),
              axNode('m-btn', 'button', { name: 'Main Submit', backendDOMNodeId: 100 }),
              axNode('same-iframe', 'Iframe', {
                name: 'SameOrigin',
                childIds: ['s-root'],
              }),
              axNode('s-root', 'RootWebArea', {
                name: 'SameFrame',
                frameId: 'frame-same',
                childIds: ['s-btn'],
              }),
              // Repeated backendDOMNodeId: 100 inside same-origin iframe
              axNode('s-btn', 'button', { name: 'Same Submit', backendDOMNodeId: 100 }),
              // Empty Iframe placeholder for cross-origin OOPIF
              axNode('oopif-iframe', 'Iframe', { name: 'CrossOrigin', frameId: 'frame-oopif' }),
            ],
          }
        }
        if (opts.sessionId === 'sess-oopif') {
          return {
            nodes: [
              axNode('o-root', 'RootWebArea', {
                name: 'OopifFrame',
                frameId: 'frame-oopif',
                childIds: ['o-btn'],
              }),
              // Repeated backendDOMNodeId: 100 inside cross-origin OOPIF
              axNode('o-btn', 'button', { name: 'OOPIF Submit', backendDOMNodeId: 100 }),
            ],
          }
        }
        if (opts.sessionId === 'sess-orphan') {
          return {
            nodes: [
              axNode('x-root', 'RootWebArea', {
                name: 'OrphanFrame',
                frameId: 'frame-orphan',
                childIds: ['x-input'],
              }),
              axNode('x-input', 'textbox', { name: 'OTP', backendDOMNodeId: 100 }),
            ],
          }
        }
      }
      throw new Error(`Unexpected CDP call: ${method}`)
    },
  }

  const snap = await captureSnapshot(session)

  // Should query getFullAXTree once per unique sessionId (3 unique sessions, not 4)
  const treeCalls = calls.filter(c => c.method === 'Accessibility.getFullAXTree')
  assert.deepEqual(
    treeCalls.map(c => c.sessionId).sort(),
    ['sess-main', 'sess-oopif', 'sess-orphan'],
  )

  assert.equal(snap.truncated, false)
  assert.equal(typeof snap.epoch, 'number')
  assert.equal(snap.refs.size, 4)

  const ref1 = snap.refs.get(1)
  const ref2 = snap.refs.get(2)
  const ref3 = snap.refs.get(3)
  const ref4 = snap.refs.get(4)

  assert.deepEqual(ref1, {
    refId: 1,
    backendNodeId: 100,
    frameId: 'frame-main',
    sessionId: 'sess-main',
    isOopif: false,
    role: 'button',
    name: 'Main Submit',
  })
  assert.deepEqual(ref2, {
    refId: 2,
    backendNodeId: 100,
    frameId: 'frame-same',
    sessionId: 'sess-main',
    isOopif: false,
    role: 'button',
    name: 'Same Submit',
  })
  assert.deepEqual(ref3, {
    refId: 3,
    backendNodeId: 100,
    frameId: 'frame-oopif',
    sessionId: 'sess-oopif',
    isOopif: true,
    role: 'button',
    name: 'OOPIF Submit',
  })
  assert.deepEqual(ref4, {
    refId: 4,
    backendNodeId: 100,
    frameId: 'frame-orphan',
    sessionId: 'sess-orphan',
    isOopif: true,
    role: 'textbox',
    name: 'OTP',
  })

  // Formatted content includes refs and synthetic header for unmounted orphan frame
  assert.match(snap.content, /button "Main Submit" \[ref=1\]/)
  assert.match(snap.content, /button "Same Submit" \[ref=2\]/)
  assert.match(snap.content, /button "OOPIF Submit" \[ref=3\]/)
  assert.match(snap.content, /\[iframe frameId=frame-orphan\]/)
  assert.match(snap.content, /textbox "OTP" \[ref=4\]/)
})

test('captureSnapshot truncates cleanly at maxChars and works without frameSessions()', async () => {
  const buttons = Array.from({ length: 30 }, (_, i) =>
    axNode(`b${i}`, 'button', { name: `Action Button Number ${i + 1}`, backendDOMNodeId: i + 1 }),
  )
  const session = {
    sessionId: 'sess-only',
    async send(method) {
      if (method === 'Accessibility.enable') return {}
      if (method === 'Accessibility.getFullAXTree') {
        return {
          nodes: [
            axNode('root', 'RootWebArea', { name: 'LongPage', childIds: buttons.map(b => b.nodeId) }),
            ...buttons,
          ],
        }
      }
      throw new Error(`Unexpected method ${method}`)
    },
  }

  const snap = await captureSnapshot(session, { maxChars: 120 })
  assert.equal(snap.truncated, true)
  assert.ok(snap.content.length <= 120, `expected <= 120 chars, got ${snap.content.length}`)
  assert.ok(snap.content.endsWith('...[truncated]'))
  assert.equal(snap.refs.size, 30)
  assert.equal(snap.refs.get(1).frameId, 'main')
  assert.equal(snap.refs.get(1).sessionId, 'sess-only')
})

test('RefRegistry supports @N and N lookup, 2-epoch retention, eviction, and invalidation', () => {
  const registry = new RefRegistry()
  const key = 'browser-1:target-1'

  const makeEntry = (refId, name) => ({
    refId,
    backendNodeId: refId * 10,
    frameId: 'main',
    sessionId: 'sess-1',
    isOopif: false,
    role: 'button',
    name,
  })

  const snap1 = { epoch: 1, refs: new Map([[1, makeEntry(1, 'E1-Btn1')], [12, makeEntry(12, 'E1-Btn12')]]) }
  const snap2 = { epoch: 2, refs: new Map([[12, makeEntry(12, 'E2-Btn12')], [2, makeEntry(2, 'E2-Btn2')]]) }
  const snap3 = { epoch: 3, refs: new Map([[3, makeEntry(3, 'E3-Btn3')]]) }

  registry.set(key, snap1)
  assert.equal(registry.resolve(key, '@12').name, 'E1-Btn12')
  assert.equal(registry.resolve(key, 12).name, 'E1-Btn12')

  // Second epoch: latest takes precedence for @12, previous epoch still resolves @1
  registry.set(key, snap2)
  assert.equal(registry.resolve(key, '@12').name, 'E2-Btn12')
  assert.equal(registry.resolve(key, 1).name, 'E1-Btn1')
  assert.equal(registry.resolve(key, '@2').name, 'E2-Btn2')

  // Third epoch evicts epoch 1: @1 is now stale, @2 (epoch 2) and @3 (epoch 3) remain valid
  registry.set(key, snap3)
  assert.throws(() => registry.resolve(key, '@1'), /CHROME_REF_STALE/)
  assert.equal(registry.resolve(key, 2).name, 'E2-Btn2')
  assert.equal(registry.resolve(key, '@3').name, 'E3-Btn3')

  // Missing / malformed refs throw CHROME_REF_STALE
  assert.throws(() => registry.resolve(key, '@999'), /CHROME_REF_STALE/)
  assert.throws(() => registry.resolve(key, 'not-a-ref'), /CHROME_REF_STALE/)
  assert.throws(() => registry.resolve('other-key', '@3'), /CHROME_REF_STALE/)

  // Invalidate clears all epochs for key
  registry.invalidate(key)
  assert.throws(() => registry.resolve(key, '@3'), /CHROME_REF_STALE/)
})

test('resolveRefPoint resolves node, scrolls, computes box center, and releases object', async () => {
  const calls = []
  const session = {
    sessionId: 'sess-main',
    async send(method, params, opts) {
      calls.push({ method, params, sessionId: opts?.sessionId })
      if (method === 'DOM.resolveNode') return { object: { objectId: 'obj-42' } }
      if (method === 'DOM.scrollIntoViewIfNeeded') return {}
      if (method === 'DOM.getBoxModel') {
        return { model: { content: [100, 200, 140, 200, 140, 220, 100, 220] } }
      }
      if (method === 'Runtime.releaseObject') return {}
      throw new Error(`Unexpected method: ${method}`)
    },
  }

  const refEntry = {
    refId: 5,
    backendNodeId: 777,
    frameId: 'frame-oopif',
    sessionId: 'sess-oopif',
    isOopif: true,
    role: 'button',
    name: 'Submit',
  }

  const point = await resolveRefPoint(session, refEntry, { timeoutMs: 3000 })
  assert.deepEqual(point, {
    x: 120,
    y: 210,
    sessionId: 'sess-oopif',
    dispatchSessionId: 'sess-oopif',
    backendNodeId: 777,
  })
  assert.deepEqual(
    calls.map(c => c.method),
    ['DOM.resolveNode', 'DOM.scrollIntoViewIfNeeded', 'DOM.getBoxModel', 'Runtime.releaseObject'],
  )
  assert.ok(calls.every(c => c.sessionId === 'sess-oopif'))
  assert.deepEqual(calls[0].params, { backendNodeId: 777 })
  assert.deepEqual(calls[3].params, { objectId: 'obj-42' })
})

test('resolveRefPoint always calls Runtime.releaseObject even when DOM.getBoxModel fails', async () => {
  const calls = []
  const session = {
    sessionId: 'sess-main',
    async send(method, params, opts) {
      calls.push({ method, params, sessionId: opts?.sessionId })
      if (method === 'DOM.resolveNode') return { object: { objectId: 'obj-99' } }
      if (method === 'DOM.scrollIntoViewIfNeeded') throw new Error('Node is detached')
      if (method === 'DOM.getBoxModel') throw new Error('Could not compute box model')
      if (method === 'Runtime.releaseObject') return {}
      throw new Error(`Unexpected method: ${method}`)
    },
  }

  const refEntry = {
    refId: 9,
    backendNodeId: 888,
    frameId: 'frame-main',
    sessionId: 'sess-main',
    isOopif: false,
    role: 'button',
    name: 'Hidden',
  }

  await assert.rejects(
    () => resolveRefPoint(session, refEntry),
    /CHROME_REF_NOT_VISIBLE/,
  )
  assert.deepEqual(
    calls.map(c => c.method),
    ['DOM.resolveNode', 'DOM.scrollIntoViewIfNeeded', 'DOM.getBoxModel', 'Runtime.releaseObject'],
  )
  assert.deepEqual(calls[3].params, { objectId: 'obj-99' })
})
