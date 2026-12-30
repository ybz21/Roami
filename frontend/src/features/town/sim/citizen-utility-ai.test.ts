import { describe, expect, it } from 'vitest'
import enTown from '../../../i18n/locales/en-US/town'
import zhTown from '../../../i18n/locales/zh-CN/town'
import type { CalendarDayKind, CitizenRole } from '../citizen-routine-dsl'
import { LivingWorldController } from '../scene-living-world'
import type { BuildingInstance, RoadCell } from '../types'
import {
  CITIZEN_THOUGHT_COPY,
  CITIZEN_UTILITY_INTENTS,
  DEFAULT_CITY_SIGNALS,
  UTILITY_SHORTAGE_THRESHOLD,
  compensateScore,
  computeShortageSeverity,
  evaluateCitizenUtility,
  formatCitizenThought,
  type CitizenBlackboard,
  type CitizenThoughtKey,
} from './citizen-utility-ai'

const ALL_DAY_TYPES: readonly CalendarDayKind[] = ['weekday', 'weekend', 'holiday']
const ALL_ROLES: readonly CitizenRole[] = [
  'engineer',
  'doctor',
  'researcher',
  'shopkeeper',
  'harbor_worker',
  'transit_dispatcher',
  'freelancer',
]

describe('citizen-utility-ai response curves & normalization', () => {
  it('keeps every intent score strictly normalized to [0, 1] across all 24 hours, day types, and roles', () => {
    for (const dayType of ALL_DAY_TYPES) {
      for (const role of ALL_ROLES) {
        for (let hour = 0; hour < 24; hour++) {
          const decision = evaluateCitizenUtility({
            role,
            hasWork: role !== 'freelancer',
            hour,
            dayType,
            city: DEFAULT_CITY_SIGNALS,
            seed: hour * 31 + 7,
          })

          expect(decision.score).toBeGreaterThanOrEqual(0)
          expect(decision.score).toBeLessThanOrEqual(1)
          expect(Number.isFinite(decision.score)).toBe(true)
          expect(CITIZEN_UTILITY_INTENTS).toContain(decision.intent)

          for (const intent of CITIZEN_UTILITY_INTENTS) {
            const s = decision.scores[intent]
            expect(Number.isFinite(s)).toBe(true)
            expect(s).toBeGreaterThanOrEqual(0)
            expect(s).toBeLessThanOrEqual(1)
          }
        }
      }
    }
  })

  it('preserves 0 as an absolute veto in compensation and inertia', () => {
    expect(compensateScore(0, 5)).toBe(0)
    expect(compensateScore(1, 5)).toBe(1)
    expect(compensateScore(0.32768, 5)).toBeGreaterThan(0.32768)
    expect(compensateScore(0.32768, 5)).toBeLessThanOrEqual(1)

    // Freelancer without workplace has work === 0 even if currentIntent is 'work' (inertia must not revive veto).
    const decision = evaluateCitizenUtility({
      role: 'freelancer',
      hasWork: false,
      hour: 10.5,
      dayType: 'weekday',
      city: DEFAULT_CITY_SIGNALS,
      currentIntent: 'work',
      seed: 12,
    })
    expect(decision.scores.work).toBe(0)
    expect(decision.intent).not.toBe('work')

    // Healthy city keeps seek_backup_hub strictly vetoed at 0.
    expect(decision.scores.seek_backup_hub).toBe(0)
    expect(computeShortageSeverity(UTILITY_SHORTAGE_THRESHOLD)).toBe(0)
    expect(computeShortageSeverity(1.0)).toBe(0)
  })

  it('strongly drives rest during late night hours (22:30 to 06:00)', () => {
    const lateHours = [22.5, 23.0, 23.75, 0.0, 1.5, 3.0, 5.0, 5.9]
    for (const dayType of ALL_DAY_TYPES) {
      for (const hour of lateHours) {
        const decision = evaluateCitizenUtility({
          role: 'engineer',
          hasWork: true,
          hour,
          dayType,
          city: DEFAULT_CITY_SIGNALS,
          seed: 42,
        })
        expect(decision.intent).toBe('rest')
        expect(decision.scores.rest).toBeGreaterThan(0.75)
        expect(decision.thoughtKey).toBe('town.citizen.thought.restLateNight')
      }
    }
  })
})

