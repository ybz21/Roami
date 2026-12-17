// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode, TextareaHTMLAttributes } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SwarmV2Workspace from './SwarmV2Workspace'
import { NewSwarmV2Modal } from './NewSwarmV2Modal'
import { applySwarmV2Event } from './useSwarmV2'
import { probeSwarmV2, type SwarmV2Snapshot } from './swarm-v2-api'

const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  upload: vi.fn(),
  openEventStream: vi.fn(),
  phone: false,
  gatewayModels: [
    { id: 'gw-claude', name: 'Claude Sonnet', gatewayModelId: 'roami/claude-sonnet', configured: true, enabled: true, protocol: 'anthropic-messages' },
    { id: 'gw-codex', name: 'Codex 5.3', gatewayModelId: 'roami/gpt-5.3-codex', configured: true, enabled: true, protocol: 'openai-responses' },
  ],
}))

vi.mock('../sessions/DirPicker', () => ({ DirPicker: () => null }))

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
  upload: mocks.upload,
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

vi.mock('../chat/VoiceInput', () => ({
  default: ({ scope }: { scope?: string }) => (
    <button type="button" data-testid="voice-input-btn" data-scope={scope}>
      voice
    </button>
  ),
}))

vi.mock('../files/fileview/FileView', () => ({
  FileView: ({
    path,
    inline,
    tabbed,
    forcePreview,
    onOpenPath,
  }: {
    path: string
    inline?: boolean
    tabbed?: boolean
    forcePreview?: boolean
    onOpenPath?: (target: string) => void
  }) => (
    <div
      data-testid="shared-file-view"
      data-path={path}
      data-inline={String(Boolean(inline))}
      data-tabbed={String(Boolean(tabbed))}
      data-force-preview={String(Boolean(forcePreview))}
    >
      <span>{path}</span>
      {onOpenPath && (
        <>
          <button
            type="button"
            data-testid="fileview-open-inside"
            onClick={() => onOpenPath('/workspace/roami-promo/docs/linked.md')}
          >
            open-inside
          </button>
          <button
            type="button"
            data-testid="fileview-open-outside"
            onClick={() => onOpenPath('/etc/outside.md')}
          >
            open-outside
          </button>
        </>
      )}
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
  localStorage.clear()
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

  it('renders right-side artifact preview with shared FileView and invokes onOpenFile from Open in Files', async () => {
    const snapshot = createFixtureSnapshot()
    const onOpenFile = vi.fn()
    mocks.api.mockResolvedValue({ data: snapshot })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onOpenFile={onOpenFile} />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Right inspector is open by default on large desktop with Artifact Preview tab active
    const preview = screen.getByTestId('shared-file-view')
    expect(preview.getAttribute('data-path')).toBe('/workspace/roami-promo/materials/posts/launch-thread.md')
    expect(preview.getAttribute('data-inline')).toBe('true')
    expect(preview.getAttribute('data-tabbed')).toBe('true')
    expect(preview.getAttribute('data-force-preview')).toBe('true')
    expect(screen.getByText('Launch thread draft v1')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.openInFiles' }))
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

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.drawer\.tasks/ }))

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

  it('applies all contract SSE events incrementally and preserves references on duplicates', () => {
    const base: SwarmV2Snapshot = {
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
      members: [
        {
          id: 'm1',
          name: 'Main',
          role: 'main',
          mission: 'Lead',
          missionVersion: 1,
          executor: 'claude',
          model: 'roami/claude-sonnet',
          sessionId: 'sess-1',
          paused: false,
          retired: false,
          lastError: '',
          state: 'idle',
          createdMs: 10,
          updatedMs: 10,
        },
      ],
      tasks: [
        {
          id: 't1',
          title: 'Ship v2',
          description: '',
          assigneeMemberId: 'm1',
          status: 'todo',
          needHuman: false,
          version: 1,
          createdBy: 'human',
          createdMs: 10,
          updatedMs: 10,
        },
      ],
      artifacts: [],
      crons: [
        {
          id: 'c1',
          name: 'Daily',
          targetMemberId: 'm1',
          schedule: '0 9 * * *',
          timezone: '',
          runAtMs: 0,
          prompt: 'Check status',
          enabled: true,
          lastRunMs: 0,
          nextRunMs: 1000,
          createdBy: 'human',
          createdMs: 10,
        },
      ],
      messages: [],
      messagesLoaded: true,
    }

    // 1. member.updated
    const memberPayload = { ...base.members[0], state: 'working', updatedMs: 20 }
    const afterMember = applySwarmV2Event(base, { type: 'member.updated', payload: { member: memberPayload } })
    expect(afterMember.members[0].state).toBe('working')
    expect(applySwarmV2Event(afterMember, { type: 'member.updated', payload: { member: memberPayload } })).toBe(afterMember)

    // 2. task.updated
    const taskPayload = { ...base.tasks[0], status: 'doing', needHuman: true, version: 2, updatedMs: 30 }
    const afterTask = applySwarmV2Event(afterMember, { type: 'task.updated', payload: { task: taskPayload } })
    expect(afterTask.tasks[0].status).toBe('doing')
    expect(afterTask.tasks[0].needHuman).toBe(true)
    expect(applySwarmV2Event(afterTask, { type: 'task.updated', payload: { task: taskPayload } })).toBe(afterTask)

    // 3. artifact.created
    const artifactPayload = {
      id: 'a1',
      taskId: 't1',
      memberId: 'm1',
      memberName: 'Main',
      path: 'docs/report.md',
      summary: 'Weekly summary',
      sha256: 'deadbeef',
      bytes: 512,
      createdMs: 40,
    }
    const afterArtifact = applySwarmV2Event(afterTask, { type: 'artifact.created', payload: { artifact: artifactPayload } })
    expect(afterArtifact.artifacts).toHaveLength(1)
    expect(afterArtifact.artifacts[0].path).toBe('docs/report.md')
    expect(applySwarmV2Event(afterArtifact, { type: 'artifact.created', payload: { artifact: artifactPayload } })).toBe(afterArtifact)

    // 4. cron.fired
    const cronFiredPayload = { cronId: 'c1', lastRunMs: 1000, nextRunMs: 87400 }
    const afterCron = applySwarmV2Event(afterArtifact, { type: 'cron.fired', payload: cronFiredPayload })
    expect(afterCron.crons[0].lastRunMs).toBe(1000)
    expect(afterCron.crons[0].nextRunMs).toBe(87400)
    expect(applySwarmV2Event(afterCron, { type: 'cron.fired', payload: cronFiredPayload })).toBe(afterCron)
  })

  it('keeps member direct chat mode when member.state flips idle <-> working via SSE', async () => {
    const snapshot = createFixtureSnapshot()
    let pushSse!: (chunk: string) => void
    mocks.openEventStream.mockImplementationOnce((_path: string, signal: AbortSignal) => {
      const encoder = new TextEncoder()
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          pushSse = (chunk: string) => controller.enqueue(encoder.encode(chunk))
          signal.addEventListener('abort', () => {
            try { controller.close() } catch { /* already closed */ }
          })
        },
      })
      return Promise.resolve(new Response(stream, {
        status: 200,
        headers: { 'Content-Type': 'text/event-stream' },
      }))
    })
    mocks.api.mockResolvedValue({ data: snapshot })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Select Main (online, idle) and manually switch to Direct chat mode
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /Main/ }))
    await waitFor(() => expect(screen.getByTestId('executor-session-chat')).toBeTruthy())

    const directBtn = screen.getByRole('button', { name: 'swarm.v2.member.modeDirect' })
    fireEvent.click(directBtn)
    expect(directBtn.getAttribute('aria-pressed')).toBe('true')
    expect(screen.queryByTestId('executor-session-chat')).toBeNull()

    // SSE flips Main state from idle -> working (same sessionId)
    const updatedMain = {
      ...(snapshot.members as Record<string, unknown>[])[0],
      state: 'working',
      updatedMs: 1700000099000,
    }
    await act(async () => {
      pushSse(`event: member.updated\ndata: ${JSON.stringify({ member: updatedMain })}\n\n`)
    })

    // User stays on Direct chat rather than being forcibly bounced back to Terminal
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'swarm.v2.member.modeDirect' }).getAttribute('aria-pressed')).toBe('true')
      expect(screen.queryByTestId('executor-session-chat')).toBeNull()
    })
  })

  it('closes config modal without sending an empty PATCH when no fields changed', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockResolvedValue({ data: snapshot })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /XOps/ }))

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.config' }))
    const dialog = screen.getByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'swarm.v2.config.save' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(mocks.api).not.toHaveBeenCalledWith('PATCH', expect.any(String), expect.anything())
  })

  it('surfaces errors for pause, task, cron, and loadEarlier actions without unhandled rejections', async () => {
    const snapshot = createFixtureSnapshot()
    // Populate 50 messages so hasMoreMessages is true
    snapshot.messages = Array.from({ length: 50 }, (_, idx) => ({
      id: idx + 1,
      kind: 'group',
      authorKind: 'member',
      authorMemberId: 'mem-main',
      authorName: 'Main',
      recipientMemberId: '',
      body: `msg-${idx + 1}`,
      mentions: [],
      hopCount: 0,
      createdMs: 1700000000000 + idx * 1000,
    }))
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4') throw new Error('PAUSE_DENIED')
      if (method === 'GET' && path.startsWith('/v2/swarms/sw-a7k9m2p4/messages')) throw new Error('HISTORY_FAILED')
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/tasks') throw new Error('TASK_FAILED')
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/crons') throw new Error('CRON_FAILED')
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // 1. toggleTeamPause error
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.pauseTeam' }))
    await waitFor(() => {
      expect(screen.getByText(/PAUSE_DENIED/)).toBeTruthy()
    })

    // 2. loadEarlierMessages error
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.loadEarlier' }))
    await waitFor(() => {
      expect(screen.getByText(/HISTORY_FAILED/)).toBeTruthy()
    })

    // 3. handleAddTask error
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.drawer\.tasks/ }))
    fireEvent.change(screen.getByLabelText('swarm.v2.task.titlePlaceholder'), { target: { value: 'New task' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.task.create' }))
    await waitFor(() => {
      expect(screen.getByText(/TASK_FAILED/)).toBeTruthy()
    })

    // 4. handleAddCron error
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.drawer\.crons/ }))
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.promptPlaceholder'), { target: { value: 'Ping team' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.add' }))
    await waitFor(() => {
      expect(screen.getByText(/CRON_FAILED/)).toBeTruthy()
    })
  })

  it('shows reconnecting indicator on SSE drop, pauses when hidden, and cleans up on swarmId switch', async () => {
    const firstSnapshot = createFixtureSnapshot()
    const secondSnapshot = {
      ...createFixtureSnapshot(),
      swarm: {
        id: 'sw-second',
        name: 'Second Team',
        projectId: 'proj-2',
        projectDir: '/workspace/second',
        paused: false,
        archived: false,
        createdMs: 1700000000000,
        updatedMs: 1700000005000,
      },
    }
    const signals: AbortSignal[] = []
    let closeFirstStream!: () => void

    mocks.openEventStream.mockImplementation((_path: string, signal: AbortSignal) => {
      signals.push(signal)
      const callIndex = signals.length
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          if (callIndex === 1) {
            closeFirstStream = () => controller.close()
          }
          signal.addEventListener('abort', () => {
            try { controller.close() } catch { /* already closed */ }
          })
        },
      })
      return Promise.resolve(new Response(stream, {
        status: 200,
        headers: { 'Content-Type': 'text/event-stream' },
      }))
    })

    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: firstSnapshot }
      if (method === 'GET' && path === '/v2/swarms/sw-second') return { data: secondSnapshot }
      return { data: {} }
    })

    const { rerender } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())
    await waitFor(() => expect(signals).toHaveLength(1))

    // 1. SSE disconnect surfaces lightweight reconnecting status
    await act(async () => {
      closeFirstStream()
    })
    await waitFor(() => expect(screen.getByText('swarm.v2.reconnecting')).toBeTruthy())

    // 2. Document hidden pauses SSE & clears reconnecting badge; visible reconnects
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(signals[0].aborted).toBe(true)
    expect(screen.queryByText('swarm.v2.reconnecting')).toBeNull()

    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await waitFor(() => expect(signals).toHaveLength(2))

    // 3. Switching swarmId aborts previous stream and loads the new team cleanly
    rerender(<SwarmV2Workspace swarmId="sw-second" />)
    await waitFor(() => expect(screen.getByText('Second Team')).toBeTruthy())
    expect(signals[1].aborted).toBe(true)
    expect(signals).toHaveLength(3)
  })

  it('probeSwarmV2 detects migrated v2 swarms and falls back cleanly on 404 or legacy payloads', async () => {
    mocks.api.mockImplementation(async (_method: string, path: string) => {
      if (path === '/v2/swarms/sw-a7k9m2p4') {
        return { data: { swarm: { id: 'sw-a7k9m2p4', name: 'Roami Promo' } } }
      }
      if (path === '/v2/swarms/sw-legacy') {
        throw Object.assign(new Error('SWARM_NOT_FOUND'), { status: 404 })
      }
      return { data: { objective: 'not a swarm snapshot' } }
    })

    expect(await probeSwarmV2('sw-a7k9m2p4')).toBe(true)
    expect(await probeSwarmV2('sw-legacy')).toBe(false)
    expect(await probeSwarmV2('sw-other')).toBe(false)
  })

  it('NewSwarmV2Modal creates a v2 team with a Main member and reports its new id', async () => {
    const onClose = vi.fn()
    const onDone = vi.fn()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'POST' && path === '/v2/swarms') {
        return {
          data: {
            swarm: {
              id: 'sw-new12345',
              name: 'Release Ops',
              projectId: '',
              projectDir: '/tmp/release',
              paused: false,
              archived: false,
              createdMs: 1,
              updatedMs: 1,
            },
            members: [],
            tasks: [],
            artifacts: [],
            crons: [],
          },
        }
      }
      return { data: {} }
    })

    render(<NewSwarmV2Modal open onClose={onClose} onDone={onDone} />)
    fireEvent.change(screen.getByLabelText('swarm.v2.create.name'), { target: { value: 'Release Ops' } })
    fireEvent.change(screen.getByLabelText('swarm.v2.create.projectDir'), { target: { value: '/tmp/release' } })
    fireEvent.change(screen.getByLabelText('swarm.v2.create.mainMission'), { target: { value: 'Ship releases' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.create.submit' }))

    await waitFor(() => expect(onDone).toHaveBeenCalledWith('sw-new12345'))
    expect(onClose).toHaveBeenCalled()
    expect(mocks.api).toHaveBeenCalledWith(
      'POST',
      '/v2/swarms',
      expect.objectContaining({
        name: 'Release Ops',
        projectDir: '/tmp/release',
        members: [
          expect.objectContaining({
            name: 'Main',
            role: 'main',
            mission: 'Ship releases',
            executor: 'claude',
          }),
        ],
      }),
    )
  })

  it('supports DM relay filter, reply quote banner, inline artifact click, and right-side stage member filter', async () => {
    const snapshot = createFixtureSnapshot()
    snapshot.messages = [
      ...(snapshot.messages as Record<string, unknown>[]),
      {
        id: 2,
        kind: 'direct',
        authorKind: 'member',
        authorMemberId: 'mem-x',
        authorName: 'XOps',
        recipientMemberId: 'mem-main',
        body: 'Drafted materials/posts/launch-thread.md for review',
        mentions: [],
        hopCount: 1,
        createdMs: 1700000007000,
      },
      {
        id: 3,
        kind: 'tick',
        authorKind: 'system',
        authorMemberId: '',
        authorName: 'system',
        recipientMemberId: '',
        body: 'Idle check: 1 task open',
        mentions: [],
        hopCount: 0,
        createdMs: 1700000008000,
      },
    ]

    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/messages') {
        return {
          data: {
            id: 4,
            kind: 'group',
            authorKind: 'human',
            authorMemberId: '',
            authorName: 'human',
            recipientMemberId: '',
            body: body?.body,
            mentions: [],
            hopCount: 0,
            createdMs: 1700000009000,
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Unified composer renders voice input and upload without a model picker
    expect(screen.getByTestId('voice-input-btn')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'agent.composer.addFiles' })).toBeTruthy()

    // Filter to DM relay only (scoped to main chat area; stage ticker still shows live team tick)
    const main = screen.getByRole('main')
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.chat\.filterDirect/ }))
    expect(within(main).getByText('swarm.v2.chat.directRelayBadge')).toBeTruthy()
    expect(within(main).queryByText('Idle check: 1 task open')).toBeNull()

    // Click inline artifact card inside the DM relay -> selects artifact in right-side FileView
    const inlineArtifactBtns = within(main).getAllByRole('button', {
      name: 'swarm.v2.artifact.open path=materials/posts/launch-thread.md',
    })
    fireEvent.click(inlineArtifactBtns[0])
    expect(screen.getByTestId('shared-file-view').getAttribute('data-path')).toBe(
      '/workspace/roami-promo/materials/posts/launch-thread.md',
    )

    // Chat-first artifact feedback prefills composer draft
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.feedback' }))
    const textbox = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'swarm.v2.groupPlaceholder' })
    expect(textbox.value).toContain('@XOps ')
    expect(textbox.value).toContain('materials/posts/launch-thread.md')

    // Switch back to All and click Reply on message 1
    fireEvent.click(screen.getByRole('tab', { name: 'swarm.v2.chat.filterAll' }))
    const replyBtns = within(main).getAllByRole('button', { name: 'swarm.v2.chat.replyAction' })
    fireEvent.click(replyBtns[0])
    expect(screen.getByText('swarm.chat.replyingToAuthor name=Main')).toBeTruthy()

    // Send reply and verify lightweight quote prefix is sent cleanly
    fireEvent.change(textbox, { target: { value: 'Looks great, proceed.' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.send' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/messages', {
        body: expect.stringContaining('> @Main (#1):'),
      })
    })

    // Right-side Collaboration Stage: clicking a member chip filters group chat
    const stageRegion = screen.getByRole('region', { name: 'swarm.v2.stage.title' })
    fireEvent.click(within(stageRegion).getByRole('button', { name: 'XOps' }))
    expect(screen.getByText('swarm.v2.chat.filteringMember name=XOps')).toBeTruthy()

    // Collapsing stage removes it cleanly (0px)
    fireEvent.click(within(stageRegion).getByRole('button', { name: 'swarm.v2.stage.collapse' }))
    expect(screen.queryByRole('region', { name: 'swarm.v2.stage.title' })).toBeNull()
  })

  it('opens shared FileView and Collaboration Stage in MobileSubPage on phone', async () => {
    mocks.phone = true
    const snapshot = createFixtureSnapshot()
    snapshot.messages = [
      {
        id: 1,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-x',
        authorName: 'XOps',
        recipientMemberId: '',
        body: 'Submitted materials/posts/launch-thread.md',
        mentions: [],
        hopCount: 0,
        createdMs: 1700000006000,
      },
    ]
    mocks.api.mockResolvedValue({ data: snapshot })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByRole('heading', { name: 'swarm.v2.groupChat' })).toBeTruthy())

    // Phone opens shared FileView when tapping inline artifact card
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.open path=materials/posts/launch-thread.md' }))
    expect(screen.getByTestId('shared-file-view').getAttribute('data-path')).toBe(
      '/workspace/roami-promo/materials/posts/launch-thread.md',
    )

    // Go back and open Collaboration Stage MobileSubPage
    fireEvent.click(screen.getByRole('button', { name: 'common.back' }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.stage.title' }))
    expect(screen.getByRole('region', { name: 'swarm.v2.stage.title' })).toBeTruthy()
  })

  it('does not leak direct-chat draft across members when switching between members (P1-1)', async () => {
    const snapshot = createFixtureSnapshot()
    // Make two offline members so both open directly in Direct chat mode
    const members = snapshot.members as Record<string, unknown>[]
    members[1] = { ...members[1], sessionId: '', state: 'offline' }
    mocks.api.mockResolvedValue({ data: snapshot })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /XOps/ }))

    const xopsInput = screen.getByRole<HTMLTextAreaElement>('textbox', {
      name: 'swarm.v2.member.directPlaceholder name=XOps',
    })
    fireEvent.change(xopsInput, { target: { value: 'Secret DM only for XOps' } })
    expect(xopsInput.value).toBe('Secret DM only for XOps')

    // Switch to Analyst — draft MUST be clean, never carrying XOps's text
    fireEvent.click(within(nav).getByRole('button', { name: /Analyst/ }))
    const analystInput = screen.getByRole<HTMLTextAreaElement>('textbox', {
      name: 'swarm.v2.member.directPlaceholder name=Analyst',
    })
    expect(analystInput.value).toBe('')
  })

  it('omits Back button on phone GroupChat when host omits onBack and wires it when provided (P1-4)', async () => {
    mocks.phone = true
    const snapshot = createFixtureSnapshot()
    mocks.api.mockResolvedValue({ data: snapshot })

    const { rerender } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByRole('heading', { name: 'swarm.v2.groupChat' })).toBeTruthy())

    // Without host onBack, there is NO Back button in GroupChat header (no loop into Members)
    expect(screen.queryByRole('button', { name: 'common.back' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'swarm.v2.backToMembers' })).toBeNull()

    // With host onBack, Back button appears and invokes host callback directly
    const hostBack = vi.fn()
    rerender(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onBack={hostBack} />)
    const backBtn = screen.getByRole('button', { name: 'common.back' })
    fireEvent.click(backBtn)
    expect(hostBack).toHaveBeenCalledTimes(1)
  })

  it('normalizes absolute FileView onOpenPath and Markdown links to project-relative paths before onOpenFile (P1-5)', async () => {
    const snapshot = createFixtureSnapshot()
    snapshot.messages = [
      {
        id: 1,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        recipientMemberId: '',
        body: 'Review **notes** in [Spec](/workspace/roami-promo/docs/spec.md) and [Outside](/etc/hosts) @XOps',
        mentions: ['mem-x'],
        hopCount: 0,
        createdMs: 1700000006000,
      },
    ]
    const onOpenFile = vi.fn()
    mocks.api.mockResolvedValue({ data: snapshot })

    const { container } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onOpenFile={onOpenFile} />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // P2-3: rich Markdown message does not duplicate mentions in a separate inline list above the body
    expect(container.querySelector('.swarm-v2-mention-inline-list')).toBeNull()

    // FileView onOpenPath with absolute path inside projectDir -> normalized to relative
    fireEvent.click(screen.getByTestId('fileview-open-inside'))
    expect(onOpenFile).toHaveBeenLastCalledWith('docs/linked.md', '/workspace/roami-promo')

    // FileView onOpenPath with absolute path outside projectDir -> ignored gracefully (no double-join)
    onOpenFile.mockClear()
    fireEvent.click(screen.getByTestId('fileview-open-outside'))
    expect(onOpenFile).not.toHaveBeenCalled()

    // Markdown link inside projectDir -> normalized to relative
    const specLink = await screen.findByRole('link', { name: 'Spec' })
    fireEvent.click(specLink)
    expect(onOpenFile).toHaveBeenLastCalledWith('docs/spec.md', '/workspace/roami-promo')

    // Markdown link outside projectDir -> ignored gracefully
    onOpenFile.mockClear()
    fireEvent.click(await screen.findByRole('link', { name: 'Outside' }))
    expect(onOpenFile).not.toHaveBeenCalled()
  })

  it('shows concise alert feedback when artifact approval fails instead of unhandled rejection (P2-4)', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/messages') {
        throw new Error('APPROVE_SEND_FAILED')
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.approve' }))
    await waitFor(() => {
      const alert = screen.getByRole('alert')
      expect(alert.textContent).toContain('APPROVE_SEND_FAILED')
    })
  })

  it('preserves group attachments and reply target when switching to a member pane and returning (P2-5)', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockResolvedValue({ data: snapshot })
    mocks.upload.mockResolvedValue({
      dir: '/workspace/roami-promo',
      saved: ['/workspace/roami-promo/notes.md'],
    })

    const { container } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Set reply target on message 1
    const main = screen.getByRole('main')
    fireEvent.click(within(main).getAllByRole('button', { name: 'swarm.v2.chat.replyAction' })[0])
    expect(screen.getByText('swarm.chat.replyingToAuthor name=Main')).toBeTruthy()

    // Upload an attachment in group chat
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    const file = new File(['content'], 'notes.md', { type: 'text/markdown' })
    fireEvent.change(fileInput, { target: { files: [file] } })
    await waitFor(() => expect(screen.getByText('notes.md')).toBeTruthy())

    // Switch to member XOps and back to Group Chat
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /XOps/ }))
    await waitFor(() => expect(screen.getByTestId('executor-session-chat')).toBeTruthy())

    fireEvent.click(within(nav).getByRole('button', { name: /swarm\.v2\.groupChat/ }))

    // Reply target and uploaded attachment chip are both still intact
    await waitFor(() => {
      expect(screen.getByText('swarm.chat.replyingToAuthor name=Main')).toBeTruthy()
      expect(screen.getByText('notes.md')).toBeTruthy()
    })
  })

  it('uses unified .tt-pill mode controls and direct recipient picker in GroupChat composer (P1-2/P1-6)', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/messages') {
        return {
          data: {
            id: 5,
            kind: 'direct',
            authorKind: 'human',
            authorMemberId: '',
            authorName: 'human',
            recipientMemberId: body?.recipientMemberId || '',
            body: body?.body,
            mentions: [],
            hopCount: 0,
            createdMs: 1700000012000,
          },
        }
      }
      return { data: {} }
    })

    const { container } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Mode switch uses .tt-pill buttons inside .swarm-v2-composer-mode (no custom .swarm-v2-mode-group)
    expect(container.querySelector('.swarm-v2-composer-mode .swarm-v2-mode-group')).toBeNull()
    const directModeBtn = screen.getByRole('button', { name: 'swarm.v2.member.modeDirect' })
    expect(directModeBtn.className).toContain('tt-pill')

    // Switch to direct mode, pick XOps via compact .tt-pill.sel native select, and send
    fireEvent.click(directModeBtn)
    const recipientSelect = screen.getByLabelText<HTMLSelectElement>('swarm.v2.chat.directTarget')
    fireEvent.change(recipientSelect, { target: { value: 'mem-x' } })

    const textbox = screen.getByRole<HTMLTextAreaElement>('textbox', {
      name: 'swarm.v2.member.directPlaceholder name=XOps',
    })
    fireEvent.change(textbox, { target: { value: 'Direct ping to XOps' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.send' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/messages', {
        body: 'Direct ping to XOps',
        recipientMemberId: 'mem-x',
      })
    })
  })
})
