// @vitest-environment jsdom
import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { PageActivityProvider } from '../../../page-activity'
import OkrProjectFiles from './OkrProjectFiles'

vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: false }) }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../../files/FileBrowser', () => ({ default: ({ active }: { active: boolean }) => <div data-testid="browser" data-active={active} /> }))
vi.mock('../../files/fileview', () => ({ FileView: () => null }))
vi.mock('../../MobileSubPage', () => ({ default: () => null }))

afterEach(() => { cleanup(); Object.defineProperty(document, 'hidden', { configurable: true, value: false }) })

it('remains active after the page is deactivated while the tab is hidden', () => {
  let hidden = false
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  const view = (active: boolean) => <PageActivityProvider active={active}><OkrProjectFiles dir="/project" active /></PageActivityProvider>
  const rendered = render(view(true))
  expect(screen.getByTestId('browser').getAttribute('data-active')).toBe('true')
  hidden = true
  act(() => document.dispatchEvent(new Event('visibilitychange')))
  expect(screen.getByTestId('browser').getAttribute('data-active')).toBe('false')
  rendered.rerender(view(false))
  hidden = false
  act(() => document.dispatchEvent(new Event('visibilitychange')))
  rendered.rerender(view(true))
  expect(screen.getByTestId('browser').getAttribute('data-active')).toBe('true')
})