import { useState, type ReactNode } from 'react'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { currentNodeId, useCurrentNodeId } from '../cluster/node-url'
import { refreshSessionLists } from '../sessions/native-session-list'
import { swarmActionErrorKey } from './swarm-action-error'

export default function SwarmSessionRecovery({ swarmId, status, refresh, children, inline = false, compact = false }: {
  swarmId?: string; status: string; refresh?: () => void | Promise<void>; children?: ReactNode; inline?: boolean; compact?: boolean
}) {
  const { t } = useI18n(), node = useCurrentNodeId()
  const [busy, setBusy] = useState(false)
  const [feedback, setFeedback] = useState('')
  const [refreshPending, setRefreshPending] = useState(false)
  const recoverySwarm = refreshPending ? undefined : swarmId
  const recover = async () => {
    if (busy || currentNodeId() !== node) return
    setBusy(true)
    setFeedback('')
    let result = ''
    let recovered = refreshPending
    try {
      if (recoverySwarm) {
        const { data } = await api('POST', '/agent/swarms/' + encodeURIComponent(recoverySwarm) + '/recovery/run')
        recovered = data.status === 'ok'
        if (!recovered) {
          result = Array.isArray(data.steps) && data.steps.some(step => step?.code === 'SWARM_RECOVERY_EVIDENCE_PENDING')
            ? 'swarm.sessionRecovery.evidencePending' : 'swarm.pulse.recoveryBlocked'
        }
      }
    } catch {
      result = 'swarm.sessionRecovery.failed'
    }
    let refreshFailed = false
    try {
      if (currentNodeId() === node) {
        refreshSessionLists()
        await refresh?.()
      }
    } catch (cause) {
      refreshFailed = true
      const code = (cause as { apiError?: { code?: string } } | null)?.apiError?.code
      const mapped = swarmActionErrorKey(code)
      result ||= mapped || (recovered ? 'swarm.sessionRecovery.refreshAfterRecovery' : 'swarm.sessionRecovery.refreshFailed')
    } finally {
      setRefreshPending(recovered && refreshFailed)
      setFeedback(result || (recovered ? 'swarm.pulse.recoveryOk' : ''))
      setBusy(false)
    }
  }
  const action = recoverySwarm ? 'swarm.sessionRecovery.action' : 'agent.retry'
  const button = refresh && <button type="button" className="tt-act" disabled={busy} aria-busy={busy}
    aria-label={inline && busy ? t(action) : undefined} onClick={() => void recover()}>
    {t(busy ? (recoverySwarm ? 'swarm.sessionRecovery.working' : 'common.loading') : action)}
  </button>
  if (compact) return <span className="swarm-sys-notice-action">
    {button}
    {refresh && feedback && <span className="swarm-sys-notice-feedback" role="status">{t(feedback)}</span>}
  </span>
  if (inline) return <div className="swarm-chat-delivery-failed" role="alert">
    <span>{t(status)}</span>
    {children}
    {button}
    {refresh && feedback && <span role="status">{t(feedback)}</span>}
  </div>
  return <div className="swarm-note swarm-session-recovery">
    <p role="status">{t(feedback || status)}</p>
    <div className="swarm-detail-actions">
      {button}
      {children}
    </div>
  </div>
}
