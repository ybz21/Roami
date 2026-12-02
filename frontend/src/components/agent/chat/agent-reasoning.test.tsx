// @vitest-environment jsdom
import { act, fireEvent, render, renderHook, screen, cleanup, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import AgentComposerPlus from './AgentComposerPlus'
import { useAgentModels } from './useAgentModels'
import { api } from '../../../api'
import { clearAgentDataCache } from '../workspace/agent-data-cache'
import { MODEL_CATALOG_CHANGED } from '../../capabilities/models/model-hub-api'

const layout = vi.hoisted(() => ({ phone: false }))
vi.mock('../../../layout', () => ({ useLayout: () => layout }))
vi.mock('../../MobileSubPage', () => ({ default: ({ title, children, onBack, action }: any) => <section aria-label={title}><button onClick={onBack}>common.back</button>{action && <button onClick={action.onClick}>{action.label}</button>}{children}</section> }))
vi.mock('../../../api', () => ({ api: vi.fn() }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string, values?: { model?: string }) => key === 'modelIdentity.callId' ? `Model ID: ${values?.model}` : key }) }))
vi.mock('antd', async () => { const { forwardRef } = await import('react'); return { Modal: ({ open, children, title }: any) => open ? <div role="dialog">{title}{children}</div> : null, Input: forwardRef(({ prefix: _prefix, allowClear: _clear, ...props }: any, ref: any) => <input ref={ref} {...props} />), Spin: () => null } })
afterEach(() => { cleanup(); clearAgentDataCache(); layout.phone = false; vi.resetAllMocks() })
const role = { model: 'glm-5.3-flash', baseUrl: '', keyConfigured: true, images: false, reasoningEffort: 'low', reasoningEfforts: ['low', 'high', 'max'], reasoningSupport: 'supported' as const }
function Composer({ onSkill }: { onSkill?: (name: string) => void }) {
  const models = useAgentModels(null)
  return <div className="agent-compose-card"><AgentComposerPlus models={models} disabled={false} canCompact modelTrigger={!onSkill} onSkill={onSkill} onFiles={vi.fn()} onCompact={vi.fn()} onCommands={vi.fn()} /></div>
}
function configure() {
  let selected = { ...role, reasoningEffort: 'low' as string | null }
  vi.mocked(api).mockImplementation(async (method, path, data) => {
    if (path === '/agent/models') return { data: { models: [role.model, 'gpt-6.1-sol'], reasoningEfforts: { 'gpt-6.1-sol': ['low', 'medium', 'high'] } } }
    if (method === 'PUT') selected = { ...selected, model: data.main.model, reasoningEffort: data.main.reasoningEffort, reasoningEfforts: data.main.model === 'gpt-6.1-sol' ? ['low', 'medium', 'high'] : role.reasoningEfforts }
    return { data: { main: selected, worker: role } }
  })
}
it('switches models in one tap, resets effort atomically, and picks effort separately', async () => {
  configure(); render(<Composer />)
  await screen.findByText('agent.reasoning.low')
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  fireEvent.click(await screen.findByRole('option', { name: 'gpt-6.1-sol' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(api).toHaveBeenCalledWith('PUT', '/agent/model-settings', { main: { model: 'gpt-6.1-sol', reasoningEffort: null } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.reasoning.picker' }))
  expect(screen.getByRole('menuitemradio', { name: 'agent.reasoning.default' }).getAttribute('aria-checked')).toBe('true')
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'agent.reasoning.medium' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(api).toHaveBeenCalledWith('PUT', '/agent/model-settings', { main: { model: 'gpt-6.1-sol', reasoningEffort: 'medium' } })
  expect(screen.getByText('agent.reasoning.medium')).toBeTruthy()
  expect(vi.mocked(api).mock.calls.filter(([method]) => method === 'PUT')).toHaveLength(2)
})

it('closing model search or choosing the current model makes no write', async () => {
  configure(); render(<Composer />); await screen.findByText('agent.reasoning.low')
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  await screen.findByRole('option', { name: 'gpt-6.1-sol' })
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'custom/model-name' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.close' }))
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  fireEvent.click(await screen.findByRole('option', { name: role.model }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(vi.mocked(api).mock.calls.filter(([method]) => method === 'PUT')).toHaveLength(0)
})

it('keeps the confirmed effort when saving fails and retries the same choice', async () => {
  configure(); const modelApi = vi.mocked(api).getMockImplementation()!; let reject = true
  vi.mocked(api).mockImplementation((method, path, ...rest) => {
    if (method === 'PUT' && reject) return Promise.reject({ apiError: { code: 'MODEL_CONFIGURATION_BUSY' } })
    return modelApi(method, path, ...rest)
  })
  render(<Composer />); await screen.findByText('agent.reasoning.low')
  fireEvent.click(screen.getByRole('button', { name: 'agent.reasoning.picker' }))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'agent.reasoning.high' }))
  await screen.findByRole('alert')
  expect(screen.getByRole('menuitemradio', { name: 'agent.reasoning.low' }).getAttribute('aria-checked')).toBe('true')
  expect(screen.getByRole('menuitemradio', { name: 'agent.reasoning.high' }).getAttribute('aria-checked')).toBe('false')
  reject = false; fireEvent.click(screen.getByRole('button', { name: 'agent.retry' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(screen.getByText('agent.reasoning.high')).toBeTruthy()
  const writes = vi.mocked(api).mock.calls.filter(([method]) => method === 'PUT')
  expect(writes).toHaveLength(2); expect(writes[0]).toEqual(writes[1])
})

it('writes once on rapid taps and can close while that selection saves', async () => {
  configure(); const modelApi = vi.mocked(api).getMockImplementation()!
  let finish!: () => void
  const pending = new Promise<void>(resolve => { finish = resolve })
  vi.mocked(api).mockImplementation(async (method, path, ...rest) => { if (method === 'PUT') await pending; return modelApi(method, path, ...rest) })
  render(<Composer />); await screen.findByText('agent.reasoning.low')
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  const option = await screen.findByRole('option', { name: 'gpt-6.1-sol' })
  fireEvent.click(option); fireEvent.click(option)
  expect(vi.mocked(api).mock.calls.filter(([method]) => method === 'PUT')).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'common.close' }))
  await act(async () => { finish(); await pending })
  await waitFor(() => expect(screen.getByRole('button', { name: 'agent.models.trigger' }).textContent).toContain('gpt-6.1-sol'))
})

it('opens a full mobile model page, pins the current model, and returns without saving', async () => {
  layout.phone = true; configure(); render(<Composer />)
  await screen.findByText('agent.reasoning.low')
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  await screen.findByRole('option', { name: 'gpt-6.1-sol' })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.getAllByRole('option')[0].getAttribute('aria-selected')).toBe('true')
  fireEvent.click(screen.getByRole('button', { name: 'common.back' }))
  expect(screen.queryByRole('option')).toBeNull()
  expect(vi.mocked(api).mock.calls.filter(([method]) => method === 'PUT')).toHaveLength(0)
})

it('ignores stale saves and lists after switching away from a node and back', async () => {
  let finishSave!: (value: any) => void, finishLoad!: (value: any) => void
  const save = new Promise<any>(resolve => { finishSave = resolve }), load = new Promise<any>(resolve => { finishLoad = resolve })
  vi.mocked(api).mockImplementation(async (method, path) => method === 'PUT' ? save : path === '/agent/models' ? load : { data: { main: role, worker: role } })
  const view = renderHook(({ node }) => useAgentModels(node), { initialProps: { node: 'A' } })
  await waitFor(() => expect(view.result.current.settings?.main.model).toBe(role.model))
  let saved!: Promise<boolean>
  act(() => { saved = view.result.current.apply('stale-model', 'high'); void view.result.current.load() })
  view.rerender({ node: 'B' }); view.rerender({ node: 'A' })
  await act(async () => { finishSave({ data: { main: { ...role, model: 'stale-model' }, worker: role } }); finishLoad({ data: { models: ['stale-model'] } }); await save; await load })
  expect(await saved).toBe(false)
  await waitFor(() => expect(view.result.current.settings?.main.model).toBe(role.model))
  expect(view.result.current.models).not.toContain('stale-model')
})

it('lists only enabled installed skills and selects into the draft without executing', async () => {
  const pick = vi.fn(); configure()
  const modelApi = vi.mocked(api).getMockImplementation()!
  vi.mocked(api).mockImplementation((method, path, ...rest) => path === '/agent/capability-settings' ? Promise.resolve({ data: { skills: [{ name: 'installed', enabled: true, description: 'An installed workflow' }, { name: 'disabled', enabled: false }] } }) : modelApi(method, path, ...rest))
  render(<Composer onSkill={pick} />)
  fireEvent.click(screen.getByRole('button', { expanded: false }))
  fireEvent.click(await screen.findByRole('menuitem', { name: /installed/ }))
  expect(screen.queryByRole('menuitem', { name: /disabled/ })).toBeNull()
  expect(pick).toHaveBeenCalledWith('installed')
  expect(vi.mocked(api).mock.calls.every(([method]) => method === 'GET')).toBe(true)
})

it('loads context only inside the plus menu and closes that menu before opening details', async () => {
  vi.mocked(api).mockResolvedValue({ data: { estimatedTokens: 12400, contextWindow: 128000 } })
  const open = vi.fn(), models = { settings: { main: role, worker: role }, efforts: {}, models: [], load: vi.fn() } as any
  render(<div className="agent-compose-card"><AgentComposerPlus models={models} disabled={false} canCompact onFiles={vi.fn()} onCompact={vi.fn()} onCommands={vi.fn()} onContext={open} contextUsage={{ cid: 'main', model: role.model, revision: 'one', active: false }} /></div>)
  expect(vi.mocked(api).mock.calls.some(call => call[1].endsWith('/context'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'agent.composer.more' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'agent.contextMeter.known' }))
  expect(open).toHaveBeenCalledOnce()
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('ignores settings reads started before a new selection while that selection saves', async () => {
  let finishRead!: (value: any) => void, finishSave!: () => void, hold = false
  const older = new Promise<any>(resolve => { finishRead = resolve }), saving = new Promise<void>(resolve => { finishSave = resolve })
  let selected = role
  vi.mocked(api).mockImplementation(async (method) => {
    if (method === 'PUT') { await saving; selected = { ...role, model: 'new-model' }; return { data: { main: selected, worker: role } } }
    if (hold) { hold = false; return older }
    return { data: { main: selected, worker: role } }
  })
  const view = renderHook(() => useAgentModels(null))
  await waitFor(() => expect(view.result.current.settings?.main.model).toBe(role.model))
  hold = true
  act(() => { window.dispatchEvent(new Event('roami:agent-model-settings-changed')) })
  let saved!: Promise<boolean>
  act(() => { saved = view.result.current.apply('new-model', 'default') })
  await act(async () => { finishRead({ data: { main: { ...role, model: 'stale-read' }, worker: role } }); await older })
  expect(view.result.current.settings?.main.model).toBe(role.model)
  await act(async () => { finishSave(); await saved })
  expect(view.result.current.settings?.main.model).toBe('new-model')
})

it('retries the settings read when the initial settings request failed', async () => {
  let fail = true
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/agent/models') return { data: { models: [role.model] } }
    if (fail) throw new Error('offline')
    return { data: { main: role, worker: role } }
  })
  const view = renderHook(() => useAgentModels(null))
  await waitFor(() => expect(view.result.current.error).toBeTruthy())
  fail = false
  await act(async () => { await view.result.current.load() })
  await waitFor(() => expect(view.result.current.settings?.main.model).toBe(role.model))
  expect(view.result.current.error).toBeNull()
})

it('loads and updates the worker defaults without writing the main model', async () => {
  const worker = { ...role, model: 'worker-model' }
  vi.mocked(api).mockImplementation(async (method, path, data) => {
    if (path === '/agent/models?role=worker') return { data: { models: ['worker-model', 'worker-new'] } }
    return { data: { main: role, worker: method === 'PUT' ? { ...worker, ...data.worker } : worker } }
  })
  const view = renderHook(() => useAgentModels(null, 'worker'))
  await waitFor(() => expect(view.result.current.settings?.worker.model).toBe('worker-model'))
  await act(async () => { await view.result.current.load() })
  expect(api).toHaveBeenCalledWith('GET', '/agent/models?role=worker')
  await act(async () => { await view.result.current.apply('worker-new', 'high') })
  expect(api).toHaveBeenCalledWith('PUT', '/agent/model-settings', { worker: { model: 'worker-new', reasoningEffort: 'high' } })
  expect(view.result.current.settings?.main.model).toBe(role.model)
})

it('offers only the confirmed low/medium/high subset and keeps max as Custom without writing', async () => {
  vi.mocked(api).mockResolvedValue({ data: { main: { ...role, reasoningEffort: 'max' }, worker: role } })
  render(<Composer />)
  await screen.findByText('agent.reasoning.custom')
  fireEvent.click(screen.getByRole('button', { name: 'agent.reasoning.picker' }))
  expect(screen.getAllByRole('menuitemradio').map(button => button.getAttribute('aria-label'))).toEqual(['agent.reasoning.default', 'agent.reasoning.low', 'agent.reasoning.high'])
  expect(screen.getAllByRole('menuitemradio').every(button => button.getAttribute('aria-checked') === 'false')).toBe(true)
  expect(screen.getByText('agent.reasoning.customCurrent')).toBeTruthy()
  expect(screen.queryByText('composer.mainModelHint')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'common.close' }))
  expect(vi.mocked(api).mock.calls.every(([method]) => method === 'GET')).toBe(true)
})

it.each([undefined, 'unknown'] as const)('does not advertise the generic list when support is %s', async support => {
  vi.mocked(api).mockResolvedValue({ data: { main: { ...role, reasoningSupport: support, reasoningEfforts: ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] }, worker: role } })
  render(<Composer />)
  await screen.findByText('agent.reasoning.low')
  fireEvent.click(screen.getByRole('button', { name: 'agent.reasoning.picker' }))
  expect(screen.getAllByRole('menuitemradio')).toHaveLength(1)
  expect(screen.getByText('agent.reasoning.unknown')).toBeTruthy()
  expect(screen.getByRole('menuitemradio').getAttribute('aria-checked')).toBe('false')
  expect(vi.mocked(api).mock.calls.every(([method]) => method === 'GET')).toBe(true)
})

