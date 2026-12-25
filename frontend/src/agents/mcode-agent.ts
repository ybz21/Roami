import { BaseAgent } from './base-agent'

export class MCodeAgent extends BaseAgent {
  constructor() {
    super('mcode')
  }

  override displayName(): string {
    return this.descriptor()?.displayName || 'MiniMax Code'
  }

  override hasRenderedChat(): boolean {
    return this.descriptor()?.capabilities?.transcript ?? true
  }

  override legacyTranscriptRoute(): string {
    return 'mcode-transcript'
  }
}
