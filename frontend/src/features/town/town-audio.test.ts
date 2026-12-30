// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AUDIO_DB_FLOOR,
  computeDayFactor,
  dbToGain,
  DEFAULT_AUDIO_VOLUME,
  DEFAULT_PITCH_VARIATION,
  pitchVariationFactor,
  readPersistedAudioPrefs,
  sliderToDb,
  sliderToGain,
  TOWN_AUDIO_STORAGE_KEY,
  TownAudioEngine,
} from './town-audio'

interface MockAudioParam {
  value: number
  setValueAtTime: ReturnType<typeof vi.fn>
  linearRampToValueAtTime: ReturnType<typeof vi.fn>
  exponentialRampToValueAtTime: ReturnType<typeof vi.fn>
  setTargetAtTime: ReturnType<typeof vi.fn>
  cancelScheduledValues: ReturnType<typeof vi.fn>
}

interface MockNode {
  kind: string
  connections: unknown[]
  disconnected: boolean
  connect: ReturnType<typeof vi.fn>
  disconnect: ReturnType<typeof vi.fn>
}

interface MockGainNode extends MockNode {
  gain: MockAudioParam
}

interface MockFilterNode extends MockNode {
  type: BiquadFilterType
  frequency: MockAudioParam
  Q: MockAudioParam
}

interface MockOscillatorNode extends MockNode {
  type: OscillatorType
  frequency: MockAudioParam
  started: boolean
  stopped: boolean
  onended: (() => void) | null
  start: ReturnType<typeof vi.fn>
  stop: ReturnType<typeof vi.fn>
}

interface MockBufferSourceNode extends MockNode {
  buffer: AudioBuffer | null
  loop: boolean
  started: boolean
  stopped: boolean
  onended: (() => void) | null
  start: ReturnType<typeof vi.fn>
  stop: ReturnType<typeof vi.fn>
}

interface MockCompressorNode extends MockNode {
  threshold: MockAudioParam
  knee: MockAudioParam
  ratio: MockAudioParam
  attack: MockAudioParam
  release: MockAudioParam
}

function makeParam(initial = 0): MockAudioParam {
  const param: MockAudioParam = {
    value: initial,
    setValueAtTime: vi.fn((v: number) => {
      param.value = v
    }),
    linearRampToValueAtTime: vi.fn((v: number) => {
      param.value = v
    }),
    exponentialRampToValueAtTime: vi.fn((v: number) => {
      param.value = v
    }),
    setTargetAtTime: vi.fn((v: number) => {
      param.value = v
    }),
    cancelScheduledValues: vi.fn(),
  }
  return param
}

function makeBaseNode<T extends object>(kind: string, extra: T): MockNode & T {
  const node = Object.assign(
    {
      kind,
      connections: [] as unknown[],
      disconnected: false,
      connect: vi.fn((target: unknown) => {
        node.connections.push(target)
        return target
      }),
      disconnect: vi.fn(() => {
        node.disconnected = true
      }),
    },
    extra,
  )
  return node
}

function createMockAudioContext() {
  const gains: MockGainNode[] = []
  const filters: MockFilterNode[] = []
  const oscillators: MockOscillatorNode[] = []
  const bufferSources: MockBufferSourceNode[] = []
  const compressors: MockCompressorNode[] = []
  const destination = { kind: 'destination' }

  const ctx = {
    sampleRate: 44100,
    currentTime: 1.5,
    state: 'running' as AudioContextState,
    destination,
    suspend: vi.fn(async () => {
      ctx.state = 'suspended'
    }),
    resume: vi.fn(async () => {
      ctx.state = 'running'
    }),
    close: vi.fn(async () => {
      ctx.state = 'closed'
    }),
    createBuffer: vi.fn((channels: number, length: number, sampleRate: number) => {
      const data = new Float32Array(length)
      return {
        numberOfChannels: channels,
        length,
        sampleRate,
        duration: length / sampleRate,
        getChannelData: () => data,
      } as unknown as AudioBuffer
    }),
    createGain: vi.fn(() => {
      const node: MockGainNode = makeBaseNode('gain', { gain: makeParam(1) })
      gains.push(node)
      return node as unknown as GainNode
    }),
    createBiquadFilter: vi.fn(() => {
      const node: MockFilterNode = makeBaseNode('biquad', {
        type: 'lowpass' as BiquadFilterType,
        frequency: makeParam(350),
        Q: makeParam(1),
      })
      filters.push(node)
      return node as unknown as BiquadFilterNode
    }),
    createOscillator: vi.fn(() => {
      const node: MockOscillatorNode = Object.assign(makeBaseNode('osc', {}), {
        type: 'sine' as OscillatorType,
        frequency: makeParam(440),
        started: false,
        stopped: false,
        onended: null as (() => void) | null,
        start: vi.fn(() => {
          node.started = true
        }),
        stop: vi.fn(() => {
          node.stopped = true
        }),
      })
      oscillators.push(node)
      return node as unknown as OscillatorNode
    }),
    createBufferSource: vi.fn(() => {
      const node: MockBufferSourceNode = Object.assign(makeBaseNode('bufferSource', {}), {
        buffer: null as AudioBuffer | null,
        loop: false,
        started: false,
        stopped: false,
        onended: null as (() => void) | null,
        start: vi.fn(() => {
          node.started = true
        }),
        stop: vi.fn(() => {
          node.stopped = true
        }),
      })
      bufferSources.push(node)
      return node as unknown as AudioBufferSourceNode
    }),
    createDynamicsCompressor: vi.fn(() => {
      const node: MockCompressorNode = makeBaseNode('compressor', {
        threshold: makeParam(-24),
        knee: makeParam(30),
        ratio: makeParam(12),
        attack: makeParam(0.003),
        release: makeParam(0.25),
      })
      compressors.push(node)
      return node as unknown as DynamicsCompressorNode
    }),
  }

  return {
    ctx: ctx as unknown as AudioContext,
    raw: ctx,
    gains,
    filters,
    oscillators,
    bufferSources,
    compressors,
    destination,
  }
}

