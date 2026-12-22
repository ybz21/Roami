// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import { useState } from 'react'
import CronPage from './CronPage'
import { api } from '../../api'
import { useAppRoute } from '../../app/useAppRoute'
import CapabilitiesPage from '../capabilities/market/CapabilitiesPage'
import { WorkspaceStateProvider, ViewStateProvider } from '../../view-state'
import { WorkspaceStateStore } from '../../workspace-state'
import { cronRoute, type CronJob } from './cron-api'

const layout = vi.hoisted(() => ({ phone: false }))
const routedTestTimeout = 15_000
const routeWait = { timeout: 3_000 }
vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../layout', () => ({ useLayout: () => layout }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: 'en-US' }) }))
vi.mock('../../agent-registry', () => ({ discoverAgents: async () => [] }))

const job: CronJob = {
  name: 'Daily / report', cron: '0 9 * * *', timezone: 'UTC', action: 'exec', command: 'printf report',
  enabled: true, nextRun: 1796691600, nextRunAt: '2026-12-08 01:00:00', lastRun: 0, runs: 0,
}
const run = {
  id: 2, at: 1796691600, trigger: 'manual', ok: true, exit: 0, output: 'report',
  doneAt: 1796691601, tookSec: 1, session: 'session-2',
}
let jobs: CronJob[]
const path = '/cron/jobs/Daily%20%2F%20report'

function CronScope({ children }: { children: React.ReactNode }) {
  const [store] = useState(() => new WorkspaceStateStore())
  return <WorkspaceStateProvider store={store}>
    <ViewStateProvider scope={store.node(null).child('page', 'capabilities')}>
      {children}
    </ViewStateProvider>
  </WorkspaceStateProvider>
}

function Fixture({ openSession }: { openSession?: (name: string) => void }) {
  const [subpath, setSubpath] = useState<string[]>([])
  return <CronScope>
    <CronPage path={subpath} onNav={route => setSubpath(route === cronRoute ? [] : route.slice(cronRoute.length + 1).split('/'))}
      onOpenSession={openSession} />
  </CronScope>
}

function RoutedCron({ openSession }: { openSession?: (name: string) => void }) {
  const route = useAppRoute()
  return <CronScope><CapabilitiesPage sub={route.pluginSub} onNav={route.go} onOpenSession={openSession} /></CronScope>
}

beforeAll(async () => {
  const style = window.getComputedStyle
  window.getComputedStyle = element => style(element)
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  await import('../plugins/PluginsPanel')
})
beforeEach(() => {
  layout.phone = false
  jobs = [job]
  vi.mocked(api).mockImplementation(async (method, route, body) => {
    if (route === '/plugins') return [{ manifest: { id: 'roam.cron', name: 'cron', version: '0.2.0', runtime: { kind: 'builtin' } }, enabled: true }]
    if (route === '/plugin/status') return { daemon: true }
    if (method === 'GET' && route === '/cron/jobs') return { data: { jobs } }
    if (route === '/cron/status') return { data: { resident: true, running: true, nextRun: job.nextRun, nextRunAt: job.nextRunAt, nextJob: job.name } }
    if (route.endsWith('/disable') || route.endsWith('/enable')) {
      jobs = jobs.map(job => ({ ...job, enabled: route.endsWith('/enable') }))
      return { data: jobs[0] }
    }
    if (route === path + '/run') return { data: run }
    if (route.endsWith('/runs?limit=50')) return { data: { runs: [run, { ...run, id: 1, output: 'another' }] } }
    if (route === '/cron/preview') return { data: { next: [job.nextRunAt], nextRuns: [job.nextRun] } }
    if (method === 'POST' && route === '/cron/jobs') {
      const saved = { ...job, ...body }
      jobs = [...jobs, saved]
      return { data: saved }
    }
    const current = jobs.find(job => route === '/cron/jobs/' + encodeURIComponent(job.name))
    if (method === 'PUT' && current) {
      const saved = { ...current, ...body }
      jobs = jobs.map(job => job === current ? saved : job)
      return { data: saved }
    }
    if (method === 'DELETE' && current) {
      jobs = jobs.filter(job => job !== current)
      return { data: { removed: current.name } }
    }
    throw Error('Unexpected API ' + method + ' ' + route)
  })
})
afterEach(() => { cleanup(); history.replaceState(null, '', '#/home'); vi.mocked(api).mockReset() })

