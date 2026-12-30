import { computeCityEconomy, estimateBaseDailyCredits } from './economy-rci'
import {
  SIM_CHUNK_SIZE,
  SIM_WORLD_SIZE,
  TRAFFIC_STRIDE,
  fnv1aHash,
  type ChunkCoord,
  type CityMetrics,
  type CoverageGrids,
  type HeatmapLayer,
  type MacroTrafficStats,
  type OfflineCatchupReport,
  type SimCommand,
  type SimSpeed,
  type SimWorldSnapshot,
  type WorldClockState,
} from './sim-protocol'
import { TrafficRouter } from './traffic-router'
import { computeUtilityNetwork, type UtilityNetworkResult } from './utility-net'
import {
  advanceWorldClock,
  catchUpWorldClockOffline,
  createWorldClock,
  pauseWorldClock,
  setClockSpeed,
  syncClockTimeOfDay,
} from './world-clock'

export interface TickSummaryPayload {
  tick: number
  clock: WorldClockState
  metrics: CityMetrics
  macroStats: MacroTrafficStats
  stateHash: string
  offlineCatchup?: OfflineCatchupReport
}

export interface TrafficFramePayload {
  timestampMs: number
  count: number
  stride: typeof TRAFFIC_STRIDE
  buffer: Float32Array
}

function emptySnapshot(seed: number): SimWorldSnapshot {
  return {
    version: 0,
    seed,
    mapSize: SIM_WORLD_SIZE,
    chunkSize: SIM_CHUNK_SIZE,
    cityLevel: 1,
    unlockedDistricts: ['chunk_3_3'],
    roads: [],
    placements: [],
  }
}

/**
 * Pure, deterministic Roami City simulation engine.
 * Runs identically inside the Web Worker and in Node/Vitest Golden Hash tests.
 */
export class TownSimEngine {
  private tick = 0
  private lastTrafficMs = 0
  private clock: WorldClockState
  private snapshot: SimWorldSnapshot
  private router: TrafficRouter
  private utility: UtilityNetworkResult
  private metrics: CityMetrics
  private macroStats: MacroTrafficStats

  constructor(opts: {
    seed?: number
    nowMs?: number
    focusChunk?: ChunkCoord
    speed?: SimSpeed
    paused?: boolean
    state?: SimWorldSnapshot
  } = {}) {
    const seed = opts.state?.seed ?? opts.seed ?? 20261226
    this.snapshot = opts.state ?? emptySnapshot(seed)
    this.clock = createWorldClock({
      nowMs: opts.nowMs ?? 0,
      speed: opts.speed ?? 1,
      paused: opts.paused ?? false,
    })
    this.router = new TrafficRouter({
      seed,
      worldSize: this.snapshot.mapSize || SIM_WORLD_SIZE,
      chunkSize: this.snapshot.chunkSize || SIM_CHUNK_SIZE,
      focusChunk: opts.focusChunk ?? { cx: 3, cz: 3 },
    })
    this.macroStats = this.router.syncWorld(this.snapshot)
    this.utility = computeUtilityNetwork(this.snapshot)
    this.metrics = computeCityEconomy({
      snapshot: this.snapshot,
      utility: this.utility,
      rawCongestion: this.macroStats.avgCongestion,
    })
  }

  getClock(): WorldClockState {
    return { ...this.clock }
  }

  getMetrics(): CityMetrics {
    return { ...this.metrics, alerts: [...this.metrics.alerts] }
  }

  getMacroStats(): MacroTrafficStats {
    return { ...this.macroStats }
  }

  getCoverageGrids(): CoverageGrids {
    return {
      size: this.utility.size,
      power: this.utility.powerGrid,
      water: this.utility.waterGrid,
      livability: this.utility.livabilityGrid,
      traffic: this.router.getTrafficGrid(),
    }
  }

  getHeatmapData(layer: HeatmapLayer): { size: number; data: Uint8Array } {
    const size = this.utility.size
    if (layer === 'power') return { size, data: new Uint8Array(this.utility.powerGrid) }
    if (layer === 'water') return { size, data: new Uint8Array(this.utility.waterGrid) }
    if (layer === 'livability') return { size, data: new Uint8Array(this.utility.livabilityGrid) }
    if (layer === 'traffic') return { size, data: new Uint8Array(this.router.getTrafficGrid()) }
    return { size, data: new Uint8Array(0) }
  }

  syncState(state: SimWorldSnapshot, _nowMs?: number): TickSummaryPayload {
    this.snapshot = state
    this.recomputeCity()
    return this.buildSummary()
  }

  setSpeed(speed: SimSpeed, nowMs?: number, timeOfDay?: number): TickSummaryPayload {
    this.clock = setClockSpeed(this.clock, speed, nowMs)
    if (timeOfDay !== undefined && Number.isFinite(timeOfDay)) {
      this.clock = syncClockTimeOfDay(this.clock, timeOfDay, nowMs)
    }
    return this.buildSummary()
  }

  setFocusChunk(cx: number, cz: number): TickSummaryPayload {
    this.router.setFocusChunk(cx, cz, this.snapshot)
    this.macroStats = this.router.getMacroStats()
    this.metrics = computeCityEconomy({
      snapshot: this.snapshot,
      utility: this.utility,
      rawCongestion: this.macroStats.avgCongestion,
    })
    return this.buildSummary()
  }

  pause(nowMs: number): TickSummaryPayload {
    this.clock = pauseWorldClock(this.clock, nowMs)
    return this.buildSummary()
  }

