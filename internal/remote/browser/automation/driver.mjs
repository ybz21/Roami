// chrome driver — Playwright over CDP。
// 与 launcher.sh 一起内嵌到 roami；本文件是真源。
// 用法: node driver.mjs <verb> [args] [--tab N|--url 子串] [--timeout ms] [--cdp 地址]
//
// 常驻 daemon：每条命令原本要付一次 ~0.5s 的 playwright 连接冷启动，agent 高频调用（测试
// 循环里几十条命令很常见）时这笔开销累加起来很扎眼。改成 unix socket 常驻daemon 复用同一条
// CDP 连接，热路径缩到几十毫秒；daemon 空闲一段时间自杀（见 DAEMON_IDLE_MS），不会常驻占用。
// 单条命令本身仍是一次性冷启动 `node driver.mjs <verb>` 进程（无状态，好调试）；这层进程
// 内部把请求转发给 daemon（连不上就现拉起一个），daemon 才是真正持有 CDP 连接、执行动作的
// 地方。daemon 侧还挂了看门狗（单条命令处理超时就把整个 daemon 进程杀掉重来，见
// handleConnection）——防的是 CDP 连接在 Chrome 被内存压力杀掉/重启期间可能陷入不带退避的
// 忙等死循环（不依赖出问题的那段代码自己配合退出，直接从外面强杀更可靠）。
import { readFile, writeFile, mkdir, mkdtemp, rm, copyFile, rename, open as openFile } from 'node:fs/promises'
import { constants as fsConstants, existsSync, unlinkSync, writeFileSync, readFileSync, openSync, closeSync, realpathSync, writeSync, statSync } from 'node:fs'
import { spawn, execFile, execFileSync } from 'node:child_process'
import { promisify } from 'node:util'
import { randomUUID } from 'node:crypto'
import { fileURLToPath } from 'node:url'
import { dirname, resolve, extname, join } from 'node:path'
import { tmpdir } from 'node:os'
import net from 'node:net'
import { OperationReceipts, operationFailureCode } from './operation-receipts.mjs'
import { MAX_FILE_UPLOAD_BYTES, uploadArguments, withUploadFile } from './file-upload.mjs'
import { discoverBrowser, observeDirectPage, observePage } from './browser-observation.mjs'
import { DirectCdpSession } from './cdp-session.mjs'
import { RefRegistry, captureSnapshot } from './page-snapshot.mjs'
import { isRefSelector, isDirectCssSelector, directClick, directFill, directType, directPress, directWait, directGoto } from './page-actions.mjs'
import { DEFAULT_MAX_BATCH_STEPS, executeBatch } from './batch-runner.mjs'
import { ScopedCDP, connectTarget, selectTarget } from './scoped-cdp.mjs'

const MAX_TIMER_MS = 2147483647
function parsePositiveMs(raw, fallbackMs, multiplier = 1) {
  if (raw == null || String(raw).trim() === '') return fallbackMs
  const n = Number(raw)
  if (!Number.isFinite(n) || n <= 0) return fallbackMs
  const ms = n * multiplier
  return Number.isFinite(ms) && ms > 0 && ms <= MAX_TIMER_MS ? ms : fallbackMs
}

const SELF_PATH = fileURLToPath(import.meta.url)
const SOCK_PATH = (process.env.TTMUX_CHROME_SOCK || '/tmp/ttmux-chrome-cli.sock') + '.scoped-v10'
const DAEMON_LOG = process.env.TTMUX_CHROME_DAEMON_LOG || '/tmp/ttmux-chrome-cli.log'
const DAEMON_IDLE_MS = parsePositiveMs(process.env.TTMUX_CHROME_DAEMON_IDLE, 300000, 1000)
const DAEMON_START_GRACE_MS = parsePositiveMs(process.env.TTMUX_CHROME_DAEMON_START_GRACE_MS, 10000)
const DAEMON_OWNERSHIP_CHECK_MS = parsePositiveMs(process.env.TTMUX_CHROME_DAEMON_OWNERSHIP_CHECK_MS, 30000)

const WORKTREE_SESSION_RE = /(?:^|\/)\.worktrees\/(\d{4}-\d{4}-\d{4}-[a-z0-9]{4})(?:\/|$)/
function sessionFromWorktreeCwd(cwd) {
  const m = String(cwd || '').match(WORKTREE_SESSION_RE)
  return m ? m[1] : ''
}
function resolveCallerSessionId(cwd) {
  // Shared-daemon agents (e.g. Antigravity CLI) may inherit a stale ROAMI_SESSION from an older
  // session while setting the exact worktree cwd for the current session.
  return sessionFromWorktreeCwd(cwd) || String(process.env.ROAMI_SESSION || process.env.ROAMI_CONVERSATION_ID || '').trim()
}

const AUTO_CREATE_TAB_VERBS = new Set(['new', 'goto', 'click', 'fill', 'type', 'press', 'screenshot', 'shot', 'observe', 'snapshot', 'batch', 'dialog', 'upload', 'record'])
const SESSION_ACTIVITY_VERBS = new Set([...AUTO_CREATE_TAB_VERBS, 'text', 'html', 'attr', 'url', 'title', 'eval', 'wait', 'pdf'])
function buildActionSummary(verb, pos) {
  if (verb === 'eval') return 'eval'
  if (verb === 'fill' || verb === 'type') return pos[0] ? `${verb} ${String(pos[0]).slice(0, 60)}` : verb
  if (verb === 'goto' || verb === 'new') return pos[0] ? `${verb} ${String(pos[0]).slice(0, 80)}` : verb
  if (pos[0]) return `${verb} ${String(pos[0]).slice(0, 60)}`
  return verb
}
function pickSessionTarget(targets, catalog, sessionId) {
  if (!sessionId || !catalog?.entries) return null
  let best = null
  let bestAt = -1
  for (const t of targets) {
    const meta = catalog.entries[t.targetId]
    if (!meta) continue
    if (meta.lastSessionId !== sessionId && meta.ownerSessionId !== sessionId) continue
    const ts = Number(meta.lastActiveAt || meta.lastUsedAt || 0)
    if (ts >= bestAt) { bestAt = ts; best = t }
  }
  return best
}

class ChromeError extends Error {}
const OPERATION_VERBS = new Set(['new', 'goto', 'url', 'title', 'click', 'fill', 'type', 'press', 'close', 'screenshot', 'shot', 'text', 'html', 'attr', 'wait', 'pdf', 'observe', 'snapshot', 'dialog', 'sleep', 'wake', 'upload'])
const SUPPORTED_DIRECT_VERBS = new Set(['observe', 'snapshot', 'dialog', 'batch', 'url', 'title', 'click', 'fill', 'type', 'press', 'wait', 'goto'])
const DEFAULT_DIRECT_VERBS = new Set(SUPPORTED_DIRECT_VERBS)
function configuredDirectVerbs() {
  const raw = process.env.ROAMI_CHROME_DIRECT_VERBS
  if (raw == null) return DEFAULT_DIRECT_VERBS
  const trimmed = raw.trim().toLowerCase()
  if (!trimmed || trimmed === '0' || trimmed === 'none' || trimmed === 'false') return new Set(['snapshot', 'dialog', 'batch'])
  const verbs = new Set(['snapshot', 'dialog', 'batch'])
  for (const part of trimmed.split(',')) {
    const v = part.trim()
    if (SUPPORTED_DIRECT_VERBS.has(v)) verbs.add(v)
  }
  return verbs
}

const MUTATING_VERBS = new Set(['goto', 'click', 'fill', 'type', 'press', 'upload', 'eval', 'dialog', 'batch'])
const VALID_CONTROL_REASONS = new Set(['manual_takeover', 'captcha_challenge', 'permission_prompt', 'login_required'])

const runCatalog = promisify(execFile)
async function catalogEvent(event) {
  const binary = process.env.ROAMI_CHROME_CATALOG_BIN
  if (!binary) return { entries: {}, policies: { agent: { maxTabs: 20, sleepAfterSeconds: 120, closeAfterSeconds: 600 }, human: { maxTabs: 0, sleepAfterSeconds: 1800, closeAfterSeconds: 0 } } }
  try {
    const { stdout } = await runCatalog(binary, ['chrome', '_tab-event', JSON.stringify(event)], { timeout: 5000, maxBuffer: 4 * 1024 * 1024 })
    return JSON.parse(stdout)
  } catch (error) {
    const stderr = String(error.stderr || '')
    const uic = stderr.match(/CHROME_USER_IN_CONTROL(?::[a-z_]+)?/)
    if (uic) throw new ChromeError(uic[0])
    if (stderr.includes('BROWSER_TAB_BUSY')) throw new ChromeError('CHROME_TARGET_IN_USE')
    throw error
  }
}

export async function maintenanceSafe(page) {
  try {
    const frames = typeof page.frames === 'function' ? page.frames() : [page]
    const protectedFrames = await Promise.all(frames.map(frame => frame.evaluate(() => {
    if (document.visibilityState === 'visible' || document.hasFocus()) return true
    if ([...document.querySelectorAll('audio,video')].some(e => !e.paused && !e.ended)) return true
    if (navigator.mediaSession?.playbackState === 'playing') return true
    return [...document.querySelectorAll('input,textarea,select,[contenteditable]')].some(e => {
      if (e.isContentEditable) return !!e.textContent.trim()
      if (e instanceof HTMLSelectElement) { const options = [...e.options]; return options.some(o => o.defaultSelected) ? options.some(o => o.selected !== o.defaultSelected) : e.selectedIndex !== 0 }
      if (e instanceof HTMLInputElement && (e.type === 'checkbox' || e.type === 'radio')) return e.checked !== e.defaultChecked
      if (e instanceof HTMLInputElement && e.type === 'file') return !!e.files.length
      return e.value !== e.defaultValue
    })
    })))
    return !protectedFrames.some(Boolean)
  } catch { return false }
}

// ── 纯工具函数：不依赖某一次调用的 flags/pos，daemon 内多条请求共用也安全 ──────────────

