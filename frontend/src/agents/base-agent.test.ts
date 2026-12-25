import { describe, expect, it, vi } from 'vitest'
import {
  AgentUIRegistry,
  AntigravityAgent,
  BaseAgent,
  ClaudeAgent,
  CodexAgent,
  MCodeAgent,
  NativeAgent,
  OpenCodeAgent,
  PiAgent,
  agentUI,
  fallbackCustomBlockText,
  type BlockRenderer,
  type ChatContext,
  type ComposerCapabilities,
  type MessageAction,
  type RenderPolicy,
  type ShellSlots,
  type SlashCommand,
  type ToolRenderer,
} from './index'
import {
  isCustomBlock,
  type CanonicalBlock,
  type ConversationItem,
  type CustomBlock,
  type MessageAuthorBadge,
} from '../components/chat/types'

describe('AgentUIRegistry default fallback', () => {
  it('registers all 7 built-in agents in agentUI', () => {
    expect(agentUI.kinds()).toEqual([
      'claude',
      'codex',
      'antigravity',
      'native',
      'opencode',
      'pi',
      'mcode',
    ])
    expect(agentUI.get('claude')).toBeInstanceOf(ClaudeAgent)
    expect(agentUI.get('codex')).toBeInstanceOf(CodexAgent)
    expect(agentUI.get('antigravity')).toBeInstanceOf(AntigravityAgent)
    expect(agentUI.get('native')).toBeInstanceOf(NativeAgent)
    expect(agentUI.get('opencode')).toBeInstanceOf(OpenCodeAgent)
    expect(agentUI.get('pi')).toBeInstanceOf(PiAgent)
    expect(agentUI.get('mcode')).toBeInstanceOf(MCodeAgent)
  })

  it('falls back to a cached BaseAgent for unregistered kinds', () => {
    const registry = new AgentUIRegistry()
    expect(registry.has('future-agent')).toBe(false)

    const first = registry.get('future-agent')
    const second = registry.get('future-agent')
    expect(first).toBeInstanceOf(BaseAgent)
    expect(first).toBe(second)
    expect(first.kind).toBe('future-agent')
    expect(first.displayName()).toBe('future-agent')
    expect(first.transcriptEndpoint('dev session/1')).toBe('/sessions/dev%20session%2F1/transcript')
    expect(first.accentColor()).toBe('var(--accent)')
  })

  it('replaces fallback when a subclass is registered and restores fallback on unregister', () => {
    class CustomCliAgent extends BaseAgent {
      constructor() {
        super('custom-cli')
      }
      override displayName(): string {
        return 'Custom CLI'
      }
    }

    const registry = new AgentUIRegistry()
    const fallbackBefore = registry.get('custom-cli')
    expect(fallbackBefore.displayName()).toBe('custom-cli')

    const custom = new CustomCliAgent()
    registry.register(custom)
    expect(registry.has('custom-cli')).toBe(true)
    expect(registry.get('custom-cli')).toBe(custom)
    expect(registry.get('custom-cli').displayName()).toBe('Custom CLI')

    expect(registry.unregister('custom-cli')).toBe(true)
    expect(registry.has('custom-cli')).toBe(false)
    const fallbackAfter = registry.get('custom-cli')
    expect(fallbackAfter).toBeInstanceOf(BaseAgent)
    expect(fallbackAfter).not.toBe(custom)
    expect(fallbackAfter.displayName()).toBe('custom-cli')
  })
})

