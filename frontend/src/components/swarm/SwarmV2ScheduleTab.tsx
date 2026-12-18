import { useState } from 'react'
import { Switch } from 'antd'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
  ClockIcon,
  PlusIcon,
  TrashIcon,
} from '../../icons'
import Timestamp from '../Timestamp'
import type {
  CreateSwarmV2CronRequest,
  SwarmV2Cron,
  SwarmV2Member,
  UpdateSwarmV2CronRequest,
} from './swarm-v2-api'

type Props = {
  teamPaused: boolean
  crons: SwarmV2Cron[]
  members: SwarmV2Member[]
  memberById: Map<string, SwarmV2Member>
  onCreateCron: (req: CreateSwarmV2CronRequest) => Promise<void>
  onUpdateCron: (cronId: string, patch: UpdateSwarmV2CronRequest) => Promise<SwarmV2Cron>
  onDeleteCron: (cronId: string) => Promise<void>
}

export default function SwarmV2ScheduleTab({
  teamPaused,
  crons,
  members,
  memberById,
  onCreateCron,
  onUpdateCron,
  onDeleteCron,
}: Props) {
  const { t } = useI18n()
  const [formOpen, setFormOpen] = useState(false)
  const [mode, setMode] = useState<'cron' | 'once'>('cron')
  const [name, setName] = useState('')
  const [schedule, setSchedule] = useState('0 9 * * *')
  const [afterMinutes, setAfterMinutes] = useState('30')
  const [targetMemberId, setTargetMemberId] = useState('')
  const [prompt, setPrompt] = useState('')
  const [busy, setBusy] = useState(false)
  const [togglingId, setTogglingId] = useState<string | null>(null)
  const [error, setError] = useState('')

  const effectiveTarget = targetMemberId || members[0]?.id || ''

  const handleCreate = async () => {
    const trimmedPrompt = prompt.trim()
    if (!trimmedPrompt || !effectiveTarget || busy) return
    setBusy(true)
    setError('')
    try {
      if (mode === 'cron') {
        const expr = schedule.trim()
        if (!expr) return
        await onCreateCron({
          name: name.trim() || undefined,
          targetMemberId: effectiveTarget,
          schedule: expr,
          prompt: trimmedPrompt,
        })
      } else {
        const mins = Number.parseFloat(afterMinutes)
        if (!Number.isFinite(mins) || mins <= 0) return
        await onCreateCron({
          name: name.trim() || undefined,
          targetMemberId: effectiveTarget,
          afterSeconds: Math.round(mins * 60),
          prompt: trimmedPrompt,
        })
      }
      setName('')
      setPrompt('')
      setFormOpen(false)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setBusy(false)
    }
  }

  const handleToggle = async (cron: SwarmV2Cron, enabled: boolean) => {
    setTogglingId(cron.id)
    setError('')
    try {
      await onUpdateCron(cron.id, { enabled })
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setTogglingId(null)
    }
  }

  const handleDelete = async (cronId: string) => {
    setError('')
    try {
      await onDeleteCron(cronId)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setError(t('swarm.v2.actionFailed', { reason }))
    }
  }

  return (
    <div className="swarm-v2-schedule-tab">
      <div className="swarm-v2-guard-card">
        <div className="swarm-v2-guard-top">
          <span className="swarm-v2-guard-title">
            <ClockIcon size={14} />
            <span>{t('swarm.v2.cron.idleTickTitle')}</span>
          </span>
          <span className={`swarm-v2-st-pill ${teamPaused ? 'warn' : 'idle'}`}>
            {t(teamPaused ? 'swarm.v2.cron.pausedWithTeam' : 'swarm.v2.cron.guardActive')}
          </span>
        </div>
        <p className="swarm-v2-guard-desc">
          {t(teamPaused ? 'swarm.v2.cron.idleTickPausedDesc' : 'swarm.v2.cron.idleTickDesc')}
        </p>
      </div>

      <div className="swarm-v2-cron-head">
        <h3 className="swarm-v2-feed-sec-title">
          {t('swarm.v2.cron.listTitle', { count: crons.length })}
        </h3>
        <button
          type="button"
          className={`tt-act${formOpen ? ' on' : ''}`}
          onClick={() => setFormOpen(open => !open)}
        >
          <PlusIcon size={13} />
          <span>{t('swarm.v2.cron.newButton')}</span>
        </button>
      </div>

      {formOpen && (
        <form
          className="swarm-v2-inline-form is-boxed"
          onSubmit={event => {
            event.preventDefault()
            void handleCreate()
          }}
        >
          <div className="swarm-v2-f-row">
            <div className="swarm-v2-mode-group" role="group" aria-label={t('swarm.v2.cron.add')}>
              <button
                type="button"
                className="swarm-v2-mode-btn"
                aria-pressed={mode === 'cron'}
                onClick={() => setMode('cron')}
              >
                {t('swarm.v2.cron.modeCron')}
              </button>
              <button
                type="button"
                className="swarm-v2-mode-btn"
                aria-pressed={mode === 'once'}
                onClick={() => setMode('once')}
              >
                {t('swarm.v2.cron.modeOnce')}
              </button>
            </div>
            <select
              className="swarm-v2-f-select"
              aria-label={t('swarm.v2.cron.target')}
              value={effectiveTarget}
              disabled={busy || members.length === 0}
              onChange={event => setTargetMemberId(event.target.value)}
            >
              {members.map(member => (
                <option key={member.id} value={member.id}>{member.name}</option>
              ))}
            </select>
          </div>

          <input
            className="swarm-v2-f-input"
            value={name}
            aria-label={t('swarm.v2.cron.namePlaceholder')}
            placeholder={t('swarm.v2.cron.namePlaceholder')}
            disabled={busy}
            onChange={event => setName(event.target.value)}
          />

          {mode === 'cron' ? (
            <input
              className="swarm-v2-f-input mono"
              value={schedule}
              aria-label={t('swarm.v2.cron.schedulePlaceholder')}
              placeholder={t('swarm.v2.cron.schedulePlaceholder')}
              disabled={busy}
              onChange={event => setSchedule(event.target.value)}
            />
          ) : (
            <input
              className="swarm-v2-f-input"
              value={afterMinutes}
              aria-label={t('swarm.v2.cron.afterMinutesPlaceholder')}
              placeholder={t('swarm.v2.cron.afterMinutesPlaceholder')}
              disabled={busy}
              onChange={event => setAfterMinutes(event.target.value)}
            />
          )}

          <input
            className="swarm-v2-f-input"
            value={prompt}
            aria-label={t('swarm.v2.cron.promptPlaceholder')}
            placeholder={t('swarm.v2.cron.promptPlaceholder')}
            disabled={busy}
            onChange={event => setPrompt(event.target.value)}
          />

          <div className="swarm-v2-f-actions">
            <button type="button" className="tt-act ghost" onClick={() => setFormOpen(false)}>
              {t('common.cancel')}
            </button>
            <button
              type="submit"
              className="tt-act primary"
              disabled={busy || !prompt.trim() || !effectiveTarget}
            >
              {t('swarm.v2.cron.save')}
            </button>
          </div>
        </form>
      )}

      {error && <p className="swarm-v2-composer-error" role="alert">{error}</p>}

      {crons.length === 0 ? (
        <p className="swarm-v2-inbox-empty">{t('swarm.v2.cron.empty')}</p>
      ) : (
        <div className="swarm-v2-cron-list">
          {crons.map(cron => {
            const target = memberById.get(cron.targetMemberId)
            const logoKind = target && isAgentKind(target.executor) ? target.executor : 'native'
            const title = cron.name || cron.prompt
            return (
              <div key={cron.id} className="swarm-v2-cron-row">
                <div className="swarm-v2-cron-info">
                  <div className="swarm-v2-cron-title-row">
                    <span className="swarm-v2-cron-name">{title}</span>
                  </div>
                  <div className="swarm-v2-cron-meta">
                    {target && (
                      <>
                        <span className="swarm-v2-av xs" data-state={target.state} aria-hidden="true">
                          <AgentLogo kind={logoKind} size={12} />
                        </span>
                        <span>{target.name}</span>
                      </>
                    )}
                    <span>
                      {teamPaused ? (
                        t('swarm.v2.cron.pausedWithTeam')
                      ) : cron.nextRunMs > 0 ? (
                        <>
                          {t('swarm.v2.cron.nextRunShort')} <Timestamp value={cron.nextRunMs} />
                        </>
                      ) : (
                        t('swarm.v2.cron.oneShot')
                      )}
                      {cron.lastRunMs > 0 && (
                        <>
                          {' · '}
                          {t('swarm.v2.cron.lastRunShort')} <Timestamp value={cron.lastRunMs} />
                        </>
                      )}
                    </span>
                    <span className="swarm-v2-cron-expr">
                      {cron.schedule || t('swarm.v2.cron.oneShot')}
                    </span>
                  </div>
                </div>
                <div className="swarm-v2-cron-actions">
                  <Switch
                    size="small"
                    aria-label={t('swarm.v2.cron.toggle', { name: title })}
                    checked={cron.enabled}
                    disabled={togglingId === cron.id}
                    onChange={checked => void handleToggle(cron, checked)}
                  />
                  <button
                    type="button"
                    className="tt-act danger ico ghost"
                    aria-label={`${t('swarm.v2.cron.delete')}: ${title}`}
                    onClick={() => void handleDelete(cron.id)}
                  >
                    <TrashIcon size={13} />
                  </button>
                </div>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