function parseArgs(argv) {
  const verb = argv[0] || 'help'
  const rest = argv.slice(1)
  const flags = {}
  const pos = []
  const booleanFlags = new Set(['full', 'fast', 'fresh', 'mobile', 'no-retry', 'no-focus', 'no-start', 'only-if-background', 'interactive'])
  for (let i = 0; i < rest.length; i++) {
    const a = rest[i]
    if (a.startsWith('--')) {
      const name = a.slice(2)
      if (booleanFlags.has(name)) flags[name] = true
      else flags[name] = rest[++i]
    }
    else pos.push(a)
  }
  return { verb, flags, pos }
}
const num = (x, d) => {
  const n = Number(x)
  return Number.isFinite(n) ? n : d
}
const parseViewport = (value) => {
  const m = String(value || '').match(/^(\d+)x(\d+)$/)
  return m ? { width: Number(m[1]), height: Number(m[2]) } : null
}
const parseClip = (value) => {
  const m = String(value || '').match(/^(\d+),(\d+),(\d+),(\d+)$/)
  return m ? { x: Number(m[1]), y: Number(m[2]), width: Number(m[3]), height: Number(m[4]) } : null
}
const imageType = (file) => /\.(jpe?g)$/i.test(file) ? 'jpeg' : 'png'
// 手机模式设备档（与 Web 镜像 BrowserView.tsx 保持一致）。--device <名> 选机型，
// --mobile 等价于 --device iphone。维度为 CSS 像素视口，scale=dpr，ua 触发移动版站点。
const DEVICES = {
  iphone: { width: 390, height: 844, scale: 3, ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1' },
  'iphone-se': { width: 375, height: 667, scale: 2, ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1' },
  pixel: { width: 412, height: 915, scale: 2.625, ua: 'Mozilla/5.0 (Linux; Android 14; Pixel 7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36' },
  ipad: { width: 820, height: 1180, scale: 2, ua: 'Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1' },
}
const resolveDevice = (flags, fail) => {
  if (flags.device) return DEVICES[flags.device] || fail('未知设备: ' + flags.device + '（可选: ' + Object.keys(DEVICES).join(', ') + '）')
  if (flags.mobile) return DEVICES.iphone
  return null
}
const withTimeout = async (promise, ms, label) => {
  if (!ms) return promise
  let timer
  try {
    return await Promise.race([promise, new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error(`${label} timeout after ${ms}ms`)), ms)
    })])
  } finally { clearTimeout(timer) }
}
const settleMs = (flags) => num(flags.wait || flags.settle, 0)
const chromeExecutable = () => {
  const candidates = [
    process.env.CHROME_BIN,
    '/opt/google/chrome/chrome',
    '/usr/bin/google-chrome',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/Applications/Chromium.app/Contents/MacOS/Chromium',
  ].filter(Boolean)
  return candidates.find((p) => existsSync(p))
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
// Explicit zero disables operation and encoding deadlines; transport connection probes stay bounded.
const effectiveTimeoutMs = (verb, timeoutMs) => timeoutMs === 0 ? 0 : verb === 'record' ? Math.max(timeoutMs, 60000) : timeoutMs

// 选中目标标签后把它前置（真实 CDP Target.activateTarget，不只是选中）——Web 镜像面板的
// 「前台标签跟随」（见 internal/remote/browser/screencast.go 的 /json 顺序兜底）靠的正是标签被前置
// 这件事本身，agent 操作到哪，面板就跟到哪。前置失败（标签刚好被关掉等）不影响后续真正的
// 操作，吞掉即可。
// Chrome 自己的界面也是一个 page：地址栏下拉 chrome://omnibox-popup.top-chrome/、
// 标签搜索、侧边栏。它们混在 ctx.pages() 里，chrome tabs 会多列几行，更要命的是
// pages[0] 可能就是其中一个——那 chrome goto/text 就操作到浏览器界面上去了。
// 与后端 isUserTab（internal/remote/browser/browser.go）同一条规矩。
function userPages(pages) {
  return pages.filter((p) => {
    const u = (p.url() || '').toLowerCase()
    if (u.startsWith('devtools://') || u.startsWith('chrome-untrusted://')) return false
    return !(u.startsWith('chrome://') && u.slice('chrome://'.length).split('/')[0].includes('top-chrome'))
  })
}

async function pick(pages, flags, fail) {
  const p = await pickPage(pages, flags, fail)
  await p.bringToFront().catch(() => {})
  return p
}
async function targetIdentity(page) {
  const session = await page.context().newCDPSession(page)
  try {
    const { targetInfo } = await session.send('Target.getTargetInfo')
    return targetInfo.targetId
  } finally {
    await session.detach().catch(() => {})
  }
}
async function pickPage(pages, flags, fail) {
  if (flags.target != null) {
    if (flags.tab != null || flags.url) return fail('CHROME_TARGET_SELECTION_CONFLICT')
    if (!/^[A-Za-z0-9_-]{1,128}$/.test(flags.target)) return fail('CHROME_TARGET_INVALID')
    for (const page of pages) {
      if (await targetIdentity(page).catch(() => null) === flags.target) return page
    }
    return fail('CHROME_TARGET_NOT_FOUND')
  }
  if (flags.tab != null) return pages[Number(flags.tab)] || fail('无此 tab #' + flags.tab)
  if (flags.url) return pages.find((x) => x.url().includes(flags.url)) || fail('无匹配 url 的 tab: ' + flags.url)
  return pages[0] || fail('当前没有打开的 tab（先 chrome new <url>）')
}

// ── --fresh 截图：临时干净 Chrome，与共享 daemon/CDP 连接无关，不占 daemon ──────────────

async function freshScreenshot(flags, pos, timeoutMs, io) {
  const fail = (m) => { throw new ChromeError(m) }
  const to = timeoutMs
  const f = pos[0] || 'screenshot.png'
  const target = flags.goto || flags.open || flags.url || pos[1] || 'about:blank'
  const device = resolveDevice(flags, fail)
  const vp = parseViewport(flags.viewport) || (device ? { width: device.width, height: device.height } : { width: 1280, height: 800 })
  const type = imageType(f)
  const quality = type === 'jpeg' ? num(flags.quality, 85) : undefined
  let fresh
  try {
    const { chromium } = await import('playwright-core')
    const chromeBin = chromeExecutable()
    const launch = chromeBin ? { executablePath: chromeBin } : { channel: 'chrome' }
    fresh = await chromium.launch({ ...launch, headless: true, args: ['--no-sandbox', '--disable-dev-shm-usage'], timeout: to })
    const context = await fresh.newContext({
      viewport: vp,
      ignoreHTTPSErrors: true, // 同 withInsecureTLS：自签 HTTPS（含 ttmux 自己）不该停在拦截页
      deviceScaleFactor: num(flags.scale, device ? device.scale : 1),
      ...(device ? { userAgent: device.ua, isMobile: true, hasTouch: true } : {}),
    })
    const p = await context.newPage()
    await p.goto(target, { waitUntil: flags.waitUntil || 'domcontentloaded', timeout: to })
    if (settleMs(flags) > 0) await p.waitForTimeout(settleMs(flags))
    await withTimeout(p.screenshot({ path: f, fullPage: !!flags.full, type, quality, timeout: to }), to ? to + 1000 : 0, 'fresh screenshot')
    io.log(f)
    await fresh.close()
  } catch (e) {
    await fresh?.close().catch(() => {})
    throw new ChromeError(e.message)
  }
}

// 自签证书：ttmux 自己就跑在自签 HTTPS 上，不放过证书错误就会停在「您的连接不是私密连接」
// 拦截页上，连自己的 Web UI 都驱动不了。按 CDP 逐标签放行（Security 域是会话级的），而不是给
// Chrome 加启动开关——那台 Chrome 可能是后端起的，启动开关这时根本轮不到我们加，
// 而且它一加就是整个浏览器全站放行，把镜像里的正常上网也一起松掉了。
async function withInsecureTLS(ctx, page, action) {
  let session
  try {
    session = await ctx.newCDPSession(page)
    await session.send('Security.enable') // 少这一句 setIgnoreCertificateErrors 会静默无效（返回 {} 但照拦）
    await session.send('Security.setIgnoreCertificateErrors', { ignore: true })
  } catch {} // 老版本 Chrome 不支持就算了，导航照走（顶多停在拦截页）
  try { return await action() } finally { if (session) await Promise.race([session.detach().catch(() => {}), sleep(250)]) }
}

const screenshotSessions = new WeakMap()

async function cdpScreenshot(page, flags, file, timeoutMs) {
  const device = resolveDevice(flags, message => { throw new ChromeError(message) })
  const viewport = device || parseViewport(flags.viewport)
  let session = screenshotSessions.get(page)
  if (!session) {
    session = await page.context().newCDPSession(page)
    // Full-page capture also overrides metrics; retain one owner per live page.
    screenshotSessions.set(page, session)
    page.once('close', () => {
      screenshotSessions.delete(page)
      session.detach().catch(() => {})
    })
  }
  let original
  try {
    if (viewport || flags.full) {
      const { result } = await session.send('Runtime.evaluate', {
        expression: `({width:innerWidth,height:innerHeight,deviceScaleFactor:devicePixelRatio,
          screenWidth:screen.width,screenHeight:screen.height,userAgent:navigator.userAgent,
          touchPoints:navigator.maxTouchPoints,mobile:/Android|iPhone|iPad|Mobile/i.test(navigator.userAgent)})`,
        returnByValue: true,
      })
      original = result.value
    }
    if (viewport) {
      await session.send('Emulation.setDeviceMetricsOverride', {
        width: viewport.width, height: viewport.height,
        deviceScaleFactor: device ? num(flags.scale, device.scale) : original.deviceScaleFactor,
        mobile: !!device, screenWidth: viewport.width, screenHeight: viewport.height,
      })
      if (device) {
        await session.send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 5 })
        await session.send('Emulation.setUserAgentOverride', { userAgent: device.ua })
      }
    }
    if (settleMs(flags) > 0) await page.waitForTimeout(settleMs(flags))
    const params = { format: imageType(file), fromSurface: true, captureBeyondViewport: !!flags.full }
    if (params.format === 'jpeg') params.quality = num(flags.quality, 85)
    const clip = parseClip(flags.clip)
    if (clip) params.clip = { ...clip, scale: 1 }
    else if (flags.full) {
      const metrics = await session.send('Page.getLayoutMetrics')
      const size = metrics.cssContentSize || metrics.contentSize
      params.clip = { x: 0, y: 0, width: Math.ceil(size.width), height: Math.ceil(size.height), scale: 1 }
    }
    const out = await withTimeout(session.send('Page.captureScreenshot', params), timeoutMs, 'CDP screenshot')
    await writeFile(file, Buffer.from(out.data, 'base64'))
  } finally {
    if (original) {
      // Restore the rendered viewport, including overrides owned by a live mirror connection.
      const { userAgent, touchPoints, ...metrics } = original
      if (metrics.mobile) { metrics.width = metrics.screenWidth; metrics.height = metrics.screenHeight }
      await session.send('Emulation.setDeviceMetricsOverride', metrics).catch(() => {})
      if (device) {
        await session.send('Emulation.setTouchEmulationEnabled', { enabled: touchPoints > 0, ...(touchPoints > 0 ? { maxTouchPoints: touchPoints } : {}) }).catch(() => {})
        await session.send('Emulation.setUserAgentOverride', { userAgent }).catch(() => {})
      }
    }
  }
}

// ── 主动词分发：操作一条已连好的 CDP browser。daemon 与一次性冷启动路径共用 ─────────────

function navigationWait(flags) {
  const value = flags['wait-until'] || 'load'
  if (!['load', 'domcontentloaded', 'commit'].includes(value)) throw new ChromeError('CHROME_NAVIGATION_WAIT_INVALID')
  return value
}

async function navigate(page, url, options) {
  try { return await page.goto(url, options) } catch (error) {
    // A rejected network request is known; cancellation or a lost CDP connection is not.
    const failure = /^page\.goto: net::ERR_(NAME_NOT_RESOLVED|CONNECTION_TIMED_OUT|CONNECTION_REFUSED|CONNECTION_RESET|CONNECTION_CLOSED|ADDRESS_UNREACHABLE|INTERNET_DISCONNECTED|NETWORK_CHANGED|PROXY_CONNECTION_FAILED|TUNNEL_CONNECTION_FAILED|EMPTY_RESPONSE|SSL_PROTOCOL_ERROR|CERT_AUTHORITY_INVALID|CERT_DATE_INVALID) at /.exec(error.message)
    if (failure) throw new ChromeError('CHROME_NAVIGATION_' + failure[1])
    throw error
  }
}

