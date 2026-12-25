import type { ReactNode } from 'react'
import { agentDefinition, type AgentDefinition } from '../agent-registry'
import type { Block, ConversationItem, CustomBlock, MessageAuthorBadge } from '../components/chat/types'

export type TranslateFn = (key: string, vars?: Record<string, string | number>) => string

export interface AgentCapabilities {
  driverMode?: 'term' | 'api'
  interactive?: boolean
  managed?: boolean
  pinsConvId?: boolean
  transcript?: boolean
  models?: boolean
  reasoningEffort?: boolean
  promptPanel?: boolean
  allowImages?: boolean
  canInstall?: boolean
}

export type AgentDescriptor = AgentDefinition & {
  capabilities?: AgentCapabilities
}

// ── Extension 1: Custom Block Registry ────────────────────────────────────────

export interface BlockRenderCtx {
  agentKind: string
  session?: string
  t?: TranslateFn
  onOpenFile?: (path: string, line?: number) => void
}

export type BlockRenderer = (block: CustomBlock, ctx: BlockRenderCtx) => ReactNode

export function fallbackCustomBlockText(block: CustomBlock): string {
  if (typeof block.fallbackText === 'string' && block.fallbackText.trim().length > 0) {
    return block.fallbackText
  }
  if (typeof block.payload === 'string' && block.payload.trim().length > 0) {
    return block.payload
  }
  if (block.payload !== undefined && block.payload !== null) {
    try {
      const serialized = JSON.stringify(block.payload)
      if (serialized && serialized !== '{}' && serialized !== '[]') {
        return `[${block.customType}] ${serialized}`
      }
    } catch {
      // Unserializable payloads degrade to the customType marker.
    }
  }
  return `[${block.customType}]`
}

// ── Extension 2: Tool Renderer Registry ───────────────────────────────────────

export interface ToolRenderCtx {
  name: string
  input?: string
  parsedInput?: unknown
  result?: Block
  t?: TranslateFn
  onOpenFile?: (path: string, line?: number) => void
}

export type ToolRenderer = (ctx: ToolRenderCtx) => ReactNode

// ── Extension 3: Message Header Badges & Footer Actions ───────────────────────

export interface MessageAction {
  id: string
  label: string
  icon?: ReactNode
  tone?: 'default' | 'danger' | 'ok'
  disabled?: boolean
  onTrigger: (item: ConversationItem) => void | Promise<void>
}

// ── Extension 4: Shell Slots ──────────────────────────────────────────────────

export interface ShellSlots {
  beforeStream?: ReactNode
  afterStream?: ReactNode
  aboveComposer?: ReactNode
  readOnlyBanner?: ReactNode
  emptyState?: ReactNode
}

// ── Extension 5: Composer Capabilities ────────────────────────────────────────

export type ComposerPlusGroup = 'add' | 'turn' | 'action'

export interface ComposerPlusItem {
  id: string
  group: ComposerPlusGroup
  icon?: ReactNode
  label: string
  value?: string
  dot?: string
  tone?: string
  kbd?: string
  disabled?: boolean
  pending?: boolean
  onSelect: () => void
}

export interface StatusChip {
  id: string
  label: string
  value?: string
  tone?: 'default' | 'accent' | 'ok' | 'warn' | 'danger'
  onClick?: () => void
}

export interface MentionCandidate {
  id: string
  label: string
  detail?: string
  kind?: 'file' | 'member' | 'skill'
}

export interface SlashCommand {
  name: string
  description?: string
  argsHint?: string
}

export interface FileUploadConfig {
  enabled: boolean
  accept?: string
  endpoint?: string
}

export interface ComposerCapabilities {
  plusItems: ComposerPlusItem[]
  settingsSlot?: ReactNode
  modelPicker?: ReactNode
  headerSlot?: ReactNode
  statusItems?: StatusChip[]
  mentions?: MentionCandidate[]
  slashCommands?: SlashCommand[]
  fileUpload?: FileUploadConfig
}

// ── Extension 6: Render Policy & Lifecycle Hooks ──────────────────────────────

export interface RenderPolicy {
  allowImages: boolean
  supportsReasoningEffort?: boolean
  supportsPromptPanel?: boolean
  modeChoices?: string[]
}

export interface ChatContext {
  session?: string
  t?: TranslateFn
  canGit?: boolean
  mode?: string
  uploading?: boolean
  error?: string
  onAddFiles?: () => void
  onOpenGit?: () => void
  onCycleMode?: () => void
  onCompact?: () => void
  onReview?: () => void
  onOpenFile?: (path: string, line?: number) => void
  onShowTerminal?: () => void
}

export interface ConversationExtension {
  blockRenderers: Record<string, BlockRenderer>
  toolRenderers: Record<string, ToolRenderer>
  preprocessMessages: (items: ConversationItem[]) => ConversationItem[]
  messageActions: (item: ConversationItem) => MessageAction[]
  authorBadges: (item: ConversationItem) => MessageAuthorBadge[]
  slots: ShellSlots
  composer: ComposerCapabilities
  renderPolicy: RenderPolicy
  resolveResourceUrl: (url: string) => string
}

