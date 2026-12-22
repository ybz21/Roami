import assert from 'node:assert/strict'
import { test } from 'node:test'
import { mkdtempSync, writeFileSync, existsSync, readFileSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { spawn } from 'node:child_process'
import net from 'node:net'
import { fileURLToPath } from 'node:url'
import {
  parseProcStat,
  isDriverDaemonCmdline,
  acquireDaemonSingleton,
  terminateStaleDaemon,
} from './driver.mjs'

const DRIVER_PATH = fileURLToPath(new URL('./driver.mjs', import.meta.url))

test('parseProcStat extracts state and starttime even when comm contains spaces and parens', () => {
  const fields = Array.from({ length: 22 }, (_, i) => String(i + 100))
  fields[0] = 'S'
  fields[19] = '987654321'
  const line = `4242 (node (driver) v2) ${fields.join(' ')}\n`
  assert.deepEqual(parseProcStat(line), { state: 'S', startTime: '987654321' })

  fields[0] = 'Z'
  assert.deepEqual(parseProcStat(`4242 (node) ${fields.join(' ')}\n`), { state: 'Z', startTime: '987654321' })
})

test('isDriverDaemonCmdline matches only driver.mjs _daemon processes', () => {
  assert.equal(isDriverDaemonCmdline('/usr/bin/node\0/home/ai/.roami/cache/chrome-runtime/driver.mjs\0_daemon\0'), true)
  assert.equal(isDriverDaemonCmdline('node /tmp/driver.mjs _daemon'), true)
  assert.equal(isDriverDaemonCmdline('/usr/bin/node\0/home/ai/.roami/cache/chrome-runtime/driver.mjs\0tabs\0'), false)
  assert.equal(isDriverDaemonCmdline('claude --session foo'), false)
  assert.equal(isDriverDaemonCmdline('google-chrome --remote-debugging-port=9222'), false)
})

test('acquireDaemonSingleton acquires lock, detects live owner, and cleans up on release', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'chrome-singleton-'))
  const sockPath = join(dir, 'cli.sock')
  try {
    const first = await acquireDaemonSingleton(sockPath, {
      selfPid: 1001,
      selfStartTime: '11111',
      readIdentity: (pid) => pid === 1001 ? { pid: 1001, startTime: '11111', cmdline: 'node driver.mjs _daemon', isDriverDaemon: true } : null,
      probe: async () => true,
    })
    assert.equal(first.acquired, true)
    assert.equal(first.isOwned(), true)
    assert.equal(existsSync(sockPath + '.lock'), true)

    // Create a placeholder socket file so second caller sees reachable socket.
    writeFileSync(sockPath, '')
    const second = await acquireDaemonSingleton(sockPath, {
      selfPid: 1002,
      selfStartTime: '22222',
      readIdentity: (pid) => pid === 1001 ? { pid: 1001, startTime: '11111', cmdline: 'node driver.mjs _daemon', isDriverDaemon: true } : null,
      probe: async () => true,
    })
    assert.equal(second.acquired, false)
    assert.equal(second.reason, 'already_running')
    assert.equal(second.ownerPid, 1001)

    first.release()
    assert.equal(existsSync(sockPath + '.lock'), false)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

test('acquireDaemonSingleton reclaims stale lock without killing recycled unrelated PID', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'chrome-recycled-'))
  const sockPath = join(dir, 'cli.sock')
  const killed = []
  try {
    writeFileSync(sockPath + '.lock', JSON.stringify({
      pid: 2001,
      startTime: '10000',
      startedAt: Date.now() - 60000,
      sockPath,
    }))
    writeFileSync(sockPath, '')

    const res = await acquireDaemonSingleton(sockPath, {
      selfPid: 2002,
      selfStartTime: '20000',
      readIdentity: (pid) => pid === 2001
        ? { pid: 2001, startTime: '99999', cmdline: 'claude --agent', isDriverDaemon: false }
        : null,
      killProcess: (pid, sig) => killed.push([pid, sig]),
      probe: async () => false,
    })
    assert.equal(res.acquired, true)
    assert.deepEqual(killed, [])
    assert.equal(JSON.parse(readFileSync(sockPath + '.lock', 'utf8')).pid, 2002)
    res.release()
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

test('acquireDaemonSingleton terminates wedged orphan driver daemon past grace period', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'chrome-orphan-'))
  const sockPath = join(dir, 'cli.sock')
  const signals = []
  let orphanAlive = true
  try {
    writeFileSync(sockPath + '.lock', JSON.stringify({
      pid: 3001,
      startTime: '33333',
      startedAt: Date.now() - 20000,
      sockPath,
    }))
    writeFileSync(sockPath, '')

    const res = await acquireDaemonSingleton(sockPath, {
      selfPid: 3002,
      selfStartTime: '44444',
      startGraceMs: 100,
      termWaitMs: 100,
      pause: async () => {},
      readIdentity: (pid) => {
        if (pid === 3001 && orphanAlive) {
          return { pid: 3001, startTime: '33333', cmdline: 'node driver.mjs _daemon', isDriverDaemon: true }
        }
        return null
      },
      killProcess: (pid, sig) => {
        signals.push([pid, sig])
        if (sig === 'SIGTERM') orphanAlive = false
      },
      probe: async () => false,
    })
    assert.equal(res.acquired, true)
    assert.deepEqual(signals, [[3001, 'SIGTERM']])
    assert.equal(JSON.parse(readFileSync(sockPath + '.lock', 'utf8')).pid, 3002)
    res.release()
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

test('terminateStaleDaemon escalates to SIGKILL when orphan ignores SIGTERM', async () => {
  const signals = []
  let alive = true
  const ok = await terminateStaleDaemon(
    { pid: 4001, startTime: '55555' },
    {
      selfPid: 4002,
      termWaitMs: 60,
      pause: async () => new Promise((r) => setTimeout(r, 15)),
      readIdentity: (pid) => (pid === 4001 && alive)
        ? { pid: 4001, startTime: '55555', cmdline: 'node driver.mjs _daemon', isDriverDaemon: true }
        : null,
      killProcess: (pid, sig) => {
        signals.push([pid, sig])
        if (sig === 'SIGKILL') alive = false
      },
    },
  )
  assert.equal(ok, true)
  assert.equal(signals[0][0], 4001)
  assert.equal(signals[0][1], 'SIGTERM')
  assert.equal(signals[signals.length - 1][1], 'SIGKILL')
})

test('concurrent _daemon launches converge to a single live process and clean up on SIGTERM', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'chrome-daemon-race-'))
  const baseSock = join(dir, 'cli.sock')
  const sockPath = baseSock + '.scoped-v6'
  const lockPath = sockPath + '.lock'
  const children = []
  try {
    const env = {
      ...process.env,
      TTMUX_CHROME_SOCK: baseSock,
      TTMUX_CHROME_DAEMON_LOG: join(dir, 'daemon.log'),
      TTMUX_CHROME_DAEMON_IDLE: '30',
    }
    const exits = []
    for (let i = 0; i < 3; i++) {
      const child = spawn(process.execPath, [DRIVER_PATH, '_daemon'], { env, stdio: 'ignore' })
      children.push(child)
      exits.push(new Promise((resolve) => child.once('exit', (code, signal) => resolve({ pid: child.pid, code, signal }))))
    }

    // Wait for socket to come up.
    let connected = false
    for (let i = 0; i < 60; i++) {
      if (existsSync(sockPath)) {
        connected = await new Promise((resolve) => {
          const s = net.connect(sockPath)
          s.once('connect', () => { s.destroy(); resolve(true) })
          s.once('error', () => { s.destroy(); resolve(false) })
        })
        if (connected) break
      }
      await new Promise((r) => setTimeout(r, 50))
    }
    assert.equal(connected, true, 'singleton daemon socket should accept connections')

    // Give losing racers time to observe the winner and exit 0.
    await new Promise((r) => setTimeout(r, 300))
    const lockData = JSON.parse(readFileSync(lockPath, 'utf8'))
    const alivePids = children.filter((c) => c.exitCode === null && c.signalCode === null).map((c) => c.pid)
    assert.deepEqual(alivePids, [lockData.pid], 'strictly one _daemon process must remain alive')

    // Send SIGTERM to the winning daemon and verify clean exit & file cleanup.
    process.kill(lockData.pid, 'SIGTERM')
    const results = await Promise.all(exits)
    for (const r of results) {
      assert.equal(r.code, 0, `expected clean exit for pid ${r.pid}, got ${JSON.stringify(r)}`)
    }
    assert.equal(existsSync(sockPath), false, 'socket should be removed on shutdown')
    assert.equal(existsSync(lockPath), false, 'lock file should be removed on shutdown')
  } finally {
    for (const c of children) {
      if (c.exitCode === null && c.signalCode === null) {
        try { c.kill('SIGKILL') } catch {}
      }
    }
    rmSync(dir, { recursive: true, force: true })
  }
})
