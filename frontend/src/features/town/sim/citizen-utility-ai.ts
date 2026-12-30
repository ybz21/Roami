import type { CalendarDayKind, CitizenRole } from '../citizen-routine-dsl'

export const CITIZEN_UTILITY_INTENTS = [
  'work',
  'commute_home',
  'rest',
  'waterfront_stroll',
  'cafe_social',
  'plaza_gather',
  'seek_backup_hub',
] as const

export type CitizenUtilityIntent = (typeof CITIZEN_UTILITY_INTENTS)[number]

export type ShortageDriver = 'power' | 'compute' | 'comms' | 'water'

export type CitizenThoughtKey =
  | 'town.citizen.thought.workFocus'
  | 'town.citizen.thought.workShift'
  | 'town.citizen.thought.commuteHome'
  | 'town.citizen.thought.restLateNight'
  | 'town.citizen.thought.restLowEnergy'
  | 'town.citizen.thought.waterfrontWeekend'
  | 'town.citizen.thought.waterfrontFriday'
  | 'town.citizen.thought.waterfrontBreeze'
  | 'town.citizen.thought.cafeSocial'
  | 'town.citizen.thought.cafeFriday'
  | 'town.citizen.thought.plazaGather'
  | 'town.citizen.thought.plazaHoliday'
  | 'town.citizen.thought.computeShortage'
  | 'town.citizen.thought.powerShortage'
  | 'town.citizen.thought.commsShortage'
  | 'town.citizen.thought.waterShortage'
  | 'town.citizen.thought.seekBackupHub'

export interface LocalizedThought {
  zh: string
  en: string
}

export interface CitySignals {
  /** Supply / demand ratio (1 = healthy, < 0.85 = shortage/throttled). */
  powerRatio: number
  computeRatio: number
  commsRatio: number
  waterRatio: number
  /** City livability index in 0..100 (also accepts normalized 0..1). */
  livability: number
}

export const DEFAULT_CITY_SIGNALS: Readonly<CitySignals> = {
  powerRatio: 1,
  computeRatio: 1,
  commsRatio: 1,
  waterRatio: 1,
  livability: 72,
}

export interface NearbyAvailability {
  waterfront: boolean
  cafe: boolean
  plaza: boolean
  backupHub: boolean
}

export interface CitizenBlackboard {
  role: CitizenRole
  hasWork: boolean
  /** Local hour in [0, 24). */
  hour: number
  dayType: CalendarDayKind
  /** Optional local day of week (0 = Sun .. 5 = Fri .. 6 = Sat) for Friday-evening surge. */
  dayOfWeek?: number
  /** Explicit Friday evening override when dayOfWeek is omitted. */
  isFridayEvening?: boolean
  /** Live city utility supply/demand ratios and livability. */
  city?: Partial<CitySignals>
  /** Nearby landmark/park/waterfront/cafe/hub availability (defaults to true when omitted). */
  nearby?: Partial<NearbyAvailability>
  /** Citizen energy level in [0, 1] (0 = exhausted, 1 = rested). Derived from hour when omitted. */
  energy?: number
  /** Citizen social drive in [0, 1] (0 = prefers quiet, 1 = eager to socialize). Derived when omitted. */
  social?: number
  /** Active intent for hysteresis/inertia bonus (applied only to positive raw scores). */
  currentIntent?: CitizenUtilityIntent | null
  /** Deterministic numeric seed for reproducible tie-breaking. */
  seed?: number
}

export type UtilityScoreMap = Record<CitizenUtilityIntent, number>

export interface CitizenUtilityDecision {
  intent: CitizenUtilityIntent
  score: number
  scores: UtilityScoreMap
  thoughtKey: CitizenThoughtKey
  thought: LocalizedThought
  cityReactive: boolean
  shortageDriver: ShortageDriver | null
}

/** Threshold below which city utilities trigger citizen shortage reactivity. */
export const UTILITY_SHORTAGE_THRESHOLD = 0.85

/** Hysteresis bonus for the running intent to prevent flip-flopping (never revives a 0-vetoed intent). */
export const UTILITY_INERTIA_BONUS = 0.05

/** Small deterministic tie-breaker amplitude (applied only to positive scores). */
const TIE_BREAK_AMPLITUDE = 0.015

