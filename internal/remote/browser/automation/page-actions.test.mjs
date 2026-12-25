import test from 'node:test'
import assert from 'node:assert/strict'

import { RefRegistry } from './page-snapshot.mjs'
import {
  isRefSelector,
  isDirectCssSelector,
  directClick,
  directFill,
  directType,
  directPress,
  directWait,
  directGoto,
} from './page-actions.mjs'

function createMockSession({ sessionId = 'main-sess', onSend, onEvaluate, frames = [] } = {}) {
  const calls = []
  const listeners = new Map()
  const session = {
    sessionId,
    calls,
    listeners,
    on(method, handler) {
      let set = listeners.get(method)
      if (!set) {
        set = new Set()
        listeners.set(method, set)
      }
      set.add(handler)
    },
    off(method, handler) {
      const set = listeners.get(method)
      if (!set) return
      set.delete(handler)
      if (set.size === 0) listeners.delete(method)
    },
    emit(method, params = {}, eventSessionId = sessionId) {
      const set = listeners.get(method)
      if (!set) return
      for (const handler of [...set]) {
        handler({ method, params, sessionId: eventSessionId })
      }
    },
    async send(method, params = {}, options = {}) {
      if (method === 'Runtime.enable' || method === 'Debugger.enable') {
        throw new Error(`FORBIDDEN_CDP_METHOD: ${method}`)
      }
      calls.push({ kind: 'send', method, params, options })
      if (onSend) return onSend(method, params, options, session)
      return {}
    },
    async evaluate(expression, options = {}) {
      calls.push({ kind: 'evaluate', expression, options })
      if (onEvaluate) return onEvaluate(expression, options, session)
      return undefined
    },
    async frameSessions() {
      return frames
    },
  }
  return session
}

function assertNoForbiddenMethods(session) {
  const forbidden = session.calls.filter(
    c => c.kind === 'send' && (c.method === 'Runtime.enable' || c.method === 'Debugger.enable'),
  )
  assert.equal(forbidden.length, 0)
}

function makeRegistry(key, entries) {
  const registry = new RefRegistry()
  const refs = new Map(entries.map(entry => [entry.refId, entry]))
  registry.set(key, { epoch: 1, refs })
  return registry
}

test('isRefSelector recognizes @<digits> and rejects non-refs', () => {
  assert.equal(isRefSelector('@1'), true)
  assert.equal(isRefSelector('@42'), true)
  assert.equal(isRefSelector('  @7  '), true)

  assert.equal(isRefSelector('@'), false)
  assert.equal(isRefSelector('@abc'), false)
  assert.equal(isRefSelector('@1a'), false)
  assert.equal(isRefSelector('1'), false)
  assert.equal(isRefSelector('#submit'), false)
  assert.equal(isRefSelector(''), false)
  assert.equal(isRefSelector(null), false)
  assert.equal(isRefSelector(123), false)
})

test('isDirectCssSelector accepts standard CSS and rejects Playwright-only syntax', () => {
  assert.equal(isDirectCssSelector('button'), true)
  assert.equal(isDirectCssSelector('#login-btn'), true)
  assert.equal(isDirectCssSelector('div.card > ul li:nth-child(2)'), true)
  assert.equal(isDirectCssSelector('input[name="email"][type=\'text\']'), true)
  assert.equal(isDirectCssSelector('a[href*="text=1"]'), true)
  assert.equal(isDirectCssSelector('input[placeholder="a >> b"]'), true)
  assert.equal(isDirectCssSelector('button:has(span.icon)'), true)

  assert.equal(isDirectCssSelector('text=Sign in'), false)
  assert.equal(isDirectCssSelector('role=button[name="Save"]'), false)
  assert.equal(isDirectCssSelector('xpath=//button'), false)
  assert.equal(isDirectCssSelector('//button'), false)
  assert.equal(isDirectCssSelector('div >> button'), false)
  assert.equal(isDirectCssSelector('button:has-text("Save")'), false)
  assert.equal(isDirectCssSelector('button:text("Save")'), false)
  assert.equal(isDirectCssSelector(':nth-match(button, 1)'), false)
  assert.equal(isDirectCssSelector('@12'), false)
  assert.equal(isDirectCssSelector(''), false)
  assert.equal(isDirectCssSelector('   '), false)
  assert.equal(isDirectCssSelector(null), false)
})

