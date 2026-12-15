import { describe, expect, it } from 'vitest'
import { stripMouseEnableBytes, stripMouseEnableStr, type MouseMode } from './terminal-mouse-mode'

const enc = (s: string) => new TextEncoder().encode(s)
const dec = (b: Uint8Array) => new TextDecoder().decode(b)

describe('terminal mouse mode tracking and stripping', () => {
  it('tracks single-param mouse enable/disable and strips only tracking enable flags', () => {
    const mode: MouseMode = { on: false, sgr: false }
    expect(dec(stripMouseEnableBytes(enc('hi\x1b[?1000h\x1b[?1006h!'), mode))).toBe('hi\x1b[?1006h!')
    expect(mode).toEqual({ on: true, sgr: true })

    expect(dec(stripMouseEnableBytes(enc('\x1b[?1000l\x1b[?1006l'), mode))).toBe('\x1b[?1000l\x1b[?1006l')
    expect(mode).toEqual({ on: false, sgr: false })
  })

  it('tracks compound semicolon DEC private mode sequences (Bubble Tea / altscreen TUIs)', () => {
    const mode: MouseMode = { on: false, sgr: false }
    expect(dec(stripMouseEnableBytes(enc('\x1b[?1049;1000;1002;1006hbody'), mode))).toBe('\x1b[?1049;1006hbody')
    expect(mode).toEqual({ on: true, sgr: true })

    // Compound mouse-only enable strips the whole sequence.
    const mode2: MouseMode = { on: false, sgr: false }
    expect(dec(stripMouseEnableBytes(enc('a\x1b[?1000;1002;1003hb'), mode2))).toBe('ab')
    expect(mode2).toEqual({ on: true, sgr: false })

    // Compound disable updates state without stripping.
    expect(dec(stripMouseEnableBytes(enc('\x1b[?1000;1002;1006l'), mode))).toBe('\x1b[?1000;1002;1006l')
    expect(mode).toEqual({ on: false, sgr: false })
  })

  it('returns the original Uint8Array zero-copy when no ESC[? sequence is present', () => {
    const mode: MouseMode = { on: false, sgr: false }
    const raw = enc('plain utf-8 中文 output')
    expect(stripMouseEnableBytes(raw, mode)).toBe(raw)
  })

  it('keeps stripMouseEnableStr aligned with byte-level behavior', () => {
    const mode: MouseMode = { on: false, sgr: false }
    expect(stripMouseEnableStr('\x1b[?1000;1006h\x1b[?2004h', mode)).toBe('\x1b[?1006h\x1b[?2004h')
    expect(mode).toEqual({ on: true, sgr: true })
    expect(stripMouseEnableStr('\x1b[?1000;1006l', mode)).toBe('\x1b[?1000;1006l')
    expect(mode).toEqual({ on: false, sgr: false })
  })
})
