// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import SessionContentTabs from './SessionContentTabs'

function setStripMetrics(strip: HTMLElement, { clientWidth, scrollWidth, scrollLeft = 0 }: {
  clientWidth: number
  scrollWidth: number
  scrollLeft?: number
}) {
  let currentLeft = scrollLeft
  Object.defineProperty(strip, 'clientWidth', { configurable: true, get: () => clientWidth })
  Object.defineProperty(strip, 'scrollWidth', { configurable: true, get: () => scrollWidth })
  Object.defineProperty(strip, 'scrollLeft', {
    configurable: true,
    get: () => currentLeft,
    set: (value: number) => { currentLeft = Math.max(0, Math.min(scrollWidth - clientWidth, value)) },
  })
  strip.scrollBy = vi.fn(({ left = 0 }: ScrollToOptions) => {
    strip.scrollLeft = currentLeft + left
    fireEvent.scroll(strip)
  }) as any
  strip.scrollTo = vi.fn(({ left = 0 }: ScrollToOptions) => {
    strip.scrollLeft = left
    fireEvent.scroll(strip)
  }) as any
}

beforeEach(() => {
  localStorage.clear()
  localStorage.setItem('ttmux-locale', 'zh-CN')
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('SessionContentTabs', () => {
  it('hides overflow buttons when tabs fit within the strip', () => {
    const { container } = render(
      <I18nProvider>
        <SessionContentTabs name="demo" selected="" count={2}
          overflowMenu={{ items: [{ key: 'a', label: 'a.ts' }] }}
          actions={<button type="button">源码</button>}>
          <span className="tt-tab tt-tab-page tt-content-session on">对话</span>
          <span className="tt-tab tt-tab-file tt-tab-page">a.ts</span>
        </SessionContentTabs>
      </I18nProvider>,
    )

    const strip = screen.getByRole('group', { name: 'demo的对话和文件' })
    expect(strip.getAttribute('data-l')).toBeNull()
    expect(strip.getAttribute('data-r')).toBeNull()
    expect(screen.queryByRole('button', { name: '往左翻标签' })).toBeNull()
    expect(screen.queryByRole('button', { name: '往右翻标签' })).toBeNull()
    expect(screen.queryByRole('button', { name: '全部标签' })).toBeNull()
    expect(container.querySelector('.tt-tabs-end')).not.toBeNull()
  })

  it('shows left/right arrow buttons, fades, and all-tabs trigger when overflowing', () => {
    const { rerender } = render(
      <I18nProvider>
        <SessionContentTabs name="demo" selected="f1.ts" count={6}
          overflowMenu={{ items: [{ key: 'f1', label: 'f1.ts' }] }}>
          <span className="tt-tab tt-tab-page tt-content-session">对话</span>
          <span className="tt-tab tt-tab-file tt-tab-page on">f1.ts</span>
        </SessionContentTabs>
      </I18nProvider>,
    )

    const strip = screen.getByRole('group', { name: 'demo的对话和文件' })
    setStripMetrics(strip, { clientWidth: 300, scrollWidth: 900, scrollLeft: 0 })
    fireEvent.scroll(strip)

    expect(strip.getAttribute('data-l')).toBeNull()
    expect(strip.getAttribute('data-r')).toBe('1')
    expect(screen.queryByRole('button', { name: '往左翻标签' })).toBeNull()
    const rightBtn = screen.getByRole('button', { name: '往右翻标签' })
    const allBtn = screen.getByRole('button', { name: '全部标签' })
    expect(allBtn.textContent).toContain('6')

    fireEvent.click(rightBtn)
    expect(strip.scrollLeft).toBe(240)
    expect(strip.getAttribute('data-l')).toBe('1')
    expect(strip.getAttribute('data-r')).toBe('1')

    const leftBtn = screen.getByRole('button', { name: '往左翻标签' })
    fireEvent.click(leftBtn)
    expect(strip.scrollLeft).toBe(0)
    expect(strip.getAttribute('data-l')).toBeNull()
    expect(strip.getAttribute('data-r')).toBe('1')

    fireEvent.wheel(strip, { deltaY: 120, deltaX: 0 })
    expect(strip.scrollLeft).toBe(120)
    expect(strip.getAttribute('data-l')).toBe('1')

    // Selecting a tab off-screen centers it inside the strip.
    const secondTab = strip.querySelectorAll<HTMLElement>('.tt-tab')[1]
    vi.spyOn(strip, 'getBoundingClientRect').mockReturnValue({
      left: 0, right: 300, width: 300, top: 0, bottom: 40, height: 40, x: 0, y: 0, toJSON: () => ({}),
    })
    vi.spyOn(secondTab, 'getBoundingClientRect').mockReturnValue({
      left: 400, right: 600, width: 200, top: 0, bottom: 40, height: 40, x: 400, y: 0, toJSON: () => ({}),
    })
    rerender(
      <I18nProvider>
        <SessionContentTabs name="demo" selected="f2.ts" count={6}
          overflowMenu={{ items: [{ key: 'f1', label: 'f1.ts' }] }}>
          <span className="tt-tab tt-tab-page tt-content-session">对话</span>
          <span className="tt-tab tt-tab-file tt-tab-page on">f2.ts</span>
        </SessionContentTabs>
      </I18nProvider>,
    )
    expect(strip.scrollLeft).toBe(470)
  })
})