test('directClick clicks main-frame @ref at box center and releases objectId', async () => {
  const registry = makeRegistry('tab1', [
    { refId: 3, backendNodeId: 300, frameId: 'main', sessionId: 'main-sess', isOopif: false },
  ])
  const session = createMockSession({
    sessionId: 'main-sess',
    onSend(method) {
      if (method === 'DOM.resolveNode') return { object: { objectId: 'obj-300' } }
      if (method === 'DOM.getBoxModel') return { model: { content: [10, 20, 110, 20, 110, 60, 10, 60] } }
      return {}
    },
  })

  await directClick(session, registry, 'tab1', '@3', { timeoutMs: 2000 })

  const mouseEvents = session.calls.filter(c => c.method === 'Input.dispatchMouseEvent')
  assert.equal(mouseEvents.length, 3)
  assert.deepEqual(mouseEvents.map(e => e.params.type), ['mouseMoved', 'mousePressed', 'mouseReleased'])
  for (const ev of mouseEvents) {
    assert.equal(ev.params.x, 60)
    assert.equal(ev.params.y, 40)
    assert.equal(ev.options.sessionId, 'main-sess')
  }
  assert.ok(session.calls.some(c => c.method === 'Runtime.releaseObject' && c.params.objectId === 'obj-300'))
  assertNoForbiddenMethods(session)
})

test('directClick translates OOPIF @ref coordinates and dispatches on top-level dispatchSessionId', async () => {
  const registry = makeRegistry('tab1', [
    { refId: 5, backendNodeId: 500, frameId: 'oopif-frame', sessionId: 'oopif-sess', isOopif: true },
  ])
  const session = createMockSession({
    sessionId: 'main-sess',
    frames: [
      { frameId: 'main-frame', parentFrameId: null, sessionId: 'main-sess', isOopif: false },
      { frameId: 'oopif-frame', parentFrameId: 'main-frame', sessionId: 'oopif-sess', isOopif: true },
    ],
    onSend(method, params, options) {
      if (method === 'DOM.resolveNode' && options.sessionId === 'oopif-sess') {
        return { object: { objectId: 'obj-500' } }
      }
      if (method === 'DOM.getBoxModel' && options.sessionId === 'oopif-sess') {
        // Local center: (25, 15)
        return { model: { content: [10, 5, 40, 5, 40, 25, 10, 25] } }
      }
      if (method === 'DOM.getFrameOwner' && options.sessionId === 'main-sess') {
        return { backendNodeId: 900 }
      }
      if (method === 'DOM.getBoxModel' && options.sessionId === 'main-sess' && params.backendNodeId === 900) {
        // Iframe origin: (200, 100)
        return { model: { content: [200, 100, 500, 100, 500, 400, 200, 400] } }
      }
      return {}
    },
  })

  await directClick(session, registry, 'tab1', '@5', { timeoutMs: 2000 })

  const mouseEvents = session.calls.filter(c => c.method === 'Input.dispatchMouseEvent')
  assert.equal(mouseEvents.length, 3)
  for (const ev of mouseEvents) {
    assert.equal(ev.options.sessionId, 'main-sess')
    assert.equal(ev.params.x, 225)
    assert.equal(ev.params.y, 115)
  }
  assertNoForbiddenMethods(session)
})

test('directClick with CSS selector auto-waits until visible & enabled then clicks center', async () => {
  let attempt = 0
  const session = createMockSession({
    sessionId: 'main-sess',
    onEvaluate() {
      attempt++
      if (attempt === 1) return { ok: false, reason: 'element not found' }
      if (attempt === 2) return { ok: false, reason: 'element disabled' }
      return { ok: true, x: 145.5, y: 88.5 }
    },
  })

  await directClick(session, null, null, 'button.submit', { timeoutMs: 2000 })

  assert.equal(attempt, 3)
  const mouseEvents = session.calls.filter(c => c.method === 'Input.dispatchMouseEvent')
  assert.deepEqual(mouseEvents.map(e => e.params.type), ['mouseMoved', 'mousePressed', 'mouseReleased'])
  assert.equal(mouseEvents[1].params.x, 145.5)
  assert.equal(mouseEvents[1].params.y, 88.5)
  assert.equal(mouseEvents[1].options.sessionId, 'main-sess')
  assertNoForbiddenMethods(session)
})

