import assert from 'node:assert/strict'
import { test } from 'node:test'
import { mkdtemp, readFile, rm, stat } from 'node:fs/promises'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import {
  SCENE_EVAL_EXPRESSION,
  browserIdentity,
  buildSceneObservation,
  observeDirectPage,
  observePage,
  pngDimensions,
} from './browser-observation.mjs'

function image(width = 1600, height = 1200) {
  const body = Buffer.alloc(24)
  Buffer.from('89504e470d0a1a0a', 'hex').copy(body)
  body.writeUInt32BE(width, 16); body.writeUInt32BE(height, 20)
  return body
}
function fixture(changed = false) {
  let captures = 0, detached = 0
  const session = { send: async method => {
    if (method === 'Page.getFrameTree') return { frameTree: { frame: { id: 'frame', loaderId: 'document' } } }
    if (method === 'Page.captureScreenshot') return { data: image().toString('base64') }
    throw new Error('Unexpected method')
  }, detach: async () => { detached++ } }
  return {
    page: { context: () => ({ newCDPSession: async () => session }), evaluate: async () => ({
      html: changed && captures++ ? '<body>changed</body>' : '<body>fixture</body>',
      values: ['private'], focused: { html: 'private' }, controls: [],
      url: 'about:blank', domText: 'Fixture', viewportSize: { width: 800, height: 600 }, deviceScale: 2,
    }) }, detached: () => detached,
  }
}

test('observation fingerprints private scene data without returning it', async () => {
  const { page, detached } = fixture()
  const first = await observePage(page), second = await observePage(page)
  assert.equal(first.signature, second.signature)
  assert(!JSON.stringify(first).includes('private'))
  assert.equal(first.domText, 'Fixture')
  assert.equal(detached(), 2)
})

test('screenshots retain exact viewport-to-pixel scale and use exclusive private files', async () => {
  const root = await mkdtemp(join(tmpdir(), 'roami-observe-'))
  try {
    const { page } = fixture(), path = join(root, 'capture.png')
    const observed = await observePage(page, path)
    assert.equal(observed.screenshot.scaleX, 2)
    assert.equal(observed.screenshot.scaleY, 2)
    assert.deepEqual(await readFile(path), image())
    assert.equal((await stat(path)).mode & 0o077, 0)
    await assert.rejects(observePage(page, path), error => error.code === 'EEXIST')
  } finally { await rm(root, { recursive: true, force: true }) }
})

test('scene changes during screenshot capture discard the mixed observation', async () => {
  const root = await mkdtemp(join(tmpdir(), 'roami-observe-'))
  try {
    const { page, detached } = fixture(true), path = join(root, 'capture.png')
    await assert.rejects(observePage(page, path), /CHROME_SCENE_CHANGED/)
    await assert.rejects(stat(path), error => error.code === 'ENOENT')
    assert.equal(detached(), 1)
  } finally { await rm(root, { recursive: true, force: true }) }
})

test('browser identity uses the discovery browser endpoint across CDP connections', async () => {
  const endpoint = 'http://127.0.0.1:9222'
  const discovery = async (url, options) => {
    assert.equal(url, endpoint + '/json/version')
    assert.equal(options.redirect, 'error')
    return new Response(JSON.stringify({ webSocketDebuggerUrl: 'ws://127.0.0.1:9222/devtools/browser/browser-instance' }))
  }
  assert.equal(await browserIdentity(endpoint, discovery), 'browser-instance')
  assert.equal(await browserIdentity('ws://127.0.0.1:9222/devtools/browser/browser-instance'), 'browser-instance')
  await assert.rejects(browserIdentity(endpoint, async () => new Response(JSON.stringify({ webSocketDebuggerUrl: 'ws://127.0.0.1:9222/devtools/page/wrong' }))), /CHROME_BROWSER_IDENTITY_UNAVAILABLE/)
})

test('invalid and zero-sized screenshot headers cannot provide coordinate transforms', () => {
  assert.throws(() => pngDimensions(Buffer.from('not an image')), /CHROME_SCREENSHOT_INVALID/)
  assert.throws(() => pngDimensions(image(0, 100)), /CHROME_SCREENSHOT_INVALID/)
})

