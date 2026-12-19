import { describe, expect, it } from 'vitest'
import zhSwarm from '../../i18n/locales/zh-CN/swarm'
import {
  DEFAULT_SCHEDULE_DRAFT,
  compileScheduleToCron,
  formatCronScheduleHuman,
  formatScheduleDraftHuman,
  normalizeCronDeliveryMode,
  parseCronToScheduleDraft,
  type ScheduleDraft,
} from './swarm-v2-schedule'

function zhT(key: string, params?: Record<string, string | number>): string {
  let template = (zhSwarm as Record<string, string>)[key] ?? key
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      template = template.replace(new RegExp(`\\{${k}\\}`, 'g'), String(v))
    }
  }
  return template
}

describe('swarm-v2-schedule codec & human formatting', () => {
  it('compiles and parses daily schedules (every day and weekdaysOnly)', () => {
    const dailyDraft: ScheduleDraft = {
      ...DEFAULT_SCHEDULE_DRAFT,
      frequency: 'daily',
      time: '10:00',
      weekdaysOnly: false,
    }
    expect(compileScheduleToCron(dailyDraft)).toEqual({ valid: true, schedule: '0 10 * * *' })
    const parsedDaily = parseCronToScheduleDraft('0 10 * * *')
    expect(parsedDaily.frequency).toBe('daily')
    expect(parsedDaily.time).toBe('10:00')
    expect(parsedDaily.weekdaysOnly).toBe(false)
    expect(formatCronScheduleHuman('0 10 * * *', zhT)).toBe('每天 10:00')

    const weekdaysDraft: ScheduleDraft = {
      ...DEFAULT_SCHEDULE_DRAFT,
      frequency: 'daily',
      time: '09:30',
      weekdaysOnly: true,
    }
    expect(compileScheduleToCron(weekdaysDraft)).toEqual({ valid: true, schedule: '30 9 * * 1-5' })
    const parsedWeekdays = parseCronToScheduleDraft('30 9 * * 1-5')
    expect(parsedWeekdays.frequency).toBe('daily')
    expect(parsedWeekdays.time).toBe('09:30')
    expect(parsedWeekdays.weekdaysOnly).toBe(true)
    expect(formatCronScheduleHuman('30 9 * * 1-5', zhT)).toBe('工作日 09:30')
  })

  it('compiles and parses hourly schedules (step 1 and multi-hour steps)', () => {
    const everyHour: ScheduleDraft = {
      ...DEFAULT_SCHEDULE_DRAFT,
      frequency: 'hourly',
      hourStep: 1,
      hourMinute: 15,
    }
    expect(compileScheduleToCron(everyHour)).toEqual({ valid: true, schedule: '15 * * * *' })
    const parsedOne = parseCronToScheduleDraft('15 * * * *')
    expect(parsedOne.frequency).toBe('hourly')
    expect(parsedOne.hourStep).toBe(1)
    expect(parsedOne.hourMinute).toBe(15)
    expect(formatCronScheduleHuman('15 * * * *', zhT)).toBe('每小时 :15')

    const everyTwoHours: ScheduleDraft = {
      ...DEFAULT_SCHEDULE_DRAFT,
      frequency: 'hourly',
      hourStep: 2,
      hourMinute: 0,
    }
    expect(compileScheduleToCron(everyTwoHours)).toEqual({ valid: true, schedule: '0 */2 * * *' })
    const parsedTwo = parseCronToScheduleDraft('0 */2 * * *')
    expect(parsedTwo.frequency).toBe('hourly')
    expect(parsedTwo.hourStep).toBe(2)
    expect(parsedTwo.hourMinute).toBe(0)
    expect(formatCronScheduleHuman('0 */2 * * *', zhT)).toBe('每 2 小时 :00')
  })

  it('compiles and parses weekly schedules with Mon..Sun ordering and Sunday=7 normalization', () => {
    const weeklyDraft: ScheduleDraft = {
      ...DEFAULT_SCHEDULE_DRAFT,
      frequency: 'weekly',
      time: '10:00',
      weekdays: [5, 1, 3, 1],
    }
    expect(compileScheduleToCron(weeklyDraft)).toEqual({ valid: true, schedule: '0 10 * * 1,3,5' })
    const parsed = parseCronToScheduleDraft('0 10 * * 7,1,3,5')
    expect(parsed.frequency).toBe('weekly')
    expect(parsed.time).toBe('10:00')
    expect(parsed.weekdays).toEqual([1, 3, 5, 0])
    expect(formatCronScheduleHuman('0 10 * * 1,3,5', zhT)).toBe('每周一、三、五 10:00')
  })

  it('compiles and formats one-shot schedules', () => {
    const onceDraft: ScheduleDraft = {
      ...DEFAULT_SCHEDULE_DRAFT,
      frequency: 'once',
      onceMinutes: 30,
    }
    expect(compileScheduleToCron(onceDraft)).toEqual({ valid: true, afterSeconds: 1800 })
    expect(formatScheduleDraftHuman(onceDraft, zhT)).toBe('一次性 · 30 分钟后')
    expect(formatScheduleDraftHuman({ ...onceDraft, onceMinutes: 180 }, zhT)).toBe('一次性 · 3 小时后')
    expect(formatCronScheduleHuman({ schedule: '', runAtMs: 1700001800000 }, zhT)).toBe('一次性')
    expect(parseCronToScheduleDraft({ schedule: '', runAtMs: 1700001800000 }).frequency).toBe('once')
  })

  it('falls back gracefully to custom for non-standard 5-field cron expressions and rejects invalid ones', () => {
    const monthly = parseCronToScheduleDraft('0 9 1 * *')
    expect(monthly.frequency).toBe('custom')
    expect(monthly.customCron).toBe('0 9 1 * *')
    expect(formatCronScheduleHuman('0 9 1 * *', zhT)).toBe('自定义 (0 9 1 * *)')

    const unusualHourly = parseCronToScheduleDraft('5 */3 * * *')
    expect(unusualHourly.frequency).toBe('custom')
    expect(unusualHourly.customCron).toBe('5 */3 * * *')

    expect(compileScheduleToCron({ ...DEFAULT_SCHEDULE_DRAFT, frequency: 'custom', customCron: '0 9 1 * *' })).toEqual({
      valid: true,
      schedule: '0 9 1 * *',
    })
    expect(compileScheduleToCron({ ...DEFAULT_SCHEDULE_DRAFT, frequency: 'custom', customCron: '0 9 *' })).toEqual({
      valid: false,
    })
    expect(compileScheduleToCron({ ...DEFAULT_SCHEDULE_DRAFT, frequency: 'once', onceMinutes: 0 })).toEqual({
      valid: false,
    })
  })

  it('normalizes deliveryMode defaulting to direct', () => {
    expect(normalizeCronDeliveryMode(undefined)).toBe('direct')
    expect(normalizeCronDeliveryMode('direct')).toBe('direct')
    expect(normalizeCronDeliveryMode('group')).toBe('group')
  })
})
