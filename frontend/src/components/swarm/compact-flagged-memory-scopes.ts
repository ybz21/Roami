import { compactSwarmV2Memory, type SwarmV2MemoryScope } from './swarm-v2-api'

export async function compactFlaggedMemoryScopes(swarmId: string, items: { scope: SwarmV2MemoryScope; memberSlug?: string }[]) {
  for (const item of items) {
    await compactSwarmV2Memory(swarmId, item.scope, item.memberSlug)
  }
}