test('a stalled screenshot releases the observation queue without writing late evidence', async () => {
  let detached = false, release
  const screenshot = new Promise(resolve => { release = resolve })
  const original = fixture().page
  const page = { ...original, context: () => ({ newCDPSession: async () => ({
    send: method => method === 'Page.captureScreenshot' ? screenshot : Promise.resolve({ frameTree: { frame: { id: 'f', loaderId: 'l' } } }),
    detach: async () => { detached = true },
  }) }) }
  const root = await mkdtemp(join(tmpdir(), 'roami-observe-'))
  try {
    const path = join(root, 'late.png')
    await assert.rejects(observePage(page, path, { timeoutMs: 20 }), /CHROME_OBSERVATION_TIMEOUT/)
    assert(detached)
    release({ data: image().toString('base64') })
    await new Promise(resolve => setImmediate(resolve))
    await assert.rejects(stat(path), error => error.code === 'ENOENT')
  } finally { await rm(root, { recursive: true, force: true }) }
})

test('read-only observations expose resolved navigation links without executable or credential URLs', async () => {
  const { runInNewContext } = await import('node:vm')
  const anchor = href => ({
    id: 'link', tagName: 'A', innerText: 'Source', type: '',
    getAttribute: name => name === 'href' ? href : null,
    getBoundingClientRect: () => ({ width: 20, height: 20, top: 0, left: 0, bottom: 20, right: 20 }),
  })
  const anchors = ['../correction.html#final', 'https://docs.example/source', 'javascript:alert(1)', 'data:text/html,secret', 'https://user:password@example.com/private'].map(anchor)
  const original = fixture().page
  const page = { ...original, evaluate: async fn => runInNewContext('(' + fn.toString() + ')()', {
    URL, CSS: { escape: value => value }, innerWidth: 800, innerHeight: 600,
    devicePixelRatio: 1, scrollX: 0, scrollY: 0,
    location: { href: 'https://example.com/reports/index.html' },
    window: { getSelection: () => '' },
    getComputedStyle: () => ({ visibility: 'visible', display: 'inline' }),
    document: {
      baseURI: 'https://example.com/reports/index.html', title: 'Sources',
      documentElement: { outerHTML: '<body>Sources</body>' }, body: { innerText: 'Sources' },
      querySelectorAll: selector => selector.startsWith('a,') ? anchors : [],
      hasFocus: () => false,
    },
  }) }
  const observed = await observePage(page)
  assert.deepEqual(Array.from(observed.controls.slice(0, 2), item => item.href), ['https://example.com/correction.html#final', 'https://docs.example/source'])
  assert(observed.controls.slice(2).every(item => !('href' in item)))
  assert(!JSON.stringify(observed).includes('password'))
})

test('zero observation timeout waits for a delayed valid scene', async () => {
  const { page, detached } = fixture()
  const evaluate = page.evaluate
  page.evaluate = async () => {
    await new Promise(resolve => setTimeout(resolve, 30))
    return evaluate()
  }
  const observed = await observePage(page, undefined, { timeoutMs: 0 })
  assert.equal(observed.domText, 'Fixture')
  assert.equal(detached(), 1)
})

function directFixture({ changed = false, document } = {}) {
  let captures = 0, detached = 0, closed = 0
  const calls = []
  const session = {
    send: async (method, params, options) => {
      calls.push({ kind: 'send', method, params, options })
      if (method === 'Page.getFrameTree') return { frameTree: { frame: { id: 'frame', loaderId: 'document' } } }
      if (method === 'Page.captureScreenshot') return { data: image().toString('base64') }
      throw new Error('Unexpected method: ' + method)
    },
    evaluate: async (expression, options) => {
      calls.push({ kind: 'evaluate', expression, options })
      if (typeof document === 'function') return document(expression, options)
      if (document) return document
      return {
        html: changed && captures++ ? '<body>changed</body>' : '<body>fixture</body>',
        values: [['private', false]],
        focused: { html: '<input id="secret">', identity: ['INPUT', 'secret', 'pwd', 'password'], hasFocus: true, selection: '' },
        controls: [],
        url: 'about:blank',
        domText: 'Fixture',
        viewportSize: { width: 800, height: 600 },
        deviceScale: 2,
      }
    },
    detach: async () => { detached++ },
    close: async () => { closed++ },
  }
  return { session, calls, detached: () => detached, closed: () => closed }
}