describe('BaseAgent 6 extension points', () => {
  it('provides safe default implementations for all 6 extension points', () => {
    const agent = new BaseAgent('plain')
    const onAddFiles = vi.fn()
    const onOpenGit = vi.fn()
    const item: ConversationItem = {
      id: 'm1',
      role: 'assistant',
      author: { id: 'a1', name: 'Bot', badges: [{ label: 'DM', tone: 'swarm' }] },
      blocks: [{ kind: 'text', text: 'hello' }],
    }

    const ext = agent.extension({ canGit: true, onAddFiles, onOpenGit })
    expect(ext.blockRenderers).toEqual({})
    expect(ext.toolRenderers).toEqual({})
    expect(ext.preprocessMessages([item])).toEqual([item])
    expect(ext.messageActions(item)).toEqual([])
    expect(ext.authorBadges(item)).toEqual([{ label: 'DM', tone: 'swarm' }])
    expect(ext.slots).toEqual({})
    expect(ext.composer.plusItems.map((p) => p.id)).toEqual(['files', 'git'])
    expect(ext.composer.fileUpload).toEqual({ enabled: true })
    expect(ext.renderPolicy).toEqual({
      allowImages: true,
      supportsReasoningEffort: false,
      supportsPromptPanel: false,
    })
    expect(ext.resolveResourceUrl('/api/files/a.png')).toBe('/api/files/a.png')
  })

  it('supports overriding all 6 extension points in a subclass', () => {
    const customBlockFn = vi.fn<BlockRenderer>((block, ctx) => `rendered:${ctx.agentKind}:${block.customType}`)
    const customToolFn = vi.fn<ToolRenderer>((ctx) => `tool:${ctx.name}`)
    const actionTrigger = vi.fn()

    class FullCustomAgent extends BaseAgent {
      constructor() {
        super('full-custom')
      }

      // 1. BlockRegistry
      override blockRenderers(): Record<string, BlockRenderer> {
        return { 'custom.card': customBlockFn }
      }

      // 2. ToolRegistry
      override toolRenderers(): Record<string, ToolRenderer> {
        return { apply_patch: customToolFn }
      }

      // 3. Badges & Actions
      override authorBadges(item: ConversationItem): MessageAuthorBadge[] {
        return [...super.authorBadges(item), { label: 'verified', tone: 'ok' }]
      }

      override messageActions(_item: ConversationItem): MessageAction[] {
        return [{ id: 'save-memory', label: 'Save to memory', onTrigger: actionTrigger }]
      }

      // 4. Shell Slots
      override shellSlots(_ctx: ChatContext): ShellSlots {
        return {
          beforeStream: 'filter-bar',
          afterStream: 'pulse-bar',
          aboveComposer: 'outbox-panel',
          readOnlyBanner: 'read-only-notice',
        }
      }

      // 5. Composer Capabilities
      override composerCapabilities(ctx: ChatContext): ComposerCapabilities {
        return {
          ...super.composerCapabilities(ctx),
          statusItems: [{ id: 'ctx', label: 'Context', value: '42%', tone: 'ok' }],
          mentions: [{ id: 'u1', label: 'Lead', kind: 'member' }],
        }
      }

      // 6. Lifecycle Hooks & Render Policy
      override preprocessMessages(items: ConversationItem[]): ConversationItem[] {
        return items.filter((item) => item.blocks.length > 0)
      }

      override renderPolicy(): RenderPolicy {
        return {
          allowImages: false,
          supportsReasoningEffort: true,
          supportsPromptPanel: true,
          modeChoices: ['plan', 'default'],
        }
      }

      override resolveResourceUrl(url: string): string {
        return `/proxy${url}`
      }

      override slashCommands(): SlashCommand[] {
        return [{ name: '/review', description: 'Run code review' }]
      }
    }

    const agent = new FullCustomAgent()
    const item: ConversationItem = {
      id: 'm1',
      role: 'assistant',
      author: { id: 'a1', name: 'Worker', badges: [{ label: 'FE', tone: 'accent' }] },
      blocks: [{ kind: 'text', text: 'done' }],
    }
    const emptyItem: ConversationItem = { id: 'm2', role: 'system', blocks: [] }

    const ext = agent.extension({})
    expect(agent.renderCustomBlock({ kind: 'custom', customType: 'custom.card', payload: { ok: true } }))
      .toBe('rendered:full-custom:custom.card')
    expect(ext.toolRenderers.apply_patch({ name: 'apply_patch' })).toBe('tool:apply_patch')
    expect(ext.authorBadges(item)).toEqual([
      { label: 'FE', tone: 'accent' },
      { label: 'verified', tone: 'ok' },
    ])
    const actions = ext.messageActions(item)
    expect(actions).toHaveLength(1)
    actions[0].onTrigger(item)
    expect(actionTrigger).toHaveBeenCalledWith(item)
    expect(ext.slots).toEqual({
      beforeStream: 'filter-bar',
      afterStream: 'pulse-bar',
      aboveComposer: 'outbox-panel',
      readOnlyBanner: 'read-only-notice',
    })
    expect(ext.composer.statusItems).toEqual([{ id: 'ctx', label: 'Context', value: '42%', tone: 'ok' }])
    expect(ext.composer.mentions).toEqual([{ id: 'u1', label: 'Lead', kind: 'member' }])
    expect(ext.composer.slashCommands).toEqual([{ name: '/review', description: 'Run code review' }])
    expect(ext.preprocessMessages([item, emptyItem])).toEqual([item])
    expect(ext.renderPolicy).toEqual({
      allowImages: false,
      supportsReasoningEffort: true,
      supportsPromptPanel: true,
      modeChoices: ['plan', 'default'],
    })
    expect(ext.resolveResourceUrl('/img.png')).toBe('/proxy/img.png')
  })
})

