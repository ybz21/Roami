/**
 * Procedural Web Audio API soundscape and interactive SFX engine for Roami World.
 * Zero external audio asset dependencies.
 *
 * Bus layout (following audio-design principles):
 *   surf/breeze layers -> ambienceBus -> ambienceDuckBus ──┐
 *                                                          ├──> masterGain -> masterLimiter -> destination
 *   procedural SFX voices ------------------> sfxBus ──────┘
 */

export type TownAudioReactKind = 'applause' | 'sparkle' | 'heart' | 'firework'

export interface TownAudioPrefs {
  muted: boolean
  volume: number
}

export interface TownAudioOptions {
  createContext?: () => AudioContext | null
  storage?: Storage | null
  doc?: Document | null
  win?: Window | null
  rng?: () => number
  initialHour?: number
}

export const TOWN_AUDIO_STORAGE_KEY = 'roami:town:audio'
export const AUDIO_DB_FLOOR = -80
export const DEFAULT_AUDIO_VOLUME = 0.72
export const DEFAULT_PITCH_VARIATION = 0.065

const MASTER_RAMP_TC = 0.025
const AMBIENCE_RAMP_TC = 0.45
const DUCK_ATTACK_TC = 0.025
const DUCK_RELEASE_TC = 0.14
const MUTE_SUSPEND_DELAY_MS = 95
const MAX_CONCURRENT_SFX_VOICES = 32
const NOISE_BUFFER_SECONDS = 4

const AMBIENCE_BASE_DB = -15
const SFX_BASE_DB = -5

/** Converts decibels to linear gain, returning exact silence at or below the floor. */
export function dbToGain(db: number): number {
  if (!Number.isFinite(db) || db <= AUDIO_DB_FLOOR) return 0
  return Math.pow(10, db / 20)
}

/**
 * Maps a 0..1 settings slider to linear gain by squaring first so audible volume
 * changes evenly across the full travel and hits true silence at 0.
 */
export function sliderToGain(slider01: number): number {
  if (!Number.isFinite(slider01) || slider01 <= 0) return 0
  const clamped = Math.min(1, slider01)
  return clamped * clamped
}

/** Maps a 0..1 settings slider to decibels (returns -Infinity at 0). */
export function sliderToDb(slider01: number): number {
  const gain = sliderToGain(slider01)
  if (gain <= 0) return -Infinity
  return 20 * Math.log10(gain)
}

/**
 * Returns a subtle randomization multiplier within [1 - spread, 1 + spread]
 * (default ±6.5%) so repeated SFX never sound mechanical.
 */
export function pitchVariationFactor(
  spread = DEFAULT_PITCH_VARIATION,
  rng: () => number = Math.random,
): number {
  const safeSpread = Math.max(0, Math.min(0.25, spread))
  const u = Math.max(0, Math.min(1, rng()))
  return 1 + (u * 2 - 1) * safeSpread
}

/**
 * Smooth 0..1 daylight factor from a 24h local clock hour:
 * 0 during night (21:30–04:30), cosine transitions at dawn/dusk, 1 during day (08:00–17:30).
 */
export function computeDayFactor(hour: number): number {
  const safe = Number.isFinite(hour) ? (((hour % 24) + 24) % 24) : 12
  if (safe >= 8 && safe <= 17.5) return 1
  if (safe < 4.5 || safe >= 21.5) return 0
  if (safe >= 4.5 && safe < 8) {
    const t = (safe - 4.5) / 3.5
    return 0.5 - 0.5 * Math.cos(Math.PI * t)
  }
  const t = (safe - 17.5) / 4
  return 0.5 + 0.5 * Math.cos(Math.PI * t)
}

function defaultStorage(): Storage | null {
  try {
    return typeof window !== 'undefined' ? window.localStorage : null
  } catch {
    return null
  }
}