test('directClick with CSS selector throws clear timeout error when element stays hidden', async () => {
  const session = createMockSession({
    onEvaluate: () => ({ ok: false, reason: 'element not visible' }),
  })

  await assert.rejects(
    () => directClick(session, null, null, '.hidden-btn', { timeoutMs: 60 }),
    /Timeout after 60ms waiting for click target \.hidden-btn \(element not visible\)/,
  )
})

test('directFill with @ref uses React-safe native setter, dispatches input/change, and always releases objectId', async () => {
  const registry = makeRegistry('tab1', [
    { refId: 2, backendNodeId: 200, frameId: 'f1', sessionId: 'child-sess', isOopif: true },
  ])

  let nativeValue = ''
  let focused = false
  let scrolled = false
  const dispatched = []

  // Simulate React overriding the instance `value` property while prototype holds the real setter.
  class FakeHTMLInputElement {}
  Object.defineProperty(FakeHTMLInputElement.prototype, 'value', {
    configurable: true,
    get() { return nativeValue },
    set(v) { nativeValue = v },
  })
  const fakeInput = Object.create(FakeHTMLInputElement.prototype)
  fakeInput.tagName = 'INPUT'
  fakeInput.disabled = false
  fakeInput.focus = () => { focused = true }
  fakeInput.scrollIntoView = () => { scrolled = true }
  fakeInput.dispatchEvent = ev => { dispatched.push({ type: ev.type, bubbles: ev.bubbles }) }
  Object.defineProperty(fakeInput, 'value', {
    configurable: true,
    get() { return nativeValue },
    set() { throw new Error('Should not call overridden instance setter') },
  })

  const session = createMockSession({
    sessionId: 'main-sess',
    onSend(method, params, options) {
      if (method === 'DOM.resolveNode') {
        assert.equal(options.sessionId, 'child-sess')
        return { object: { objectId: 'obj-200' } }
      }
      if (method === 'Runtime.callFunctionOn') {
        assert.equal(options.sessionId, 'child-sess')
        assert.equal(params.objectId, 'obj-200')
        const fn = new Function(
          'HTMLInputElement',
          'HTMLTextAreaElement',
          'HTMLSelectElement',
          'Event',
          `return (${params.functionDeclaration})`,
        )(
          FakeHTMLInputElement,
          FakeHTMLInputElement,
          FakeHTMLInputElement,
          class FakeEvent {
            constructor(type, init = {}) {
              this.type = type
              this.bubbles = Boolean(init.bubbles)
            }
          },
        )
        const value = fn.call(fakeInput, params.arguments[0].value)
        return { result: { value } }
      }
      return {}
    },
  })

  await directFill(session, registry, 'tab1', '@2', 'hello@example.com', { timeoutMs: 2000 })

  assert.equal(nativeValue, 'hello@example.com')
  assert.equal(focused, true)
  assert.equal(scrolled, true)
  assert.deepEqual(dispatched, [
    { type: 'input', bubbles: true },
    { type: 'change', bubbles: true },
  ])
  const release = session.calls.find(c => c.method === 'Runtime.releaseObject')
  assert.ok(release)
  assert.equal(release.params.objectId, 'obj-200')
  assert.equal(release.options.sessionId, 'child-sess')
  assertNoForbiddenMethods(session)
})

test('directFill with @ref releases objectId even when Runtime.callFunctionOn fails', async () => {
  const registry = makeRegistry('tab1', [
    { refId: 9, backendNodeId: 900, frameId: 'main', sessionId: 'main-sess', isOopif: false },
  ])
  const session = createMockSession({
    onSend(method) {
      if (method === 'DOM.resolveNode') return { object: { objectId: 'obj-900' } }
      if (method === 'Runtime.callFunctionOn') throw new Error('execution context destroyed')
      return {}
    },
  })

  await assert.rejects(
    () => directFill(session, registry, 'tab1', '@9', 'abc', { timeoutMs: 1000 }),
    /execution context destroyed/,
  )
  assert.ok(session.calls.some(c => c.method === 'Runtime.releaseObject' && c.params.objectId === 'obj-900'))
})