it.each([
  ['Daily / report', 'Daily%20%2F%20report'],
  ['100% done', '100%25%20done'],
  ['a%2Fb', 'a%252Fb'],
])('edits, opens history and deletes %s through the hash routes', async (name, encoded) => {
  layout.phone = true
  jobs = [{ ...job, name }]
  const endpoint = '/cron/jobs/' + encoded
  history.replaceState(null, '', '#/cron/edit/' + encoded + '?node=example')
  render(<RoutedCron />)
  const command = await screen.findByLabelText('cron.fieldCommand', undefined, routeWait)
  expect(location.hash).toBe('#/' + cronRoute + '/edit/' + encoded + '?node=example')
  expect((command as HTMLInputElement).value).toBe(job.command)
  fireEvent.change(command, { target: { value: 'printf changed' } })
  fireEvent.click(screen.getByRole('button', { name: 'cron.save' }))
  const row = within(await screen.findByRole('listitem'))
  expect(api).toHaveBeenCalledWith('PUT', endpoint, expect.objectContaining({ name, command: 'printf changed' }))

  fireEvent.click(row.getByRole('button', { name: 'cron.runs' }))
  await screen.findAllByText('cron.runOk')
  expect(location.hash).toBe('#/' + cronRoute + '/runs/' + encoded + '?node=example')
  expect(api).toHaveBeenCalledWith('GET', endpoint + '/runs?limit=50', undefined, { signal: expect.any(AbortSignal) })

  fireEvent.click(screen.getByRole('button', { name: 'common.back' }))
  fireEvent.click(await screen.findByRole('button', { name }))
  fireEvent.click(await screen.findByRole('button', { name: 'cron.remove' }))
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'cron.remove' }))
  await screen.findByText('cron.empty')
  expect(api).toHaveBeenCalledWith('DELETE', endpoint)
}, routedTestTimeout)

