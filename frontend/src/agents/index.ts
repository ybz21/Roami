import { AgentUIRegistry } from './base-agent'
import { AntigravityAgent } from './antigravity-agent'
import { ClaudeAgent } from './claude-agent'
import { CodexAgent } from './codex-agent'
import { MCodeAgent } from './mcode-agent'
import { NativeAgent } from './native-agent'
import { OpenCodeAgent } from './opencode-agent'
import { PiAgent } from './pi-agent'

export * from './base-agent'
export { AntigravityAgent } from './antigravity-agent'
export { ClaudeAgent } from './claude-agent'
export { CodexAgent } from './codex-agent'
export { MCodeAgent } from './mcode-agent'
export { NativeAgent } from './native-agent'
export { OpenCodeAgent } from './opencode-agent'
export { PiAgent } from './pi-agent'

export const agentUI = new AgentUIRegistry()
  .register(new ClaudeAgent())
  .register(new CodexAgent())
  .register(new AntigravityAgent())
  .register(new NativeAgent())
  .register(new OpenCodeAgent())
  .register(new PiAgent())
  .register(new MCodeAgent())
