// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode, TextareaHTMLAttributes } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SwarmV2Workspace from './SwarmV2Workspace'
import { applySwarmV2Event } from './useSwarmV2'
import type { SwarmV2Snapshot } from './swarm-v2-api'

const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  openEventStream: vi.fn(),
  phone: false,
  gatewayModels: [
    { id: 'gw-claude', name: 'Claude Sonnet', gatewayModelId: 'roami/claude-sonnet', configured: true, enabled: true, protocol: 'anthropic-messages' },
    { id: 'gw-codex', name: 'Codex 5.3', gatewayModelId: 'roami/gpt-5.3-codex', configured: true, enabled: true, protocol: 'openai-responses' },
  ],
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
    coarse: false,
    keyboard: 0,
    reducedMotion: false,
  }),
}))

vi.mock('../../api', () => ({
  api: mocks.api,
  openEventStream: mocks.openEventStream,
}))

vi.mock('../cluster/node-url', () => ({
  nodeApi: (path: string) => `/api${path}`,
  useCurrentNodeId: () => null,
}))

vi.mock('../../agent-registry', () => ({
  useRegisteredAgents: () => [
    { kind: 'claude', displayName: 'Claude Code', interactive: true, managed: true },
    { kind: 'codex', displayName: 'Codex', interactive: true, managed: true },
    { kind: 'mcode', displayName: 'MiniMax Code', interactive: true, managed: true },
    { kind: 'opencode', displayName: 'OpenCode', interactive: true, managed: true },
    { kind: 'pi', displayName: 'Pi', interactive: true, managed: true },
    { kind: 'antigravity', displayName: 'Antigravity CLI', interactive: true, managed: true },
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

vi.mock('../chat/ExecutorSessionChat', () => ({
  default: ({ sessionId, executor }: { sessionId: string; executor: string }) => (
    <div data-testid="executor-session-chat" data-session-id={sessionId} data-executor={executor}>
      {`${executor}:${sessionId}`}
    </div>
  ),
}))

vi.mock('antd', () => ({
  Button: ({
    loading,
    htmlType,
    icon,
    children,
    ...props
  }: ButtonHTMLAttributes<HTMLButtonElement> & { loading?: boolean; htmlType?: 'submit' | 'button'; icon?: ReactNode }) => (
    <button {...props} type={htmlType || 'button'} disabled={props.disabled || loading}>
      {icon}
      {children}
    </button>
  ),
  Input: Object.assign(
    (props: InputHTMLAttributes<HTMLInputElement>) => <input {...props} />,
    {
      TextArea: ({
        autoSize: _autoSize,
        variant: _variant,
        ...props
      }: TextareaHTMLAttributes<HTMLTextAreaElement> & { autoSize?: unknown; variant?: string }) => (
        <textarea {...props} />
      ),
    },
  ),
  Modal: ({
    open,
    title,
    children,
    onCancel,
  }: {
    open: boolean
    title?: ReactNode
    children?: ReactNode
    onCancel?: () => void
  }) => (open ? (
    <div role="dialog" aria-label={typeof title === 'string' ? title : 'modal'}>
      <h2>{title}</h2>
      <button type="button" aria-label="modal-close" onClick={onCancel}>close</button>
      {children}
    </div>
  ) : null),
  Select: ({
    id,
    options = [],
    value,
    disabled,
    onChange,
    'aria-label': ariaLabel,
  }: {
    id?: string
    options?: { value: string; label: ReactNode; textLabel?: string }[]
    value?: string
    disabled?: boolean
    onChange?: (value: string) => void
    'aria-label'?: string
  }) => (
    <select
      id={id}
      aria-label={ariaLabel}
      value={value ?? ''}
      disabled={disabled}
      onChange={event => onChange?.(event.target.value)}
    >
      {options.map(option => (
        <option key={option.value} value={option.value}>
          {option.textLabel || (typeof option.label === 'string' ? option.label : option.value)}
        </option>
      ))}
    </select>
  ),
  Spin: () => <span role="status">loading</span>,
  Switch: ({
    id,
    checked,
    disabled,
    onChange,
  }: {
    id?: string
    checked?: boolean
    disabled?: boolean
    onChange?: (checked: boolean) => void
  }) => (
    <input
      id={id}
      type="checkbox"
      role="switch"
      checked={Boolean(checked)}
      disabled={disabled}
      onChange={event => onChange?.(event.target.checked)}
    />
  ),
}))

function createFixtureSnapshot(): Record<string, unknown> {
  return {
    swarm: {
      id: 'sw-a7k9m2p4',
      name: 'Roami Promo',
      projectId: 'proj-1',
      projectDir: '/workspace/roami-promo',
      paused: false,
      archived: false,
      createdMs: 1700000000000,
      updatedMs: 1700000005000,
    },
    members: [
      {
        id: 'mem-main',
        name: 'Main',
        role: 'main',
        mission: 'Coordinate team progress and review outputs',
        missionVersion: 1,
        executor: 'claude',
        model: 'roami/claude-sonnet',
        sessionId: 'sess-main-1',
        paused: false,
        retired: false,
        lastError: '',
        state: 'idle',
        createdMs: 1700000001000,
        updatedMs: 1700000001000,
      },
      {
        id: 'mem-x',
        name: 'XOps',
        role: 'member',
        mission: 'Draft and publish X updates',
        missionVersion: 1,
        executor: 'claude',
        model: 'roami/claude-sonnet',
        sessionId: 'sess-x-1',
        paused: false,
        retired: false,
        lastError: '',
        state: 'working',
        createdMs: 1700000002000,
        updatedMs: 1700000002000,
      },
      {
        id: 'mem-data',
        name: 'Analyst',
        role: 'member',
        mission: 'Track daily metrics',
        missionVersion: 1,
        executor: 'codex',
        model: 'roami/gpt-5.3-codex',
        sessionId: '',
        paused: false,
        retired: false,
        lastError: 'codex binary not found in PATH',
        state: 'offline',
        createdMs: 1700000003000,
        updatedMs: 1700000003000,
      },
    ],
    tasks: [
      {
        id: 'task-1',
        title: 'Write launch thread',
        description: 'Prepare draft post for X',
        assigneeMemberId: 'mem-x',
        status: 'todo',
        needHuman: false,
        version: 1,
        createdBy: 'human',
        createdMs: 1700000004000,
        updatedMs: 1700000004000,
      },
    ],
    artifacts: [
      {
        id: 'art-1',
        taskId: 'task-1',
        memberId: 'mem-x',
        memberName: 'XOps',
        path: 'materials/posts/launch-thread.md',
        summary: 'Launch thread draft v1',
        sha256: 'abc123',
        bytes: 2048,
        createdMs: 1700000005000,
      },
    ],
    crons: [
      {
        id: 'cron-1',
        name: 'Morning standup',
        targetMemberId: 'mem-main',
        schedule: '0 9 * * *',
        timezone: 'Asia/Shanghai',
        runAtMs: 0,
        prompt: 'Daily check-in',
        enabled: true,
        lastRunMs: 0,
        nextRunMs: 1700010000000,
        createdBy: 'human',
        createdMs: 1700000002000,
      },
    ],
    messages: [
      {
        id: 1,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        recipientMemberId: '',
        body: 'Hi @XOps please draft the launch copy, @human will review.',
        mentions: ['mem-x', 'human'],
        hopCount: 0,
        createdMs: 1700000006000,
      },
    ],
  }
}

function createPendingSseResponse(signal: AbortSignal): Response {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      signal.addEventListener('abort', () => {
        try { controller.close() } catch { /* already closed */ }
      })
    },
  })
  return new Response(stream, {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })
}

beforeEach(() => {
  mocks.phone = false
  mocks.openEventStream.mockImplementation((_path: string, signal: AbortSignal) =>
    Promise.resolve(createPendingSseResponse(signal)),
  )
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('SwarmV2Workspace', () => {
  it('renders @mentions in group chat and sends new group messages', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') {
        return { data: snapshot }
      }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/messages') {
        return {
          data: {
            id: 2,
            kind: 'group',
            authorKind: 'human',
            authorMemberId: '',
            authorName: 'human',
            recipientMemberId: '',
            body: body?.body,
            mentions: ['mem-x'],
            hopCount: 0,
            createdMs: 1700000010000,
          },
        }
      }
      return { data: {} }
    })

    const { container } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Existing message highlights @XOps and @human
    const mentions = Array.from(container.querySelectorAll('.swarm-v2-mention')).map(el => el.textContent)
    expect(mentions).toEqual(['@XOps', '@human'])

    // Click quick mention button for XOps and send a group message
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.quickMention name=XOps' }))
    const textbox = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'swarm.v2.groupPlaceholder' })
    expect(textbox.value).toBe('@XOps ')

    fireEvent.change(textbox, { target: { value: '@XOps please publish after @all agrees' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.send' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/messages', {
        body: '@XOps please publish after @all agrees',
      })
    })

    await waitFor(() => {
      const updatedMentions = Array.from(container.querySelectorAll('.swarm-v2-mention')).map(el => el.textContent)
      expect(updatedMentions).toContain('@all')
    })
  })

  it('hot-switches a member framework (claude -> codex) and updates long-term mission', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') {
        return { data: snapshot }
      }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/members/mem-x') {
        return {
          data: {
            ...(snapshot.members as Record<string, unknown>[])[1],
            executor: body?.executor ?? 'codex',
            model: body?.model ?? 'roami/gpt-5.3-codex',
            mission: body?.mission ?? 'Own X growth and weekly recaps',
            missionVersion: 2,
            sessionId: 'sess-x-2',
            state: 'idle',
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Switch to member XOps
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /XOps/ }))

    // Live terminal is mounted when member is online
    await waitFor(() => {
      const term = screen.getByTestId('executor-session-chat')
      expect(term.getAttribute('data-executor')).toBe('claude')
      expect(term.getAttribute('data-session-id')).toBe('sess-x-1')
    })

    // Open Configure modal
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.config' }))
    const dialog = screen.getByRole('dialog')

    // Hot-switch framework from claude -> codex, change model, and edit long-term mission
    fireEvent.change(within(dialog).getByLabelText('swarm.v2.config.executor'), { target: { value: 'codex' } })
    fireEvent.change(within(dialog).getByLabelText('swarm.v2.config.model'), { target: { value: 'roami/gpt-5.3-codex' } })
    fireEvent.change(within(dialog).getByLabelText('swarm.v2.config.mission'), {
      target: { value: 'Own X growth and weekly recaps' },
    })

    fireEvent.click(within(dialog).getByRole('button', { name: 'swarm.v2.config.save' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4/members/mem-x', {
        executor: 'codex',
        model: 'roami/gpt-5.3-codex',
        mission: 'Own X growth and weekly recaps',
        restart: true,
      })
    })

    // Terminal remounts with new codex session and updated mission is displayed
    await waitFor(() => {
      const term = screen.getByTestId('executor-session-chat')
      expect(term.getAttribute('data-executor')).toBe('codex')
      expect(term.getAttribute('data-session-id')).toBe('sess-x-2')
      expect(screen.getByText('Own X growth and weekly recaps')).toBeTruthy()
    })
  })

  it('renders artifacts list and invokes onOpenFile callback on click', async () => {
    const snapshot = createFixtureSnapshot()
    const onOpenFile = vi.fn()
    mocks.api.mockResolvedValue({ data: snapshot })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onOpenFile={onOpenFile} />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Open right drawer
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.openDrawer' }))
    // Switch to Artifacts tab
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.drawer\.artifacts/ }))

    const artifactBtn = screen.getByRole('button', {
      name: 'swarm.v2.artifact.open path=materials/posts/launch-thread.md',
    })
    expect(within(artifactBtn).getByText('Launch thread draft v1')).toBeTruthy()
    expect(within(artifactBtn).getByText('2.0 KB')).toBeTruthy()

    fireEvent.click(artifactBtn)
    expect(onOpenFile).toHaveBeenCalledWith('materials/posts/launch-thread.md', '/workspace/roami-promo')
  })

  it('updates task status in the task board drawer', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/tasks/task-1') {
        return {
          data: {
            ...(snapshot.tasks as Record<string, unknown>[])[0],
            status: body?.status,
            version: 2,
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.openDrawer' }))

    const statusSelect = screen.getByLabelText<HTMLSelectElement>('swarm.v2.task.statusLabel: Write launch thread')
    expect(statusSelect.value).toBe('todo')

    fireEvent.change(statusSelect, { target: { value: 'done' } })

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4/tasks/task-1', {
        status: 'done',
      })
      expect(statusSelect.value).toBe('done')
    })
  })

  it('adds and deletes cron alarms in the alarms tab', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/crons') {
        return {
          data: {
            id: 'cron-2',
            name: '',
            targetMemberId: body?.targetMemberId,
            schedule: body?.schedule || '',
            timezone: '',
            runAtMs: body?.afterSeconds ? 1700001800000 : 0,
            prompt: body?.prompt,
            enabled: true,
            lastRunMs: 0,
            nextRunMs: 1700001800000,
            createdBy: 'human',
            createdMs: 1700000020000,
          },
        }
      }
      if (method === 'DELETE' && path === '/v2/swarms/sw-a7k9m2p4/crons/cron-1') {
        return { data: {} }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.openDrawer' }))
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.drawer\.crons/ }))

    expect(screen.getByText('Daily check-in')).toBeTruthy()

    // Switch to one-shot delay mode and add an alarm
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.modeOnce' }))
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.afterMinutesPlaceholder'), { target: { value: '15' } })
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.promptPlaceholder'), {
      target: { value: 'Check comment replies' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.add' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/crons', {
        targetMemberId: 'mem-main',
        afterSeconds: 900,
        prompt: 'Check comment replies',
      })
      expect(screen.getByText('Check comment replies')).toBeTruthy()
    })

    // Delete existing cron-1
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.delete: Daily check-in' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('DELETE', '/v2/swarms/sw-a7k9m2p4/crons/cron-1')
      expect(screen.queryByText('Daily check-in')).toBeNull()
    })
  })

  it('displays single-point offline lastError without blocking teammates and allows manual start', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/members/mem-data/session') {
        return {
          data: {
            ...(snapshot.members as Record<string, unknown>[])[2],
            sessionId: 'sess-data-1',
            state: 'idle',
            lastError: '',
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Select offline member Analyst
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /Analyst/ }))

    // Single-point error alert and offline hint are shown; terminal is not mounted yet
    const alert = screen.getByRole('alert')
    expect(alert.textContent).toContain('codex binary not found in PATH')
    expect(screen.getByText('swarm.v2.member.offlineHint')).toBeTruthy()
    expect(screen.queryByTestId('executor-session-chat')).toBeNull()

    // Click Start to launch member session
    const startButtons = screen.getAllByRole('button', { name: 'swarm.v2.member.start' })
    fireEvent.click(startButtons[0])

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/members/mem-data/session', {
        action: 'start',
      })
      expect(screen.getByTestId('executor-session-chat').getAttribute('data-session-id')).toBe('sess-data-1')
      expect(screen.queryByRole('alert')).toBeNull()
    })
  })

  it('toggles team pause and applies incremental SSE events cleanly', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4') {
        return { data: { ...(snapshot.swarm as Record<string, unknown>), paused: body?.paused } }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.pauseTeam' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4', { paused: true })
      expect(screen.getByText('swarm.v2.pausedBadge')).toBeTruthy()
    })

    // Pure reducer preserves reference on duplicate event and applies new events incrementally
    const baseSnapshot: SwarmV2Snapshot = {
      swarm: {
        id: 'sw-1',
        name: 'Team',
        projectId: 'p1',
        projectDir: '/tmp',
        paused: false,
        archived: false,
        createdMs: 1,
        updatedMs: 1,
      },
      members: [],
      tasks: [],
      artifacts: [],
      crons: [],
      messages: [],
      messagesLoaded: true,
    }
    const withMsg = applySwarmV2Event(baseSnapshot, {
      type: 'message.created',
      payload: {
        id: 10,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'm1',
        authorName: 'Main',
        recipientMemberId: '',
        body: 'Hello team',
        mentions: [],
        hopCount: 0,
        createdMs: 100,
      },
    })
    expect(withMsg.messages).toHaveLength(1)
    expect(withMsg.messages[0].body).toBe('Hello team')

    // Duplicate message event should preserve reference stability
    const duplicate = applySwarmV2Event(withMsg, {
      type: 'message.created',
      payload: {
        id: 10,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'm1',
        authorName: 'Main',
        recipientMemberId: '',
        body: 'Hello team',
        mentions: [],
        hopCount: 0,
        createdMs: 100,
      },
    })
    expect(duplicate).toBe(withMsg)
  })
})
