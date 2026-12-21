// @vitest-environment jsdom
import { WorkspaceStateProvider } from '../../../view-state'
import { WorkspaceStateStore } from '../../../workspace-state'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from 'antd'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '../../../api'
import ModelHub from './ModelHub'
import GatewayModelBinding from '../gateway/GatewayModelBinding'
import type { ModelCatalog } from './model-hub-api'

vi.mock('../../../api', () => ({ api: vi.fn() }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: 'en-US' }) }))
vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: false, keyboard: 0 }) }))
vi.mock('../../settings/model-usage-chart', () => ({ ModelUsageChart: () => null }))
const catalog = { revision: 'revision-1', sources: [{ id: 'upstream', name: 'Saved source', baseUrl: 'http://192.168.120.56:3425/v1', protocol: 'openai-responses', authMode: 'api_key', hasKey: true }], models: [{ id: 'coding', name: 'Coding', protocol: 'openai-responses', strategy: 'fixed', candidates: [{ sourceId: 'upstream', model: 'priced-model' }] }], drafts: [], baseUrl: 'http://127.0.0.1:19000', uses: {} }
const settings = { currency: 'CNY', timezone: 'Asia/Shanghai', dailyLimit: 3, pricing: { default: { input_per_million: 1, output_per_million: 2, cache_read_per_million: 0.5 }, models: { 'priced-model': { input_per_million: 4, output_per_million: 8, cache_read_per_million: 2 } } } }
let workspaceState: WorkspaceStateStore
const wrapper = ({ children }: { children: React.ReactNode }) => <WorkspaceStateProvider store={workspaceState}>{children}</WorkspaceStateProvider>
beforeEach(() => {
  workspaceState = new WorkspaceStateStore()
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  let saved = structuredClone(catalog) as ModelCatalog
  vi.mocked(api).mockImplementation(async (method, path, body) => {
    if (path === '/agent/model-gateway/catalog') {
      if (method === 'PUT') saved = { ...body, revision: 'revision-2', baseUrl: catalog.baseUrl, uses: {} }
      return { data: structuredClone(saved) }
    }
    if (path === '/agent/model-gateway/access-keys') return { data: { revision: saved.revision, keys: [] } }
    if (path === '/agent/model-gateway/access-key') return { data: { revision: saved.revision, hasKey: false, suffix: '' } }
    if (path.startsWith('/agent/model-gateway/settings')) return { data: structuredClone(settings) }
    if (path.startsWith('/agent/model-gateway/usage')) return { data: { day: '2026-10-31', from: '2026-10-25', to: '2026-10-31', days: 7, timezone: 'Asia/Shanghai', today: [], groups: [], hourly: [], recent: [] } }
    return { data: {} }
  })
})
afterEach(() => { cleanup(); vi.clearAllMocks() })
const mount = (sub: string, navigate = vi.fn()) => render(<App><ModelHub sub={sub} onNav={navigate} /></App>, { wrapper })

it('enables a LAN address, switches the sample to Anthropic and opens model configuration', async () => {
  const fallback = vi.mocked(api).getMockImplementation()!
  const networkPath = '/agent/model-gateway/network'
  let enabled = false
  vi.mocked(api).mockImplementation(async (method, path, body, options) => {
    if (path === '/agent/model-gateway/catalog') return { data: {
      ...catalog,
      models: [{ ...catalog.models[0], gatewayAlias: 'team-code' }],
      qualifiedModelIds: { coding: 'bladeai/priced-model' },
    } }
    if (path !== networkPath) return fallback(method, path, body, options)
    if (method === 'PUT') enabled = body.enabled
    return { data: { enabled, urls: enabled ? ['http://192.168.1.4:19000'] : [] } }
  })
  const navigate = vi.fn()
  mount('gateway', navigate)
  const lan = await screen.findByRole('switch', { name: 'gatewayWorkspace.allowLAN' })
  await waitFor(() => expect(lan.hasAttribute('disabled')).toBe(false))
  expect(screen.getByText('http://127.0.0.1:19000/v1')).toBeTruthy()
  fireEvent.click(lan)
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', networkPath, { enabled: true }))
  await screen.findByText('http://192.168.1.4:19000/v1')
  fireEvent.keyDown(screen.getByRole('combobox', { name: 'gatewayWorkspace.protocol' }), { key: 'Enter' })
  fireEvent.click(await screen.findByRole('option', { name: 'Anthropic' }))
  expect(screen.getByText('http://192.168.1.4:19000')).toBeTruthy()
  const example = screen.getByRole('region', { name: 'gatewayWorkspace.sample' }).querySelector('pre')?.textContent
  expect(example).toContain('/v1/messages')
  expect(example).toContain('"model": "team-code"')
  fireEvent.click(screen.getByRole('button', { name: 'gatewayWorkspace.configureModel' }))
  expect(navigate).toHaveBeenCalledWith('capabilities/models/catalog/model/coding')
})

it('opens records and returns from a blocked gateway request through audit', async () => {
  const requestId = '1d5c6684-0fdd-4a2f-b975-6dcc832f24f2'
  const request = { requestId, at: Date.now(), routeId: 'coding', model: 'Coding', caller: 'claude', outcome: 'blocked', status: 503, durationMs: 10 }
  const fallback = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => {
    if (path.includes('view=requests')) return { data: { recent: [request], routes: { coding: 'Coding' } } }
    if (path.endsWith('/monitor/requests/' + requestId)) return { data: { request, attempts: [], complete: true } }
    if (path.startsWith('/agent/model-gateway/usage')) return { data: {
      day: '2026-10-31', from: '2026-10-25', to: '2026-10-31', days: 7, timezone: 'Asia/Shanghai',
      today: [], groups: [], hourly: [], recent: [], options: { sources: [], agents: [], models: [] },
    } }
    return fallback(method, path, body, options)
  })
  const navigate = vi.fn(), view = mount('audit', navigate)
  fireEvent.click(await screen.findByRole('button', { name: 'gatewayTrace.audit' }))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/audit/requests')
  view.rerender(<App><ModelHub sub="audit/requests" onNav={navigate} /></App>)
  fireEvent.click(await screen.findByRole('button', { name: /Coding.*gatewayTrace.blocked/ }))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/audit/request/' + requestId + '/requests')
  view.rerender(<App><ModelHub sub={'audit/request/' + requestId + '/requests'} onNav={navigate} /></App>)
  expect(await screen.findByText('gatewayTrace.blockedBeforeSend')).toBeTruthy()
  fireEvent.click(within(screen.getByRole('region', { name: 'gatewayTrace.detail' })).getByRole('button', { name: 'common.back' }))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/audit/requests')
})

