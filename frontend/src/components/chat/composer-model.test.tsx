// @vitest-environment jsdom
import { App } from 'antd'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '../../api'
import { clearAgentDataCache } from '../agent/workspace/agent-data-cache'
import { MODEL_CATALOG_CHANGED } from '../capabilities/models/model-hub-api'
import { ChatShell } from './ChatShell'

vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: false, coarse: false }) }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: 'en-US' }) }))

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    disconnect() {}
  })
  vi.stubGlobal('matchMedia', () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {} }))
})

afterEach(() => {
  cleanup()
  clearAgentDataCache()
  vi.resetAllMocks()
  vi.unstubAllGlobals()
})

const publication = 'roami.gateway/local/fixture/gateway/'

function renderModel(model: string, agent = 'claude') {
  const onCommand = vi.fn().mockResolvedValue(undefined)
  render(<App><ChatShell name="resume-fixture" accent="var(--accent)" placeholder="Message"
    messages={[]} renderMessage={() => null} status={{ model, effort: 'high' }} agent={agent} onCommand={onCommand} /></App>)
  return { button: screen.getByRole('button', { name: 'chat.modelPick' }), onCommand }
}

it('shows the source-qualified name from a resumed Claude transcript while the catalog is unavailable', async () => {
  vi.mocked(api).mockRejectedValue(new Error('offline'))
  const raw = 'roami-claude/' + publication + 'source/qwen-plan/vendor/deepseek[1m]'
  const { button, onCommand } = renderModel(raw)
  expect(button.textContent).toBe('qwen-plan/vendor/deepseek[1m]')
  fireEvent.click(button)
  expect(onCommand).toHaveBeenCalledWith('/model')
  await act(async () => {})
  expect(button.textContent).toBe('qwen-plan/vendor/deepseek[1m]')
})

it('keeps the aggregate title synced with the gateway catalog for an active Codex conversation', async () => {
  const id = publication + 'pool/review-pool'
  const catalog = (name: string) => ({ data: { sources: [], models: [{ id: 'pool-1', name, aggregate: true }], publishedModelIds: { 'pool-1': id } } })
  let name = 'Team review'
  vi.mocked(api).mockImplementation(async (_method, path) => path === '/agent/model-gateway/catalog' ? catalog(name) : { data: {} })
  const { button } = renderModel(id, 'codex')
  await screen.findByText('Team review')
  expect(button.textContent).toBe('Team review')
  name = 'Fast review'
  act(() => window.dispatchEvent(new Event(MODEL_CATALOG_CHANGED)))
  await screen.findByText('Fast review')
  expect(button.textContent).toBe('Fast review')
})