test('directFill supports <select> and [contenteditable] via Runtime.callFunctionOn', async () => {
  const registry = makeRegistry('tab1', [
    { refId: 10, backendNodeId: 1000, frameId: 'main', sessionId: 'main-sess', isOopif: false },
    { refId: 11, backendNodeId: 1100, frameId: 'main', sessionId: 'main-sess', isOopif: false },
  ])

  let selectVal = ''
  const selectEvents = []
  class FakeSelect {}
  Object.defineProperty(FakeSelect.prototype, 'value', {
    configurable: true,
    get() { return selectVal },
    set(v) { selectVal = v },
  })
  const fakeSelect = Object.create(FakeSelect.prototype)
  fakeSelect.tagName = 'SELECT'
  fakeSelect.focus = () => {}
  fakeSelect.dispatchEvent = ev => selectEvents.push(ev.type)

  const editableEvents = []
  const fakeEditable = {
    tagName: 'DIV',
    isContentEditable: true,
    textContent: '',
    focus() {},
    dispatchEvent(ev) { editableEvents.push({ type: ev.type, bubbles: ev.bubbles }) },
  }

  let currentEl = fakeSelect
  const session = createMockSession({
    onSend(method, params) {
      if (method === 'DOM.resolveNode') return { object: { objectId: `obj-${params.backendNodeId}` } }
      if (method === 'Runtime.callFunctionOn') {
        const fn = new Function(
          'HTMLInputElement',
          'HTMLTextAreaElement',
          'HTMLSelectElement',
          'Event',
          `return (${params.functionDeclaration})`,
        )(
          class {},
          class {},
          FakeSelect,
          class FakeEvent {
            constructor(type, init = {}) {
              this.type = type
              this.bubbles = Boolean(init.bubbles)
            }
          },
        )
        return { result: { value: fn.call(currentEl, params.arguments[0].value) } }
      }
      return {}
    },
  })

  await directFill(session, registry, 'tab1', '@10', 'opt-2')
  assert.equal(selectVal, 'opt-2')
  assert.deepEqual(selectEvents, ['input', 'change'])

  currentEl = fakeEditable
  await directFill(session, registry, 'tab1', '@11', 'Rich text')
  assert.equal(fakeEditable.textContent, 'Rich text')
  assert.deepEqual(editableEvents, [{ type: 'input', bubbles: true }])
})

test('directFill with CSS selector auto-waits until actionable', async () => {
  let polls = 0
  const session = createMockSession({
    onEvaluate(expr) {
      polls++
      assert.match(expr, /HTMLInputElement\.prototype/)
      assert.match(expr, /"secret"/)
      if (polls < 2) return { ok: false, reason: 'element not visible' }
      return { ok: true }
    },
  })

  await directFill(session, null, null, 'input[name="password"]', 'secret', { timeoutMs: 2000 })
  assert.equal(polls, 2)
  assertNoForbiddenMethods(session)
})

test('directType focuses @ref and splits newlines into Input.insertText + Enter key events', async () => {
  const registry = makeRegistry('tab1', [
    { refId: 4, backendNodeId: 400, frameId: 'f1', sessionId: 'oopif-sess', isOopif: true },
  ])
  const session = createMockSession({
    sessionId: 'main-sess',
    onSend() { return {} },
  })

  await directType(session, registry, 'tab1', '@4', 'line1\nline2\r\nline3', { timeoutMs: 2000 })

  const focusCall = session.calls.find(c => c.method === 'DOM.focus')
  assert.ok(focusCall)
  assert.equal(focusCall.params.backendNodeId, 400)
  assert.equal(focusCall.options.sessionId, 'oopif-sess')

  const inputCalls = session.calls.filter(
    c => c.method === 'Input.insertText' || c.method === 'Input.dispatchKeyEvent',
  )
  assert.deepEqual(
    inputCalls.map(c => (c.method === 'Input.insertText' ? ['text', c.params.text] : ['key', c.params.type, c.params.key])),
    [
      ['text', 'line1'],
      ['key', 'rawKeyDown', 'Enter'],
      ['key', 'keyUp', 'Enter'],
      ['text', 'line2'],
      ['key', 'rawKeyDown', 'Enter'],
      ['key', 'keyUp', 'Enter'],
      ['text', 'line3'],
    ],
  )
  assertNoForbiddenMethods(session)
})

