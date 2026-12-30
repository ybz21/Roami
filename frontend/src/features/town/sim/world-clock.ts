import type { DayPhase, OfflineCatchupReport, SimSpeed, WorldClockState } from './sim-protocol'

/** 1 game day = 15 real minutes at 1x speed. */
export const REAL_MS_PER_GAME_DAY = 15 * 60 * 1000 // 900_000 ms
export const GAME_MINUTES_PER_DAY = 24 * 60 // 1_440
export const REAL_MS_PER_GAME_MINUTE = REAL_MS_PER_GAME_DAY / GAME_MINUTES_PER_DAY // 625 ms

/** Hard upper bound for closed-form offline catch-up: 48 real hours. */
export const MAX_OFFLINE_CATCHUP_MS = 48 * 60 * 60 * 1000 // 172_800_000 ms

/** Default starting time of day: 08:24 AM (bright morning). */
export const DEFAULT_START_TIME_OF_DAY = 0.35

export interface LocalTimeZoneInfo {
  /** Short UTC offset label such as "UTC+8", "UTC-5", "UTC+5:30", or "UTC". */
  offsetLabel: string
  /** Full IANA timezone identifier if available, e.g. "Asia/Shanghai". */
  ianaTimeZone: string
  /** Local timezone offset in minutes east of UTC (e.g. +480 for UTC+8). */
  offsetMinutes: number
}

/** Returns the browser's current local time as a fractional 24h hour in [0, 24). */
export function getLocalRealHour(date: Date = new Date()): number {
  return date.getHours() + date.getMinutes() / 60 + date.getSeconds() / 3600
}

/** Formats minutes east of UTC into a concise standard offset label (e.g. "UTC+8", "UTC-5", "UTC+5:30", "UTC"). */
export function formatUtcOffsetLabel(offsetMinutesEast: number): string {
  const safe = Number.isFinite(offsetMinutesEast) ? Math.round(offsetMinutesEast) : 0
  if (safe === 0) return 'UTC'
  const sign = safe > 0 ? '+' : '-'
  const abs = Math.abs(safe)
  const hh = Math.floor(abs / 60)
  const mm = abs % 60
  return mm === 0 ? `UTC${sign}${hh}` : `UTC${sign}${hh}:${String(mm).padStart(2, '0')}`
}

/** Reads the user's current local timezone offset label and full IANA timezone name. */
export function getLocalTimeZoneInfo(date: Date = new Date()): LocalTimeZoneInfo {
  const rawOffset = -date.getTimezoneOffset()
  const offsetMinutes = rawOffset === 0 ? 0 : rawOffset
  let ianaTimeZone = ''
  try {
    ianaTimeZone = Intl.DateTimeFormat().resolvedOptions().timeZone || ''
  } catch {
    ianaTimeZone = ''
  }
  return {
    offsetLabel: formatUtcOffsetLabel(offsetMinutes),
    ianaTimeZone,
    offsetMinutes,
  }
}

/** Creates a WorldClockState aligned 1:1 with the user's real local wall-clock time. */
export function createRealtimeWorldClock(
  date: Date = new Date(),
  opts: { day?: number; paused?: boolean } = {},
): WorldClockState {
  const exactHour = getLocalRealHour(date)
  const timeOfDay = exactHour / 24
  const base = createWorldClock({
    nowMs: date.getTime(),
    day: opts.day ?? 1,
    timeOfDay,
    speed: 1,
    paused: opts.paused ?? false,
  })
  return {
    ...base,
    // Keep sub-second precision so wall-clock HH:MM never truncates down by one minute.
    hour: Number(exactHour.toFixed(6)),
    realtime: true,
  }
}

export function deriveDayPhase(timeOfDay: number): DayPhase {
  const hour = (((timeOfDay % 1) + 1) % 1) * 24
  if (hour >= 5.5 && hour < 7.5) return 'dawn'
  if (hour >= 7.5 && hour < 17.5) return 'day'
  if (hour >= 17.5 && hour < 19.5) return 'dusk'
  return 'night'
}

export function deriveSunMetrics(timeOfDay: number): { sunElevation: number; daylight: number } {
  const t = ((timeOfDay % 1) + 1) % 1
  // Peak at noon (t = 0.5), nadir at midnight (t = 0).
  const sunElevation = -Math.cos(t * Math.PI * 2)
  // Smooth twilight curve mapped to [0.08, 1] so night remains readable.
  const raw = Math.max(0, Math.min(1, (sunElevation + 0.25) / 1.25))
  const daylight = Number((0.08 + raw * 0.92).toFixed(4))
  return {
    sunElevation: Number(sunElevation.toFixed(4)),
    daylight,
  }
}

export function createWorldClock(opts: {
  nowMs?: number
  day?: number
  timeOfDay?: number
  speed?: SimSpeed
  paused?: boolean
} = {}): WorldClockState {
  const day = Math.max(1, Math.floor(opts.day ?? 1))
  const rawTod = opts.timeOfDay ?? DEFAULT_START_TIME_OF_DAY
  const timeOfDay = ((rawTod % 1) + 1) % 1
  const hour = Number((timeOfDay * 24).toFixed(4))
  const { sunElevation, daylight } = deriveSunMetrics(timeOfDay)
  const totalGameMinutes = (day - 1) * GAME_MINUTES_PER_DAY + timeOfDay * GAME_MINUTES_PER_DAY

  return {
    day,
    timeOfDay: Number(timeOfDay.toFixed(6)),
    hour,
    phase: deriveDayPhase(timeOfDay),
    sunElevation,
    daylight,
    totalGameMinutes: Number(totalGameMinutes.toFixed(3)),
    speed: opts.speed ?? 1,
    paused: opts.paused ?? false,
    lastRealMs: opts.nowMs ?? 0,
  }
}

