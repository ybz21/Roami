import { BaseAgent } from './base-agent'

export class OpenCodeAgent extends BaseAgent {
  constructor() {
    super('opencode')
  }

  override displayName(): string {
    return this.descriptor()?.displayName || 'OpenCode'
  }

  override hasRenderedChat(): boolean {
    return this.descriptor()?.capabilities?.transcript ?? true
  }

  override legacyTranscriptRoute(): string {
    return 'opencode-transcript'
  }
}