test('directType falls back to Runtime.callFunctionOn when DOM.focus fails on @ref', async () => {
  const registry = makeRegistry('tab1', [
    { refId: 6, backendNodeId: 600, frameId: 'main', sessionId: 'main-sess', isOopif: false },
  ])
  const session = createMockSession({
    onSend(method) {
      if (method === 'DOM.focus') throw new Error('Element is not focusable')
      if (method === 'DOM.resolveNode') return { object: { objectId: 'obj-600' } }
      if (method === 'Runtime.callFunctionOn') return { result: { value: { ok: true } } }
      return {}
    },
  })

  await directType(session, registry, 'tab1', '@6', 'hi')

  assert.ok(session.calls.some(c => c.method === 'Runtime.callFunctionOn' && c.params.objectId === 'obj-600'))
  assert.ok(session.calls.some(c => c.method === 'Runtime.releaseObject' && c.params.objectId === 'obj-600'))
  assert.ok(session.calls.some(c => c.method === 'Input.insertText' && c.params.text === 'hi'))
})

test('directPress dispatches named keys and modifier chords with proper CDP fields', async () => {
  const session = createMockSession({ sessionId: 'main-sess' })

  await directPress(session, null, null, 'Control+a')
  await directPress(session, null, null, 'Meta+a')
  await directPress(session, null, null, 'Shift+Tab')
  await directPress(session, null, null, 'Alt+Enter')
  await directPress(session, null, null, 'ArrowDown')
  await directPress(session, null, null, 'Space')

  const keyCalls = session.calls.filter(c => c.method === 'Input.dispatchKeyEvent')
  assert.equal(keyCalls.length, 12)

  // Control+a
  assert.deepEqual(keyCalls[0].params, {
    type: 'rawKeyDown',
    modifiers: 2,
    key: 'a',
    code: 'KeyA',
    windowsVirtualKeyCode: 65,
  })
  assert.deepEqual(keyCalls[1].params, {
    type: 'keyUp',
    modifiers: 2,
    key: 'a',
    code: 'KeyA',
    windowsVirtualKeyCode: 65,
  })

  // Meta+a
  assert.equal(keyCalls[2].params.modifiers, 4)
  assert.equal(keyCalls[2].params.code, 'KeyA')
  assert.equal(keyCalls[2].params.windowsVirtualKeyCode, 65)

  // Shift+Tab
  assert.equal(keyCalls[4].params.modifiers, 8)
  assert.equal(keyCalls[4].params.key, 'Tab')
  assert.equal(keyCalls[4].params.code, 'Tab')
  assert.equal(keyCalls[4].params.windowsVirtualKeyCode, 9)

  // Alt+Enter
  assert.equal(keyCalls[6].params.modifiers, 1)
  assert.equal(keyCalls[6].params.key, 'Enter')
  assert.equal(keyCalls[6].params.code, 'Enter')
  assert.equal(keyCalls[6].params.windowsVirtualKeyCode, 13)

  // ArrowDown
  assert.equal(keyCalls[8].params.modifiers, 0)
  assert.equal(keyCalls[8].params.key, 'ArrowDown')
  assert.equal(keyCalls[8].params.code, 'ArrowDown')
  assert.equal(keyCalls[8].params.windowsVirtualKeyCode, 40)

  // Space
  assert.equal(keyCalls[10].params.key, ' ')
  assert.equal(keyCalls[10].params.code, 'Space')
  assert.equal(keyCalls[10].params.windowsVirtualKeyCode, 32)
  assert.equal(keyCalls[10].params.text, ' ')
  assertNoForbiddenMethods(session)
})

