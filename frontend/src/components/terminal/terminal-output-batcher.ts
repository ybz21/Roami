// Coalesces split PTY frames bracketed by DEC synchronized output (?2026h..?2026l)
// or cursor-hidden TUI redraws (?25l..?25h, used by agy/Ink) into one atomic xterm write.

export interface TerminalOutputBatcherOptions {
  /** Safety timeout (ms) for an unterminated ?2026h synchronized update. */
  syncTimeoutMs?: number
  /** Safety timeout (ms) for a ?25l cursor-hide burst (keeps idle hidden-cursor TUIs responsive). */
  cursorTimeoutMs?: number
  /** Upper bound on buffered bytes before forcing an immediate flush. */
  maxBufferedBytes?: number
  setTimer?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>
  clearTimer?: (id: ReturnType<typeof setTimeout>) => void
}

export interface TerminalOutputBatcher {
  push: (chunk: Uint8Array) => void
  flush: () => void
  dispose: () => void
}

const DEFAULT_SYNC_TIMEOUT_MS = 120
const DEFAULT_CURSOR_TIMEOUT_MS = 32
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
  const maxBufferedBytes = options.maxBufferedBytes ?? DEFAULT_MAX_BUFFERED_BYTES
  const setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms))
  const clearTimer = options.clearTimer ?? ((id) => clearTimeout(id))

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
  let timer: ReturnType<typeof setTimeout> | undefined
  let timerIsSync = false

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
    if (pending.length === 0) return
    const batch = pending
    pending = []
    pendingBytes = 0
    emitNow(batch)
  }

  const armTimer = () => {
    const wantSync = syncActive
    if (timer !== undefined && timerIsSync === wantSync) return
    clearPendingTimer()
    timerIsSync = wantSync
    timer = setTimer(() => {
      timer = undefined
      if (disposed) return
      if (syncActive) {
        syncActive = false
      }
      if (cursorHidden) {
        cursorHidden = false
        cursorHiddenIdle = true
      }
      flush()
    }, wantSync ? syncTimeoutMs : cursorTimeoutMs)
  }

  const isBuffering = () => syncActive || cursorHidden

  const push = (chunk: Uint8Array) => {
    if (disposed || chunk.length === 0) return

    let sliceStart = 0
    // If we began parsing an ESC sequence in a previous chunk, its start is before this chunk.
    seqStartInChunk = -1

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
        // Flush any plain text that preceded this frame's opening marker in the same chunk.
        const beforeEnd = start >= sliceStart ? start : sliceStart
        if (beforeEnd > sliceStart || pending.length > 0) {
          if (beforeEnd > sliceStart) {
            pending.push(chunk.subarray(sliceStart, beforeEnd))
            pendingBytes += beforeEnd - sliceStart
          }
          flush()
          sliceStart = beforeEnd
        }
      } else if (wasBuffering && !nowBuffering) {
        // Frame ended at i; flush everything through byte i atomically.
        const frameEnd = i + 1
        if (frameEnd > sliceStart) {
          pending.push(chunk.subarray(sliceStart, frameEnd))
          pendingBytes += frameEnd - sliceStart
        }
        flush()
        sliceStart = frameEnd
      }
    }

    const tail = chunk.subarray(sliceStart)
    if (tail.length > 0) {
      if (isBuffering()) {
        pending.push(tail)
        pendingBytes += tail.length
        if (pendingBytes >= maxBufferedBytes) {
          flush()
        } else {
          armTimer()
        }
      } else {
        if (pending.length > 0) {
          pending.push(tail)
          pendingBytes += tail.length
          flush()
        } else {
          emitNow([tail])
        }
      }
    } else if (pending.length > 0 && isBuffering()) {
      armTimer()
    }
  }

  const dispose = () => {
    disposed = true
    clearPendingTimer()
    pending = []
    pendingBytes = 0
  }

  return { push, flush, dispose }
}
