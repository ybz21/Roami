// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode, TextareaHTMLAttributes } from 'react'
import { createPortal } from 'react-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SwarmV2Workspace from './SwarmV2Workspace'
import { NewSwarmV2Modal } from './NewSwarmV2Modal'
import { applySwarmV2Event } from './useSwarmV2'
import { probeSwarmV2, type SwarmV2Snapshot } from './swarm-api'

const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  upload: vi.fn(),
  openEventStream: vi.fn(),
  phone: false,
  sizeOverride: null as 'compact' | 'medium' | 'expanded' | 'large' | null,
  reducedMotion: false,
  studioCreate: vi.fn(),
  studioUpdate: vi.fn(),
  studioMotion: vi.fn(),
  studioDispose: vi.fn(),
  gatewayModels: [
    {
      id: '8262b57d-14d7-4f8c-9e01-123456789abc',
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

vi.mock('./studio/studio-scene', () => ({
  createStudio: (...args: unknown[]) => {
    mocks.studioCreate(...args)
    return {
      update: mocks.studioUpdate,
      select: vi.fn(),
      highlight: vi.fn(),
      motion: mocks.studioMotion,
      dispose: mocks.studioDispose,
    }
  },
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
    size: mocks.sizeOverride ?? (mocks.phone ? 'compact' : 'large'),
    phone: mocks.phone,
    desktop: !mocks.phone,
    landscape: false,
    coarse: mocks.phone,
    keyboard: 0,
    reducedMotion: mocks.reducedMotion,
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

vi.mock('../chat/ExecutorSessionChat', () => ({
  default: ({
    sessionId,
    executor,
    storageKey,
    terminalOnly,
    actionsContainer,
    onSend,
  }: {
    sessionId: string
    executor: string
    storageKey?: string
    terminalOnly?: boolean
    actionsContainer?: HTMLElement | null
    onSend?: (text: string) => Promise<void>
  }) => (
    <div
      data-testid="executor-session-chat"
      data-session-id={sessionId}
      data-executor={executor}
      data-storage-key={storageKey || ''}
      data-terminal-only={String(Boolean(terminalOnly))}
      data-actions-suppressed={String(actionsContainer === null)}
      data-has-actions-container={String(Boolean(actionsContainer))}
    >
      {actionsContainer && createPortal(
        <button type="button" data-testid="mock-view-toggle">toggle</button>,
        actionsContainer,
      )}
      {onSend && (
        <button
          type="button"
          data-testid="mock-executor-send"
          onClick={() => void onSend('Direct ping to member').catch(() => {})}
        >
          send
        </button>
      )}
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
  message: { success: vi.fn(), error: vi.fn() },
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
  Dropdown: ({
    menu,
    children,
  }: {
    menu?: { items?: Array<{ key?: string; label?: ReactNode; onClick?: () => void }> }
    children?: ReactNode
  }) => (
    <span data-testid="mock-dropdown">
      {children}
      {menu?.items?.map(item => (
        <button key={item.key} type="button" role="menuitem" onClick={item.onClick}>
          {item.label}
        </button>
      ))}
    </span>
  ),
  Modal: Object.assign(
    ({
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
    {
      confirm: vi.fn((cfg: { onOk?: () => void | Promise<void> }) => { void cfg.onOk?.() }),
    },
  ),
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
    'aria-label': ariaLabel,
  }: {
    id?: string
    checked?: boolean
    disabled?: boolean
    onChange?: (checked: boolean) => void
    'aria-label'?: string
  }) => (
    <input
      id={id}
      aria-label={ariaLabel}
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
        mission: 'Coordinate campaign deliverables and review quality.',
        missionVersion: 1,
        executor: 'claude',
        model: '8262b57d-14d7-4f8c-9e01-123456789abc',
        sessionId: 'sess-main-1',
        paused: false,
        retired: false,
        lastError: '',
        runtimeState: 'idle',
        createdMs: 1700000001000,
        updatedMs: 1700000001000,
      },
      {
        id: 'mem-x',
        name: 'XOps',
        role: 'member',
        mission: 'Prepare X launch post and screenshots.',
        missionVersion: 1,
        executor: 'claude',
        model: 'roami/opus-4.6',
        sessionId: 'sess-x-1',
        paused: false,
        retired: false,
        lastError: '',
        runtimeState: 'working',
        unreadCount: 2,
        createdMs: 1700000002000,
        updatedMs: 1700000002000,
      },
      {
        id: 'mem-data',
        name: 'Analyst',
        role: 'member',
        mission: 'Track daily channel metrics.',
        missionVersion: 1,
        executor: 'codex',
        model: '',
        sessionId: '',
        paused: false,
        retired: false,
        lastError: 'codex binary not found in PATH',
        runtimeState: 'offline',
        createdMs: 1700000003000,
        updatedMs: 1700000003000,
      },
    ],
    tasks: [
      {
        id: 'task-1',
        title: 'Write launch thread',
        description: 'Review post copy and screenshots across X and Bilibili before final publish with strict privacy checks and clean workspace captures.',
        assigneeMemberId: 'mem-x',
        status: 'doing',
        needHuman: true,
        version: 1,
        createdBy: 'mem-main',
        createdMs: 1700000004000,
        updatedMs: 1700000004000,
      },
      {
        id: 'task-2',
        title: 'Compile FAQ notes',
        description: 'Collect LAN HTTPS questions.',
        assigneeMemberId: 'mem-main',
        status: 'todo',
        needHuman: false,
        version: 1,
        createdBy: 'mem-main',
        createdMs: 1700000004500,
        updatedMs: 1700000004500,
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
        sha256: 'deadbeef0123456789',
        bytes: 2048,
        createdMs: 1700000005000,
      },
    ],
    crons: [
      {
        id: 'cron-1',
        name: 'Daily check-in',
        targetMemberId: 'mem-main',
        schedule: '0 9 * * *',
        timezone: 'UTC',
        runAtMs: 0,
        prompt: 'Daily check-in',
        enabled: true,
        lastRunMs: 1700000001000,
        nextRunMs: 1700086400000,
        createdBy: 'human',
        createdMs: 1700000005000,
      },
    ],
    messages: [
      {
        id: 1,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        authorExecutor: 'claude',
        authorModel: 'roami/opus-4.6',
        recipientMemberId: '',
        body: 'Hi @XOps please draft materials/posts/launch-thread.md, @human will review.',
        mentions: ['mem-x', 'human'],
        hopCount: 0,
        createdMs: 1700000006000,
      },
    ],
  }
}

function createAuditFixture(): Record<string, unknown>[] {
  return [
    {
      id: 201,
      kind: 'direct',
      authorKind: 'member',
      authorMemberId: 'mem-main',
      authorName: 'Main',
      authorExecutor: 'claude',
      authorModel: 'roami/opus-4.6',
      recipientMemberId: 'mem-x',
      body: 'Private handoff: replace screenshot with clean workspace',
      mentions: [],
      hopCount: 0,
      createdMs: 1700000007000,
    },
    {
      id: 202,
      kind: 'tick',
      authorKind: 'member',
      authorMemberId: 'mem-main',
      authorName: 'Main',
      recipientMemberId: 'mem-data',
      body: 'Idle check wake-up for metrics review',
      mentions: [],
      hopCount: 0,
      createdMs: 1700000008000,
    },
  ]
}

function makeControlledEventStream() {
  let controller!: ReadableStreamDefaultController<Uint8Array>
  const encoder = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(ctrl) {
      controller = ctrl
    },
  })
  return {
    response: new Response(stream, {
      status: 200,
      headers: { 'Content-Type': 'text/event-stream' },
    }),
    push(eventName: string, payload: Record<string, unknown>) {
      controller.enqueue(encoder.encode(`event: ${eventName}\ndata: ${JSON.stringify(payload)}\n\n`))
    },
    close() {
      controller.close()
    },
  }
}

function setupDefaultApi(fixture: Record<string, unknown>, auditList = createAuditFixture()) {
  mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
    if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') {
      return { data: fixture }
    }
    if (method === 'GET' && path.startsWith('/v2/swarms/sw-a7k9m2p4/messages') && path.includes('kind=')) {
      return { data: { messages: auditList, hasMore: false } }
    }
    if (method === 'GET' && path.startsWith('/v2/swarms/sw-a7k9m2p4/messages') && path.includes('recipient=')) {
      return { data: { messages: [], hasMore: false } }
    }
    if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/messages') {
      return {
        data: {
          id: 99,
          kind: body?.recipientMemberId ? 'direct' : 'group',
          authorKind: 'human',
          authorMemberId: '',
          authorName: 'human',
          recipientMemberId: body?.recipientMemberId || '',
          body: body?.body || '',
          mentions: [],
          hopCount: 0,
          createdMs: 1700000099000,
        },
      }
    }
    return { data: {} }
  })
}

