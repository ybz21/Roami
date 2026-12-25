// Declarative JSON batch validator and sequential step runner.

export const DEFAULT_MAX_BATCH_STEPS = 20
export const MAX_BATCH_OUTPUT_BYTES = 64 * 1024
export const ALLOWED_BATCH_OPS = new Set([
  'goto',
  'snapshot',
  'observe',
  'click',
  'fill',
  'type',
  'press',
  'wait',
  'url',
  'title',
  'dialog',
])

const MAX_ALLOWED_STEPS = 100
const MAX_LABEL_LENGTH = 64
const ALLOWED_WAIT_UNTIL = new Set(['load', 'domcontentloaded', 'commit'])
const ALLOWED_DIALOG_ACTIONS = new Set(['accept', 'dismiss'])
const TRUNCATION_MARKER = '[truncated]'

function batchError(code, detail, extra = null) {
  const err = new Error(detail ? `${code}: ${detail}` : code)
  err.code = code
  if (extra) Object.assign(err, extra)
  return err
}

function isPlainObject(value) {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return false
  const proto = Object.getPrototypeOf(value)
  return proto === Object.prototype || proto === null
}

function isPositiveInt(value) {
  return Number.isInteger(value) && value > 0
}

function requireNonEmptyString(step, field, index) {
  const value = step[field]
  if (typeof value !== 'string' || value.trim().length === 0) {
    throw batchError('CHROME_BATCH_INVALID', `step[${index}] (${step.op}) requires non-empty string "${field}"`)
  }
  return value
}

function requireString(step, field, index) {
  const value = step[field]
  if (typeof value !== 'string') {
    throw batchError('CHROME_BATCH_INVALID', `step[${index}] (${step.op}) requires string "${field}"`)
  }
  return value
}

function normalizeOpFields(step, index) {
  switch (step.op) {
    case 'goto': {
      const out = { url: requireNonEmptyString(step, 'url', index) }
      if (step.waitUntil !== undefined) {
        if (typeof step.waitUntil !== 'string' || !ALLOWED_WAIT_UNTIL.has(step.waitUntil)) {
          throw batchError('CHROME_BATCH_INVALID', `step[${index}] (goto) has invalid waitUntil "${step.waitUntil}"`)
        }
        out.waitUntil = step.waitUntil
      }
      return out
    }
    case 'snapshot': {
      const out = {}
      if (step.interactive !== undefined) {
        if (typeof step.interactive !== 'boolean') {
          throw batchError('CHROME_BATCH_INVALID', `step[${index}] (snapshot) "interactive" must be a boolean`)
        }
        out.interactive = step.interactive
      }
      if (step.maxChars !== undefined) {
        if (!isPositiveInt(step.maxChars)) {
          throw batchError('CHROME_BATCH_INVALID', `step[${index}] (snapshot) "maxChars" must be a positive integer`)
        }
        out.maxChars = step.maxChars
      }
      return out
    }
    case 'observe': {
      const out = {}
      if (step.screenshot !== undefined) {
        if (typeof step.screenshot !== 'string') {
          throw batchError('CHROME_BATCH_INVALID', `step[${index}] (observe) "screenshot" must be a string`)
        }
        out.screenshot = step.screenshot
      }
      return out
    }
    case 'click':
      return { target: requireNonEmptyString(step, 'target', index) }
    case 'fill':
      return {
        target: requireNonEmptyString(step, 'target', index),
        value: requireString(step, 'value', index),
      }
    case 'type':
      return {
        target: requireNonEmptyString(step, 'target', index),
        text: requireString(step, 'text', index),
      }
    case 'press': {
      const out = { key: requireNonEmptyString(step, 'key', index) }
      if (step.target !== undefined) {
        out.target = requireNonEmptyString(step, 'target', index)
      }
      return out
    }
    case 'wait':
      return { selector: requireNonEmptyString(step, 'selector', index) }
    case 'url':
    case 'title':
      return {}
    case 'dialog': {
      if (typeof step.action !== 'string' || !ALLOWED_DIALOG_ACTIONS.has(step.action)) {
        throw batchError('CHROME_BATCH_INVALID', `step[${index}] (dialog) "action" must be "accept" or "dismiss"`)
      }
      const out = { action: step.action }
      if (step.promptText !== undefined) {
        if (typeof step.promptText !== 'string') {
          throw batchError('CHROME_BATCH_INVALID', `step[${index}] (dialog) "promptText" must be a string`)
        }
        out.promptText = step.promptText
      }
      return out
    }
    default:
      throw batchError('CHROME_BATCH_INVALID', `step[${index}] has unsupported op "${step.op}"`)
  }
}

