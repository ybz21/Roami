import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  ALLOWED_BATCH_OPS,
  DEFAULT_MAX_BATCH_STEPS,
  MAX_BATCH_OUTPUT_BYTES,
  executeBatch,
  validateBatchSteps,
} from './batch-runner.mjs'

test('exported constants match specification', () => {
  assert.equal(DEFAULT_MAX_BATCH_STEPS, 20)
  assert.equal(MAX_BATCH_OUTPUT_BYTES, 64 * 1024)
  assert.deepEqual(
    [...ALLOWED_BATCH_OPS].sort(),
    ['click', 'dialog', 'fill', 'goto', 'observe', 'press', 'snapshot', 'title', 'type', 'url', 'wait'],
  )
})

test('validateBatchSteps rejects malformed JSON, non-arrays, empty arrays, and bad maxSteps', () => {
  for (const input of ['{bad json', '', '{}', '123', '"hello"', 'null', '[]', [], {}, null, undefined, 42]) {
    assert.throws(() => validateBatchSteps(input), /CHROME_BATCH_INVALID/)
  }
  for (const maxSteps of [0, -1, 101, 1.5, NaN, '10']) {
    assert.throws(() => validateBatchSteps([{ op: 'url' }], { maxSteps }), /CHROME_BATCH_INVALID/)
  }
  const steps = Array.from({ length: 4 }, () => ({ op: 'url' }))
  assert.throws(() => validateBatchSteps(steps, { maxSteps: 3 }), /CHROME_BATCH_INVALID/)
  assert.equal(validateBatchSteps(steps, { maxSteps: 4 }).length, 4)
})

test('validateBatchSteps rejects non-object steps, unknown ops, and invalid common fields', () => {
  for (const badStep of [null, 'url', 123, [], { op: 'eval' }, { op: 'upload' }, { op: 123 }, {}]) {
    assert.throws(() => validateBatchSteps([badStep]), /CHROME_BATCH_INVALID/)
  }
  for (const badAs of ['', '   ', 42, null, 'a'.repeat(65)]) {
    assert.throws(() => validateBatchSteps([{ op: 'url', as: badAs }]), /CHROME_BATCH_INVALID/)
  }
  for (const badTimeout of [0, -100, 1.5, '500', NaN, Infinity, null]) {
    assert.throws(() => validateBatchSteps([{ op: 'url', timeoutMs: badTimeout }]), /CHROME_BATCH_INVALID/)
  }

  const valid = validateBatchSteps([{ op: 'url', as: 'a'.repeat(64), timeoutMs: 2500 }])
  assert.deepEqual(valid, [{ op: 'url', as: 'a'.repeat(64), timeoutMs: 2500 }])
})

test('validateBatchSteps strictly validates per-op required and optional fields', () => {
  const invalidCases = [
    // goto
    { op: 'goto' },
    { op: 'goto', url: '' },
    { op: 'goto', url: '   ' },
    { op: 'goto', url: 123 },
    { op: 'goto', url: 'https://example.com', waitUntil: 'networkidle' },
    { op: 'goto', url: 'https://example.com', waitUntil: 123 },
    // snapshot
    { op: 'snapshot', interactive: 'true' },
    { op: 'snapshot', maxChars: 0 },
    { op: 'snapshot', maxChars: -10 },
    { op: 'snapshot', maxChars: 12.5 },
    { op: 'snapshot', maxChars: '100' },
    // observe
    { op: 'observe', screenshot: true },
    { op: 'observe', screenshot: 123 },
    // click
    { op: 'click' },
    { op: 'click', target: '' },
    { op: 'click', target: 1 },
    // fill
    { op: 'fill', target: '@1' },
    { op: 'fill', value: 'hello' },
    { op: 'fill', target: '', value: 'hello' },
    { op: 'fill', target: '@1', value: 123 },
    // type
    { op: 'type', target: '@1' },
    { op: 'type', text: 'hello' },
    { op: 'type', target: '@1', text: null },
    // press
    { op: 'press' },
    { op: 'press', key: '' },
    { op: 'press', key: 'Enter', target: '' },
    { op: 'press', key: 'Enter', target: 5 },
    // wait
    { op: 'wait' },
    { op: 'wait', selector: '' },
    { op: 'wait', selector: false },
    // dialog
    { op: 'dialog' },
    { op: 'dialog', action: 'confirm' },
    { op: 'dialog', action: 1 },
    { op: 'dialog', action: 'accept', promptText: 123 },
  ]

  for (const bad of invalidCases) {
    assert.throws(
      () => validateBatchSteps([bad]),
      /CHROME_BATCH_INVALID/,
      `expected CHROME_BATCH_INVALID for ${JSON.stringify(bad)}`,
    )
  }

  const validJson = JSON.stringify([
    { op: 'goto', url: 'https://example.com', waitUntil: 'domcontentloaded', extraIgnored: true },
    { op: 'snapshot', interactive: true, maxChars: 4000, as: 'snap' },
    { op: 'observe', screenshot: '/tmp/out.png' },
    { op: 'click', target: '@2' },
    { op: 'fill', target: '@1', value: '' },
    { op: 'type', target: '#q', text: 'hello' },
    { op: 'press', key: 'Enter' },
    { op: 'press', key: 'Tab', target: '@1' },
    { op: 'wait', selector: '.done' },
    { op: 'url' },
    { op: 'title' },
    { op: 'dialog', action: 'accept', promptText: 'yes' },
    { op: 'dialog', action: 'dismiss' },
  ])

  const normalized = validateBatchSteps(validJson)
  assert.equal(normalized.length, 13)
  assert.deepEqual(normalized[0], { op: 'goto', url: 'https://example.com', waitUntil: 'domcontentloaded' })
  assert.equal('extraIgnored' in normalized[0], false)
  assert.deepEqual(normalized[1], { op: 'snapshot', interactive: true, maxChars: 4000, as: 'snap' })
  assert.deepEqual(normalized[4], { op: 'fill', target: '@1', value: '' })
  assert.deepEqual(normalized[11], { op: 'dialog', action: 'accept', promptText: 'yes' })
})

