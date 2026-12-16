import { useRef, useState } from 'react'
import { api } from '../../api'
import { PlusIcon } from '../../icons'
import { useI18n } from '../../i18n'
import { useViewRetention, useViewState } from '../../view-state'
import type { ViewStateScope } from '../../workspace-state'
import { nodeApi } from '../cluster/node-url'
import type { ScheduleConfig, ScheduleSlot, SwarmSchedule } from './swarm-pulse'

const day = [1, 2, 3, 4, 5, 6, 7]
const workdays = day.slice(0, 5)
const intervals = [5, 15, 30, 60].map(minutes => minutes * 60_000)
const draftKey = 'schedule-draft'
type DraftSlot = ScheduleSlot & { editorKey: number }
type Draft = Omit<ScheduleConfig, 'slots'> & { slots: DraftSlot[]; expectedConfigEpoch: number }

function nextSlotId(slots: ScheduleSlot[]) {
  const used = new Set(slots.map(s => s.slot))
  let index = 1
  while (used.has(`run-${index}`)) index += 1
  return `run-${index}`
}

function begin(schedule: SwarmSchedule): Draft {
  const { enabled, timezone, pulseIntervalMs, quietHours, slots, configEpoch } = schedule
  return { enabled, timezone, pulseIntervalMs, quietHours, expectedConfigEpoch: configEpoch,
    slots: slots.map((slot, editorKey) => ({ ...slot, editorKey })) }
}

function draftError(draft: Draft) {
  if (draft.enabled && !draft.slots.length) return 'swarm.schedule.missingSlots'
  if (!draft.timezone.trim()) return 'swarm.schedule.invalidTimezone'
  const times = /^(?:[01][0-9]|2[0-3]):[0-5][0-9]$/
  const quiet = draft.quietHours
  if (quiet && (!times.test(quiet.start) || !times.test(quiet.end) || quiet.start === quiet.end)) {
    return 'swarm.schedule.invalidQuiet'
  }
  const validSlots = draft.slots.every(slot => times.test(slot.dailyAt) && /^[a-z][a-z0-9-]{0,39}$/.test(slot.slot))
    && new Set(draft.slots.map(slot => slot.slot)).size === draft.slots.length
  if (!validSlots) return 'swarm.schedule.invalidSlots'
  if (draft.enabled && quiet && draft.slots.every(({ dailyAt: at }) => quiet.start < quiet.end
    ? quiet.start <= at && at < quiet.end
    : quiet.start <= at || at < quiet.end)) return 'swarm.schedule.quietCoversSlots'
  return ''
}

function localScheduleDate(locale: string, zone: string) {
  const options = { dateStyle: 'medium', timeStyle: 'short' } as const
  try {
    return new Intl.DateTimeFormat(locale, { ...options, timeZone: zone })
  } catch {
    return new Intl.DateTimeFormat(locale, {
      month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: 'numeric',
      timeZone: 'UTC', timeZoneName: 'short',
    })
  }
}