async function executeVerb(browser, verb, flags, pos, timeoutMs, io, browserId) {
  const fail = (m) => { throw new ChromeError(m) }
  const to = timeoutMs
  if (flags['expected-browser'] != null && browserId !== flags['expected-browser']) fail('CHROME_BROWSER_CHANGED')
  const settle = () => settleMs(flags)
  const ctx = browser.contexts()[0] || (await browser.newContext())
  const pages = userPages(ctx.pages())
  let selected
  const pickHere = async () => {
    if (selected) return selected
    if (flags['expected-scene'] != null) {
      if (!/^[a-f0-9]{64}$/.test(flags['expected-scene'])) fail('CHROME_SCENE_INVALID')
      selected = await pickPage(pages, flags, fail)
      const current = await observePage(selected, undefined, { timeoutMs: to })
      const expected = flags['expected-scene']
      if (current.signature !== expected && !(verb === 'goto' && current.navigationSignature === expected)) fail('CHROME_SCENE_CHANGED')
      if (!flags['no-focus']) await selected.bringToFront().catch(() => {})
    } else selected = flags['no-focus'] ? await pickPage(pages, flags, fail) : await pick(pages, flags, fail)
    return selected
  }

  switch (verb) {
    case 'goto': { const p = await pickHere(); await withInsecureTLS(ctx, p, () => navigate(p, pos[0], { waitUntil: navigationWait(flags), timeout: to })); io.log({ url: p.url(), title: await withTimeout(p.title(), 3000, 'navigation title').catch(() => '') }); break }
    case 'url': io.log((await pickHere()).url()); break
    case 'title': io.log(await (await pickHere()).title()); break
    case 'click': await (await pickHere()).click(pos[0], { timeout: to }); io.log('ok'); break
    case 'upload': {
      uploadArguments(flags, pos)
      const result = await withUploadFile(pos[1], { root: flags['file-root'], maxBytes: flags['max-file-bytes'], sha256: flags['expected-file-sha256'] }, async (snapshot, file) => {
        const input = (await pickHere()).locator(pos[0])
        try {
          await input.waitFor({ state: 'attached', timeout: to })
          if (await input.count() !== 1 || !await input.evaluate(element => element.tagName === 'INPUT' && element.type === 'file' && !element.webkitdirectory && !element.disabled)) throw new Error('invalid input')
        } catch { throw new ChromeError('CHROME_UPLOAD_INPUT_INVALID') }
        // Pages can read the File after this call's temporary snapshot is removed.
        await input.setInputFiles({ name: file.name, buffer: await readFile(snapshot) }, { timeout: to })
        return { selected: true, needsVerification: true, file }
      })
      io.log(result)
      break
    }
    case 'fill': await (await pickHere()).fill(pos[0], pos[1] ?? '', { timeout: to }); io.log('ok'); break
    case 'type': await (await pickHere()).type(pos[0], pos[1] ?? '', { timeout: to }); io.log('ok'); break
    case 'press': { const p = await pickHere(); if (pos.length > 1) await p.press(pos[0], pos[1], { timeout: to }); else await p.keyboard.press(pos[0]); io.log('ok'); break }
    case 'text': io.log(await (await pickHere()).innerText(pos[0] || 'body', { timeout: to })); break
    case 'attr': io.log(await (await pickHere()).getAttribute(pos[0], pos[1], { timeout: to })); break
    case 'html': { const p = await pickHere(); io.log(pos[0] ? await p.locator(pos[0]).first().evaluate((e) => e.outerHTML) : await p.content()); break }
    case 'eval': { const r = await (await pickHere()).evaluate(pos[0]); io.log(r === undefined ? 'undefined' : r); break }
    case 'wait': await (await pickHere()).waitForSelector(pos[0], { timeout: to }); io.log('ok'); break
    case 'screenshot': case 'shot': {
      const f = pos[0] || 'screenshot.png'
      const p = await pickHere()
      const sized = !!(flags.viewport || flags.device || flags.mobile)
      if (flags.fast || sized) {
        await cdpScreenshot(p, flags, f, to)
      } else {
        if (settle() > 0) await p.waitForTimeout(settle())
        const type = imageType(f)
        const quality = type === 'jpeg' ? num(flags.quality, 85) : undefined
        try {
          await withTimeout(p.screenshot({ path: f, fullPage: !!flags.full, clip: parseClip(flags.clip), type, quality, timeout: to }), to ? to + 1000 : 0, 'screenshot')
        } catch {
          await cdpScreenshot(p, flags, f, to)
        }
      }
      io.log(f)
      break
    }
    case 'pdf': { const f = pos[0] || 'page.pdf'; await (await pickHere()).pdf({ path: f }); io.log(f); break }
    case 'observe': io.log(await observePage(await pickHere(), flags.screenshot, { timeoutMs: to })); break
    case 'sleep': case 'wake': {
      const page = await pickHere()
      if (verb === 'sleep' && (!flags.target || !flags['no-focus'] || !(await withTimeout(maintenanceSafe(page), to, 'background sleep check').catch(() => false)))) fail('CHROME_TARGET_IN_USE')
      const session = await ctx.newCDPSession(page)
      try { await session.send('Page.setWebLifecycleState', { state: verb === 'sleep' ? 'frozen' : 'active' }) } finally { await session.detach() }
      io.log('ok'); break
    }
    case 'close': {
      if (flags['only-if-background'] && (!flags.target || !flags['no-focus'])) fail('CHROME_TARGET_SELECTION_CONFLICT')
      const page = await pickHere()
      if (flags['only-if-background'] && !(await withTimeout(maintenanceSafe(page), to, 'background close check').catch(() => false))) fail('CHROME_TARGET_IN_USE')
      await page.close(); io.log('ok'); break
    }
    default: fail('未知命令: ' + verb)
  }
}

// 虚拟光标：往被录制页注入轻量脚本，画一个跟随 mousemove 的光点 + mousedown 涟漪。与 Web
// 镜像面板注入的是同一份脚本（见 internal/remote/browser/screencast.go 的 cursorScript），靠
// window.__bladeCur 幂等守卫——面板和录制同时挂在同一页面时不会重复注入。单独录制（没人开着
// 镜像面板围观）时，这份注入让产出的视频里依然能看清点在哪、有没有反应。
const cursorScript = `(() => {
  if (window.__bladeCur) return; window.__bladeCur = 1;
  const cur = document.createElement('div');
  cur.style.cssText = 'position:fixed;left:0;top:0;z-index:2147483647;width:14px;height:14px;' +
    'margin:-7px 0 0 -7px;border-radius:50%;background:radial-gradient(circle,#4d9bff 0%,#1f6feb 60%,rgba(31,111,235,0) 100%);' +
    'box-shadow:0 0 10px 3px rgba(31,111,235,.6);pointer-events:none;opacity:0;transition:opacity .3s;will-change:transform';
  const style = document.createElement('style');
  style.textContent = '@keyframes __bladeRip{from{transform:scale(.35);opacity:.95}to{transform:scale(2.4);opacity:0}}';
  const mount = () => {
    (document.head || document.documentElement).appendChild(style);
    (document.body || document.documentElement).appendChild(cur);
  };
  if (document.body) mount(); else addEventListener('DOMContentLoaded', mount);
  let hideTimer;
  let suppressUntil = 0;
  window.__bladeCurHide = (ms) => { suppressUntil = Date.now() + (ms || 1200); cur.style.opacity = '0'; };
  const show = (x, y) => {
    if (Date.now() < suppressUntil) return;
    cur.style.transform = 'translate(' + x + 'px,' + y + 'px)';
    cur.style.opacity = '1';
    clearTimeout(hideTimer);
    hideTimer = setTimeout(() => { cur.style.opacity = '0'; }, 2000);
  };
  addEventListener('mousemove', (e) => show(e.clientX, e.clientY), { capture: true, passive: true });
  addEventListener('mousedown', (e) => {
    if (Date.now() < suppressUntil) return;
    show(e.clientX, e.clientY);
    const rip = document.createElement('div');
    rip.style.cssText = 'position:fixed;z-index:2147483646;left:' + (e.clientX - 12) + 'px;top:' + (e.clientY - 12) +
      'px;width:24px;height:24px;border-radius:50%;border:3px solid #1f6feb;pointer-events:none;' +
      'animation:__bladeRip .5s ease-out forwards';
    (document.body || document.documentElement).appendChild(rip);
    setTimeout(() => rip.remove(), 600);
  }, { capture: true, passive: true });
})()`

// ── Recorder：把某个标签的画面录成 mp4。daemon 里跨 `record start`/`record stop` 两次独立
// 调用持有状态（这两条命令是两个分开的一次性冷启动进程，靠 daemon 常驻才能把状态接起来）。
//
// 帧来自独立的 CDP screencast 会话（固定质量/分辨率，不受镜像面板自适应码率影响，也不影响
// 它——两条会话各自独立）。CDP 是变化驱动：画面静止时不吐帧，所以按「下一帧到达间隔」给上一
// 帧定时长（超过 500ms 的间隔截断到 500ms，压掉「等页面加载」的死时间，不然一段静止 10 秒的
// 页面会占掉 10 秒视频却什么信息量都没有）。最后用 ffmpeg 的 concat 变时长图片序列一次性编码，
// 每帧过一遍 scale+pad 滤镜统一画布尺寸——录制过程中如果镜像面板改了这个标签的视口大小（同一
// 个 CDP target，视口覆盖是后写者赢），各帧原始尺寸可能不一致，统一到画布尺寸后 concat 才能正
// 常编码，不需要按尺寸分段再拼接。
const RECORD_FRAME_GAP_CAP_MS = 500
const RECORD_STOP_GRACE_MS = 500 // 停止后再等一下，把最后一个动作的异步渲染截进去，不掐在半截
const RECORD_WIDTH = 1280
const RECORD_HEIGHT = 800