/** Concise localized thoughts mirrored in zh-CN/town.ts and en-US/town.ts. */
export const CITIZEN_THOUGHT_COPY: Readonly<Record<CitizenThoughtKey, LocalizedThought>> = {
  'town.citizen.thought.workFocus': {
    zh: '精力充沛，回工位推进今天的工作',
    en: 'Focused and energized — heading to the desk',
  },
  'town.citizen.thought.workShift': {
    zh: '轮班值守时段，前往岗位保障运转',
    en: 'On shift rotation — keeping city services running',
  },
  'town.citizen.thought.commuteHome': {
    zh: '忙完一天，顺路回家休息放松',
    en: 'Wrapping up the day and heading home to unwind',
  },
  'town.citizen.thought.restLateNight': {
    zh: '夜深了，早点回家睡个好觉',
    en: 'Late night — heading home for a good rest',
  },
  'town.citizen.thought.restLowEnergy': {
    zh: '有点疲惫，先回家补个觉',
    en: 'Running low on energy — heading home to recharge',
  },
  'town.citizen.thought.waterfrontWeekend': {
    zh: '周末好天气，去海滨栈道吹吹风',
    en: 'Weekend breeze — strolling along the waterfront',
  },
  'town.citizen.thought.waterfrontFriday': {
    zh: '周五傍晚收工，去海滨看日落散步',
    en: 'Friday evening unwind — heading to the bay walk',
  },
  'town.citizen.thought.waterfrontBreeze': {
    zh: '趁着空闲，去水岸步道透透气',
    en: 'Taking a breather along the waterfront promenade',
  },
  'town.citizen.thought.cafeSocial': {
    zh: '去街角咖啡馆点杯饮品聊聊天',
    en: 'Stopping by a cafe to grab a drink and catch up',
  },
  'town.citizen.thought.cafeFriday': {
    zh: '周五晚上约朋友在咖啡馆小聚',
    en: 'Friday night hangout at the neighborhood cafe',
  },
  'town.citizen.thought.plazaGather': {
    zh: '街区广场挺热闹，过去逛逛散心',
    en: 'The plaza looks lively — heading over for a stroll',
  },
  'town.citizen.thought.plazaHoliday': {
    zh: '假日气氛正好，去中心广场凑凑热闹',
    en: 'Holiday vibe — joining the crowd at the central plaza',
  },
  'town.citizen.thought.computeShortage': {
    zh: '园区算力降频，去海滨公园透气',
    en: 'Compute throttled — heading to the bay park',
  },
  'town.citizen.thought.powerShortage': {
    zh: '片区电力吃紧，先出来广场透透气',
    en: 'Power supply tight — stepping out to the plaza',
  },
  'town.citizen.thought.commsShortage': {
    zh: '通信网波动，去咖啡馆离线小憩',
    en: 'Comms congested — taking an offline cafe break',
  },
  'town.citizen.thought.waterShortage': {
    zh: '片区供水偏紧，前往市政保障点',
    en: 'Water pressure low — heading to a civic backup hub',
  },
  'town.citizen.thought.seekBackupHub': {
    zh: '市政负荷吃紧，先去备用枢纽暂避',
    en: 'Grid strained — heading to the nearest backup hub',
  },
}

export function clamp01(value: number): number {
  if (!Number.isFinite(value)) return 0
  if (value <= 0) return 0
  if (value >= 1) return 1
  return value
}

export function normalizeHour24(hour: number): number {
  if (!Number.isFinite(hour)) return 0
  return ((hour % 24) + 24) % 24
}

export function inverseLerp01(value: number, from: number, to: number): number {
  if (!Number.isFinite(value) || from === to) return 0
  return clamp01((value - from) / (to - from))
}

/** Smooth logistic S-curve normalized to [0, 1]. */
export function sigmoidCurve(x: number, steepness: number, midpoint: number): number {
  if (!Number.isFinite(x)) return 0
  const z = -steepness * (x - midpoint)
  if (z > 40) return 0
  if (z < -40) return 1
  return clamp01(1 / (1 + Math.exp(z)))
}

/** Smooth quadratic power curve in [0, 1]. */
export function quadraticCurve(x: number, exponent = 2): number {
  const c = clamp01(x)
  if (c === 0) return 0
  return clamp01(Math.pow(c, exponent))
}

/** Shortest circular distance in hours between two 24-hour clock points. */
export function circularHourDistance(hourA: number, hourB: number): number {
  const a = normalizeHour24(hourA)
  const b = normalizeHour24(hourB)
  const diff = Math.abs(a - b)
  return diff > 12 ? 24 - diff : diff
}

