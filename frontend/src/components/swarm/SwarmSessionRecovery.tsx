import { useState, type ReactNode } from 'react'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { currentNodeId, useCurrentNodeId } from '../cluster/node-url'
import { refreshSessionLists } from '../sessions/native-session-list'

export default function SwarmSessionRecovery({ swarmId, status, refresh, children }: {
  swarmId?: string; status: string; refresh?: () => void | Promise<void>; children?: ReactNode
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
    } catch {
      refreshFailed = true
      result ||= recovered ? 'swarm.sessionRecovery.refreshAfterRecovery' : 'swarm.sessionRecovery.refreshFailed'
    } finally {
      setRefreshPending(recovered && refreshFailed)
      setFeedback(result || (recovered ? 'swarm.pulse.recoveryOk' : ''))
      setBusy(false)
    }
  }
  return <div className="swarm-note swarm-session-recovery">
    <p role="status">{t(feedback || status)}</p>
    <div className="swarm-detail-actions">
      {refresh && <button type="button" className="tt-act" disabled={busy} onClick={() => void recover()}>
        {t(recoverySwarm ? (busy ? 'swarm.sessionRecovery.working' : 'swarm.sessionRecovery.action') : (busy ? 'common.loading' : 'agent.retry'))}
      </button>}
      {children}
    </div>
  </div>
}
