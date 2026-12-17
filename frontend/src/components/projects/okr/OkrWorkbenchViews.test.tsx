// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import OkrDashboard from './OkrDashboard'
import OkrConfiguration from './OkrConfiguration'
import type { Workspace } from './okr-workspace'

vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: false }) }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ locale: 'en-US', t: (key: string, vars?: object) => key + (vars ? JSON.stringify(vars) : '') }) }))
vi.mock('../../swarm/useSwarmSnapshot', () => ({ useSwarmSnapshot: () => ({ data: null, error: false, refresh: vi.fn() }) }))
vi.mock('./OkrTrend', () => ({ default: ({ title, chartType, description, workspace }: { title?: string; chartType?: string; description?: string; workspace: Workspace }) => <section data-chart-type={chartType || 'line'} data-description={description || ''}>{title}<span>{workspace.metrics.map(metric => metric.name).join(',')}</span></section> }))

const workspace: Workspace = {
  projectId: 'project', objective: 'Reach developers', revision: 4, startDate: '2026-11-01', endDate: '2026-11-30', swarm: 'team', autoCollect: false, updatedAt: '2026-11-03T00:00:00Z',
  metrics: [{ id: 'clicks', name: 'X clicks', source: 'manual', unit: '' }, { id: 'watch', name: 'Video watch time', source: 'manual', unit: 'seconds' }],
  keyResults: [{ id: 'reach', title: 'Reach people', horizon: 'short', metricId: 'clicks', mode: 'atLeast', target: 100, dueDate: '2026-11-30' }], observations: [], reviews: [],
  projectFiles: { root: '.roami/okr', revision: 4, schemaVersion: 1, teamMemoryFile: 'memory/team.md', teamMemory: 'Existing memory', teamMemorySha256: 'old-hash' },
}
beforeEach(() => {
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
})
afterEach(cleanup)

it('renders only configured known widgets and restricts metric trends to their declared metrics', () => {
  render(<OkrDashboard workspace={{ ...workspace, dashboard: { schemaVersion: 1, widgets: [{ id: 'watch', type: 'metricTrend', title: 'Video evidence', metricIds: ['watch'] }] } }} />)
  expect(screen.getByText('Video evidence')).toBeTruthy()
  expect(screen.getByText('Video evidence').closest('section')?.textContent).toBe('Video evidenceVideo watch time')
  expect(screen.getAllByText('Video watch time')).toHaveLength(1)
  expect(screen.queryByText('X clicks')).toBeNull()
  expect(screen.queryByText('okr.nextAction')).toBeNull()
})

it('gives each configured metric its own trend card with no other metric data', () => {
  render(<OkrDashboard workspace={{ ...workspace, dashboard: { schemaVersion: 1, widgets: [{ id: 'trends', type: 'metricTrend', title: 'All metrics', metricIds: ['clicks', 'watch'] }] } }} />)
  const cards = screen.getByLabelText('okr.tab.dashboard').querySelectorAll('.okr-trend-grid > section')
  expect(cards).toHaveLength(2)
  expect(cards[0].textContent).toBe('X clicksX clicks')
  expect(cards[1].textContent).toBe('Video watch timeVideo watch time')
  expect(screen.queryByText('All metrics')).toBeNull()
})

it('does not reserve a blank key-results section above the trend cards', () => {
  render(<OkrDashboard workspace={{ ...workspace, keyResults: [] }} />)
  expect(screen.queryByText('okr.keyResults')).toBeNull()
  expect(screen.getByLabelText('okr.tab.dashboard').querySelectorAll('.okr-trend-grid > section')).toHaveLength(2)
})

it('does not invent a trend card when the configured metric is missing', () => {
  render(<OkrDashboard workspace={{ ...workspace, dashboard: { schemaVersion: 1, widgets: [{ id: 'missing', type: 'metricTrend', metricIds: ['removed-metric'] }] } }} />)
  expect(screen.getByText('okr.noWidgets')).toBeTruthy()
  expect(screen.queryByText('X clicks')).toBeNull()
})

it('keeps confirmed Skill bindings read-only while allowing ordinary goal editing', () => {
  const connectors = [{ id: 'analytics', name: 'Approved analytics', service: 'mcp', identity: 'account', timezone: 'Asia/Shanghai', window: 'day' as const, files: ['SKILL.md'], bindings: [{ metricId: 'clicks', field: 'clicks' }] }]
  render(<OkrConfiguration value={{ ...workspace, connectors }} onChange={vi.fn()} onSave={vi.fn()} busy={false} swarms={[]} swarmError={false} onLoadSwarms={vi.fn()} />)
  expect(screen.getByText('Approved analytics')).toBeTruthy()
  expect(screen.getByText('okr.connectorManaged')).toBeTruthy()
  const bound = screen.getByText('Approved analytics').closest('.okr-editor-row')!
  expect(bound.querySelector('.ant-select')).toBeNull()
  expect((bound.querySelector('button') as HTMLButtonElement).disabled).toBe(true)
})

it('sorts dashboard widgets by order and forwards chartType and description to trend cards', () => {
  render(<OkrDashboard workspace={{
    ...workspace,
    dashboard: {
      schemaVersion: 1,
      widgets: [
        { id: 'second', type: 'metricTrend', title: 'Watch Trend', metricIds: ['watch'], order: 2, chartType: 'line' },
        { id: 'first', type: 'metricTrend', title: 'Clicks Bar', metricIds: ['clicks'], order: 1, chartType: 'bar', description: 'Confirmed clicks' },
      ],
    },
  }} />)
  const cards = screen.getByLabelText('okr.tab.dashboard').querySelectorAll('.okr-trend-grid > section')
  expect(cards).toHaveLength(2)
  expect(cards[0].textContent).toBe('Clicks BarX clicks')
  expect(cards[0].getAttribute('data-chart-type')).toBe('bar')
  expect(cards[0].getAttribute('data-description')).toBe('Confirmed clicks')
  expect(cards[1].textContent).toBe('Watch TrendVideo watch time')
  expect(cards[1].getAttribute('data-chart-type')).toBe('line')
})