it('hides the effort trigger for a model explicitly without reasoning support', async () => {
  vi.mocked(api).mockResolvedValue({ data: { main: { ...role, reasoningEffort: null, reasoningSupport: 'unsupported', reasoningEfforts: [] }, worker: role } })
  render(<Composer />)
  await waitFor(() => expect(screen.getByRole('button', { name: 'agent.models.trigger' }).textContent).toContain(role.model))
  expect(screen.queryByRole('button', { name: 'agent.reasoning.picker' })).toBeNull()
})


it.each([false, true])('shows and searches gateway names while saving stable model IDs (phone=%s)', async phone => {
  layout.phone = phone
  const current = '20345b7f-81a6-4612-8ad1-7545cfd73151', next = '38714c13-ca2f-4b57-8a83-52e3b9e7c9a6'
  let selected = { ...role, model: current, baseUrl: 'http://127.0.0.1:19999/v1' }
  let nextName = 'k3.1-pro-highspeed'
  vi.mocked(api).mockImplementation(async (method, path, data) => {
    if (path === '/agent/model-gateway/catalog') return { data: { baseUrl: 'http://127.0.0.1:19999', models: [{ id: current, name: 'k3.1-pro', protocol: 'openai-completions' }, { id: next, name: nextName, protocol: 'openai-completions' }] } }
    if (path === '/agent/models') return { data: { models: [current, next] } }
    if (method === 'PUT') selected = { ...selected, model: data.main.model }
    return { data: { main: selected, worker: role } }
  })
  render(<Composer />)
  await screen.findByText('k3.1-pro')
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  const search = await screen.findByRole('textbox', { name: 'agent.models.search' })
  fireEvent.change(search, { target: { value: 'highspeed' } })
  fireEvent.click(await screen.findByRole('option', { name: 'k3.1-pro-highspeed' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('PUT', '/agent/model-settings', { main: { model: next, reasoningEffort: null } }))
  await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
  await screen.findByText('k3.1-pro-highspeed')
  nextName = 'Kimi Pro Fast'
  act(() => window.dispatchEvent(new Event(MODEL_CATALOG_CHANGED)))
  await screen.findByText('Kimi Pro Fast')
})

it('does not use a local gateway label for a matching ID at a different provider', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/agent/model-gateway/catalog') return { data: { baseUrl: 'http://127.0.0.1:19999', models: [{ id: 'same-id', name: 'local-model' }] } }
    return { data: { main: { ...role, model: 'same-id', baseUrl: 'https://provider.example/v1' }, worker: role } }
  })
  render(<Composer />)
  await screen.findByText('same-id')
  await waitFor(() => expect(api).toHaveBeenCalledWith('GET', '/agent/model-gateway/catalog', undefined, expect.anything()))
  expect(screen.queryByText('local-model')).toBeNull()
})