class Recorder {
  constructor() { this.active = false; this.cs = null; this.tmpDir = null; this.frames = []; this.outPath = null }
  isActive() { return this.active }
  async handle(browser, flags, pos, fail, io) {
    const sub = pos[0]
    if (sub === 'start') {
      if (this.active) fail('已经在录制：' + this.outPath + '（先 record stop）')
      const outPath = resolveRecordPath(pos[1], fail)
      const ctx = browser.contexts()[0] || (await browser.newContext())
      const page = await pick(userPages(ctx.pages()), flags, fail)
      await this._start(ctx, page, outPath, fail)
      io.log({ recording: true, path: outPath })
      return
    }
    if (sub === 'stop') {
      if (!this.active) fail('当前没有在录制')
      const outPath = await this._stop(fail, num(flags.timeout, 15000))
      io.log({ recording: false, path: outPath })
      return
    }
    if (sub === 'status') {
      io.log({ recording: this.active, path: this.active ? this.outPath : null, frames: this.frames.length })
      return
    }
    fail('record 用法: record start <path.mp4> | record stop | record status')
  }
  async _start(ctx, page, outPath, fail) {
    this.tmpDir = await mkdtemp(join(tmpdir(), 'ttmux-record-'))
    this.frames = []
    this.outPath = outPath
    try {
      this.cs = await ctx.newCDPSession(page)
    } catch (e) {
      throw new ChromeError('录制会话建立失败: ' + e.message)
    }
    this.cs.on('Page.screencastFrame', (frame) => this._onFrame(frame).catch(() => {}))
    await this.cs.send('Page.addScriptToEvaluateOnNewDocument', { source: cursorScript }).catch(() => {})
    await this.cs.send('Runtime.evaluate', { expression: cursorScript }).catch(() => {})
    await this.cs.send('Page.startScreencast', {
      format: 'jpeg', quality: 50, maxWidth: RECORD_WIDTH, maxHeight: RECORD_HEIGHT, everyNthFrame: 2,
    })
    this.active = true
  }
  async _onFrame(frame) {
    const idx = this.frames.length
    const file = join(this.tmpDir, `f${String(idx).padStart(6, '0')}.jpg`)
    writeFileSync(file, Buffer.from(frame.data, 'base64'))
    this.frames.push({ file, ts: Date.now() })
    await this.cs.send('Page.screencastFrameAck', { sessionId: frame.sessionId }).catch(() => {})
  }
  async _stop(fail, timeoutMs = 0) {
    this.active = false
    const cs = this.cs
    const frames = this.frames
    const tmpDir = this.tmpDir
    const outPath = this.outPath
    this.cs = null
    try { await cs.send('Page.stopScreencast') } catch {}
    await sleep(RECORD_STOP_GRACE_MS) // 让最后一个动作的异步渲染多来一帧
    // screencast 是变化驱动：整段录制期间页面如果一直没有重绘（开始录制后立刻就 stop、或者
    // 就是在盯着一个静态页面看），可能一帧都没有——实测确会出现。与其报错让这段录制白录，
    // 不如退化成单帧兜底：录制结束时截一张当前画面权当只有一帧的视频，好过什么都没有。
    if (frames.length === 0) {
      try {
        const shot = await cs.send('Page.captureScreenshot', { format: 'jpeg', quality: 50 })
        const file = join(tmpDir, 'f000000.jpg')
        writeFileSync(file, Buffer.from(shot.data, 'base64'))
        frames.push({ file, ts: Date.now() })
      } catch {}
    }
    try { await cs.detach() } catch {}
    if (frames.length === 0) {
      await rm(tmpDir, { recursive: true, force: true }).catch(() => {})
      fail('没有捕获到任何画面帧（标签一直静止/不可见？）')
    }
    const listPath = join(tmpDir, 'list.txt')
    const lines = []
    for (let i = 0; i < frames.length; i++) {
      const next = frames[i + 1]
      const gapMs = next ? next.ts - frames[i].ts : RECORD_STOP_GRACE_MS
      const durS = Math.min(gapMs, RECORD_FRAME_GAP_CAP_MS) / 1000
      lines.push(`file '${frames[i].file.replace(/'/g, "'\\''")}'`, `duration ${durS.toFixed(3)}`)
    }
    lines.push(`file '${frames[frames.length - 1].file.replace(/'/g, "'\\''")}'`) // ffmpeg concat 的最后一帧要再列一次，否则最后一条 duration 不生效
    writeFileSync(listPath, lines.join('\n') + '\n')

    const finalOut = join(tmpDir, 'out.mp4')
    const vf = `scale=${RECORD_WIDTH}:${RECORD_HEIGHT}:force_original_aspect_ratio=decrease,pad=${RECORD_WIDTH}:${RECORD_HEIGHT}:(ow-iw)/2:(oh-ih)/2,format=yuv420p`
    await runFFmpeg(['-y', '-f', 'concat', '-safe', '0', '-i', listPath, '-vf', vf, '-vsync', 'vfr', '-movflags', '+faststart', finalOut], fail, timeoutMs)

    await mkdir(dirname(outPath), { recursive: true }).catch(() => {})
    // 原子写入：先落到目标同目录的临时文件（ffmpeg 输出在系统临时目录，与 outPath 大概率不同
    // 文件系统，rename 会因 EXDEV 失败，所以先 copy 到同目录再 rename）再 rename，中途失败/被
    // 杀不会留一个半成品占住最终路径。
    const stagedOut = outPath + '.tmp'
    await rm(stagedOut, { force: true }).catch(() => {})
    await copyFile(finalOut, stagedOut)
    await rename(stagedOut, outPath)
    await rm(tmpDir, { recursive: true, force: true }).catch(() => {})
    return outPath
  }
}

function resolveRecordPath(raw, fail) {
  if (!raw) fail('record start 需要输出文件路径，如: record start out.mp4')
  let p = resolve(raw) // 相对路径按 daemon 已 chdir 到的客户端 cwd 解析，与截图的路径语义一致
  if (extname(p).toLowerCase() !== '.mp4') p += '.mp4'
  return p
}

function runFFmpeg(args, fail, timeoutMs) {
  return new Promise((resolvePromise, reject) => {
    let proc
    try {
      proc = spawn('ffmpeg', args, { stdio: ['ignore', 'ignore', 'pipe'] })
    } catch (e) {
      reject(new ChromeError('未找到 ffmpeg，录制需要系统装有 ffmpeg: ' + e.message))
      return
    }
    let stderr = ''
    proc.stderr.on('data', (c) => { stderr += c.toString('utf8'); if (stderr.length > 8192) stderr = stderr.slice(-8192) })
    proc.on('error', (e) => reject(new ChromeError('ffmpeg 启动失败（是否已安装？）: ' + e.message)))
    const watchdog = timeoutMs ? setTimeout(() => { proc.kill('SIGKILL') }, Math.max(timeoutMs, 60000)) : null
    proc.on('close', (code) => {
      clearTimeout(watchdog)
      if (code === 0) resolvePromise()
      else reject(new ChromeError('ffmpeg 编码失败(code ' + code + '): ' + stderr.slice(-500)))
    })
  })
}

// ── Session：daemon 里跨请求复用的 CDP 连接（一次性冷启动路径也走它，只是活不过一条命令） ──