export function bellCurve(distance: number, width: number): number {
  if (!Number.isFinite(distance) || width <= 0) return 0
  const r = distance / width
  return clamp01(Math.exp(-0.5 * r * r))
}

/**
 * Dave Mark / Mike Lewis compensation factor for multiplicative utility considerations.
 * Prevents additional considerations from dragging scores toward 0 while preserving 0 as a veto.
 */
export function compensateScore(product: number, considerationCount: number): number {
  const p = clamp01(product)
  if (p <= 0 || considerationCount <= 1) return p
  const modFactor = 1 - 1 / considerationCount
  const makeUpValue = (1 - p) * modFactor
  return clamp01(p + makeUpValue * p)
}

/** Smooth quadratic shortage severity in [0, 1]; strictly 0 when ratio >= 0.85. */
export function computeShortageSeverity(ratio: number): number {
  if (!Number.isFinite(ratio) || ratio >= UTILITY_SHORTAGE_THRESHOLD) return 0
  const t = clamp01((UTILITY_SHORTAGE_THRESHOLD - ratio) / 0.25)
  return clamp01(1 - (1 - t) * (1 - t))
}

export function isOfficeOrTechRole(role: CitizenRole): boolean {
  return (
    role === 'engineer'
    || role === 'researcher'
    || role === 'freelancer'
    || role === 'transit_dispatcher'
  )
}

function isShiftDutyRole(role: CitizenRole): boolean {
  return role === 'doctor' || role === 'transit_dispatcher'
}

/** Zero-allocation deterministic hash -> [0, 1) for tie-breaking. */
function seededUnit(seed: number, salt: number): number {
  let h = (Math.imul(seed | 0, 0x9e3779b1) ^ Math.imul((salt + 1) | 0, 0x85ebca77)) >>> 0
  h ^= h >>> 13
  h = Math.imul(h, 0xc2b2ae3d) >>> 0
  h ^= h >>> 16
  return h / 4294967296
}

export function normalizeCitySignals(input?: Partial<CitySignals>): CitySignals {
  const powerRatio = Number.isFinite(input?.powerRatio) ? Math.max(0, input!.powerRatio!) : DEFAULT_CITY_SIGNALS.powerRatio
  const computeRatio = Number.isFinite(input?.computeRatio) ? Math.max(0, input!.computeRatio!) : DEFAULT_CITY_SIGNALS.computeRatio
  const commsRatio = Number.isFinite(input?.commsRatio) ? Math.max(0, input!.commsRatio!) : DEFAULT_CITY_SIGNALS.commsRatio
  const waterRatio = Number.isFinite(input?.waterRatio) ? Math.max(0, input!.waterRatio!) : DEFAULT_CITY_SIGNALS.waterRatio
  const livability = Number.isFinite(input?.livability)
    ? Math.max(0, Math.min(100, input!.livability!))
    : DEFAULT_CITY_SIGNALS.livability
  return { powerRatio, computeRatio, commsRatio, waterRatio, livability }
}

function pickThoughtKey(params: {
  intent: CitizenUtilityIntent
  role: CitizenRole
  dayType: CalendarDayKind
  isFridayEve: boolean
  lateNight: number
  shortageDriver: ShortageDriver | null
  cityReactive: boolean
}): CitizenThoughtKey {
  const { intent, role, dayType, isFridayEve, lateNight, shortageDriver, cityReactive } = params

  if (cityReactive && shortageDriver) {
    if (intent === 'seek_backup_hub') {
      return shortageDriver === 'water'
        ? 'town.citizen.thought.waterShortage'
        : 'town.citizen.thought.seekBackupHub'
    }
    if (intent === 'plaza_gather' || intent === 'cafe_social' || intent === 'waterfront_stroll') {
      if (shortageDriver === 'compute') return 'town.citizen.thought.computeShortage'
      if (shortageDriver === 'power') return 'town.citizen.thought.powerShortage'
      if (shortageDriver === 'comms') return 'town.citizen.thought.commsShortage'
      if (shortageDriver === 'water') return 'town.citizen.thought.waterShortage'
    }
  }

  switch (intent) {
    case 'work':
      return isShiftDutyRole(role) && dayType !== 'weekday'
        ? 'town.citizen.thought.workShift'
        : 'town.citizen.thought.workFocus'
    case 'commute_home':
      return 'town.citizen.thought.commuteHome'
    case 'rest':
      return lateNight >= 0.55
        ? 'town.citizen.thought.restLateNight'
        : 'town.citizen.thought.restLowEnergy'
    case 'waterfront_stroll':
      if (isFridayEve) return 'town.citizen.thought.waterfrontFriday'
      if (dayType === 'weekend' || dayType === 'holiday') return 'town.citizen.thought.waterfrontWeekend'
      return 'town.citizen.thought.waterfrontBreeze'
    case 'cafe_social':
      return isFridayEve
        ? 'town.citizen.thought.cafeFriday'
        : 'town.citizen.thought.cafeSocial'
    case 'plaza_gather':
      return dayType === 'holiday'
        ? 'town.citizen.thought.plazaHoliday'
        : 'town.citizen.thought.plazaGather'
    case 'seek_backup_hub':
      return 'town.citizen.thought.seekBackupHub'
  }
}

