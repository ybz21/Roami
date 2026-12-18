import { useEffect, useId, useState } from 'react'
import { Button, Input, Modal, Select, Switch } from 'antd'
import { agentName, isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import { AgentLogo } from '../../icons'
import { DirPicker } from '../sessions/DirPicker'
import {
  SWARM_V2_EXECUTORS,
  createSwarmV2,
  type SwarmV2Executor,
} from './swarm-v2-api'
import './swarm-v2.css'

type Props = {
  open: boolean
  initialDir?: string
  projectId?: string
  onClose: () => void
  onDone: (swarmId?: string) => void
}

function executorLabel(kind: string): string {
  return kind === 'claude' ? 'Claude Code' : agentName(kind)
}

export function NewSwarmV2Modal({ open, initialDir, projectId, onClose, onDone }: Props) {
  const { t } = useI18n()
  const nameId = useId()
  const dirId = useId()
  const executorId = useId()
  const missionId = useId()
  const startNowId = useId()

  const [name, setName] = useState('')
  const [projectDir, setProjectDir] = useState(initialDir || '')
  const [executor, setExecutor] = useState<SwarmV2Executor>('claude')
  const [mission, setMission] = useState('')
  const [startNow, setStartNow] = useState(false)
  const [pickingDir, setPickingDir] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!open) return
    setName('')
    setProjectDir(initialDir || '')
    setExecutor('claude')
    setMission('')
    setStartNow(false)
    setError('')
    setSaving(false)
  }, [open, initialDir])

  const canCreate = Boolean(name.trim() && projectDir.trim()) && !saving

  const handleSubmit = async () => {
    const trimmedName = name.trim()
    const trimmedDir = projectDir.trim()
    if (!trimmedName || !trimmedDir || saving) return
    setSaving(true)
    setError('')
    try {
      const snap = await createSwarmV2({
        name: trimmedName,
        projectId: projectId || undefined,
        projectDir: trimmedDir,
        members: [
          {
            name: 'Main',
            role: 'main',
            mission: mission.trim(),
            executor,
            startNow,
          },
        ],
      })
      onClose()
      onDone(snap.swarm.id)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.create.failed', { reason }))
    } finally {
      setSaving(false)
    }
  }

  const executorOptions = SWARM_V2_EXECUTORS.map(kind => {
    const label = executorLabel(kind)
    return {
      value: kind,
      label: (
        <span className="swarm-v2-executor-opt">
          <span className="tt-agentmark" aria-hidden="true">
            <AgentLogo kind={isAgentKind(kind) ? kind : 'native'} size={14} />
          </span>
          <span>{label}</span>
        </span>
      ),
    }
  })

  return (
    <>
      <Modal
        open={open}
        title={t('swarm.v2.create.title')}
        onCancel={onClose}
        footer={null}
        destroyOnHidden
      >
        <form
          className="swarm-v2-form"
          onSubmit={event => {
            event.preventDefault()
            void handleSubmit()
          }}
        >
          <div className="swarm-v2-field">
            <label className="swarm-v2-field-label" htmlFor={nameId}>
              {t('swarm.v2.create.name')}
            </label>
            <Input
              id={nameId}
              value={name}
              maxLength={80}
              placeholder={t('swarm.v2.create.namePlaceholder')}
              disabled={saving}
              onChange={event => setName(event.target.value)}
            />
          </div>

          <div className="swarm-v2-field">
            <label className="swarm-v2-field-label" htmlFor={dirId}>
              {t('swarm.v2.create.projectDir')}
            </label>
            <div className="swarm-v2-inline-row">
              <Input
                id={dirId}
                style={{ flex: 1 }}
                value={projectDir}
                readOnly={Boolean(projectId && initialDir)}
                placeholder={t('swarm.v2.create.projectDirPlaceholder')}
                disabled={saving}
                onChange={event => setProjectDir(event.target.value)}
              />
              {!(projectId && initialDir) && (
                <button
                  type="button"
                  className="tt-act"
                  disabled={saving}
                  onClick={() => setPickingDir(true)}
                >
                  {t('common.browse')}
                </button>
              )}
            </div>
          </div>

          <div className="swarm-v2-field">
            <label className="swarm-v2-field-label" htmlFor={executorId}>
              {t('swarm.v2.create.mainExecutor')}
            </label>
            <Select
              id={executorId}
              value={executor}
              disabled={saving}
              onChange={value => setExecutor(value)}
              options={executorOptions}
            />
          </div>

          <div className="swarm-v2-field">
            <label className="swarm-v2-field-label" htmlFor={missionId}>
              {t('swarm.v2.create.mainMission')}
            </label>
            <Input.TextArea
              id={missionId}
              rows={3}
              value={mission}
              placeholder={t('swarm.v2.create.mainMissionPlaceholder')}
              disabled={saving}
              onChange={event => setMission(event.target.value)}
            />
          </div>

          <div className="swarm-v2-switch-row">
            <label className="swarm-v2-field-label" htmlFor={startNowId}>
              {t('swarm.v2.create.startMainNow')}
            </label>
            <Switch id={startNowId} checked={startNow} disabled={saving} onChange={setStartNow} />
          </div>

          {error && (
            <p className="swarm-v2-composer-error" role="alert">
              {error}
            </p>
          )}

          <div className="swarm-v2-modal-footer">
            <span />
            <div className="swarm-v2-modal-footer-right">
              <Button disabled={saving} onClick={onClose}>
                {t('swarm.v2.config.cancel')}
              </Button>
              <Button type="primary" htmlType="submit" loading={saving} disabled={!canCreate}>
                {t('swarm.v2.create.submit')}
              </Button>
            </div>
          </div>
        </form>
      </Modal>
      <DirPicker
        open={pickingDir}
        start={projectDir || undefined}
        onPick={value => {
          setProjectDir(value)
          setPickingDir(false)
        }}
        onClose={() => setPickingDir(false)}
      />
    </>
  )
}