it('keeps model selection usable when the optional gateway names cannot be read', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/agent/model-gateway/catalog') throw new Error('catalog unavailable')
    if (path === '/agent/models') return { data: { models: ['provider-model'] } }
    return { data: { main: { ...role, model: 'provider-model', baseUrl: 'https://provider.example/v1' }, worker: role } }
  })
  render(<Composer />)
  await screen.findByText('provider-model')
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  expect((await screen.findByRole('option', { name: 'provider-model' })).getAttribute('aria-description')).toBe('agent.models.kind.unknown')
  expect(screen.queryByRole('alert')).toBeNull()
})

it.each([false, true])('finds and selects WorkBuddy from a direct provider on mobile=%s', async phone => {
  layout.phone = phone
  const baseUrl = 'https://provider.example/v1', gatewayUrl = 'http://127.0.0.1:19999'
  let selected = { ...role, baseUrl }
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (path === '/agent/model-gateway/catalog/roles') {
      selected = { ...selected, model: 'workbuddy-hy4', baseUrl: gatewayUrl + '/v1' }
      return { data: {} }
    }
    if (path === '/agent/model-gateway/catalog') return { data: { revision: 'catalog-revision', baseUrl: gatewayUrl,
      sources: [{ id: 'direct', sourceKey: 'direct', baseUrl }, { id: 'workbuddy', sourceKey: 'workbuddy' }], models: [
        { id: 'direct-glm', name: role.model, strategy: 'fixed', protocol: 'openai-completions', candidates: [{ sourceId: 'direct', model: role.model }] },
        { id: 'workbuddy-hy4', name: 'WorkBuddy Hy4', strategy: 'fixed', protocol: 'openai-completions', candidates: [{ sourceId: 'workbuddy', model: 'hy4-preview-f' }] },
      ] } }
    if (path === '/agent/models') return { data: { models: [role.model] } }
    return { data: { main: selected, worker: role } }
  })
  render(<Composer />)
  await screen.findByText('agent.reasoning.low')
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  await screen.findByRole('option', { name: 'workbuddy/hy4-preview-f' })
  await waitFor(() => expect(screen.getAllByRole('option', { name: 'direct/' + role.model })).toHaveLength(1))
  fireEvent.change(screen.getByRole('textbox', { name: 'agent.models.search' }), { target: { value: 'hy' } })
  fireEvent.click(screen.getByRole('option', { name: 'workbuddy/hy4-preview-f' }))
  await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
  expect(api).toHaveBeenCalledWith('POST', '/agent/model-gateway/catalog/roles', { role: 'main', model: 'workbuddy-hy4', revision: 'catalog-revision' })
  expect(vi.mocked(api).mock.calls.some(([method]) => method === 'PUT')).toBe(false)
  expect(screen.getByRole('button', { name: 'agent.models.trigger' }).textContent).toContain('workbuddy/hy4-preview-f')
})

