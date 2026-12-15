// Coalesces split PTY frames bracketed by DEC synchronized output (?2026h..?2026l)
// or cursor-hidden TUI redraws (?25l..?25h) into atomic xterm writes.

export interface TerminalOutputBatcherOptions {
  /** Inactivity timeout (ms) for an unterminated ?2026h synchronized update. */
  syncTimeoutMs?: number
  /** Inactivity timeout (ms) for a ?25l cursor-hide burst (keeps idle hidden-cursor TUIs responsive). */
  cursorTimeoutMs?: number
  /** Hard upper bound (ms) on buffering an active multi-chunk frame before forcing a flush. */
  maxFrameDurationMs?: number
  /** Upper bound on buffered bytes before forcing an immediate flush. */
  maxBufferedBytes?: number
  setTimer?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>
  clearTimer?: (id: ReturnType<typeof setTimeout>) => void
  now?: () => number
}

export interface TerminalOutputBatcher {
  push: (chunk: Uint8Array) => void
  flush: () => void
  dispose: () => void
}

const DEFAULT_SYNC_TIMEOUT_MS = 120
const DEFAULT_CURSOR_TIMEOUT_MS = 80
const DEFAULT_MAX_FRAME_DURATION_MS = 250
const DEFAULT_MAX_BUFFERED_BYTES = 256 * 1024

const enum ScanState {
  Ground = 0,
  Esc = 1,
  Csi = 2,
  DecParam = 3,
}

function concatChunks(chunks: Uint8Array[]): Uint8Array {
  if (chunks.length === 1) return chunks[0]
  let total = 0
  for (const c of chunks) total += c.length
  const out = new Uint8Array(total)
  let offset = 0
  for (const c of chunks) {
    out.set(c, offset)
    offset += c.length
  }
  return out
}

