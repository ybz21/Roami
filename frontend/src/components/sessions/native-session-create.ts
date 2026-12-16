import type { useI18n } from '../../i18n'
import { lifecycleRequestError } from './session-lifecycle'

export function sessionCreateError(error: unknown, t: ReturnType<typeof useI18n>['t']) {
  const failure = error as { apiError?: { code?: string }; message?: string } | null
  switch (failure?.apiError?.code || failure?.message) {
    case 'MODEL_NOT_CONFIGURED': return t('modelSelection.notConfigured')
    case 'MODEL_ROUTE_DISABLED': return t('modelSelection.disabled')
    case 'MODEL_ROLE_REQUIRES_BINDING': return t('agent.models.bindRoles')
    case 'AGENT_RUNTIME_UNAVAILABLE': return t('capabilities.error.AGENT_RUNTIME_UNAVAILABLE')
    default: return lifecycleRequestError(error, t)
  }
}