describe('city-state shortage reactivity', () => {
  const weekdayWorkBase: CitizenBlackboard = {
    role: 'engineer',
    hasWork: true,
    hour: 10.5,
    dayType: 'weekday',
    dayOfWeek: 3, // Wednesday
    city: { ...DEFAULT_CITY_SIGNALS },
    nearby: { waterfront: true, cafe: true, plaza: true, backupHub: true },
    seed: 101,
  }

  it('chooses work during healthy weekday hours and shifts to plaza/cafe when compute drops below 0.85', () => {
    const healthy = evaluateCitizenUtility(weekdayWorkBase)
    expect(healthy.intent).toBe('work')
    expect(healthy.cityReactive).toBe(false)
    expect(healthy.shortageDriver).toBeNull()

    const throttled = evaluateCitizenUtility({
      ...weekdayWorkBase,
      city: { ...DEFAULT_CITY_SIGNALS, computeRatio: 0.7 },
    })
    expect(['plaza_gather', 'cafe_social']).toContain(throttled.intent)
    expect(throttled.scores.work).toBeLessThan(healthy.scores.work)
    expect(throttled.scores.plaza_gather).toBeGreaterThan(healthy.scores.plaza_gather)
    expect(throttled.scores.cafe_social).toBeGreaterThan(healthy.scores.cafe_social)
    expect(throttled.cityReactive).toBe(true)
    expect(throttled.shortageDriver).toBe('compute')
    expect(throttled.thoughtKey).toBe('town.citizen.thought.computeShortage')
    expect(formatCitizenThought(throttled, 'zh-CN')).toContain('算力')
    expect(formatCitizenThought(throttled, 'en-US').toLowerCase()).toContain('compute')
  })

  it('reacts cleanly to power, comms, and water shortages', () => {
    const powerDrop = evaluateCitizenUtility({
      ...weekdayWorkBase,
      city: { ...DEFAULT_CITY_SIGNALS, powerRatio: 0.72 },
    })
    expect(['plaza_gather', 'cafe_social', 'seek_backup_hub']).toContain(powerDrop.intent)
    expect(powerDrop.cityReactive).toBe(true)
    expect(powerDrop.shortageDriver).toBe('power')

    const commsDrop = evaluateCitizenUtility({
      ...weekdayWorkBase,
      role: 'researcher',
      city: { ...DEFAULT_CITY_SIGNALS, commsRatio: 0.68 },
    })
    expect(['cafe_social', 'plaza_gather']).toContain(commsDrop.intent)
    expect(commsDrop.cityReactive).toBe(true)
    expect(commsDrop.shortageDriver).toBe('comms')
    expect(commsDrop.thoughtKey).toBe('town.citizen.thought.commsShortage')

    const waterDrop = evaluateCitizenUtility({
      ...weekdayWorkBase,
      city: { ...DEFAULT_CITY_SIGNALS, waterRatio: 0.62 },
    })
    expect(waterDrop.intent).toBe('seek_backup_hub')
    expect(waterDrop.cityReactive).toBe(true)
    expect(waterDrop.shortageDriver).toBe('water')
    expect(waterDrop.thoughtKey).toBe('town.citizen.thought.waterShortage')
  })
})

