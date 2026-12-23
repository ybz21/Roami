// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode, TextareaHTMLAttributes } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { NewSwarmV2Modal } from './NewSwarmV2Modal'
import SwarmBuilderWorkspace from './SwarmBuilderWorkspace'
import SwarmV2Workspace from './SwarmV2Workspace'
import type { SwarmV2Snapshot } from './swarm-api'

const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  openEventStream: vi.fn(),
  phone: false,
  gatewayModels: [
    {
      id: 'gw-claude',
      name: 'Claude Opus 4.6',
      gatewayModelId: 'roami/opus-4.6',
      configured: true,
      enabled: true,
      protocol: 'anthropic-messages',
    },
    {
      id: 'gw-codex',
      name: 'GPT-5.4',
      gatewayModelId: 'roami/gpt-5.4',
      configured: true,
      enabled: true,
      protocol: 'openai-responses',
    },
    {
      id: 'gw-gemini',
      name: 'Gemini 3 Pro',
      gatewayModelId: 'roami/gemini-3-pro',
      configured: true,
      enabled: true,
      protocol: 'openai-completions',
    },
  ],
}))

vi.mock('../sessions/DirPicker', () => ({ DirPicker: () => null }))

vi.mock('../files/FileBrowser', () => ({
  default: ({ dir, openRequest }: { dir?: string; openRequest?: { path: string; nonce: number } }) => (
    <div data-testid="file-browser" data-dir={dir || ''} data-open-path={openRequest?.path || ''} />
  ),
}))

vi.mock('../chat/ExecutorSessionChat', () => ({
  default: ({ sessionId, executor }: { sessionId: string; executor: string }) => (
    <div data-testid="executor-session-chat" data-session={sessionId} data-executor={executor} />
  ),
}))

vi.mock('./studio/studio-scene', () => ({
  createStudio: () => ({
    update: vi.fn(),
    select: vi.fn(),
    highlight: vi.fn(),
    motion: vi.fn(),
    dispose: vi.fn(),
  }),
}))

vi.mock('../../i18n', () => ({
  useI18n: () => ({
    locale: 'zh-CN',
    t: (key: string, vars?: Record<string, string | number>) => {
      if (!vars) return key
      return Object.entries(vars).reduce((acc, [k, v]) => `${acc} ${k}=${v}`, key)
    },
  }),
}))

vi.mock('../../layout', () => ({
  useLayout: () => ({
    size: mocks.phone ? 'compact' : 'large',
    phone: mocks.phone,
    desktop: !mocks.phone,
    landscape: false,
    coarse: mocks.phone,
    keyboard: 0,
    reducedMotion: false,
  }),
}))

vi.mock('../../api', () => ({
  api: mocks.api,
  upload: vi.fn(),
  makeClipboardImageFile: (file: File) => file,
  openEventStream: mocks.openEventStream,
}))

vi.mock('../cluster/node-url', () => ({
  nodeApi: (path: string) => `/api${path}`,
  nodePath: (path: string) => path,
  useCurrentNodeId: () => null,
}))

vi.mock('../../agent-registry', () => ({
  useRegisteredAgents: () => [
    { kind: 'claude', displayName: 'Claude Code', interactive: true, managed: true },
    { kind: 'codex', displayName: 'Codex', interactive: true, managed: true },
    { kind: 'mcode', displayName: 'MiniMax Code', interactive: true, managed: true },
    { kind: 'opencode', displayName: 'OpenCode', interactive: true, managed: true },
    { kind: 'pi', displayName: 'Pi', interactive: true, managed: true },
    { kind: 'antigravity', displayName: 'Antigravity', interactive: true, managed: true },
  ],
  agentDefinition: () => undefined,
}))

vi.mock('../agent/workspace/useAgentData', () => ({
  useAgentData: (path: string | null) => ({
    value: path === '/agent/model-gateway/catalog'
      ? null
      : path?.startsWith('/agent/model-gateway/models')
        ? { revision: 'rev-1', models: mocks.gatewayModels }
        : undefined,
    loading: false,
    failed: false,
    refresh: vi.fn(),
  }),
}))