  resume(nowMs: number, catchUp = true): TickSummaryPayload {
    if (!catchUp) {
      this.clock = {
        ...this.clock,
        paused: false,
        lastRealMs: Math.max(this.clock.lastRealMs, nowMs),
      }
      return this.buildSummary()
    }
    const baseDailyCredits = estimateBaseDailyCredits(this.metrics)
    const { clock, report } = catchUpWorldClockOffline({
      clock: this.clock,
      nowMs,
      baseDailyCredits,
      prosperityMultiplier: this.metrics.prosperityMultiplier,
      unpause: true,
    })
    this.clock = clock
    return this.buildSummary(report)
  }

  /** Advance 1Hz logic tick by dtRealMs (default 1000ms). Vehicle physics is stepped once per traffic frame. */
  stepLogic(dtRealMs = 1000): TickSummaryPayload {
    this.tick++
    this.clock = advanceWorldClock(this.clock, dtRealMs)
    if (!this.clock.paused && dtRealMs > 0) {
      this.macroStats = {
        ...this.macroStats,
        activeVehicles: this.router.getActiveVehicleCount(),
      }
    }
    return this.buildSummary()
  }

  /** Advance 20Hz traffic interpolation frame by dtRealMs (default 50ms). */
  stepTrafficFrame(dtRealMs = 50): TrafficFramePayload {
    if (!this.clock.paused && dtRealMs > 0) {
      this.router.stepVehicles((dtRealMs / 1000) * this.clock.speed)
    }
    this.lastTrafficMs = Math.max(this.lastTrafficMs + Math.max(1, dtRealMs), this.clock.lastRealMs)
    const { count, buffer } = this.router.buildTrafficFrame()
    return {
      timestampMs: this.lastTrafficMs,
      count,
      stride: TRAFFIC_STRIDE,
      buffer,
    }
  }

  /** Execute a protocol command (useful for deterministic script replay in tests). */
  applyCommand(cmd: SimCommand): TickSummaryPayload | null {
    switch (cmd.type) {
      case 'init': {
        const seed = cmd.state?.seed ?? cmd.seed
        this.tick = 0
        this.snapshot = cmd.state ?? emptySnapshot(seed)
        this.clock = createWorldClock({
          nowMs: cmd.nowMs,
          speed: cmd.speed ?? 1,
          paused: cmd.paused ?? false,
        })
        this.router = new TrafficRouter({
          seed,
          worldSize: this.snapshot.mapSize || SIM_WORLD_SIZE,
          chunkSize: this.snapshot.chunkSize || SIM_CHUNK_SIZE,
          focusChunk: cmd.focusChunk ?? { cx: 3, cz: 3 },
        })
        this.recomputeCity()
        return this.buildSummary()
      }
      case 'syncState':
        return this.syncState(cmd.state, cmd.nowMs)
      case 'setSpeed':
        return this.setSpeed(cmd.speed, cmd.nowMs, cmd.timeOfDay)
      case 'setFocusChunk':
        return this.setFocusChunk(cmd.cx, cmd.cz)
      case 'pause':
        return this.pause(cmd.nowMs)
      case 'resume':
        return this.resume(cmd.nowMs, cmd.catchUp ?? true)
      case 'step':
        return this.stepLogic(cmd.dtMs)
      case 'requestHeatmap':
        return null
    }
  }

  /** Compute a deterministic state hash covering clock, metrics, macro stats, and vehicle poses. */
  computeStateHash(): string {
    const frame = this.router.buildTrafficFrame()
    const vehicleParts: string[] = []
    for (let i = 0; i < frame.buffer.length; i++) {
      vehicleParts.push(frame.buffer[i].toFixed(3))
    }
    const payload = [
      `t=${this.tick}`,
      `d=${this.clock.day}`,
      `tod=${this.clock.timeOfDay.toFixed(6)}`,
      `sp=${this.clock.speed}`,
      `p=${this.clock.paused ? 1 : 0}`,
      `pop=${this.metrics.population}`,
      `jobs=${this.metrics.jobs}`,
      `pw=${this.metrics.powerSupply}/${this.metrics.powerDemand}`,
      `wt=${this.metrics.waterSupply}/${this.metrics.waterDemand}`,
      `cgGrid=${this.metrics.computeSupply}/${this.metrics.computeDemand}`,
      `cm=${this.metrics.commsSupply}/${this.metrics.commsDemand}`,
      `ws=${this.metrics.wasteCapacity}/${this.metrics.wasteDemand}`,
      `liv=${this.metrics.livability}`,
      `cg=${this.metrics.congestion.toFixed(3)}`,
      `pm=${this.metrics.prosperityMultiplier.toFixed(3)}`,
      `v=${frame.count}:${vehicleParts.join(',')}`,
    ].join('|')
    return fnv1aHash(payload)
  }

  private recomputeCity(): void {
    this.macroStats = this.router.syncWorld(this.snapshot)
    this.utility = computeUtilityNetwork(this.snapshot)
    this.metrics = computeCityEconomy({
      snapshot: this.snapshot,
      utility: this.utility,
      rawCongestion: this.macroStats.avgCongestion,
    })
  }

  private buildSummary(offlineCatchup?: OfflineCatchupReport): TickSummaryPayload {
    return {
      tick: this.tick,
      clock: this.getClock(),
      metrics: this.getMetrics(),
      macroStats: this.getMacroStats(),
      stateHash: this.computeStateHash(),
      ...(offlineCatchup ? { offlineCatchup } : {}),
    }
  }
}