describe('SwarmV2Workspace regression & finalized UI suite', () => {
  beforeEach(() => {
    localStorage.clear()
    mocks.phone = false
    mocks.sizeOverride = null
    mocks.reducedMotion = false
    mocks.api.mockReset()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path.includes('/memory?')) return { data: { content: '# Team memory', sha256: 'memory-sha' } }
      if (method === 'PUT' && path.endsWith('/memory')) return { data: { content: '# Team memory', sha256: 'memory-sha' } }
      return { data: {} }
    })
    mocks.upload.mockReset()
    mocks.openEventStream.mockReset()
    mocks.studioCreate.mockReset()
    mocks.studioUpdate.mockReset()
    mocks.studioMotion.mockReset()
    mocks.studioDispose.mockReset()
    const stream = makeControlledEventStream()
    mocks.openEventStream.mockResolvedValue(stream.response)
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
  })

  // ── Restored & Adapted Original 22 Regression Tests ──

  it('1. renders @mentions in group chat and sends new group messages via unified composer', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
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

    const mentions = Array.from(container.querySelectorAll('.swarm-v2-mention')).map(el => el.textContent)
    expect(mentions).toEqual(['@XOps', '@human'])

    // Open unified + menu -> Mention popover in unified composer and pick XOps (no permanent pill bar above composer)
    fireEvent.click(screen.getByRole('button', { name: 'agent.composer.more' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'swarm.chat.mentionMember' }))
    const listbox = screen.getByRole('listbox', { name: 'swarm.chat.mentionSuggestions' })
    fireEvent.click(within(listbox).getByRole('option', { name: /@XOps/ }))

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

  it('2. hot-switches a member framework (claude -> codex) with immediate mode, remounts terminal, and updates mission', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'GET' && path.includes('/messages')) return { data: { messages: [], hasMore: false } }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/members/mem-x') {
        return {
          data: {
            ...(snapshot.members as Record<string, unknown>[])[1],
            executor: body?.executor ?? 'codex',
            model: body?.model ?? 'roami/gpt-5.4',
            mission: body?.mission ?? 'Own X growth and weekly recaps',
            missionVersion: 2,
            sessionId: 'sess-x-2',
            runtimeState: 'idle',
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))

    // Online member immediately mounts full ExecutorSessionChat (initial claude session)
    expect(screen.getByTestId('executor-session-chat').getAttribute('data-executor')).toBe('claude')
    expect(screen.getByTestId('executor-session-chat').getAttribute('data-session-id')).toBe('sess-x-1')
    expect(screen.getByTestId('executor-session-chat').getAttribute('data-terminal-only')).toBe('false')

    // Open Settings drawer
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))
    const dialog = screen.getByRole('dialog')

    // Hot-switch claude -> codex, select GPT-5.4, choose immediate switchMode, edit mission
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Codex' }))
    fireEvent.change(within(dialog).getByLabelText('swarm.v2.config.model'), { target: { value: 'roami/gpt-5.4' } })
    fireEvent.click(within(dialog).getByRole('radio', { name: 'swarm.v2.config.switchImmediate' }))
    fireEvent.change(within(dialog).getByLabelText('swarm.v2.config.mission'), {
      target: { value: 'Own X growth and weekly recaps' },
    })

    fireEvent.click(within(dialog).getByRole('button', { name: 'swarm.v2.config.switchAndSave' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4/members/mem-x', {
        executor: 'codex',
        model: 'roami/gpt-5.4',
        mission: 'Own X growth and weekly recaps',
        switchMode: 'immediate',
        restart: true,
      })
    })

    await waitFor(() => {
      const term = screen.getByTestId('executor-session-chat')
      expect(term.getAttribute('data-executor')).toBe('codex')
      expect(term.getAttribute('data-session-id')).toBe('sess-x-2')
    })
  })

  it('3. renders right-side artifact list & spacious detail FileView and invokes onOpenFile from Open in Files', async () => {
    const snapshot = createFixtureSnapshot()
    const onOpenFile = vi.fn()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onOpenFile={onOpenFile} />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.artifact/ }))
    const rightPanel = screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })
    expect(within(rightPanel).getByText('Launch thread draft v1')).toBeTruthy()

    // Click artifact row -> enters spacious detail preview with BackButton + FileView
    fireEvent.click(within(rightPanel).getByRole('button', { name: /materials\/posts\/launch-thread\.md/ }))
    const preview = screen.getByTestId('shared-file-view')
    expect(preview.getAttribute('data-path')).toBe('/workspace/roami-promo/materials/posts/launch-thread.md')
    expect(preview.getAttribute('data-inline')).toBe('true')
    expect(preview.getAttribute('data-tabbed')).toBe('true')
    expect(preview.getAttribute('data-force-preview')).toBe('true')

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.openInFiles' }))
    expect(onOpenFile).toHaveBeenCalledWith('materials/posts/launch-thread.md', '/workspace/roami-promo')

    // Back button returns cleanly to artifact list
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.backToList' }))
    expect(screen.queryByTestId('shared-file-view')).toBeNull()
  })

  it('4. updates task status (mark done & reopen) in the 任务 workboard tab', async () => {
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

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.tasks/ }))

    // Expand 3-line description
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.task.expandDesc' }))
    expect(screen.getByRole('button', { name: 'swarm.v2.task.collapseDesc' })).toBeTruthy()

    // Mark task-1 done
    const doneButtons = screen.getAllByRole('button', { name: 'swarm.v2.task.markDone' })
    fireEvent.click(doneButtons[0])

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4/tasks/task-1', {
        status: 'done',
      })
      expect(screen.getByRole('button', { name: 'swarm.v2.task.reopen' })).toBeTruthy()
    })
  })

  it('5. adds, toggles enable/disable, and deletes cron jobs in the 定时 tab', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/crons') {
        return {
          data: {
            id: 'cron-2',
            name: body?.name || '',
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
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/crons/cron-1') {
        return { data: { ...(snapshot.crons as Record<string, unknown>[])[0], enabled: body?.enabled } }
      }
      if (method === 'DELETE' && path === '/v2/swarms/sw-a7k9m2p4/crons/cron-1') {
        return { data: {} }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.schedule/ }))
    expect(screen.getAllByText('Daily check-in').length).toBeGreaterThanOrEqual(1)
    expect(screen.getByText('swarm.v2.cron.humanDaily time=09:00')).toBeTruthy()
    expect(screen.getByText('swarm.v2.cron.deliveryBadgeDirect')).toBeTruthy()

    // Open collapsible + 新建定时 form and add a one-shot delay cron
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.newButton' }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.freq.once' }))
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.afterMinutesPlaceholder'), { target: { value: '15' } })
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.promptPlaceholder'), {
      target: { value: 'Check comment replies' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.save' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/crons', {
        name: undefined,
        targetMemberId: 'mem-main',
        afterSeconds: 900,
        prompt: 'Check comment replies',
        deliveryMode: 'direct',
      })
      expect(screen.getAllByText('Check comment replies').length).toBeGreaterThanOrEqual(1)
    })

    // Toggle existing cron-1 enabled -> false via PATCH
    fireEvent.click(screen.getByRole('switch', { name: 'swarm.v2.cron.toggle name=Daily check-in' }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4/crons/cron-1', { enabled: false })
    })

    // Delete existing cron-1
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.delete: Daily check-in' }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('DELETE', '/v2/swarms/sw-a7k9m2p4/crons/cron-1')
      expect(screen.queryByText('Daily check-in')).toBeNull()
    })
  })

  it('6. displays single-point offline lastError without blocking teammates and allows manual start', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'GET' && path.includes('/messages')) return { data: { messages: [], hasMore: false } }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/members/mem-data/session') {
        return {
          data: {
            ...(snapshot.members as Record<string, unknown>[])[2],
            sessionId: 'sess-data-1',
            runtimeState: 'idle',
            lastError: '',
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^Analyst/ }))

    // Single-point error alert is shown without blocking chat
    const alert = screen.getByRole('alert')
    expect(alert.textContent).toContain('codex binary not found in PATH')

    // Offline member directly shows offline hint with Start session button (no ExecutorSessionChat or duplicate composer)
    expect(screen.getByText('swarm.v2.member.offlineHint')).toBeTruthy()
    expect(screen.queryByTestId('executor-session-chat')).toBeNull()
    expect(screen.queryByRole('textbox')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.start' }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/members/mem-data/session', {
        action: 'start',
      })
      expect(screen.getByTestId('executor-session-chat').getAttribute('data-session-id')).toBe('sess-data-1')
      expect(screen.queryByRole('alert')).toBeNull()
    })
  })

  it('7. toggles team pause and applies incremental SSE events cleanly', async () => {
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
      expect(screen.queryByText('swarm.v2.pausedBadge')).toBeNull()
      expect(screen.getByText('swarm.v2.pausedBannerTitle')).toBeTruthy()
      expect(screen.getAllByRole('button', { name: 'swarm.v2.resumeTeam' }).length).toBeGreaterThanOrEqual(2)
    })
  })

  it('8. applies all contract SSE events incrementally (including switching & cron.updated) and preserves references on duplicates', () => {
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
          model: 'roami/opus-4.6',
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

    const memberPayload = { ...base.members[0], runtimeState: 'switching', pendingExecutor: 'codex', switchStep: 2, updatedMs: 20 }
    const afterMember = applySwarmV2Event(base, { type: 'member.updated', payload: { member: memberPayload } })
    expect(afterMember.members[0].state).toBe('switching')
    expect(afterMember.members[0].pendingExecutor).toBe('codex')
    expect(afterMember.members[0].switchStep).toBe(2)
    expect(applySwarmV2Event(afterMember, { type: 'member.updated', payload: { member: memberPayload } })).toBe(afterMember)

    const taskPayload = { ...base.tasks[0], status: 'doing', needHuman: true, version: 2, updatedMs: 30 }
    const afterTask = applySwarmV2Event(afterMember, { type: 'task.updated', payload: { task: taskPayload } })
    expect(afterTask.tasks[0].status).toBe('doing')
    expect(afterTask.tasks[0].needHuman).toBe(true)
    expect(applySwarmV2Event(afterTask, { type: 'task.updated', payload: { task: taskPayload } })).toBe(afterTask)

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
    expect(applySwarmV2Event(afterArtifact, { type: 'artifact.created', payload: { artifact: artifactPayload } })).toBe(afterArtifact)

    const cronFiredPayload = { cronId: 'c1', lastRunMs: 1000, nextRunMs: 87400 }
    const afterCron = applySwarmV2Event(afterArtifact, { type: 'cron.fired', payload: cronFiredPayload })
    expect(afterCron.crons[0].lastRunMs).toBe(1000)
    expect(applySwarmV2Event(afterCron, { type: 'cron.fired', payload: cronFiredPayload })).toBe(afterCron)

    const afterCronUpdated = applySwarmV2Event(afterCron, { type: 'cron.updated', payload: { cron: { id: 'c1', enabled: false } } })
    expect(afterCronUpdated.crons[0].enabled).toBe(false)
    expect(applySwarmV2Event(afterCronUpdated, { type: 'cron.updated', payload: { cron: { id: 'c1', enabled: false } } })).toBe(afterCronUpdated)
  })

  it('9. keeps member direct chat view stable when member.state flips idle <-> working via SSE', async () => {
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
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^Main/ }))
    const initialHost = screen.getByTestId('executor-session-chat')
    expect(initialHost.getAttribute('data-session-id')).toBe('sess-main-1')
    expect(initialHost.getAttribute('data-terminal-only')).toBe('false')

    const updatedMain = {
      ...(snapshot.members as Record<string, unknown>[])[0],
      runtimeState: 'working',
      updatedMs: 1700000099000,
    }
    await act(async () => {
      pushSse(`event: member.updated\ndata: ${JSON.stringify({ member: updatedMain })}\n\n`)
    })

    await waitFor(() => {
      const nextHost = screen.getByTestId('executor-session-chat')
      expect(nextHost).toBe(initialHost)
      expect(nextHost.getAttribute('data-session-id')).toBe('sess-main-1')
    })
  })

  it('10. closes member settings drawer without sending an empty PATCH when no fields changed', async () => {
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))
    const dialog = screen.getByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'swarm.v2.config.save' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(mocks.api).not.toHaveBeenCalledWith('PATCH', expect.any(String), expect.anything())
  })

  it('11. surfaces errors for pause, loadEarlier, task create/update, and cron create/update/delete without unhandled rejections', async () => {
    const snapshot = createFixtureSnapshot()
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
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/tasks') throw new Error('TASK_CREATE_FAILED')
      if (method === 'PATCH' && path.startsWith('/v2/swarms/sw-a7k9m2p4/tasks/')) throw new Error('TASK_UPDATE_FAILED')
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/crons') throw new Error('CRON_CREATE_FAILED')
      if (method === 'PATCH' && path.startsWith('/v2/swarms/sw-a7k9m2p4/crons/')) throw new Error('CRON_UPDATE_FAILED')
      if (method === 'DELETE' && path.startsWith('/v2/swarms/sw-a7k9m2p4/crons/')) throw new Error('CRON_DELETE_FAILED')
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // 1. Pause error
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.pauseTeam' }))
    await waitFor(() => expect(screen.getByText(/PAUSE_DENIED/)).toBeTruthy())

    // 2. loadEarlier error
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.loadEarlier' }))
    await waitFor(() => expect(screen.getByText(/HISTORY_FAILED/)).toBeTruthy())

    // 3. Task create & update errors
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.tasks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.task.newButton' }))
    fireEvent.change(screen.getByLabelText('swarm.v2.task.titlePlaceholder'), { target: { value: 'New task' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.task.createSubmit' }))
    await waitFor(() => expect(screen.getByText(/TASK_CREATE_FAILED/)).toBeTruthy())

    fireEvent.click(screen.getAllByRole('button', { name: 'swarm.v2.task.markDone' })[0])
    await waitFor(() => expect(screen.getByText(/TASK_UPDATE_FAILED/)).toBeTruthy())

    // 4. Cron create, update & delete errors
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.schedule/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.newButton' }))
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.promptPlaceholder'), { target: { value: 'Ping team' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.save' }))
    await waitFor(() => expect(screen.getByText(/CRON_CREATE_FAILED/)).toBeTruthy())

    fireEvent.click(screen.getByRole('switch', { name: 'swarm.v2.cron.toggle name=Daily check-in' }))
    await waitFor(() => expect(screen.getByText(/CRON_UPDATE_FAILED/)).toBeTruthy())

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.delete: Daily check-in' }))
    await waitFor(() => expect(screen.getByText(/CRON_DELETE_FAILED/)).toBeTruthy())
  })

  it('12. shows reconnecting indicator on SSE drop, pauses when hidden, and cleans up on swarmId switch', async () => {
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
          if (callIndex === 1) closeFirstStream = () => controller.close()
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

    await act(async () => {
      closeFirstStream()
    })
    await waitFor(() => expect(screen.getByText('swarm.v2.reconnecting')).toBeTruthy())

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

    rerender(<SwarmV2Workspace swarmId="sw-second" />)
    await waitFor(() => expect(screen.getByText('Second Team')).toBeTruthy())
    expect(signals[1].aborted).toBe(true)
    expect(signals).toHaveLength(3)
  })

  it('13. probeSwarmV2 detects migrated v2 swarms and falls back cleanly on 404 or legacy payloads', async () => {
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

  it('14. NewSwarmV2Modal creates a v2 team with a Main member and reports its new id', async () => {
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

  it('15. supports inline artifact click, chat-first feedback draft, reply quote banner, and right-panel collapse/reopen', async () => {
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    expect(screen.getByTestId('voice-input-btn')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'agent.composer.more' }))
    expect(screen.getByRole('menuitem', { name: 'agent.composer.addFiles' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'agent.composer.more' }))

    // Click inline artifact card inside group chat -> opens Artifact detail preview
    const main = screen.getByRole('main')
    fireEvent.click(within(main).getByRole('button', { name: 'swarm.v2.artifact.open path=materials/posts/launch-thread.md' }))
    expect(screen.getByTestId('shared-file-view').getAttribute('data-path')).toBe(
      '/workspace/roami-promo/materials/posts/launch-thread.md',
    )

    // Chat-first artifact feedback prefills group chat composer mentioning the author
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.feedback' }))
    const groupBoxAfterFeedback = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'swarm.v2.groupPlaceholder' })
    expect(groupBoxAfterFeedback.value).toContain('@XOps ')
    expect(groupBoxAfterFeedback.value).toContain('launch-thread.md')

    // Return to group chat, click Reply on message 1, send quoted reply
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /swarm\.v2\.groupChat/ }))

    fireEvent.click(within(screen.getByRole('main')).getAllByRole('button', { name: 'swarm.v2.chat.replyAction' })[0])
    expect(screen.getByText('swarm.chat.replyingToAuthor name=Main')).toBeTruthy()

    const groupBox = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'swarm.v2.groupPlaceholder' })
    fireEvent.change(groupBox, { target: { value: 'Looks great, proceed.' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.send' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/messages', {
        body: expect.stringContaining('> @Main (#1):'),
      })
    })

    // Collapse right panel -> returns full width (0px) and shows reopen button
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.closeDrawer' }))
    expect(screen.queryByRole('complementary', { name: 'swarm.v2.drawer.title' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.openRightPanel' }))
    expect(screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })).toBeTruthy()
  })

  it('16. opens shared FileView and Three.js Collaboration Stage on phone via sub-tabs', async () => {
    mocks.phone = true
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByRole('tab', { name: /swarm\.v2\.tab\.chat/ })

    // Tapping inline artifact card opens shared FileView on phone
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.open path=materials/posts/launch-thread.md' }))
    expect(screen.getByTestId('shared-file-view').getAttribute('data-path')).toBe(
      '/workspace/roami-promo/materials/posts/launch-thread.md',
    )

    // Switch to Stage sub-tab on phone
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.stage/ }))
    expect(screen.getByRole('region', { name: 'swarm.v2.stage.title' })).toBeTruthy()
  })

  it('17. switches cleanly between online member ExecutorSessionChat and offline member empty state without duplicate composer', async () => {
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    const xopsHost = screen.getByTestId('executor-session-chat')
    expect(xopsHost.getAttribute('data-session-id')).toBe('sess-x-1')
    expect(xopsHost.getAttribute('data-storage-key')).toBe('roami.swarm.v2.member.view:/api/v2/swarms/sw-a7k9m2p4/members/mem-x')
    expect(screen.queryByPlaceholderText('swarm.v2.member.directPlaceholder name=XOps')).toBeNull()

    fireEvent.click(within(nav).getByRole('button', { name: /^Analyst/ }))
    expect(screen.queryByTestId('executor-session-chat')).toBeNull()
    expect(screen.getByText('swarm.v2.member.offlineHint')).toBeTruthy()
  })

  it('18. renders zero duplicate inner Back bar on phone GroupChat while keeping Members trigger on sub-tab bar and single Back bar inside member view', async () => {
    mocks.phone = true
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    const hostBack = vi.fn()
    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onBack={hostBack} />)
    await screen.findByRole('tab', { name: /swarm\.v2\.tab\.chat/ })

    // Outer app shell owns < 团队; GroupChat must NOT render a second inner Back bar
    expect(document.querySelector('.swarm-v2-mobile-head')).toBeNull()
    expect(screen.queryByRole('button', { name: 'common.back' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'swarm.v2.backToMembers' })).toBeNull()

    // Members drawer trigger sits directly on the single mobile sub-tab bar
    const membersTrigger = screen.getByRole('button', { name: 'swarm.v2.membersNav' })
    expect(membersTrigger.closest('.swarm-v2-mobile-bar')).not.toBeNull()

    // Opening a specific member renders the single member bar with < returning to GroupChat
    fireEvent.click(membersTrigger)
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    expect(document.querySelector('.swarm-v2-mobile-head')).not.toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.groupChat' }))
    expect(document.querySelector('.swarm-v2-mobile-head')).toBeNull()
    expect(hostBack).not.toHaveBeenCalled()
  })

  it('19. normalizes absolute FileView onOpenPath and Markdown links to project-relative paths before onOpenFile (P1-5)', async () => {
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
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onOpenFile={onOpenFile} />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // Open Artifact detail to test FileView onOpenPath normalization
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.artifact/ }))
    const rightPanel = screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })
    fireEvent.click(within(rightPanel).getByRole('button', { name: /materials\/posts\/launch-thread\.md/ }))

    fireEvent.click(screen.getByTestId('fileview-open-inside'))
    expect(onOpenFile).toHaveBeenLastCalledWith('docs/linked.md', '/workspace/roami-promo')

    onOpenFile.mockClear()
    fireEvent.click(screen.getByTestId('fileview-open-outside'))
    expect(onOpenFile).not.toHaveBeenCalled()

    // Markdown links inside vs outside projectDir
    fireEvent.click(await screen.findByRole('link', { name: 'Spec' }))
    expect(onOpenFile).toHaveBeenLastCalledWith('docs/spec.md', '/workspace/roami-promo')

    onOpenFile.mockClear()
    fireEvent.click(await screen.findByRole('link', { name: 'Outside' }))
    expect(onOpenFile).not.toHaveBeenCalled()
  })

  it('20. removes forced human approval buttons from Inbox and Artifact Detail while surfacing direct send errors', async () => {
    const snapshot = createFixtureSnapshot()
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/messages') {
        throw new Error('DIRECT_SEND_FAILED')
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    // No 待你验收 section or 通过 button in Inbox
    expect(screen.queryByText(/swarm\.v2\.inbox\.pendingReview/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'swarm.v2.artifact.approveShort' })).toBeNull()

    // No pending-review pill or 通过 button in 产物 list/detail; feedback remains available
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.artifact/ }))
    const rightPanel = screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })
    expect(within(rightPanel).queryByText('swarm.v2.artifact.pending')).toBeNull()
    fireEvent.click(within(rightPanel).getByRole('button', { name: /materials\/posts\/launch-thread\.md/ }))
    expect(within(rightPanel).queryByRole('button', { name: 'swarm.v2.artifact.approveShort' })).toBeNull()
    expect(within(rightPanel).getByRole('button', { name: 'swarm.v2.artifact.feedback' })).toBeTruthy()

    // Direct send failure inside ExecutorSessionChat surfaces alert without unhandled rejection
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    fireEvent.click(screen.getByTestId('mock-executor-send'))
    await waitFor(() => {
      expect(screen.getByRole('alert').textContent).toContain('DIRECT_SEND_FAILED')
    })
  })

  it('21. preserves group attachments and reply target when switching to a member pane and returning (P2-5)', async () => {
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)
    mocks.upload.mockResolvedValue({
      dir: '/workspace/roami-promo',
      saved: ['/workspace/roami-promo/notes.md'],
    })

    const { container } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const main = screen.getByRole('main')
    fireEvent.click(within(main).getAllByRole('button', { name: 'swarm.v2.chat.replyAction' })[0])
    expect(screen.getByText('swarm.chat.replyingToAuthor name=Main')).toBeTruthy()

    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    const file = new File(['content'], 'notes.md', { type: 'text/markdown' })
    fireEvent.change(fileInput, { target: { files: [file] } })
    await waitFor(() => expect(screen.getByText('notes.md')).toBeTruthy())

    // Switch to member XOps and back to Group Chat
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    expect(screen.getByTestId('executor-session-chat').getAttribute('data-session-id')).toBe('sess-x-1')

    fireEvent.click(within(nav).getByRole('button', { name: /swarm\.v2\.groupChat/ }))

    await waitFor(() => {
      expect(screen.getByText('swarm.chat.replyingToAuthor name=Main')).toBeTruthy()
      expect(screen.getByText('notes.md')).toBeTruthy()
    })
  })

  it('22. sends 1-on-1 direct messages from ExecutorSessionChat onSend without a duplicate external composer', async () => {
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await waitFor(() => expect(screen.getByText('Roami Promo')).toBeTruthy())

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))

    expect(screen.queryByRole('textbox')).toBeNull()
    fireEvent.click(screen.getByTestId('mock-executor-send'))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/messages', {
        body: 'Direct ping to member',
        recipientMemberId: 'mem-x',
      })
    })
  })

  // ── New Finalized Prototype Feature Component Tests ──

  it('23. defaults to 待处理 tab with only 等你回复 count (no 待你验收) and jumps to chat on reply click', async () => {
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    const inboxTab = await screen.findByRole('tab', { name: /swarm\.v2\.tab\.inbox/ })
    expect(inboxTab.getAttribute('aria-selected')).toBe('true')
    expect(inboxTab.textContent).toContain('2') // only 2 waiting replies, excluding pending artifacts
    expect(screen.queryByText(/swarm\.v2\.inbox\.pendingReview/)).toBeNull()
    expect(screen.getByText('swarm.v2.inbox.waitingReply count=2')).toBeTruthy()

    // Click 回复 on a waiting question -> focuses chat with @mention
    const rightPanel = screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })
    const replyButtons = within(rightPanel).getAllByRole('button', { name: 'swarm.v2.chat.replyAction' })
    fireEvent.click(replyButtons[0])
    const groupBox = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'swarm.v2.groupPlaceholder' })
    expect(groupBox.value).toContain('@Main ')
  })

  it('24. derives conversational artifact acceptance purely from chat history and renders confirmation record in details drawer', async () => {
    const snapshot = createFixtureSnapshot()
    snapshot.messages = [
      ...(snapshot.messages as Record<string, unknown>[]),
      {
        id: 2,
        kind: 'group',
        authorKind: 'human',
        authorMemberId: '',
        authorName: 'human',
        recipientMemberId: '',
        body: '@XOps launch-thread.md 可以，通过。',
        mentions: ['mem-x'],
        hopCount: 0,
        createdMs: 1700000010000,
      },
    ]
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    await screen.findByText('Roami Promo')

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.artifact/ }))
    const rightPanel = screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })
    fireEvent.click(within(rightPanel).getByRole('button', { name: /materials\/posts\/launch-thread\.md/ }))
    expect(within(rightPanel).getByText('swarm.v2.artifact.verified')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.details' }))
    expect(screen.getByText(/swarm\.v2\.artifact\.confirmedInChat/)).toBeTruthy()
  })

  it('25. renders all 7 executors, filters dynamic gateway models by capability, resolves catalog UUIDs, discards edits on cancel, and requires secondary confirm to remove', async () => {
    const snapshot = createFixtureSnapshot()
    let deleteCalls = 0
    mocks.api.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'GET' && path.includes('/messages')) return { data: { messages: [], hasMore: false } }
      if (method === 'DELETE' && path === '/v2/swarms/sw-a7k9m2p4/members/mem-x') {
        deleteCalls++
        return { data: {} }
      }
      return { data: {} }
    })

    const { container } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    // Zero raw catalog UUIDs leaked anywhere; sidebar shows friendly name and group latest preview
    expect(container.textContent).not.toContain('8262b57d-14d7-4f8c-9e01-123456789abc')
    expect(screen.getAllByText('Claude · Claude Opus 4.6').length).toBeGreaterThanOrEqual(2)
    expect(screen.getByText(/Main: Hi @XOps please draft materials\/posts\/launch-thread\.md/)).toBeTruthy()

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))

    const dialog = screen.getByRole('dialog')
    for (const label of ['Claude Code', 'Codex', 'MiniMax Code', 'OpenCode', 'Pi', 'Antigravity', 'Roami Native']) {
      expect(within(dialog).getByRole('radio', { name: label })).toBeTruthy()
    }

    // Claude filters to anthropic-messages; Codex filters to openai-responses
    const modelSelect = within(dialog).getByLabelText<HTMLSelectElement>('swarm.v2.config.model')
    expect(Array.from(modelSelect.options).map(o => o.value)).toEqual(['', 'roami/opus-4.6'])
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Codex' }))
    expect(Array.from(modelSelect.options).map(o => o.value)).toEqual(['', 'roami/gpt-5.4'])

    // Unsaved edits discarded on Cancel
    const nameInput = within(dialog).getByLabelText<HTMLInputElement>('swarm.v2.config.name')
    fireEvent.change(nameInput, { target: { value: 'TempUnsaved' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'swarm.v2.config.cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))
    const reopened = screen.getByRole('dialog')
    expect(within(reopened).getByLabelText<HTMLInputElement>('swarm.v2.config.name').value).toBe('XOps')

    // Secondary remove confirmation: 1st click arms, 2nd click calls DELETE
    fireEvent.click(within(reopened).getByRole('button', { name: 'swarm.v2.config.removeMember' }))
    expect(deleteCalls).toBe(0)
    fireEvent.click(within(reopened).getByRole('button', { name: 'swarm.v2.config.confirmRemoveMember name=XOps' }))
    await waitFor(() => expect(deleteCalls).toBe(1))
  })

  it('26. shows 4-step handoff plan, submits after_turn switchMode without immediate restart, renders switching/pendingExecutor state, and keeps historical authorExecutor snapshot', async () => {
    const snapshot = createFixtureSnapshot()
    // Main switched to codex later, while historical message #1 has claude snapshot
    ;(snapshot.members as Record<string, unknown>[])[0].executor = 'codex'
    ;(snapshot.members as Record<string, unknown>[])[0].model = 'roami/gpt-5.4'
    let patchBody: Record<string, unknown> | undefined
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'GET' && path.includes('/messages')) return { data: { messages: [], hasMore: false } }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/members/mem-x') {
        patchBody = body
        return {
          data: {
            ...(snapshot.members as Record<string, unknown>[])[1],
            runtimeState: 'switching',
            pendingExecutor: body?.executor,
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    // Historical message #1 retains snapshot (Claude · Claude Opus 4.6) even though Main is now Codex
    const msgEl = document.querySelector('[data-msg-id="1"]') as HTMLElement
    expect(within(msgEl).getByText('Claude · Claude Opus 4.6')).toBeTruthy()

    // Open working member XOps settings and select Codex with default after_turn timing
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))
    const dialog = screen.getByRole('dialog')

    fireEvent.click(within(dialog).getByRole('radio', { name: 'Codex' }))
    expect(within(dialog).getByText('swarm.v2.config.step1BusyTitle')).toBeTruthy()
    expect(within(dialog).getByText('swarm.v2.config.step2Title')).toBeTruthy()
    expect(within(dialog).getByText('swarm.v2.config.step3Title')).toBeTruthy()
    expect(within(dialog).getByText('swarm.v2.config.step4Title')).toBeTruthy()
    expect(within(dialog).getByRole<HTMLInputElement>('radio', { name: 'swarm.v2.config.switchAfterTurn' }).checked).toBe(true)

    fireEvent.click(within(dialog).getByRole('button', { name: 'swarm.v2.config.switchAndSave' }))
    await waitFor(() => {
      expect(patchBody).toEqual(expect.objectContaining({ executor: 'codex', switchMode: 'after_turn' }))
      expect(patchBody?.restart).toBeUndefined()
      expect(screen.getAllByText('swarm.v2.state.switching').length).toBeGreaterThanOrEqual(1)
      expect(screen.getAllByText('swarm.v2.state.pendingSwitch target=Codex').length).toBeGreaterThanOrEqual(1)
    })
  })

  it('27. loads read-only 成员私信 audit view via GET ?kind=direct,tick,cron and jumps there from 舞台 DM/tick handoffs while respecting reducedMotion', async () => {
    mocks.reducedMotion = true
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    // Open 舞台 tab -> Three.js studio mounts, reducedMotion disables motion button, only 协作交接 shown
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.stage/ }))
    await waitFor(() => expect(mocks.studioCreate).toHaveBeenCalled())
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'swarm.studio.motionOff' }).disabled).toBe(true)
    expect(screen.getByText('swarm.v2.stage.handoffsTitle')).toBeTruthy()

    // Clicking a DM handoff jumps directly to read-only 成员私信 audit view
    const dmHandoff = await screen.findByRole('button', { name: /Private handoff: replace screenshot/ })
    fireEvent.click(dmHandoff)

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith(
        'GET',
        expect.stringContaining('/v2/swarms/sw-a7k9m2p4/messages?kind=direct%2Ctick%2Ccron'),
        undefined,
        undefined,
      )
      expect(screen.getByText('swarm.v2.chat.dmAuditReadOnlyNote')).toBeTruthy()
      expect(screen.queryByRole('textbox')).toBeNull()
    })
  })

  it('28. renders full dual-mode ExecutorSessionChat with actionsContainer toggle in header and zero duplicate composer', async () => {
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    const nav = await screen.findByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))

    // Directly renders full ExecutorSessionChat (not terminalOnly) with no legacy terminal toggle
    expect(screen.queryByRole('button', { name: 'swarm.v2.member.terminalToggle' })).toBeNull()
    const host = screen.getByTestId('executor-session-chat')
    expect(host.getAttribute('data-session-id')).toBe('sess-x-1')
    expect(host.getAttribute('data-terminal-only')).toBe('false')
    expect(host.getAttribute('data-storage-key')).toBe('roami.swarm.v2.member.view:/api/v2/swarms/sw-a7k9m2p4/members/mem-x')
    expect(host.getAttribute('data-has-actions-container')).toBe('true')
    expect(host.getAttribute('data-actions-suppressed')).toBe('false')

    // Native view toggle is portaled into the member header slot beside Settings
    const header = document.querySelector('.swarm-v2-member-pane .swarm-v2-header-actions') as HTMLElement
    expect(within(header).getByTestId('mock-view-toggle')).toBeTruthy()
    expect(within(header).getByRole('button', { name: 'swarm.v2.member.settings' })).toBeTruthy()
    // Zero duplicate external composer below ExecutorSessionChat
    expect(screen.queryByRole('textbox')).toBeNull()
  })

  it('29. shows paused banner with 1-click resume, paused composer placeholder, and cron 已随团队暂停 when team is paused', async () => {
    const snapshot = createFixtureSnapshot()
    ;(snapshot.swarm as Record<string, unknown>).paused = true
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4') {
        return { data: { ...(snapshot.swarm as Record<string, unknown>), paused: Boolean(body?.paused) } }
      }
      return { data: { messages: [] } }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('swarm.v2.pausedBannerTitle')
    expect(screen.getByPlaceholderText('swarm.v2.pausedComposerPlaceholder')).toBeTruthy()

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.schedule/ }))
    expect(screen.getAllByText(/swarm\.v2\.cron\.pausedWithTeam/).length).toBeGreaterThanOrEqual(2)

    const banner = screen.getByText('swarm.v2.pausedBannerTitle').closest('.swarm-v2-pause-banner') as HTMLElement
    fireEvent.click(within(banner).getByRole('button', { name: 'swarm.v2.resumeTeam' }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4', { paused: false })
    })
  })

  it('30. labels offline members with @ 后唤醒 in mention popover and renders mobile 待处理 badge + members drawer Pause & Add Member actions', async () => {
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    fireEvent.click(screen.getByRole('button', { name: 'agent.composer.more' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'swarm.chat.mentionMember' }))
    const listbox = screen.getByRole('listbox', { name: 'swarm.chat.mentionSuggestions' })
    expect(within(listbox).getByRole('option', { name: /Analyst/ }).textContent).toContain('swarm.v2.mentionOfflineWake')

    // Mobile layout verification
    cleanup()
    mocks.phone = true
    mocks.openEventStream.mockResolvedValue(makeControlledEventStream().response)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onBack={vi.fn()} />)
    const inboxSubTab = await screen.findByRole('tab', { name: /swarm\.v2\.tab\.inbox/ })
    expect(inboxSubTab.textContent).toContain('2')

    // Open mobile members drawer -> Pause Team & Add Member actions are present
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.membersNav' }))
    expect(screen.getByRole('button', { name: 'swarm.v2.pauseTeam' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'swarm.v2.addMember' })).toBeTruthy()
  })

  it('31. renders human-readable fallback instead of raw 36-char UUID in ConfigModal when model is unresolved (P1-2)', async () => {
    const unresolvedUuid = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee'
    const snapshot = createFixtureSnapshot()
    ;(snapshot.members as Record<string, unknown>[])[1].model = unresolvedUuid
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))

    const dialog = screen.getByRole('dialog')
    const modelSelect = within(dialog).getByLabelText<HTMLSelectElement>('swarm.v2.config.model')
    expect(modelSelect.value).toBe(unresolvedUuid)
    const selectedOpt = Array.from(modelSelect.options).find(o => o.value === unresolvedUuid)
    expect(selectedOpt?.textContent).toBe('swarm.v2.config.modelConfiguredFallback')
    expect(dialog.textContent).not.toContain(unresolvedUuid)
  })

  it('32. hides member unreadCount blue badge from sidebar, shows waiting-reply pill and moves unread queue to ConfigModal', async () => {
    const snapshot = createFixtureSnapshot()
    ;(snapshot.members as Record<string, unknown>[])[0].unreadCount = 27
    ;(snapshot.members as Record<string, unknown>[])[1].unreadCount = 22
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    const mainRow = within(nav).getByRole('button', { name: /^Main/ })
    const xopsRow = within(nav).getByRole('button', { name: /^XOps/ })
    const analystRow = within(nav).getByRole('button', { name: /^Analyst/ })
    expect(nav.querySelector('.swarm-v2-unread-badge')).toBeNull()
    expect(mainRow.textContent).not.toContain('27')
    expect(xopsRow.textContent).not.toContain('22')

    // Main has an unanswered @human question and XOps has a needHuman task -> both show sidebar waitingReply pill; Analyst does not
    expect(mainRow.textContent).toContain('swarm.v2.sidebar.waitingReply')
    expect(xopsRow.textContent).toContain('swarm.v2.sidebar.waitingReply')
    expect(analystRow.textContent).not.toContain('swarm.v2.sidebar.waitingReply')

    // Opening ConfigModal for XOps displays the read-only unread queue count
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))
    const dialog = screen.getByRole('dialog')
    expect(dialog.textContent).toContain('swarm.v2.config.unreadQueue count=22')
  })

  it('32b. deduplicates artifacts by path in tab badge & list, keeping today expanded and earlier collapsed', async () => {
    const snapshot = createFixtureSnapshot()
    const now = Date.now()
    const yesterday = now - 36 * 60 * 60 * 1000
    snapshot.artifacts = [
      {
        id: 'art-old',
        taskId: 'task-1',
        memberId: 'mem-x',
        memberName: 'XOps',
        path: 'materials/posts/launch-thread.md',
        summary: 'Old draft',
        sha256: '111',
        bytes: 100,
        createdMs: yesterday,
      },
      {
        id: 'art-today',
        taskId: 'task-1',
        memberId: 'mem-x',
        memberName: 'XOps',
        path: '/workspace/roami-promo/materials/posts/launch-thread.md',
        summary: 'Latest draft',
        sha256: '222',
        bytes: 200,
        createdMs: now,
      },
      {
        id: 'art-earlier',
        taskId: 'task-2',
        memberId: 'mem-main',
        memberName: 'Main',
        path: 'docs/plan.md',
        summary: 'Old plan',
        sha256: '333',
        bytes: 300,
        createdMs: yesterday,
      },
    ]
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    // Badge shows deduped count 2 (not raw 3)
    const artifactTab = screen.getByRole('tab', { name: /swarm\.v2\.tab\.artifact/ })
    expect(artifactTab.textContent).toContain('2')
    fireEvent.click(artifactTab)

    const rightPanel = screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })
    expect(within(rightPanel).getByText('Latest draft')).toBeTruthy()
    expect(within(rightPanel).queryByText('Old draft')).toBeNull()

    // Earlier artifact is inside a collapsed <details>
    const details = rightPanel.querySelector('details.swarm-v2-art-earlier') as HTMLDetailsElement
    expect(details).toBeTruthy()
    expect(details.open).toBe(false)
    expect(details.textContent).toContain('swarm.v2.artifact.earlierGroup count=1')
    expect(details.textContent).toContain('plan.md')
  })

  it('33. dedupes in-flight loadAuditMessages requests, retries after transient failure, and renders switchStep & pendingModel (P2-4/P2-6)', async () => {
    const snapshot = createFixtureSnapshot()
    ;(snapshot.members as Record<string, unknown>[])[1].runtimeState = 'switching'
    ;(snapshot.members as Record<string, unknown>[])[1].switchStep = 2
    ;(snapshot.members as Record<string, unknown>[])[0].pendingModel = 'roami/gpt-5.4'

    let auditRequests = 0
    let resolveFirstAudit!: (val: unknown) => void
    mocks.api.mockImplementation((method: string, path: string) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return Promise.resolve({ data: snapshot })
      if (method === 'GET' && path.startsWith('/v2/swarms/sw-a7k9m2p4/messages') && path.includes('kind=')) {
        auditRequests++
        if (auditRequests === 1) {
          return new Promise(resolve => { resolveFirstAudit = resolve })
        }
        return Promise.resolve({ data: { messages: createAuditFixture(), hasMore: false } })
      }
      return Promise.resolve({ data: { messages: [], hasMore: false } })
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    // P2-6: switchStep (2/4) & pendingModel render cleanly in sidebar
    expect(screen.getByText('swarm.v2.state.switchingStep step=2 label=swarm.v2.switchStep.2')).toBeTruthy()
    expect(screen.getByText('swarm.v2.state.pendingSwitch target=GPT-5.4')).toBeTruthy()

    // P2-4: Trigger Stage tab + Member DMs tab concurrently -> deduped into 1 in-flight request!
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.stage/ }))
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.chat\.filterMemberDM/ }))
    expect(auditRequests).toBe(1)

    // Complete first request with a transient failure -> auditLoaded remains false so re-clicking retries
    await act(async () => {
      resolveFirstAudit(Promise.reject(new Error('TEMP_AUDIT_FAIL')))
    })

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.chat\.filterAll/ }))
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.chat\.filterMemberDM/ }))
    await waitFor(() => {
      expect(auditRequests).toBe(2)
      expect(screen.getAllByText(/Private handoff: replace screenshot/).length).toBeGreaterThanOrEqual(1)
    })
  })

  it('34. strips raw inline markdown across system lines, sidebar preview, inbox waiting replies, and stage handoffs', async () => {
    const snapshot = createFixtureSnapshot()
    snapshot.messages = [
      {
        id: 1,
        kind: 'system',
        authorKind: 'system',
        authorMemberId: '',
        authorName: 'system',
        recipientMemberId: '',
        body: 'XOps submitted **launch-thread.md** at `materials/posts/launch-thread.md`',
        mentions: [],
        hopCount: 0,
        createdMs: 1700000001000,
      },
      {
        id: 2,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        recipientMemberId: '',
        body: '# Update\n@human please confirm **hero copy** in `materials/posts/launch-thread.md` via [Brief](https://roami.dev)',
        mentions: ['human'],
        hopCount: 0,
        createdMs: 1700000006000,
      },
    ]
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    // 1. System line in group chat has zero raw ** or backticks
    const sysRow = document.querySelector('[data-msg-id="1"]') as HTMLElement
    expect(sysRow.textContent).toContain('XOps submitted launch-thread.md at materials/posts/launch-thread.md')
    expect(sysRow.textContent).not.toContain('**')
    expect(sysRow.textContent).not.toContain('`')

    // 2. Sidebar # 群聊 preview strips **, `, #, and [label](url)
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    const groupRow = within(nav).getByRole('button', { name: /swarm\.v2\.groupChat/ })
    expect(groupRow.textContent).toContain('Main: Update @human please confirm hero copy in materials/posts/launch-thread.md via Brief')
    expect(groupRow.textContent).not.toContain('**')
    expect(groupRow.textContent).not.toContain('`')

    // 3. 待处理 -> 等你回复 excerpt strips inline markdown
    const rightPanel = screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })
    expect(rightPanel.textContent).toContain('Update @human please confirm hero copy in materials/posts/launch-thread.md via Brief')
    expect(rightPanel.textContent).not.toContain('**')
    expect(rightPanel.textContent).not.toContain('`')

    // 4. 舞台 -> 协作交接 and live ticker strip inline markdown
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.stage/ }))
    const stage = screen.getByRole('region', { name: 'swarm.v2.stage.title' })
    expect(stage.textContent).toContain('Update @human please confirm hero copy in materials/posts/launch-thread.md via Brief')
    expect(stage.textContent).not.toContain('**')
    expect(stage.textContent).not.toContain('`')
  })

  it('35. opens right panel by default on expanded desktop and ignores stale legacy collapsed key', async () => {
    mocks.phone = false
    mocks.sizeOverride = 'expanded'
    localStorage.setItem('roami.swarm.v2.inspector.open', '0')
    localStorage.removeItem('roami.swarm.v2.right.open')
    const snapshot = createFixtureSnapshot()
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    expect(screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'swarm.v2.openRightPanel' })).toBeNull()
  })

  it('36. displays human-readable cron card with prompt preview and edits target/schedule/deliveryMode/prompt via PATCH', async () => {
    const snapshot = createFixtureSnapshot()
    snapshot.crons = [
      {
        id: 'cron-1',
        name: 'Morning sync',
        targetMemberId: 'mem-main',
        schedule: '0 10 * * *',
        timezone: 'Asia/Shanghai',
        runAtMs: 0,
        prompt: '**Check metrics**\\nReview blockers with team.',
        deliveryMode: 'direct',
        enabled: true,
        lastRunMs: 1700000001000,
        nextRunMs: 1700086400000,
        createdBy: 'human',
        createdMs: 1700000005000,
      },
    ]

    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/crons/cron-1') {
        return {
          data: {
            ...(snapshot.crons as Record<string, unknown>[])[0],
            ...body,
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.schedule/ }))
    expect(screen.getByText('Morning sync')).toBeTruthy()
    expect(screen.getByText('swarm.v2.cron.humanDaily time=10:00')).toBeTruthy()
    expect(screen.getByText('swarm.v2.cron.deliveryBadgeDirect')).toBeTruthy()
    expect(screen.getByText('Check metrics Review blockers with team.')).toBeTruthy()

    // Click edit button on card
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.edit: Morning sync' }))
    expect(screen.getByText('swarm.v2.cron.editTitle')).toBeTruthy()
    // Editing a recurring cron hides the one-shot option
    expect(screen.queryByRole('button', { name: 'swarm.v2.cron.freq.once' })).toBeNull()

    // Change target member to XOps, switch to weekdaysOnly at 09:30, deliveryMode=group, and update prompt
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.target'), { target: { value: 'mem-x' } })
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.timeLabel'), { target: { value: '09:30' } })
    fireEvent.click(screen.getByLabelText('swarm.v2.cron.weekdaysOnly'))
    fireEvent.click(screen.getByRole('button', { name: /swarm\.v2\.cron\.deliveryGroupTitle/ }))
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.promptPlaceholder'), {
      target: { value: 'Post daily status\nTag reviewers' },
    })

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.saveEdit' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4/crons/cron-1', {
        name: 'Morning sync',
        targetMemberId: 'mem-x',
        schedule: '30 9 * * 1-5',
        deliveryMode: 'group',
        prompt: 'Post daily status\nTag reviewers',
      })
      expect(screen.getByText('swarm.v2.cron.humanWeekdays time=09:30')).toBeTruthy()
      expect(screen.getByText('swarm.v2.cron.deliveryBadgeGroup')).toBeTruthy()
    })
  })

  it('37. creates a scheduled job using a one-click template chip in the humanized schedule form', async () => {
    const snapshot = createFixtureSnapshot()
    snapshot.crons = []
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'POST' && path === '/v2/swarms/sw-a7k9m2p4/crons') {
        return {
          data: {
            id: 'cron-tpl-1',
            name: body?.name || '',
            targetMemberId: body?.targetMemberId,
            schedule: body?.schedule || '',
            timezone: 'Asia/Shanghai',
            runAtMs: 0,
            prompt: body?.prompt,
            deliveryMode: body?.deliveryMode || 'direct',
            enabled: true,
            lastRunMs: 0,
            nextRunMs: 1700086400000,
            createdBy: 'human',
            createdMs: 1700000020000,
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.schedule/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.newButton' }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.tpl.mainMorning.chip' }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.save' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/crons', {
        name: 'swarm.v2.cron.tpl.mainMorning.name',
        targetMemberId: 'mem-main',
        schedule: '0 10 * * *',
        prompt: 'swarm.v2.cron.tpl.mainMorning.prompt',
        deliveryMode: 'direct',
      })
      expect(screen.getByText('swarm.v2.cron.humanDaily time=10:00')).toBeTruthy()
    })
  })

  it('38. renders literal \\n escape sequences in group chat messages as real line breaks', async () => {
    const snapshot = createFixtureSnapshot()
    snapshot.messages = [
      {
        id: 101,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-main',
        authorName: 'Main',
        authorExecutor: 'claude',
        authorModel: 'roami/opus-4.6',
        recipientMemberId: '',
        body: '纯文本第一行\\n纯文本第二行',
        mentions: [],
        hopCount: 0,
        createdMs: 1700000006000,
      },
      {
        id: 102,
        kind: 'group',
        authorKind: 'member',
        authorMemberId: 'mem-x',
        authorName: 'XOps',
        authorExecutor: 'claude',
        authorModel: 'roami/opus-4.6',
        recipientMemberId: '',
        body: '**结论如下**：\\n第一条进展\\n第二条进展',
        mentions: [],
        hopCount: 0,
        createdMs: 1700000007000,
      },
    ]
    setupDefaultApi(snapshot)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    const plainRow = document.querySelector('[data-msg-id="101"] .swarm-v2-msg-plain') as HTMLElement
    expect(plainRow).toBeTruthy()
    expect(plainRow.textContent).toBe('纯文本第一行\n纯文本第二行')
    expect(plainRow.textContent).not.toContain('\\n')

    const mdRow = document.querySelector('[data-msg-id="102"] .swarm-v2-prose') as HTMLElement
    expect(mdRow).toBeTruthy()
    expect(mdRow.textContent).not.toContain('\\n')
    expect(mdRow.querySelectorAll('br').length).toBeGreaterThanOrEqual(2)
  })

  it('39. shows read-only schedule notice when editing a one-shot cron and saves other fields without schedule', async () => {
    const snapshot = createFixtureSnapshot()
    snapshot.crons = [
      {
        id: 'cron-once-1',
        name: 'One-shot check',
        targetMemberId: 'mem-main',
        schedule: '',
        timezone: 'Asia/Shanghai',
        runAtMs: 1700001800000,
        prompt: 'Check deployment once',
        deliveryMode: 'direct',
        enabled: true,
        lastRunMs: 0,
        nextRunMs: 1700001800000,
        createdBy: 'human',
        createdMs: 1700000005000,
      },
    ]

    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: snapshot }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/crons/cron-once-1') {
        return {
          data: {
            ...(snapshot.crons as Record<string, unknown>[])[0],
            ...body,
          },
        }
      }
      return { data: {} }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)
    await screen.findByText('Roami Promo')

    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.schedule/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.edit: One-shot check' }))

    // Read-only notice is shown and editable delay/frequency controls are hidden
    expect(screen.getByText('swarm.v2.cron.oneShotEditReadonlyHint')).toBeTruthy()
    expect(screen.getByText('swarm.v2.cron.oneShotScheduledAt')).toBeTruthy()
    expect(screen.queryByLabelText('swarm.v2.cron.afterMinutesPlaceholder')).toBeNull()
    expect(screen.queryByRole('button', { name: 'swarm.v2.cron.freq.once' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'swarm.v2.cron.freq.daily' })).toBeNull()

    // Edit recipient, name, deliveryMode, and prompt
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.target'), { target: { value: 'mem-x' } })
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.namePlaceholder'), {
      target: { value: 'Updated one-shot' },
    })
    fireEvent.click(screen.getByRole('button', { name: /swarm\.v2\.cron\.deliveryGroupTitle/ }))
    fireEvent.change(screen.getByLabelText('swarm.v2.cron.promptPlaceholder'), {
      target: { value: 'Updated one-shot prompt' },
    })

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.cron.saveEdit' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4/crons/cron-once-1', {
        name: 'Updated one-shot',
        targetMemberId: 'mem-x',
        deliveryMode: 'group',
        prompt: 'Updated one-shot prompt',
      })
      expect(screen.getByText('Updated one-shot')).toBeTruthy()
    })
  })
})
