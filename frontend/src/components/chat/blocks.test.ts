import { describe, expect, it } from 'vitest'
import { fmtTs } from './blocks'

describe('fmtTs', () => {
  const now = new Date(2026, 11, 16, 14, 2, 22)

  it('shows time only for timestamps on the current local day', () => {
    const earlierToday = new Date(2026, 11, 16, 9, 5, 7)
    expect(fmtTs(earlierToday.toISOString(), now)).toBe('09:05:07')
    expect(fmtTs(earlierToday.getTime(), now)).toBe('09:05:07')
    expect(fmtTs(earlierToday, now)).toBe('09:05:07')
  })

  it('shows YYYY-MM-DD HH:mm:ss for timestamps from earlier days', () => {
    const past = new Date(2026, 10, 12, 13, 0, 0)
    expect(fmtTs(past.toISOString(), now)).toBe('2026-11-12 13:00:00')
    const yesterday = new Date(2026, 11, 15, 23, 59, 59)
    expect(fmtTs(yesterday.toISOString(), now)).toBe('2026-12-15 23:59:59')
  })

  it('returns empty string for missing or invalid inputs', () => {
    expect(fmtTs(undefined, now)).toBe('')
    expect(fmtTs('', now)).toBe('')
    expect(fmtTs('not-a-date', now)).toBe('')
  })
})