function setDocumentHidden(hidden: boolean): void {
  Object.defineProperty(document, 'hidden', {
    configurable: true,
    value: hidden,
  })
}

describe('town-audio curves and pure helpers', () => {
  it('converts decibels and 0..1 sliders to linear gain accurately', () => {
    expect(dbToGain(0)).toBeCloseTo(1, 6)
    expect(dbToGain(-6)).toBeCloseTo(0.501187, 5)
    expect(dbToGain(-20)).toBeCloseTo(0.1, 6)
    expect(dbToGain(AUDIO_DB_FLOOR)).toBe(0)
    expect(dbToGain(-120)).toBe(0)
    expect(dbToGain(-Infinity)).toBe(0)
    expect(dbToGain(Number.NaN)).toBe(0)

    expect(sliderToGain(0)).toBe(0)
    expect(sliderToGain(-0.4)).toBe(0)
    expect(sliderToGain(0.5)).toBeCloseTo(0.25, 6)
    expect(sliderToGain(1)).toBe(1)
    expect(sliderToGain(1.5)).toBe(1)

    expect(sliderToDb(0)).toBe(-Infinity)
    expect(sliderToDb(1)).toBeCloseTo(0, 6)
    expect(sliderToDb(0.5)).toBeCloseTo(-12.0412, 3)
  })

  it('bounds pitch variation strictly within ±5-8% spread', () => {
    expect(DEFAULT_PITCH_VARIATION).toBeGreaterThanOrEqual(0.05)
    expect(DEFAULT_PITCH_VARIATION).toBeLessThanOrEqual(0.08)

    expect(pitchVariationFactor(0.065, () => 0)).toBeCloseTo(0.935, 6)
    expect(pitchVariationFactor(0.065, () => 0.5)).toBeCloseTo(1.0, 6)
    expect(pitchVariationFactor(0.065, () => 1)).toBeCloseTo(1.065, 6)

    for (let i = 0; i < 100; i++) {
      const factor = pitchVariationFactor()
      expect(factor).toBeGreaterThanOrEqual(1 - DEFAULT_PITCH_VARIATION)
      expect(factor).toBeLessThanOrEqual(1 + DEFAULT_PITCH_VARIATION)
    }
  })

  it('computes smooth day/night factor across 24h hours', () => {
    expect(computeDayFactor(2)).toBe(0)
    expect(computeDayFactor(23)).toBe(0)
    expect(computeDayFactor(12)).toBe(1)
    expect(computeDayFactor(16)).toBe(1)
    expect(computeDayFactor(6.25)).toBeGreaterThan(0.4)
    expect(computeDayFactor(6.25)).toBeLessThan(0.6)
    expect(computeDayFactor(19.5)).toBeGreaterThan(0.4)
    expect(computeDayFactor(19.5)).toBeLessThan(0.6)
    expect(computeDayFactor(-12)).toBe(1)
  })
})