it('retains old default and per-model prices and saves to the existing Go configuration', async () => {
  mount('prices')
  const input = await screen.findByLabelText('agent.proxy.price.input') as HTMLInputElement
  expect(input.value).toBe('1')
  fireEvent.click(await screen.findByRole('button', { name: /priced-model agent.prices.configured/ }))
  expect((screen.getByLabelText('agent.proxy.priceLabel', { selector: '#agent-price-0-input' }) as HTMLInputElement).value).toBe('4')
  fireEvent.change(input, { target: { value: '1.25' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/settings?scope=pricing', { ...settings, pricing: { ...settings.pricing, default: { ...settings.pricing.default, input_per_million: 1.25 } } }))
})
it('keeps pricing usable when the independent model catalog cannot load', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => { if (path === '/agent/model-gateway/catalog') throw new Error('offline'); return { data: structuredClone(settings) } })
  mount('prices')
  expect((await screen.findByLabelText('agent.proxy.price.input') as HTMLInputElement).value).toBe('1')
  await screen.findByText('hub.error.failed')
})
it('saves an added model directly and makes it selectable by agents without publishing', async () => {
  const navigate = vi.fn(), page = mount('catalog/model/new', navigate)
  fireEvent.change(await screen.findByLabelText('hub.displayName'), { target: { value: 'New coding model' } })
  fireEvent.change(screen.getByLabelText('hub.upstreamModel'), { target: { value: 'provider/model-v2' } })
  expect(screen.queryByLabelText('hub.modelId')).toBeNull()
  expect(screen.queryByRole('button', { name: 'hub.saveDraft' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'hub.publish' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    models: [...catalog.models, expect.objectContaining({ id: expect.any(String), name: 'New coding model', protocol: 'openai-responses', candidates: [{ sourceId: 'upstream', model: 'provider/model-v2' }] })], drafts: [],
  })))
  expect(navigate).toHaveBeenCalledWith('capabilities/models/catalog')
  const update = vi.mocked(api).mock.calls.find(([method, path]) => method === 'PUT' && path === '/agent/model-gateway/catalog')?.[2]
  const saved = update.models.find((model: { name: string }) => model.name === 'New coding model')
  const fallback = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => path.startsWith('/agent/model-gateway/models?')
    ? { data: { revision: 'revision-2', models: [{ ...saved, configured: true, sourceKey: 'legacy-source.f00d' }] } }
    : fallback(method, path, body, options))
  page.unmount()
  render(<App><GatewayModelBinding kind="codex" view={{ current: {}, profiles: [], revision: 'cli-r1', canRestore: false, changed: false, configPaths: [] }} onChanged={async () => {}} /></App>)
  fireEvent.click(screen.getByRole('radio', { name: 'hub.mode.custom' }))
  const input = screen.getByRole('combobox', { name: 'modelUsage.model' })
  await waitFor(() => expect(input).not.toHaveProperty('disabled', true))
  fireEvent.mouseDown(input)
  expect(await screen.findByText('legacy-source.f00d/provider/model-v2', { selector: 'strong' })).toBeTruthy()
})
it('uses the upstream model ID as the name when the optional display name is blank', async () => {
  mount('catalog/model/new')
  fireEvent.change(await screen.findByLabelText('hub.upstreamModel'), { target: { value: 'provider/model-v3' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({ models: expect.arrayContaining([expect.objectContaining({ name: 'provider/model-v3' })]) })))
})
it('opens the shared model list by default without exposing internal IDs or publish states', async () => {
  mount('')
  expect(await screen.findByText('Coding')).toBeTruthy()
  expect(screen.queryByText('coding')).toBeNull()
  expect(screen.queryByText('hub.state.published')).toBeNull()
  expect(screen.getByRole('tab', { name: 'hub.tab.catalog' }).getAttribute('aria-selected')).toBe('true')
})

it('shows connections and their models together and accepts old source-page links', async () => {
  mount('sources')
  const connection = await screen.findByRole('region', { name: 'Saved source' })
  expect(connection.textContent).toContain('Coding')
  expect(screen.queryByRole('tab', { name: 'hub.tab.sources' })).toBeNull()
  expect(screen.getAllByRole('tab')).toHaveLength(7)
  expect(screen.getAllByRole('tab')[0].textContent).toBe('hub.tab.catalog')
  expect(screen.getAllByRole('tab')[2].textContent).toBe('hub.tab.gateway')
  expect(screen.getAllByRole('tab')[5].textContent).toBe('hub.tab.usage')
  expect(screen.getAllByRole('tab')[6].textContent).toBe('hub.tab.speech')
  expect(screen.queryByRole('combobox', { name: 'settings.speechProvider' })).toBeNull()
  expect(screen.getByRole('tab', { name: 'hub.tab.catalog' }).getAttribute('aria-selected')).toBe('true')
  expect(screen.queryByText('hub.consumers')).toBeNull()
})

it('requires a unique source key made of letters, numbers and hyphens', async () => {
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('agent.models.baseUrl'), { target: { value: 'https://models.example/v1' } })
  const sourceKey = screen.getByLabelText<HTMLInputElement>('hub.sourceKey.label')
  const hint = screen.getByText('hub.sourceKey.hint')
  const save = screen.getByRole<HTMLButtonElement>('button', { name: 'agent.models.save' })
  expect(sourceKey.required).toBe(true)
  expect(sourceKey.value).toBe('')
  expect(save.disabled).toBe(true)
  expect(screen.getByText('hub.sourceKey.required')).toBeTruthy()
  expect(sourceKey.getAttribute('aria-describedby')?.split(' ')).toContain(hint.id)
  for (const value of ['blade.ai', 'blade_ai', '刀', ' bladeai', 'blade/ai']) {
    fireEvent.change(sourceKey, { target: { value } })
    expect(screen.getByText('hub.sourceKey.invalid')).toBeTruthy()
    expect(save.disabled).toBe(true)
  }
  fireEvent.change(sourceKey, { target: { value: 'upstream' } })
  expect(screen.getByText('hub.sourceKey.inUse')).toBeTruthy()
  expect(save.disabled).toBe(true)
  fireEvent.change(sourceKey, { target: { value: 'Blade-01' } })
  const name = screen.getByLabelText<HTMLInputElement>('hub.name')
  expect(name.required).toBe(false)
  expect(name.value).toBe('Blade-01')
  fireEvent.change(name, { target: { value: 'Blade team' } })
  fireEvent.change(sourceKey, { target: { value: 'Blade-02' } })
  expect(name.value).toBe('Blade team')
  expect(sourceKey.getAttribute('aria-describedby')).toBe(hint.id)
  expect(screen.getByText('hub.sourceKey.hint')).toBe(hint)
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ sourceKey: 'Blade-02', name: 'Blade team' })]),
  })))
})

it('saves a connection before any models are enabled', async () => {
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'new-source' } })
  fireEvent.change(await screen.findByLabelText('agent.models.baseUrl'), { target: { value: 'https://separate-source.example.test/v1' } })
  fireEvent.change(screen.getByLabelText('hub.name'), { target: { value: '' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ name: 'new-source', baseUrl: 'https://separate-source.example.test/v1' })]),
    models: catalog.models,
  })))
  expect(vi.mocked(api).mock.calls.some(([, path]) => path.endsWith('/discover'))).toBe(false)
})

it('saves a LAN HTTP source and manual models without fetching the directory', async () => {
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'new-source' } })
  fireEvent.change(await screen.findByLabelText('agent.models.baseUrl'), { target: { value: 'http://192.168.120.56:3425/v1' } })
  expect(screen.getByRole('region', { name: 'hub.source' }).querySelector('input')).toBe(screen.getByLabelText('hub.sourceKey.label'))
  expect(screen.getByRole('combobox', { name: 'capabilities.models.protocol' }).closest('details')).toBeNull()
  fireEvent.change(screen.getByLabelText('modelIdentity.providerKey'), { target: { value: 'test-key' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.manual' }))
  fireEvent.change(screen.getByLabelText('hub.directory.manual'), { target: { value: 'first-model\nsecond-model\nfirst-model\n' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.saveModels' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ name: 'new-source', baseUrl: 'http://192.168.120.56:3425/v1', apiKey: 'test-key' })]),
    models: expect.arrayContaining([expect.objectContaining({ name: 'first-model' }), expect.objectContaining({ name: 'second-model' })]),
  })))
  expect(screen.queryByRole('dialog')).toBeNull()
  const writes = vi.mocked(api).mock.calls.filter(([method]) => method === 'PUT')
  expect(writes).toHaveLength(1)
  expect((writes[0][2] as ModelCatalog).models).toHaveLength(3)
  expect((writes[0][2] as ModelCatalog).models[0]).toEqual(catalog.models[0])
})

