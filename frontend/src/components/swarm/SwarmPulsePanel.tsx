import { useId, useRef, useState, type CSSProperties } from 'react'
import { api } from '../../api'
import { nodeApi } from '../cluster/node-url'
import { useI18n } from '../../i18n'
import { useViewState } from '../../view-state'
import type { ViewStateScope } from '../../workspace-state'
import SwarmScheduleSection from './SwarmScheduleSection'
import { swarmStateToken } from './swarm-protocol'
import type { MemberPulseState, PulseApproval, SwarmPulse } from './swarm-pulse'
import { swarmActionErrorKey } from './swarm-action-error'
import './swarm-pulse.css'

const states = ['paused', 'stalled', 'waiting_approval', 'degraded', 'healthy', 'retired'] as const
type Translate = ReturnType<typeof useI18n>['t']
const stateLabel = (t: Translate, state: MemberPulseState) => t('swarm.pulse.state.' + state)
const pulseColor = (state: MemberPulseState) => ({ '--pulse-color': `var(${swarmStateToken(state)})` } as CSSProperties)

function PulseBadge({ state }: { state: MemberPulseState }) {
  const { t } = useI18n()
  return <span className="swarm-pulse-badge" style={pulseColor(state)}>{stateLabel(t, state)}</span>
}

export function SwarmPulseSummary({ pulse, failed, open }: { pulse?: SwarmPulse; failed: boolean; open: () => void }) {
  const { t } = useI18n()
  const status = failed ? t(pulse ? 'swarm.pulse.stale' : 'swarm.pulse.unavailable') : pulse && stateLabel(t, pulse.state)
  return <button type="button" className="swarm-pulse-summary" aria-description={status} onClick={open}>
    {t('swarm.pulse.title')}
    {(failed || pulse) && <span aria-hidden="true" style={failed || !pulse ? undefined : pulseColor(pulse.state)} />}
  </button>
}

function PulseHistory({ beats }: { beats: { atMs: number; state?: MemberPulseState }[] }) {
  const { t, locale } = useI18n()
  if (!beats.length) return <small>{t('swarm.pulse.noHistory')}</small>
  const time = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' })
  const labels = beats.map(beat => t('swarm.pulse.beatLabel', {
    time: time.format(beat.atMs),
    state: beat.state ? stateLabel(t, beat.state) : t('swarm.pulse.unknownBeat'),
  }))
  return <span className="swarm-pulse-history" role="img" aria-label={new Intl.ListFormat(locale).format(labels)}>
    {beats.map((beat, index) => <span key={index} aria-hidden="true" title={labels[index]} data-state={beat.state} style={beat.state && pulseColor(beat.state)} />)}
  </span>
}

async function decisionKey(card: PulseApproval, decision: string, reason?: string) {
  const input = JSON.stringify([card.intentId, card.baseVersionId, card.taskRevision, card.manifestSha256, decision, reason])
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(input))
  return 'pulse-approval-' + Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, '0')).join('')
}

function ApprovalCard({ card, member, disabled, decide, draftScope }: {
  card: PulseApproval
  member?: string | null
  disabled: boolean
  draftScope?: ViewStateScope
  decide: (decision: 'approved' | 'rejected', reason?: string) => Promise<boolean>
}) {
  const { t, locale } = useI18n(), reasonId = useId()
  const [rejecting, setRejecting] = useState(false)
  const [reason, setReason] = useViewState(`pulse-rejection:${card.intentId}:${card.baseVersionId}`, '', {
    scope: draftScope,
    policy: value => value ? 'draft' : 'view',
  })
  const submit = async (decision: 'approved' | 'rejected') => {
    if (await decide(decision, decision === 'rejected' ? reason.trim() : undefined)) {
      setRejecting(false)
      setReason('')
    }
  }
  const date = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' })
  const canDecide = card.state === 'waiting_approval'
  const sla = card.sla.noticeCode === 'ACTION_APPROVAL_SLA' ? t('agent.notification.approvalSla')
    : card.sla.overdue ? t('swarm.pulse.approvalOverdue') : t('swarm.pulse.approvalDue', { time: date.format(card.sla.dueAtMs) })
  return <article className="swarm-pulse-card">
    <strong>{card.summary}</strong>
    <div className="swarm-pulse-meta">{member && <span>{member}</span>}<span>{canDecide ? sla : t('agent.notification.approvalNeedsHuman')}</span></div>
    {card.reason && <p>{card.reason}</p>}
    <details>
      <summary>{t('swarm.pulse.approvalDetails')}</summary>
      <dl className="swarm-pulse-meta">
        {card.actionKind && <><dt>{t('swarm.pulse.approvalAction')}</dt><dd><code>{card.actionKind}</code></dd></>}
        <dt>{t('swarm.pulse.approvalRequested')}</dt><dd>{date.format(card.requestedAtMs)}</dd>
        <dt>{t('swarm.pulse.approvalVersion')}</dt><dd><code>{card.manifestSha256}</code></dd>
      </dl>
      <pre>{JSON.stringify(card.manifest, null, 2)}</pre>
    </details>
    {canDecide && (rejecting
      ? <div className="swarm-pulse-rejection">
        <label htmlFor={reasonId}>{t('swarm.pulse.rejectionReason')}</label>
        <textarea id={reasonId} value={reason} maxLength={4000} rows={2} onChange={e => setReason(e.target.value)} />
        <div className="swarm-pulse-actions">
          <button type="button" className="tt-act danger" disabled={disabled || !reason.trim()} onClick={() => void submit('rejected')}>{t('swarm.pulse.confirmReject')}</button>
          <button type="button" className="tt-act" onClick={() => setRejecting(false)}>{t('common.cancel')}</button>
        </div>
      </div>
      : <div className="swarm-pulse-actions">
        <button type="button" className="tt-act ok" disabled={disabled} onClick={() => void submit('approved')}>{t('swarm.pulse.approve')}</button>
        <button type="button" className="tt-act danger" disabled={disabled} onClick={() => setRejecting(true)}>{t('swarm.pulse.reject')}</button>
      </div>)}
  </article>
}

