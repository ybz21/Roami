import { describe, expect, it } from 'vitest'
import { containsEraseScrollback, createTerminalScrollFollow, scrollRestoreTarget } from './terminal-scroll-follow'

const enc = (s: string) => new TextEncoder().encode(s)

describe('terminal scroll follow state', () => {
  it('pins to bottom when enabled and unlocks immediately on wheel up without fighting', () => {
    const follow = createTerminalScrollFollow(true)
    expect(follow.following).toBe(true)
    expect(follow.onViewportScroll(false)).toBe(true)

    follow.onUserWheel(-40, true, false)
    expect(follow.following).toBe(false)
    expect(follow.onViewportScroll(false)).toBe(false)
    expect(follow.shouldPinAfterWrite(true, true)).toBe(false)
  })

  it('re-arms follow-latest when user scrolls back down to the bottom via wheel or touch', () => {
    const follow = createTerminalScrollFollow(true)
    follow.onUserWheel(-40, true, false)
    expect(follow.following).toBe(false)

    // Scrolling down mid-history stays unlocked until bottom is reached.
    follow.onUserWheel(40, true, false)
    expect(follow.onViewportScroll(false)).toBe(false)
    expect(follow.following).toBe(false)

    // Reaching bottom on a downward wheel scroll re-arms bottom follow.
    expect(follow.onViewportScroll(true)).toBe(false)
    expect(follow.following).toBe(true)
    expect(follow.shouldPinAfterWrite(false, true)).toBe(true)

    // Touch / programmatic scroll down reaching bottom also re-arms follow.
    follow.onSendScroll('up', false)
    expect(follow.following).toBe(false)
    follow.onSendScroll('down', true)
    expect(follow.following).toBe(true)
  })

  it('never fights active scrollbar dragging and re-arms only if released at bottom', () => {
    const follow = createTerminalScrollFollow(true)
    follow.onScrollbarPointerDown()
    expect(follow.following).toBe(false)
    expect(follow.onViewportScroll(false)).toBe(false)
    expect(follow.shouldPinAfterWrite(true, true)).toBe(false)

    follow.onScrollbarPointerUp(false)
    expect(follow.following).toBe(false)

    follow.onScrollbarPointerDown()
    follow.onScrollbarPointerUp(true)
    expect(follow.following).toBe(true)
  })

  it('never pins when disabled (legacy non-pane sessions)', () => {
    const follow = createTerminalScrollFollow(false)
    expect(follow.following).toBe(false)
    expect(follow.onViewportScroll(false)).toBe(false)
    expect(follow.shouldPinAfterWrite(true, true)).toBe(false)
    follow.onSendScroll('bottom', true)
    expect(follow.following).toBe(false)
  })

  it('detects CSI 3J erase-scrollback sequences and restores off-bottom scroll distance', () => {
    expect(containsEraseScrollback(enc('normal output\x1b[2J\x1b[H'))).toBe(false)
    expect(containsEraseScrollback(enc('\x1b[2J\x1b[3J\x1b[Hreprint'))).toBe(true)
    expect(containsEraseScrollback(enc('\x1b[2;3Jreprint'))).toBe(true)
    expect(containsEraseScrollback(enc('\x1b[\x1b[3Jreprint'))).toBe(true)
    expect(containsEraseScrollback(enc('\x1b[13J'))).toBe(false)
    expect(containsEraseScrollback(enc('\x1b[?3J'))).toBe(false)

    // User scrolled 60 lines above bottom before a CSI 3J reprint (new baseY=300): restore to line 240.
    expect(scrollRestoreTarget(300, 60, false, true)).toBe(240)
    // Clamps safely to 0 when reprinted buffer is shorter than previous distance from bottom.
    expect(scrollRestoreTarget(40, 60, false, true)).toBe(0)
    // Skips redundant scrollToLine when reprinted buffer has no scrollback yet.
    expect(scrollRestoreTarget(0, 60, false, true)).toBeNull()
    // Never interferes when already pinning to bottom or when CSI 3J was not emitted.
    expect(scrollRestoreTarget(300, 60, true, true)).toBeNull()
    expect(scrollRestoreTarget(300, 60, false, false)).toBeNull()
  })
})