function richDomSandbox() {
  const link = {
    id: 'docs-link', tagName: 'A', innerText: 'Docs', type: '', disabled: false,
    getAttribute: name => name === 'href' ? '../guide.html#intro' : (name === 'aria-label' ? 'Open Docs' : null),
    getBoundingClientRect: () => ({ width: 80, height: 24, top: 10, left: 10, bottom: 34, right: 90 }),
  }
  const password = {
    id: 'pw', tagName: 'INPUT', innerText: '', type: 'password', value: 's3cr3t', checked: false,
    isContentEditable: false, disabled: false, name: 'password',
    outerHTML: '<input id="pw" type="password">', selectionStart: 2, selectionEnd: 4,
    getAttribute: name => name === 'placeholder' ? 'Password' : null,
    getBoundingClientRect: () => ({ width: 120, height: 24, top: 50, left: 10, bottom: 74, right: 130 }),
  }
  const textInput = {
    id: 'user', tagName: 'INPUT', innerText: '', type: 'text', value: 'alice', checked: false,
    isContentEditable: false, disabled: false, name: 'username',
    getAttribute: name => name === 'placeholder' ? 'Username' : null,
    getBoundingClientRect: () => ({ width: 120, height: 24, top: 90, left: 10, bottom: 114, right: 130 }),
  }
  return {
    URL, CSS: { escape: value => value }, innerWidth: 1280, innerHeight: 720,
    devicePixelRatio: 2, scrollX: 12, scrollY: 34,
    location: { href: 'https://example.com/app/login.html' },
    window: { getSelection: () => 'cr' },
    getComputedStyle: () => ({ visibility: 'visible', display: 'block' }),
    document: {
      baseURI: 'https://example.com/app/login.html',
      title: 'Sign In',
      documentElement: { outerHTML: '<html><body><a id="docs-link">Docs</a><input id="pw" type="password"></body></html>' },
      body: { innerText: 'Docs\nSign In' },
      activeElement: password,
      querySelectorAll: selector => {
        if (selector.startsWith('a,')) return [link, password, textInput]
        if (selector.startsWith('input,')) return [password, textInput]
        if (selector === 'iframe,frame') return [{}, {}]
        return []
      },
      hasFocus: () => true,
    },
  }
}

test('observePage and observeDirectPage produce byte-for-byte identical observations and signatures', async () => {
  const { runInNewContext } = await import('node:vm')
  const evalInPage = expression => JSON.parse(JSON.stringify(runInNewContext(expression, richDomSandbox())))
  const frameTree = { frame: { id: 'main-frame', loaderId: 'loader-42' } }
  const playwrightSession = {
    send: async method => {
      if (method === 'Page.getFrameTree') return { frameTree }
      throw new Error('Unexpected method')
    },
    detach: async () => {},
  }
  const page = {
    context: () => ({ newCDPSession: async () => playwrightSession }),
    evaluate: async fn => evalInPage('(' + fn.toString() + ')()'),
  }
  const directSession = {
    send: async (method, params, options) => {
      assert.equal(method, 'Page.getFrameTree')
      assert.deepEqual(params, {})
      assert.deepEqual(options, { timeoutMs: 3210 })
      return { frameTree }
    },
    evaluate: async (expression, options) => {
      assert.equal(expression, SCENE_EVAL_EXPRESSION)
      assert.deepEqual(options, { timeoutMs: 3210 })
      return evalInPage(expression)
    },
  }

  const fromPlaywright = await observePage(page, undefined, { timeoutMs: 3210 })
  const fromDirect = await observeDirectPage(directSession, undefined, { timeoutMs: 3210 })
  const fromBuilder = buildSceneObservation(frameTree, evalInPage(SCENE_EVAL_EXPRESSION))

  const stripTime = ({ capturedMs, ...rest }) => rest
  assert.equal(fromDirect.signature, fromPlaywright.signature)
  assert.equal(fromDirect.navigationSignature, fromPlaywright.navigationSignature)
  assert.deepEqual(fromDirect.controls, fromPlaywright.controls)
  assert.equal(JSON.stringify(stripTime(fromDirect)), JSON.stringify(stripTime(fromPlaywright)))
  assert.equal(JSON.stringify(stripTime(fromDirect)), JSON.stringify(stripTime(fromBuilder)))
  assert.equal(fromDirect.controls[1].value, '[redacted]')
  assert(!JSON.stringify(fromDirect).includes('s3cr3t'))
})

