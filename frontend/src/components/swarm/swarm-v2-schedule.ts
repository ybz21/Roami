import type { SwarmV2Cron, SwarmV2CronDeliveryMode } from './swarm-v2-api'

export type ScheduleFrequency = 'daily' | 'hourly' | 'weekly' | 'once' | 'custom'
export type ScheduleWeekday = 0 | 1 | 2 | 3 | 4 | 5 | 6

export type ScheduleDraft = {
  frequency: ScheduleFrequency
  time: string
  weekdaysOnly: boolean
  hourStep: number
  hourMinute: number
  weekdays: ScheduleWeekday[]
  onceMinutes: number
  customCron: string
}

export type CompiledSchedule = {
  schedule?: string
  afterSeconds?: number
  valid: boolean
}

export type TranslateFn = (key: string, params?: Record<string, string | number>) => string

export const SCHEDULE_HOURLY_STEPS = [1, 2, 4, 6, 12] as const
export const SCHEDULE_HOURLY_MINUTES = [0, 15, 30, 45] as const
export const SCHEDULE_ONCE_PRESET_MINUTES = [15, 30, 60, 180] as const
export const SCHEDULE_WEEKDAY_ORDER: readonly ScheduleWeekday[] = [1, 2, 3, 4, 5, 6, 0]

export const DEFAULT_SCHEDULE_DRAFT: ScheduleDraft = {
  frequency: 'daily',
  time: '10:00',
  weekdaysOnly: false,
  hourStep: 2,
  hourMinute: 0,
  weekdays: [1, 3, 5],
  onceMinutes: 30,
  customCron: '0 10 * * *',
}

export function normalizeCronDeliveryMode(mode?: SwarmV2CronDeliveryMode): SwarmV2CronDeliveryMode {
  return mode === 'group' ? 'group' : 'direct'
}

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

function parseIntInRange(raw: string, min: number, max: number): number | null {
  if (!/^\d+$/.test(raw)) return null
  const value = Number.parseInt(raw, 10)
  if (!Number.isFinite(value) || value < min || value > max) return null
  return value
}

export function parseTimeHHMM(raw: string): { hour: number; minute: number } | null {
  const match = /^(\d{1,2}):(\d{2})$/.exec(raw.trim())
  if (!match) return null
  const hour = parseIntInRange(match[1], 0, 23)
  const minute = parseIntInRange(match[2], 0, 59)
  if (hour === null || minute === null) return null
  return { hour, minute }
}

function sortAndDedupeWeekdays(days: readonly ScheduleWeekday[]): ScheduleWeekday[] {
  const set = new Set<ScheduleWeekday>(days)
  return SCHEDULE_WEEKDAY_ORDER.filter(day => set.has(day))
}

export function compileScheduleToCron(draft: ScheduleDraft): CompiledSchedule {
  if (draft.frequency === 'daily') {
    const parsed = parseTimeHHMM(draft.time)
    if (!parsed) return { valid: false }
    const dow = draft.weekdaysOnly ? '1-5' : '*'
    return {
      schedule: `${parsed.minute} ${parsed.hour} * * ${dow}`,
      valid: true,
    }
  }

  if (draft.frequency === 'hourly') {
    const step = Math.trunc(draft.hourStep)
    const minute = Math.trunc(draft.hourMinute)
    if (!Number.isFinite(step) || step < 1 || step > 23 || !Number.isFinite(minute) || minute < 0 || minute > 59) {
      return { valid: false }
    }
    const hourField = step === 1 ? '*' : `*/${step}`
    return {
      schedule: `${minute} ${hourField} * * *`,
      valid: true,
    }
  }

  if (draft.frequency === 'weekly') {
    const parsed = parseTimeHHMM(draft.time)
    const days = sortAndDedupeWeekdays(draft.weekdays)
    if (!parsed || days.length === 0) return { valid: false }
    return {
      schedule: `${parsed.minute} ${parsed.hour} * * ${days.join(',')}`,
      valid: true,
    }
  }

  if (draft.frequency === 'once') {
    const mins = draft.onceMinutes
    if (!Number.isFinite(mins) || mins <= 0) return { valid: false }
    return {
      afterSeconds: Math.round(mins * 60),
      valid: true,
    }
  }

  const trimmed = draft.customCron.trim()
  const parts = trimmed.split(/\s+/).filter(Boolean)
  if (parts.length !== 5) return { valid: false }
  return {
    schedule: parts.join(' '),
    valid: true,
  }
}

