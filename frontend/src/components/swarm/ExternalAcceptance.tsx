import { useState } from 'react'
import { App, Button, Input, Select } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { usePersistedViewState } from '../../view-state'
import { writePersisted } from '../../workspace-state'
import { nodeApi } from '../cluster/node-url'
import type { SwarmWork } from './swarm-protocol'

export default function ExternalAcceptance({ work, onAccepted }: { work: SwarmWork; onAccepted: () => Promise<void> }) {
  const { t } = useI18n(), { message } = App.useApp()
  const key = 'roami.swarm.acceptance:' + nodeApi('/agent/tasks/' + work.task_id) + ':' + work.revision
  const [selection, setSelection] = usePersistedViewState('swarm.acceptance:' + key, key, { target: '', artifactId: '' }, {
    policy: 'view',
    parse: raw => {
      try {
        const value = JSON.parse(raw)
        return { target: typeof value?.target === 'string' ? value.target : '', artifactId: typeof value?.artifactId === 'string' ? value.artifactId : '' }
      } catch { return { target: '', artifactId: '' } }
    },
    serialize: value => value.target || value.artifactId ? JSON.stringify(value) : null,
  })
  const { target, artifactId } = selection
  const setTarget = (value: string) => setSelection(previous => ({ ...previous, target: value }))
  const setArtifactId = (value: string) => setSelection(previous => ({ ...previous, artifactId: value }))
  const [busy, setBusy] = useState(false)
  const artifacts = work.evidence?.artifacts || []
  const accept = async () => {
    if (busy || !target.trim() || !artifacts.some(item => item.id === artifactId)) return
    setBusy(true)
    try {
      await api('POST', `/agent/tasks/${encodeURIComponent(work.task_id!)}/verify`, { accepted: true, revision: work.revision, runId: work.attempt?.runId, evidence: { artifactId, target: target.trim(), state: 'confirmed' } })
      setSelection({ target: '', artifactId: '' }); writePersisted(key, null); await onAccepted()
    } catch { message.error(t('swarm.managed.actionFailed')) } finally { setBusy(false) }
  }
  return <section className="swarm-external-acceptance">
    <p>{t('swarm.managed.externalAcceptance')}</p>
    <label>{t('swarm.managed.receipt')}<Select aria-label={t('swarm.managed.receipt')} value={artifactId || undefined} onChange={setArtifactId} disabled={busy} options={artifacts.map(item => ({ value: item.id, label: item.name }))} /></label>
    <label>{t('swarm.managed.externalTarget')}<Input aria-label={t('swarm.managed.externalTarget')} value={target} onChange={event => setTarget(event.target.value)} disabled={busy} /></label>
    <Button loading={busy} disabled={busy || !target.trim() || !artifacts.some(item => item.id === artifactId)} onClick={() => void accept()}>{t('agent.task.accept')}</Button>
  </section>
}