export function validateBatchSteps(rawInput, { maxSteps = DEFAULT_MAX_BATCH_STEPS } = {}) {
  if (!Number.isInteger(maxSteps) || maxSteps < 1 || maxSteps > MAX_ALLOWED_STEPS) {
    throw batchError('CHROME_BATCH_INVALID', `maxSteps must be an integer between 1 and ${MAX_ALLOWED_STEPS}`)
  }

  let parsed = rawInput
  if (typeof rawInput === 'string') {
    try {
      parsed = JSON.parse(rawInput)
    } catch (err) {
      throw batchError('CHROME_BATCH_INVALID', `malformed JSON: ${err.message}`)
    }
  }

  if (!Array.isArray(parsed)) {
    throw batchError('CHROME_BATCH_INVALID', 'batch steps must be a JSON array')
  }
  if (parsed.length === 0) {
    throw batchError('CHROME_BATCH_INVALID', 'batch steps must be a non-empty array')
  }
  if (parsed.length > maxSteps) {
    throw batchError('CHROME_BATCH_INVALID', `batch has ${parsed.length} steps, exceeding maxSteps (${maxSteps})`)
  }

  return parsed.map((rawStep, index) => {
    if (!isPlainObject(rawStep)) {
      throw batchError('CHROME_BATCH_INVALID', `step[${index}] must be a plain object`)
    }
    if (typeof rawStep.op !== 'string' || !ALLOWED_BATCH_OPS.has(rawStep.op)) {
      throw batchError('CHROME_BATCH_INVALID', `step[${index}] has invalid op "${String(rawStep.op)}"`)
    }

    const normalized = { op: rawStep.op, ...normalizeOpFields(rawStep, index) }

    if (rawStep.as !== undefined) {
      if (typeof rawStep.as !== 'string' || rawStep.as.trim().length === 0 || rawStep.as.length > MAX_LABEL_LENGTH) {
        throw batchError('CHROME_BATCH_INVALID', `step[${index}] "as" must be a non-empty string <= ${MAX_LABEL_LENGTH} chars`)
      }
      normalized.as = rawStep.as
    }

    if (rawStep.timeoutMs !== undefined) {
      if (!isPositiveInt(rawStep.timeoutMs)) {
        throw batchError('CHROME_BATCH_INVALID', `step[${index}] "timeoutMs" must be a positive integer`)
      }
      normalized.timeoutMs = rawStep.timeoutMs
    }

    return normalized
  })
}

function stepMeta(index, step) {
  return { index, op: step.op, ...(step.as ? { as: step.as } : {}) }
}

function serializedByteLength(value) {
  return Buffer.byteLength(JSON.stringify(value), 'utf8')
}

function safePrefix(str, len) {
  if (len <= 0) return ''
  if (len >= str.length) return str
  const last = str.charCodeAt(len - 1)
  // Avoid splitting a UTF-16 surrogate pair.
  const end = last >= 0xd800 && last <= 0xdbff ? len - 1 : len
  return str.slice(0, end)
}

function getTruncatableString(entry) {
  if (typeof entry.result === 'string') return { kind: 'result', value: entry.result }
  if (isPlainObject(entry.result) && typeof entry.result.content === 'string') {
    return { kind: 'content', value: entry.result.content }
  }
  return null
}

function setTruncatableString(entry, kind, value) {
  if (kind === 'result') {
    entry.result = value
  } else {
    entry.result = { ...entry.result, content: value }
  }
}

