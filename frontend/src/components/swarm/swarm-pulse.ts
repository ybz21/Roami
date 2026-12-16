export type ScheduleSlot = {
  slot: string
  dailyAt: string
  weekdays: number[]
  label?: string
  guidance?: string
}

export type ScheduleConfig = {
  enabled: boolean
  timezone: string
  pulseIntervalMs: number
  slots: ScheduleSlot[]
  quietHours: { start: string; end: string } | null
}

export type SwarmSchedule = ScheduleConfig & {
  slotsCount: number
  nextSlot: string | null
  nextDueMs: number | null
  lastFiredMs: number | null
  lastFiredSlot: string | null
  lastOutcome: 'queued' | 'coalesced' | 'paused' | 'breaker_open' | 'quiet_hours' | 'no_delegation' | 'goal_completed' | 'archived' | null
  configEpoch: number
}

export type SwarmPulse = {
  swarmId: string
  archived?: boolean
  schedule?: SwarmSchedule
}