test('executeBatch runs multi-step sequential flow and collects results with labels', async () => {
  const trace = []
  const handlers = {
    goto: async (step, ctx) => {
      trace.push(`goto:${ctx.index}:${step.url}`)
      assert.ok(ctx.remainingMs > 0)
      return { url: step.url }
    },
    snapshot: async (step, ctx) => {
      trace.push(`snapshot:${ctx.index}`)
      return { content: '@1 textbox "Email"\n@2 button "Submit"' }
    },
    fill: async (step, ctx) => {
      trace.push(`fill:${ctx.index}:${step.target}=${step.value}`)
      return { filled: true }
    },
    click: async (step, ctx) => {
      trace.push(`click:${ctx.index}:${step.target}`)
      return { clicked: true }
    },
    url: async (_step, ctx) => {
      trace.push(`url:${ctx.index}`)
      return 'https://example.com/dashboard'
    },
  }

  const stepsJson = JSON.stringify([
    { op: 'goto', url: 'https://example.com/login', waitUntil: 'load' },
    { op: 'snapshot', interactive: true, as: 'login_form' },
    { op: 'fill', target: '@1', value: 'user@example.com' },
    { op: 'click', target: '@2' },
    { op: 'url', as: 'final_url' },
  ])

  const out = await executeBatch(stepsJson, handlers, { timeoutMs: 10000 })

  assert.deepEqual(trace, [
    'goto:0:https://example.com/login',
    'snapshot:1',
    'fill:2:@1=user@example.com',
    'click:3:@2',
    'url:4',
  ])
  assert.equal(out.ok, true)
  assert.equal(out.completedSteps, 5)
  assert.equal(out.truncated, false)
  assert.equal(out.results.length, 5)
  assert.deepEqual(out.results[0], { index: 0, op: 'goto', ok: true, result: { url: 'https://example.com/login' } })
  assert.deepEqual(out.results[1], {
    index: 1,
    op: 'snapshot',
    as: 'login_form',
    ok: true,
    result: { content: '@1 textbox "Email"\n@2 button "Submit"' },
  })
  assert.deepEqual(out.results[4], {
    index: 4,
    op: 'url',
    as: 'final_url',
    ok: true,
    result: 'https://example.com/dashboard',
  })
})

test('executeBatch validates all steps before executing any handler', async () => {
  let called = 0
  await assert.rejects(
    executeBatch(
      [
        { op: 'url' },
        { op: 'click', target: '' },
      ],
      {
        url: async () => { called++; return 'https://example.com' },
        click: async () => { called++; return {} },
      },
    ),
    /CHROME_BATCH_INVALID/,
  )
  assert.equal(called, 0)
})

