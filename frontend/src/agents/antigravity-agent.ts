import { BaseAgent, type ChatContext, type RenderPolicy } from './base-agent'

export class AntigravityAgent extends BaseAgent {
  constructor() {
    super('antigravity')
  }

  override displayName(): string {
    return this.descriptor()?.displayName || 'Antigravity CLI'
  }

  override hasRenderedChat(): boolean {
    return this.descriptor()?.capabilities?.transcript ?? true
  }

  override legacyTranscriptRoute(): string {
    return 'antigravity-transcript'
  }

  override renderPolicy(): RenderPolicy {
    return {
      ...super.renderPolicy(),
      allowImages: false,
    }
  }

  override emptyStateHint(ctx: ChatContext): string | undefined {
    if (!ctx.error) return undefined
    if (ctx.error === 'ANTIGRAVITY_TRANSCRIPT_PERMISSIONS') {
      return ctx.t ? ctx.t('chat.antigravityHistoryPermissions') : 'ANTIGRAVITY_TRANSCRIPT_PERMISSIONS'
    }
    return ctx.t ? ctx.t('chat.antigravityHistoryUnavailable') : ctx.error
  }
}