describe('TownAudioEngine bus routing, lifecycle, and SFX', () => {
  beforeEach(() => {
    window.localStorage.clear()
    setDocumentHidden(false)
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    setDocumentHidden(false)
    window.localStorage.clear()
  })

  it('starts muted by default without creating AudioContext until user toggles unmute', () => {
    const mock = createMockAudioContext()
    const createContext = vi.fn(() => mock.ctx)
    const engine = new TownAudioEngine({ createContext, initialHour: 12 })

    expect(engine.isMuted()).toBe(true)
    expect(engine.getVolume()).toBe(DEFAULT_AUDIO_VOLUME)
    expect(engine.getContextState()).toBe('uninitialized')
    expect(createContext).not.toHaveBeenCalled()

    // SFX calls while muted are silent no-ops and do not instantiate AudioContext.
    engine.playPlace()
    engine.playRoad()
    engine.playUpgrade()
    engine.playUnlock()
    engine.playDemolish()
    engine.playReact('sparkle')
    expect(createContext).not.toHaveBeenCalled()

    // User click toggles sound on -> builds bus graph & ramps masterGain smoothly.
    const nextMuted = engine.toggle()
    expect(nextMuted).toBe(false)
    expect(engine.isMuted()).toBe(false)
    expect(createContext).toHaveBeenCalledTimes(1)

    // Verify bus routing: ambienceBus -> ambienceDuckBus -> masterGain -> limiter -> destination, sfxBus -> masterGain.
    const [masterGain, ambienceBus, ambienceDuckBus, sfxBus] = mock.gains
    expect(ambienceBus.connections).toContain(ambienceDuckBus)
    expect(ambienceDuckBus.connections).toContain(masterGain)
    expect(sfxBus.connections).toContain(masterGain)
    expect(mock.compressors).toHaveLength(1)
    expect(masterGain.connections).toContain(mock.compressors[0])
    expect(mock.compressors[0].connections).toContain(mock.destination)

    expect(masterGain.gain.setTargetAtTime).toHaveBeenCalledWith(
      sliderToGain(DEFAULT_AUDIO_VOLUME),
      mock.raw.currentTime,
      expect.any(Number),
    )

    // Persisted in localStorage under roami:town:audio.
    const saved = readPersistedAudioPrefs(window.localStorage)
    expect(saved).toEqual({ muted: false, volume: DEFAULT_AUDIO_VOLUME })
    expect(window.localStorage.getItem(TOWN_AUDIO_STORAGE_KEY)).toContain('"muted":false')

    // Toggling back to mute ramps masterGain to 0 and suspends context after fade.
    expect(engine.toggle()).toBe(true)
    expect(masterGain.gain.setTargetAtTime).toHaveBeenLastCalledWith(0, mock.raw.currentTime, expect.any(Number))
    vi.advanceTimersByTime(120)
    expect(mock.raw.suspend).toHaveBeenCalledTimes(1)

    engine.dispose()
  })

  it('auto-suspends when document becomes hidden and resumes only when unmuted', () => {
    const mock = createMockAudioContext()
    const engine = new TownAudioEngine({ createContext: () => mock.ctx, initialHour: 14 })
    engine.setMuted(false)
    expect(mock.raw.state).toBe('running')

    setDocumentHidden(true)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(mock.raw.suspend).toHaveBeenCalledTimes(1)

    setDocumentHidden(false)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(mock.raw.resume).toHaveBeenCalledTimes(1)

    // When muted, returning to foreground must NOT resume audio.
    engine.setMuted(true)
    vi.advanceTimersByTime(120)
    mock.raw.resume.mockClear()

    setDocumentHidden(true)
    document.dispatchEvent(new Event('visibilitychange'))
    setDocumentHidden(false)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(mock.raw.resume).not.toHaveBeenCalled()

    engine.dispose()
  })

  it('adapts coastal surf and harbor breeze smoothly between day and night hours', () => {
    const mock = createMockAudioContext()
    const engine = new TownAudioEngine({ createContext: () => mock.ctx, initialHour: 13 })
    engine.setMuted(false)

    // Filter[0] is surf lowpass, Filter[1] is breeze bandpass.
    const surfFilter = mock.filters[0]
    const breezeFilter = mock.filters[1]
    const daySurfCutoff = surfFilter.frequency.value
    const dayBreezeCutoff = breezeFilter.frequency.value

    engine.setLocalHour(2) // Deep night
    expect(surfFilter.frequency.setTargetAtTime).toHaveBeenCalled()
    expect(breezeFilter.frequency.setTargetAtTime).toHaveBeenCalled()
    expect(surfFilter.frequency.value).toBeLessThan(daySurfCutoff)
    expect(breezeFilter.frequency.value).toBeLessThan(dayBreezeCutoff)

    engine.dispose()
  })

  it('routes all procedural SFX into sfxBus with bounded pitch variation and ambience ducking', () => {
    const mock = createMockAudioContext()
    let rngValue = 0.0
    const engine = new TownAudioEngine({
      createContext: () => mock.ctx,
      rng: () => rngValue,
      initialHour: 10,
    })
    engine.setMuted(false)

    const [masterGain, , ambienceDuckBus, sfxBus] = mock.gains
    const initialOscCount = mock.oscillators.length

    rngValue = 0.0
    engine.playPlace()
    const lowThudFreq = mock.oscillators[initialOscCount].frequency.setValueAtTime.mock.calls[0][0] as number

    rngValue = 1.0
    engine.playPlace()
    const highThudFreq = mock.oscillators[initialOscCount + 2].frequency.setValueAtTime.mock.calls[0][0] as number

    // Base thud is 155 Hz; ±6.5% spread spans [144.925, 165.075] Hz.
    expect(lowThudFreq).toBeCloseTo(155 * (1 - DEFAULT_PITCH_VARIATION), 2)
    expect(highThudFreq).toBeCloseTo(155 * (1 + DEFAULT_PITCH_VARIATION), 2)
    expect(highThudFreq / lowThudFreq).toBeCloseTo(
      (1 + DEFAULT_PITCH_VARIATION) / (1 - DEFAULT_PITCH_VARIATION),
      3,
    )

    // Exercise every SFX cue and visitor reaction kind, draining voices between cues.
    const drainVoices = () => {
      for (const osc of mock.oscillators.slice(initialOscCount)) osc.onended?.()
      for (const src of mock.bufferSources.slice(2)) src.onended?.()
    }

    const cues: Array<() => void> = [
      () => engine.playRoad(),
      () => engine.playUpgrade(),
      () => engine.playUnlock(),
      () => engine.playDemolish(),
      () => engine.playReact('applause'),
      () => engine.playReact('sparkle'),
      () => engine.playReact('heart'),
      () => engine.playReact('firework'),
    ]
    for (const cue of cues) {
      drainVoices()
      const beforeVoices = mock.oscillators.length + mock.bufferSources.length
      cue()
      expect(mock.oscillators.length + mock.bufferSources.length).toBeGreaterThan(beforeVoices)
    }

    // Ambience duck bus dipped without touching masterGain volume target.
    expect(ambienceDuckBus.gain.setTargetAtTime).toHaveBeenCalled()
    const duckCallValue = ambienceDuckBus.gain.setTargetAtTime.mock.calls[0][0] as number
    expect(duckCallValue).toBeLessThan(1)
    expect(duckCallValue).toBeGreaterThan(0)

    vi.advanceTimersByTime(650)
    const duckCalls = ambienceDuckBus.gain.setTargetAtTime.mock.calls
    const releaseCallValue = duckCalls[duckCalls.length - 1]?.[0] as number
    expect(releaseCallValue).toBe(1)
    expect(masterGain.gain.value).toBeCloseTo(sliderToGain(DEFAULT_AUDIO_VOLUME), 5)

    // Verify no SFX oscillator connected directly to destination or masterGain.
    const sfxOscs = mock.oscillators.slice(initialOscCount)
    expect(sfxOscs.length).toBeGreaterThan(10)
    for (const osc of sfxOscs) {
      expect(osc.connections).not.toContain(mock.destination)
      expect(osc.connections).not.toContain(masterGain)
      // Trigger onended cleanup
      osc.onended?.()
      expect(osc.disconnected).toBe(true)
    }
    expect(sfxBus.connections).toContain(masterGain)

    engine.dispose()
  })

  it('restores unmuted preference lazily on first user gesture and cleans up fully on dispose()', () => {
    window.localStorage.setItem(TOWN_AUDIO_STORAGE_KEY, JSON.stringify({ muted: false, volume: 0.5 }))
    const mock = createMockAudioContext()
    const createContext = vi.fn(() => mock.ctx)
    const engine = new TownAudioEngine({ createContext })

    // Restored preference does not violate autoplay by creating AudioContext before gesture.
    expect(engine.isMuted()).toBe(false)
    expect(engine.getVolume()).toBe(0.5)
    expect(createContext).not.toHaveBeenCalled()

    // First user pointerdown unlocks cleanly.
    window.dispatchEvent(new Event('pointerdown'))
    expect(createContext).toHaveBeenCalledTimes(1)
    expect(mock.gains[0].gain.setTargetAtTime).toHaveBeenCalledWith(
      sliderToGain(0.5),
      mock.raw.currentTime,
      expect.any(Number),
    )

    // Dispose stops looping ambience, closes AudioContext, and detaches listeners.
    engine.dispose()
    expect(engine.isDisposed()).toBe(true)
    expect(mock.bufferSources[0].stopped).toBe(true)
    expect(mock.bufferSources[1].stopped).toBe(true)
    expect(mock.oscillators[0].stopped).toBe(true)
    expect(mock.oscillators[1].stopped).toBe(true)
    expect(mock.raw.close).toHaveBeenCalledTimes(1)

    // Post-dispose visibility events and SFX calls are safe no-ops.
    mock.raw.resume.mockClear()
    setDocumentHidden(false)
    document.dispatchEvent(new Event('visibilitychange'))
    engine.playPlace()
    expect(mock.raw.resume).not.toHaveBeenCalled()
  })
})