describe('calendar & weekend / holiday / Friday evening preferences', () => {
  it('favors waterfront_stroll and cafe_social on weekends, holidays, and Friday evenings vs weekday work', () => {
    const weekdayAfternoon = evaluateCitizenUtility({
      role: 'engineer',
      hasWork: true,
      hour: 15.0,
      dayType: 'weekday',
      dayOfWeek: 2, // Tuesday
      city: DEFAULT_CITY_SIGNALS,
      seed: 19,
    })
    expect(weekdayAfternoon.intent).toBe('work')

    const weekendAfternoon = evaluateCitizenUtility({
      role: 'engineer',
      hasWork: true,
      hour: 15.5,
      dayType: 'weekend',
      dayOfWeek: 6,
      city: { ...DEFAULT_CITY_SIGNALS, livability: 84 },
      seed: 19,
    })
    expect(['waterfront_stroll', 'cafe_social', 'plaza_gather']).toContain(weekendAfternoon.intent)
    expect(weekendAfternoon.scores.waterfront_stroll).toBeGreaterThan(weekdayAfternoon.scores.waterfront_stroll)
    expect(weekendAfternoon.scores.waterfront_stroll).toBeGreaterThan(weekendAfternoon.scores.work)

    const holidayAfternoon = evaluateCitizenUtility({
      role: 'engineer',
      hasWork: true,
      hour: 15.5,
      dayType: 'holiday',
      city: { ...DEFAULT_CITY_SIGNALS, livability: 84 },
      seed: 19,
    })
    expect(['waterfront_stroll', 'plaza_gather', 'cafe_social']).toContain(holidayAfternoon.intent)
    expect(holidayAfternoon.scores.waterfront_stroll).toBeGreaterThan(weekdayAfternoon.scores.waterfront_stroll)

    const wednesdayEvening = evaluateCitizenUtility({
      role: 'engineer',
      hasWork: true,
      hour: 19.0,
      dayType: 'weekday',
      dayOfWeek: 3,
      city: DEFAULT_CITY_SIGNALS,
      seed: 19,
    })
    const fridayEvening = evaluateCitizenUtility({
      role: 'engineer',
      hasWork: true,
      hour: 19.0,
      dayType: 'weekday',
      dayOfWeek: 5,
      city: DEFAULT_CITY_SIGNALS,
      seed: 19,
    })
    expect(fridayEvening.scores.waterfront_stroll).toBeGreaterThan(wednesdayEvening.scores.waterfront_stroll)
    expect(fridayEvening.scores.cafe_social).toBeGreaterThan(wednesdayEvening.scores.cafe_social)
    expect(['waterfront_stroll', 'cafe_social']).toContain(fridayEvening.intent)
  })
})

describe('determinism, performance, and i18n parity', () => {
  it('produces identical results for identical inputs and seeds', () => {
    const bb: CitizenBlackboard = {
      role: 'researcher',
      hasWork: true,
      hour: 13.25,
      dayType: 'weekday',
      city: { powerRatio: 0.92, computeRatio: 0.78, commsRatio: 0.95, waterRatio: 1, livability: 78 },
      seed: 98765,
    }
    const first = evaluateCitizenUtility(bb)
    const second = evaluateCitizenUtility(bb)
    expect(first).toEqual(second)
  })

  it('executes 200 evaluations in under 1ms (O(1) per decision)', () => {
    const inputs: CitizenBlackboard[] = Array.from({ length: 200 }, (_, i) => ({
      role: ALL_ROLES[i % ALL_ROLES.length],
      hasWork: i % 5 !== 0,
      hour: (i * 0.12) % 24,
      dayType: ALL_DAY_TYPES[i % ALL_DAY_TYPES.length],
      city: {
        powerRatio: 0.65 + (i % 4) * 0.12,
        computeRatio: 0.6 + (i % 5) * 0.1,
        commsRatio: 0.75 + (i % 3) * 0.1,
        waterRatio: 0.8 + (i % 3) * 0.1,
        livability: 55 + (i % 40),
      },
      seed: i + 1,
    }))

    // Warm up JIT once before measuring hot steady-state cost.
    for (let i = 0; i < inputs.length; i++) {
      evaluateCitizenUtility(inputs[i])
    }

    const start = performance.now()
    let checksum = 0
    for (let i = 0; i < inputs.length; i++) {
      checksum += evaluateCitizenUtility(inputs[i]).score
    }
    const elapsedMs = performance.now() - start

    expect(checksum).toBeGreaterThan(0)
    expect(elapsedMs).toBeLessThan(1.0)
  })

  it('keeps all thought keys and intent keys aligned with zh-CN and en-US town locales', () => {
    for (const key of Object.keys(CITIZEN_THOUGHT_COPY) as CitizenThoughtKey[]) {
      expect(zhTown[key]).toBe(CITIZEN_THOUGHT_COPY[key].zh)
      expect(enTown[key]).toBe(CITIZEN_THOUGHT_COPY[key].en)
    }
    for (const intent of CITIZEN_UTILITY_INTENTS) {
      const intentKey = `town.citizen.intent.${intent}` as keyof typeof zhTown
      expect(typeof zhTown[intentKey]).toBe('string')
      expect(typeof enTown[intentKey]).toBe('string')
    }
  })
})

