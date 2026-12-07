export type SwarmPulseState = 'paused' | 'stalled' | 'waiting_approval' | 'degraded' | 'healthy'
export type MemberPulseState = SwarmPulseState | 'retired'

export type PulseApproval = {
  intentId: string
  baseVersionId: string
  taskRevision: number
  manifestSha256: string
  memberId: string
  taskId: string
  state: 'waiting_approval' | 'needs_human'
  summary: string
  actionKind?: string
  manifest: Record<string, unknown>
  reason?: string | null
  requestedAtMs: number
  sla: { dueAtMs: number; overdue: boolean; escalatedAtMs: number | null; noticeCode: string | null }
}

export type SwarmPulse = {
  swarmId: string
  revision: number
  archived: boolean
  state: SwarmPulseState
  counts: Partial<Record<MemberPulseState, number>>
  goal: { id: string; state: SwarmPulseState; intervalMs: number; lastPulseMs: number | null; nextDueMs: number | null } | null
  schedule?: SwarmSchedule
  history: { eventId: number; atMs: number; outcome: string; state?: SwarmPulseState; reason?: string }[]
  members: {
    id: string
    name: string | null
    state: MemberPulseState
    executionState: string
    lastProgressMs: number | null
    retiredAtMs: number | null
    retirementSuggestion: { eventId: number; reason: 'idle' | 'consecutive_failures'; noticeCode: string } | null
    history: { atMs: number; state: MemberPulseState }[]
  }[]
  approvals: PulseApproval[]
  recovery: {
    breakerOpen: boolean
    breakerAttempts: number
    openedAtMs: number | null
    reason: string | null
    unresolvedCount: number
    blocked: boolean
    lastAttempt: { fenceToken: string; step: string; status: 'ok' | 'blocked'; atMs: number; code: string | null } | null
  }
}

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
