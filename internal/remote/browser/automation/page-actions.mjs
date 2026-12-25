// Direct CDP page actions (click, fill, type, press, wait, goto) without Runtime.enable/Debugger.enable.

import { resolveRefPoint } from './page-snapshot.mjs'

const DEFAULT_TIMEOUT_MS = 15000
const POLL_INITIAL_MS = 25
const POLL_MAX_MS = 100

const PLAYWRIGHT_PREFIX_RE = /^(?:text|role|xpath|css|id|data-testid|data-test-id|data-test|nth|_react|_vue|internal)(?::light)?\s*=/i
const PLAYWRIGHT_PSEUDO_RE = /:(?:has-text|text|text-is|text-matches|nth-match|light|left-of|right-of|above|below|near)\s*\(|:visible(?![\w-])/i

const NAVIGATION_WAIT_STATES = new Set(['load', 'domcontentloaded', 'commit'])
const KNOWN_NET_ERROR_RE = /^net::ERR_(NAME_NOT_RESOLVED|CONNECTION_TIMED_OUT|CONNECTION_REFUSED|CONNECTION_RESET|CONNECTION_CLOSED|ADDRESS_UNREACHABLE|INTERNET_DISCONNECTED|NETWORK_CHANGED|PROXY_CONNECTION_FAILED|TUNNEL_CONNECTION_FAILED|EMPTY_RESPONSE|SSL_PROTOCOL_ERROR|CERT_AUTHORITY_INVALID|CERT_DATE_INVALID)$/

const MODIFIER_BITS = new Map([
  ['alt', 1],
  ['control', 2],
  ['ctrl', 2],
  ['meta', 4],
  ['command', 4],
  ['cmd', 4],
  ['shift', 8],
])

const NAMED_KEYS = new Map([
  ['enter', { key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, text: '\r' }],
  ['escape', { key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 }],
  ['esc', { key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 }],
  ['tab', { key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9 }],
  ['backspace', { key: 'Backspace', code: 'Backspace', windowsVirtualKeyCode: 8 }],
  ['delete', { key: 'Delete', code: 'Delete', windowsVirtualKeyCode: 46 }],
  ['arrowup', { key: 'ArrowUp', code: 'ArrowUp', windowsVirtualKeyCode: 38 }],
  ['arrowdown', { key: 'ArrowDown', code: 'ArrowDown', windowsVirtualKeyCode: 40 }],
  ['arrowleft', { key: 'ArrowLeft', code: 'ArrowLeft', windowsVirtualKeyCode: 37 }],
  ['arrowright', { key: 'ArrowRight', code: 'ArrowRight', windowsVirtualKeyCode: 39 }],
  ['home', { key: 'Home', code: 'Home', windowsVirtualKeyCode: 36 }],
  ['end', { key: 'End', code: 'End', windowsVirtualKeyCode: 35 }],
  ['pageup', { key: 'PageUp', code: 'PageUp', windowsVirtualKeyCode: 33 }],
  ['pagedown', { key: 'PageDown', code: 'PageDown', windowsVirtualKeyCode: 34 }],
  ['space', { key: ' ', code: 'Space', windowsVirtualKeyCode: 32, text: ' ' }],
  [' ', { key: ' ', code: 'Space', windowsVirtualKeyCode: 32, text: ' ' }],
])

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))