it('keeps the old selection after a failed gateway binding and retries the worker role', async () => {
  const catalog = { revision: 'revision', baseUrl: 'http://127.0.0.1:19999', models: [{ id: 'hy', name: 'WorkBuddy Hy4', protocol: 'openai-completions' }] }
  let fail = true
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (path === '/agent/model-gateway/catalog') return { data: catalog }
    if (method === 'POST') {
      if (fail) { catalog.revision = 'next-revision'; throw { apiError: { code: 'MODEL_CONFIGURATION_BUSY' } } }
      return { data: {} }
    }
    return { data: { main: role, worker: role } }
  })
  const view = renderHook(() => useAgentModels(null, 'worker'))
  await waitFor(() => expect(view.result.current.models).toContain('gateway:hy'))
  await act(async () => { expect(await view.result.current.apply('gateway:hy', 'default')).toBe(false) })
  expect(view.result.current.settings?.worker.model).toBe(role.model)
  fail = false
  await act(async () => { expect(await view.result.current.apply('gateway:hy', 'default')).toBe(true) })
  const writes = vi.mocked(api).mock.calls.filter(([method]) => method === 'POST')
  expect(writes).toHaveLength(2)
  expect(writes[0]).toEqual(['POST', '/agent/model-gateway/catalog/roles', { role: 'worker', model: 'hy', revision: 'revision' }])
  expect(writes[1]).toEqual(['POST', '/agent/model-gateway/catalog/roles', { role: 'worker', model: 'hy', revision: 'next-revision' }])
})