class Session {
  constructor({ discover = discoverBrowser, connect = connectTarget, control = ScopedCDP.connect, connectDirect = DirectCdpSession.connect, catalog = catalogEvent } = {}) {
    this.browser = null; this.cdp = ''; this.browserId = ''; this.recorder = new Recorder()
    this.discover = discover
    this.connect = connect
    this.control = control
    this.connectDirect = connectDirect
    this.catalog = catalog
    this.controlSocket = null
    this.controlUrl = ''
    this.targetId = ''
    this.recordingBrowser = null
    this.connections = new Map()
    this.directSessions = new Map()
    this.refRegistry = new RefRegistry()
  }
  async directSessionFor(discovered, cdp, targetId, timeoutMs) {
    const key = JSON.stringify([cdp, discovered.id, targetId])
    const refKey = `${discovered.id}:${targetId}`
    let direct = this.directSessions.get(key)
    if (direct && !direct._closed) return direct
    direct = await this.connectDirect(discovered.websocketUrl, { targetId, timeoutMs: timeoutMs > 0 ? timeoutMs : 15000 })
    this.directSessions.set(key, direct)
    direct.on?.('Page.frameNavigated', ev => {
      if (!ev?.params?.frame?.parentId) this.refRegistry.invalidate(refKey)
    })
    const cleanup = () => {
      if (this.directSessions.get(key) === direct) this.directSessions.delete(key)
      this.refRegistry.invalidate(refKey)
    }
    direct.socket?.once?.('close', cleanup)
    return direct
  }
  shouldUseDirect(verb, pos) {
    if (verb === 'snapshot' || verb === 'dialog' || verb === 'batch') return true
    if ((verb === 'click' || verb === 'fill' || verb === 'type') && isRefSelector(pos[0])) return true
    if (verb === 'press' && pos.length > 1 && isRefSelector(pos[0])) return true
    // Preserve custom Playwright mocks injected by legacy unit tests unless connectDirect was also overridden.
    if (this.connect !== connectTarget && this.connectDirect === DirectCdpSession.connect) return false
    if (!configuredDirectVerbs().has(verb)) return false
    if (verb === 'click' || verb === 'fill' || verb === 'type' || verb === 'wait') return isDirectCssSelector(pos[0])
    if (verb === 'press' && pos.length > 1) return isDirectCssSelector(pos[0])
    return true
  }
  async runDirectVerb(direct, verb, flags, pos, timeoutMs, io, refKey, browserId, stdinText = '') {
    const to = effectiveTimeoutMs(verb, timeoutMs)
    if (flags['expected-scene'] != null) {
      const expected = String(flags['expected-scene'])
      if (!/^[a-f0-9]{64}$/.test(expected)) throw new ChromeError('CHROME_SCENE_INVALID')
      const current = await observeDirectPage(direct, null, { timeoutMs: to })
      if (current.signature !== expected && !(verb === 'goto' && current.navigationSignature === expected)) {
        throw new ChromeError('CHROME_SCENE_CHANGED')
      }
    }
    if (!flags['no-focus']) {
      await direct.send('Page.bringToFront', {}, { timeoutMs: to > 0 ? Math.min(to, 3000) : 3000 }).catch(() => {})
    }
    switch (verb) {
      case 'snapshot': {
        const snap = await captureSnapshot(direct, {
          interactive: !!flags.interactive,
          maxChars: num(flags['max-chars'], 12000),
          timeoutMs: to,
        })
        this.refRegistry.set(refKey, snap)
        io.log({ content: snap.content, truncated: snap.truncated, epoch: snap.epoch, refCount: snap.refs.size, targetId: direct.targetId, browserId })
        return
      }
      case 'dialog': {
        const action = String(pos[0] || 'accept').toLowerCase()
        if (!['accept', 'dismiss'].includes(action)) throw new ChromeError('dialog 需要 accept 或 dismiss')
        await direct.handleDialog(action === 'accept', pos[1] ?? '')
        io.log('ok')
        return
      }
      case 'observe':
        io.log(await observeDirectPage(direct, flags.screenshot, { timeoutMs: to }))
        return
      case 'url':
        io.log(await direct.evaluate('location.href', { timeoutMs: to }))
        return
      case 'title':
        io.log(await direct.evaluate('document.title', { timeoutMs: to }))
        return
      case 'click':
        await directClick(direct, this.refRegistry, refKey, pos[0], { timeoutMs: to })
        io.log('ok')
        return
      case 'fill':
        await directFill(direct, this.refRegistry, refKey, pos[0], pos[1] ?? '', { timeoutMs: to })
        io.log('ok')
        return
      case 'type':
        await directType(direct, this.refRegistry, refKey, pos[0], pos[1] ?? '', { timeoutMs: to })
        io.log('ok')
        return
      case 'press':
        await directPress(direct, this.refRegistry, refKey, pos[0], pos.length > 1 ? pos[1] : undefined, { timeoutMs: to })
        io.log('ok')
        return
      case 'wait':
        await directWait(direct, pos[0], { timeoutMs: to })
        io.log('ok')
        return
      case 'goto': {
        this.refRegistry.invalidate(refKey)
        const result = await directGoto(direct, pos[0], { waitUntil: navigationWait(flags), timeoutMs: to })
        io.log(result)
        return result
      }
      case 'batch': {
        const rawSteps = pos[0] || stdinText
        const maxSteps = num(flags['max-steps'], DEFAULT_MAX_BATCH_STEPS)
        const handlers = {
          goto: async (step, { remainingMs }) => {
            this.refRegistry.invalidate(refKey)
            return directGoto(direct, step.url, { waitUntil: step.waitUntil || 'load', timeoutMs: remainingMs })
          },
          snapshot: async (step, { remainingMs }) => {
            const snap = await captureSnapshot(direct, {
              interactive: !!step.interactive,
              maxChars: step.maxChars ?? 12000,
              timeoutMs: remainingMs,
            })
            this.refRegistry.set(refKey, snap)
            return { content: snap.content, truncated: snap.truncated, epoch: snap.epoch, refCount: snap.refs.size }
          },
          observe: (step, { remainingMs }) => observeDirectPage(direct, step.screenshot || null, { timeoutMs: remainingMs }),
          click: async (step, { remainingMs }) => { await directClick(direct, this.refRegistry, refKey, step.target, { timeoutMs: remainingMs }); return 'ok' },
          fill: async (step, { remainingMs }) => { await directFill(direct, this.refRegistry, refKey, step.target, step.value, { timeoutMs: remainingMs }); return 'ok' },
          type: async (step, { remainingMs }) => { await directType(direct, this.refRegistry, refKey, step.target, step.text, { timeoutMs: remainingMs }); return 'ok' },
          press: async (step, { remainingMs }) => {
            if (step.target) await directPress(direct, this.refRegistry, refKey, step.target, step.key, { timeoutMs: remainingMs })
            else await directPress(direct, this.refRegistry, refKey, step.key, undefined, { timeoutMs: remainingMs })
            return 'ok'
          },
          wait: async (step, { remainingMs }) => { await directWait(direct, step.selector, { timeoutMs: remainingMs }); return 'ok' },
          url: (step, { remainingMs }) => direct.evaluate('location.href', { timeoutMs: remainingMs }),
          title: (step, { remainingMs }) => direct.evaluate('document.title', { timeoutMs: remainingMs }),
          dialog: async (step, { remainingMs }) => { await direct.handleDialog(step.action === 'accept', step.promptText ?? '', { timeoutMs: remainingMs }); return 'ok' },
        }
        try {
          const batchOut = await executeBatch(rawSteps, handlers, { timeoutMs: to, maxSteps })
          io.log(batchOut)
        } catch (err) {
          if (err?.failedStep) {
            const label = err.failedStep.as ? ` (${err.failedStep.as})` : ''
            throw new ChromeError(`batch step #${err.failedStep.index} [${err.failedStep.op}${label}] failed after ${err.completedSteps} completed: ${err.message}`)
          }
          throw err
        }
        return
      }
      default:
        throw new ChromeError(`unsupported direct verb: ${verb}`)
    }
  }
  async browserFor(cdp, targetId = '') {
    const discovered = await this.discover(cdp)
    for (const [key, cached] of this.connections) {
      if (!cached.browser.isConnected() || cached.cdp !== cdp || cached.browserId !== discovered.id) {
        if (cached.browser === this.recordingBrowser && cached.browser.isConnected()) continue
        this.connections.delete(key)
        try { await cached.browser.close() } catch {}
      }
    }
    const key = JSON.stringify([cdp, discovered.id, targetId])
    let cached = this.connections.get(key)
    if (!cached) {
      try {
        const browser = await this.connect(discovered.websocketUrl, targetId)
        cached = { browser, cdp, browserId: discovered.id, targetId }
        this.connections.set(key, cached)
      } catch (e) {
        throw new ChromeError('连不上 Chrome (' + cdp + '): ' + e.message)
      }
    }
    this.browser = cached.browser
    this.cdp = cdp
    this.browserId = discovered.id
    this.targetId = targetId
    return this.browser
  }
  async run(verb, flags, pos, timeoutMs, io, callerSessionId, stdinText = '') {
    const cdp = flags.cdp || process.env.TTMUX_CHROME_CDP || 'http://127.0.0.1:9222'
    const fail = message => { throw new ChromeError(message) }
    if (verb === 'record' && pos[0] !== 'start') {
      await this.recorder.handle(this.recordingBrowser, flags, pos, fail, io)
      if (!this.recorder.isActive()) {
        this.recordingBrowser = null
        if (this.recordingCatalog) await this.catalog({ action: 'finish', ...this.recordingCatalog, known: true })
        this.recordingCatalog = null
      }
      return
    }
    const discovered = await this.discover(cdp)
    if (flags['expected-browser'] != null && flags['expected-browser'] !== discovered.id) throw new ChromeError('CHROME_BROWSER_CHANGED')
    if (!this.controlSocket || this.controlUrl !== discovered.websocketUrl) {
      this.controlSocket?.close()
      const control = await this.control(discovered.websocketUrl)
      this.controlSocket = control
      this.controlUrl = discovered.websocketUrl
      control.onclose = () => { if (this.controlSocket === control) this.controlSocket = null }
    }
    const control = this.controlSocket
    if (verb === 'capabilities') {
      await control.request('Browser.getVersion')
      const targets = (await control.request('Target.getTargets')).targetInfos.filter(t => t.type === 'page' && userPages([{ url: () => t.url }]).length)
      const catalog = await this.catalog({ action: 'sync', browserId: discovered.id, targets: targets.map(t => t.targetId) })
      io.log({ version: 'roami-browser-v1', browserId: discovered.id, tabPolicies: catalog.policies, fileUpload: { maxBytes: MAX_FILE_UPLOAD_BYTES, limitSource: 'playwright-cdp', confirmation: 'selected' }, features: ['target_id', 'operation_receipts', 'scene_observation', 'expected_scene', 'background_tab_close', 'tab_catalog', 'background_tab_sleep', 'file_upload', 'direct_cdp', 'ax_snapshot', 'dialog_control', 'direct_actions', 'batch_steps', 'control_boundary'] })
      return
    }
    const listTargets = async () => (await control.request('Target.getTargets')).targetInfos
      .filter(t => t.type === 'page' && userPages([{ url: () => t.url }]).length)
    const targets = await listTargets()
    const liveTargets = new Set(targets.map(t => t.targetId))
    for (const [key, cached] of this.connections) {
      if (cached.cdp === cdp && cached.browserId === discovered.id && !liveTargets.has(cached.targetId) && cached.browser !== this.recordingBrowser) {
        this.connections.delete(key)
        try { await cached.browser.close() } catch {}
      }
    }
    for (const [key, direct] of this.directSessions) {
      const [dc, db, dt] = JSON.parse(key)
      if (dc === cdp && (db !== discovered.id || !liveTargets.has(dt) || direct._closed)) {
        this.directSessions.delete(key)
        this.refRegistry.invalidate(`${db}:${dt}`)
        try { direct.close() } catch {}
      }
    }
    const catalog = await this.catalog({ action: 'sync', browserId: discovered.id, targets: targets.map(t => t.targetId) })
    if (verb === 'tabs') {
      io.log(targets.map((t, i) => {
        const meta = catalog.entries[t.targetId] || { origin: 'agent', lastUsedAt: Date.now() }
        return { i, targetId: t.targetId, title: t.title, url: t.url, ...meta, ...catalog.policies[meta.origin] }
      })); return
    }
    // Only fall back to process.env/cwd for direct (non-daemon) calls; daemon requests always pass an explicit string (possibly "").
    const sessionId = callerSessionId !== undefined
      ? String(callerSessionId).trim()
      : resolveCallerSessionId(process.cwd())
    const actionSummary = SESSION_ACTIVITY_VERBS.has(verb) ? buildActionSummary(verb, pos) : ''
    let created
    const createSessionTab = async (origin, initialUrl) => {
      const limit = catalog.policies[origin].maxTabs
      if (limit > 0 && targets.filter(t => (catalog.entries[t.targetId]?.origin || 'agent') === origin).length >= limit) throw new ChromeError('BROWSER_TAB_BUDGET_EXCEEDED')
      const t = await control.request('Target.createTarget', { url: 'about:blank', background: !!flags['no-focus'] })
      await this.catalog({ action: 'create', browserId: discovered.id, targetId: t.targetId, origin, ...(sessionId ? { sessionId, actionSummary, url: initialUrl || 'about:blank' } : {}) })
      return t
    }
    if (verb === 'new') {
      if (flags.origin && !['human', 'agent'].includes(flags.origin)) throw new ChromeError('INVALID_BROWSER_TAB_METADATA')
      const origin = flags.origin || 'agent'
      created = await createSessionTab(origin, pos[0] || 'about:blank')
      if (!pos[0]) {
        const i = (await listTargets()).findIndex(t => t.targetId === created.targetId)
        io.log({ ...(i >= 0 ? { i } : {}), targetId: created.targetId, url: 'about:blank' })
        return
      }
    }
    const explicitTarget = flags.target != null || flags.tab != null || flags.url != null
    let selectedTarget = created
    if (!selectedTarget) {
      if (!explicitTarget && sessionId) {
        selectedTarget = pickSessionTarget(targets, catalog, sessionId)
        if (!selectedTarget && AUTO_CREATE_TAB_VERBS.has(verb)) {
          const origin = flags.origin && ['human', 'agent'].includes(flags.origin) ? flags.origin : 'agent'
          selectedTarget = await createSessionTab(origin, verb === 'goto' ? (pos[0] || 'about:blank') : 'about:blank')
        }
      }
      if (!selectedTarget) selectedTarget = selectTarget(targets, flags)
    }
    const targetId = selectedTarget.targetId
    if (verb === 'handoff') {
      const reason = String(flags.reason || pos[0] || 'manual_takeover').trim()
      if (!VALID_CONTROL_REASONS.has(reason)) throw new ChromeError('INVALID_BROWSER_TAB_METADATA')
      await this.catalog({ action: 'handoff', browserId: discovered.id, targetId, controlReason: reason })
      io.log({ ok: true, targetId, controlState: 'user_in_control', controlReason: reason })
      return
    }
    if (verb === 'takeover') {
      await this.catalog({ action: 'takeover', browserId: discovered.id, targetId })
      io.log({ ok: true, targetId, controlState: 'agent', controlReason: '' })
      return
    }
    const scopedFlags = { ...flags, target: targetId }
    delete scopedFlags.tab; delete scopedFlags.url
    const token = flags['operation-id'] || randomUUID()
    const maintenance = verb === 'sleep' || (verb === 'close' && flags['only-if-background'])
    const activityMeta = (!maintenance && sessionId && SESSION_ACTIVITY_VERBS.has(verb)) ? { sessionId, actionSummary, title: selectedTarget.title || '', url: selectedTarget.url || '' } : {}
    let finishActivityMeta = activityMeta
    await this.catalog({ action: maintenance ? 'maintain' : 'start', browserId: discovered.id, targetId, token, mutating: !maintenance && MUTATING_VERBS.has(verb), origin: flags['expected-origin'] || 'agent', ...(flags['expected-last-used'] ? { lastUsedAt: Number(flags['expected-last-used']) } : {}), ...activityMeta })
    let known = false, succeeded = false
    const useDirect = !created && verb !== 'record' && !maintenance && this.shouldUseDirect(verb, pos)
    if (useDirect) {
      try {
        const direct = await this.directSessionFor(discovered, cdp, targetId, timeoutMs)
        if (catalog.entries[targetId]?.sleeping) {
          await direct.send('Page.setWebLifecycleState', { state: 'active' }, { timeoutMs: timeoutMs || 15000 }).catch(() => {})
        }
        const directResult = await this.runDirectVerb(direct, verb, scopedFlags, pos, timeoutMs, io, `${discovered.id}:${targetId}`, discovered.id, stdinText)
        if (verb === 'goto' && activityMeta.sessionId && directResult && typeof directResult === 'object') {
          finishActivityMeta = { ...activityMeta, title: directResult.title || activityMeta.title, url: directResult.url || activityMeta.url }
        }
        known = true; succeeded = true
      } catch (e) {
        if (operationFailureCode(e.message) !== 'CHROME_OPERATION_OUTCOME_UNKNOWN' || ['observe', 'snapshot', 'title', 'text', 'html', 'attr', 'url', 'wait', 'screenshot', 'shot'].includes(verb)) known = true
        throw e
      } finally {
        await this.catalog({ action: 'finish', browserId: discovered.id, targetId, token, known, sleeping: false, ...finishActivityMeta })
      }
      return
    }
    if (verb === 'goto') this.refRegistry.invalidate(`${discovered.id}:${targetId}`)
    const browser = await this.browserFor(cdp, targetId)
    try {
      if (!maintenance && catalog.entries[targetId]?.sleeping) await executeVerb(browser, 'wake', { target: targetId, 'no-focus': true }, [], timeoutMs, { log: () => {} }, this.browserId)
      // record 的状态（进行中的 CDP screencast 会话）要跨 start/stop 两次独立调用存活，
      // 不能像其它动词那样是一次性的 executeVerb 调用，得单独路由到常驻的 recorder 实例。
      if (verb === 'record') {
        await this.recorder.handle(browser, scopedFlags, pos, fail, io)
        if (this.recorder.isActive()) this.recordingBrowser = browser
        if (this.recorder.isActive()) this.recordingCatalog = { browserId: discovered.id, targetId, token }; else known = true
        return
      }
      if (created) {
        let navResult = null
        try { await executeVerb(browser, 'goto', scopedFlags, pos, timeoutMs, { log: (x) => { navResult = x } }, this.browserId) }
        catch (error) { await control.request('Target.closeTarget', { targetId }).catch(() => {}); throw error }
        if (activityMeta.sessionId && navResult && typeof navResult === 'object') {
          finishActivityMeta = { ...activityMeta, title: navResult.title || activityMeta.title, url: navResult.url || pos[0] || activityMeta.url }
        }
        const i = (await listTargets()).findIndex(t => t.targetId === targetId)
        io.log({ ...(i >= 0 ? { i } : {}), targetId, url: pos[0] })
      } else {
        let navResult = null
        const verbIO = verb === 'goto' && activityMeta.sessionId
          ? { log: (x) => { navResult = x; io.log(x) } }
          : io
        await executeVerb(browser, verb, scopedFlags, pos, timeoutMs, verbIO, this.browserId)
        if (verb === 'goto' && activityMeta.sessionId && navResult && typeof navResult === 'object') {
          finishActivityMeta = { ...activityMeta, title: navResult.title || activityMeta.title, url: navResult.url || activityMeta.url }
        }
      }
      known = true; succeeded = true
    } catch (e) {
      // Chrome 死在命令中途（被回收/重启）：丢弃缓存连接，下条命令干净重连；
      // 页面级错误（选择器超时等）原样往上抛，daemon_request_with_retry 据此判断要不要重试。
      if (this.browser && !this.browser.isConnected()) this.browser = null
      if (operationFailureCode(e.message) !== 'CHROME_OPERATION_OUTCOME_UNKNOWN' || ['observe', 'title', 'text', 'html', 'attr', 'url', 'wait', 'screenshot', 'shot'].includes(verb)) known = true
      throw e
    } finally {
      await this.catalog({ action: 'finish', browserId: discovered.id, targetId, token, known, sleeping: succeeded && verb === 'sleep', ...finishActivityMeta })
    }
  }
  async close() {
    // daemon 被杀（空闲自杀/SIGTERM/看门狗）时若正巧在录制，尽力落盘一份而不是丢掉——
    // 半途而废的录制总比什么都没有强，agent 至少能看到"进行到哪一步"。
    if (this.recorder.isActive()) {
      await this.recorder._stop(() => { throw new ChromeError('') }).catch(() => {})
      if (this.recordingCatalog) await catalogEvent({ action: 'finish', ...this.recordingCatalog, known: true }).catch(() => {})
    }
    const browsers = new Set([...this.connections.values()].map(entry => entry.browser))
    if (this.recordingBrowser) browsers.add(this.recordingBrowser)
    await Promise.allSettled([...browsers].map(browser => browser.close()))
    this.connections.clear()
    for (const direct of this.directSessions.values()) {
      try { direct.close() } catch {}
    }
    this.directSessions.clear()
    this.recordingBrowser = null
    this.browser = null
    this.controlSocket?.close()
    this.controlSocket = null
  }
}