describe('LivingWorldController city-signals integration', () => {
  it('propagates setCitySignals into inspected citizens and shifts office workers on compute drop', () => {
    const controller = new LivingWorldController()
    const roads: RoadCell[] = []
    for (let x = 50; x <= 60; x++) roads.push({ x, z: 54, kind: 'asphalt' })
    for (let z = 50; z <= 60; z++) roads.push({ x: 55, z, kind: 'asphalt' })

    const mk = (id: string, modelId: string, x: number, z: number): BuildingInstance => ({
      id,
      modelId,
      x,
      z,
      w: 1,
      h: 1,
      tier: 1,
      rot: 0,
      investedCredits: 100,
      builtAt: 1_700_000_000_000,
    })
    const placements: BuildingInstance[] = [
      mk('res-1', 'residencial/casa_simples', 51, 53),
      mk('off-1', 'comercial/escritorio', 57, 53),
      mk('tech-1', 'publicos/centro_tecnologia', 58, 53),
      mk('cafe-1', 'comercial/restaurante', 54, 53),
      mk('plaza-1', 'parques/parque', 55, 56),
      mk('water-1', 'beira_rio/trapiche', 59, 56),
    ]

    controller.setCalendarKind('weekday')
    controller.setDayOfWeek(3) // Wednesday
    controller.setWorldHour(10.5)
    controller.setPopulation(60)
    controller.setCitySignals({ ...DEFAULT_CITY_SIGNALS })
    controller.syncWorld(roads, placements)

    // Find an engineer with a workplace and verify healthy work intent.
    let engineerId: string | null = null
    for (let idx = 1; idx <= controller.getCitizenCount(); idx++) {
      const id = `cit_${String(idx).padStart(3, '0')}`
      const sel = controller.getCitizenById(id)
      if (sel && sel.profile.role === 'engineer' && sel.profile.work !== null) {
        engineerId = id
        expect(sel.intent).toBe('work')
        expect(sel.cityReactive).toBe(false)
        expect(sel.thoughtKey).toBe('town.citizen.thought.workFocus')
        break
      }
    }
    expect(engineerId).not.toBeNull()

    // Drop compute below 0.85 and step one tick; setCitySignals arms the next routine evaluation.
    controller.setCitySignals({ computeRatio: 0.65 })
    controller.step(0.05)

    const updated = controller.getCitizenById(engineerId!)
    expect(updated).not.toBeNull()
    expect(['plaza_gather', 'cafe_social']).toContain(updated!.intent)
    expect(updated!.cityReactive).toBe(true)
    expect(updated!.thoughtKey).toBe('town.citizen.thought.computeShortage')
    expect(updated!.trip.intent).toBe(updated!.intent)
    expect(updated!.trip.thoughtKey).toBe(updated!.thoughtKey)

    controller.dispose()
  })
})
