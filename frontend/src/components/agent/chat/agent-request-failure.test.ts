import { expect, it } from 'vitest'
import { agentFailure, registerAgentFailureMapper } from './agent-request-failure'

const t = (key: string) => key
const mapped = { apiError: { code: 'PRODUCT_CODE' } }

it('uses a registered product mapper and releases it for generic failures', () => {
  const release = registerAgentFailureMapper(error => error?.apiError?.code === 'PRODUCT_CODE' ? 'product.mapped' : undefined)
  expect(agentFailure(mapped, t)).toBe('product.mapped')
  release()
  expect(agentFailure(mapped, t)).toBe('agent.requestFailed')
})

it('keeps the generic code mapping intact', () => {
  expect(agentFailure({ message: 'MODEL_NOT_CONFIGURED' }, t)).toBe('agent.models.unavailable')
  expect(agentFailure({ message: 'BRANCH_BUSY' }, t)).toBe('agent.busy')
})
