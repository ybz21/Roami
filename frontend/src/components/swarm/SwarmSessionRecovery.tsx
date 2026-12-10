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
  const recover = async () => {
    if (busy || currentNodeId() !== node) return
    setBusy(true)
    setFeedback('')
    let result = ''
    try {
      if (swarmId) {
        const { data } = await api('POST', '/agent/swarms/' + encodeURIComponent(swarmId) + '/recovery/run')
        if (data.status !== 'ok') {
          result = Array.isArray(data.steps) && data.steps.some(step => step?.code === 'SWARM_RECOVERY_EVIDENCE_PENDING')
            ? 'swarm.sessionRecovery.evidencePending' : 'swarm.pulse.recoveryBlocked'
        }
      }
    } catch {
      result = 'swarm.sessionRecovery.failed'
    }
    try {
      if (currentNodeId() === node) {
        refreshSessionLists()
        await refresh?.()
      }
    } catch {
      result ||= 'swarm.sessionRecovery.failed'
    } finally {
      setFeedback(result)
      setBusy(false)
    }
  }
  return <div className="swarm-note swarm-session-recovery">
    <p role="status">{t(feedback || status)}</p>
    <div className="swarm-detail-actions">
      {refresh && <button type="button" className="tt-act" disabled={busy} onClick={() => void recover()}>
        {t(busy ? 'swarm.sessionRecovery.working' : swarmId ? 'swarm.sessionRecovery.action' : 'agent.retry')}
      </button>}
      {children}
    </div>
  </div>
}