export function createTerminalOutputBatcher(
  emit: (data: Uint8Array) => void,
  options: TerminalOutputBatcherOptions = {},
): TerminalOutputBatcher {
  const syncTimeoutMs = options.syncTimeoutMs ?? DEFAULT_SYNC_TIMEOUT_MS
  const cursorTimeoutMs = options.cursorTimeoutMs ?? DEFAULT_CURSOR_TIMEOUT_MS
  const maxFrameDurationMs = options.maxFrameDurationMs ?? DEFAULT_MAX_FRAME_DURATION_MS
  const maxBufferedBytes = options.maxBufferedBytes ?? DEFAULT_MAX_BUFFERED_BYTES
  const setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms))
  const clearTimer = options.clearTimer ?? ((id) => clearTimeout(id))
  const now = options.now ?? (() => Date.now())

  let disposed = false
  let state = ScanState.Ground
  let paramBuf = ''
  let seqStartInChunk = -1

  let syncActive = false
  let cursorHidden = false
  // Once a ?25l safety timeout fires (TUI leaves cursor hidden while idle), pass bytes through
  // immediately until the TUI shows the cursor (?25h) again.
  let cursorHiddenIdle = false

  let pending: Uint8Array[] = []
  let pendingBytes = 0
  let frameStartAt = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  const clearPendingTimer = () => {
    if (timer !== undefined) {
      clearTimer(timer)
      timer = undefined
    }
  }

  const emitNow = (chunks: Uint8Array[]) => {
    if (disposed || chunks.length === 0) return
    const merged = concatChunks(chunks)
    if (merged.length > 0) emit(merged)
  }

  const flush = () => {
    clearPendingTimer()
    frameStartAt = 0
    if (pending.length === 0) return
    const batch = pending
    pending = []
    pendingBytes = 0
    emitNow(batch)
  }

  const expireFrame = () => {
    timer = undefined
    if (disposed) return
    if (syncActive) syncActive = false
    if (cursorHidden) {
      cursorHidden = false
      cursorHiddenIdle = true
    }
    flush()
  }

  const armTimer = () => {
    const idleMs = syncActive ? syncTimeoutMs : cursorTimeoutMs
    const currentNow = now()
    if (frameStartAt === 0) frameStartAt = currentNow
    const remainingCap = Math.max(0, maxFrameDurationMs - (currentNow - frameStartAt))
    if (remainingCap === 0) {
      expireFrame()
      return
    }
    const waitMs = Math.min(idleMs, remainingCap)
    clearPendingTimer()
    timer = setTimer(expireFrame, waitMs)
  }

  const isBuffering = () => syncActive || cursorHidden

  const push = (chunk: Uint8Array) => {
    if (disposed || chunk.length === 0) return

    seqStartInChunk = -1
    // Tracks the latest boundary inside this chunk where no frame is open.
    // Consecutive complete frames in one chunk stay coalesced into a single emit,
    // while a trailing open frame splits cleanly at this boundary.
    let safeSplit = -1

    for (let i = 0; i < chunk.length; i++) {
      const b = chunk[i]
      if (state === ScanState.Ground) {
        if (b === 0x1b) {
          state = ScanState.Esc
          seqStartInChunk = i
        }
        continue
      }
      if (state === ScanState.Esc) {
        if (b === 0x5b) {
          state = ScanState.Csi
        } else if (b === 0x1b) {
          seqStartInChunk = i
        } else {
          state = ScanState.Ground
          seqStartInChunk = -1
        }
        continue
      }
      if (state === ScanState.Csi) {
        if (b === 0x3f) {
          state = ScanState.DecParam
          paramBuf = ''
        } else if (b === 0x1b) {
          state = ScanState.Esc
          seqStartInChunk = i
        } else {
          state = ScanState.Ground
          seqStartInChunk = -1
        }
        continue
      }
      // ScanState.DecParam
      if ((b >= 0x30 && b <= 0x39) || b === 0x3b) {
        if (paramBuf.length < 32) paramBuf += String.fromCharCode(b)
        continue
      }
      state = ScanState.Ground
      const start = seqStartInChunk
      seqStartInChunk = -1
      if (b !== 0x68 && b !== 0x6c) {
        if (b === 0x1b) {
          state = ScanState.Esc
          seqStartInChunk = i
        }
        continue
      }

      const enable = b === 0x68
      const wasBuffering = isBuffering()
      const parts = paramBuf.split(';')
      for (const part of parts) {
        if (part === '2026') {
          syncActive = enable
        } else if (part === '25') {
          if (enable) {
            cursorHidden = false
            cursorHiddenIdle = false
          } else if (!cursorHiddenIdle) {
            cursorHidden = true
          }
        }
      }
      const nowBuffering = isBuffering()

      if (!wasBuffering && nowBuffering) {
        safeSplit = start >= 0 ? start : 0
        frameStartAt = now()
      } else if (wasBuffering && !nowBuffering) {
        safeSplit = i + 1
        frameStartAt = 0
      }
    }

    if (!isBuffering()) {
      clearPendingTimer()
      frameStartAt = 0
      if (pending.length > 0) {
        pending.push(chunk)
        pendingBytes += chunk.length
        flush()
      } else {
        emitNow([chunk])
      }
      return
    }

    if (safeSplit >= 0) {
      if (safeSplit > 0 || pending.length > 0) {
        if (safeSplit > 0) {
          pending.push(chunk.subarray(0, safeSplit))
          pendingBytes += safeSplit
        }
        flush()
      }
      const openTail = chunk.subarray(safeSplit)
      if (openTail.length > 0) {
        frameStartAt = now()
        pending.push(openTail)
        pendingBytes += openTail.length
      }
    } else {
      pending.push(chunk)
      pendingBytes += chunk.length
    }

    if (pendingBytes >= maxBufferedBytes) {
      flush()
    } else if (pending.length > 0) {
      armTimer()
    }
  }

  const dispose = () => {
    disposed = true
    clearPendingTimer()
    frameStartAt = 0
    pending = []
    pendingBytes = 0
  }

  return { push, flush, dispose }
}