it('reads native and aggregate kinds dynamically without changing the selected model', async () => {
  let aggregate = false
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/agent/model-gateway/catalog') return { data: { revision: aggregate ? 'next' : 'initial', baseUrl: 'http://127.0.0.1:19999', defaultModel: 'live', models: [{ id: 'live', name: 'Live model', aliases: ['alias'], aggregate, strategy: aggregate ? 'order' : 'fixed', candidates: [] }] } }
    return { data: { main: { ...role, model: 'alias', baseUrl: 'http://127.0.0.1:19999/v1' }, worker: role } }
  })
  const view = renderHook(() => useAgentModels(null))
  await waitFor(() => expect(view.result.current.modelKinds.alias).toBe('native'))
  aggregate = true
  act(() => { window.dispatchEvent(new Event(MODEL_CATALOG_CHANGED)) })
  await waitFor(() => expect(view.result.current.modelKinds.alias).toBe('aggregate'))
  expect(view.result.current.modelKinds['roami-default']).toBe('aggregate')
  expect(view.result.current.settings?.main.model).toBe('alias')
  expect(vi.mocked(api).mock.calls.every(([method]) => method === 'GET')).toBe(true)
})

it('reads a model changed on another client when reopening the list', async () => {
  let current = role.model
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/agent/models') return { data: { models: [role.model, 'remote-model'] } }
    if (path === '/agent/model-gateway/catalog') return { data: { models: [] } }
    return { data: { main: { ...role, model: current }, worker: role } }
  })
  const view = renderHook(() => useAgentModels(null))
  await waitFor(() => expect(view.result.current.settings?.main.model).toBe(role.model))
  current = 'remote-model'
  await act(async () => { await view.result.current.load() })
  await waitFor(() => expect(view.result.current.settings?.main.model).toBe('remote-model'))
  expect(vi.mocked(api).mock.calls.every(([method]) => method === 'GET')).toBe(true)
})