vi.mock('antd', () => {
  type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
    htmlType?: 'button' | 'submit' | 'reset'
    loading?: boolean
    icon?: ReactNode
  }
  const Button = ({ children, htmlType, loading, icon, ...rest }: ButtonProps) => (
    <button type={htmlType || 'button'} data-loading={loading ? '1' : undefined} {...rest}>
      {icon}
      {children}
    </button>
  )

  const TextArea = (props: TextareaHTMLAttributes<HTMLTextAreaElement>) => <textarea {...props} />
  const InputBase = (props: InputHTMLAttributes<HTMLInputElement>) => <input {...props} />
  const Input = Object.assign(InputBase, { TextArea })

  type SelectOption = { value: string; label: ReactNode }
  const Select = ({
    id,
    value,
    onChange,
    options = [],
    disabled,
    'aria-label': ariaLabel,
  }: {
    id?: string
    value?: string
    onChange?: (val: string) => void
    options?: SelectOption[]
    disabled?: boolean
    'aria-label'?: string
  }) => (
    <select
      id={id}
      aria-label={ariaLabel}
      value={value ?? ''}
      disabled={disabled}
      onChange={e => onChange?.(e.target.value)}
    >
      {options.map(opt => (
        <option key={opt.value} value={opt.value}>
          {typeof opt.label === 'string' ? opt.label : opt.value}
        </option>
      ))}
    </select>
  )

  const Switch = ({
    id,
    checked,
    disabled,
    onChange,
  }: {
    id?: string
    checked?: boolean
    disabled?: boolean
    onChange?: (val: boolean) => void
  }) => (
    <input
      id={id}
      type="checkbox"
      checked={Boolean(checked)}
      disabled={disabled}
      onChange={e => onChange?.(e.target.checked)}
    />
  )

  const Dropdown = ({ children }: { children?: ReactNode }) => <>{children}</>

  const Modal = Object.assign(
    ({ open, title, children }: { open?: boolean; title?: ReactNode; children?: ReactNode }) =>
      open ? (
        <div role="dialog" aria-label={typeof title === 'string' ? title : 'dialog'}>
          {children}
        </div>
      ) : null,
    { confirm: vi.fn() },
  )

  const Spin = () => <span role="progressbar">loading</span>
  const message = { info: vi.fn(), error: vi.fn(), success: vi.fn(), warning: vi.fn() }

  const App = {
    useApp: () => ({
      message,
    }),
  }

  return { App, Button, Dropdown, Input, Select, Switch, Modal, Spin, message }
})

function makeSnapshot(overrides?: Partial<SwarmV2Snapshot>): SwarmV2Snapshot {
  return {
    swarm: {
      id: 'sw-builder-1',
      name: 'Release Squad',
      projectId: 'proj-1',
      projectDir: '/repo/demo',
      paused: false,
      archived: false,
      createdMs: 1000,
      updatedMs: 2000,
    },
    members: [
      {
        id: 'm-main',
        name: 'Main',
        role: 'main',
        mission: 'Coordinate team',
        missionVersion: 1,
        executor: 'claude',
        model: 'roami/opus-4.6',
        sessionId: 'sess-main-1',
        paused: false,
        retired: false,
        lastError: '',
        state: 'idle',
        createdMs: 1000,
        updatedMs: 2000,
      },
      {
        id: 'm-qa',
        name: 'QA',
        role: 'member',
        mission: 'Verify regressions and edge cases',
        missionVersion: 1,
        executor: 'codex',
        model: 'roami/gpt-5.4',
        sessionId: 'sess-qa-1',
        paused: false,
        retired: false,
        lastError: '',
        state: 'working',
        createdMs: 1500,
        updatedMs: 2000,
      },
    ],
    tasks: [
      {
        id: 't-1',
        title: 'Write regression tests',
        description: 'Cover launchpad and live preview',
        assigneeMemberId: 'm-qa',
        status: 'doing',
        needHuman: false,
        version: 1,
        createdBy: 'main',
        createdMs: 1600,
        updatedMs: 2000,
      },
    ],
    artifacts: [],
    crons: [
      {
        id: 'c-1',
        name: 'Morning sync',
        targetMemberId: 'm-main',
        schedule: '0 10 * * *',
        timezone: 'Asia/Shanghai',
        runAtMs: 0,
        prompt: 'Check daily progress',
        deliveryMode: 'direct',
        enabled: true,
        lastRunMs: 0,
        nextRunMs: 0,
        createdBy: 'main',
        createdMs: 1700,
      },
    ],
    messages: [],
    messagesLoaded: true,
    ...overrides,
  }
}

function makeNeverEndingStream(): Response {
  const stream = new ReadableStream<Uint8Array>({
    start() {
      // Keep open until aborted
    },
  })
  return new Response(stream, {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })
}

beforeEach(() => {
  mocks.phone = false
  mocks.api.mockReset()
  mocks.openEventStream.mockReset()
  mocks.openEventStream.mockResolvedValue(makeNeverEndingStream())
  window.matchMedia = vi.fn().mockReturnValue({
    matches: false,
    addListener() {},
    removeListener() {},
  })
})