export function formatCitizenThought(
  decision: Pick<CitizenUtilityDecision, 'thought'>,
  locale: string,
): string {
  return locale.toLowerCase().startsWith('zh') ? decision.thought.zh : decision.thought.en
}

/**
 * O(1) pure deterministic Utility AI evaluator for a single citizen blackboard snapshot.
 * Computes normalized [0, 1] scores via logistic/quadratic curves with compensation and hysteresis.
 */
export function evaluateCitizenUtility(bb: CitizenBlackboard): CitizenUtilityDecision {
  const h = normalizeHour24(bb.hour)
  const dayType = bb.dayType
  const isFridayEve =
    Boolean(bb.isFridayEvening)
    || (dayType === 'weekday' && bb.dayOfWeek === 5 && h >= 17.5 && h < 22.5)

  const powerRatio = Number.isFinite(bb.city?.powerRatio) ? Math.max(0, bb.city!.powerRatio!) : DEFAULT_CITY_SIGNALS.powerRatio
  const computeRatio = Number.isFinite(bb.city?.computeRatio) ? Math.max(0, bb.city!.computeRatio!) : DEFAULT_CITY_SIGNALS.computeRatio
  const commsRatio = Number.isFinite(bb.city?.commsRatio) ? Math.max(0, bb.city!.commsRatio!) : DEFAULT_CITY_SIGNALS.commsRatio
  const waterRatio = Number.isFinite(bb.city?.waterRatio) ? Math.max(0, bb.city!.waterRatio!) : DEFAULT_CITY_SIGNALS.waterRatio
  const rawLiv = Number.isFinite(bb.city?.livability) ? bb.city!.livability! : DEFAULT_CITY_SIGNALS.livability
  const liv01 = rawLiv > 1 ? clamp01(rawLiv / 100) : clamp01(rawLiv)

  const hasWaterfront = bb.nearby?.waterfront ?? true
  const hasCafe = bb.nearby?.cafe ?? true
  const hasPlaza = bb.nearby?.plaza ?? true
  const hasBackupHub = bb.nearby?.backupHub ?? true

  // Circadian curves: late night window centered at 02:15 (strongly drives rest across 22:30-06:00).
  const nightDist = circularHourDistance(h, 2.25)
  const lateNight = sigmoidCurve(4.35 - nightDist, 3.5, 0)
  const daytimeOpen = clamp01(1 - lateNight * 0.88)

  // Default circadian energy & social drives when caller does not supply explicit per-agent needs.
  const energy = bb.energy !== undefined
    ? clamp01(bb.energy)
    : clamp01(0.88 - 0.56 * lateNight - 0.16 * sigmoidCurve(h, 0.9, 19.5))
  const social = bb.social !== undefined
    ? clamp01(bb.social)
    : clamp01(0.56 + 0.24 * bellCurve(circularHourDistance(h, 18.5), 3.2))

  // Utility shortage severities (strictly 0 when ratio >= 0.85).
  const pShort = computeShortageSeverity(powerRatio)
  const cShort = computeShortageSeverity(computeRatio)
  const mShort = computeShortageSeverity(commsRatio)
  const wShort = computeShortageSeverity(waterRatio)

  const techOffice = isOfficeOrTechRole(bb.role)
  const shiftRole = isShiftDutyRole(bb.role)

  const officeDisruption = techOffice
    ? Math.max(pShort, cShort, mShort * 0.95, wShort * 0.88)
    : Math.max(pShort * 0.85, wShort * 0.92, cShort * 0.35, mShort * 0.5)
  const anyShortage = Math.max(pShort, cShort, mShort, wShort)

  // Identify dominant active shortage driver for concise localized thought attribution.
  let shortageDriver: ShortageDriver | null = null
  let maxDriverWeight = 0
  const checkDriver = (driver: ShortageDriver, weight: number) => {
    if (weight > maxDriverWeight) {
      maxDriverWeight = weight
      shortageDriver = driver
    }
  }
  checkDriver('water', wShort * 1.05)
  checkDriver('compute', cShort * (techOffice ? 1.02 : 0.45))
  checkDriver('power', pShort)
  checkDriver('comms', mShort * (techOffice ? 0.98 : 0.6))

  // 1. Work utility
  let workScore = 0
  if (bb.hasWork) {
    const workWindow =
      sigmoidCurve(h, 2.2, 7.5)
      * (1 - sigmoidCurve(h, 2.0, 17.9))
      * (1 - 0.14 * bellCurve(circularHourDistance(h, 12.6), 0.65))
    const dayWorkDrive = dayType === 'weekday'
      ? (isFridayEve ? 0.28 : 0.95)
      : dayType === 'weekend'
        ? (shiftRole ? 0.52 : 0.14)
        : (shiftRole ? 0.34 : 0.08)
    const utilityReadiness = quadraticCurve(1 - officeDisruption * 0.86, 1.35)
    const energyReady = 0.45 + 0.55 * energy
    workScore = compensateScore(
      workWindow * dayWorkDrive * utilityReadiness * energyReady * daytimeOpen,
      5,
    )
  }

  // 2. Rest utility (late night 22:30-06:00 or severe fatigue)
  const fatigue = clamp01(1 - energy)
  const restRaw = Math.max(lateNight * 0.96, quadraticCurve(fatigue, 2) * 0.84)
  const restScore = clamp01(Math.max(0.02, restRaw * (0.94 + 0.06 * (1 - liv01))))

  // 3. Commute home utility (evening transition, damped on Friday evening / weekends / holidays)
  const eveningWindow = bellCurve(circularHourDistance(h, 19.2), 1.65)
  const commuteAffinity = dayType === 'weekday'
    ? (isFridayEve ? 0.38 : bb.hasWork ? 0.86 : 0.56)
    : dayType === 'weekend'
      ? 0.44
      : 0.36
  const tiredHomePull = 0.64 + 0.36 * fatigue
  const commuteHomeScore = compensateScore(
    eveningWindow * commuteAffinity * tiredHomePull * daytimeOpen,
    4,
  )

  // 4. Waterfront stroll utility (surges on Friday evenings, weekends, holidays, and high livability)
  let waterfrontScore = 0
  if (hasWaterfront) {
    const strollWindow = clamp01(
      0.48 * bellCurve(circularHourDistance(h, 11.2), 2.5)
      + 0.96 * bellCurve(circularHourDistance(h, 17.4), 3.6),
    )
    const baseLeisure = dayType === 'holiday'
      ? 0.94
      : dayType === 'weekend'
        ? 0.92
        : isFridayEve
          ? 0.90
          : (bb.hasWork ? 0.36 : 0.72)
    const shortageBreath = techOffice ? Math.max(cShort * 0.40, pShort * 0.25) : pShort * 0.20
    const livabilityPull = 0.56 + 0.44 * liv01
    const energyWalk = 0.42 + 0.58 * energy
    waterfrontScore = compensateScore(
      strollWindow * clamp01(baseLeisure + shortageBreath) * livabilityPull * energyWalk * daytimeOpen,
      5,
    )
  }

  // 5. Cafe social utility (surges on Friday evenings, weekends, lunch, and comms/compute/power shortages)
  let cafeScore = 0
  if (hasCafe) {
    const cafeWindow = clamp01(
      0.72 * bellCurve(circularHourDistance(h, 11.8), 3.1)
      + 0.90 * bellCurve(circularHourDistance(h, 18.6), 3.1),
    )
    const baseCafe = isFridayEve
      ? 0.92
      : dayType === 'weekend'
        ? 0.80
        : dayType === 'holiday'
          ? 0.78
          : (bb.hasWork ? 0.40 : 0.76)
    const shortageCafeBoost = techOffice
      ? Math.max(mShort * 0.62, cShort * 0.56, pShort * 0.54, hasBackupHub ? wShort * 0.25 : wShort * 0.58)
      : Math.max(pShort * 0.36, mShort * 0.34, hasBackupHub ? wShort * 0.20 : wShort * 0.52)
    const socialFactor = 0.54 + 0.46 * social
    cafeScore = compensateScore(
      cafeWindow * clamp01(baseCafe + shortageCafeBoost) * socialFactor * daytimeOpen,
      4,
    )
  }

  // 6. Plaza gather utility (surges on holidays, weekends, and office/tech compute/power shortages)
  let plazaScore = 0
  if (hasPlaza) {
    const plazaWindow = sigmoidCurve(h, 1.8, 7.6) * (1 - sigmoidCurve(h, 1.8, 21.6))
    const basePlaza = dayType === 'holiday'
      ? 0.88
      : dayType === 'weekend'
        ? 0.74
        : isFridayEve
          ? 0.70
          : (bb.hasWork ? 0.28 : 0.68)
    const shortagePlazaBoost = techOffice
      ? Math.max(cShort * 0.72, pShort * 0.68, mShort * 0.52, hasBackupHub ? wShort * 0.20 : wShort * 0.54)
      : Math.max(pShort * 0.52, cShort * 0.25, hasBackupHub ? wShort * 0.18 : wShort * 0.48)
    const livabilityPull = 0.56 + 0.44 * liv01
    plazaScore = compensateScore(
      plazaWindow * clamp01(basePlaza + shortagePlazaBoost) * livabilityPull * daytimeOpen,
      4,
    )
  }

  // 7. Seek backup hub utility (strictly 0 when all utilities >= 0.85; surges on water/severe grid drops)
  let backupHubScore = 0
  if (hasBackupHub && anyShortage > 0) {
    const waterDrive = wShort * 0.96
    const severePowerDrive = powerRatio < 0.60
      ? clamp01((0.60 - powerRatio) / 0.35) * 0.92
      : pShort * 0.42
    const severeCommsDrive = commsRatio < 0.55
      ? clamp01((0.55 - commsRatio) / 0.35) * 0.86
      : mShort * 0.36
    const computeFallback = cShort * (hasPlaza || hasCafe ? 0.36 : 0.86)
    const urgency = Math.max(waterDrive, severePowerDrive, severeCommsDrive, computeFallback)
    backupHubScore = compensateScore(urgency * daytimeOpen, 2)
  }

  const scores: UtilityScoreMap = {
    work: workScore,
    commute_home: commuteHomeScore,
    rest: restScore,
    waterfront_stroll: waterfrontScore,
    cafe_social: cafeScore,
    plaza_gather: plazaScore,
    seek_backup_hub: backupHubScore,
  }

  const seed = bb.seed ?? 0
  const currentIntent = bb.currentIntent ?? null
  let bestIntent: CitizenUtilityIntent = 'rest'
  let bestEffective = -1

  for (let i = 0; i < CITIZEN_UTILITY_INTENTS.length; i++) {
    const intent = CITIZEN_UTILITY_INTENTS[i]
    const raw = scores[intent]
    // Hysteresis & tie-breaking apply ONLY to positive raw scores so 0 remains a strict veto.
    const effective = raw > 0
      ? raw + (currentIntent === intent ? UTILITY_INERTIA_BONUS : 0) + seededUnit(seed, i) * TIE_BREAK_AMPLITUDE
      : 0
    if (effective > bestEffective) {
      bestEffective = effective
      bestIntent = intent
    }
  }

  const cityReactive =
    anyShortage > 0
    && (
      bestIntent === 'seek_backup_hub'
      || (
        shortageDriver !== null
        && (bestIntent === 'plaza_gather' || bestIntent === 'cafe_social' || bestIntent === 'waterfront_stroll')
        && (dayType === 'weekday' && !isFridayEve)
      )
    )

  const thoughtKey = pickThoughtKey({
    intent: bestIntent,
    role: bb.role,
    dayType,
    isFridayEve,
    lateNight,
    shortageDriver,
    cityReactive,
  })

  return {
    intent: bestIntent,
    score: scores[bestIntent],
    scores,
    thoughtKey,
    thought: CITIZEN_THOUGHT_COPY[thoughtKey],
    cityReactive,
    shortageDriver: cityReactive ? shortageDriver : null,
  }
}