export default function SwarmScheduleSection({ schedule, path, disabled, refresh, draftScope }: {
  schedule: SwarmSchedule
  path: string
  disabled: boolean
  refresh: () => Promise<void>
  draftScope?: ViewStateScope
}) {
  const { t, locale } = useI18n()
  const retain = useViewRetention()
  const [draft, setDraft] = useViewState<Draft | null>(draftKey, null, { scope: draftScope, policy: value => value ? 'draft' : 'view' })
  const [editing, setEditing] = useState(!!draft)
  const [busy, setBusy] = useState(false)
  const pending = useRef(false)
  const [feedback, setFeedback] = useState('')
  const [receipt, setReceipt] = useState<SwarmSchedule>()
  const saved = receipt && receipt.configEpoch > schedule.configEpoch ? receipt : schedule
  const values = draft ?? begin(saved)
  const conflict = values.expectedConfigEpoch !== saved.configEpoch
  const number = new Intl.NumberFormat(locale)
  const date = localScheduleDate(locale, saved.timezone)
  const weekday = new Intl.DateTimeFormat(locale, { weekday: 'short', timeZone: 'UTC' })
  const list = new Intl.ListFormat(locale)
  const times = saved.slots.map(slot => slot.dailyAt)
  const slotTimes = saved.slots.map(({ dailyAt, slot }) => times.indexOf(dailyAt) === times.lastIndexOf(dailyAt)
    ? dailyAt : t('swarm.schedule.namedTime', { time: dailyAt, slot }))
  const minutes = (ms: number) => t('swarm.schedule.every', { minutes: number.format(ms / 60_000) })
  const update = (changes: Partial<Draft>) => {
    setDraft(latest => ({ ...(latest ?? begin(saved)), ...changes }))
    setFeedback('')
  }
  const updateSlot = (id: number, changes: Partial<ScheduleSlot>) => {
    update({ slots: values.slots.map(slot => slot.editorKey === id ? { ...slot, ...changes } : slot) })
  }

  async function save() {
    if (pending.current || disabled || conflict) return
    const validation = draftError(values)
    if (validation) {
      setFeedback(validation)
      return
    }
    pending.current = true
    setBusy(true)
    setFeedback('')
    const release = retain()
    const origin = nodeApi(path)
    try {
      const { data } = await api('PUT', path + '/schedule', {
        ...values, timezone: values.timezone.trim(),
        slots: values.slots.map(({ editorKey: _key, ...slot }) => slot),
      })
      setDraft(null)
      setReceipt(data)
      setEditing(false)
      setFeedback('swarm.schedule.saved')
    } catch (error) {
      const status = (error as { status?: number }).status
      setFeedback(status === 409 ? 'swarm.schedule.changed' : status === 400 ? 'swarm.schedule.invalid' : 'swarm.schedule.failed')
    } finally {
      try {
        if (nodeApi(path) === origin) await refresh()
      } finally {
        setBusy(false)
        pending.current = false
        release()
      }
    }
  }

  return <section className="swarm-schedule">
    {(!editing || conflict) && <>
      <div className="swarm-schedule-heading">
        <span className="swarm-schedule-status">{t(saved.enabled ? 'swarm.schedule.enabled' : 'swarm.schedule.disabled')}</span>
        {!editing && <button type="button" className="tt-act" disabled={disabled || busy} onClick={() => { setFeedback(''); setEditing(true) }}>{t('common.edit')}</button>}
      </div>
      <dl className="swarm-schedule-meta swarm-schedule-summary">
        <dt>{t('swarm.schedule.timezone')}</dt><dd>{saved.timezone}</dd>
        <dt>{t('swarm.schedule.pulseInterval')}</dt><dd>{minutes(saved.pulseIntervalMs)}</dd>
        {!!saved.slots.length && <><dt>{t('swarm.schedule.slots')}</dt><dd>{slotTimes.join(' · ')}</dd></>}
        {saved.quietHours && <><dt>{t('swarm.schedule.quietHours')}</dt><dd>{saved.quietHours.start}–{saved.quietHours.end}</dd></>}
        {saved.nextDueMs != null && <><dt>{t('swarm.schedule.next')}</dt><dd>{date.format(saved.nextDueMs)}{saved.nextSlot && <> · {saved.nextSlot}</>}</dd></>}
        {saved.lastFiredMs != null && saved.lastOutcome && <><dt>{t('swarm.schedule.last')}</dt><dd>
          {date.format(saved.lastFiredMs)} · {saved.lastFiredSlot} · {t('swarm.schedule.outcome.' + saved.lastOutcome)}
        </dd></>}
      </dl>
    </>}
    {editing && <form className="swarm-schedule-form" onSubmit={event => { event.preventDefault(); void save() }}>
      <fieldset disabled={disabled || busy}>
        <label className="swarm-schedule-toggle"><input type="checkbox" checked={values.enabled} onChange={event => update({ enabled: event.target.checked })} />{t('swarm.schedule.enable')}</label>
        <div className="swarm-schedule-fields">
          <label>{t('swarm.schedule.timezone')}<input value={values.timezone} onChange={event => update({ timezone: event.target.value })} autoCapitalize="none" spellCheck={false} /></label>
          <label>{t('swarm.schedule.pulseInterval')}
            <select value={values.pulseIntervalMs} onChange={event => update({ pulseIntervalMs: Number(event.target.value) })}>
              {[...new Set([...intervals, values.pulseIntervalMs])].sort((a, b) => a - b).map(ms => <option key={ms} value={ms}>{minutes(ms)}</option>)}
            </select>
          </label>
        </div>
        <div className="swarm-schedule-slots">
          {values.slots.map((slot, index) => {
            const days = slot.weekdays.join(',')
            const preset = days === workdays.join(',') ? 'workdays' : days === day.join(',') ? 'daily' : 'custom'
            return <fieldset className="swarm-schedule-slot" key={slot.editorKey}>
              <div className="swarm-schedule-slot-head">
                <span className="swarm-schedule-slot-title">{t('swarm.schedule.slotNumber', { number: number.format(index + 1) })}</span>
                <button type="button" className="tt-act danger" onClick={() => update({ slots: values.slots.filter(other => other.editorKey !== slot.editorKey) })}>{t('swarm.schedule.removeSlot')}</button>
              </div>
              <div className="swarm-schedule-fields">
                <label>{t('swarm.schedule.slotTime')}<input type="time" value={slot.dailyAt} onChange={event => updateSlot(slot.editorKey, { dailyAt: event.target.value })} /></label>
                <label>{t('swarm.schedule.repeat')}<select value={preset} onChange={event => updateSlot(slot.editorKey, { weekdays: event.target.value === 'daily' ? day : workdays })}>
                  <option value="daily">{t('swarm.schedule.daily')}</option>
                  <option value="workdays">{t('swarm.schedule.workdays')}</option>
                  {preset === 'custom' && <option value="custom">{t('swarm.schedule.customDays', { days: list.format(slot.weekdays.map(n => weekday.format(Date.UTC(2024, 0, n)))) })}</option>}
                </select></label>
              </div>
              <label>{t('swarm.schedule.focus')}<textarea value={slot.guidance ?? ''} placeholder={t('swarm.schedule.focusPlaceholder')} maxLength={1000} rows={2} onChange={event => updateSlot(slot.editorKey, { guidance: event.target.value })} /></label>
            </fieldset>
          })}
          <div className="swarm-schedule-actions"><button type="button" className="tt-act" disabled={values.slots.length >= 24} onClick={() => {
            const editorKey = Math.max(-1, ...values.slots.map(slot => slot.editorKey)) + 1
            update({ slots: [...values.slots, { editorKey, slot: nextSlotId(values.slots), dailyAt: '09:00', weekdays: day }] })
          }}><PlusIcon />{t('swarm.schedule.addSlot')}</button></div>
        </div>
        <label className="swarm-schedule-toggle"><input type="checkbox" checked={!!values.quietHours} onChange={event => update({ quietHours: event.target.checked ? { start: '23:00', end: '08:00' } : null })} />{t('swarm.schedule.quietHours')}</label>
        {values.quietHours && <div className="swarm-schedule-fields">
          <label>{t('swarm.schedule.quietStart')}<input type="time" value={values.quietHours.start} onChange={event => update({ quietHours: { ...values.quietHours!, start: event.target.value } })} /></label>
          <label>{t('swarm.schedule.quietEnd')}<input type="time" value={values.quietHours.end} onChange={event => update({ quietHours: { ...values.quietHours!, end: event.target.value } })} /></label>
        </div>}
      </fieldset>
      {conflict && <p role="alert">{t('swarm.schedule.changed')}</p>}
      <div className="swarm-schedule-actions">
        {conflict
          ? <button type="button" className="tt-act" disabled={disabled || busy} onClick={() => update({ expectedConfigEpoch: saved.configEpoch })}>{t('swarm.schedule.keepEdits')}</button>
          : <button type="button" className="tt-act ok" disabled={disabled || busy} onClick={() => void save()}>{t(busy ? 'common.saving' : 'common.save')}</button>}
        <button type="button" className="tt-act" disabled={busy} onClick={() => { setDraft(null); setEditing(false); setFeedback('') }}>{t('common.cancel')}</button>
      </div>
    </form>}
    {feedback && !(conflict && feedback === 'swarm.schedule.changed') && <p role={feedback === 'swarm.schedule.saved' ? 'status' : 'alert'}>{t(feedback)}</p>}
  </section>
}