function defaultAudioContext(): AudioContext | null {
  if (typeof window === 'undefined') return null
  const Ctor =
    window.AudioContext ||
    (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
  if (!Ctor) return null
  try {
    return new Ctor()
  } catch {
    return null
  }
}

export function readPersistedAudioPrefs(storage: Storage | null = defaultStorage()): TownAudioPrefs {
  const fallback: TownAudioPrefs = { muted: true, volume: DEFAULT_AUDIO_VOLUME }
  if (!storage) return fallback
  try {
    const raw = storage.getItem(TOWN_AUDIO_STORAGE_KEY)
    if (!raw) return fallback
    const parsed = JSON.parse(raw) as Partial<TownAudioPrefs>
    const muted = typeof parsed.muted === 'boolean' ? parsed.muted : true
    const volume =
      typeof parsed.volume === 'number' && Number.isFinite(parsed.volume)
        ? Math.max(0, Math.min(1, parsed.volume))
        : DEFAULT_AUDIO_VOLUME
    return { muted, volume }
  } catch {
    return fallback
  }
}

export function writePersistedAudioPrefs(
  prefs: TownAudioPrefs,
  storage: Storage | null = defaultStorage(),
): void {
  if (!storage) return
  try {
    storage.setItem(
      TOWN_AUDIO_STORAGE_KEY,
      JSON.stringify({
        muted: Boolean(prefs.muted),
        volume: Math.max(0, Math.min(1, prefs.volume)),
      }),
    )
  } catch {
    // Ignore quota or private-mode storage errors.
  }
}

function smoothParam(param: AudioParam, value: number, now: number, timeConstant: number): void {
  if (typeof param.cancelScheduledValues === 'function') {
    param.cancelScheduledValues(now)
  }
  if (typeof param.setTargetAtTime === 'function') {
    param.setTargetAtTime(value, now, timeConstant)
  } else {
    param.value = value
  }
}

function createLoopableNoiseBuffer(
  ctx: AudioContext,
  kind: 'brown' | 'pink',
  rng: () => number,
): AudioBuffer {
  const sampleRate = ctx.sampleRate || 44100
  const length = Math.max(1024, Math.floor(sampleRate * NOISE_BUFFER_SECONDS))
  const buffer = ctx.createBuffer(1, length, sampleRate)
  const data = buffer.getChannelData(0)

  if (kind === 'brown') {
    let last = 0
    for (let i = 0; i < length; i++) {
      const white = rng() * 2 - 1
      last = (last + 0.02 * white) / 1.02
      data[i] = Math.max(-1, Math.min(1, last * 3.4))
    }
  } else {
    // Paul Kellet 7-pole pink noise approximation.
    let b0 = 0
    let b1 = 0
    let b2 = 0
    let b3 = 0
    let b4 = 0
    let b5 = 0
    let b6 = 0
    for (let i = 0; i < length; i++) {
      const white = rng() * 2 - 1
      b0 = 0.99886 * b0 + white * 0.0555179
      b1 = 0.99332 * b1 + white * 0.0750759
      b2 = 0.96900 * b2 + white * 0.1538520
      b3 = 0.86650 * b3 + white * 0.3104856
      b4 = 0.55000 * b4 + white * 0.5329522
      b5 = -0.7616 * b5 - white * 0.0168980
      const pink = (b0 + b1 + b2 + b3 + b4 + b5 + b6 + white * 0.5362) * 0.11
      b6 = white * 0.115926
      data[i] = Math.max(-1, Math.min(1, pink))
    }
  }

  // Short crossfade across the loop boundary to eliminate any seam click.
  const fadeSamples = Math.min(512, Math.floor(length / 8))
  for (let i = 0; i < fadeSamples; i++) {
    const t = i / fadeSamples
    const tailIdx = length - fadeSamples + i
    data[tailIdx] = data[tailIdx] * (1 - t) + data[i] * t
  }

  return buffer
}

function createBurstNoiseBuffer(ctx: AudioContext, durationSec: number, rng: () => number): AudioBuffer {
  const sampleRate = ctx.sampleRate || 44100
  const length = Math.max(128, Math.floor(sampleRate * durationSec))
  const buffer = ctx.createBuffer(1, length, sampleRate)
  const data = buffer.getChannelData(0)
  for (let i = 0; i < length; i++) {
    data[i] = rng() * 2 - 1
  }
  return buffer
}

interface AmbienceNodes {
  surfSource: AudioBufferSourceNode
  surfFilter: BiquadFilterNode
  surfGain: GainNode
  surfLfo: OscillatorNode
  surfLfoDepth: GainNode
  breezeSource: AudioBufferSourceNode
  breezeFilter: BiquadFilterNode
  breezeGain: GainNode
  breezeLfo: OscillatorNode
  breezeLfoDepth: GainNode
}

export class TownAudioEngine {
  private readonly createContextFn: () => AudioContext | null
  private readonly storage: Storage | null
  private readonly doc: Document | null
  private readonly win: Window | null
  private readonly rng: () => number

  private muted: boolean
  private volume: number
  private localHour: number
  private disposed = false

  private ctx: AudioContext | null = null
  private masterGain: GainNode | null = null
  private masterLimiter: DynamicsCompressorNode | null = null
  private ambienceBus: GainNode | null = null
  private ambienceDuckBus: GainNode | null = null
  private sfxBus: GainNode | null = null
  private ambience: AmbienceNodes | null = null
  private burstBuffer: AudioBuffer | null = null

  private activeSfxVoices = 0
  private muteSuspendTimer: ReturnType<typeof setTimeout> | null = null
  private duckReleaseTimer: ReturnType<typeof setTimeout> | null = null
  private gestureUnlockBound = false

  constructor(options: TownAudioOptions = {}) {
    this.createContextFn = options.createContext ?? defaultAudioContext
    this.storage = options.storage !== undefined ? options.storage : defaultStorage()
    this.doc = options.doc !== undefined ? options.doc : (typeof document !== 'undefined' ? document : null)
    this.win = options.win !== undefined ? options.win : (typeof window !== 'undefined' ? window : null)
    this.rng = options.rng ?? Math.random

    const persisted = readPersistedAudioPrefs(this.storage)
    this.muted = persisted.muted
    this.volume = persisted.volume
    this.localHour = options.initialHour ?? new Date().getHours() + new Date().getMinutes() / 60

    this.doc?.addEventListener('visibilitychange', this.handleVisibilityChange)

    // Respect browser autoplay policy: if the user previously left audio unmuted,
    // wait for the first user gesture before creating/starting the AudioContext.
    if (!this.muted) {
      this.attachGestureUnlock()
    }
  }

  isMuted(): boolean {
    return this.muted
  }

  getVolume(): number {
    return this.volume
  }

  getLocalHour(): number {
    return this.localHour
  }

  isDisposed(): boolean {
    return this.disposed
  }

  /** Exposes current AudioContext state for diagnostics and tests. */
  getContextState(): AudioContextState | 'uninitialized' {
    return this.ctx ? this.ctx.state : 'uninitialized'
  }

  toggle(): boolean {
    this.setMuted(!this.muted)
    return this.muted
  }

  setMuted(muted: boolean): void {
    if (this.disposed) return
    this.muted = Boolean(muted)
    writePersistedAudioPrefs({ muted: this.muted, volume: this.volume }, this.storage)

    if (this.muted) {
      this.detachGestureUnlock()
      this.clearMuteSuspendTimer()
      if (this.ctx && this.masterGain) {
        const now = this.ctx.currentTime
        smoothParam(this.masterGain.gain, 0, now, MASTER_RAMP_TC)
        this.muteSuspendTimer = setTimeout(() => {
          this.muteSuspendTimer = null
          if (this.muted && !this.disposed && this.ctx && this.ctx.state === 'running') {
            void this.ctx.suspend().catch(() => {})
          }
        }, MUTE_SUSPEND_DELAY_MS)
      }
      return
    }

    this.clearMuteSuspendTimer()
    this.detachGestureUnlock()
    const ctx = this.ensureGraph()
    if (!ctx || !this.masterGain) return

    if (!this.doc?.hidden && ctx.state === 'suspended') {
      void ctx.resume().catch(() => {})
    }
    const now = ctx.currentTime
    smoothParam(this.masterGain.gain, sliderToGain(this.volume), now, MASTER_RAMP_TC)
    this.applyAmbienceProfile(this.localHour, false)
  }

  setVolume(volume01: number): void {
    if (this.disposed) return
    const clamped = Number.isFinite(volume01) ? Math.max(0, Math.min(1, volume01)) : DEFAULT_AUDIO_VOLUME
    this.volume = clamped
    writePersistedAudioPrefs({ muted: this.muted, volume: this.volume }, this.storage)

    if (this.ctx && this.masterGain && !this.muted) {
      smoothParam(this.masterGain.gain, sliderToGain(this.volume), this.ctx.currentTime, MASTER_RAMP_TC)
    }
  }

  /** Adapts coastal surf & harbor breeze tone smoothly to the 24h local time. */
  setLocalHour(hour: number): void {
    if (this.disposed || !Number.isFinite(hour)) return
    this.localHour = ((hour % 24) + 24) % 24
    if (this.ctx && this.ambience) {
      this.applyAmbienceProfile(this.localHour, false)
    }
  }

  /** Unlocks and resumes audio inside a user gesture when currently unmuted. */
  unlock(): void {
    if (this.disposed || this.muted) return
    this.detachGestureUnlock()
    const ctx = this.ensureGraph()
    if (!ctx || !this.masterGain) return
    if (!this.doc?.hidden && ctx.state === 'suspended') {
      void ctx.resume().catch(() => {})
    }
    smoothParam(this.masterGain.gain, sliderToGain(this.volume), ctx.currentTime, MASTER_RAMP_TC)
  }

  // ── Procedural Interactive SFX ──

  /** Warm percussive thud + crisp wooden click on building placement. */
  playPlace(): void {
    const bus = this.prepareSfxContext()
    if (!bus) return
    const { ctx, sfxBus } = bus
    const now = ctx.currentTime
    const jitter = this.nextJitter()

    // Warm low thud
    const thudOsc = ctx.createOscillator()
    const thudFilter = ctx.createBiquadFilter()
    const thudGain = ctx.createGain()
    thudOsc.type = 'sine'
    thudOsc.frequency.setValueAtTime(155 * jitter, now)
    thudOsc.frequency.exponentialRampToValueAtTime(58 * jitter, now + 0.12)
    thudFilter.type = 'lowpass'
    thudFilter.frequency.setValueAtTime(420 * jitter, now)
    thudGain.gain.setValueAtTime(0.0001, now)
    thudGain.gain.linearRampToValueAtTime(0.42, now + 0.008)
    thudGain.gain.exponentialRampToValueAtTime(0.0001, now + 0.14)

    thudOsc.connect(thudFilter)
    thudFilter.connect(thudGain)
    thudGain.connect(sfxBus)
    this.trackVoice(thudOsc, [thudOsc, thudFilter, thudGain])
    thudOsc.start(now)
    thudOsc.stop(now + 0.15)

    // Crisp wooden click
    const clickOsc = ctx.createOscillator()
    const clickGain = ctx.createGain()
    clickOsc.type = 'triangle'
    clickOsc.frequency.setValueAtTime(540 * jitter, now)
    clickOsc.frequency.exponentialRampToValueAtTime(290 * jitter, now + 0.04)
    clickGain.gain.setValueAtTime(0.0001, now)
    clickGain.gain.linearRampToValueAtTime(0.24, now + 0.004)
    clickGain.gain.exponentialRampToValueAtTime(0.0001, now + 0.05)

    clickOsc.connect(clickGain)
    clickGain.connect(sfxBus)
    this.trackVoice(clickOsc, [clickOsc, clickGain])
    clickOsc.start(now)
    clickOsc.stop(now + 0.055)

    this.playNoiseBurst(ctx, sfxBus, now, {
      filterType: 'bandpass',
      freqStart: 1450 * jitter,
      q: 2.2,
      peakGain: 0.16,
      duration: 0.038,
    })
  }

  /** Light tactile stone tap for road painting. */
  playRoad(): void {
    const bus = this.prepareSfxContext()
    if (!bus) return
    const { ctx, sfxBus } = bus
    const now = ctx.currentTime
    const jitter = this.nextJitter()

    const tapOsc = ctx.createOscillator()
    const tapGain = ctx.createGain()
    tapOsc.type = 'triangle'
    tapOsc.frequency.setValueAtTime(700 * jitter, now)
    tapOsc.frequency.exponentialRampToValueAtTime(410 * jitter, now + 0.045)
    tapGain.gain.setValueAtTime(0.0001, now)
    tapGain.gain.linearRampToValueAtTime(0.18, now + 0.003)
    tapGain.gain.exponentialRampToValueAtTime(0.0001, now + 0.055)

    tapOsc.connect(tapGain)
    tapGain.connect(sfxBus)
    this.trackVoice(tapOsc, [tapOsc, tapGain])
    tapOsc.start(now)
    tapOsc.stop(now + 0.06)

    this.playNoiseBurst(ctx, sfxBus, now, {
      filterType: 'bandpass',
      freqStart: 1850 * jitter,
      q: 2.8,
      peakGain: 0.18,
      duration: 0.035,
    })
  }

  /** Rising major-triad harmonic chime for building upgrades. */
  playUpgrade(): void {
    const bus = this.prepareSfxContext()
    if (!bus) return
    const { ctx, sfxBus } = bus
    const now = ctx.currentTime
    const jitter = this.nextJitter(0.055)

    this.duckAmbience(-4, 0.36)

    // C5 -> E5 -> G5 -> C6
    const notes = [523.25, 659.25, 783.99, 1046.5]
    notes.forEach((freq, idx) => {
      const start = now + idx * 0.055
      const duration = idx === notes.length - 1 ? 0.42 : 0.24
      this.playTone(ctx, sfxBus, {
        type: 'triangle',
        freq: freq * jitter,
        start,
        duration,
        peakGain: idx === notes.length - 1 ? 0.22 : 0.17,
        attack: 0.008,
      })
      // Soft octave shimmer
      this.playTone(ctx, sfxBus, {
        type: 'sine',
        freq: freq * 2 * jitter,
        start,
        duration: duration * 0.75,
        peakGain: 0.055,
        attack: 0.01,
      })
    })
  }

  /** Lush pentatonic arpeggio fanfare for unlocking a new district. */
  playUnlock(): void {
    const bus = this.prepareSfxContext()
    if (!bus) return
    const { ctx, sfxBus } = bus
    const now = ctx.currentTime
    const jitter = this.nextJitter(0.055)

    this.duckAmbience(-6, 0.55)

    // Warm low fifth pad underneath the fanfare
    this.playTone(ctx, sfxBus, {
      type: 'sine',
      freq: 261.63 * jitter,
      start: now,
      duration: 0.75,
      peakGain: 0.15,
      attack: 0.04,
    })
    this.playTone(ctx, sfxBus, {
      type: 'sine',
      freq: 392.0 * jitter,
      start: now + 0.04,
      duration: 0.7,
      peakGain: 0.11,
      attack: 0.04,
    })

    // C5, D5, E5, G5, A5, C6 pentatonic arpeggio
    const pentatonic = [523.25, 587.33, 659.25, 783.99, 880.0, 1046.5]
    pentatonic.forEach((freq, idx) => {
      const start = now + idx * 0.062
      const isFinal = idx === pentatonic.length - 1
      this.playTone(ctx, sfxBus, {
        type: 'triangle',
        freq: freq * jitter,
        start,
        duration: isFinal ? 0.55 : 0.28,
        peakGain: isFinal ? 0.22 : 0.15,
        attack: 0.008,
      })
    })
  }

  /** Soft low muffled puff for demolition or clearing. */
  playDemolish(): void {
    const bus = this.prepareSfxContext()
    if (!bus) return
    const { ctx, sfxBus } = bus
    const now = ctx.currentTime
    const jitter = this.nextJitter(0.07)

    this.duckAmbience(-3, 0.25)

    const puffOsc = ctx.createOscillator()
    const puffGain = ctx.createGain()
    puffOsc.type = 'sine'
    puffOsc.frequency.setValueAtTime(115 * jitter, now)
    puffOsc.frequency.exponentialRampToValueAtTime(42 * jitter, now + 0.18)
    puffGain.gain.setValueAtTime(0.0001, now)
    puffGain.gain.linearRampToValueAtTime(0.26, now + 0.012)
    puffGain.gain.exponentialRampToValueAtTime(0.0001, now + 0.2)

    puffOsc.connect(puffGain)
    puffGain.connect(sfxBus)
    this.trackVoice(puffOsc, [puffOsc, puffGain])
    puffOsc.start(now)
    puffOsc.stop(now + 0.21)

    this.playNoiseBurst(ctx, sfxBus, now, {
      filterType: 'lowpass',
      freqStart: 540 * jitter,
      freqEnd: 135 * jitter,
      q: 1.0,
      peakGain: 0.28,
      duration: 0.24,
    })
  }

  /** Light sparkle/chime for visitor applause, sparkle, heart, or firework reactions. */
  playReact(kind: TownAudioReactKind = 'sparkle'): void {
    const bus = this.prepareSfxContext()
    if (!bus) return
    const { ctx, sfxBus } = bus
    const now = ctx.currentTime
    const jitter = this.nextJitter()

    if (kind === 'applause') {
      const offsets = [0, 0.065, 0.135]
      offsets.forEach((dt, idx) => {
        const localJitter = this.nextJitter()
        this.playNoiseBurst(ctx, sfxBus, now + dt, {
          filterType: 'bandpass',
          freqStart: (1250 + idx * 120) * localJitter,
          q: 1.9,
          peakGain: 0.15,
          duration: 0.042,
        })
      })
      this.playTone(ctx, sfxBus, {
        type: 'triangle',
        freq: 659.25 * jitter,
        start: now + 0.02,
        duration: 0.16,
        peakGain: 0.12,
        attack: 0.006,
      })
      return
    }

    if (kind === 'heart') {
      const chord = [783.99, 987.77, 1174.66] // G5, B5, D6
      chord.forEach((freq, idx) => {
        this.playTone(ctx, sfxBus, {
          type: 'sine',
          freq: freq * jitter,
          start: now + idx * 0.055,
          duration: 0.28,
          peakGain: 0.15,
          attack: 0.01,
        })
      })
      return
    }

    if (kind === 'firework') {
      this.duckAmbience(-2.5, 0.35)
      // Rising whistle chirp
      const chirp = ctx.createOscillator()
      const chirpGain = ctx.createGain()
      chirp.type = 'sine'
      chirp.frequency.setValueAtTime(520 * jitter, now)
      chirp.frequency.exponentialRampToValueAtTime(1480 * jitter, now + 0.14)
      chirpGain.gain.setValueAtTime(0.0001, now)
      chirpGain.gain.linearRampToValueAtTime(0.12, now + 0.02)
      chirpGain.gain.exponentialRampToValueAtTime(0.0001, now + 0.15)
      chirp.connect(chirpGain)
      chirpGain.connect(sfxBus)
      this.trackVoice(chirp, [chirp, chirpGain])
      chirp.start(now)
      chirp.stop(now + 0.16)

      // Shimmering burst
      this.playNoiseBurst(ctx, sfxBus, now + 0.13, {
        filterType: 'bandpass',
        freqStart: 2400 * jitter,
        freqEnd: 900 * jitter,
        q: 1.5,
        peakGain: 0.18,
        duration: 0.2,
      })
      ;[1318.51, 1567.98, 2093.0].forEach((freq, idx) => {
        this.playTone(ctx, sfxBus, {
          type: 'sine',
          freq: freq * jitter,
          start: now + 0.14 + idx * 0.04,
          duration: 0.26,
          peakGain: 0.11,
          attack: 0.005,
        })
      })
      return
    }

    // Default 'sparkle': bright crystalline 3-note twinkle
    ;[1318.51, 1661.22, 1975.53].forEach((freq, idx) => {
      this.playTone(ctx, sfxBus, {
        type: 'sine',
        freq: freq * jitter,
        start: now + idx * 0.045,
        duration: 0.22,
        peakGain: 0.13,
        attack: 0.005,
      })
    })
  }

  /** Stops all audio, detaches event listeners, and closes the AudioContext cleanly. */
  dispose(): void {
    if (this.disposed) return
    this.disposed = true

    this.clearMuteSuspendTimer()
    this.clearDuckReleaseTimer()
    this.detachGestureUnlock()
    this.doc?.removeEventListener('visibilitychange', this.handleVisibilityChange)

    if (this.ambience) {
      const a = this.ambience
      for (const node of [a.surfSource, a.surfLfo, a.breezeSource, a.breezeLfo]) {
        try {
          node.stop()
        } catch {
          // Ignore if already stopped.
        }
      }
      for (const node of [
        a.surfSource,
        a.surfFilter,
        a.surfGain,
        a.surfLfo,
        a.surfLfoDepth,
        a.breezeSource,
        a.breezeFilter,
        a.breezeGain,
        a.breezeLfo,
        a.breezeLfoDepth,
      ]) {
        try {
          node.disconnect()
        } catch {
          // Ignore disconnect errors during teardown.
        }
      }
      this.ambience = null
    }

    for (const node of [this.ambienceBus, this.ambienceDuckBus, this.sfxBus, this.masterGain, this.masterLimiter]) {
      try {
        node?.disconnect()
      } catch {
        // Ignore disconnect errors.
      }
    }
    this.ambienceBus = null
    this.ambienceDuckBus = null
    this.sfxBus = null
    this.masterGain = null
    this.masterLimiter = null
    this.burstBuffer = null

    if (this.ctx) {
      const ctx = this.ctx
      this.ctx = null
      if (ctx.state === 'running' && typeof ctx.suspend === 'function') {
        void ctx.suspend().catch(() => {})
      }
      if (ctx.state !== 'closed' && typeof ctx.close === 'function') {
        void ctx.close().catch(() => {})
      }
    }
  }

  // ── Internal helpers ──

  private readonly handleVisibilityChange = (): void => {
    if (this.disposed || !this.ctx) return
    if (this.doc?.hidden) {
      if (this.ctx.state === 'running') {
        void this.ctx.suspend().catch(() => {})
      }
    } else if (!this.muted) {
      if (this.ctx.state === 'suspended') {
        void this.ctx.resume().catch(() => {})
      }
      if (this.masterGain) {
        smoothParam(this.masterGain.gain, sliderToGain(this.volume), this.ctx.currentTime, MASTER_RAMP_TC)
      }
    }
  }

  private readonly handleGestureUnlock = (): void => {
    this.unlock()
  }

  private attachGestureUnlock(): void {
    if (this.gestureUnlockBound || !this.win) return
    this.gestureUnlockBound = true
    this.win.addEventListener('pointerdown', this.handleGestureUnlock, { passive: true })
    this.win.addEventListener('keydown', this.handleGestureUnlock, { passive: true })
  }

  private detachGestureUnlock(): void {
    if (!this.gestureUnlockBound || !this.win) return
    this.gestureUnlockBound = false
    this.win.removeEventListener('pointerdown', this.handleGestureUnlock)
    this.win.removeEventListener('keydown', this.handleGestureUnlock)
  }

  private clearMuteSuspendTimer(): void {
    if (this.muteSuspendTimer !== null) {
      clearTimeout(this.muteSuspendTimer)
      this.muteSuspendTimer = null
    }
  }

  private clearDuckReleaseTimer(): void {
    if (this.duckReleaseTimer !== null) {
      clearTimeout(this.duckReleaseTimer)
      this.duckReleaseTimer = null
    }
  }

  private nextJitter(spread = DEFAULT_PITCH_VARIATION): number {
    return pitchVariationFactor(spread, this.rng)
  }

  private ensureGraph(): AudioContext | null {
    if (this.disposed) return null
    if (this.ctx) return this.ctx

    const ctx = this.createContextFn()
    if (!ctx) return null
    this.ctx = ctx

    const masterGain = ctx.createGain()
    masterGain.gain.value = 0

    const ambienceBus = ctx.createGain()
    ambienceBus.gain.value = dbToGain(AMBIENCE_BASE_DB)

    const ambienceDuckBus = ctx.createGain()
    ambienceDuckBus.gain.value = 1

    const sfxBus = ctx.createGain()
    sfxBus.gain.value = dbToGain(SFX_BASE_DB)

    ambienceBus.connect(ambienceDuckBus)
    ambienceDuckBus.connect(masterGain)
    sfxBus.connect(masterGain)

    if (typeof ctx.createDynamicsCompressor === 'function') {
      const limiter = ctx.createDynamicsCompressor()
      limiter.threshold.value = -6
      limiter.knee.value = 6
      limiter.ratio.value = 8
      limiter.attack.value = 0.003
      limiter.release.value = 0.25
      masterGain.connect(limiter)
      limiter.connect(ctx.destination)
      this.masterLimiter = limiter
    } else {
      masterGain.connect(ctx.destination)
    }

    this.masterGain = masterGain
    this.ambienceBus = ambienceBus
    this.ambienceDuckBus = ambienceDuckBus
    this.sfxBus = sfxBus

    this.setupAmbienceLayers(ctx, ambienceBus)
    this.applyAmbienceProfile(this.localHour, true)
    return ctx
  }

  private setupAmbienceLayers(ctx: AudioContext, ambienceBus: GainNode): void {
    const brownBuf = createLoopableNoiseBuffer(ctx, 'brown', this.rng)
    const pinkBuf = createLoopableNoiseBuffer(ctx, 'pink', this.rng)

    // Layer 1: Rolling coastal surf (brown noise -> LFO-modulated lowpass)
    const surfSource = ctx.createBufferSource()
    surfSource.buffer = brownBuf
    surfSource.loop = true

    const surfFilter = ctx.createBiquadFilter()
    surfFilter.type = 'lowpass'
    surfFilter.Q.value = 0.7

    const surfGain = ctx.createGain()
    surfGain.gain.value = dbToGain(-10)

    const surfLfo = ctx.createOscillator()
    surfLfo.type = 'sine'
    surfLfo.frequency.value = 0.11 // ~9s gentle ocean swell cycle
    const surfLfoDepth = ctx.createGain()
    surfLfoDepth.gain.value = 95

    surfLfo.connect(surfLfoDepth)
    surfLfoDepth.connect(surfFilter.frequency)

    surfSource.connect(surfFilter)
    surfFilter.connect(surfGain)
    surfGain.connect(ambienceBus)

    // Layer 2: Soft day/night harbor breeze (pink noise -> slow bandpass)
    const breezeSource = ctx.createBufferSource()
    breezeSource.buffer = pinkBuf
    breezeSource.loop = true

    const breezeFilter = ctx.createBiquadFilter()
    breezeFilter.type = 'bandpass'
    breezeFilter.Q.value = 1.15

    const breezeGain = ctx.createGain()
    breezeGain.gain.value = dbToGain(-20)

    const breezeLfo = ctx.createOscillator()
    breezeLfo.type = 'sine'
    breezeLfo.frequency.value = 0.07
    const breezeLfoDepth = ctx.createGain()
    breezeLfoDepth.gain.value = 110

    breezeLfo.connect(breezeLfoDepth)
    breezeLfoDepth.connect(breezeFilter.frequency)

    breezeSource.connect(breezeFilter)
    breezeFilter.connect(breezeGain)
    breezeGain.connect(ambienceBus)

    surfSource.start()
    surfLfo.start()
    breezeSource.start()
    breezeLfo.start()

    this.ambience = {
      surfSource,
      surfFilter,
      surfGain,
      surfLfo,
      surfLfoDepth,
      breezeSource,
      breezeFilter,
      breezeGain,
      breezeLfo,
      breezeLfoDepth,
    }
  }

  private applyAmbienceProfile(hour: number, immediate: boolean): void {
    if (!this.ctx || !this.ambience) return
    const dayFactor = computeDayFactor(hour)
    const now = this.ctx.currentTime

    // Calm night tide (warm 260 Hz surf, hushed breeze) vs bright daytime coastal air (520 Hz surf, airy breeze).
    const surfCutoff = 260 + 260 * dayFactor
    const surfLevel = dbToGain(-11 + 2 * dayFactor)
    const breezeCutoff = 520 + 680 * dayFactor
    const breezeLevel = dbToGain(-26 + 11 * dayFactor)

    if (immediate) {
      this.ambience.surfFilter.frequency.value = surfCutoff
      this.ambience.surfGain.gain.value = surfLevel
      this.ambience.breezeFilter.frequency.value = breezeCutoff
      this.ambience.breezeGain.gain.value = breezeLevel
      return
    }

    smoothParam(this.ambience.surfFilter.frequency, surfCutoff, now, AMBIENCE_RAMP_TC)
    smoothParam(this.ambience.surfGain.gain, surfLevel, now, AMBIENCE_RAMP_TC)
    smoothParam(this.ambience.breezeFilter.frequency, breezeCutoff, now, AMBIENCE_RAMP_TC)
    smoothParam(this.ambience.breezeGain.gain, breezeLevel, now, AMBIENCE_RAMP_TC)
  }

  private duckAmbience(dipDb: number, holdSec: number): void {
    if (!this.ctx || !this.ambienceDuckBus) return
    const now = this.ctx.currentTime
    const duckGain = dbToGain(Math.min(0, dipDb))
    smoothParam(this.ambienceDuckBus.gain, duckGain, now, DUCK_ATTACK_TC)

    this.clearDuckReleaseTimer()
    this.duckReleaseTimer = setTimeout(() => {
      this.duckReleaseTimer = null
      if (!this.disposed && this.ctx && this.ambienceDuckBus) {
        smoothParam(this.ambienceDuckBus.gain, 1, this.ctx.currentTime, DUCK_RELEASE_TC)
      }
    }, Math.max(80, Math.round(holdSec * 1000)))
  }

  private prepareSfxContext(): { ctx: AudioContext; sfxBus: GainNode } | null {
    if (this.disposed || this.muted || this.doc?.hidden) return null
    if (this.activeSfxVoices >= MAX_CONCURRENT_SFX_VOICES) return null
    const ctx = this.ensureGraph()
    if (!ctx || !this.sfxBus) return null
    if (ctx.state === 'suspended') {
      void ctx.resume().catch(() => {})
    }
    if (this.masterGain) {
      smoothParam(this.masterGain.gain, sliderToGain(this.volume), ctx.currentTime, MASTER_RAMP_TC)
    }
    return { ctx, sfxBus: this.sfxBus }
  }

  private trackVoice(source: AudioScheduledSourceNode, nodes: AudioNode[]): void {
    this.activeSfxVoices += 1
    let cleaned = false
    source.onended = () => {
      if (cleaned) return
      cleaned = true
      this.activeSfxVoices = Math.max(0, this.activeSfxVoices - 1)
      for (const node of nodes) {
        try {
          node.disconnect()
        } catch {
          // Ignore disconnect errors.
        }
      }
    }
  }

  private playTone(
    ctx: AudioContext,
    sfxBus: GainNode,
    opts: {
      type: OscillatorType
      freq: number
      start: number
      duration: number
      peakGain: number
      attack: number
    },
  ): void {
    const osc = ctx.createOscillator()
    const gain = ctx.createGain()
    osc.type = opts.type
    osc.frequency.setValueAtTime(opts.freq, opts.start)
    gain.gain.setValueAtTime(0.0001, opts.start)
    gain.gain.linearRampToValueAtTime(opts.peakGain, opts.start + opts.attack)
    gain.gain.exponentialRampToValueAtTime(0.0001, opts.start + opts.duration)

    osc.connect(gain)
    gain.connect(sfxBus)
    this.trackVoice(osc, [osc, gain])
    osc.start(opts.start)
    osc.stop(opts.start + opts.duration + 0.015)
  }

  private playNoiseBurst(
    ctx: AudioContext,
    sfxBus: GainNode,
    start: number,
    opts: {
      filterType: BiquadFilterType
      freqStart: number
      freqEnd?: number
      q: number
      peakGain: number
      duration: number
    },
  ): void {
    if (!this.burstBuffer) {
      this.burstBuffer = createBurstNoiseBuffer(ctx, 0.3, this.rng)
    }
    const src = ctx.createBufferSource()
    src.buffer = this.burstBuffer
    const filter = ctx.createBiquadFilter()
    filter.type = opts.filterType
    filter.Q.value = opts.q
    filter.frequency.setValueAtTime(opts.freqStart, start)
    if (opts.freqEnd !== undefined) {
      filter.frequency.exponentialRampToValueAtTime(Math.max(40, opts.freqEnd), start + opts.duration)
    }
    const gain = ctx.createGain()
    gain.gain.setValueAtTime(0.0001, start)
    gain.gain.linearRampToValueAtTime(opts.peakGain, start + 0.004)
    gain.gain.exponentialRampToValueAtTime(0.0001, start + opts.duration)

    src.connect(filter)
    filter.connect(gain)
    gain.connect(sfxBus)
    this.trackVoice(src, [src, filter, gain])
    src.start(start)
    src.stop(start + opts.duration + 0.01)
  }
}
