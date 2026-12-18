// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeAll, expect, it, vi } from 'vitest'
import CapabilitiesPage from './CapabilitiesPage'
import { api } from '../../../api'

vi.mock('../../../api', () => ({ api: vi.fn(), streamMarketPreview: vi.fn() }))
vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: false }) }))
vi.mock('../../../i18n', () => { const t = (key: string) => key; return { useI18n: () => ({ t, locale: 'en-US' }) } })
vi.mock('../../cluster/node-url', () => ({ useCurrentNodeId: () => '' }))

beforeAll(() => {
  const style = window.getComputedStyle
  window.getComputedStyle = element => style(element)
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
})
afterEach(() => { cleanup(); vi.clearAllMocks(); vi.mocked(api).mockReset() })

it('merges markets into the Skill tab and maps legacy capabilities/markets route to the market view', async () => {
  vi.mocked(api).mockImplementation((_method, path) => {
    if (path === '/agent/capability-settings') return Promise.resolve({ data: { skills: [], tools: [], cli: [], mcp: [] } })
    if (path === '/agent/capability-markets') return Promise.resolve({ data: { sources: [{ id: 'skills-sh', name: 'skills.sh', provider: 'skills_sh', url: 'https://skills.sh', enabled: true }] } })
    return Promise.resolve({ data: { items: [], nextCursor: '' } })
  })
  const onNav = vi.fn()
  const { rerender } = render(<CapabilitiesPage sub="skills" onNav={onNav} />)
  expect(screen.queryByRole('tab', { name: 'capabilities.tab.markets' })).toBeNull()
  expect(screen.getByRole('tab', { name: 'capabilities.tab.skills' }).getAttribute('aria-selected')).toBe('true')
  fireEvent.click(screen.getByText('capabilities.skills.view.market'))
  expect(onNav).toHaveBeenCalledWith('capabilities/skills/market')

  rerender(<CapabilitiesPage sub="markets" onNav={onNav} />)
  expect(screen.getByRole('tab', { name: 'capabilities.tab.skills' }).getAttribute('aria-selected')).toBe('true')
  expect(await screen.findByText('capabilities.market.popular')).toBeTruthy()
})