describe('Custom block fallback degradation and canonical blocks', () => {
  it('degrades unregistered custom blocks safely without throwing', () => {
    const agent = new BaseAgent('plain')

    const withFallback: CustomBlock = {
      kind: 'custom',
      customType: 'swarm.artifact_card',
      payload: { path: 'docs/report.md' },
      fallbackText: 'Artifact ready: docs/report.md',
    }
    expect(agent.renderCustomBlock(withFallback)).toBe('Artifact ready: docs/report.md')

    const withStringPayload: CustomBlock = {
      kind: 'custom',
      customType: 'native.session_reply',
      payload: 'Reply delivered',
    }
    expect(agent.renderCustomBlock(withStringPayload)).toBe('Reply delivered')

    const withObjectPayload: CustomBlock = {
      kind: 'custom',
      customType: 'myagent.sql_table',
      payload: { rows: 3 },
    }
    expect(agent.renderCustomBlock(withObjectPayload)).toBe('[myagent.sql_table] {"rows":3}')

    const circular: Record<string, unknown> = {}
    circular.self = circular
    const withCircularPayload: CustomBlock = {
      kind: 'custom',
      customType: 'myagent.circular',
      payload: circular,
    }
    expect(fallbackCustomBlockText(withCircularPayload)).toBe('[myagent.circular]')
    expect(agent.renderCustomBlock(withCircularPayload)).toBe('[myagent.circular]')
  })

  it('supports all 8 standard block categories + custom block + optional author on ConversationItem', () => {
    const blocks: CanonicalBlock[] = [
      { kind: 'text', text: 'Summary' },
      { kind: 'thinking', text: 'Reasoning...', label: 'Thought' },
      { kind: 'tool_use', id: 't1', name: 'Read', input: '{"path":"a.ts"}' },
      { kind: 'tool_result', toolUseId: 't1', text: 'file content', isError: false },
      { kind: 'attachment', id: 'att1', name: 'spec.png', url: '/files/spec.png', mimeType: 'image/png', sizeBytes: 1024 },
      { kind: 'quote', author: 'Alice', excerpt: 'Please check', targetId: 'm0' },
      { kind: 'question', prompt: 'Proceed?', options: [{ label: 'Yes', description: 'Continue' }], answered: 'Yes' },
      { kind: 'status', state: 'completed', title: 'Build passed', detail: '0 errors' },
      { kind: 'notice', tone: 'info', title: 'Context compacted', collapsible: true },
      { kind: 'custom', customType: 'swarm.artifact_card', payload: { id: 'art-1' }, fallbackText: 'Artifact' },
    ]

    const item: ConversationItem = {
      id: 'msg-1',
      role: 'assistant',
      state: 'completed',
      author: { id: 'lead', name: 'Coordinator', role: 'Lead', agentKind: 'claude' },
      blocks,
    }

    expect(item.blocks).toHaveLength(10)
    expect(item.blocks.filter(isCustomBlock)).toHaveLength(1)
    expect(item.author?.role).toBe('Lead')
  })
})

describe('Built-in thin agent adapters', () => {
  it('ClaudeAgent groups local command records and declares mode/compact/review actions', () => {
    const claude = agentUI.get('claude')
    const grouped = claude.preprocessMessages([
      { id: 'c1', role: 'user', source: 'claude_local_command', sourcePromptId: 'p1', blocks: [{ kind: 'text', text: '/help' }] },
      { id: 'o1', role: 'assistant', source: 'claude_local_output', sourcePromptId: 'p1', blocks: [{ kind: 'text', text: 'help output' }] },
    ])
    expect(grouped).toHaveLength(1)
    expect(grouped[0].localRelated).toHaveLength(1)

    const caps = claude.composerCapabilities({
      canGit: true,
      mode: 'plan',
      onAddFiles: vi.fn(),
      onOpenGit: vi.fn(),
      onCycleMode: vi.fn(),
      onCompact: vi.fn(),
      onReview: vi.fn(),
    })
    expect(caps.plusItems.map((i) => i.id)).toEqual(['files', 'git', 'mode', 'compact', 'review'])
    expect(claude.renderPolicy().supportsPromptPanel).toBe(true)
    expect(claude.renderPolicy().modeChoices).toEqual(['plan', 'manual', 'auto', 'acceptEdits'])
  })

  it('CodexAgent exposes reasoning effort and 2-choice approval mode', () => {
    const codex = agentUI.get('codex')
    expect(codex.displayName()).toBe('Codex')
    expect(codex.legacyTranscriptRoute()).toBe('codex-transcript')
    expect(codex.renderPolicy().supportsReasoningEffort).toBe(true)
    expect(codex.renderPolicy().modeChoices).toEqual(['plan', 'default'])
  })

  it('AntigravityAgent disables inline images and maps permission empty-state hints', () => {
    const ag = agentUI.get('antigravity')
    expect(ag.renderPolicy().allowImages).toBe(false)
    expect(ag.emptyStateHint({})).toBeUndefined()
    expect(ag.emptyStateHint({ error: 'ANTIGRAVITY_TRANSCRIPT_PERMISSIONS', t: (k) => `i18n:${k}` }))
      .toBe('i18n:chat.antigravityHistoryPermissions')
    expect(ag.emptyStateHint({ error: 'NETWORK_ERROR', t: (k) => `i18n:${k}` }))
      .toBe('i18n:chat.antigravityHistoryUnavailable')
  })

  it('Native, OpenCode, Pi, and MCode adapters expose expected metadata', () => {
    const native = agentUI.get('native')
    expect(native.displayName()).toBe('Roami')
    expect(native.hasRenderedChat()).toBe(false)
    expect(native.composerCapabilities({ onCompact: vi.fn() }).plusItems.map((i) => i.id)).toEqual(['compact'])

    expect(agentUI.get('opencode').legacyTranscriptRoute()).toBe('opencode-transcript')
    expect(agentUI.get('pi').legacyTranscriptRoute()).toBe('pi-transcript')
    expect(agentUI.get('mcode').legacyTranscriptRoute()).toBe('mcode-transcript')
    expect(agentUI.get('mcode').displayName()).toBe('MiniMax Code')
  })
})