// ── daemon：unix socket 常驻，串行处理（同一时刻只处理一条请求，chdir 才安全） ──────────

// 压测实测过的、明确是"瞬时性"而非"真错误"的失败特征：内存紧张/高并发时 Chrome/CDP 连接
// 被打断的典型报错。命中这些且动词在 IDEMPOTENT_VERBS 里才会被自动重试；其它错误（选择器
// 超时、URL 无效等）原样报给调用方，不能被这里的重试悄悄吞掉。
const TRANSIENT_ERROR_MARKERS = ['Page crashed', 'has been closed', 'Connection closed while reading from the driver', 'ERR_ABORTED', 'CHROME_CONNECTION_CLOSED']
// click/press/fill/type/eval/close 有副作用，"命令发出去了但没等到回复"这种不确定状态下
// 重试可能悄悄重复执行（比如表单重复提交）——不放进这个白名单，交给 agent 自己判断要不要
// 手动重试。其余只读或"重复执行等效于一次"的动词才安全自动重试。
const IDEMPOTENT_VERBS = new Set(['goto', 'url', 'title', 'text', 'attr', 'html', 'wait', 'screenshot', 'shot', 'pdf', 'tabs', 'new', 'fill', 'snapshot'])
const isTransientError = (stderr) => TRANSIENT_ERROR_MARKERS.some((m) => stderr.includes(m))

function operationPayload(verb, flags, pos) {
  return [verb, pos, Object.entries(flags).filter(([key]) => !['operation-id', 'receipt-root'].includes(key)).sort(([a], [b]) => a.localeCompare(b))]
}

function makeIO() {
  const lines = []
  return { lines, log: (x) => { if (x !== undefined) lines.push(typeof x === 'string' ? x : JSON.stringify(x, null, 2)) } }
}

async function probeAlive(sockPath, timeoutMs = 1000) {
  return new Promise((resolve) => {
    const s = net.connect(sockPath)
    let settled = false
    const done = (ok) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      s.destroy()
      resolve(ok)
    }
    const timer = setTimeout(() => done(false), Math.max(10, timeoutMs))
    timer.unref?.()
    s.once('connect', () => done(true))
    s.once('error', () => done(false))
  })
}

async function handleConnection(conn, session) {
  if (conn.destroyed) return // A queued liveness probe may have disconnected before its turn.
  // 看门狗兜底：内存紧张期间 Chrome/driver 被杀死后，playwright 客户端内部的重连逻辑可能
  // 陷入不带退避的忙等（不依赖那段代码自己配合退出，直接从外面强杀整个 daemon 进程更可靠）。
  // 下条命令的 daemonRequest() 连不上旧 socket 会自动重新拉起一个新 daemon，不需要人工介入。
  //
  // 定时值 = timeoutS，比客户端 daemonRequestWithRetry 里首次尝试的 fullTimeoutS(=timeoutMs/
  // 1000+35) 正好少 5 秒——看门狗总先于客户端自己的超时触发：daemon 被强杀时客户端第一次
  // 尝试的连接会立刻收到断连（而不是干等到自己超时），第二次重试就能连上刚重建的新 daemon。
  const MAX_DAEMON_REQUEST_BYTES = 512 * 1024
  let req
  try {
    req = await new Promise((resolve, reject) => {
      const chunks = []
      let totalBytes = 0
      conn.setTimeout(10000)
      const onData = (chunk) => {
        totalBytes += chunk.length
        if (totalBytes > MAX_DAEMON_REQUEST_BYTES) {
          conn.removeListener('data', onData)
          reject(new Error('request too large'))
          return
        }
        chunks.push(chunk)
        const nl = chunk.indexOf(0x0a)
        if (nl !== -1) {
          conn.removeListener('data', onData)
          try {
            const full = Buffer.concat(chunks)
            const end = full.indexOf(0x0a)
            resolve(JSON.parse(full.subarray(0, end).toString('utf8')))
          } catch (err) {
            reject(err)
          }
        }
      }
      conn.on('data', onData)
      conn.on('timeout', () => reject(new Error('recv timeout')))
      conn.on('error', reject)
      conn.on('close', () => reject(new Error('connection closed before request complete')))
    })
  } catch {
    conn.destroy()
    return
  }
  let argv = Array.isArray(req.argv) ? req.argv : []
  // Older daemons reject this verb before touching a page instead of ignoring new flags.
  const operationBound = argv[0] === '_operation' || argv[0] === '_scene'
  if (argv[0] === '_managed' || operationBound) argv = argv.slice(1)
  if (req.cwd && existsSync(req.cwd)) { try { process.chdir(req.cwd) } catch {} }
  const { verb, flags, pos } = parseArgs(argv)
  const timeoutMs = num(flags.timeout, 15000)
  const timeoutS = timeoutMs === 0 ? 0 : effectiveTimeoutMs(verb, timeoutMs) / 1000 + 30
  conn.setTimeout(timeoutS * 1000)
  const io = makeIO()
  let code = 0
  let stderr = ''
  const watchdog = timeoutS ? setTimeout(() => { process.exit(1) }, timeoutS * 1000) : null
  try {
    if (flags['operation-id']) {
      if (!operationBound || !OPERATION_VERBS.has(verb)) throw new ChromeError('CHROME_OPERATION_UNSUPPORTED')
      const receipts = new OperationReceipts(flags['receipt-root'])
      const record = await receipts.execute(flags['operation-id'], OperationReceipts.hash(operationPayload(verb, flags, pos)), async () => {
        const output = makeIO()
        const callerSid = typeof req.sessionId === 'string' ? req.sessionId : ''
        await session.run(verb, flags, pos, timeoutMs, output, callerSid)
        return { stdout: output.lines.length ? output.lines.join('\n') + '\n' : '' }
      })
      io.log(record)
    } else {
      const callerSid = typeof req.sessionId === 'string' ? req.sessionId : ''
      const stdinText = typeof req.stdin === 'string' ? req.stdin : ''
      await session.run(verb, flags, pos, timeoutMs, io, callerSid, stdinText)
    }
  } catch (e) {
    code = 1
    stderr = 'chrome: ' + (e?.message || String(e)) + '\n'
  } finally {
    clearTimeout(watchdog)
  }
  const stdout = io.lines.length ? io.lines.join('\n') + '\n' : ''
  try { conn.end(JSON.stringify({ code, stdout, stderr })) } catch {}
}

function parseProcStat(statText) {
  const end = String(statText || '').lastIndexOf(')')
  if (end === -1) return null
  const fields = statText.slice(end + 1).trim().split(/\s+/)
  if (fields.length <= 19) return null
  const state = fields[0]
  const startTime = /^\d+$/.test(fields[19]) ? fields[19] : null
  return { state, startTime }
}

function isDriverDaemonCmdline(cmdline) {
  if (!cmdline) return false
  return cmdline.includes('driver.mjs') && /(?:^|\0|\s)_daemon(?:\0|\s|$)/.test(cmdline)
}

function readNonLinuxProcessIdentity(pid, runPs = (args) => execFileSync('ps', args, { encoding: 'utf8', timeout: 1000 })) {
  let cmdline = ''
  let startTime = null
  try {
    cmdline = String(runPs(['-p', String(pid), '-o', 'args=']) || '').trim()
  } catch {
    return { pid, startTime: null, cmdline: '', isDriverDaemon: false }
  }
  if (!cmdline) return { pid, startTime: null, cmdline: '', isDriverDaemon: false }
  try {
    const rawStart = String(runPs(['-p', String(pid), '-o', 'lstart=']) || '').trim()
    startTime = rawStart || null
  } catch {
    startTime = null
  }
  return { pid, startTime, cmdline, isDriverDaemon: isDriverDaemonCmdline(cmdline) }
}