it('toggles, runs and opens a native session from its history', async () => {
  const openSession = vi.fn()
  render(<Fixture openSession={openSession} />)
  await screen.findByText('cron.schedulerRunning')
  const row = within(await screen.findByRole('listitem'))
  fireEvent.click(row.getByRole('button', { name: 'cron.disable' }))
  fireEvent.click(await row.findByRole('button', { name: 'cron.enable' }))
  await row.findByRole('button', { name: 'cron.disable' })
  fireEvent.click(row.getByRole('button', { name: 'cron.runNow' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', path + '/run'))
  fireEvent.click(row.getByRole('button', { name: 'cron.runs' }))
  const executions = await screen.findAllByText('cron.runOk')
  expect(executions).toHaveLength(2)
  fireEvent.click(screen.getAllByRole('button', { name: 'cron.openSession' })[0])
  expect(openSession).toHaveBeenCalledWith('session-2')
  expect(api).toHaveBeenCalledWith('GET', path + '/runs?limit=50', undefined, { signal: expect.any(AbortSignal) })
})

it('previews the selected time zone and restores an unsaved mobile draft on return', { timeout: routedTestTimeout }, async () => {
  layout.phone = true
  history.replaceState(null, '', '#/capabilities/cron')
  render(<RoutedCron />)
  fireEvent.click(await screen.findByRole('button', { name: 'cron.add' }, routeWait))
  const title = await screen.findByText('cron.addTitle', { selector: '.tt-mobile-subpage-head strong' }, routeWait)
  const header = title.closest<HTMLElement>('.tt-mobile-subpage-head')!
  const subpage = header.parentElement!
  const detail = within(subpage)
  fireEvent.change(detail.getByLabelText('cron.fieldName'), { target: { value: 'Mobile draft' } })
  fireEvent.change(detail.getByLabelText('cron.fieldTimezone'), { target: { value: 'America/New_York' } })
  fireEvent.change(detail.getByLabelText('cron.fieldPrompt'), { target: { value: 'Check the report' } })
  await detail.findByText('cron.previewTitle', undefined, routeWait)
  expect(api).toHaveBeenCalledWith('POST', '/cron/preview', { cron: '0 9 * * *', timezone: 'America/New_York', count: 3 }, { signal: expect.any(AbortSignal) })
  expect(document.querySelectorAll('.tt-mobile-subpage-head')).toHaveLength(1)
  expect(subpage.querySelectorAll('.tt-capability-detail-scroll')).toHaveLength(1)
  expect(subpage.querySelectorAll('.tt-cron-scroll')).toHaveLength(1)
  const back = within(header).getByRole('button', { name: 'common.back' })
  fireEvent.click(back)
  fireEvent.click(await detail.findByRole('button', { name: 'cron.add' }, routeWait))
  expect((await detail.findByLabelText('cron.fieldName', undefined, routeWait) as HTMLInputElement).value).toBe('Mobile draft')
  fireEvent.click(detail.getByRole('button', { name: 'cron.save' }))
  await detail.findByRole('button', { name: 'Mobile draft' }, routeWait)
  expect(api).toHaveBeenCalledWith('POST', '/cron/jobs', expect.objectContaining({ timezone: 'America/New_York', prompt: 'Check the report' }))
  fireEvent.click(back)
  await waitFor(() => expect(document.querySelectorAll('.tt-mobile-subpage-head')).toHaveLength(0), routeWait)
  expect(location.hash).toBe('#/capabilities/plugins')
})

it('opens a session from the desktop plugin history and returns to the jobs tab', { timeout: routedTestTimeout }, async () => {
  const openSession = vi.fn()
  history.replaceState(null, '', '#/capabilities/cron/runs/' + encodeURIComponent(job.name))
  render(<RoutedCron openSession={openSession} />)
  const subpage = await screen.findByRole('region', { name: 'cron' }, routeWait)
  expect(screen.queryByRole('dialog')).toBeNull()
  const [session] = await within(subpage).findAllByRole('button', { name: 'cron.openSession' })
  fireEvent.click(session)
  expect(openSession).toHaveBeenCalledWith('session-2')
  const title = within(subpage).getByRole('heading', { name: 'cron.runsTitle' }).closest('.tt-pagehead')
  expect(title?.firstElementChild?.getAttribute('aria-label')).toBe('common.back')
  fireEvent.click(within(subpage).getByRole('button', { name: 'common.back' }))
  expect((await within(subpage).findByRole('tab', { name: 'capabilities.tab.cron' })).getAttribute('aria-selected')).toBe('true')
  expect(location.hash).toBe('#/' + cronRoute)
})

it('updates only the configuration and confirms removal with its run history', async () => {
  render(<Fixture />)
  fireEvent.click(await screen.findByRole('button', { name: job.name }))
  expect((screen.getByLabelText('cron.fieldTimezone') as HTMLInputElement).value).toBe('UTC')
  fireEvent.change(screen.getByLabelText('cron.fieldCommand'), { target: { value: 'printf next' } })
  fireEvent.click(screen.getByRole('button', { name: 'cron.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', path, expect.objectContaining({ command: 'printf next' })))
  expect(vi.mocked(api).mock.calls.find(([method, route]) => method === 'PUT' && route === path)?.[2]).not.toHaveProperty('enabled')
  fireEvent.click(await screen.findByRole('button', { name: job.name }))
  fireEvent.click(screen.getByRole('button', { name: 'cron.remove' }))
  const confirm = await screen.findByRole('dialog')
  expect(within(confirm).getByText('cron.removeHistory')).toBeTruthy()
  fireEvent.click(within(confirm).getByRole('button', { name: 'cron.remove' }))
  await screen.findByText('cron.empty')
  expect(api).toHaveBeenCalledWith('DELETE', path)
})
