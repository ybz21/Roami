import { describe, expect, it } from 'vitest'
import { DEVICE_LIVE_WINDOW_MS, formatRelativeActiveAge, isDeviceLive } from './device-activity'

describe('device-activity helpers', () => {
  it('treats inFlight or timestamps within 60s as live', () => {
    const now = 1_000_000
    expect(isDeviceLive(now - 5_000, false, now)).toBe(true)
    expect(isDeviceLive(now - DEVICE_LIVE_WINDOW_MS, false, now)).toBe(true)
    expect(isDeviceLive(now - DEVICE_LIVE_WINDOW_MS - 1, false, now)).toBe(false)
    expect(isDeviceLive(0, true, now)).toBe(true)
  })

  it('formats relative active timestamps cleanly', () => {
    const now = 10_000_000
    const t = (k: string, p?: Record<string, string | number>) => `${k}:${p?.n ?? ''}`
    expect(formatRelativeActiveAge(now - 2_000, t, now)).toBe('deviceScreen.justNow:')
    expect(formatRelativeActiveAge(now - 18_000, t, now)).toBe('deviceScreen.secondsAgo:18')
    expect(formatRelativeActiveAge(now - 180_000, t, now)).toBe('deviceScreen.minutesAgo:3')
    expect(formatRelativeActiveAge(now - 7_200_000, t, now)).toBe('deviceScreen.hoursAgo:2')
  })
})