afterEach(() => {
  cleanup()
})

describe('NewSwarmV2Modal executor-linked model selector', () => {
  it('filters models by selected executor and passes chosen model on create', async () => {
    const createdSnap = makeSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'POST' && path === '/v2/swarms') {
        return { data: createdSnap }
      }
      return { data: {} }
    })

    const onClose = vi.fn()
    const onDone = vi.fn()
    render(<NewSwarmV2Modal open initialDir="/repo/demo" onClose={onClose} onDone={onDone} />)

    const execSelect = screen.getByLabelText('swarm.v2.create.mainExecutor') as HTMLSelectElement
    const modelSelect = screen.getByLabelText('swarm.v2.create.mainModel') as HTMLSelectElement

    expect(within(modelSelect).getByText('Claude Opus 4.6')).toBeTruthy()
    expect(within(modelSelect).queryByText('GPT-5.4')).toBeNull()

    fireEvent.change(execSelect, { target: { value: 'codex' } })
    expect(within(modelSelect).getByText('GPT-5.4')).toBeTruthy()
    expect(within(modelSelect).queryByText('Claude Opus 4.6')).toBeNull()

    fireEvent.change(modelSelect, { target: { value: 'roami/gpt-5.4' } })
    fireEvent.change(screen.getByLabelText('swarm.v2.create.name'), { target: { value: 'Ops Team' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.create.submit' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith(
        'POST',
        '/v2/swarms',
        expect.objectContaining({
          name: 'Ops Team',
          projectDir: '/repo/demo',
          members: [
            expect.objectContaining({
              name: 'Main',
              role: 'main',
              executor: 'codex',
              model: 'roami/gpt-5.4',
            }),
          ],
        }),
      )
    })
    expect(onDone).toHaveBeenCalledWith(createdSnap.swarm.id)
  })
})