test('executeBatch fails fast and attaches completedSteps and failedStep metadata', async () => {
  const executed = []
  const boom = Object.assign(new Error('CHROME_REF_STALE: @2'), { code: 'CHROME_REF_STALE' })

  await assert.rejects(
    executeBatch(
      [
        { op: 'goto', url: 'https://example.com' },
        { op: 'snapshot', as: 'page' },
        { op: 'click', target: '@2', as: 'submit_btn' },
        { op: 'url' },
      ],
      {
        goto: async () => { executed.push(0); return { ok: true } },
        snapshot: async () => { executed.push(1); return { content: 'snap' } },
        click: async () => { executed.push(2); throw boom },
        url: async () => { executed.push(3); return 'https://example.com' },
      },
    ),
    (err) => {
      assert.equal(err, boom)
      assert.equal(err.completedSteps, 2)
      assert.deepEqual(err.failedStep, { index: 2, op: 'click', as: 'submit_btn' })
      return true
    },
  )
  assert.deepEqual(executed, [0, 1, 2])
})

test('executeBatch enforces shared deadline timeout with CHROME_BATCH_TIMEOUT', async () => {
  const executed = []
  const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

  await assert.rejects(
    executeBatch(
      [
        { op: 'goto', url: 'https://example.com' },
        { op: 'url', as: 'after_slow' },
      ],
      {
        goto: async () => {
          executed.push('goto')
          await sleep(40)
          return { ok: true }
        },
        url: async () => {
          executed.push('url')
          return 'https://example.com'
        },
      },
      { timeoutMs: 20 },
    ),
    (err) => {
      assert.match(err.message, /CHROME_BATCH_TIMEOUT/)
      assert.equal(err.code, 'CHROME_BATCH_TIMEOUT')
      assert.equal(err.completedSteps, 1)
      assert.deepEqual(err.failedStep, { index: 1, op: 'url', as: 'after_slow' })
      return true
    },
  )
  assert.deepEqual(executed, ['goto'])
})

test('executeBatch caps per-step remainingMs by step.timeoutMs', async () => {
  const budgets = []
  await executeBatch(
    [
      { op: 'url', timeoutMs: 500 },
      { op: 'title' },
    ],
    {
      url: async (_step, ctx) => { budgets.push(ctx.remainingMs); return 'https://example.com' },
      title: async (_step, ctx) => { budgets.push(ctx.remainingMs); return 'Example' },
    },
    { timeoutMs: 10000 },
  )
  assert.equal(budgets[0], 500)
  assert.ok(budgets[1] > 500 && budgets[1] <= 10000)
})

test('executeBatch truncates oldest step outputs first and preserves latest step within maxOutputBytes', async () => {
  const out = await executeBatch(
    [
      { op: 'snapshot', as: 'first_snap' },
      { op: 'snapshot', as: 'second_snap' },
      { op: 'url', as: 'final_url' },
    ],
    {
      snapshot: async (step) => ({
        content: (step.as === 'first_snap' ? 'A' : 'B').repeat(600),
      }),
      url: async () => 'https://example.com/preserved-final',
    },
    { maxOutputBytes: 900 },
  )

  assert.equal(out.ok, true)
  assert.equal(out.completedSteps, 3)
  assert.equal(out.truncated, true)
  assert.ok(Buffer.byteLength(JSON.stringify(out), 'utf8') <= 900)
  // Latest step is preserved intact; oldest step was truncated first.
  assert.equal(out.results[2].result, 'https://example.com/preserved-final')
  assert.ok(out.results[0].result.content.includes('[truncated]'))
  assert.ok(out.results[0].result.content.length < 600)
})

test('executeBatch truncates string results safely with multibyte UTF-8 and throws CHROME_BATCH_OUTPUT_LIMIT when irreducible', async () => {
  const out = await executeBatch(
    [
      { op: 'title' },
      { op: 'url' },
    ],
    {
      title: async () => '🚀'.repeat(200),
      url: async () => 'https://example.com/ok',
    },
    { maxOutputBytes: 300 },
  )

  assert.equal(out.truncated, true)
  assert.ok(Buffer.byteLength(JSON.stringify(out), 'utf8') <= 300)
  assert.equal(out.results[1].result, 'https://example.com/ok')
  // Ensure no broken surrogate pair in truncated emoji string.
  assert.equal(out.results[0].result.isWellFormed(), true)

  await assert.rejects(
    executeBatch(
      [{ op: 'url' }],
      { url: async () => 'https://example.com' },
      { maxOutputBytes: 20 },
    ),
    (err) => {
      assert.match(err.message, /CHROME_BATCH_OUTPUT_LIMIT/)
      assert.equal(err.code, 'CHROME_BATCH_OUTPUT_LIMIT')
      assert.equal(err.completedSteps, 1)
      return true
    },
  )
})
