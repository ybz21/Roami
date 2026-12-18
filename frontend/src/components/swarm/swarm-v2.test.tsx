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
    size: mocks.phone ? 'compact' : 'large',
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
        // Intentional raw catalog UUID to verify zero UUID leakage!
        model: '8262b57d-14d7-4f8c-9e01-123456789abc',
        sessionId: 'swv2-a7k9m2p4-main',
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
        executor: 'codex',
        model: 'roami/gpt-5.4',
        sessionId: 'swv2-a7k9m2p4-xops',
        paused: false,
        retired: false,
        lastError: '',
        runtimeState: 'working',
        unreadCount: 2,
        createdMs: 1700000002000,
        updatedMs: 1700000002000,
      },
      {
        id: 'mem-bili',
        name: 'BiliOps',
        role: 'member',
        mission: 'Prepare Bilibili demo video.',
        missionVersion: 1,
        executor: 'mcode',
        model: '',
        sessionId: '',
        paused: false,
        retired: false,
        lastError: 'mcode binary not found in PATH',
        runtimeState: 'offline',
        createdMs: 1700000003000,
        updatedMs: 1700000003000,
      },
    ],
    tasks: [
      {
        id: 'task-1',
        title: 'Publish launch thread',
        description: 'Review post copy and screenshots across X and Bilibili before final publish with strict privacy checks and clean workspace screenshots.',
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
        path: 'materials/launch-post.md',
        summary: 'Draft X launch post',
        sha256: 'deadbeef0123456789',
        bytes: 2048,
        createdMs: 1700000005000,
      },
    ],
    crons: [
      {
        id: 'cron-1',
        name: 'Morning recap',
        targetMemberId: 'mem-main',
        schedule: '0 9 * * *',
        timezone: 'UTC',
        runAtMs: 0,
        prompt: 'Morning recap',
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
        body: 'Hi @XOps please draft materials/launch-post.md, @human please review.',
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
      recipientMemberId: 'mem-bili',
      body: 'Idle check wake-up for storyboard review',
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

describe('SwarmV2Workspace finalized prototype alignment', () => {
  beforeEach(() => {
    localStorage.clear()
    mocks.phone = false
    mocks.reducedMotion = false
    mocks.api.mockReset()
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

  it('defaults to 待处理 (inbox) right tab, derives conversational artifact acceptance from chat, and shows confirmation record', async () => {
    const fixture = createFixtureSnapshot()
    setupDefaultApi(fixture)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    // Default right tab is 待处理 (inbox) with count badge (1 pending artifact + 2 waiting replies = 3)
    const inboxTab = await screen.findByRole('tab', { name: /swarm\.v2\.tab\.inbox/ })
    expect(inboxTab.getAttribute('aria-selected')).toBe('true')
    expect(screen.getByText('swarm.v2.inbox.pendingReview count=1')).toBeTruthy()
    expect(screen.getByText('swarm.v2.inbox.waitingReply count=2')).toBeTruthy()

    // Click 通过 in Inbox -> sends structured confirmation message into group chat
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.approveShort' }))

    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith(
        'POST',
        '/v2/swarms/sw-a7k9m2p4/messages',
        expect.objectContaining({
          body: expect.stringContaining('launch-post.md'),
        }),
      )
    })

    // Acceptance state flips purely from chat history!
    // Return a real Chinese/English acceptance message to verify derivation end-to-end
    const acceptedStream = makeControlledEventStream()
    mocks.openEventStream.mockResolvedValue(acceptedStream.response)
    cleanup()
    fixture.messages = [
      ...(fixture.messages as Record<string, unknown>[]),
      {
        id: 2,
        kind: 'group',
        authorKind: 'human',
        authorMemberId: '',
        authorName: 'human',
        recipientMemberId: '',
        body: '@XOps launch-post.md 可以，通过。',
        mentions: ['mem-x'],
        hopCount: 0,
        createdMs: 1700000010000,
      },
    ]
    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    await screen.findByText('swarm.v2.inbox.pendingReview count=0')
    expect(screen.getByText('swarm.v2.inbox.pendingReviewEmpty')).toBeTruthy()

    // Open 产物 tab -> click artifact -> open details drawer -> shows confirmation record
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.artifact/ }))
    const rightPanel = screen.getByRole('complementary', { name: 'swarm.v2.drawer.title' })
    fireEvent.click(within(rightPanel).getByRole('button', { name: /materials\/launch-post\.md/ }))
    expect(screen.getByTestId('shared-file-view').getAttribute('data-inline')).toBe('true')
    expect(screen.getByTestId('shared-file-view').getAttribute('data-tabbed')).toBe('true')
    expect(screen.getByTestId('shared-file-view').getAttribute('data-force-preview')).toBe('true')

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.artifact.details' }))
    expect(screen.getByText(/swarm\.v2\.artifact\.confirmedInChat/)).toBeTruthy()
  })

  it('supports all 7 executors, filters dynamic gateway models by executor, resolves UUIDs, shows 4-step handoff & timing choice, discards edits on cancel, and requires secondary confirmation to remove', async () => {
    const fixture = createFixtureSnapshot()
    let patchCalls: unknown[] = []
    let deleteCalls = 0
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: fixture }
      if (method === 'GET' && path.includes('/messages')) return { data: { messages: [], hasMore: false } }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/members/mem-x') {
        patchCalls.push(body)
        return {
          data: {
            ...(fixture.members as Record<string, unknown>[])[1],
            ...body,
            pendingExecutor: body?.switchMode === 'after_turn' ? body.executor : undefined,
          },
        }
      }
      if (method === 'DELETE' && path === '/v2/swarms/sw-a7k9m2p4/members/mem-x') {
        deleteCalls++
        return { data: {} }
      }
      return { data: {} }
    })

    const { container } = render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    // Verify raw UUID never leaks into sidebar or chat — resolved to friendly catalog display name!
    await screen.findByText('Roami Promo')
    expect(container.textContent).not.toContain('8262b57d-14d7-4f8c-9e01-123456789abc')
    expect(screen.getAllByText('Claude · Claude Opus 4.6').length).toBeGreaterThanOrEqual(2)

    // Sidebar group item shows latest message preview
    expect(screen.getByText(/Main: Hi @XOps please draft materials\/launch-post\.md/)).toBeTruthy()

    // Open XOps member pane -> open Settings drawer
    const nav = screen.getByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))

    const dialog = screen.getByRole('dialog')
    // All 7 executors rendered
    for (const label of ['Claude Code', 'Codex', 'MiniMax Code', 'OpenCode', 'Pi', 'Antigravity', 'Roami Native']) {
      expect(within(dialog).getByRole('radio', { name: label })).toBeTruthy()
    }

    // Initially codex -> only openai-responses model (gpt-5.4) is listed
    const modelSelect = within(dialog).getByLabelText('swarm.v2.config.model') as HTMLSelectElement
    expect(Array.from(modelSelect.options).map(o => o.value)).toEqual(['', 'roami/gpt-5.4'])

    // Unsaved edit -> cancel discards it cleanly
    const nameInput = within(dialog).getByLabelText('swarm.v2.config.name') as HTMLInputElement
    fireEvent.change(nameInput, { target: { value: 'UnsavedTempName' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'swarm.v2.config.cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()

    // Reopen -> name is restored to 'XOps'
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))
    const reopened = screen.getByRole('dialog')
    expect((within(reopened).getByLabelText('swarm.v2.config.name') as HTMLInputElement).value).toBe('XOps')

    // Switch executor codex -> claude: model list dynamically filters to anthropic-messages (opus-4.6)
    fireEvent.click(within(reopened).getByRole('radio', { name: 'Claude Code' }))
    const updatedSelect = within(reopened).getByLabelText('swarm.v2.config.model') as HTMLSelectElement
    expect(Array.from(updatedSelect.options).map(o => o.value)).toEqual(['', 'roami/opus-4.6'])

    // 4-step handoff plan + timing choice (working member) appear!
    expect(within(reopened).getByText('swarm.v2.config.step1BusyTitle')).toBeTruthy()
    expect(within(reopened).getByText('swarm.v2.config.step2Title')).toBeTruthy()
    expect(within(reopened).getByText('swarm.v2.config.step3Title')).toBeTruthy()
    expect(within(reopened).getByText('swarm.v2.config.step4Title')).toBeTruthy()

    const afterTurnRadio = within(reopened).getByRole('radio', { name: 'swarm.v2.config.switchAfterTurn' }) as HTMLInputElement
    expect(afterTurnRadio.checked).toBe(true)

    // Save with after_turn sends switchMode: 'after_turn' without immediate restart
    fireEvent.click(within(reopened).getByRole('button', { name: 'swarm.v2.config.switchAndSave' }))
    await waitFor(() => {
      expect(patchCalls).toHaveLength(1)
      expect(patchCalls[0]).toEqual(expect.objectContaining({
        executor: 'claude',
        switchMode: 'after_turn',
      }))
      expect((patchCalls[0] as Record<string, unknown>).restart).toBeUndefined()
    })

    // Secondary remove confirmation: 1st click arms, 2nd click deletes
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.settings' }))
    const rmDialog = screen.getByRole('dialog')
    fireEvent.click(within(rmDialog).getByRole('button', { name: 'swarm.v2.config.removeMember' }))
    expect(deleteCalls).toBe(0)
    fireEvent.click(within(rmDialog).getByRole('button', { name: 'swarm.v2.config.confirmRemoveMember name=XOps' }))
    await waitFor(() => expect(deleteCalls).toBe(1))
  })

  it('opens read-only 成员私信 audit view via GET ?kind=direct,tick,cron and preserves historical message executor snapshot', async () => {
    const fixture = createFixtureSnapshot()
    // Simulate Main later switching to codex while historical msg #1 was sent with claude
    ;(fixture.members as Record<string, unknown>[])[0].executor = 'codex'
    ;(fixture.members as Record<string, unknown>[])[0].model = 'roami/gpt-5.4'
    setupDefaultApi(fixture)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    // Historical message #1 retains its snapshot executor/model (Claude · Claude Opus 4.6), NOT Main's current Codex!
    await screen.findByText('Roami Promo')
    const msgEl = document.querySelector('[data-msg-id="1"]')!
    expect(within(msgEl as HTMLElement).getByText('Claude · Claude Opus 4.6')).toBeTruthy()

    // Switch filter to 成员私信 (read-only audit view)
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.chat\.filterMemberDM/ }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith(
        'GET',
        expect.stringContaining('/v2/swarms/sw-a7k9m2p4/messages?kind=direct%2Ctick%2Ccron'),
        undefined,
        undefined,
      )
    })

    // Displays audit messages and replaces composer with read-only note
    await screen.findByText(/Private handoff: replace screenshot/)
    expect(screen.getByText('swarm.v2.chat.dmAuditReadOnlyNote')).toBeTruthy()
    expect(screen.queryByRole('textbox')).toBeNull()
  })

  it('shows persistent pause banner, paused composer hint, and cron paused label when team is paused', async () => {
    const fixture = createFixtureSnapshot()
    ;(fixture.swarm as Record<string, unknown>).paused = true
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: fixture }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4') {
        return { data: { ...(fixture.swarm as Record<string, unknown>), paused: Boolean(body?.paused) } }
      }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/crons/cron-1') {
        return { data: { ...(fixture.crons as Record<string, unknown>[])[0], enabled: Boolean(body?.enabled) } }
      }
      return { data: { messages: [] } }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    // Persistent pause banner + paused composer placeholder
    await screen.findByText('swarm.v2.pausedBannerTitle')
    expect(screen.getByPlaceholderText('swarm.v2.pausedComposerPlaceholder')).toBeTruthy()

    // Open 定时 tab -> cron row displays 已随团队暂停 + muted expr + enable/disable switch calls PATCH /crons/:cid
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.schedule/ }))
    expect(screen.getAllByText(/swarm\.v2\.cron\.pausedWithTeam/).length).toBeGreaterThanOrEqual(2)
    expect(screen.getByText('0 9 * * *')).toBeTruthy()

    const toggle = screen.getByRole('switch', { name: 'swarm.v2.cron.toggle name=Morning recap' })
    fireEvent.click(toggle)
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4/crons/cron-1', { enabled: false })
    })

    // 1-click resume button in pause banner resumes team
    const banner = screen.getByText('swarm.v2.pausedBannerTitle').closest('.swarm-v2-pause-banner')!
    fireEvent.click(within(banner as HTMLElement).getByRole('button', { name: 'swarm.v2.resumeTeam' }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('PATCH', '/v2/swarms/sw-a7k9m2p4', { paused: false })
    })
  })

  it('opens member 1-on-1 direct chat by default and keeps composer visible below xterm ExecutorSessionChat when terminal is toggled open', async () => {
    const fixture = createFixtureSnapshot()
    setupDefaultApi(fixture)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    const nav = await screen.findByRole('navigation', { name: 'swarm.v2.membersNav' })
    fireEvent.click(within(nav).getByRole('button', { name: /^XOps/ }))

    // Default view is clean 1-on-1 direct chat (no mission banner, no xterm yet)
    expect(screen.queryByTestId('executor-session-chat')).toBeNull()
    expect(screen.queryByText('swarm.v2.member.missionLabel')).toBeNull()
    expect(screen.getByPlaceholderText('swarm.v2.member.directPlaceholder name=XOps')).toBeTruthy()

    // Toggle Terminal open -> mounts real ExecutorSessionChat AND keeps composer visible below!
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.member.terminalToggle' }))
    expect(screen.getByTestId('executor-session-chat').getAttribute('data-session-id')).toBe('swv2-a7k9m2p4-xops')
    const composer = screen.getByPlaceholderText('swarm.v2.member.directPlaceholder name=XOps')
    expect(composer).toBeTruthy()

    // Can still send a direct message while terminal is open
    fireEvent.change(composer, { target: { value: 'Check terminal output' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.send' }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('POST', '/v2/swarms/sw-a7k9m2p4/messages', {
        body: 'Check terminal output',
        recipientMemberId: 'mem-x',
      })
    })
  })

  it('mounts Three.js studio scene in 舞台 tab, respects reducedMotion via useLayout, removes 实时动态, and jumps to read-only 成员私信 on DM/tick click', async () => {
    mocks.reducedMotion = true
    const fixture = createFixtureSnapshot()
    setupDefaultApi(fixture)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    fireEvent.click(await screen.findByRole('tab', { name: /swarm\.v2\.tab\.stage/ }))

    await waitFor(() => {
      expect(mocks.studioCreate).toHaveBeenCalled()
    })
    // Motion button disabled when reducedMotion is true
    const motionBtn = screen.getByRole('button', { name: 'swarm.studio.motionOff' }) as HTMLButtonElement
    expect(motionBtn.disabled).toBe(true)

    // Only 协作交接 handoffs section rendered
    expect(screen.getByText('swarm.v2.stage.handoffsTitle')).toBeTruthy()

    // Clicking a DM handoff entry jumps directly to read-only 成员私信 audit view
    const dmHandoff = await screen.findByRole('button', { name: /Private handoff: replace screenshot/ })
    fireEvent.click(dmHandoff)
    await waitFor(() => {
      expect(screen.getByText('swarm.v2.chat.dmAuditReadOnlyNote')).toBeTruthy()
    })
  })

  it('labels offline members with @ 后唤醒 in @mention popover', async () => {
    const fixture = createFixtureSnapshot()
    setupDefaultApi(fixture)

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" />)

    await screen.findByText('Roami Promo')
    fireEvent.click(screen.getByRole('button', { name: 'swarm.chat.mentionMember' }))
    const listbox = screen.getByRole('listbox', { name: 'swarm.chat.mentionSuggestions' })
    const biliOpt = within(listbox).getByRole('option', { name: /BiliOps/ })
    expect(biliOpt.textContent).toContain('swarm.v2.mentionOfflineWake')
  })

  it('renders mobile sub-tabs with 待处理 badge and members drawer with Pause/Resume and Add Member actions', async () => {
    mocks.phone = true
    const fixture = createFixtureSnapshot()
    setupDefaultApi(fixture)
    const onBack = vi.fn()

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onBack={onBack} />)

    // Sub-tabs include 待处理 with live count badge
    const inboxTab = await screen.findByRole('tab', { name: /swarm\.v2\.tab\.inbox/ })
    expect(inboxTab.textContent).toContain('3')

    // Open mobile members drawer -> contains Pause Team & Add Member actions
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.membersNav' }))
    expect(screen.getByRole('button', { name: 'swarm.v2.pauseTeam' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'swarm.v2.addMember' })).toBeTruthy()

    // Switch to Tasks sub-tab on phone
    const backButtons = screen.getAllByRole('button', { name: 'common.back' })
    fireEvent.click(backButtons[backButtons.length - 1])
    fireEvent.click(screen.getByRole('tab', { name: /swarm\.v2\.tab\.tasks/ }))
    expect(screen.getByText('Publish launch thread')).toBeTruthy()
  })

  it('updates tasks in 任务 tab and normalizes absolute FileView paths for onOpenFile', async () => {
    const fixture = createFixtureSnapshot()
    const onOpenFile = vi.fn()
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/v2/swarms/sw-a7k9m2p4') return { data: fixture }
      if (method === 'PATCH' && path === '/v2/swarms/sw-a7k9m2p4/tasks/task-1') {
        return { data: { ...(fixture.tasks as Record<string, unknown>[])[0], ...body } }
      }
      return { data: { messages: [] } }
    })

    render(<SwarmV2Workspace swarmId="sw-a7k9m2p4" onOpenFile={onOpenFile} />)

    fireEvent.click(await screen.findByRole('tab', { name: /swarm\.v2\.tab\.tasks/ }))
    // Expand 3-line description
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.task.expandDesc' }))
    expect(screen.getByRole('button', { name: 'swarm.v2.task.collapseDesc' })).toBeTruthy()

    // Click deliverable pill -> opens Artifact detail preview
    fireEvent.click(screen.getByRole('button', { name: 'launch-post.md' }))
    fireEvent.click(screen.getByTestId('fileview-open-inside'))
    fireEvent.click(screen.getByTestId('fileview-open-outside'))
    expect(onOpenFile).toHaveBeenCalledTimes(1)
    expect(onOpenFile).toHaveBeenCalledWith('docs/linked.md', '/workspace/roami-promo')
  })

  it('applies incremental SSE events including switching state and cron.updated cleanly', () => {
    const base: SwarmV2Snapshot = {
      swarm: {
        id: 'sw-1',
        name: 'Team',
        projectId: 'p1',
        projectDir: '/tmp/p1',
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

    const withMember = applySwarmV2Event(base, {
      type: 'member.updated',
      payload: {
        member: {
          id: 'm1',
          name: 'XOps',
          role: 'member',
          executor: 'codex',
          runtimeState: 'switching',
          pendingExecutor: 'claude',
          switchStep: 2,
        },
      },
    })
    expect(withMember.members[0].state).toBe('switching')
    expect(withMember.members[0].pendingExecutor).toBe('claude')
    expect(withMember.members[0].switchStep).toBe(2)

    const withCron = applySwarmV2Event(withMember, {
      type: 'cron.created',
      payload: { cron: { id: 'c1', name: 'Daily', targetMemberId: 'm1', schedule: '0 9 * * *', prompt: 'Hi', enabled: true } },
    })
    const disabledCron = applySwarmV2Event(withCron, {
      type: 'cron.updated',
      payload: { cron: { id: 'c1', enabled: false } },
    })
    expect(disabledCron.crons[0].enabled).toBe(false)

    // Duplicate event preserves object reference
    expect(applySwarmV2Event(disabledCron, {
      type: 'cron.updated',
      payload: { cron: { id: 'c1', enabled: false } },
    })).toBe(disabledCron)
  })

  it('probeSwarmV2 detects v2 swarms and NewSwarmV2Modal creates a v2 team', async () => {
    mocks.api.mockResolvedValueOnce({ data: { swarm: { id: 'sw-v2' } } })
    expect(await probeSwarmV2('sw-v2')).toBe(true)

    mocks.api.mockRejectedValueOnce(Object.assign(new Error('not found'), { status: 404 }))
    expect(await probeSwarmV2('sw-missing')).toBe(false)

    const onCreated = vi.fn()
    mocks.api.mockResolvedValueOnce({
      data: {
        swarm: { id: 'sw-created', name: 'Launch', projectDir: '/tmp/proj', paused: false, archived: false },
        members: [],
        tasks: [],
        artifacts: [],
        crons: [],
        messages: [],
      },
    })
    render(<NewSwarmV2Modal open initialDir="/tmp/proj" onClose={vi.fn()} onDone={onCreated} />)
    fireEvent.change(screen.getByLabelText('swarm.v2.create.name'), { target: { value: 'Launch' } })
    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.create.submit' }))
    await waitFor(() => expect(onCreated).toHaveBeenCalledWith('sw-created'))
  })
})