test('directPress focuses target first when maybeKey is provided', async () => {
  const session = createMockSession({
    onEvaluate: () => ({ ok: true }),
  })

  await directPress(session, null, null, '#search', 'Escape', { timeoutMs: 2000 })

  assert.equal(session.calls[0].kind, 'evaluate')
  assert.match(session.calls[0].expression, /#search/)
  assert.equal(session.calls[1].method, 'Input.dispatchKeyEvent')
  assert.equal(session.calls[1].params.type, 'rawKeyDown')
  assert.equal(session.calls[1].params.key, 'Escape')
  assert.equal(session.calls[2].params.type, 'keyUp')
})

test('directWait succeeds once element becomes visible and throws on timeout', async () => {
  let checks = 0
  const okSession = createMockSession({
    onEvaluate() {
      checks++
      return checks >= 2 ? { ok: true } : { ok: false, reason: 'element not found' }
    },
  })
  await directWait(okSession, '.toast-ready', { timeoutMs: 2000 })
  assert.equal(checks, 2)

  const timeoutSession = createMockSession({
    onEvaluate: () => ({ ok: false, reason: 'element has zero size' }),
  })
  await assert.rejects(
    () => directWait(timeoutSession, '.never-visible', { timeoutMs: 60 }),
    /Timeout after 60ms waiting for selector \.never-visible \(element has zero size\)/,
  )
})

test('directGoto registers Page.loadEventFired before Page.navigate and returns { url, title }', async () => {
  let listenerRegisteredBeforeNavigate = false
  const session = createMockSession({
    sessionId: 'main-sess',
    onSend(method, params, options, s) {
      if (method === 'Page.navigate') {
        listenerRegisteredBeforeNavigate = (s.listeners.get('Page.loadEventFired')?.size || 0) === 1
        // Emit an unrelated OOPIF load event first; it must be ignored.
        setTimeout(() => s.emit('Page.loadEventFired', {}, 'oopif-sess'), 5)
        setTimeout(() => s.emit('Page.loadEventFired', {}, 'main-sess'), 15)
        return { frameId: 'main-frame', loaderId: 'loader-1' }
      }
      return {}
    },
    onEvaluate: () => ({ url: 'https://example.com/final', title: 'Example Domain' }),
  })

  const result = await directGoto(session, 'https://example.com', { waitUntil: 'load', timeoutMs: 2000 })

  assert.equal(listenerRegisteredBeforeNavigate, true)
  assert.deepEqual(result, { url: 'https://example.com/final', title: 'Example Domain' })
  assert.equal(session.listeners.get('Page.loadEventFired')?.size || 0, 0)
  assertNoForbiddenMethods(session)
})

test('directGoto supports domcontentloaded, commit, and title evaluation fallback', async () => {
  // domcontentloaded
  const dclSession = createMockSession({
    sessionId: 'main-sess',
    onSend(method, _params, _opts, s) {
      if (method === 'Page.navigate') {
        assert.equal(s.listeners.get('Page.domContentEventFired')?.size, 1)
        setTimeout(() => s.emit('Page.domContentEventFired', {}, 'main-sess'), 10)
        return { frameId: 'f1' }
      }
      return {}
    },
    onEvaluate: () => { throw new Error('eval failed') },
  })
  const dclRes = await directGoto(dclSession, 'https://example.com/dcl', { waitUntil: 'domcontentloaded', timeoutMs: 2000 })
  assert.deepEqual(dclRes, { url: 'https://example.com/dcl', title: '' })
  assert.equal(dclSession.listeners.get('Page.domContentEventFired')?.size || 0, 0)

  // commit (no event listener registered)
  const commitSession = createMockSession({
    sessionId: 'main-sess',
    onSend(method, _params, _opts, s) {
      if (method === 'Page.navigate') {
        assert.equal(s.listeners.size, 0)
        return { frameId: 'f1' }
      }
      return {}
    },
    onEvaluate: () => ({ url: 'https://example.com/commit', title: 'Committed' }),
  })
  const commitRes = await directGoto(commitSession, 'https://example.com/commit', { waitUntil: 'commit', timeoutMs: 2000 })
  assert.deepEqual(commitRes, { url: 'https://example.com/commit', title: 'Committed' })
})

test('directGoto maps nav.errorText net::ERR_* codes and cleans up listeners', async () => {
  const cases = [
    ['net::ERR_NAME_NOT_RESOLVED', 'CHROME_NAVIGATION_NAME_NOT_RESOLVED'],
    ['net::ERR_CONNECTION_REFUSED', 'CHROME_NAVIGATION_CONNECTION_REFUSED'],
    ['net::ERR_CONNECTION_TIMED_OUT', 'CHROME_NAVIGATION_CONNECTION_TIMED_OUT'],
    ['net::ERR_CERT_AUTHORITY_INVALID', 'CHROME_NAVIGATION_CERT_AUTHORITY_INVALID'],
  ]

  for (const [errorText, expectedCode] of cases) {
    const session = createMockSession({
      onSend(method) {
        if (method === 'Page.navigate') return { frameId: 'f1', errorText }
        return {}
      },
    })
    await assert.rejects(
      () => directGoto(session, 'https://nonexistent.invalid', { waitUntil: 'load', timeoutMs: 2000 }),
      err => err.message === expectedCode,
    )
    assert.equal(session.listeners.get('Page.loadEventFired')?.size || 0, 0)
  }

  const invalidWaitSession = createMockSession()
  await assert.rejects(
    () => directGoto(invalidWaitSession, 'https://example.com', { waitUntil: 'networkidle' }),
    /CHROME_NAVIGATION_WAIT_INVALID/,
  )
})
