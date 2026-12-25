import {
  BaseAgent,
  defaultComposerCapabilities,
  type ChatContext,
  type ComposerCapabilities,
  type ComposerPlusItem,
} from './base-agent'

export class NativeAgent extends BaseAgent {
  constructor() {
    super('native')
  }

  override displayName(): string {
    return this.descriptor()?.displayName || 'Roami'
  }

  override hasRenderedChat(): boolean {
    return this.descriptor()?.capabilities?.transcript ?? false
  }

  override composerCapabilities(ctx: ChatContext): ComposerCapabilities {
    const base = defaultComposerCapabilities(ctx)
    const extra: ComposerPlusItem[] = []
    if (ctx.onCompact) {
      extra.push({
        id: 'compact',
        group: 'action',
        label: ctx.t ? ctx.t('chat.compact') : 'Compact',
        onSelect: ctx.onCompact,
      })
    }
    return { ...base, plusItems: [...base.plusItems, ...extra] }
  }
}
