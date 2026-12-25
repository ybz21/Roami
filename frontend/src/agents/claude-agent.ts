import { groupClaudeLocalRecords } from '../components/chat/claude-local-records'
import type { ConversationItem } from '../components/chat/types'
import {
  BaseAgent,
  defaultComposerCapabilities,
  type ChatContext,
  type ComposerCapabilities,
  type ComposerPlusItem,
  type RenderPolicy,
} from './base-agent'

export class ClaudeAgent extends BaseAgent {
  constructor() {
    super('claude')
  }

  override displayName(): string {
    return this.descriptor()?.displayName || 'Claude'
  }

  override hasRenderedChat(): boolean {
    return this.descriptor()?.capabilities?.transcript ?? true
  }

  override legacyTranscriptRoute(): string {
    return 'transcript'
  }

  override preprocessMessages(items: ConversationItem[]): ConversationItem[] {
    return groupClaudeLocalRecords(items)
  }

  override renderPolicy(): RenderPolicy {
    const caps = this.descriptor()?.capabilities
    return {
      allowImages: caps?.allowImages ?? true,
      supportsReasoningEffort: caps?.reasoningEffort ?? false,
      supportsPromptPanel: caps?.promptPanel ?? true,
      modeChoices: ['plan', 'manual', 'auto', 'acceptEdits'],
    }
  }

  override composerCapabilities(ctx: ChatContext): ComposerCapabilities {
    const base = defaultComposerCapabilities(ctx)
    const extra: ComposerPlusItem[] = []
    if (ctx.onCycleMode) {
      extra.push({
        id: 'mode',
        group: 'turn',
        label: ctx.t ? ctx.t('chat.plus.mode') : 'Permission mode',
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