describe('SwarmBuilderWorkspace 0->1 Launchpad and live preview', () => {
  it('filters models by executor, creates single-Main Swarm, sends opening prompt with chosen rhythm, and shows 3-step plain preview', async () => {
    const createdSnap = makeSnapshot({
      swarm: {
        id: 'sw-plain-1',
        name: 'Refactor squad',
        projectId: '',
        projectDir: '/repo/plain',
        paused: false,
        archived: false,
        createdMs: 1000,
        updatedMs: 2000,
      },
      members: [makeSnapshot().members[0]],
      tasks: [],
      crons: [],
    })

    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'POST' && path === '/v2/swarms') return { data: createdSnap }
      if (method === 'POST' && path === '/v2/swarms/sw-plain-1/messages') {
        return {
          data: {
            id: 1,
            kind: 'direct',
            authorKind: 'human',
            authorName: 'You',
            recipientMemberId: 'm-main',
            body: 'ok',
            createdMs: 2100,
          },
        }
      }
      if (method === 'GET' && path === '/v2/swarms/sw-plain-1') return { data: createdSnap }
      return { data: {} }
    })

    const onCreated = vi.fn()
    render(<SwarmBuilderWorkspace projectDir="/repo/plain" onCreated={onCreated} />)

    const execSelect = screen.getByLabelText('swarm.builder.mainExecutor') as HTMLSelectElement
    const modelSelect = screen.getByLabelText('swarm.builder.mainModel') as HTMLSelectElement

    expect(within(modelSelect).getByText('Claude Opus 4.6')).toBeTruthy()
    fireEvent.change(execSelect, { target: { value: 'codex' } })
    expect(within(modelSelect).getByText('GPT-5.4')).toBeTruthy()
    fireEvent.change(modelSelect, { target: { value: 'roami/gpt-5.4' } })

    fireEvent.click(screen.getByRole('radio', { name: /swarm\.builder\.rhythmDirectTitle/ }))
    fireEvent.change(screen.getByLabelText('swarm.builder.goalPlaceholder'), {
      target: { value: 'Build a 3-person refactor squad' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.builder.startBuild' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith(
        'POST',
        '/v2/swarms',
        expect.objectContaining({
          projectDir: '/repo/plain',
          members: [
            expect.objectContaining({
              name: 'Main',
              role: 'main',
              executor: 'codex',
              model: 'roami/gpt-5.4',
              startNow: true,
            }),
          ],
        }),
      )
    })

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith(
        'POST',
        '/v2/swarms/sw-plain-1/messages',
        expect.objectContaining({
          recipientMemberId: 'm-main',
          body: expect.stringContaining('Build a 3-person refactor squad'),
        }),
      )
    })

    const sendCall = mocks.api.mock.calls.find(c => c[0] === 'POST' && c[1] === '/v2/swarms/sw-plain-1/messages')
    expect(sendCall?.[2]?.body).toContain('按合理默认值直接执行 CLI')
    expect(sendCall?.[2]?.body).toContain('普通 Swarm')
    expect(onCreated).toHaveBeenCalledWith('sw-plain-1')

    await waitFor(() => {
      expect(screen.getByText('1. swarm.builder.step.blueprint')).toBeTruthy()
      expect(screen.getByText('2. swarm.builder.step.team')).toBeTruthy()
      expect(screen.getByText('3. swarm.builder.step.tasks')).toBeTruthy()
    })
    const tabs = screen.getAllByRole('tab')
    expect(tabs.map(el => el.textContent)).toEqual([
      'swarm.builder.tab.team',
      'swarm.builder.tab.files',
    ])
  })

  it('supports extended steps and preview tabs via extraSteps/extraTabs slots', async () => {
    const createdSnap = makeSnapshot({
      swarm: {
        id: 'sw-ext-1',
        name: 'Extended Squad',
        projectId: 'proj-ext',
        projectDir: '/repo/ext',
        paused: false,
        archived: false,
        createdMs: 1000,
        updatedMs: 2000,
      },
    })

    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'POST' && path === '/v2/swarms') return { data: createdSnap }
      if (method === 'POST' && path === '/v2/swarms/sw-ext-1/messages') return { data: { id: 1, body: 'ok' } }
      if (method === 'GET' && path === '/v2/swarms/sw-ext-1') return { data: createdSnap }
      return { data: {} }
    })

    render(
      <SwarmBuilderWorkspace
        projectId="proj-ext"
        projectDir="/repo/ext"
        extraSteps={[
          { id: 'goals', label: 'Goals', done: true, targetTab: 'goals' },
          { id: 'metrics', label: 'Metrics', done: false, targetTab: 'metrics' },
        ]}
        extraTabs={[
          { id: 'goals', label: 'GoalsTab', ready: true, content: <div>Goals view</div> },
          { id: 'metrics', label: 'MetricsTab', ready: false, content: <div>Metrics view</div> },
        ]}
        defaultTab="goals"
      />,
    )

    fireEvent.change(screen.getByLabelText('swarm.builder.goalPlaceholder'), {
      target: { value: 'Grow organic signups' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.builder.startBuild' }))

    await waitFor(() => {
      expect(screen.getByText('1. swarm.builder.step.blueprint')).toBeTruthy()
      expect(screen.getByText('2. Goals')).toBeTruthy()
      expect(screen.getByText('3. Metrics')).toBeTruthy()
      expect(screen.getByText('4. swarm.builder.step.team')).toBeTruthy()
      expect(screen.getByText('5. swarm.builder.step.tasks')).toBeTruthy()
    })

    const tabs = screen.getAllByRole('tab')
    expect(tabs.map(el => el.textContent)).toEqual([
      'GoalsTab',
      'MetricsTab',
      'swarm.builder.tab.team',
      'swarm.builder.tab.files',
    ])
  })

  it('renders real Swarm v2 members, tasks, and crons in the Team preview tab', async () => {
    const snap = makeSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-builder-1') return { data: snap }
      return { data: {} }
    })

    render(<SwarmBuilderWorkspace swarmId="sw-builder-1" />)

    await waitFor(() => {
      expect(screen.getByTestId('executor-session-chat')).toBeTruthy()
    })

    expect(screen.getAllByText('QA').length).toBeGreaterThanOrEqual(1)
    expect(screen.getByText('Codex · GPT-5.4')).toBeTruthy()
    expect(screen.getByText('Write regression tests')).toBeTruthy()
    expect(screen.getByText('Morning sync')).toBeTruthy()
    expect(screen.getByText(/swarm\.v2\.cron\.humanDaily/)).toBeTruthy()
  })
})

describe('SwarmV2Workspace standalone Chat Adjust button', () => {
  it('shows Chat Adjust button when standalone and hides it when embedded', async () => {
    const snap = makeSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-builder-1') return { data: snap }
      return { data: {} }
    })

    const view = render(<SwarmV2Workspace swarmId="sw-builder-1" />)
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'swarm.v2.chatAdjust' })).toBeTruthy()
    })

    view.rerender(<SwarmV2Workspace swarmId="sw-builder-1" embedded />)
    expect(screen.queryByRole('button', { name: 'swarm.v2.chatAdjust' })).toBeNull()
  })
})
