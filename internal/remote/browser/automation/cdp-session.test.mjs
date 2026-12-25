import assert from 'node:assert/strict'
import { EventEmitter, once } from 'node:events'
import { access, mkdtemp, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { spawn } from 'node:child_process'
import { test } from 'node:test'
import { CdpDialogOpenedError, DirectCdpSession } from './cdp-session.mjs'

class FakeSocket extends EventEmitter {
  constructor(responder = null) {
    super()
    this.sent = []
    this.closed = false
    this.responder = responder
  }

  send(raw) {
    if (this.closed) throw new Error('socket closed')
    const msg = JSON.parse(raw)
    this.sent.push(msg)
    if (this.responder) {
      queueMicrotask(() => {
        if (this.closed) return
        const reply = this.responder(msg, this)
        if (reply !== undefined) {
          this.emit('message', JSON.stringify(reply))
        }
      })
    }
  }

  pushEvent(method, params = {}, sessionId = undefined) {
    const payload = sessionId ? { method, params, sessionId } : { method, params }
    this.emit('message', JSON.stringify(payload))
  }

  reply(id, result = {}) {
    this.emit('message', JSON.stringify({ id, result }))
  }

  close() {
    if (this.closed) return
    this.closed = true
    this.emit('close')
  }
}

async function findChromeBinary() {
  const candidates = [
    process.env.ROAMI_TEST_CHROME_BIN,
    '/usr/bin/google-chrome',
    '/usr/bin/google-chrome-stable',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  ].filter(Boolean)
  for (const bin of candidates) {
    try {
      await access(bin)
      return bin
    } catch { /* try next */ }
  }
  return null
}

async function waitFor(fn, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs
  let lastErr = null
  let lastVal = undefined
  while (Date.now() < deadline) {
    try {
      const value = await fn()
      lastVal = value
      if (value) return value
    } catch (err) { lastErr = err }
    await new Promise(resolve => setTimeout(resolve, 50))
  }
  throw new Error(`Timed out waiting for condition (lastVal=${JSON.stringify(lastVal)}, lastErr=${lastErr?.message || 'none'})`)
}

test('forbids Runtime.enable and Debugger.enable and routes sessionId by method scope', async () => {
  const socket = new FakeSocket(msg => ({ id: msg.id, result: { ok: true } }))
  const session = new DirectCdpSession(socket, { targetId: 'T1', sessionId: 'S1' })

  await assert.rejects(() => session.send('Runtime.enable'), /CHROME_CDP_FORBIDDEN_METHOD/)
  await assert.rejects(() => session.send('Debugger.enable'), /CHROME_CDP_FORBIDDEN_METHOD/)

  await session.send('Target.getTargets')
  await session.send('Browser.getVersion')
  await session.send('Target.setAutoAttach', { autoAttach: true }, { sessionId: 'S1' })
  await session.send('Page.navigate', { url: 'https://example.com' })
  await session.send('Runtime.evaluate', { expression: '1' }, { sessionId: 'S_CHILD' })

  assert.equal(socket.sent.some(m => m.method === 'Runtime.enable' || m.method === 'Debugger.enable'), false)
  assert.equal('sessionId' in socket.sent[0], false)
  assert.equal('sessionId' in socket.sent[1], false)
  assert.equal(socket.sent[2].sessionId, 'S1')
  assert.equal(socket.sent[3].sessionId, 'S1')
  assert.equal(socket.sent[4].sessionId, 'S_CHILD')
  session.close()
})

test('supports per-command timeout without breaking subsequent commands', async () => {
  const socket = new FakeSocket(msg => {
    if (msg.method === 'Page.captureScreenshot') return undefined
    return { id: msg.id, result: { value: 'ok' } }
  })
  const session = new DirectCdpSession(socket, { targetId: 'T1', sessionId: 'S1', timeoutMs: 5000 })

  await assert.rejects(
    () => session.send('Page.captureScreenshot', {}, { timeoutMs: 25 }),
    err => err.message === 'CHROME_CDP_TIMEOUT',
  )

  const res = await session.send('Page.getFrameTree')
  assert.deepEqual(res, { value: 'ok' })
  session.close()
})

test('dialog fast-fail rejects in-flight and subsequent commands, preserves dialog-safe calls, and recovers via handleDialog', async () => {
  const socket = new FakeSocket(msg => {
    if (msg.method === 'Page.handleJavaScriptDialog') return { id: msg.id, result: {} }
    if (msg.method === 'Page.getLayoutMetrics') return { id: msg.id, result: { ok: true } }
    return undefined
  })
  const session = new DirectCdpSession(socket, { targetId: 'T1', sessionId: 'S1' })

  const events = []
  const onDialog = ev => events.push(ev)
  session.on('Page.javascriptDialogOpening', onDialog)

  const inFlightEval = session.send('Runtime.evaluate', { expression: 'alert(1)' })
  const inFlightTargets = session.send('Target.getTargets')
  const targetsId = socket.sent.find(m => m.method === 'Target.getTargets').id

  socket.pushEvent('Page.javascriptDialogOpening', {
    url: 'https://example.com',
    message: 'Confirm?',
    type: 'confirm',
  }, 'S1')

  await assert.rejects(
    () => inFlightEval,
    err => {
      assert(err instanceof CdpDialogOpenedError)
      assert.equal(err.code, 'CHROME_DIALOG_OPENED')
      assert.equal(err.outcomeKnown, false)
      assert.equal(err.dialog.type, 'confirm')
      assert.equal(err.dialog.message, 'Confirm?')
      return true
    },
  )

  assert.equal(events.length, 1)
  assert.equal(events[0].sessionId, 'S1')
  assert.equal(session.pendingDialog.message, 'Confirm?')

  // Browser-level in-flight command must still resolve normally.
  socket.reply(targetsId, { targetInfos: [] })
  assert.deepEqual(await inFlightTargets, { targetInfos: [] })

  // Subsequent non-dialog-safe command fails immediately without hitting the socket.
  const sentBefore = socket.sent.length
  await assert.rejects(
    () => session.send('Page.getLayoutMetrics'),
    err => err instanceof CdpDialogOpenedError && err.code === 'CHROME_DIALOG_OPENED',
  )
  assert.equal(socket.sent.length, sentBefore)

  // Recover via handleDialog.
  await session.handleDialog(true, 'yes')
  assert.equal(session.pendingDialog, null)
  const handled = socket.sent.at(-1)
  assert.equal(handled.method, 'Page.handleJavaScriptDialog')
  assert.deepEqual(handled.params, { accept: true, promptText: 'yes' })

  assert.deepEqual(await session.send('Page.getLayoutMetrics'), { ok: true })

  // Verify javascriptDialogClosed clears pendingDialog and off() removes listener.
  session.off('Page.javascriptDialogOpening', onDialog)
  socket.pushEvent('Page.javascriptDialogOpening', { type: 'alert', message: 'hi' }, 'S1')
  assert.equal(events.length, 1)
  assert.equal(session.pendingDialog.message, 'hi')
  socket.pushEvent('Page.javascriptDialogClosed', { result: true }, 'S1')
  assert.equal(session.pendingDialog, null)

  session.close()
})

test('evaluate decodes values, unserializable values, remote objects, and throws clear exceptions', async () => {
  const socket = new FakeSocket(msg => {
    const expr = msg.params.expression
    if (expr === 'ok') return { id: msg.id, result: { result: { type: 'object', value: { a: 1 } } } }
    if (expr === 'nan') return { id: msg.id, result: { result: { type: 'number', unserializableValue: 'NaN' } } }
    if (expr === 'inf') return { id: msg.id, result: { result: { type: 'number', unserializableValue: 'Infinity' } } }
    if (expr === 'ninf') return { id: msg.id, result: { result: { type: 'number', unserializableValue: '-Infinity' } } }
    if (expr === 'nzero') return { id: msg.id, result: { result: { type: 'number', unserializableValue: '-0' } } }
    if (expr === 'obj') return { id: msg.id, result: { result: { type: 'object', objectId: 'obj-1' } } }
    if (expr === 'boom') {
      return {
        id: msg.id,
        result: {
          exceptionDetails: {
            text: 'Uncaught',
            lineNumber: 2,
            columnNumber: 4,
            exception: { description: 'ReferenceError: foo is not defined' },
          },
        },
      }
    }
    return { id: msg.id, result: { result: { type: 'undefined' } } }
  })
  const session = new DirectCdpSession(socket, { targetId: 'T1', sessionId: 'S1' })

  assert.deepEqual(await session.evaluate('ok'), { a: 1 })
  assert.equal(Number.isNaN(await session.evaluate('nan')), true)
  assert.equal(await session.evaluate('inf'), Infinity)
  assert.equal(await session.evaluate('ninf'), -Infinity)
  assert.equal(Object.is(await session.evaluate('nzero'), -0), true)
  assert.deepEqual(await session.evaluate('obj', { returnByValue: false }), { type: 'object', objectId: 'obj-1' })
  assert.equal(await session.evaluate('undef'), undefined)

  await assert.rejects(
    () => session.evaluate('boom'),
    err => /ReferenceError: foo is not defined/.test(err.message) && /line 3:5/.test(err.message),
  )

  session.close()
})

test('frameSessions discovers main frame, same-process iframe, and OOPIFs while ignoring other tabs', async () => {
  const attachedTargets = []
  const socket = new FakeSocket(msg => {
    if (msg.method === 'Page.getFrameTree' && msg.sessionId === 'S_MAIN') {
      return {
        id: msg.id,
        result: {
          frameTree: {
            frame: { id: 'F_MAIN', url: 'https://app.example/' },
            childFrames: [
              {
                frame: { id: 'F_SAME', parentId: 'F_MAIN', url: 'https://app.example/inner' },
                childFrames: [],
              },
              {
                frame: { id: 'F_OOPIF_ATTACHED', parentId: 'F_MAIN', url: 'https://pay.other/a' },
                childFrames: [],
              },
              {
                frame: { id: 'F_OOPIF_NEW', parentId: 'F_MAIN', url: 'https://auth.other/b' },
                childFrames: [],
              },
            ],
          },
        },
      }
    }
    if (msg.method === 'Page.getFrameTree') {
      const fid = msg.sessionId === 'S_PREATTACHED' ? 'F_OOPIF_ATTACHED' : 'F_OOPIF_NEW'
      return { id: msg.id, result: { frameTree: { frame: { id: fid, url: '' }, childFrames: [] } } }
    }
    if (msg.method === 'Target.getTargets') {
      return {
        id: msg.id,
        result: {
          targetInfos: [
            { targetId: 'T_MAIN', type: 'page', url: 'https://app.example/' },
            { targetId: 'F_OOPIF_ATTACHED', type: 'iframe', url: 'https://pay.other/a', attached: true },
            { targetId: 'F_OOPIF_NEW', type: 'iframe', url: 'https://auth.other/b', attached: false },
            { targetId: 'F_OTHER_TAB_IFRAME', type: 'iframe', url: 'https://unrelated.other/', attached: false },
          ],
        },
      }
    }
    if (msg.method === 'Target.attachToTarget') {
      attachedTargets.push(msg.params.targetId)
      return { id: msg.id, result: { sessionId: `S_${msg.params.targetId}` } }
    }
    return { id: msg.id, result: {} }
  })

  const session = new DirectCdpSession(socket, { targetId: 'T_MAIN', sessionId: 'S_MAIN' })

  // Simulate auto-attach event for F_OOPIF_ATTACHED before frameSessions() runs.
  socket.pushEvent('Target.attachedToTarget', {
    sessionId: 'S_PREATTACHED',
    targetInfo: { targetId: 'F_OOPIF_ATTACHED', type: 'iframe', url: 'https://pay.other/a' },
  })

  const frames = await session.frameSessions()
  assert.equal(frames[0].frameId, 'F_MAIN')
  assert.equal(frames[0].parentFrameId, null)
  assert.equal(frames[0].isOopif, false)
  assert.equal(frames[0].sessionId, 'S_MAIN')

  assert.deepEqual(frames, [
    { frameId: 'F_MAIN', parentFrameId: null, sessionId: 'S_MAIN', isOopif: false, url: 'https://app.example/' },
    { frameId: 'F_SAME', parentFrameId: 'F_MAIN', sessionId: 'S_MAIN', isOopif: false, url: 'https://app.example/inner' },
    { frameId: 'F_OOPIF_ATTACHED', parentFrameId: 'F_MAIN', sessionId: 'S_PREATTACHED', isOopif: true, url: 'https://pay.other/a' },
    { frameId: 'F_OOPIF_NEW', parentFrameId: 'F_MAIN', sessionId: 'S_F_OOPIF_NEW', isOopif: true, url: 'https://auth.other/b' },
  ])
  assert.deepEqual(attachedTargets, ['F_OOPIF_NEW'])

  // Detach/destroy removes tracked child sessions cleanly.
  socket.pushEvent('Target.detachedFromTarget', { sessionId: 'S_PREATTACHED', targetId: 'F_OOPIF_ATTACHED' })
  socket.pushEvent('Target.targetDestroyed', { targetId: 'F_OOPIF_NEW' })
  assert.equal(session._childSessions.size, 0)

  session.close()
})

test('close rejects pending and subsequent commands with CHROME_CONNECTION_CLOSED', async () => {
  const socket = new FakeSocket()
  const session = new DirectCdpSession(socket, { targetId: 'T1', sessionId: 'S1' })

  const pending = session.send('Page.getFrameTree')
  session.close()

  await assert.rejects(() => pending, err => err.message === 'CHROME_CONNECTION_CLOSED')
  await assert.rejects(() => session.send('Page.getFrameTree'), err => err.message === 'CHROME_CONNECTION_CLOSED')
})

test('real Chrome anti-CDP probe: DirectCdpSession evaluate does not trigger Runtime.enable console/Error.stack trap', { timeout: 30000 }, async t => {
  const chromeBin = await findChromeBinary()
  if (!chromeBin) {
    t.skip('No local Chrome/Chromium binary available')
    return
  }

  const probeHtml = `<!doctype html>
<meta charset="utf-8">
<title>Anti-CDP Probe</title>
<script>
window.__cdpTrapTriggered = false;
window.__probeReady = false;
const err = new Error('cdp-probe');
Object.defineProperty(err, 'stack', {
  get() {
    window.__cdpTrapTriggered = true;
    return 'trapped';
  }
});
console.debug(err);
const proxy = new Proxy({}, {
  get(target, prop) {
    if (prop !== Symbol.toStringTag) window.__cdpTrapTriggered = true;
    return undefined;
  }
});
console.debug(proxy);
window.__probeReady = true;
</script>`

  const dataUrl = `data:text/html;charset=utf-8,${encodeURIComponent(probeHtml)}`
  const profileDir = await mkdtemp(join(tmpdir(), 'roami-cdp-probe-'))
  let chrome = null
  let session = null

  try {
    const env = {
      ...process.env,
      XDG_CONFIG_HOME: join(profileDir, '.config'),
      XDG_CACHE_HOME: join(profileDir, '.cache'),
    }
    for (const key of Object.keys(env)) {
      if (/proxy/i.test(key)) delete env[key]
    }
    chrome = spawn(chromeBin, [
      '--headless=new',
      '--disable-gpu',
      '--no-sandbox',
      '--disable-dev-shm-usage',
      '--no-first-run',
      '--no-default-browser-check',
      '--no-proxy-server',
      '--remote-debugging-port=0',
      `--user-data-dir=${profileDir}`,
      'about:blank',
    ], { env, stdio: ['ignore', 'ignore', 'pipe'] })

    let devToolsPort
    try {
      devToolsPort = await waitFor(async () => {
        if (chrome.exitCode !== null) throw new Error('CHROME_EXITED')
        const content = await readFile(join(profileDir, 'DevToolsActivePort'), 'utf8')
        const port = content.split('\n')[0]?.trim()
        return port && /^\d+$/.test(port) ? port : null
      }, 10000)
    } catch {
      t.skip('Chrome could not open DevToolsActivePort in this environment')
      return
    }

    let version
    try {
      version = await waitFor(async () => {
        const res = await fetch(`http://127.0.0.1:${devToolsPort}/json/version`)
        return res.ok ? res.json() : null
      }, 5000)
    } catch {
      t.skip('Loopback fetch to Chrome DevTools blocked in this environment')
      return
    }

    const target = await waitFor(async () => {
      const res = await fetch(`http://127.0.0.1:${devToolsPort}/json/list`)
      if (!res.ok) return null
      const list = await res.json()
      return list.find(item => item.type === 'page') || null
    }, 10000)

    session = await DirectCdpSession.connect(version.webSocketDebuggerUrl, {
      targetId: target.id,
      timeoutMs: 10000,
    })

    // Navigate AFTER DirectCdpSession is attached so the page's load-time probe runs under live CDP.
    await session.send('Page.navigate', { url: dataUrl })

    const ready = await waitFor(() => session.evaluate('Boolean(window.__probeReady)'), 8000)
    assert.equal(ready, true)

    // Re-trigger the probe AFTER DirectCdpSession has attached and run evaluate().
    const afterAttach = await session.evaluate(`(() => {
      const err2 = new Error('post-attach');
      Object.defineProperty(err2, 'stack', {
        get() { window.__cdpTrapTriggered = true; return 'trapped'; }
      });
      console.debug(err2);
      return { triggered: window.__cdpTrapTriggered, sum: 2 + 2, title: document.title };
    })()`)

    assert.equal(afterAttach.triggered, false, 'Error.stack / console.debug CDP trap must not fire without Runtime.enable')
    assert.equal(afterAttach.sum, 4)
    assert.equal(afterAttach.title, 'Anti-CDP Probe')

    const frames = await session.frameSessions()
    assert.equal(frames.length, 1)
    assert.equal(frames[0].parentFrameId, null)
    assert.equal(frames[0].isOopif, false)
    assert.ok(frames[0].url.startsWith('data:text/html'))
  } finally {
    session?.close()
    if (chrome && chrome.exitCode === null) {
      chrome.kill('SIGTERM')
      await Promise.race([
        once(chrome, 'exit').catch(() => {}),
        new Promise(resolve => { const tmr = setTimeout(resolve, 1500); tmr.unref?.() }),
      ])
      if (chrome.exitCode === null) {
        chrome.kill('SIGKILL')
        await Promise.race([
          once(chrome, 'exit').catch(() => {}),
          new Promise(resolve => { const tmr = setTimeout(resolve, 500); tmr.unref?.() }),
        ])
      }
    }
    await rm(profileDir, { recursive: true, force: true }).catch(() => {})
  }
})
