// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import {
  DEVICE_CONFLICT_WINDOW_MS,
  DEVICE_INFLIGHT_STALE_MS,
  DEVICE_LIVE_WINDOW_MS,
  formatRelativeActiveAge,
  isConflictActive,
  isDeviceLive,
  resetDeviceActivityForTest,
  setDeviceActivitySnapshotForTest,
  useSessionDeviceActivity,
} from './device-activity'

describe('device-activity helpers', () => {
  afterEach(() => {
    resetDeviceActivityForTest()
  })

  it('treats inFlight within 90s or active timestamps within 60s as live and expires stale inFlight', () => {
    const now = 10_000_000
    expect(isDeviceLive(now - 5_000, false, now)).toBe(true)
    expect(isDeviceLive(now - DEVICE_LIVE_WINDOW_MS, false, now)).toBe(true)
    expect(isDeviceLive(now - DEVICE_LIVE_WINDOW_MS - 1, false, now)).toBe(false)
    expect(isDeviceLive(now - DEVICE_INFLIGHT_STALE_MS, true, now)).toBe(true)
    expect(isDeviceLive(now - DEVICE_INFLIGHT_STALE_MS - 1, true, now)).toBe(false)
    expect(isDeviceLive(0, true, now)).toBe(false)
  })

  it('expires phone conflict notices after 30s', () => {
    const now = 10_000_000
    expect(isConflictActive({ sessionId: 's-a', activeAt: now - 5_000 }, now)).toBe(true)
    expect(isConflictActive({ sessionId: 's-a', activeAt: now - DEVICE_CONFLICT_WINDOW_MS - 1 }, now)).toBe(false)
    expect(isConflictActive(undefined, now)).toBe(false)
  })

  it('formats relative active timestamps cleanly', () => {
    const now = 10_000_000
    const t = (k: string, p?: Record<string, string | number>) => `${k}:${p?.n ?? ''}`
    expect(formatRelativeActiveAge(now - 2_000, t, now)).toBe('deviceScreen.justNow:')
    expect(formatRelativeActiveAge(now - 18_000, t, now)).toBe('deviceScreen.secondsAgo:18')
    expect(formatRelativeActiveAge(now - 180_000, t, now)).toBe('deviceScreen.minutesAgo:3')
    expect(formatRelativeActiveAge(now - 7_200_000, t, now)).toBe('deviceScreen.hoursAgo:2')
  })

  it('tracks loaded state on empty snapshots and propagates expiry-only inFlight updates', () => {
    const { result } = renderHook(() => useSessionDeviceActivity('sess-1'))
    expect(result.current.loaded).toBe(false)

    act(() => {
      setDeviceActivitySnapshotForTest({ records: [], bySession: {}, updatedAt: 0 })
    })
    expect(result.current.loaded).toBe(true)

    const ts = Date.now()
    act(() => {
      setDeviceActivitySnapshotForTest({
        records: [{
          deviceKind: 'browser',
          resourceId: 'tab-1',
          lastSessionId: 'sess-1',
          lastActiveAt: ts,
          inFlight: true,
        }],
        bySession: {
          'sess-1': {
            sessionId: 'sess-1',
            lastActiveDevice: 'browser',
            activeBrowserTab: 'tab-1',
            browserActiveAt: ts,
            browserInFlight: true,
          },
        },
        updatedAt: ts,
      })
    })
    expect(result.current.summary?.browserInFlight).toBe(true)

    // Same updatedAt and records.length, but inFlight expired on server.
    act(() => {
      setDeviceActivitySnapshotForTest({
        records: [{
          deviceKind: 'browser',
          resourceId: 'tab-1',
          lastSessionId: 'sess-1',
          lastActiveAt: ts,
          inFlight: false,
        }],
        bySession: {
          'sess-1': {
            sessionId: 'sess-1',
            lastActiveDevice: 'browser',
            activeBrowserTab: 'tab-1',
            browserActiveAt: ts,
            browserInFlight: false,
          },
        },
        updatedAt: ts,
      })
    })
    expect(result.current.summary?.browserInFlight).toBe(false)
  })
})