it('allows discovery and manual save for public HTTP sources and limits certificate settings to HTTPS', async () => {
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'new-source' } })
  const endpoint = await screen.findByLabelText('agent.models.baseUrl')
  const fetchModels = screen.getByRole<HTMLButtonElement>('button', { name: 'hub.directory.fetch' })
  fireEvent.change(endpoint, { target: { value: 'ftp://203.0.113.22/v1' } })
  expect(screen.getByRole('alert').textContent).toBe('hub.directory.invalidBaseUrl')
  expect(fetchModels.disabled).toBe(true)
  fireEvent.change(endpoint, { target: { value: 'http://203.0.113.22/v1' } })
  expect(endpoint.getAttribute('aria-describedby')).toBe(screen.getByText('hub.directory.plainHttp').id)
  expect(endpoint.getAttribute('aria-invalid')).toBeNull()
  expect(fetchModels.disabled).toBe(false)
  expect(screen.queryByRole('checkbox', { name: 'hub.directory.skipTlsVerification' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.manual' }))
  fireEvent.change(screen.getByLabelText('hub.directory.manual'), { target: { value: 'vendor/model@256k' } })
  const save = screen.getByRole<HTMLButtonElement>('button', { name: 'hub.directory.saveModels' })
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ baseUrl: 'http://203.0.113.22/v1' })]),
  })))
})

it('sends the selected HTTPS certificate policy on discovery and save, and resets it on endpoint changes', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => {
    if (!path.endsWith('/discover')) return original(method, path, body, options)
    if (body.source.skipTlsVerification) return { data: { models: ['listed-model'] } }
    throw Object.assign(new Error('certificate'), { apiError: { code: 'MODEL_LIST_TLS_CERTIFICATE' } })
  })
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'new-source' } })
  const endpoint = await screen.findByLabelText('agent.models.baseUrl')
  fireEvent.change(endpoint, { target: { value: 'https://first.example/v1' } })
  fireEvent.click(screen.getByText('hub.connectionOptions'))
  const skip = screen.getByRole('checkbox', { name: 'hub.directory.skipTlsVerification' })
  expect((skip as HTMLInputElement).checked).toBe(false)
  fireEvent.click(skip)
  fireEvent.change(endpoint, { target: { value: 'https://second.example/v1' } })
  expect((skip as HTMLInputElement).checked).toBe(false)

  const fetchModels = screen.getByRole('button', { name: 'hub.directory.fetch' })
  fireEvent.click(fetchModels)
  await screen.findByText('hub.directory.certificate')
  fireEvent.click(skip)
  fireEvent.click(fetchModels)
  fireEvent.click(await screen.findByRole('checkbox', { name: 'listed-model' }))
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.saveModels' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ baseUrl: 'https://second.example/v1', skipTlsVerification: true })]),
  })))
})

it('opens a dedicated OpenRouter connector and only adds models selected from its directory', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => path.endsWith('/discover')
    ? { data: { models: ['vendor/chat:free', 'openrouter/free'], details: [{ id: 'vendor/chat:free', name: 'Sample free model' }] } }
    : original(method, path, body, options))
  mount('catalog/source/new/openrouter')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'openrouter' } })
  const endpoint = await screen.findByLabelText('agent.models.baseUrl') as HTMLInputElement
  expect(endpoint.value).toBe('https://openrouter.ai/api/v1')
  expect(endpoint.readOnly).toBe(true)
  expect(screen.queryByRole('button', { name: 'hub.directory.manual' })).toBeNull()
  fireEvent.change(screen.getByLabelText('modelIdentity.providerKey'), { target: { value: 'test-key' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.openRouter.fetch' }))
  await screen.findByRole('checkbox', { name: 'vendor/chat:free' })
  expect(api).toHaveBeenCalledWith('POST', '/agent/model-gateway/catalog/discover', expect.objectContaining({
    source: expect.objectContaining({ connector: 'openrouter-free', baseUrl: endpoint.value, authMode: 'bearer' }),
  }), expect.anything())
  fireEvent.change(screen.getByLabelText('hub.directory.search'), { target: { value: 'sample free' } })
  expect(screen.queryByRole('checkbox', { name: 'openrouter/free' })).toBeNull()
  fireEvent.click(screen.getByRole('checkbox', { name: 'vendor/chat:free' }))
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.saveModels' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ connector: 'openrouter-free' })]),
    models: expect.arrayContaining([expect.objectContaining({ name: 'vendor/chat:free' })]),
  })))
})

it('fetches an unsaved source, selects all matches and keeps selection across searches', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => path.endsWith('/discover') ? { data: { models: ['alpha', 'beta', 'gamma'] } } : original(method, path, body, options))
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'new-source' } })
  fireEvent.change(await screen.findByLabelText('agent.models.baseUrl'), { target: { value: 'http://192.168.120.56:3425/v1' } })
  fireEvent.change(screen.getByLabelText('modelIdentity.providerKey'), { target: { value: 'draft-key' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.fetch' }))
  await screen.findByRole('checkbox', { name: 'alpha' })
  expect(api).toHaveBeenCalledWith('POST', '/agent/model-gateway/catalog/discover', expect.objectContaining({ revision: catalog.revision, source: expect.objectContaining({ apiKey: 'draft-key' }) }), expect.anything())
  expect(vi.mocked(api).mock.calls.some(([method]) => method === 'PUT')).toBe(false)
  fireEvent.click(screen.getByRole('checkbox', { name: 'beta' }))
  fireEvent.change(screen.getByLabelText('hub.directory.search'), { target: { value: 'alpha' } })
  fireEvent.click(screen.getByRole('checkbox', { name: 'hub.directory.selectMatches' }))
  fireEvent.change(screen.getByLabelText('hub.directory.search'), { target: { value: '' } })
  expect((screen.getByRole('checkbox', { name: 'beta' }) as HTMLInputElement).checked).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.saveModels' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({ models: expect.arrayContaining([expect.objectContaining({ name: 'alpha' }), expect.objectContaining({ name: 'beta' })]) })))
})

it('keeps existing IDs, credentials and failover candidates while adding discovered models', async () => {
  const backup = { ...catalog.sources[0], id: 'backup', name: 'Backup source' }
  const saved = { ...catalog, sources: [...catalog.sources, backup], models: [{ ...catalog.models[0], strategy: 'failover', candidates: [...catalog.models[0].candidates, { sourceId: 'backup', model: 'backup-model' }] }] }
  vi.mocked(api).mockImplementation(async (method, path, body) => path==='/agent/model-gateway/settings'?{data:structuredClone(settings)}:({ data: path.endsWith('/discover') ? { models: ['priced-model', 'new-model'] } : method === 'PUT' ? { ...body, revision: 'r2' } : saved }))
  mount('catalog/source/upstream')
  fireEvent.click(await screen.findByRole('button', { name: 'modelInteraction.manageModels' }))
  expect((await screen.findByRole('checkbox', { name: 'priced-model' }) as HTMLInputElement).disabled).toBe(false)
  fireEvent.click(screen.getByRole('checkbox', { name: 'hub.directory.selectAll' }))
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.applyModels' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ id: 'upstream', hasKey: true, apiKey: '' })]),
    models: [saved.models[0], expect.objectContaining({ name: 'new-model' })],
  })))
})

it('edits an added model and returns to the source with its selection and draft intact', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => path.endsWith('/discover') ? { data: { models: ['priced-model', 'new-model'] } } : original(method, path, body, options))
  const navigate = vi.fn(), page = mount('catalog/source/upstream', navigate)
  fireEvent.click(await screen.findByRole('button', { name: 'modelInteraction.manageModels' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'new-model' }))
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.manual' }))
  fireEvent.change(screen.getByLabelText('hub.directory.manual'), { target: { value: 'draft-model' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.editModel' }))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/catalog/model/coding')
  page.rerender(<App><ModelHub sub="catalog/model/coding" onNav={navigate} /></App>)
  fireEvent.change(await screen.findByLabelText('hub.displayName'), { target: { value: 'Renamed model' } })
  fireEvent.change(screen.getByLabelText('hub.upstreamModel'), { target: { value: 'repaired-model' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(navigate).toHaveBeenLastCalledWith('capabilities/models/catalog/source/upstream'))
  expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: catalog.sources,
    models: [expect.objectContaining({ id: 'coding', name: 'Renamed model', candidates: [{ sourceId: 'upstream', model: 'repaired-model' }] })],
  }))
  page.rerender(<App><ModelHub sub="catalog/source/upstream" onNav={navigate} /></App>)
  expect((screen.getByRole('checkbox', { name: 'new-model' }) as HTMLInputElement).checked).toBe(true)
  expect((screen.getByLabelText('hub.directory.manual') as HTMLTextAreaElement).value).toBe('draft-model')
  expect(vi.mocked(api).mock.calls.filter(([, path]) => path.endsWith('/discover'))).toHaveLength(1)
})