function readProcessIdentity(pid) {
  if (!Number.isInteger(pid) || pid <= 1) return null
  try { process.kill(pid, 0) } catch (e) {
    if (e?.code !== 'EPERM') return null
  }
  if (process.platform === 'linux') {
    try {
      const parsed = parseProcStat(readFileSync(`/proc/${pid}/stat`, 'utf8'))
      if (!parsed || parsed.state === 'Z') return null
      let cmdline = ''
      try { cmdline = readFileSync(`/proc/${pid}/cmdline`, 'utf8') } catch {}
      return { pid, startTime: parsed.startTime, cmdline, isDriverDaemon: isDriverDaemonCmdline(cmdline) }
    } catch {
      return null
    }
  }
  return readNonLinuxProcessIdentity(pid)
}

function readLockRecord(lockPath) {
  try {
    const raw = readFileSync(lockPath, 'utf8').trim()
    if (!raw) return null
    const parsed = JSON.parse(raw)
    if (!Number.isInteger(parsed?.pid) || parsed.pid <= 1) return null
    return parsed
  } catch {
    return null
  }
}

function sameLockOwner(a, b) {
  if (!a || !b || a.pid !== b.pid) return false
  if (a.startTime != null && b.startTime != null) return a.startTime === b.startTime
  if (a.startTime != null || b.startTime != null) return false
  return a.startedAt === b.startedAt
}

function sameProcessIdentity(record, identity) {
  if (!record || !identity || !identity.isDriverDaemon) return false
  if (record.startTime != null && identity.startTime != null) {
    return identity.startTime === record.startTime
  }
  if (record.startTime != null || identity.startTime != null) return false
  if (!identity.cmdline || !isDriverDaemonCmdline(identity.cmdline)) return false
  if (record.driverPath && !identity.cmdline.includes(record.driverPath)) return false
  return true
}

function canSafelyTerminate(record, identity) {
  if (!sameProcessIdentity(record, identity)) return false
  // Never signal a PID unless both startTimes are present and strictly equal.
  return record.startTime != null && identity.startTime != null && identity.startTime === record.startTime
}

function unlinkLockIfOwner(lockPath, expected) {
  try {
    const current = readLockRecord(lockPath)
    if (sameLockOwner(current, expected)) unlinkSync(lockPath)
  } catch {}
}

async function terminateStaleDaemon(record, {
  selfPid = process.pid,
  readIdentity = readProcessIdentity,
  killProcess = (pid, sig) => process.kill(pid, sig),
  pause = sleep,
  termWaitMs = 1500,
} = {}) {
  if (!record || record.pid === selfPid) return false
  const initial = readIdentity(record.pid)
  if (!canSafelyTerminate(record, initial)) return false
  try { killProcess(record.pid, 'SIGTERM') } catch { return false }
  const deadline = Date.now() + termWaitMs
  while (Date.now() < deadline) {
    await pause(50)
    const cur = readIdentity(record.pid)
    if (!canSafelyTerminate(record, cur)) return true
  }
  const stillAlive = readIdentity(record.pid)
  if (canSafelyTerminate(record, stillAlive)) {
    try { killProcess(record.pid, 'SIGKILL') } catch {}
    await pause(100)
  }
  return true
}

async function acquireDaemonSingleton(sockPath, deps = {}) {
  const lockPath = sockPath + '.lock'
  const selfPid = deps.selfPid ?? process.pid
  const readIdentity = deps.readIdentity ?? readProcessIdentity
  const probe = deps.probe ?? probeAlive
  const pause = deps.pause ?? sleep
  const now = deps.now ?? Date.now
  const startGraceMs = deps.startGraceMs ?? DAEMON_START_GRACE_MS
  const maxAttempts = deps.maxAttempts ?? 6
  const selfStartTime = deps.selfStartTime !== undefined ? deps.selfStartTime : (readIdentity(selfPid)?.startTime ?? null)

  await mkdir(dirname(sockPath), { recursive: true }).catch(() => {})

  for (let attempt = 0; attempt < maxAttempts; attempt++) {
    const myRecord = { pid: selfPid, startTime: selfStartTime, startedAt: now(), sockPath, driverPath: SELF_PATH }
    let fd = null
    try {
      fd = openSync(lockPath, 'wx', 0o600)
      writeSync(fd, JSON.stringify(myRecord) + '\n')
      closeSync(fd)
      fd = null
    } catch (err) {
      if (fd !== null) { try { closeSync(fd) } catch {} }
      if (err?.code !== 'EEXIST') throw err

      let existing = readLockRecord(lockPath)
      if (!existing) {
        await pause(50)
        existing = readLockRecord(lockPath)
      }
      if (!existing) {
        let mtimeMs = 0
        try { mtimeMs = statSync(lockPath).mtimeMs } catch { continue }
        if (now() - mtimeMs >= 2000) {
          try { unlinkSync(lockPath) } catch {}
        } else {
          await pause(100)
        }
        continue
      }

      if (existing.pid === selfPid && sameLockOwner(existing, myRecord)) {
        return {
          acquired: true,
          record: existing,
          lockPath,
          isOwned: () => sameLockOwner(readLockRecord(lockPath), existing),
          release: () => unlinkLockIfOwner(lockPath, existing),
        }
      }

      const identity = readIdentity(existing.pid)
      if (!sameProcessIdentity(existing, identity)) {
        // Recorded owner is dead or PID was recycled; reuse if another valid daemon owns sockPath.
        if (existsSync(sockPath) && await probe(sockPath, 250)) {
          return { acquired: false, reason: 'already_running', ownerPid: null }
        }
        unlinkLockIfOwner(lockPath, existing)
        try { unlinkSync(sockPath) } catch {}
        continue
      }

      if (existsSync(sockPath) && await probe(sockPath, 250)) {
        return { acquired: false, reason: 'already_running', ownerPid: existing.pid }
      }

      const deadline = (existing.startedAt || 0) + startGraceMs
      if (now() < deadline) {
        while (now() < deadline) {
          const remaining = deadline - now()
          if (existsSync(sockPath) && await probe(sockPath, Math.min(250, Math.max(50, remaining)))) {
            return { acquired: false, reason: 'already_running', ownerPid: existing.pid }
          }
          if (!sameProcessIdentity(existing, readIdentity(existing.pid))) break
          const after = deadline - now()
          if (after <= 0) break
          await pause(Math.min(50, after))
        }
        if (existsSync(sockPath) && await probe(sockPath, 250)) {
          return { acquired: false, reason: 'already_running', ownerPid: existing.pid }
        }
        if (!sameProcessIdentity(existing, readIdentity(existing.pid))) {
          unlinkLockIfOwner(lockPath, existing)
          continue
        }
      }

      // Existing driver daemon outlived startup grace without a reachable socket.
      // Only terminate if startTime + cmdline are strictly verified; otherwise refuse to signal.
      const rechecked = readIdentity(existing.pid)
      if (sameProcessIdentity(existing, rechecked) && !canSafelyTerminate(existing, rechecked)) {
        return { acquired: false, reason: 'unverified_owner', ownerPid: existing.pid }
      }
      await terminateStaleDaemon(existing, { ...deps, selfPid, readIdentity, pause })
      unlinkLockIfOwner(lockPath, existing)
      if (!(existsSync(sockPath) && await probe(sockPath, 250))) {
        try { unlinkSync(sockPath) } catch {}
      }
      continue
    }

    const isOwned = () => sameLockOwner(readLockRecord(lockPath), myRecord)
    const release = () => unlinkLockIfOwner(lockPath, myRecord)
    if (existsSync(sockPath)) {
      if (await probe(sockPath, 250)) {
        // A legacy daemon without a lock file is already serving sockPath: reuse it.
        release()
        return { acquired: false, reason: 'already_running', ownerPid: null }
      }
      try { unlinkSync(sockPath) } catch {}
    }
    return { acquired: true, record: myRecord, lockPath, isOwned, release }
  }

  return { acquired: false, reason: 'lock_contention', ownerPid: null }
}

async function daemonMain() {
  // OOM 牺牲顺序：daemon 常驻但体量小，配额吃紧时希望先于用户的 dev server 被杀
  // （Linux-only；其它平台 /proc 不存在，写失败静默忽略即可）。
  try { writeFileSync('/proc/self/oom_score_adj', '900') } catch {}

  const lock = await acquireDaemonSingleton(SOCK_PATH)
  if (!lock.acquired) return

  const session = new Session()
  let queue = Promise.resolve() // 串行队列：同一时刻只处理一条请求（chdir 是全进程状态，必须串行）
  let idleTimer = null
  let ownershipTimer = null
  let pendingConnections = 0
  let shuttingDown = false

  const cleanupFiles = () => {
    if (lock.isOwned()) {
      try { unlinkSync(SOCK_PATH) } catch {}
    }
    lock.release()
  }
  process.once('exit', cleanupFiles)

  const shutdown = async (exitCode = 0) => {
    if (shuttingDown) return
    shuttingDown = true
    if (idleTimer) { clearTimeout(idleTimer); idleTimer = null }
    if (ownershipTimer) { clearInterval(ownershipTimer); ownershipTimer = null }
    try { server.close() } catch {}
    await session.close().catch(() => {})
    cleanupFiles()
    process.exit(exitCode)
  }

  // 录制中不能空闲自杀：录制期间 agent 可能在做别的事，daemon 收不到新命令，但录制本身要
  // 一直挂着（CDP screencast 会话）——空闲计时器到点先看是不是还在录，是就顺延，不能真杀掉。
  const scheduleIdleCheck = () => {
    if (idleTimer) clearTimeout(idleTimer)
    idleTimer = setTimeout(() => {
      if (!lock.isOwned() || !existsSync(SOCK_PATH)) { shutdown(0); return }
      if (session.recorder.isActive() || pendingConnections > 0) { scheduleIdleCheck(); return }
      shutdown(0)
    }, DAEMON_IDLE_MS)
  }
  const server = net.createServer((conn) => {
    pendingConnections++
    if (idleTimer) { clearTimeout(idleTimer); idleTimer = null }
    queue = queue
      .then(() => handleConnection(conn, session))
      .catch(() => {})
      .finally(() => { pendingConnections--; if (pendingConnections === 0) scheduleIdleCheck() })
  })

  process.on('SIGTERM', () => { shutdown(0) })
  process.on('SIGINT', () => { shutdown(0) })
  process.on('SIGHUP', () => { shutdown(0) })
  process.on('uncaughtException', () => { shutdown(1) })
  process.on('unhandledRejection', () => { shutdown(1) })

  try {
    await new Promise((resolve, reject) => {
      server.once('error', reject)
      server.listen(SOCK_PATH, resolve)
    })
  } catch (err) {
    cleanupFiles()
    if (await probeAlive(SOCK_PATH)) return
    throw err
  }
  ownershipTimer = setInterval(() => {
    if (!lock.isOwned() || !existsSync(SOCK_PATH)) shutdown(0)
  }, DAEMON_OWNERSHIP_CHECK_MS)
  ownershipTimer.unref?.()
  scheduleIdleCheck() // 空闲自杀：释放 CDP 连接，daemon 不常驻占用（录制中会顺延，见上）
}

// ── 客户端：一次性冷启动进程，把命令转发给 daemon（连不上就现拉起） ─────────────────────

function daemonCommand(cgroups, node, driver) {
  const command = [node, driver, '_daemon']
  if (!/^0::[^\n]*\/roami-native-pane-[^/\n]+\.scope$/m.test(cgroups)) return command
  // A detached child still belongs to its pane's cgroup until systemd moves it.
  return ['systemd-run', '--user', '--scope', '--quiet', '--collect', '--unit',
    `roami-chrome-driver-${randomUUID()}.scope`, '--', ...command]
}