it('finds equal display names by their gateway call IDs and saves the selected route', async () => {
 let selected = { ...role, model: 'route-one', baseUrl: 'http://127.0.0.1:19999/v1' }
 vi.mocked(api).mockImplementation(async (method, path, data) => {
  if (path === '/agent/model-gateway/catalog') return { data: { baseUrl: 'http://127.0.0.1:19999', qualifiedModelIds: { 'route-one': 'source-a/office', 'route-two': 'source-b/office' }, models: ['route-one', 'route-two'].map(id => ({id, name:'Office model', protocol: 'openai-completions', candidates: [{ sourceId: id, model: 'office' }]})) } }
  if (path === '/agent/models') return {data:{models:['route-one','route-two']}}
  if (method === 'PUT') selected = { ...selected, model: data.main.model }
  return {data:{main:selected,worker:role}}
 })
 render(<Composer />)
 await screen.findByText('source-a/office')
 fireEvent.click(screen.getByRole('button', {name:'agent.models.trigger'}))
 const options = await screen.findAllByRole('option', {name: /source-[ab]\/office/})
 expect(options).toHaveLength(2)
 expect(options.map(option => option.getAttribute('aria-label'))).toEqual(['source-a/office', 'source-b/office'])
 fireEvent.change(screen.getByRole('textbox', { name: 'agent.models.search' }), { target: { value: 'source-b/office' } })
 fireEvent.click(screen.getByRole('option', { name: 'source-b/office' }))
 await waitFor(() => expect(api).toHaveBeenCalledWith('PUT','/agent/model-settings',{main:{model:'route-two',reasoningEffort:null}}))
})