it('preserves inputs after authentication errors and allows manual recovery', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => { if (path.endsWith('/discover')) throw { apiError: { code: 'MODEL_LIST_UNAUTHORIZED' } }; return original(method, path, body, options) })
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'new-source' } })
  fireEvent.change(await screen.findByLabelText('agent.models.baseUrl'), { target: { value: 'http://192.168.120.56:3425/v1' } })
  fireEvent.change(screen.getByLabelText('modelIdentity.providerKey'), { target: { value: 'draft-key' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.fetch' }))
  await screen.findByText('hub.directory.unauthorized')
  expect((screen.getByLabelText('modelIdentity.providerKey') as HTMLInputElement).value).toBe('draft-key')
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.manual' }))
  fireEvent.change(screen.getByLabelText('hub.directory.manual'), { target: { value: 'manual-model' } })
  expect((screen.getByRole('button', { name: 'hub.directory.saveModels' }) as HTMLButtonElement).disabled).toBe(false)
})

it('discards discovery responses after editing the endpoint', async () => {
  let finish: (value: any) => void = () => {}
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => path.endsWith('/discover') ? new Promise(resolve => { finish = resolve }) : original(method, path, body, options))
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'new-source' } })
  fireEvent.change(await screen.findByLabelText('agent.models.baseUrl'), { target: { value: 'https://old.example/v1' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.fetch' }))
  fireEvent.change(screen.getByLabelText('agent.models.baseUrl'), { target: { value: 'http://192.168.120.56:3425/v1' } })
  finish({ data: { models: ['obsolete'] } })
  await waitFor(() => expect((screen.getByRole('button', { name: 'hub.directory.fetch' }) as HTMLButtonElement).disabled).toBe(false))
  expect(screen.queryByRole('checkbox', { name: 'obsolete' })).toBeNull()
})

it('keeps selected models after save fails and retries without a new discovery request', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  let attempts = 0
  vi.mocked(api).mockImplementation(async (method, path, body, options) => {
    if (path === '/agent/model-gateway/settings') return {data:structuredClone(settings)}
    if (path.endsWith('/discover')) return { data: { models: ['recoverable-model'] } }
    if (method === 'PUT' && attempts++ === 0) throw new Error('offline')
    return original(method, path, body, options)
  })
  mount('catalog/source/upstream')
  fireEvent.click(await screen.findByRole('button', { name: 'modelInteraction.manageModels' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'recoverable-model' }))
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.applyModels' }))
  await waitFor(() => expect(screen.getAllByText('hub.error.failed').length).toBeGreaterThan(0))
  expect((screen.getByRole('checkbox', { name: 'recoverable-model' }) as HTMLInputElement).checked).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.applyModels' }))
  await waitFor(() => expect(attempts).toBe(2))
  expect(vi.mocked(api).mock.calls.filter(([, path]) => path.endsWith('/discover'))).toHaveLength(1)
})

it('retains each source draft when navigating back and reopening', async () => {
  const navigate = vi.fn(), page = mount('catalog/source/new', navigate)
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'draft-source' } })
  fireEvent.change(await screen.findByLabelText('agent.models.baseUrl'), { target: { value: 'https://draft.example/v1' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.manual' }))
  fireEvent.change(screen.getByLabelText('hub.directory.manual'), { target: { value: 'draft-model' } })
  page.rerender(<App><ModelHub sub="catalog" onNav={navigate} /></App>)
  page.rerender(<App><ModelHub sub="catalog/source/new" onNav={navigate} /></App>)
  expect((screen.getByLabelText('agent.models.baseUrl') as HTMLInputElement).value).toBe('https://draft.example/v1')
  expect((screen.getByLabelText('hub.directory.manual') as HTMLTextAreaElement).value).toBe('draft-model')
})

it('blocks stale source configuration after rereading a conflicting catalog', async () => {
  let reads = 0
  const updated = { ...catalog, revision: 'revision-2', sources: [{ ...catalog.sources[0], baseUrl: 'https://changed.example/v1' }] }
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (path === '/agent/model-gateway/settings') return {data:structuredClone(settings)}
    if (path.endsWith('/discover')) return { data: { models: ['selected-model'] } }
    if (method === 'PUT') throw { apiError: { code: 'MODEL_CATALOG_CHANGED' } }
    return { data: reads++ ? updated : catalog }
  })
  mount('catalog/source/upstream')
  fireEvent.click(await screen.findByRole('button', { name: 'modelInteraction.manageModels' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'selected-model' }))
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.applyModels' }))
  await waitFor(() => expect(screen.getAllByText('hub.error.changed').length).toBeGreaterThan(0))
  fireEvent.click(screen.getAllByRole('button', { name: 'capabilities.models.reread' }).slice(-1)[0])
  await screen.findByText('hub.directory.sourceChanged')
  expect((screen.getByRole('button', { name: 'hub.directory.applyModels' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.useLatest' }))
  expect((screen.getByLabelText('agent.models.baseUrl') as HTMLInputElement).value).toBe('https://changed.example/v1')
  expect(screen.queryByRole('checkbox', { name: 'selected-model' })).toBeNull()
})

it('loads and saves speech models even when the independent language model catalog is unavailable', async () => {
  const speech = { provider: 'openai', openai: { baseURL: 'https://speech.example/v1', apiKey: '***', model: 'saved-asr', language: 'zh' }, volcano: { apiKey: '', appId: 'saved-app', accessToken: '***', resourceId: 'saved-resource', endpoint: 'https://speech.example/submit' } }
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/agent/model-gateway/catalog') throw new Error('offline')
    return { data: structuredClone(speech) }
  })
  mount('speech')
  fireEvent.click(await screen.findByRole('button', { name: 'capabilities.edit' }))
  const model = await screen.findByLabelText('settings.speechModel') as HTMLInputElement
  expect(model.value).toBe('saved-asr')
  expect(screen.getByRole('tab', { name: 'hub.tab.speech' }).getAttribute('aria-selected')).toBe('true')
  expect(screen.queryByText('hub.entry')).toBeNull()
  fireEvent.change(model, { target: { value: 'new-asr' } })
  fireEvent.click(screen.getByRole('button', { name: 'settings.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/speech/config', { ...speech, openai: { ...speech.openai, model: 'new-asr' } }))
})

it('recovers unsaved speech edits after switching model tabs', async () => {
  const navigate = vi.fn(), page = mount('speech', navigate)
  fireEvent.click(await screen.findByRole('button', { name: 'capabilities.edit' }))
  fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'settings.speechProvider' }))
  fireEvent.click(await screen.findByText('OpenAI'))
  fireEvent.change(await screen.findByLabelText('settings.speechModel'), { target: { value: 'draft-asr' } })
  fireEvent.click(screen.getByRole('tab', { name: 'hub.tab.catalog' }))
  expect(navigate).toHaveBeenCalledWith('capabilities/models/catalog')
  page.rerender(<App><ModelHub sub="prices" onNav={navigate} /></App>)
  page.rerender(<App><ModelHub sub="speech" onNav={navigate} /></App>)
  await waitFor(() => expect((screen.getByLabelText('settings.speechModel') as HTMLInputElement).value).toBe('draft-asr'))
  fireEvent.click(screen.getByRole('button', { name: 'settings.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/speech/config', expect.objectContaining({ openai: expect.objectContaining({ model: 'draft-asr' }) })))
})

it('keeps failed speech reads non-editable and offers a retry', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/speech/config') throw new Error('speech offline')
    return { data: structuredClone(catalog) }
  })
  mount('speech')
  await screen.findByText('settings.readFailed')
  expect(screen.queryByRole('button', { name: 'settings.save' })).toBeNull()
  vi.mocked(api).mockResolvedValue({ data: {} })
  fireEvent.click(screen.getByRole('button', { name: 'agent.retry' }))
  fireEvent.click(await screen.findByRole('button', { name: 'capabilities.edit' }))
  expect(await screen.findByRole('combobox', { name: 'settings.speechProvider' })).toBeTruthy()
})

