/**
 * Compact 16kHz mono WAV recorder for Roami's /api/sdk/speech/transcribe endpoint,
 * with automatic fallback to browser SpeechRecognition when microphone/ASR is unavailable.
 */

export interface ActiveRecording {
  stop: () => Promise<Blob>
  cancel: () => void
}

function encodeWav16kMono(samples: Float32Array, sampleRate: number): Blob {
  const ratio = sampleRate / 16000
  const outLen = Math.max(1, Math.floor(samples.length / ratio))
  const pcm = new Int16Array(outLen)
  for (let i = 0; i < outLen; i++) {
    const s = Math.max(-1, Math.min(1, samples[Math.floor(i * ratio)] || 0))
    pcm[i] = s < 0 ? s * 0x8000 : s * 0x7fff
  }
  const buf = new ArrayBuffer(44 + pcm.byteLength)
  const view = new DataView(buf)
  const writeStr = (off: number, str: string) => {
    for (let i = 0; i < str.length; i++) view.setUint8(off + i, str.charCodeAt(i))
  }
  writeStr(0, 'RIFF')
  view.setUint32(4, 36 + pcm.byteLength, true)
  writeStr(8, 'WAVE')
  writeStr(12, 'fmt ')
  view.setUint32(16, 16, true)
  view.setUint16(20, 1, true) // PCM
  view.setUint16(22, 1, true) // mono
  view.setUint32(24, 16000, true)
  view.setUint32(28, 32000, true)
  view.setUint16(32, 2, true)
  view.setUint16(34, 16, true)
  writeStr(36, 'data')
  view.setUint32(40, pcm.byteLength, true)
  new Int16Array(buf, 44).set(pcm)
  return new Blob([buf], { type: 'audio/wav' })
}

export async function startWavRecording(): Promise<ActiveRecording> {
  if (typeof navigator === 'undefined' || !navigator.mediaDevices?.getUserMedia) {
    throw new Error('Microphone requires HTTPS secure context')
  }
  const stream = await navigator.mediaDevices.getUserMedia({ audio: true })
  const AudioCtx = window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext
  const ctx = new AudioCtx()
  const src = ctx.createMediaStreamSource(stream)
  const processor = ctx.createScriptProcessor(4096, 1, 1)
  const chunks: Float32Array[] = []
  let total = 0

  processor.onaudioprocess = (ev) => {
    const ch = ev.inputBuffer.getChannelData(0)
    chunks.push(new Float32Array(ch))
    total += ch.length
  }
  src.connect(processor)
  processor.connect(ctx.destination)

  const cleanup = () => {
    try {
      processor.disconnect()
      src.disconnect()
    } catch {
      // ignore
    }
    stream.getTracks().forEach((t) => t.stop())
    void ctx.close().catch(() => {})
  }

  return {
    stop: async () => {
      const sr = ctx.sampleRate
      cleanup()
      const merged = new Float32Array(total)
      let offset = 0
      for (const c of chunks) {
        merged.set(c, offset)
        offset += c.length
      }
      return encodeWav16kMono(merged, sr)
    },
    cancel: cleanup,
  }
}

export function startBrowserSpeechFallback(locale: string): Promise<string> {
  return new Promise((resolve, reject) => {
    const SpeechRec = (window as unknown as Record<string, any>).SpeechRecognition ||
      (window as unknown as Record<string, any>).webkitSpeechRecognition
    if (!SpeechRec) {
      reject(new Error('Speech recognition unavailable'))
      return
    }
    const rec = new SpeechRec()
    rec.lang = locale || 'zh-CN'
    rec.interimResults = false
    rec.maxAlternatives = 1
    rec.onresult = (ev: any) => {
      const text = ev?.results?.[0]?.[0]?.transcript || ''
      resolve(String(text).trim())
    }
    rec.onerror = (ev: any) => reject(new Error(ev?.error || 'Speech recognition failed'))
    rec.start()
  })
}