function enforceOutputLimit(payload, maxOutputBytes) {
  if (serializedByteLength(payload) <= maxOutputBytes) return payload

  payload.truncated = true
  const { results } = payload

  // Truncate oldest steps first so the latest step output stays intact whenever possible.
  for (let i = 0; i < results.length && serializedByteLength(payload) > maxOutputBytes; i++) {
    const field = getTruncatableString(results[i])
    if (!field || field.value.length === 0) continue

    const original = field.value
    setTruncatableString(results[i], field.kind, TRUNCATION_MARKER)

    if (serializedByteLength(payload) > maxOutputBytes) {
      // Even the marker is still over budget; keep marker only if shorter than original, then continue.
      if (Buffer.byteLength(TRUNCATION_MARKER, 'utf8') >= Buffer.byteLength(original, 'utf8')) {
        setTruncatableString(results[i], field.kind, '')
      }
      continue
    }

    // Binary search for the longest prefix + marker that fits within maxOutputBytes.
    let lo = 0
    let hi = original.length
    while (lo < hi) {
      const mid = Math.ceil((lo + hi) / 2)
      setTruncatableString(results[i], field.kind, safePrefix(original, mid) + TRUNCATION_MARKER)
      if (serializedByteLength(payload) <= maxOutputBytes) {
        lo = mid
      } else {
        hi = mid - 1
      }
    }
    setTruncatableString(results[i], field.kind, safePrefix(original, lo) + TRUNCATION_MARKER)
  }

  // Second pass: strip markers to empty strings if the markers themselves pushed over budget.
  for (let i = 0; i < results.length && serializedByteLength(payload) > maxOutputBytes; i++) {
    const field = getTruncatableString(results[i])
    if (!field || field.value.length === 0) continue
    setTruncatableString(results[i], field.kind, '')
  }

  if (serializedByteLength(payload) > maxOutputBytes) {
    throw batchError(
      'CHROME_BATCH_OUTPUT_LIMIT',
      `batch output exceeds maxOutputBytes (${maxOutputBytes}) after truncation`,
      { completedSteps: results.length },
    )
  }

  return payload
}

export async function executeBatch(
  steps,
  handlers,
  { timeoutMs = 30000, maxOutputBytes = MAX_BATCH_OUTPUT_BYTES, maxSteps = DEFAULT_MAX_BATCH_STEPS } = {},
) {
  if (typeof timeoutMs !== 'number' || !Number.isFinite(timeoutMs) || timeoutMs < 0) {
    throw batchError('CHROME_BATCH_INVALID', 'timeoutMs must be a non-negative finite number')
  }
  if (!isPositiveInt(maxOutputBytes)) {
    throw batchError('CHROME_BATCH_INVALID', 'maxOutputBytes must be a positive integer')
  }
  if (!handlers || typeof handlers !== 'object') {
    throw batchError('CHROME_BATCH_INVALID', 'handlers must be an object')
  }

  const normalizedSteps = validateBatchSteps(steps, { maxSteps })

  for (let i = 0; i < normalizedSteps.length; i++) {
    const op = normalizedSteps[i].op
    if (typeof handlers[op] !== 'function') {
      throw batchError('CHROME_BATCH_INVALID', `missing handler for op "${op}"`)
    }
  }

  const deadline = timeoutMs > 0 ? Date.now() + timeoutMs : 0
  const results = []

  for (let index = 0; index < normalizedSteps.length; index++) {
    const step = normalizedSteps[index]
    let remainingMs = 0
    if (deadline > 0) {
      remainingMs = deadline - Date.now()
      if (remainingMs <= 0) {
        throw batchError('CHROME_BATCH_TIMEOUT', `batch deadline exceeded before step[${index}] (${step.op})`, {
          completedSteps: results.length,
          failedStep: stepMeta(index, step),
        })
      }
    }

    const stepBudget = step.timeoutMs
      ? (deadline > 0 ? Math.min(remainingMs, step.timeoutMs) : step.timeoutMs)
      : remainingMs

    try {
      const result = await handlers[step.op](step, { index, remainingMs: stepBudget })
      results.push({
        ...stepMeta(index, step),
        ok: true,
        result,
      })
    } catch (rawErr) {
      const err = rawErr instanceof Error ? rawErr : new Error(String(rawErr))
      err.completedSteps = results.length
      err.failedStep = stepMeta(index, step)
      throw err
    }
  }

  return enforceOutputLimit(
    {
      ok: true,
      completedSteps: results.length,
      results,
      truncated: false,
    },
    maxOutputBytes,
  )
}
