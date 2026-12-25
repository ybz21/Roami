import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { access, mkdtemp, readFile, rm } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { executeBatch } from './batch-runner.mjs'
import { observeDirectPage } from './browser-observation.mjs'
import { DirectCdpSession } from './cdp-session.mjs'
import { directClick, directFill, directGoto, directPress, directType, directWait } from './page-actions.mjs'
import { RefRegistry, captureSnapshot } from './page-snapshot.mjs'

async function findChromeBinary() {
  for (const candidate of [
    process.env.CHROME_BIN,
    '/usr/bin/google-chrome',
    '/usr/bin/google-chrome-stable',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
  ]) {
    if (!candidate) continue
    try {
      await access(candidate)
      return candidate
    } catch {}
  }
  return null
}

async function waitFor(fn, timeoutMs = 10000, intervalMs = 50) {
  const deadline = Date.now() + timeoutMs
  let lastErr = null
  while (Date.now() < deadline) {
    try {
      const value = await fn()
      if (value) return value
    } catch (err) {
      lastErr = err
    }
    await new Promise(resolve => setTimeout(resolve, intervalMs))
  }
  if (lastErr) throw lastErr
  throw new Error('Timed out waiting for condition')
}

async function startFixtureServer(handler) {
  const server = createServer(handler)
  await new Promise((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const { port } = server.address()
  return { server, port }
}

async function launchChrome(t) {
  const chromeBin = await findChromeBinary()
  if (!chromeBin) {
    t.skip('No local Chrome/Chromium binary available')
    return null
  }
  const profileDir = await mkdtemp(join(tmpdir(), 'roami-cdp-accept-'))
  const env = {
    ...process.env,
    XDG_CONFIG_HOME: join(profileDir, '.config'),
    XDG_CACHE_HOME: join(profileDir, '.cache'),
  }
  for (const key of Object.keys(env)) {
    if (/proxy/i.test(key)) delete env[key]
  }
  const chrome = spawn(chromeBin, [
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

  const cleanup = async () => {
    if (chrome && chrome.exitCode === null) {
      chrome.kill('SIGTERM')
      await new Promise(resolve => {
        const timer = setTimeout(() => {
          if (chrome.exitCode === null) chrome.kill('SIGKILL')
          resolve()
        }, 2000)
        chrome.once('exit', () => { clearTimeout(timer); resolve() })
      })
    }
    await rm(profileDir, { recursive: true, force: true }).catch(() => {})
  }

  try {
    const devToolsPort = await waitFor(async () => {
      if (chrome.exitCode !== null) throw new Error('CHROME_EXITED')
      const content = await readFile(join(profileDir, 'DevToolsActivePort'), 'utf8')
      const port = content.split('\n')[0]?.trim()
      return port && /^\d+$/.test(port) ? port : null
    }, 10000)

    const version = await waitFor(async () => {
      const res = await fetch(`http://127.0.0.1:${devToolsPort}/json/version`)
      return res.ok ? res.json() : null
    }, 5000)

    const target = await waitFor(async () => {
      const res = await fetch(`http://127.0.0.1:${devToolsPort}/json/list`)
      if (!res.ok) return null
      const list = await res.json()
      return list.find(item => item.type === 'page') || null
    }, 10000)

    const session = await DirectCdpSession.connect(version.webSocketDebuggerUrl, {
      targetId: target.id,
      timeoutMs: 10000,
    })
    return { session, cleanup: async () => { session.close(); await cleanup() } }
  } catch {
    await cleanup()
    t.skip('Chrome DevTools not reachable in this environment')
    return null
  }
}

test('real Chrome acceptance: direct workflow (goto, snapshot, batch fill/click/wait, observe) keeps anti-CDP traps at 0 and handles cross-origin OOPIF @ref', { timeout: 30000 }, async t => {
  const browser = await launchChrome(t)
  if (!browser) return

  let oopifClicked = false
  const childSrv = await startFixtureServer((req, res) => {
    if (req.url === '/clicked') {
      oopifClicked = true
      res.writeHead(200, { 'content-type': 'text/plain' })
      res.end('ok')
      return
    }
    res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' })
    res.end(`<!doctype html>
<html><body style="margin:0;padding:12px;">
  <button id="oopif-btn" onclick="this.textContent='OOPIF Clicked'; fetch('/clicked')">Cross-Origin Pay</button>
</body></html>`)
  })

  const mainSrv = await startFixtureServer((req, res) => {
    res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' })
    res.end(`<!doctype html>
<html>
<head><meta charset="utf-8"><title>Roami Direct Acceptance</title></head>
<body style="font-family:sans-serif;padding:16px;">
  <h1>Acceptance Fixture</h1>
  <form id="f" onsubmit="event.preventDefault(); document.getElementById('out').textContent = 'Submitted:' + document.getElementById('name').value + ':' + window.__events.join(',');">
    <label for="name">Name</label>
    <input id="name" aria-label="Full Name" />
    <button id="submit" type="submit">Submit Order</button>
  </form>
  <div id="out" aria-live="polite" style="min-height:24px;"></div>
  <iframe id="child" src="http://localhost:${childSrv.port}/" style="width:320px;height:120px;border:1px solid #ccc;display:block;margin-top:16px;"></iframe>
  <script>
    window.__cdpTrapTriggered = false;
    window.__events = [];
    const err = new Error('probe');
    Object.defineProperty(err, 'stack', { get() { window.__cdpTrapTriggered = true; return 'trapped'; } });
    console.debug(err);
    const proxy = new Proxy({}, { get(_, prop) { if (prop !== Symbol.toStringTag) window.__cdpTrapTriggered = true; } });
    console.debug(proxy);
    const input = document.getElementById('name');
    input.addEventListener('input', () => window.__events.push('input'));
    input.addEventListener('change', () => window.__events.push('change'));
  </script>
</body>
</html>`)
  })

  try {
    const { session } = browser
    const registry = new RefRegistry()
    const refKey = 'accept:main'

    const batchResult = await executeBatch(
      [
        { op: 'goto', url: `http://127.0.0.1:${mainSrv.port}/`, as: 'nav' },
        { op: 'snapshot', interactive: true, as: 'snap' },
        { op: 'fill', target: '#name', value: 'Alice', as: 'fill' },
        { op: 'type', target: '#name', text: ' Lin', as: 'type' },
        { op: 'press', target: '#name', key: 'Enter', as: 'submit' },
        { op: 'wait', selector: '#out', as: 'waitOut' },
        { op: 'title', as: 'title' },
      ],
      {
        goto: (step, { remainingMs }) => directGoto(session, step.url, { timeoutMs: remainingMs }),
        snapshot: async (step, { remainingMs }) => {
          const snap = await captureSnapshot(session, { interactive: !!step.interactive, timeoutMs: remainingMs })
          registry.set(refKey, snap)
          return { content: snap.content, refCount: snap.refs.size }
        },
        fill: async (step, { remainingMs }) => { await directFill(session, registry, refKey, step.target, step.value, { timeoutMs: remainingMs }); return 'ok' },
        type: async (step, { remainingMs }) => { await directType(session, registry, refKey, step.target, step.text, { timeoutMs: remainingMs }); return 'ok' },
        press: async (step, { remainingMs }) => { await directPress(session, registry, refKey, step.target, step.key, { timeoutMs: remainingMs }); return 'ok' },
        wait: async (step, { remainingMs }) => { await directWait(session, step.selector, { timeoutMs: remainingMs }); return 'ok' },
        title: (_, { remainingMs }) => session.evaluate('document.title', { timeoutMs: remainingMs }),
      },
      { timeoutMs: 20000 },
    )

    assert.equal(batchResult.ok, true)
    assert.equal(batchResult.results.find(r => r.as === 'title')?.result, 'Roami Direct Acceptance')
    const outText = await session.evaluate('document.getElementById("out").textContent')
    assert.match(outText, /^Submitted:Alice Lin:input,change/)

    // Wait one animation frame for Viz hit-test surface to sync, then click the cross-origin OOPIF @ref.
    await session.evaluate('new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))')
    const snap = await captureSnapshot(session, { interactive: true, timeoutMs: 10000 })
    registry.set(refKey, snap)
    const oopifMatch = /button "Cross-Origin Pay" \[ref=(\d+)\]/.exec(snap.content)
    assert.ok(oopifMatch, `expected cross-origin button in snapshot:\n${snap.content}`)
    await directClick(session, registry, refKey, `@${oopifMatch[1]}`, { timeoutMs: 10000 })
    const clicked = await waitFor(() => oopifClicked, 5000)
    assert.equal(clicked, true)

    // Verify direct observation and zero anti-CDP trap triggers across the whole flow.
    const obs = await observeDirectPage(session, null, { timeoutMs: 10000 })
    assert.match(obs.signature, /^[a-f0-9]{64}$/)
    const trapTriggered = await session.evaluate('Boolean(window.__cdpTrapTriggered)')
    assert.equal(trapTriggered, false)
  } finally {
    await browser.cleanup()
    childSrv.server.close()
    mainSrv.server.close()
  }
})