export default function SwarmPulsePanel({ pulse, failed, refresh, draftScope }: {
  pulse?: SwarmPulse
  failed: boolean
  refresh: () => Promise<void>
  draftScope?: ViewStateScope
}) {
  const { t, locale } = useI18n()
  const [busy, setBusy] = useState(false)
  const pending = useRef(false)
  const [feedback, setFeedback] = useState('')
  const [confirmRetire, setConfirmRetire] = useState<number | null>(null)
  const disabled = busy || failed || !!pulse?.archived
  const time = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' })
  const number = new Intl.NumberFormat(locale)

  if (!pulse) return <p className="swarm-pulse-empty" role="status">{t(failed ? 'swarm.pulse.unavailable' : 'swarm.pulse.loading')}</p>
  const path = '/agent/swarms/' + encodeURIComponent(pulse.swarmId)
  const scope = nodeApi(path)
  const { recovery } = pulse
  const last = recovery.lastAttempt
  const latest = pulse.history[pulse.history.length - 1]
  const suggestions = pulse.members.filter(member => member.retirementSuggestion)
  const actionableRecovery = recovery.breakerOpen || recovery.blocked || last?.status === 'blocked'

  async function act(action: () => Promise<string | void>) {
    if (pending.current || disabled) return false
    pending.current = true
    setBusy(true)
    setFeedback('')
    try {
      setFeedback(await action() || '')
      return true
    } catch (cause) {
      const error = cause as { status?: number; apiError?: { code?: string } }
      setFeedback(swarmActionErrorKey(error.apiError?.code) ?? (error.status === 409 ? 'swarm.pulse.actionConflict' : 'swarm.pulse.actionFailed'))
      return false
    } finally {
      await refresh()
      pending.current = false
      setBusy(false)
    }
  }

  const lifecycle = (memberId: string, action: 'restore' | 'retire') => act(async () => {
    await api('POST', path + '/members/lifecycle', {
      action, memberIds: [memberId], expectedRevision: pulse.revision,
      commandKey: `pulse-${action}-${memberId}-${pulse.revision}`,
    })
    setConfirmRetire(null)
    return action === 'retire' ? 'swarm.pulse.retired' : 'swarm.pulse.restored'
  })

  return <div className="swarm-pulse-panel" role="region" aria-label={t('swarm.pulse.title')}>
    {failed && <p className="swarm-pulse-stale" role="status">{t('swarm.pulse.staleHint')}</p>}
    <section className="swarm-pulse-overview">
      <div className="swarm-pulse-line">
        <PulseBadge state={pulse.state} />
        {pulse.goal?.nextDueMs != null && <small>{t('swarm.pulse.next', { time: time.format(pulse.goal.nextDueMs) })}</small>}
      </div>
      {latest && <div className="swarm-pulse-line">
        <small>{t('swarm.pulse.last', { time: time.format(latest.atMs) })}</small>
        <PulseHistory beats={pulse.history} />
      </div>}
      {feedback && <p className="swarm-pulse-feedback" role="status">{t(feedback)}</p>}
    </section>
    {pulse.schedule && <SwarmScheduleSection schedule={pulse.schedule} path={path} disabled={disabled} refresh={refresh} draftScope={draftScope} />}
    {actionableRecovery && <section>
      <h3>{t('swarm.pulse.recovery')}</h3>
      {recovery.blocked ? <p className="swarm-pulse-warning" role="status">{t('swarm.pulse.evidenceBlocked', { count: number.format(recovery.unresolvedCount) })}</p>
        : <p>{t(recovery.breakerOpen ? 'swarm.pulse.breakerOpen' : 'swarm.pulse.recoveryBlocked')}</p>}
      <div className="swarm-pulse-actions">
        <button type="button" className="tt-act" disabled={disabled || recovery.blocked} onClick={() => void act(async () => {
          const { data } = await api('POST', path + '/recovery/run')
          return data.status === 'ok' ? 'swarm.pulse.recoveryOk' : 'swarm.pulse.recoveryBlocked'
        })}>{t('swarm.pulse.recover')}</button>
      </div>
      {(last || recovery.reason) && <details>
        <summary>{t('swarm.pulse.recoveryDetails')}</summary>
        {recovery.reason && <p><code>{recovery.reason}</code></p>}
        {last && <p><code>{[last.step, last.status, last.code].filter(Boolean).join(' · ')}</code> <small>{time.format(last.atMs)}</small></p>}
      </details>}
    </section>}
    <div className="swarm-pulse-columns">
      {(pulse.approvals.length > 0 || suggestions.length > 0) && <div className="swarm-pulse-queue">
        {pulse.approvals.length > 0 && <section>
          <h3>{t('swarm.pulse.approvals')}</h3>
          {pulse.approvals.map(card => <ApprovalCard key={card.intentId + ':' + card.baseVersionId} card={card} disabled={disabled} draftScope={draftScope}
            member={pulse.members.find(member => member.id === card.memberId)?.name}
            decide={(decision, reason) => act(async () => {
              const { baseVersionId, taskRevision, manifestSha256 } = card
              const idempotencyKey = await decisionKey(card, decision, reason)
              if (nodeApi(path) !== scope) return
              await api('POST', path + '/approvals/' + encodeURIComponent(card.intentId) + '/decision', {
                baseVersionId, taskRevision, manifestSha256, decision, reason, idempotencyKey,
              })
              return 'swarm.pulse.decisionSaved'
            })} />)}
        </section>}
        {suggestions.length > 0 && <section>
          <h3>{t('swarm.pulse.suggestions')}</h3>
          {suggestions.map(member => {
            const suggestion = member.retirementSuggestion!
            const confirming = confirmRetire === suggestion.eventId
            return <article className="swarm-pulse-card" key={suggestion.eventId}>
              <strong>{member.name}</strong>
              <small>{t('swarm.pulse.retireReason.' + suggestion.reason)}</small>
              {confirming && <p>{t('swarm.pulse.retireHint')}</p>}
              <div className="swarm-pulse-actions">
                <button type="button" className="tt-act" disabled={disabled} onClick={() => confirming
                  ? void lifecycle(member.id, 'retire') : setConfirmRetire(suggestion.eventId)}>{t(confirming ? 'swarm.pulse.confirmRetire' : 'swarm.pulse.retire')}</button>
                {confirming && <button type="button" className="tt-act" onClick={() => setConfirmRetire(null)}>{t('common.cancel')}</button>}
              </div>
            </article>
          })}
        </section>}
      </div>}
      <section>
        <h3>{t('swarm.pulse.members')}</h3>
        <div className="swarm-pulse-counts">{states.flatMap(state => pulse.counts[state]
          ? [<span key={state}>{t('swarm.pulse.count', { state: stateLabel(t, state), count: number.format(pulse.counts[state]!) })}</span>] : [])}</div>
        <ul className="swarm-pulse-members">
          {pulse.members.map(member => <li key={member.id}>
            <div className="swarm-pulse-line">
              <strong>{member.name ?? t('swarm.conversation.main')}</strong>
              <PulseBadge state={member.state} />
            </div>
            <div className="swarm-pulse-line">
              <PulseHistory beats={member.history} />
              {member.state !== 'retired' && member.lastProgressMs != null && <small>{t('swarm.pulse.progress', { time: time.format(member.lastProgressMs) })}</small>}
              {member.state === 'retired' && <button type="button" className="tt-act" disabled={disabled} onClick={() => void lifecycle(member.id, 'restore')}>{t('swarm.member.restore')}</button>}
            </div>
          </li>)}
        </ul>
      </section>
    </div>
  </div>
}