test('observeDirectPage writes private screenshot, preserves scale, and never detaches caller session', async () => {
  const root = await mkdtemp(join(tmpdir(), 'roami-observe-direct-'))
  try {
    const { session, calls, detached, closed } = directFixture()
    const path = join(root, 'direct.png')
    const observed = await observeDirectPage(session, path, { timeoutMs: 4321 })
    assert.equal(observed.screenshot.path, path)
    assert.equal(observed.screenshot.width, 1600)
    assert.equal(observed.screenshot.height, 1200)
    assert.equal(observed.screenshot.scaleX, 2)
    assert.equal(observed.screenshot.scaleY, 2)
    assert.deepEqual(await readFile(path), image())
    assert.equal((await stat(path)).mode & 0o077, 0)
    assert.equal(detached(), 0)
    assert.equal(closed(), 0)
    assert.deepEqual(
      calls.map(c => c.kind === 'send' ? [c.method, c.params, c.options] : ['evaluate', c.expression === SCENE_EVAL_EXPRESSION, c.options]),
      [
        ['Page.getFrameTree', {}, { timeoutMs: 4321 }],
        ['evaluate', true, { timeoutMs: 4321 }],
        ['Page.captureScreenshot', { format: 'png', fromSurface: true, captureBeyondViewport: false }, { timeoutMs: 4321 }],
        ['Page.getFrameTree', {}, { timeoutMs: 4321 }],
        ['evaluate', true, { timeoutMs: 4321 }],
      ],
    )
    await assert.rejects(observeDirectPage(session, path), error => error.code === 'EEXIST')
  } finally { await rm(root, { recursive: true, force: true }) }
})

test('observeDirectPage rejects CHROME_SCENE_CHANGED without writing screenshot or detaching session', async () => {
  const root = await mkdtemp(join(tmpdir(), 'roami-observe-direct-'))
  try {
    const { session, detached, closed } = directFixture({ changed: true })
    const path = join(root, 'changed.png')
    await assert.rejects(observeDirectPage(session, path), /CHROME_SCENE_CHANGED/)
    await assert.rejects(stat(path), error => error.code === 'ENOENT')
    assert.equal(detached(), 0)
    assert.equal(closed(), 0)
  } finally { await rm(root, { recursive: true, force: true }) }
})

test('observeDirectPage rejects CHROME_SCENE_LIMIT for oversized documents and oversized payloads', async () => {
  const oversized = directFixture({ document: { oversized: true } })
  await assert.rejects(observeDirectPage(oversized.session), /CHROME_SCENE_LIMIT/)

  const hugePayload = directFixture({
    document: {
      html: '<body>big</body>',
      values: [],
      focused: {},
      controls: [],
      url: 'https://example.com',
      domText: 'x'.repeat(50_000),
      viewportSize: { width: 800, height: 600 },
      deviceScale: 1,
    },
  })
  await assert.rejects(observeDirectPage(hugePayload.session), /CHROME_SCENE_LIMIT/)
})

test('observeDirectPage rejects CHROME_OBSERVATION_TIMEOUT without writing late screenshot', async () => {
  let release
  const screenshot = new Promise(resolve => { release = resolve })
  const { session, detached, closed } = directFixture()
  const baseSend = session.send
  session.send = (method, params, options) => method === 'Page.captureScreenshot' ? screenshot : baseSend(method, params, options)

  const root = await mkdtemp(join(tmpdir(), 'roami-observe-direct-'))
  try {
    const path = join(root, 'late-direct.png')
    await assert.rejects(observeDirectPage(session, path, { timeoutMs: 20 }), /CHROME_OBSERVATION_TIMEOUT/)
    assert.equal(detached(), 0)
    assert.equal(closed(), 0)
    release({ data: image().toString('base64') })
    await new Promise(resolve => setImmediate(resolve))
    await assert.rejects(stat(path), error => error.code === 'ENOENT')
  } finally { await rm(root, { recursive: true, force: true }) }
})
