import { describe, expect, it, vi } from 'vitest'
import { createTerminalOutputBatcher } from './terminal-output-batcher'

const enc = (s: string) => new TextEncoder().encode(s)
const dec = (b: Uint8Array) => new TextDecoder().decode(b)

describe('terminal output batcher', () => {
  it('passes unbracketed output through immediately with zero delay', () => {
    const out: string[] = []
    const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)))
    batcher.push(enc('hello '))
    batcher.push(enc('world'))
    expect(out).toEqual(['hello ', 'world'])
    batcher.dispose()
  })

  it('coalesces split agy cursor-hidden frames (?25l .. ?25h) into one atomic write', () => {
    const out: string[] = []
    const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)))
    batcher.push(enc('\x1b[?25l\x1b[?7l\r\x1b[72A\x1b[Kline 1\r\n'))
    batcher.push(enc('\x1b[Kline 2\r\n'))
    expect(out).toEqual([])
    batcher.push(enc('\x1b[Kline 3\x1b[?25h'))
    expect(out).toEqual(['\x1b[?25l\x1b[?7l\r\x1b[72A\x1b[Kline 1\r\n\x1b[Kline 2\r\n\x1b[Kline 3\x1b[?25h'])
    batcher.dispose()
  })

  it('coalesces split DEC synchronized output (?2026h .. ?2026l) into one atomic write', () => {
    const out: string[] = []
    const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)))
    batcher.push(enc('\x1b[?2026h\x1b[2J\x1b[Hpart1'))
    expect(out).toEqual([])
    batcher.push(enc('part2\x1b[?2026l'))
    expect(out).toEqual(['\x1b[?2026h\x1b[2J\x1b[Hpart1part2\x1b[?2026l'])
    batcher.dispose()
  })

  it('handles escape sequences split across chunk boundaries', () => {
    const out: string[] = []
    const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)))
    batcher.push(enc('prompt> \x1b[?25'))
    expect(out).toEqual(['prompt> \x1b[?25'])
    batcher.push(enc('l\x1b[72Abody'))
    expect(out).toEqual(['prompt> \x1b[?25'])
    batcher.push(enc(' more\x1b[?2'))
    expect(out).toEqual(['prompt> \x1b[?25'])
    batcher.push(enc('5h'))
    expect(out).toEqual(['prompt> \x1b[?25', 'l\x1b[72Abody more\x1b[?25h'])
    batcher.dispose()
  })

  it('splits back-to-back frames cleanly when one chunk closes frame 1 and opens frame 2', () => {
    const out: string[] = []
    const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)))
    batcher.push(enc('prefix\x1b[?25lframe1'))
    expect(out).toEqual(['prefix'])
    batcher.push(enc('-end\x1b[?25h\x1b[?25lframe2-start'))
    expect(out).toEqual(['prefix', '\x1b[?25lframe1-end\x1b[?25h'])
    batcher.push(enc('-end\x1b[?25h'))
    expect(out).toEqual(['prefix', '\x1b[?25lframe1-end\x1b[?25h', '\x1b[?25lframe2-start-end\x1b[?25h'])
    batcher.dispose()
  })

  it('flushes on safety timeout for TUIs that keep cursor hidden while idle and stays immediate until ?25h', () => {
    vi.useFakeTimers()
    try {
      const out: string[] = []
      const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)), { cursorTimeoutMs: 25 })
      batcher.push(enc('\x1b[?25lmenu-item'))
      expect(out).toEqual([])
      vi.advanceTimersByTime(25)
      expect(out).toEqual(['\x1b[?25lmenu-item'])
      // While cursor remains hidden idle, keystroke echo passes through immediately.
      batcher.push(enc('j'))
      expect(out).toEqual(['\x1b[?25lmenu-item', 'j'])
      // Showing cursor resets idle mode so future ?25l..?25h frames batch again.
      batcher.push(enc('\x1b[?25h'))
      batcher.push(enc('\x1b[?25lnext'))
      expect(out).toEqual(['\x1b[?25lmenu-item', 'j', '\x1b[?25h'])
      batcher.push(enc('-frame\x1b[?25h'))
      expect(out).toEqual(['\x1b[?25lmenu-item', 'j', '\x1b[?25h', '\x1b[?25lnext-frame\x1b[?25h'])
      batcher.dispose()
    } finally {
      vi.useRealTimers()
    }
  })

  it('flushes immediately when buffered bytes reach maxBufferedBytes', () => {
    const out: string[] = []
    const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)), { maxBufferedBytes: 16 })
    batcher.push(enc('\x1b[?2026h0123456789abcdef'))
    expect(out).toEqual(['\x1b[?2026h0123456789abcdef'])
    batcher.dispose()
  })

  it('cancels pending timers on dispose without emitting', () => {
    vi.useFakeTimers()
    try {
      const out: string[] = []
      const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)), { cursorTimeoutMs: 20 })
      batcher.push(enc('\x1b[?25lpartial'))
      batcher.dispose()
      vi.advanceTimersByTime(100)
      expect(out).toEqual([])
    } finally {
      vi.useRealTimers()
    }
  })

  it('coalesces consecutive complete frames in one chunk into a single write', () => {
    const out: string[] = []
    const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)))
    batcher.push(enc('\x1b[?25lf1\x1b[?25h\x1b[?25lf2\x1b[?25h\x1b[?25lf3\x1b[?25h'))
    expect(out).toEqual(['\x1b[?25lf1\x1b[?25h\x1b[?25lf2\x1b[?25h\x1b[?25lf3\x1b[?25h'])
    batcher.dispose()
  })

  it('keeps coalescing an active multi-chunk reprint across cursorTimeoutMs up to maxFrameDurationMs', () => {
    vi.useFakeTimers()
    try {
      const out: string[] = []
      const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)), {
        cursorTimeoutMs: 50,
        maxFrameDurationMs: 200,
      })
      batcher.push(enc('\x1b[?25l\x1b[2J\x1b[3J\x1b[Hchunk1'))
      vi.advanceTimersByTime(35)
      batcher.push(enc('-chunk2'))
      vi.advanceTimersByTime(35)
      batcher.push(enc('-chunk3'))
      vi.advanceTimersByTime(35)
      // Total elapsed 105ms (> cursorTimeoutMs=50ms, < maxFrameDurationMs=200ms): still atomic.
      expect(out).toEqual([])
      batcher.push(enc('-chunk4\x1b[?25h'))
      expect(out).toEqual(['\x1b[?25l\x1b[2J\x1b[3J\x1b[Hchunk1-chunk2-chunk3-chunk4\x1b[?25h'])
      batcher.dispose()
    } finally {
      vi.useRealTimers()
    }
  })

  it('flushes an endless active hidden-cursor stream once maxFrameDurationMs elapses', () => {
    vi.useFakeTimers()
    try {
      const out: string[] = []
      const batcher = createTerminalOutputBatcher((d) => out.push(dec(d)), {
        cursorTimeoutMs: 50,
        maxFrameDurationMs: 120,
      })
      batcher.push(enc('\x1b[?25lp1'))
      vi.advanceTimersByTime(40)
      batcher.push(enc('p2'))
      vi.advanceTimersByTime(40)
      batcher.push(enc('p3'))
      vi.advanceTimersByTime(40)
      expect(out).toEqual(['\x1b[?25lp1p2p3'])
      batcher.dispose()
    } finally {
      vi.useRealTimers()
    }
  })
})