it('updates an existing source without fetching models and retains its stored key', async () => {
  const navigate = vi.fn(), page = mount('', navigate)
  fireEvent.click(await screen.findByRole('button', { name: 'hub.openSource' }))
  page.rerender(<App><ModelHub sub="catalog/source/upstream" onNav={navigate} /></App>)
  fireEvent.click(await screen.findByRole('button', { name: 'hub.directory.changeConnection' }))
  const name = await screen.findByLabelText('hub.name')
  expect(screen.getByRole('region', { name: 'hub.source' }).querySelector('input')).toBe(screen.getByLabelText('hub.sourceKey.label'))
  fireEvent.change(name, { target: { value: 'Renamed source' } })
  fireEvent.change(screen.getByLabelText('hub.sourceKey.label'), { target: { value: 'bladeai' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: [expect.objectContaining({ id: 'upstream', name: 'Renamed source', apiKey: '', sourceKey: 'bladeai' })], models: catalog.models,
  })))
  expect(await screen.findByText('bladeai/priced-model')).toBeTruthy()
  expect(vi.mocked(api).mock.calls.some(([, path]) => path.endsWith('/discover'))).toBe(false)
})

it('saves source headers with a masked existing value and removes saved headers explicitly', async () => {
  const fallback = vi.mocked(api).getMockImplementation()!
  let names = ['X-User-Id']
  const path = '/agent/model-gateway/catalog'
  vi.mocked(api).mockImplementation(async (method, url, body, options) => {
    if (url !== path) return fallback(method, url, body, options)
    if (method === 'PUT') names = Object.keys(body.sources[0].headers)
    return { data: { ...catalog, sources: [{ ...catalog.sources[0], headerNames: names }] } }
  })
  mount('catalog/source/upstream')
  const edit = async () => fireEvent.click(await screen.findByRole('button', { name: 'hub.directory.changeConnection' }))
  const save = async () => {
    fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'agent.models.save' }))
  }
  await edit()
  expect(screen.getByPlaceholderText('hub.headers.kept')).toHaveProperty('value', '')
  fireEvent.click(screen.getByRole('button', { name: 'hub.headers.add' }))
  fireEvent.change(screen.getAllByLabelText('hub.headers.name')[1], { target: { value: 'x-user-id' } })
  expect(screen.getByText('hub.headers.invalidName')).toBeTruthy()
  fireEvent.change(screen.getAllByLabelText('hub.headers.name')[1], { target: { value: 'X-Title' } })
  fireEvent.change(screen.getAllByLabelText('hub.headers.value')[1], { target: { value: 'Test app' } })
  await save()
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', path, expect.objectContaining({
    sources: [expect.objectContaining({ headers: { 'X-User-Id': '', 'X-Title': 'Test app' } })],
  })))
  await edit()
  for (const remove of screen.getAllByRole('button', { name: 'hub.headers.remove' })) fireEvent.click(remove)
  await save()
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', path, expect.objectContaining({
    sources: [expect.objectContaining({ headers: {} })],
  })))
})

it('opens connection editing after fetching an existing source and keeps model changes out of the connection save', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => path.endsWith('/discover')
    ? { data: { models: ['priced-model', 'new-model'] } }
    : original(method, path, body, options))
  mount('catalog/source/upstream')
  fireEvent.click(await screen.findByRole('button', { name: 'modelInteraction.manageModels' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'new-model' }))
  fireEvent.click(screen.getByRole('checkbox', { name: 'priced-model' }))

  const edit = () => fireEvent.click(screen.getByRole('button', { name: 'hub.directory.changeConnection' }))
  const changeAddress = () => fireEvent.change(screen.getByLabelText('agent.models.baseUrl'), { target: { value: 'https://updated.example/v1' } })
  edit()
  changeAddress()
  fireEvent.click(screen.getByRole('button', { name: 'common.cancel' }))
  expect((screen.getByRole('checkbox', { name: 'new-model' }) as HTMLInputElement).checked).toBe(true)
  expect((screen.getByRole('checkbox', { name: 'priced-model' }) as HTMLInputElement).checked).toBe(false)

  edit()
  expect((screen.getByLabelText('agent.models.baseUrl') as HTMLInputElement).value).toBe(catalog.sources[0].baseUrl)
  changeAddress()
  fireEvent.change(screen.getByLabelText('modelIdentity.providerKey'), { target: { value: 'fixture-replacement' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
  fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'hub.sourceApply' })).getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: [expect.objectContaining({ id: 'upstream', baseUrl: 'https://updated.example/v1', apiKey: 'fixture-replacement' })],
    models: catalog.models,
  })))
  expect(vi.mocked(api).mock.calls.filter(([, path]) => path.endsWith('/discover'))).toHaveLength(1)
})

it('lets new sources change their address and save without carrying over the old directory selection', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, path, body, options) => path.endsWith('/discover')
    ? { data: { models: ['old-directory-model'] } }
    : original(method, path, body, options))
  mount('catalog/source/new')
  fireEvent.change(await screen.findByLabelText('hub.sourceKey.label'), { target: { value: 'new-source' } })
  fireEvent.change(await screen.findByLabelText('agent.models.baseUrl'), { target: { value: 'https://first.example/v1' } })
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.fetch' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'old-directory-model' }))
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.changeConnection' }))
  fireEvent.change(screen.getByLabelText('agent.models.baseUrl'), { target: { value: 'https://second.example/v1' } })
  expect(screen.queryByRole('checkbox', { name: 'old-directory-model' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ baseUrl: 'https://second.example/v1' })]),
    models: catalog.models,
  })))
})


it('opens a saved source directory from its card and saves additions and removals without losing other sources', async () => {
  const other = { ...catalog.sources[0], id: 'other', name: 'Other source' }
  const unrelated = { ...catalog.models[0], id: 'other-model', name: 'Other model', candidates: [{ sourceId: 'other', model: 'unrelated' }] }
  const saved = { ...catalog, sources: [...catalog.sources, other], models: [...catalog.models, unrelated] }
  vi.mocked(api).mockImplementation(async (method, path, body) => path==='/agent/model-gateway/settings'?{data:structuredClone(settings)}:({ data: path.endsWith('/discover') ? { models: ['priced-model', 'new-model'] } : method === 'PUT' ? { ...body, revision: 'r2' } : saved }))
  const navigate = vi.fn(), page = mount('', navigate)
  const card = await screen.findByRole('region', { name: 'Saved source' })
  fireEvent.click(within(card).getByRole('button', { name: 'hub.openSource' }))
  page.rerender(<App><ModelHub sub="catalog/source/upstream" onNav={navigate} /></App>)
  fireEvent.click(await screen.findByRole('button', { name: 'modelInteraction.manageModels' }))
  const current = await screen.findByRole('checkbox', { name: 'priced-model' }) as HTMLInputElement
  expect((current as HTMLInputElement).checked).toBe(true)
  expect(current.disabled).toBe(false)
  fireEvent.click(current)
  fireEvent.click(screen.getByRole('checkbox', { name: 'new-model' }))
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.applyModels' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'agent.models.save' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({
    sources: expect.arrayContaining([expect.objectContaining({ id: 'upstream', apiKey: '' }), other]),
    models: [unrelated, expect.objectContaining({ name: 'new-model' })],
  })))
  expect(vi.mocked(api).mock.calls.filter(([, path]) => path.endsWith('/discover'))).toHaveLength(1)
})