function advanceByEffectiveRealMs(
  clock: WorldClockState,
  effectiveRealMs: number,
  nextRealMs: number,
  nextPaused: boolean,
): WorldClockState {
  const safeEffectiveMs = Math.max(0, effectiveRealMs)
  const deltaGameMinutes = safeEffectiveMs / REAL_MS_PER_GAME_MINUTE
  const totalGameMinutes = clock.totalGameMinutes + deltaGameMinutes
  const totalDaysFloat = totalGameMinutes / GAME_MINUTES_PER_DAY
  const day = Math.floor(totalDaysFloat) + 1
  const timeOfDay = totalDaysFloat - Math.floor(totalDaysFloat)
  const hour = Number((timeOfDay * 24).toFixed(4))
  const { sunElevation, daylight } = deriveSunMetrics(timeOfDay)

  return {
    day,
    timeOfDay: Number(timeOfDay.toFixed(6)),
    hour,
    phase: deriveDayPhase(timeOfDay),
    sunElevation,
    daylight,
    totalGameMinutes: Number(totalGameMinutes.toFixed(3)),
    speed: clock.speed,
    paused: nextPaused,
    lastRealMs: nextRealMs,
  }
}

/** Advance clock by a fixed real-time delta (e.g. 1000ms per 1Hz tick). */
export function advanceWorldClock(clock: WorldClockState, dtRealMs: number): WorldClockState {
  const clampedDt = Math.max(0, dtRealMs)
  const nextRealMs = clock.lastRealMs + clampedDt
  if (clock.paused || clampedDt === 0) {
    return { ...clock, lastRealMs: nextRealMs }
  }
  return advanceByEffectiveRealMs(clock, clampedDt * clock.speed, nextRealMs, false)
}

export function setClockSpeed(clock: WorldClockState, speed: SimSpeed, nowMs?: number): WorldClockState {
  return {
    ...clock,
    speed,
    lastRealMs: nowMs ?? clock.lastRealMs,
  }
}

/** Re-anchors a simulation clock to a specific normalized time of day in [0, 1) while preserving its day counter. */
export function syncClockTimeOfDay(clock: WorldClockState, timeOfDay: number, nowMs?: number): WorldClockState {
  const normalized = ((timeOfDay % 1) + 1) % 1
  const hour = Number((normalized * 24).toFixed(4))
  const { sunElevation, daylight } = deriveSunMetrics(normalized)
  const totalGameMinutes = (clock.day - 1) * GAME_MINUTES_PER_DAY + normalized * GAME_MINUTES_PER_DAY
  return {
    ...clock,
    timeOfDay: Number(normalized.toFixed(6)),
    hour,
    phase: deriveDayPhase(normalized),
    sunElevation,
    daylight,
    totalGameMinutes: Number(totalGameMinutes.toFixed(3)),
    lastRealMs: nowMs ?? clock.lastRealMs,
  }
}

export function pauseWorldClock(clock: WorldClockState, nowMs: number): WorldClockState {
  return {
    ...clock,
    paused: true,
    lastRealMs: Math.max(clock.lastRealMs, nowMs),
  }
}

/**
 * Closed-form O(1) offline catch-up when resuming from hidden tab or reconnect.
 * Never iterates tick-by-tick; strictly caps elapsed real time at 48 hours.
 */
export function catchUpWorldClockOffline(params: {
  clock: WorldClockState
  nowMs: number
  /** Base passive city credits earned per game day at 1.0x prosperity. */
  baseDailyCredits?: number
  /** Current positive-gain prosperity multiplier in [0.5, 1.5]. */
  prosperityMultiplier?: number
  /** Whether to unpause the clock upon catch-up (default true). */
  unpause?: boolean
}): { clock: WorldClockState; report: OfflineCatchupReport } {
  const {
    clock,
    nowMs,
    baseDailyCredits = 0,
    prosperityMultiplier = 1,
    unpause = true,
  } = params

  const requestedRealMs = Math.max(0, nowMs - clock.lastRealMs)
  const capped = requestedRealMs > MAX_OFFLINE_CATCHUP_MS
  const appliedRealMs = Math.min(requestedRealMs, MAX_OFFLINE_CATCHUP_MS)
  const effectiveRealMs = appliedRealMs * clock.speed
  const gameDaysElapsed = effectiveRealMs / REAL_MS_PER_GAME_DAY
  const safeMultiplier = Math.max(0.5, Math.min(1.5, prosperityMultiplier))
  const accruedCredits = Math.floor(Math.max(0, baseDailyCredits) * safeMultiplier * gameDaysElapsed)

  const nextClock = advanceByEffectiveRealMs(
    clock,
    effectiveRealMs,
    Math.max(clock.lastRealMs, nowMs),
    unpause ? false : clock.paused,
  )

  return {
    clock: nextClock,
    report: {
      requestedRealMs,
      appliedRealMs,
      capped,
      gameDaysElapsed: Number(gameDaysElapsed.toFixed(4)),
      accruedCredits,
    },
  }
}