it.each(['native', 'roami-default'])('prioritizes gateway aggregates and resolves current route %s without changing it', async currentModel => {
 const models = [
  {id:'native',name:'Native',kind:'single',protocol:'openai-completions',configured:true,enabled:true,pricing:'metered',capabilities:{tools:{support:'supported'}},inputModalities:['text','image'],outputModalities:['text'],candidates:[]},
  {id:'pool',name:'Auto pool',gatewayAlias:'auto-pool',kind:'aggregate',aggregate:true,protocol:'openai-completions',configured:true,enabled:true,freeOnly:true,capabilities:{},candidates:[]},
  {id:'disabled',name:'Disabled',kind:'single',configured:true,enabled:false,capabilities:{},candidates:[]},
 ]
 vi.mocked(api).mockImplementation(async (_method,path) => {
  if(path === '/agent/model-gateway/catalog') return {data:{revision:'r1',defaultModel:'native',baseUrl:'http://127.0.0.1:19999',models}}
  if(path.startsWith('/agent/model-gateway/models?')) return {data:{revision:'r1',models}}
  return {data:{main:{...role,model:currentModel,baseUrl:'http://127.0.0.1:19999/v1'},worker:role}}
 })
 render(<Composer />)
 await screen.findByText('Native')
 fireEvent.click(screen.getByRole('button',{name:'agent.models.trigger'}))
 await waitFor(()=>expect(screen.getByText('gatewayOptions.price.metered')).toBeTruthy())
 expect(screen.getAllByRole('option').map(row=>row.getAttribute('aria-label'))).toEqual(['Auto pool','Native'])
 expect(screen.getByText(/directory.inputs.*directory.modality.text.*directory.modality.image/)).toBeTruthy()
 expect(screen.getByText('modelSelection.capability.tools')).toBeTruthy()
 expect(vi.mocked(api).mock.calls.some(([,path])=>path==='/agent/models')).toBe(false)
 fireEvent.click(screen.getByRole('option', {name:'Native'}))
 await waitFor(()=>expect(screen.queryByRole('option', {name:'Native'})).toBeNull())
 expect(vi.mocked(api).mock.calls.some(([method])=>method!=='GET')).toBe(false)
})

it('puts aggregates first and uses gateway input/output evidence without changing the selection', async () => {
  const baseUrl = 'http://127.0.0.1:19999'
  const fixed = { id: 'vision', name: 'Vision', aggregate: false, protocol: 'openai-completions', candidates: [{ sourceId: 'source', model: 'upstream-vision' }] }
  const pool = { id: 'pool', name: 'Auto', gatewayAlias: 'auto-pool', aggregate: true, protocol: 'openai-completions', candidates: [{ sourceId: '@group', model: 'vision' }] }
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/agent/model-gateway/catalog') return { data: { revision: 'live', baseUrl, sources: [{ id: 'source', sourceKey: 'source' }], models: [fixed, pool] } }
    if (path.startsWith('/agent/model-gateway/models?')) return { data: { revision: 'live', refreshFailures: [], models: [
      { ...pool, configured: true, enabled: true, kind: 'aggregate', capabilities: {} },
      { ...fixed, configured: true, enabled: true, kind: 'single', inputModalities: ['text', 'image'], outputModalities: ['text'], capabilities: { tools: { support: 'supported', evidence: 'advertised' } } },
    ] } }
    if (path === '/agent/models') return { data: { models: ['vision', 'pool'] } }
    return { data: { main: { ...role, model: 'vision', baseUrl: baseUrl + '/v1' }, worker: role } }
  })
  render(<Composer />)
  await screen.findByText('source/upstream-vision')
  fireEvent.click(screen.getByRole('button', { name: 'agent.models.trigger' }))
  await waitFor(() => expect(screen.getByRole('option', { name: 'source/upstream-vision' }).textContent).toContain('directory.modality.image'))
  expect(screen.getAllByRole('option').map(row => row.getAttribute('aria-label'))).toEqual(['Auto', 'source/upstream-vision'])
  const poolOption = screen.getByRole('option', { name: 'Auto' })
  expect(poolOption.textContent).toContain('gatewayOptions.byMember')
  expect(poolOption.textContent).not.toContain('auto-pool')
  expect(screen.getByRole('option', { name: 'source/upstream-vision' }).getAttribute('aria-selected')).toBe('true')
  expect(vi.mocked(api).mock.calls.every(([method]) => method === 'GET')).toBe(true)
})