it('keeps the gateway information in its own tab and omits the duplicate agent configuration entry', async () => {
  const navigate = vi.fn(), page = mount('', navigate)
  await screen.findByRole('region', { name: 'Saved source' })
  expect(screen.queryByText(catalog.baseUrl + '/v1')).toBeNull()
  expect(screen.queryByRole('button', { name: 'hub.configureAgents' })).toBeNull()
  fireEvent.click(screen.getByRole('tab', { name: 'hub.tab.gateway' }))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/gateway')
  page.rerender(<App><ModelHub sub="gateway" onNav={navigate} /></App>)
  expect(await screen.findByText(catalog.baseUrl + '/v1')).toBeTruthy()
  expect(screen.getByRole('tab', { name: 'modelInteraction.gateway.access' }).getAttribute('aria-selected')).toBe('true')
  expect(screen.queryByRole('region', { name: 'directory.title' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'gatewayWorkspace.chooseModel' }))
  expect(screen.getByRole('region', { name: 'directory.title' })).toBeTruthy()
  expect(screen.getByRole('tab', { name: 'modelInteraction.gateway.directory' }).getAttribute('aria-selected')).toBe('true')
  expect(screen.queryByRole('region', { name: 'agent.models.baseUrl' })).toBeNull()
  expect(document.querySelector('.tt-model-connection')).toBeNull()
})

it('routes each named choice in the New menu to its own creation flow', async () => {
  const navigate = vi.fn()
  const { container } = mount('', navigate)
  const create = await screen.findByRole('button', { name: 'common.create' })
  expect(create.closest('.tt-model-catalog-actions')).toBeTruthy()
  expect(container.querySelector('.tt-model-connection-new')).toBeNull()
  expect(screen.queryByRole('button', { name: 'agent.gateway.defaultPrice' })).toBeNull()
  expect(container.querySelector('.tt-model-connection-footer button.tt-model-card-delete')).toBeTruthy()
  for (const [name, path] of [
    ['hub.openRouter.name hub.create.openRouter', 'source/new/openrouter'],
    ['hub.addSource hub.create.api', 'source/new'],
    ['hub.plugin.import hub.create.plugin', 'import'],
  ]) {
    fireEvent.keyDown(create, { key: 'ArrowDown' })
    expect((await screen.findAllByRole('menuitem'))).toHaveLength(3)
    fireEvent.click(screen.getByRole('menuitem', { name }))
    expect(navigate).toHaveBeenLastCalledWith('capabilities/models/catalog/' + path)
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  }
})

it('keeps connection editing in detail and falls back for single-credential routing links', async () => {
  const navigate = vi.fn(), page = mount('', navigate)
  const card = await screen.findByRole('region', { name: 'Saved source' })
  expect(within(card).getByRole('button', { name: 'modelDelete.action' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'hub.renameSource' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'pricing.action' })).toBeNull()
  fireEvent.click(within(card).getByRole('button', { name: 'hub.openSource' }))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/catalog/source/upstream')
  page.rerender(<App><ModelHub sub="catalog/source/upstream" onNav={navigate} /></App>)
  expect(await screen.findByText('priced-model', {selector:'.tt-model-directory-name'})).toBeTruthy()
  expect(screen.queryByRole('checkbox', {name:'priced-model'})).toBeNull()
  expect(screen.queryByLabelText('hub.name')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'hub.directory.changeConnection' }))
  expect(screen.getByLabelText('hub.name')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'hub.deleteSource' })).toBeTruthy()
  fireEvent.click(screen.getByRole('tab', { name: 'pricing.section.prices' }))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/catalog/source/upstream/prices')
  expect(screen.queryByRole('tab', { name: 'pricing.section.routing' })).toBeNull()
  page.rerender(<App><ModelHub sub="catalog/source/upstream/routing" onNav={navigate} /></App>)
  expect(screen.getByRole('tab', { name: 'pricing.section.connection', selected: true })).toBeTruthy()
  expect(screen.getByLabelText('hub.name')).toBeTruthy()
  expect(vi.mocked(api).mock.calls.some(([, path]) => path === '/agent/model-gateway/settings/sources/upstream')).toBe(false)
})

it('keeps the account routing tab and stored strategy for a multi-credential source', async () => {
  const source = { ...catalog.sources[0], pluginSourceId: 'upstream', accountRoutingAvailable: true }
  const path = '/agent/model-gateway/settings/sources/' + source.id
  const policy = { default: { mode: 'inherit', price: settings.pricing.default }, accountStrategy: 'rotate' }
  const original = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation(async (method, url, body, options) => {
    if (url === '/agent/model-gateway/catalog') return { data: { ...catalog, sources: [source] } }
    if (url.endsWith('/plugins/sources/upstream/info')) return { data: { provider: { id: 'workbuddy', name: 'WorkBuddy', signedIn: true, methods: [], options: [] }, options: {}, desktopUnavailable: false } }
    if (url.startsWith(path)) return { data: method === 'PUT' ? body : policy, currency: 'CNY', effective: [] }
    return original(method, url, body, options)
  })
  const navigate = vi.fn(), page = mount('catalog/source/upstream', navigate)
  fireEvent.click(await screen.findByRole('tab', { name: 'pricing.section.routing' }))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/catalog/source/upstream/routing')
  page.rerender(<App><ModelHub sub="catalog/source/upstream/routing" onNav={navigate} /></App>)
  const strategy = await screen.findByRole('combobox', { name: 'pricing.accountStrategy' })
  expect(strategy.closest('.ant-select')?.textContent).toContain('pool.strategy.rotate')
  expect(screen.getByRole('tab', { name: 'pricing.section.routing', selected: true })).toBeTruthy()
  expect(screen.getByText('pricing.routingHint')).toBeTruthy()
  const save = screen.getByRole('button', { name: 'pricing.saveRouting' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  fireEvent.keyDown(strategy, { key: 'Enter' })
  fireEvent.click(await screen.findByRole('option', { name: 'pool.strategy.order' }))
  fireEvent.click(save)
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', path + '?scope=account', { ...policy, accountStrategy: 'order' }))
})

it('deletes a source from its connection settings and returns to the catalog', async () => {
  const navigate = vi.fn()
  mount('catalog/source/upstream', navigate)
  fireEvent.click(await screen.findByRole('button', { name: 'hub.deleteSource' }))
  fireEvent.click(await screen.findByRole('button', { name: 'capabilities.models.deleteAction' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({ sources: [], models: [] })))
  expect(navigate).toHaveBeenLastCalledWith('capabilities/models/catalog')
})

it('confirms deletion directly from the source card', async () => {
  const navigate = vi.fn()
  mount('catalog', navigate)
  const card = await screen.findByRole('region', { name: 'Saved source' })
  fireEvent.click(within(card).getByRole('button', { name: 'modelDelete.action' }))
  let dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText('modelDelete.sourceImpact')).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'common.cancel' }))
  expect(api).not.toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.anything())
  fireEvent.click(within(card).getByRole('button', { name: 'modelDelete.action' }))
  dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'capabilities.models.deleteAction' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Saved source' })).toBeNull())
  expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({ sources: [], models: [] }))
  expect(navigate).not.toHaveBeenCalled()
})

it('shows the referencing aggregate and preserves the source until it is released', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  const pool = { ...catalog.models[0], id: 'wb-ds', name: 'WB DS', aggregate: true }
  vi.mocked(api).mockImplementation(async (method, path, body, options) => {
    if (method === 'GET' && path === '/agent/model-gateway/catalog') return { data: { ...catalog, models: [...catalog.models, pool] } }
    return original(method, path, body, options)
  })
  mount('catalog/source/upstream')
  fireEvent.click(await screen.findByRole('button', { name: 'hub.deleteSource' }))
  expect(await screen.findByText('modelDelete.models')).toBeTruthy()
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(vi.mocked(api).mock.calls.some(([method]) => method === 'PUT')).toBe(false)
})

it('removes only the configured model from its source list', async () => {
  mount('catalog/source/upstream')
  fireEvent.click(await screen.findByRole('button', { name: 'modelDelete.action' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'capabilities.models.deleteAction' }))
  await waitFor(() => expect(screen.queryByText('priced-model', { selector: '.tt-model-directory-name' })).toBeNull())
  expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({ sources: catalog.sources, models: [] }))
})

