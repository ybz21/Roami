// @vitest-environment jsdom
import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { Timestamp, formatTimestamp } from './Timestamp'

afterEach(cleanup)

describe('Timestamp', () => {
  const now = new Date(2026, 11, 16, 14, 2, 22)

  it('shows HH:mm:ss for timestamps on the current local day', () => {
    const today = new Date(2026, 11, 16, 9, 5, 7)
    expect(formatTimestamp(today.toISOString(), now)).toBe('09:05:07')
    expect(formatTimestamp(today.getTime(), now)).toBe('09:05:07')
    expect(formatTimestamp(today, now)).toBe('09:05:07')
  })

  it('shows YYYY-MM-DD HH:mm:ss for timestamps from earlier days', () => {
    const past = new Date(2026, 10, 12, 13, 0, 0)
    expect(formatTimestamp(past.toISOString(), now)).toBe('2026-11-12 13:00:00')
    const yesterday = new Date(2026, 11, 15, 23, 59, 59)
    expect(formatTimestamp(yesterday.getTime(), now)).toBe('2026-12-15 23:59:59')
  })

  it('renders a semantic <time> element and hides invalid inputs', () => {
    const past = new Date(2026, 10, 12, 13, 0, 0)
    const { container, rerender } = render(<Timestamp value={past.getTime()} now={now} className="demo" />)
    const el = container.querySelector('time')
    expect(el?.className).toBe('demo')
    expect(el?.getAttribute('dateTime')).toBe(past.toISOString())
    expect(el?.textContent).toBe('2026-11-12 13:00:00')

    rerender(<Timestamp value="not-a-date" now={now} />)
    expect(container.querySelector('time')).toBeNull()
  })
})
