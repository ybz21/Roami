import { BaseAgent } from './base-agent'

export class PiAgent extends BaseAgent {
  constructor() {
    super('pi')
  }

  override displayName(): string {
    return this.descriptor()?.displayName || 'Pi'
  }

  override hasRenderedChat(): boolean {
    return this.descriptor()?.capabilities?.transcript ?? true
  }

  override legacyTranscriptRoute(): string {
    return 'pi-transcript'
  }
}