it('offers published pools in the shared model picker without upstream discovery', async () => {
  const original = vi.mocked(api).getMockImplementation()!
  const publishedId = 'roami.gateway/local/test/gateway/pool/free-pool'
  const pool = { id: 'free-pool', name: 'Free pool', aggregate: true, enabled: true, freeOnly: true, strategy: 'smart', protocol: 'openai-completions', candidates: [{ sourceId: 'upstream', model: 'priced-model' }] }
  vi.mocked(api).mockImplementation(async (method, path, body, options) => path === '/agent/model-gateway/catalog' ? { data: { ...catalog, publishedModelIds: { 'free-pool': publishedId }, models: [...catalog.models, pool] } } : original(method, path, body, options))
  render(<App><GatewayModelBinding kind="codex" view={{ current: {}, profiles: [], revision: 'cli-r1', canRestore: false, changed: false, configPaths: [] }} onChanged={async () => {}} /></App>)
  fireEvent.click(screen.getByRole('radio', { name: 'hub.mode.custom' }))
  const input = screen.getByRole('combobox', { name: 'modelUsage.model' })
  await waitFor(() => expect(input).not.toHaveProperty('disabled', true))
  fireEvent.mouseDown(input)
  expect(await screen.findByText('Free pool', { selector: 'strong' })).toBeTruthy()
  expect(screen.queryByText(publishedId)).toBeNull()
  expect(vi.mocked(api).mock.calls.filter(([, path]) => path.endsWith('/source-models'))).toHaveLength(0)
})


it('creates an independent plugin account inside connection settings',async()=>{
 const original=vi.mocked(api).getMockImplementation()!
 const first={...catalog.sources[0],id:'plugin-one',pluginSourceId:'plugin-one',name:'WorkBuddy'}
 const second={...first,id:'plugin-two',pluginSourceId:'plugin-two',name:'WorkBuddy 2'}
 vi.mocked(api).mockImplementation(async(method,path,body,options)=>{
  if(path==='/agent/model-gateway/catalog')return {data:{...catalog,sources:[first],models:[]}}
  if(path.endsWith('/plugin-one/info') || path.endsWith('/plugin-two/info'))return {data:{provider:{id:'workbuddy',name:'WorkBuddy',signedIn:true,methods:[],options:[]},options:{},desktopUnavailable:false}}
  if(path==='/agent/model-gateway/plugins/sources')return {data:{sourceId:second.id,catalog:{...catalog,revision:'new-r',sources:[first,second],models:[]}}}
  return original(method,path,body,options)
 })
 const navigate=vi.fn(),page=mount('catalog/source/plugin-one',navigate)
 fireEvent.click(await screen.findByText('modelInteraction.authorization', {selector:'summary'}))
 fireEvent.click(await screen.findByRole('button',{name:'hub.plugin.addAccount'}))
 await waitFor(()=>expect(navigate).toHaveBeenCalledWith('capabilities/models/catalog/source/plugin-two/connection'))
 expect(api).toHaveBeenCalledWith('POST','/agent/model-gateway/plugins/sources',{sourceId:'plugin-one',revision:catalog.revision})
 page.rerender(<App><ModelHub sub="catalog" onNav={navigate}/></App>)
 expect(await screen.findByRole('region',{name:'WorkBuddy 2'})).toBeTruthy()
 expect(screen.getByRole('region',{name:'WorkBuddy'})).toBeTruthy()
 for (const source of [first, second]) {
  page.rerender(<App><ModelHub sub={'catalog/source/' + source.id + '/routing'} onNav={navigate}/></App>)
  expect(screen.getByRole('tab', { name: 'pricing.section.connection', selected: true })).toBeTruthy()
  expect(screen.queryByRole('tab', { name: 'pricing.section.routing' })).toBeNull()
 }
})

it('uses only source-owned models in its saved list and pricing, preserving aggregates when a model is removed', async () => {
 const pool = { ...catalog.models[0], id: 'pool', name: 'Pool', aggregate: true, protocol: 'openai-completions', candidates: [...catalog.models[0].candidates, { sourceId: 'upstream', model: 'aggregate-only' }] }
 const fixture = { ...catalog, models: [...catalog.models, pool] }
 const original = vi.mocked(api).getMockImplementation()!
 vi.mocked(api).mockImplementation(async (method, path, body, options) => path === '/agent/model-gateway/catalog' ? { data: method === 'PUT' ? { ...body, revision: 'r2' } : fixture } : path.endsWith('/discover') ? {data:{models:['priced-model']}} : original(method, path, body, options))
 const navigate = vi.fn(), page = mount('catalog/source/upstream', navigate)
 expect(await screen.findByText('priced-model', {selector:'.tt-model-directory-name'})).toBeTruthy()
 expect(screen.queryByRole('checkbox', { name: 'aggregate-only' })).toBeNull()
 expect(screen.queryByLabelText('agent.models.baseUrl')).toBeNull()
 expect(vi.mocked(api).mock.calls.some(([, path]) => path.endsWith('/discover'))).toBe(false)
 page.rerender(<App><ModelHub sub="catalog/source/upstream/prices" onNav={navigate} /></App>)
 await screen.findByRole('button', { name: 'orchestration.editDefault' })
 expect(document.querySelectorAll('.source-pricing-table tbody tr')).toHaveLength(1)
 expect(document.querySelector('.source-pricing-table tbody')?.textContent).not.toContain('aggregate-only')
 page.rerender(<App><ModelHub sub="catalog/source/upstream" onNav={navigate} /></App>)
 fireEvent.click(await screen.findByRole('button', { name:'modelInteraction.manageModels' }))
 fireEvent.click(await screen.findByRole('checkbox', { name: 'priced-model' }))
 fireEvent.click(screen.getByRole('button', { name: 'hub.directory.applyModels' }))
 fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'agent.models.save' }))
 await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({ models: [pool] })))
})


it('renames a native gateway ID without changing its upstream identity or duplicating the old entry', async () => {
 mount('catalog/model/coding')
 await screen.findByLabelText('hub.displayName')
 fireEvent.click(screen.getByText('orchestration.moreSettings', {selector:'summary'}))
 fireEvent.change(screen.getByLabelText('pool.modelId'), {target:{value:'coding-new'}})
 fireEvent.click(screen.getByRole('button',{name:'agent.models.save'}))
 await waitFor(()=>expect(api).toHaveBeenCalledWith('PUT','/agent/model-gateway/catalog',expect.objectContaining({models:[expect.objectContaining({id:'coding-new',aliases:['coding'],candidates:catalog.models[0].candidates})]})))
})

it('preserves a key creation draft across top-level model tabs',async()=>{
 const page=mount('gateway')
 fireEvent.click(await screen.findByRole('tab',{name:'modelInteraction.gateway.access'}))
 fireEvent.click(await screen.findByRole('button',{name:'gatewayWorkspace.newKey'}))
 fireEvent.change(screen.getByLabelText('hub.gateway.keyName'),{target:{value:'My caller'}})
 page.rerender(<App><ModelHub sub="catalog" onNav={()=>{}}/></App>)
 page.rerender(<App><ModelHub sub="gateway" onNav={()=>{}}/></App>)
 fireEvent.click(screen.getByRole('button',{name:'gatewayWorkspace.newKey'}))
 expect((screen.getByLabelText('hub.gateway.keyName') as HTMLInputElement).value).toBe('My caller')
 expect(vi.mocked(api).mock.calls.filter(([method,path])=>method==='GET' && path==='/agent/model-gateway/access-keys')).toHaveLength(1)
})