export function parseCronToScheduleDraft(
  cron: Pick<SwarmV2Cron, 'schedule' | 'runAtMs'> | string,
): ScheduleDraft {
  const rawSchedule = (typeof cron === 'string' ? cron : cron.schedule || '').trim()
  if (!rawSchedule) {
    return {
      ...DEFAULT_SCHEDULE_DRAFT,
      frequency: 'once',
    }
  }

  const parts = rawSchedule.split(/\s+/).filter(Boolean)
  if (parts.length !== 5) {
    return {
      ...DEFAULT_SCHEDULE_DRAFT,
      frequency: 'custom',
      customCron: rawSchedule,
    }
  }

  const [minPart, hourPart, domPart, monPart, dowPart] = parts
  const normalizedExpr = parts.join(' ')

  if (domPart === '*' && monPart === '*') {
    const minute = parseIntInRange(minPart, 0, 59)

    // Hourly: "<min> * * * *" or "<min> */<step> * * *"
    if (minute !== null && dowPart === '*') {
      if (hourPart === '*' && (SCHEDULE_HOURLY_MINUTES as readonly number[]).includes(minute)) {
        return {
          ...DEFAULT_SCHEDULE_DRAFT,
          frequency: 'hourly',
          hourStep: 1,
          hourMinute: minute,
          customCron: normalizedExpr,
        }
      }
      const stepMatch = /^\*\/(\d+)$/.exec(hourPart)
      if (stepMatch) {
        const step = parseIntInRange(stepMatch[1], 1, 23)
        if (
          step !== null
          && (SCHEDULE_HOURLY_STEPS as readonly number[]).includes(step)
          && (SCHEDULE_HOURLY_MINUTES as readonly number[]).includes(minute)
        ) {
          return {
            ...DEFAULT_SCHEDULE_DRAFT,
            frequency: 'hourly',
            hourStep: step,
            hourMinute: minute,
            customCron: normalizedExpr,
          }
        }
      }
    }

    const hour = parseIntInRange(hourPart, 0, 23)
    if (minute !== null && hour !== null) {
      const time = `${pad2(hour)}:${pad2(minute)}`

      // Daily or weekdays-only
      if (dowPart === '*' || dowPart === '1-5') {
        return {
          ...DEFAULT_SCHEDULE_DRAFT,
          frequency: 'daily',
          time,
          weekdaysOnly: dowPart === '1-5',
          customCron: normalizedExpr,
        }
      }

      // Weekly: comma-separated day numbers 0..7 (7 treated as 0 = Sunday)
      const dayTokens = dowPart.split(',')
      const parsedDays: ScheduleWeekday[] = []
      let allValid = dayTokens.length > 0
      for (const token of dayTokens) {
        const day = parseIntInRange(token, 0, 7)
        if (day === null) {
          allValid = false
          break
        }
        parsedDays.push((day === 7 ? 0 : day) as ScheduleWeekday)
      }
      if (allValid) {
        const ordered = sortAndDedupeWeekdays(parsedDays)
        if (ordered.length > 0) {
          return {
            ...DEFAULT_SCHEDULE_DRAFT,
            frequency: 'weekly',
            time,
            weekdays: ordered,
            customCron: normalizedExpr,
          }
        }
      }
    }
  }

  return {
    ...DEFAULT_SCHEDULE_DRAFT,
    frequency: 'custom',
    customCron: normalizedExpr,
  }
}

export function formatScheduleDraftHuman(draft: ScheduleDraft, t: TranslateFn): string {
  if (draft.frequency === 'once') {
    const mins = draft.onceMinutes
    if (!Number.isFinite(mins) || mins <= 0) return t('swarm.v2.cron.oneShot')
    if (mins >= 60 && mins % 60 === 0) {
      return t('swarm.v2.cron.humanOnceHours', { hours: mins / 60 })
    }
    return t('swarm.v2.cron.humanOnceMinutes', { minutes: Math.round(mins) })
  }

  if (draft.frequency === 'daily') {
    const parsed = parseTimeHHMM(draft.time)
    const time = parsed ? `${pad2(parsed.hour)}:${pad2(parsed.minute)}` : draft.time
    return draft.weekdaysOnly
      ? t('swarm.v2.cron.humanWeekdays', { time })
      : t('swarm.v2.cron.humanDaily', { time })
  }

  if (draft.frequency === 'hourly') {
    const minute = pad2(Math.max(0, Math.min(59, Math.trunc(draft.hourMinute || 0))))
    if (draft.hourStep === 1) {
      return t('swarm.v2.cron.humanHourlyOne', { minute })
    }
    return t('swarm.v2.cron.humanHourlyStep', { step: draft.hourStep, minute })
  }

  if (draft.frequency === 'weekly') {
    const parsed = parseTimeHHMM(draft.time)
    const time = parsed ? `${pad2(parsed.hour)}:${pad2(parsed.minute)}` : draft.time
    const days = sortAndDedupeWeekdays(draft.weekdays)
      .map(day => t(`swarm.v2.cron.weekdayShort.${day}`))
      .join(t('swarm.v2.cron.weekdaySep'))
    return t('swarm.v2.cron.humanWeekly', { days, time })
  }

  const expr = draft.customCron.trim()
  return t('swarm.v2.cron.humanCustom', { expr })
}

export function formatCronScheduleHuman(
  cron: Pick<SwarmV2Cron, 'schedule' | 'runAtMs'> | string,
  t: TranslateFn,
): string {
  const rawSchedule = (typeof cron === 'string' ? cron : cron.schedule || '').trim()
  if (!rawSchedule) return t('swarm.v2.cron.oneShot')
  const draft = parseCronToScheduleDraft(rawSchedule)
  return formatScheduleDraftHuman(draft, t)
}