function stripQuotedStrings(input) {
  return input.replace(/"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'/g, '""')
}

export function isRefSelector(target) {
  return typeof target === 'string' && /^@\d+$/.test(target.trim())
}

export function isDirectCssSelector(selector) {
  if (typeof selector !== 'string') return false
  const trimmed = selector.trim()
  if (!trimmed || isRefSelector(trimmed)) return false
  if (trimmed.startsWith('"') || trimmed.startsWith("'")) return false
  const unquoted = stripQuotedStrings(trimmed)
  if (unquoted.startsWith('//')) return false
  if (PLAYWRIGHT_PREFIX_RE.test(unquoted)) return false
  if (unquoted.includes('>>')) return false
  if (PLAYWRIGHT_PSEUDO_RE.test(unquoted)) return false
  return true
}

function isFatalCdpError(err) {
  return err?.code === 'CHROME_DIALOG_OPENED'
    || err?.message === 'CHROME_CDP_TIMEOUT'
    || err?.message === 'CHROME_CONNECTION_CLOSED'
}

async function pollUntil(check, { timeoutMs = DEFAULT_TIMEOUT_MS, description }) {
  if (timeoutMs < 0) throw new Error(`Invalid timeoutMs: ${timeoutMs}`)
  const deadline = timeoutMs > 0 ? Date.now() + timeoutMs : 0
  let delay = POLL_INITIAL_MS
  let lastReason = 'not ready'

  while (true) {
    const remaining = deadline > 0 ? Math.max(1, deadline - Date.now()) : 0
    const res = await check(remaining)
    if (res?.ok) return res
    if (res?.fatal) throw new Error(res.reason || `Action failed for ${description}`)
    lastReason = res?.reason || lastReason

    if (deadline > 0 && Date.now() >= deadline) {
      throw new Error(`Timeout after ${timeoutMs}ms waiting for ${description} (${lastReason})`)
    }
    const wait = deadline > 0 ? Math.min(delay, Math.max(1, deadline - Date.now())) : delay
    await sleep(wait)
    delay = Math.min(delay * 2, POLL_MAX_MS)
  }
}

async function dispatchMouseClick(session, x, y, { sessionId, timeoutMs }) {
  const opts = { sessionId, timeoutMs }
  await session.send('Input.dispatchMouseEvent', {
    type: 'mouseMoved',
    x,
    y,
    button: 'none',
    buttons: 0,
  }, opts)
  await session.send('Input.dispatchMouseEvent', {
    type: 'mousePressed',
    x,
    y,
    button: 'left',
    buttons: 1,
    clickCount: 1,
  }, opts)
  await session.send('Input.dispatchMouseEvent', {
    type: 'mouseReleased',
    x,
    y,
    button: 'left',
    buttons: 0,
    clickCount: 1,
  }, opts)
}

function buildVisibilityCheckBody(requireEnabled) {
  return `
    const el = document.querySelector(selector);
    if (!el) return { ok: false, reason: 'element not found' };
    const style = window.getComputedStyle(el);
    if (!style || style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse') {
      return { ok: false, reason: 'element not visible' };
    }
    const preRect = el.getBoundingClientRect();
    if (!(preRect.width > 0 && preRect.height > 0)) {
      return { ok: false, reason: 'element has zero size' };
    }
    ${requireEnabled ? `if (el.disabled) return { ok: false, reason: 'element disabled' };` : ''}
  `
}

const FILL_ELEMENT_FN = `function(value) {
  const el = this;
  if (!el) return { ok: false, reason: 'element not found' };
  if (el.disabled) return { ok: false, fatal: true, reason: 'element disabled' };
  if (typeof el.scrollIntoView === 'function') {
    el.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' });
  }
  const tag = (el.tagName || '').toUpperCase();
  if (tag === 'INPUT' || tag === 'TEXTAREA') {
    const proto = tag === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
    if (typeof el.focus === 'function') el.focus();
    if (setter) setter.call(el, value);
    else el.value = value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return { ok: true };
  }
  if (tag === 'SELECT') {
    const setter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set;
    if (typeof el.focus === 'function') el.focus();
    if (setter) setter.call(el, value);
    else el.value = value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return { ok: true };
  }
  const editable = el.isContentEditable || (typeof el.hasAttribute === 'function' && el.hasAttribute('contenteditable') && el.getAttribute('contenteditable') !== 'false');
  if (editable) {
    if (typeof el.focus === 'function') el.focus();
    el.textContent = value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    return { ok: true };
  }
  return { ok: false, fatal: true, reason: 'element is not fillable' };
}`

async function resolveRefObjectId(session, refEntry, timeoutMs) {
  let resolved
  try {
    resolved = await session.send(
      'DOM.resolveNode',
      { backendNodeId: refEntry.backendNodeId },
      { sessionId: refEntry.sessionId, timeoutMs },
    )
  } catch (err) {
    if (isFatalCdpError(err)) throw err
    throw new Error('CHROME_REF_STALE')
  }
  const objectId = resolved?.object?.objectId
  if (!objectId) throw new Error('CHROME_REF_STALE')
  return objectId
}

async function callOnRef(session, refEntry, functionDeclaration, args, timeoutMs) {
  const objectId = await resolveRefObjectId(session, refEntry, timeoutMs)
  try {
    const res = await session.send(
      'Runtime.callFunctionOn',
      {
        objectId,
        functionDeclaration,
        arguments: args.map(value => ({ value })),
        returnByValue: true,
      },
      { sessionId: refEntry.sessionId, timeoutMs },
    )
    if (res?.exceptionDetails) {
      const text = res.exceptionDetails.exception?.description || res.exceptionDetails.text || 'callFunctionOn failed'
      throw new Error(`CHROME_EVAL_EXCEPTION: ${text}`)
    }
    return res?.result?.value
  } finally {
    await session.send(
      'Runtime.releaseObject',
      { objectId },
      { sessionId: refEntry.sessionId, timeoutMs },
    ).catch(() => {})
  }
}

async function focusTarget(session, refRegistry, refKey, target, timeoutMs) {
  if (isRefSelector(target)) {
    const ref = refRegistry.resolve(refKey, target)
    try {
      await session.send(
        'DOM.focus',
        { backendNodeId: ref.backendNodeId },
        { sessionId: ref.sessionId, timeoutMs },
      )
      return ref.sessionId
    } catch (err) {
      if (isFatalCdpError(err)) throw err
      await callOnRef(
        session,
        ref,
        `function() {
          if (typeof this.scrollIntoView === 'function') {
            this.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' });
          }
          if (typeof this.focus === 'function') this.focus();
          return { ok: true };
        }`,
        [],
        timeoutMs,
      )
      return ref.sessionId
    }
  }

  const expr = `((selector) => {
    ${buildVisibilityCheckBody(true)}
    if (typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' });
    }
    if (typeof el.focus === 'function') el.focus();
    return { ok: true };
  })(${JSON.stringify(target)})`

  await pollUntil(
    remaining => session.evaluate(expr, { timeoutMs: remaining }),
    { timeoutMs, description: `selector ${target}` },
  )
  return session.sessionId
}

function parseKeyChord(chord) {
  if (typeof chord !== 'string' || chord.length === 0) {
    throw new Error('Key specification must be a non-empty string')
  }
  const parts = chord === '+' ? ['+'] : chord.split('+')
  let modifiers = 0
  let keyToken = ''

  for (let i = 0; i < parts.length; i++) {
    const part = parts[i]
    if (i < parts.length - 1) {
      const bit = MODIFIER_BITS.get(part.toLowerCase())
      if (bit != null) {
        modifiers |= bit
        continue
      }
    }
    keyToken = i === parts.length - 1 ? part : parts.slice(i).join('+')
    break
  }

  if (!keyToken) {
    throw new Error(`Invalid key chord: ${chord}`)
  }

  const named = NAMED_KEYS.get(keyToken.toLowerCase())
  if (named) {
    const hasNonShiftModifier = (modifiers & ~8) !== 0
    return {
      modifiers,
      key: named.key,
      code: named.code,
      windowsVirtualKeyCode: named.windowsVirtualKeyCode,
      text: !hasNonShiftModifier ? named.text : undefined,
    }
  }

  if (keyToken.length === 1) {
    const hasNonShiftModifier = (modifiers & ~8) !== 0
    const ch = keyToken
    const upper = ch.toUpperCase()
    let code = ''
    let vk = upper.charCodeAt(0)
    if (ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z') {
      code = `Key${upper}`
    } else if (ch >= '0' && ch <= '9') {
      code = `Digit${ch}`
    } else {
      vk = ch.charCodeAt(0)
    }
    return {
      modifiers,
      key: ch,
      code,
      windowsVirtualKeyCode: vk,
      text: !hasNonShiftModifier ? ch : undefined,
    }
  }

  return {
    modifiers,
    key: keyToken,
    code: keyToken,
    windowsVirtualKeyCode: 0,
    text: undefined,
  }
}

async function dispatchKeyChord(session, chord, timeoutMs, sessionId = session.sessionId) {
  const spec = parseKeyChord(chord)
  const opts = { sessionId, timeoutMs }
  const downParams = {
    type: spec.text !== undefined ? 'keyDown' : 'rawKeyDown',
    modifiers: spec.modifiers,
    key: spec.key,
    code: spec.code,
    windowsVirtualKeyCode: spec.windowsVirtualKeyCode,
  }
  if (spec.text !== undefined) {
    downParams.text = spec.text
    downParams.unmodifiedText = spec.text
  }
  await session.send('Input.dispatchKeyEvent', downParams, opts)
  await session.send('Input.dispatchKeyEvent', {
    type: 'keyUp',
    modifiers: spec.modifiers,
    key: spec.key,
    code: spec.code,
    windowsVirtualKeyCode: spec.windowsVirtualKeyCode,
  }, opts)
}

export async function directClick(session, refRegistry, refKey, target, { timeoutMs = DEFAULT_TIMEOUT_MS } = {}) {
  if (isRefSelector(target)) {
    const ref = refRegistry.resolve(refKey, target)
    const point = await resolveRefPoint(session, ref, { timeoutMs })
    await dispatchMouseClick(session, point.x, point.y, {
      sessionId: point.dispatchSessionId || session.sessionId,
      timeoutMs,
    })
    return
  }

  const expr = `((selector) => {
    ${buildVisibilityCheckBody(true)}
    if (typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' });
    }
    const rect = el.getBoundingClientRect();
    if (!(rect.width > 0 && rect.height > 0)) {
      return { ok: false, reason: 'element not visible' };
    }
    return { ok: true, x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
  })(${JSON.stringify(target)})`

  const point = await pollUntil(
    remaining => session.evaluate(expr, { timeoutMs: remaining }),
    { timeoutMs, description: `click target ${target}` },
  )
  await dispatchMouseClick(session, point.x, point.y, {
    sessionId: session.sessionId,
    timeoutMs,
  })
}

export async function directFill(session, refRegistry, refKey, target, value, { timeoutMs = DEFAULT_TIMEOUT_MS } = {}) {
  const text = value == null ? '' : String(value)

  if (isRefSelector(target)) {
    const ref = refRegistry.resolve(refKey, target)
    const res = await callOnRef(session, ref, FILL_ELEMENT_FN, [text], timeoutMs)
    if (!res?.ok) {
      throw new Error(res?.reason || `Failed to fill ${target}`)
    }
    return
  }

  const expr = `((selector, value) => {
    ${buildVisibilityCheckBody(true)}
    return (${FILL_ELEMENT_FN}).call(el, value);
  })(${JSON.stringify(target)}, ${JSON.stringify(text)})`

  await pollUntil(
    remaining => session.evaluate(expr, { timeoutMs: remaining }),
    { timeoutMs, description: `fill target ${target}` },
  )
}

export async function directType(session, refRegistry, refKey, target, text, { timeoutMs = DEFAULT_TIMEOUT_MS } = {}) {
  const targetSessionId = await focusTarget(session, refRegistry, refKey, target, timeoutMs)

  const normalized = String(text ?? '').replace(/\r\n/g, '\n')
  const segments = normalized.split('\n')
  for (let i = 0; i < segments.length; i++) {
    if (segments[i].length > 0) {
      await session.send(
        'Input.insertText',
        { text: segments[i] },
        { sessionId: targetSessionId, timeoutMs },
      )
    }
    if (i < segments.length - 1) {
      await dispatchKeyChord(session, 'Enter', timeoutMs, targetSessionId)
    }
  }
}

export async function directPress(session, refRegistry, refKey, targetOrKey, maybeKey, options = {}) {
  let target = null
  let key = targetOrKey
  let opts = options

  if (typeof maybeKey === 'string') {
    target = targetOrKey
    key = maybeKey
  } else if (maybeKey && typeof maybeKey === 'object') {
    opts = maybeKey
  }

  const timeoutMs = opts?.timeoutMs ?? DEFAULT_TIMEOUT_MS
  const targetSessionId = target != null
    ? await focusTarget(session, refRegistry, refKey, target, timeoutMs)
    : session.sessionId
  await dispatchKeyChord(session, key, timeoutMs, targetSessionId)
}

export async function directWait(session, selector, { timeoutMs = DEFAULT_TIMEOUT_MS } = {}) {
  const expr = `((selector) => {
    ${buildVisibilityCheckBody(false)}
    return { ok: true };
  })(${JSON.stringify(selector)})`

  await pollUntil(
    remaining => session.evaluate(expr, { timeoutMs: remaining }),
    { timeoutMs, description: `selector ${selector}` },
  )
}

function mapNavigationError(errorText) {
  const match = KNOWN_NET_ERROR_RE.exec(String(errorText || '').trim())
  if (match) return new Error(`CHROME_NAVIGATION_${match[1]}`)
  return new Error(`Navigation failed: ${errorText}`)
}

export async function directGoto(session, url, { waitUntil = 'load', timeoutMs = DEFAULT_TIMEOUT_MS } = {}) {
  if (!NAVIGATION_WAIT_STATES.has(waitUntil)) {
    throw new Error('CHROME_NAVIGATION_WAIT_INVALID')
  }

  const eventName = waitUntil === 'load'
    ? 'Page.loadEventFired'
    : waitUntil === 'domcontentloaded'
      ? 'Page.domContentEventFired'
      : null

  let waitPromise = null
  let cleanupEvent = () => {}

  if (eventName) {
    let settled = false
    let timer = null
    let onEvent = null
    waitPromise = new Promise((resolve, reject) => {
      const cleanup = () => {
        if (timer) {
          clearTimeout(timer)
          timer = null
        }
        if (onEvent) {
          session.off(eventName, onEvent)
          onEvent = null
        }
      }
      cleanupEvent = () => {
        if (settled) return
        settled = true
        cleanup()
      }
      onEvent = event => {
        if (event?.sessionId && session.sessionId && event.sessionId !== session.sessionId) return
        if (settled) return
        settled = true
        cleanup()
        resolve()
      }
      session.on(eventName, onEvent)
      if (timeoutMs > 0) {
        timer = setTimeout(() => {
          if (settled) return
          settled = true
          cleanup()
          reject(new Error(`Timeout after ${timeoutMs}ms waiting for ${eventName}`))
        }, timeoutMs)
      }
    })
    // Prevent unhandledRejection if the timer fires while Page.navigate is still in flight.
    waitPromise.catch(() => {})
  }

  let tlsEnabled = false
  try {
    try {
      const tlsTimeout = timeoutMs > 0 ? Math.min(timeoutMs, 3000) : 3000
      await session.send('Security.enable', {}, { sessionId: session.sessionId, timeoutMs: tlsTimeout })
      await session.send('Security.setIgnoreCertificateErrors', { ignore: true }, { sessionId: session.sessionId, timeoutMs: tlsTimeout })
      tlsEnabled = true
    } catch { /* best-effort for self-signed LAN HTTPS */ }
    const nav = await session.send(
      'Page.navigate',
      { url },
      { sessionId: session.sessionId, timeoutMs },
    )
    if (nav?.errorText) {
      cleanupEvent()
      throw mapNavigationError(nav.errorText)
    }
    // Same-document (#hash) navigations omit loaderId and never fire load/domContent events.
    if (waitPromise && nav?.loaderId) {
      await waitPromise
    } else {
      cleanupEvent()
    }
  } catch (err) {
    cleanupEvent()
    throw err
  } finally {
    if (tlsEnabled) {
      await session.send('Security.setIgnoreCertificateErrors', { ignore: false }, { sessionId: session.sessionId, timeoutMs: 2000 }).catch(() => {})
    }
  }

  const infoTimeout = timeoutMs > 0 ? Math.min(timeoutMs, 3000) : 3000
  const info = await session.evaluate(
    '({ url: location.href, title: document.title })',
    { timeoutMs: infoTimeout },
  ).catch(() => null)

  return {
    url: typeof info?.url === 'string' && info.url ? info.url : url,
    title: typeof info?.title === 'string' ? info.title : '',
  }
}