async function waitForStartingDaemon(sockPath = SOCK_PATH, deps = {}) {
  const lockPath = sockPath + '.lock'
  const readIdentity = deps.readIdentity ?? readProcessIdentity
  const probe = deps.probe ?? probeAlive
  const pause = deps.pause ?? sleep
  const now = deps.now ?? Date.now
  const startGraceMs = deps.startGraceMs ?? DAEMON_START_GRACE_MS

  const initial = readLockRecord(lockPath)
  if (!initial) return false
  const deadline = (initial.startedAt || 0) + startGraceMs
  if (now() >= deadline) return false
  if (!sameProcessIdentity(initial, readIdentity(initial.pid))) return false

  while (now() < deadline) {
    const remaining = deadline - now()
    if (existsSync(sockPath) && await probe(sockPath, Math.min(250, Math.max(50, remaining)))) {
      return true
    }
    const current = readLockRecord(lockPath)
    if (!current || !sameProcessIdentity(current, readIdentity(current.pid))) return false
    const after = deadline - now()
    if (after <= 0) break
    await pause(Math.min(50, after))
  }
  return existsSync(sockPath) && await probe(sockPath, 250)
}

async function spawnDaemon() {
  if (await waitForStartingDaemon(SOCK_PATH)) return true
  return new Promise((resolve) => {
    let cgroups = ''
    if (process.platform === 'linux') {
      try { cgroups = readFileSync('/proc/self/cgroup', 'utf8') } catch {}
    }
    const [program, ...args] = daemonCommand(cgroups, process.execPath, SELF_PATH)
    let logFd
    try { logFd = openSync(DAEMON_LOG, 'a') } catch { resolve(false); return }
    let child
    try {
      child = spawn(program, args, {
        detached: true, stdio: ['ignore', logFd, logFd],
      })
    } catch { resolve(false); return }
    finally { closeSync(logFd) }
    let childExited = false
    let childFailed = false
    child.once('error', () => { childExited = true; childFailed = true })
    child.once('exit', code => { childExited = true; if (code !== 0) childFailed = true })
    child.unref()
    ;(async () => {
      const deadline = Date.now() + DAEMON_START_GRACE_MS
      while (Date.now() < deadline) {
        const remaining = deadline - Date.now()
        if (existsSync(SOCK_PATH) && await probeAlive(SOCK_PATH, Math.min(250, Math.max(50, remaining)))) {
          resolve(true)
          return
        }
        if (childFailed) { resolve(false); return }
        if (childExited) {
          // Child exited 0 (e.g. lost singleton race to another daemon): keep waiting only if a live daemon holds the lock.
          const owner = readLockRecord(SOCK_PATH + '.lock')
          if (!owner || !sameProcessIdentity(owner, readProcessIdentity(owner.pid))) {
            resolve(false)
            return
          }
        }
        await sleep(50)
      }
      resolve(false)
    })()
  })
}

// 把命令转发给 daemon；daemon 不在则拉起。返回 {resp, sentBeforeFailure}。resp 为 null 表示
// 失败；sentBeforeFailure 标记失败发生在"命令已经发给 daemon 之后"——这种情况下命令有没有
// 真的执行到一半是不确定的，daemonRequestWithRetry 据此判断非幂等动词能不能安全重试（见
// IDEMPOTENT_VERBS）。连不上 daemon（还没写过 socket）永远是 sentBeforeFailure=false，零副
// 作用，随便重试。
async function daemonRequest(argv, timeoutS, stdinText = '') {
  for (let attempt = 0; attempt < 2; attempt++) {
    let client
    try {
      client = await new Promise((resolve, reject) => {
        const s = net.connect(SOCK_PATH)
        s.once('connect', () => resolve(s))
        s.once('error', reject)
      })
    } catch {
      if (attempt === 1) return { resp: null, sentBeforeFailure: false }
      if (!(await spawnDaemon())) return { resp: null, sentBeforeFailure: false }
      continue
    }
    try {
      const respText = await new Promise((resolve, reject) => {
        let out = ''
        client.setTimeout(timeoutS * 1000)
        client.on('data', (c) => { out += c.toString('utf8') })
        client.on('end', () => resolve(out))
        client.on('timeout', () => reject(new Error('daemon request timeout')))
        client.on('error', reject)
        const cwd = process.cwd()
        const sessionId = resolveCallerSessionId(cwd)
        const payload = stdinText ? { argv, cwd, sessionId, stdin: stdinText } : { argv, cwd, sessionId }
        client.write(JSON.stringify(payload) + '\n')
      })
      return { resp: JSON.parse(respText), sentBeforeFailure: false }
    } catch {
      return { resp: null, sentBeforeFailure: true } // 已经写过 socket，副作用不确定
    } finally {
      client.destroy()
    }
  }
  return { resp: null, sentBeforeFailure: false }
}

// daemonRequest 的重试外壳。压测发现内存紧张、或高并发时 daemon 偶发因瞬时故障（连不上、
// 命令执行到一半断连、Chrome/CDP 连接被打断）失败——这些原本会直接暴露成 agent 可见的一次
// 调用失败，但下一次调用往往就恢复正常（daemon 有看门狗兜底不会永久卡死）。与其让 agent 自
// 己发现失败再决定要不要重试，这里把"已知大概率会自愈"的失败自动重试掉，只把重试耗尽后仍然
// 失败的、或本来就不安全重试的情况（见 IDEMPOTENT_VERBS）暴露给调用方。
//
// 超时预算：只有第一次尝试给足调用方指定的完整超时（保留"就是要等一个慢页面"这种合法场景
// 的语义）；重试是在"上一次大概率是撞见了 daemon/Chrome 瞬时故障"的前提下再搏一次，不该再
// 陪等一整个完整预算——重试如果每次都用完整预算，最坏情况会从单次调用的 ~50s 叠加到 3 次共
// ~150s，对 agent 来说是明显的可感知卡顿。重试专用超时给一个较短的固定上限。
async function daemonRequestWithRetry(argv, timeoutMs, verb, request = daemonRequest, pause = sleep, stdinText = '') {
  const fullTimeoutS = timeoutMs === 0 ? 0 : effectiveTimeoutMs(verb, timeoutMs) / 1000 + 35
  const retryTimeoutS = Math.min(fullTimeoutS, 20)
  const flags = parseArgs(argv).flags
  const attempts = flags['no-retry'] || flags['operation-id'] || verb === 'upload' || verb === 'batch' ? 1 : 3
  const requestArgv = flags['expected-scene'] != null || flags['expected-browser'] != null || flags['no-focus'] ? ['_scene', ...argv]
    : flags['operation-id'] ? ['_operation', ...argv]
    : flags.target != null || flags['no-retry'] ? ['_managed', ...argv] : argv
  let resp = null
  for (let i = 0; i < attempts; i++) {
    const r = await request(requestArgv, i === 0 ? fullTimeoutS : retryTimeoutS, stdinText)
    resp = r.resp
    const last = i === attempts - 1
    if (resp === null) {
      if (r.sentBeforeFailure && !IDEMPOTENT_VERBS.has(verb)) return null
      if (last) return null
      await pause(300 * (i + 1))
      continue
    }
    const transient = resp.code && IDEMPOTENT_VERBS.has(verb) && isTransientError(resp.stderr || '')
    if (transient && !last) { await pause(300 * (i + 1)); continue }
    return resp
  }
  return resp
}

// ── 入口 ──────────────────────────────────────────────────────────────────────────────

async function main() {
  const argv = process.argv.slice(2)
  const { verb, flags, pos } = parseArgs(argv)
  // help/setup 正常经 launcher.sh 拦截，不会走到这里；留个兜底给直接 `node driver.mjs` 调用。
  if (verb === 'help' || verb === '-h' || verb === '--help') { console.log('chrome help 见 launcher.sh 或 README'); return }
  if (verb === '-v' || verb === '--version') { console.log('chrome (ttmux) v0.2.0'); return }
  if (verb === '_daemon') { await daemonMain(); return }

  const timeoutMs = num(flags.timeout, 15000)
  if (verb === 'upload') uploadArguments(flags, pos)

  if (verb === 'operation-status' || verb === 'operation-cancel') {
    const receipts = new OperationReceipts(flags['receipt-root'])
    const record = verb === 'operation-cancel' ? await receipts.cancel(flags['operation-id']) : await receipts.read(flags['operation-id'])
    console.log(JSON.stringify(record))
    return
  }
  if (flags['operation-id'] || flags['receipt-root']) {
    if (!OPERATION_VERBS.has(verb) || flags.fresh) throw new ChromeError('CHROME_OPERATION_UNSUPPORTED')
    const receipts = new OperationReceipts(flags['receipt-root'])
    const planned = await receipts.begin(flags['operation-id'], operationPayload(verb, flags, pos))
    if (!planned.dispatch) { console.log(JSON.stringify(planned.record)); return }
  }

  if ((verb === 'screenshot' || verb === 'shot') && flags.fresh) {
    // 私有实例与共享 Chrome 无关，不占 daemon
    const io = makeIO()
    try {
      await freshScreenshot(flags, pos, timeoutMs, io)
      process.stdout.write(io.lines.length ? io.lines.join('\n') + '\n' : '')
    } catch (e) {
      console.error('chrome: ' + (e?.message || String(e)))
      process.exitCode = 1
    }
    return
  }

  let stdinText = ''
  if (verb === 'batch' && !pos[0]) {
    if (flags['steps-file']) {
      const filePath = resolve(flags['steps-file'])
      const fh = await openFile(filePath, fsConstants.O_RDONLY | fsConstants.O_NOFOLLOW | fsConstants.O_NONBLOCK)
      try {
        const info = await fh.stat()
        if (!info.isFile()) throw new ChromeError('CHROME_BATCH_INVALID: --steps-file must be a regular file')
        if (info.size > 256 * 1024) throw new ChromeError('CHROME_BATCH_INVALID: --steps-file exceeds 256KB')
        stdinText = await fh.readFile('utf8')
      } finally {
        await fh.close()
      }
    } else if (!process.stdin.isTTY) {
      const chunks = []
      let bytes = 0
      for await (const chunk of process.stdin) {
        bytes += chunk.length
        if (bytes > 256 * 1024) throw new ChromeError('CHROME_BATCH_INVALID: stdin exceeds 256KB')
        chunks.push(chunk)
      }
      stdinText = Buffer.concat(chunks).toString('utf8')
    }
  }

  const resp = await daemonRequestWithRetry(argv, timeoutMs, verb, daemonRequest, sleep, stdinText)
  if (resp === null) {
    console.error(`chrome: daemon 不可用（拉起失败或通信异常，日志见 ${DAEMON_LOG}）`)
    process.exitCode = 1
    return
  }
  if (resp.stdout) process.stdout.write(resp.stdout)
  if (resp.stderr) process.stderr.write(resp.stderr)
  process.exitCode = resp.code || 0
}

export { executeVerb, parseArgs, pickPage, targetIdentity, daemonCommand, daemonRequestWithRetry, Session, navigationWait, handleConnection, cdpScreenshot, withInsecureTLS, parsePositiveMs, parseProcStat, isDriverDaemonCmdline, readNonLinuxProcessIdentity, readProcessIdentity, sameProcessIdentity, acquireDaemonSingleton, terminateStaleDaemon, waitForStartingDaemon }

if (process.argv[1] && realpathSync(process.argv[1]) === SELF_PATH) {
  main().catch((e) => { console.error('chrome: ' + (e?.message || String(e))); process.exitCode = 1 })
}