it('shows saved source models read-only until management is requested and cancels the selection without a write',async()=>{
 const original=vi.mocked(api).getMockImplementation()!
 vi.mocked(api).mockImplementation(async(method,path,body,options)=>path.endsWith('/discover')?{data:{models:['priced-model','available-model']}}:original(method,path,body,options))
 mount('catalog/source/upstream')
 await screen.findByText('priced-model',{selector:'.tt-model-directory-name'})
 const search = screen.getByLabelText('hub.directory.search')
 fireEvent.change(search, { target: { value: 'missing' } })
 expect(screen.queryByText('priced-model',{selector:'.tt-model-directory-name'})).toBeNull()
 fireEvent.change(search, { target: { value: ' coding ' } })
 expect(screen.getByText('priced-model',{selector:'.tt-model-directory-name'})).toBeTruthy()
 fireEvent.change(search,{target:{value:''}})
 expect(vi.mocked(api).mock.calls.some(([,path])=>path.endsWith('/discover'))).toBe(false)
 expect(screen.queryByRole('checkbox')).toBeNull()
 expect(screen.queryByRole('button',{name:'agent.models.save'})).toBeNull()
 fireEvent.click(screen.getByRole('button',{name:'modelInteraction.manageModels'}))
 fireEvent.click(await screen.findByRole('checkbox',{name:'available-model'}))
 expect((screen.getByRole('button',{name:'hub.directory.changeConnection'}) as HTMLButtonElement).disabled).toBe(false)
 fireEvent.click(screen.getByRole('button',{name:'common.cancel'}))
 expect(screen.queryByRole('checkbox')).toBeNull()
 expect(vi.mocked(api).mock.calls.filter(([method])=>method==='PUT')).toHaveLength(0)
})

it('promotes a renamed pending native model without inventing aliases or retaining its draft',async()=>{
 const pending={...catalog.models[0],id:'pending'}
 const original=vi.mocked(api).getMockImplementation()!
 vi.mocked(api).mockImplementation(async(method,path,body,options)=>method==='GET'&&path==='/agent/model-gateway/catalog'?{data:{...catalog,models:[],drafts:[pending]}}:original(method,path,body,options))
 mount('catalog/model/pending')
 await screen.findByLabelText('hub.displayName')
 fireEvent.click(screen.getByText('orchestration.moreSettings',{selector:'summary'}))
 fireEvent.change(screen.getByLabelText('pool.modelId'),{target:{value:'published'}})
 fireEvent.click(screen.getByRole('button',{name:'agent.models.save'}))
 await waitFor(()=>expect(api).toHaveBeenCalledWith('PUT','/agent/model-gateway/catalog',expect.objectContaining({models:[expect.objectContaining({id:'published',aliases:[]})],drafts:[]})))
})

it('adds a separate plugin account from its card and opens the new account authorization', async () => {
 const original = vi.mocked(api).getMockImplementation()!
 const first = { ...catalog.sources[0], id: 'plugin-one', pluginSourceId: 'plugin-one', name: 'WorkBuddy' }
 const second = { ...first, id: 'plugin-two', pluginSourceId: 'plugin-two', name: 'WorkBuddy 2', hasKey: false }
 vi.mocked(api).mockImplementation(async (method, path, body, options) => {
  if (path === '/agent/model-gateway/catalog') return { data: { ...catalog, sources: [first], models: [] } }
  if (path.endsWith('/plugin-two/info')) return { data: { provider: { id: 'plugin-two', name: 'WorkBuddy 2', signedIn: false, methods: [], options: [] }, options: {}, desktopUnavailable: false } }
  if (path === '/agent/model-gateway/plugins/sources') return { data: { sourceId: second.id, catalog: { ...catalog, revision: 'new-r', sources: [first, second], models: [] } } }
  return original(method, path, body, options)
 })
 const navigate = vi.fn(), page = mount('catalog', navigate)
 const card = await screen.findByRole('region', { name: 'WorkBuddy' })
 fireEvent.click(within(card).getByRole('button', { name: 'modelInteraction.addAccountTo' }))
 await waitFor(() => expect(navigate).toHaveBeenCalledWith('capabilities/models/catalog/source/plugin-two/connection'))
 expect(api).toHaveBeenCalledWith('POST', '/agent/model-gateway/plugins/sources', { sourceId: 'plugin-one', revision: catalog.revision })
 page.rerender(<App><ModelHub sub="catalog/source/plugin-two/connection" onNav={navigate} /></App>)
 const summary = await screen.findByText('modelInteraction.authorization', { selector: 'summary' })
 expect((summary.parentElement as HTMLDetailsElement).open).toBe(true)
 expect(vi.mocked(api).mock.calls.some(([method]) => method === 'PUT')).toBe(false)
})

it('shows model filters above collapsed authorization and discards the old directory when a filter changes', async () => {
 const original = vi.mocked(api).getMockImplementation()!
 const source = { ...catalog.sources[0], pluginSourceId: 'workbuddy', name: 'WorkBuddy', authMode: 'plugin' }
 const sourcePath = '/agent/model-gateway/plugins/sources/workbuddy'
 const optionRows = [
  { key: 'free_only', label: 'Free models only', descriptions: { en: 'Only list free WorkBuddy models.' }, filtersModels: true },
  { key: 'other', label: 'Other account option' },
 ]
 let options = { free_only: true, other: true }
 vi.mocked(api).mockImplementation(async (method, path, body, request) => {
  if (path === '/agent/model-gateway/catalog') return { data: { ...catalog, sources: [source], models: [] } }
  if (path === sourcePath + '/info') return { data: {
   provider: { id: 'workbuddy', name: 'WorkBuddy', signedIn: true, methods: [], options: optionRows },
   options: { ...options },
  } }
  if (path === sourcePath + '/options') {
   options = body.options
   return { data: { ok: true } }
  }
  if (path.endsWith('/discover')) return { data: { models: options.free_only ? ['hy4flash-free'] : ['auto', 'hy4flash-free'] } }
  return original(method, path, body, request)
 })
 mount('catalog/source/upstream')
 const filter = await screen.findByRole<HTMLInputElement>('checkbox', { name: 'Free models only' })
 expect(filter.checked).toBe(true)
 expect(filter.closest('details')).toBeNull()
 const authorization = screen.getByText('modelInteraction.authorization').parentElement as HTMLDetailsElement
 expect(authorization.open).toBe(false)
 expect(authorization.textContent).toContain('Other account option')
 expect(document.getElementById(filter.getAttribute('aria-describedby')!)).toHaveProperty('textContent', 'Only list free WorkBuddy models.')
 fireEvent.click(screen.getByRole('button', { name: 'modelInteraction.manageModels' }))
 await screen.findByRole('checkbox', { name: 'hy4flash-free' })
 expect(screen.queryByRole('checkbox', { name: 'auto' })).toBeNull()

 fireEvent.click(filter)
 await waitFor(() => expect(filter.checked).toBe(false))
 expect(api).toHaveBeenCalledWith('POST', sourcePath + '/options', { options: { free_only: false, other: true } })
 expect(screen.queryByRole('checkbox', { name: 'hy4flash-free' })).toBeNull()
 expect(screen.getByText('hub.plugin.modelFilterChanged')).toBeTruthy()
 fireEvent.click(screen.getByRole('button', { name: 'hub.directory.updateModels' }))
 await screen.findByRole('checkbox', { name: 'auto' })
 expect(screen.queryByText('hub.plugin.modelFilterChanged')).toBeNull()
})

it('changes a model display name while preserving its call ID and upstream identity', async () => {
 mount('catalog/model/coding')
 fireEvent.change(await screen.findByLabelText('hub.displayName'), {target:{value:'Office model'}})
 fireEvent.click(screen.getByRole('button', {name:'agent.models.save'}))
 await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-gateway/catalog', expect.objectContaining({models:[expect.objectContaining({id:'coding',name:'Office model',aliases:[],candidates:catalog.models[0].candidates})]})))
})

it('keeps model source configuration separate from gateway consumers even when usage exists', async () => {
 const original = vi.mocked(api).getMockImplementation()!
 vi.mocked(api).mockImplementation(async (method,path,body,options) => path === '/agent/model-gateway/catalog' ? {data:{...catalog,uses:{coding:['roami','claude']}}} : original(method,path,body,options))
 mount('catalog')
 await screen.findByRole('region', {name:'Saved source'})
 expect(screen.queryByText('hub.consumers')).toBeNull()
 expect(document.querySelector('.tt-model-hub-consumers')).toBeNull()
})
