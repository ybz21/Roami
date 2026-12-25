import {
  BaseAgent,
  defaultComposerCapabilities,
  type ChatContext,
  type ComposerCapabilities,
  type ComposerPlusItem,
  type RenderPolicy,
} from './base-agent'

export class CodexAgent extends BaseAgent {
  constructor() {
    super('codex')
  }

  override displayName(): string {
    return this.descriptor()?.displayName || 'Codex'
  }

  override hasRenderedChat(): boolean {
    return this.descriptor()?.capabilities?.transcript ?? true
  }

  override legacyTranscriptRoute(): string {
    return 'codex-transcript'
  }

  override renderPolicy(): RenderPolicy {
    const caps = this.descriptor()?.capabilities
    return {
      allowImages: caps?.allowImages ?? true,
      supportsReasoningEffort: caps?.reasoningEffort ?? true,
      supportsPromptPanel: caps?.promptPanel ?? false,
      modeChoices: ['plan', 'default'],
    }
  }

  override composerCapabilities(ctx: ChatContext): ComposerCapabilities {
    const base = defaultComposerCapabilities(ctx)
    const extra: ComposerPlusItem[] = []
    if (ctx.onCycleMode) {
      extra.push({
        id: 'mode',
        group: 'turn',
        label: ctx.t ? ctx.t('chat.plus.mode') : 'Approval mode',
        value: ctx.mode,
        kbd: 'Shift+Tab',
        onSelect: ctx.onCycleMode,
      })
    }
    if (ctx.onCompact) {
      extra.push({
        id: 'compact',
        group: 'action',
        label: ctx.t ? ctx.t('chat.compact') : 'Compact',
        onSelect: ctx.onCompact,
      })
    }
    if (ctx.onReview) {
      extra.push({
        id: 'review',
        group: 'action',
        label: ctx.t ? ctx.t('chat.plus.review') : 'Review',
        onSelect: ctx.onReview,
      })
    }
    return { ...base, plusItems: [...base.plusItems, ...extra] }
  }
}
