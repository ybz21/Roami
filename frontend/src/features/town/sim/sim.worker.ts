import { TownSimEngine } from './sim-engine'
import type { HeatmapLayer, SimCommand, SimEvent } from './sim-protocol'

interface DedicatedWorkerScopeLike {
  onmessage: ((event: MessageEvent<SimCommand>) => void) | null
  postMessage(message: SimEvent, transfer?: Transferable[]): void
}

const workerSelf = self as unknown as DedicatedWorkerScopeLike

const LOGIC_TICK_MS = 1000 // 1Hz logic summary

let engine: TownSimEngine | null = null
let logicTimer: ReturnType<typeof setInterval> | null = null
let activeHeatmapLayer: HeatmapLayer = 'none'

function emitHeatmap(layer: HeatmapLayer): void {
  if (!engine || layer === 'none') return
  const { size, data } = engine.getHeatmapData(layer)
  const msg: SimEvent = {
    type: 'heatmapFrame',
    layer,
    size,
    data,
  }
  workerSelf.postMessage(msg, [data.buffer])
}

function stopLoops(): void {
  if (logicTimer !== null) {
    clearInterval(logicTimer)
    logicTimer = null
  }
}

function startLoops(): void {
  stopLoops()
  logicTimer = setInterval(() => {
    if (!engine) return
    const clock = engine.getClock()
    if (clock.paused) return
    const summary = engine.stepLogic(LOGIC_TICK_MS)
    workerSelf.postMessage({ type: 'tickSummary', ...summary })
  }, LOGIC_TICK_MS)
}

workerSelf.onmessage = (event: MessageEvent<SimCommand>) => {
  const cmd = event.data
  try {
    if (cmd.type === 'init') {
      engine = new TownSimEngine({
        seed: cmd.seed,
        nowMs: cmd.nowMs,
        focusChunk: cmd.focusChunk,
        speed: cmd.speed,
        paused: cmd.paused,
        state: cmd.state,
      })
      workerSelf.postMessage({ type: 'ready', clock: engine.getClock() })
      const summary = engine.syncState(
        cmd.state ?? {
          version: 0,
          seed: cmd.seed,
          mapSize: 128,
          chunkSize: 16,
          cityLevel: 1,
          unlockedDistricts: ['chunk_3_3'],
          roads: [],
          placements: [],
        },
        cmd.nowMs,
      )
      workerSelf.postMessage({ type: 'tickSummary', ...summary })
      if (activeHeatmapLayer !== 'none') emitHeatmap(activeHeatmapLayer)
      startLoops()
      return
    }

    if (!engine) return

    if (cmd.type === 'requestHeatmap') {
      activeHeatmapLayer = cmd.layer
      emitHeatmap(cmd.layer)
      return
    }

    const summary = engine.applyCommand(cmd)
    if (summary) {
      workerSelf.postMessage({ type: 'tickSummary', ...summary })
      if ((cmd.type === 'syncState' || cmd.type === 'setFocusChunk') && activeHeatmapLayer !== 'none') {
        emitHeatmap(activeHeatmapLayer)
      }
    }
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err)
    workerSelf.postMessage({ type: 'error', message })
  }
}