export function defaultComposerCapabilities(ctx: ChatContext): ComposerCapabilities {
  const plusItems: ComposerPlusItem[] = []
  if (ctx.onAddFiles) {
    plusItems.push({
      id: 'files',
      group: 'add',
      label: ctx.t ? ctx.t('chat.uploadToCwd') : 'Files',
      disabled: ctx.uploading,
      onSelect: ctx.onAddFiles,
    })
  }
  if (ctx.canGit && ctx.onOpenGit) {
    plusItems.push({
      id: 'git',
      group: 'action',
      label: ctx.t ? ctx.t('git.title') : 'Git',
      onSelect: ctx.onOpenGit,
    })
  }
  return {
    plusItems,
    fileUpload: { enabled: true },
    slashCommands: [],
  }
}

// ── BaseAgent ─────────────────────────────────────────────────────────────────

export class BaseAgent {
  readonly kind: string

  constructor(kind: string) {
    this.kind = kind
  }

  descriptor(): AgentDescriptor | undefined {
    return agentDefinition(this.kind) as AgentDescriptor | undefined
  }

  displayName(): string {
    return this.descriptor()?.displayName || this.kind
  }

  hasRenderedChat(): boolean {
    return Boolean(this.descriptor()?.capabilities?.transcript)
  }

  accentColor(): string {
    return 'var(--accent)'
  }

  transcriptEndpoint(session: string): string {
    return `/sessions/${encodeURIComponent(session)}/transcript`
  }

  // Legacy per-kind transcript route suffix kept for gradual migration.
  legacyTranscriptRoute(): string | undefined {
    return undefined
  }

  // Extension 1: custom block renderers with automatic fallback degradation.
  blockRenderers(): Record<string, BlockRenderer> {
    return {}
  }

  renderCustomBlock(block: CustomBlock, ctx?: Partial<BlockRenderCtx>): ReactNode {
    const renderer = this.blockRenderers()[block.customType]
    if (renderer) {
      return renderer(block, { agentKind: this.kind, ...ctx })
    }
    return fallbackCustomBlockText(block)
  }

  // Extension 2: agent-specific tool renderers (unregistered tools fall back to generic ToolCard).
  toolRenderers(): Record<string, ToolRenderer> {
    return {}
  }

  // Extension 3: message header badges & footer actions.
  authorBadges(item: ConversationItem, _ctx?: ChatContext): MessageAuthorBadge[] {
    return item.author?.badges ?? []
  }

  messageActions(_item: ConversationItem, _ctx?: ChatContext): MessageAction[] {
    return []
  }

  // Extension 4: shell slots around stream and composer.
  shellSlots(_ctx: ChatContext): ShellSlots {
    return {}
  }

  // Extension 5: composer "+" menu and capabilities.
  composerCapabilities(ctx: ChatContext): ComposerCapabilities {
    const caps = defaultComposerCapabilities(ctx)
    const commands = this.slashCommands(ctx)
    return commands.length > 0 ? { ...caps, slashCommands: commands } : caps
  }

  // Extension 6: message preprocessing, render policy, resource URLs, slash commands, empty state.
  preprocessMessages(items: ConversationItem[]): ConversationItem[] {
    return items
  }

  renderPolicy(): RenderPolicy {
    const caps = this.descriptor()?.capabilities
    return {
      allowImages: caps?.allowImages ?? true,
      supportsReasoningEffort: caps?.reasoningEffort ?? false,
      supportsPromptPanel: caps?.promptPanel ?? false,
    }
  }

  resolveResourceUrl(url: string, _ctx?: ChatContext): string {
    return url
  }

  slashCommands(_ctx?: ChatContext): SlashCommand[] {
    return []
  }

  emptyStateHint(_ctx: ChatContext): string | undefined {
    return undefined
  }

  extension(ctx: ChatContext = {}): ConversationExtension {
    return {
      blockRenderers: this.blockRenderers(),
      toolRenderers: this.toolRenderers(),
      preprocessMessages: (items) => this.preprocessMessages(items),
      messageActions: (item) => this.messageActions(item, ctx),
      authorBadges: (item) => this.authorBadges(item, ctx),
      slots: this.shellSlots(ctx),
      composer: this.composerCapabilities(ctx),
      renderPolicy: this.renderPolicy(),
      resolveResourceUrl: (url) => this.resolveResourceUrl(url, ctx),
    }
  }
}

// ── AgentUIRegistry ───────────────────────────────────────────────────────────

export class AgentUIRegistry {
  private readonly registered = new Map<string, BaseAgent>()
  private readonly fallbacks = new Map<string, BaseAgent>()

  register(agent: BaseAgent): this {
    this.registered.set(agent.kind, agent)
    this.fallbacks.delete(agent.kind)
    return this
  }

  unregister(kind: string): boolean {
    this.fallbacks.delete(kind)
    return this.registered.delete(kind)
  }

  has(kind: string): boolean {
    return this.registered.has(kind)
  }

  list(): BaseAgent[] {
    return Array.from(this.registered.values())
  }

  kinds(): string[] {
    return Array.from(this.registered.keys())
  }

  // Unregistered kinds transparently fall back to a cached BaseAgent instance.
  get(kind: string): BaseAgent {
    const existing = this.registered.get(kind)
    if (existing) return existing
    let fallback = this.fallbacks.get(kind)
    if (!fallback) {
      fallback = new BaseAgent(kind)
      this.fallbacks.set(kind, fallback)
    }
    return fallback
  }
}
