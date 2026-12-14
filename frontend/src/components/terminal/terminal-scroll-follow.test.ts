import { describe, expect, it } from 'vitest'
import { createTerminalScrollFollow } from './terminal-scroll-follow'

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

  it('never pins when disabled (codex / alternate-screen sessions)', () => {
    const follow = createTerminalScrollFollow(false)
    expect(follow.following).toBe(false)
    expect(follow.onViewportScroll(false)).toBe(false)
    expect(follow.shouldPinAfterWrite(true, true)).toBe(false)
    follow.onSendScroll('bottom', true)
    expect(follow.following).toBe(false)
  })
})
