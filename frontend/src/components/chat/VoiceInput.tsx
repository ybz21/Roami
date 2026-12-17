import { usePageActive, usePageEffect } from '../../page-activity'
// 微信式语音输入：会话页右下角悬浮麦克风按钮。
// 长按开始录音 → 松开识别 → 文本回填到输入框；录音中上滑可取消。
// 录音在浏览器内重采样成 16kHz 单声道 WAV(两家服务商都稳收)，再交后端识别。
import { useEffect, useRef, useState } from 'react'
import { App as AntApp, Tooltip } from 'antd'
import { useLayout } from '../../layout'
import { api, transcribe } from '../../api'
import { useI18n } from '../../i18n'
import { MicrophoneIcon } from '../../icons'
import { isHotkeyKeyUp, matchHotkey, useKeybindings } from '../shell/keybindings'

type Phase = 'idle' | 'requesting' | 'recording' | 'transcribing'

// 上滑超过该像素判为「取消」。
const CANCEL_DY = 90
// 录音时长下限：太短的误触不送去识别。
const MIN_MS = 500
// 一段录音最长这么久，到点自动收尾识别：忘了关也不会一直录下去
const MAX_MS = 5 * 60 * 1000

/**
 * 三种形态：悬浮（默认，右下角圆钮，手机用）/ inline（composer 控制条上的 pill）/
 * toolbar（会话工具条上的一枚扁平按钮，带「语音输入」字样——终端视图也能按住说话）。
 */
/** 快捷键在 设置 › 界面 › 快捷键 里改，默认 Mod+Shift+S。S 取 speak；Ctrl+Shift+V 是终端粘贴，不能占 */
/** 按住超过这么久再松开 = 对讲机式，松开即识别；更短 = 点一下，切换式 */
const HOLD_MS = 350

/**
 * hotkey：这一枚响应全局快捷键。同一时刻页面上可能挂着好几枚话筒（每份对话的 composer 都有一枚），
 * 只有当前视图的那枚传 true，不然一个键按下去几路一起录。
 * 键盘开的录音没有「松手」：再按一次识别，Esc 取消。
 */
export function VoiceInput({ accent, onResult, inline = false, toolbar = false, test = false, hotkey = false, disabled = false, scope = '' }: { accent: string; onResult: (text: string) => void; inline?: boolean; toolbar?: boolean; test?: boolean; hotkey?: boolean; disabled?: boolean; scope?: string }) {
  const pageActive = usePageActive()
  disabled = disabled || !pageActive
  const { t } = useI18n()
  const appMessage = AntApp?.useApp?.()?.message
  const message = appMessage ?? { info: () => {}, error: () => {}, success: () => {} }
  const kb = useKeybindings().voice
  // 鼠标：点一下开录、再点一下识别（GPT 那种）；触屏：按住说话、上滑取消（微信那种）
  const { coarse } = useLayout()
  const clickMode = test || !coarse
  const maxTimer = useRef<number | undefined>(undefined)
  const HOTKEY_LABEL = kb.label
  const hkRef = useRef(kb.key); hkRef.current = kb.key
  // 录音能力探测：getUserMedia/MediaRecorder 仅在安全上下文(HTTPS / localhost)可用。
  // 手机走 LAN 的 http:// 访问时 navigator.mediaDevices 为 undefined，按了也录不了，
  // 故按钮置灰并给出「需 HTTPS」的明确提示，而不是含糊的「麦克风被拒」。
  const micUsable = typeof navigator !== 'undefined'
    && !!navigator.mediaDevices?.getUserMedia
    && typeof window !== 'undefined' && typeof window.MediaRecorder !== 'undefined'
  const micHint = window.isSecureContext === false ? t('voice.insecureContext') : t('voice.unsupported')
  const [configured, setConfigured] = useState(false)
  const [phase, setPhase] = useState<Phase>('idle')
  const [secs, setSecs] = useState(0)
  const [cancelArmed, setCancelArmed] = useState(false)

  const recRef = useRef<MediaRecorder | null>(null)
  const streamRef = useRef<MediaStream | null>(null)
  const chunksRef = useRef<Blob[]>([])
  const pressedRef = useRef(false)   // 手指是否仍按住(应对授权异步期间的提前松手)
  const cancelRef = useRef(false)    // 松手时是否处于取消区
  const startYRef = useRef(0)
  const startTsRef = useRef(0)
  const byKeyRef = useRef(false)     // 这段录音是快捷键开的：覆盖层文案不同，结束靠再按一次
  const [byKey, setByKey] = useState(false)
  const timerRef = useRef<number | undefined>(undefined)
  const generation = useRef(0), resultRef = useRef(onResult)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const owner = useRef({ scope, disabled })
  if (owner.current.scope !== scope || owner.current.disabled !== disabled) { generation.current++; owner.current = { scope, disabled } }
  resultRef.current = onResult

  // 探测后端是否已配置可用的 ASR 服务商，未配置则按钮置灰提示去设置。
  useEffect(() => {
    const abort = new AbortController()
    setConfigured(false)
    api('GET', '/speech/config', undefined, { signal: abort.signal }).then((r) => {
      if (abort.signal.aborted) return
      const c = r?.data || {}
      const ok = c.provider === 'openai'
        ? !!c.openai?.apiKey
        : c.provider === 'volcano'
          ? !!(c.volcano?.apiKey || (c.volcano?.appId && c.volcano?.accessToken))
          : false
      setConfigured(ok)
    }).catch(() => { if (!abort.signal.aborted) setConfigured(false) })
    return () => abort.abort()
  }, [scope])

  // 卸载时兜底释放麦克风。
  useEffect(() => {
    setPhase('idle')
    return () => {
      generation.current++; pressedRef.current = false; cancelRef.current = true
      if (recRef.current) { recRef.current.onstop = null; recRef.current.ondataavailable = null; try { recRef.current.stop() } catch {} }
      stopTracks()
      if (timerRef.current) clearInterval(timerRef.current)
      if (maxTimer.current) clearTimeout(maxTimer.current)
    }
  }, [scope, disabled])

  const stopTracks = () => {
    streamRef.current?.getTracks().forEach((tk) => tk.stop())
    streamRef.current = null
  }

  const begin = async (clientY: number, viaKey = false) => {
    if (disabled || phase !== 'idle') return
    const ticket = generation.current
    byKeyRef.current = viaKey
    setByKey(viaKey)
    if (!micUsable) { message.error(micHint); return }
    if (!configured) { message.info(t('voice.notConfigured')); return }
    pressedRef.current = true
    cancelRef.current = false
    setCancelArmed(false)
    startYRef.current = clientY
    setPhase('requesting')
    let stream: MediaStream
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: true })
    } catch {
      if (ticket !== generation.current) return
      pressedRef.current = false
      setPhase('idle')
      message.error(t('voice.micDenied'))
      return
    }
    if (ticket !== generation.current || !pressedRef.current) { stream.getTracks().forEach((tk) => tk.stop()); if (ticket === generation.current) setPhase('idle'); return }
    streamRef.current = stream
    chunksRef.current = []
    let rec: MediaRecorder
    try { rec = new MediaRecorder(stream) }
    catch { stopTracks(); pressedRef.current = false; setPhase('idle'); message.error(t('voice.unsupported')); return }
    rec.ondataavailable = (e) => { if (ticket === generation.current && e.data.size) chunksRef.current.push(e.data) }
    rec.onstop = () => { stopTracks(); void finish(ticket) }
    recRef.current = rec
    rec.start()
    startTsRef.current = Date.now()
    setSecs(0)
    setPhase('recording')
    timerRef.current = window.setInterval(() => setSecs(Math.floor((Date.now() - startTsRef.current) / 1000)), 250)
    maxTimer.current = window.setTimeout(() => endRef.current(), MAX_MS)
  }

  const move = (clientY: number) => {
    if (phase !== 'recording') return
    const armed = startYRef.current - clientY > CANCEL_DY
    cancelRef.current = armed
    setCancelArmed(armed)
  }

  const end = () => {
    pressedRef.current = false
    if (timerRef.current) { clearInterval(timerRef.current); timerRef.current = undefined }
    if (maxTimer.current) { clearTimeout(maxTimer.current); maxTimer.current = undefined }
    if (phase === 'requesting') { setPhase('idle'); return } // 还没真正开录
    if (phase !== 'recording') return
    try { recRef.current?.stop() } catch { stopTracks(); setPhase('idle') } // onstop 里走 finish()
  }

  // 全局快捷键：keydown 捕获阶段拦下，别让 xterm / 输入框先吃掉。用 ref 读最新的 phase，监听器只挂一次
  const phaseRef = useRef<Phase>('idle')
  phaseRef.current = phase
  const beginRef = useRef(begin); beginRef.current = begin
  const endRef = useRef(end); endRef.current = end
  // 两用：按住不放 = 对讲机（keydown 开录、keyup 识别）；快速点一下 = 切换式（再按一次识别）。
  // 判据是 keydown 到 keyup 的间隔：超过 HOLD_MS 才算「按住」。S 键先松、修饰键后松也算一次 keyup
  const downAt = useRef(0)
  const holding = useRef(false)
  usePageEffect(() => {
    if (!hotkey || disabled) return
    const onDown = (e: KeyboardEvent) => {
      if (e.repeat) return
      if (matchHotkey(e, hkRef.current)) {
        const candidates = [...document.querySelectorAll<HTMLButtonElement>('[data-voice-hotkey="true"]')].filter(button => button.getClientRects().length && !button.disabled)
        const composer = document.activeElement?.closest('.conversation-composer')
        const target = candidates.find(button => button.classList.contains('rec')) || candidates.find(button => composer?.contains(button)) || candidates[0]
        if (target !== triggerRef.current) return
        e.preventDefault(); e.stopPropagation()
        if (phaseRef.current === 'idle') { downAt.current = Date.now(); holding.current = true; void beginRef.current(0, true) }
        else if (phaseRef.current === 'recording' || phaseRef.current === 'requesting') { holding.current = false; endRef.current() }
        return
      }
      if (e.key === 'Escape' && (phaseRef.current === 'recording' || phaseRef.current === 'requesting')) {
        e.preventDefault(); e.stopPropagation()
        cancelRef.current = true
        holding.current = false
        endRef.current()
      }
    }
    const onUp = (e: KeyboardEvent) => {
      if (!holding.current) return
      if (!isHotkeyKeyUp(e, hkRef.current)) return
      if (Date.now() - downAt.current < HOLD_MS) { holding.current = false; return } // 点一下：留给切换式
      holding.current = false
      if (phaseRef.current === 'recording' || phaseRef.current === 'requesting') endRef.current()
    }
    window.addEventListener('keydown', onDown, { capture: true })
    window.addEventListener('keyup', onUp, { capture: true })
    return () => {
      window.removeEventListener('keydown', onDown, { capture: true } as any)
      window.removeEventListener('keyup', onUp, { capture: true } as any)
    }
  }, [hotkey, disabled])

  // 录音停止后：取消 / 太短 / 正常识别。
  const finish = async (ticket: number) => {
    if (ticket !== generation.current) return
    const dur = Date.now() - startTsRef.current
    const blob = new Blob(chunksRef.current, { type: chunksRef.current[0]?.type || 'audio/webm' })
    if (cancelRef.current) { setPhase('idle'); return }
    if (dur < MIN_MS || blob.size === 0) { setPhase('idle'); message.info(t('voice.tooShort')); return }
    setPhase('transcribing')
    try {
      const wav = await toWav16k(blob)
      if (ticket !== generation.current) return
      const text = await transcribe(wav)
      if (ticket !== generation.current) return
      if (text.trim()) { resultRef.current(text.trim()); message.success(t('voice.recognized')) }
      else message.info(t('voice.empty'))
    } catch (e: any) {
      if (ticket === generation.current) message.error(t('voice.failed', { message: e.message || String(e) }))
    } finally {
      if (ticket === generation.current) setPhase('idle')
    }
  }

  const active = phase === 'recording' || phase === 'requesting'
  // GPT 式提示：名字 + 键帽。只给鼠标（粗指针下 .ant-tooltip 全站隐藏，长按弹出来收不掉）
  const tipped = clickMode && (toolbar || inline) && micUsable && configured
  const wrapTip = (btn: React.ReactElement) => (tipped && Tooltip
    ? <Tooltip mouseEnterDelay={0.35} title={<span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>{t(active ? 'voice.stopDictation' : 'voice.dictation')}{hotkey && <kbd style={{ padding: '1px 6px', borderRadius: 'var(--r-xs)', background: 'rgba(255,255,255,.16)', font: '500 var(--fs-micro)/1.4 var(--mono)' }}>{HOTKEY_LABEL}</kbd>}</span>}>{btn}</Tooltip>
    : btn)
  const mm = String(Math.floor(secs / 60)).padStart(2, '0')
  const ss = String(secs % 60).padStart(2, '0')
  if (test) {
    const label = t(phase === 'transcribing' ? 'composer.transcribing' : active ? 'voice.stopDictation' : 'voice.dictation')
    return <>
      <button type="button" className="tt-act tt-speech-test-button" disabled={disabled || !micUsable || !configured || phase === 'transcribing'} onClick={() => phase === 'idle' ? void begin(0) : end()}><MicrophoneIcon size={16} />{label}</button>
      <span role="status">{!micUsable ? micHint : active ? `${mm}:${ss}` : ''}</span>
    </>
  }

  return (
    <>
      {inline && (active || phase === 'transcribing') && <div className={'conversation-voice-state' + (cancelArmed ? ' is-cancelling' : '')} role="status"><MicrophoneIcon size={16} /><span><b>{phase === 'transcribing' ? t('composer.transcribing') : `${mm}:${ss}`}</b><small>{phase === 'requesting' ? t('voice.starting') : phase === 'transcribing' ? t('composer.transcribingHint') : byKey || clickMode ? t('voice.clickStop', { key: HOTKEY_LABEL }) : cancelArmed ? t('voice.releaseCancel') : t('voice.releaseSend')}</small></span></div>}
      {!inline && active && (
        <div style={{
          position: 'fixed', left: '50%', bottom: 130, transform: 'translateX(-50%)', zIndex: 60,
          minWidth: 220, padding: '16px 22px', borderRadius: 14, textAlign: 'center',
          background: cancelArmed ? 'rgba(180,40,40,0.95)' : 'rgba(30,30,30,0.92)',
          color: '#fff', boxShadow: '0 8px 32px rgba(0,0,0,0.45)', pointerEvents: 'none',
          transition: 'background .15s ease',
        }}>
          <div style={{ marginBottom: 6, display: 'flex', justifyContent: 'center' }}>
            <span className="cc-pulse" style={{ display: 'inline-flex', filter: cancelArmed ? 'grayscale(1) brightness(1.4)' : undefined }}>
              <MicrophoneIcon size={32} />
            </span>
          </div>
          <div style={{ fontFamily: 'ui-monospace, monospace', fontSize: 18, marginBottom: 6 }}>{mm}:{ss}</div>
          <div style={{ fontSize: 12, opacity: 0.85 }}>
            {phase === 'requesting' ? t('voice.starting') : byKey || clickMode ? t('voice.clickStop', { key: HOTKEY_LABEL }) : cancelArmed ? t('voice.releaseCancel') : t('voice.releaseSend')}
          </div>
        </div>
      )}
      {wrapTip(<button
        ref={triggerRef}
        data-voice-hotkey={hotkey && !disabled ? 'true' : undefined}
        data-cancelling={cancelArmed || undefined}
        type="button"
        className={toolbar ? `tt-tbtn tt-mic${active ? ' rec' : ''}` : inline ? `tt-pill ico tt-mic${active ? ' rec' : ''}` : undefined}
        title={tipped ? undefined : !micUsable ? micHint : configured ? t(clickMode ? 'voice.clickToTalk' : 'voice.holdToTalk') : t('voice.notConfigured')}
        aria-label={t(clickMode ? 'voice.clickToTalk' : 'voice.holdToTalk')}
        disabled={disabled || phase === 'transcribing'}
        onContextMenu={(e) => e.preventDefault()}
        {...(clickMode
          ? { onClick: () => { if (phase === 'idle') void begin(0); else if (active) end() } }
          : {
            onPointerDown: (e: React.PointerEvent) => { e.preventDefault(); (e.target as HTMLElement).setPointerCapture?.(e.pointerId); void begin(e.clientY) },
            onPointerMove: (e: React.PointerEvent) => move(e.clientY),
            onPointerUp: (e: React.PointerEvent) => { e.preventDefault(); end() },
            onPointerCancel: () => { cancelRef.current = true; end() },
          })}
        style={toolbar ? { touchAction: 'none' } : inline
          // 内联：控制条上的一枚 pill——静息时安静，按住说话才亮成强调色（.tt-mic.rec）。
          // 从前它静息就是一整块实心强调色，跟旁边那颗实心发送键抢，一条控制条两个"主动作"。
          ? { touchAction: 'none' }
          : {
            // 悬浮模式：右下角「微信式」麦克风。
            // bottom 用变量：手机上方向簇（13 §5.3）就落在这个角，不让开就会压住 ↓ / →
            position: 'absolute', right: 18, bottom: 'var(--fab-bottom, 54px)', zIndex: 25, width: 54, height: 54,
            borderRadius: '50%', cursor: 'pointer',
            border: 'none', touchAction: 'none', userSelect: 'none',
            display: 'flex', alignItems: 'center', justifyContent: 'center',
            background: cancelArmed ? '#d23' : accent,
            boxShadow: `0 4px 16px ${accent}66`,
            transform: active ? 'scale(1.12)' : 'scale(1)', transition: 'transform .12s ease, background .12s ease, box-shadow .12s ease',
            opacity: (configured && micUsable) ? 1 : 0.92,
          }}>
        <span className={(phase === 'recording' || phase === 'transcribing') ? 'cc-pulse' : undefined} style={{ display: 'inline-flex' }}>
          <MicrophoneIcon size={toolbar || inline ? 16 : 24} />
        </span>
        {toolbar && <span>{t('voice.input')}</span>}
      </button>)}
    </>
  )
}

// 把任意录音容器(webm/mp4/ogg…)解码并重采样为 16kHz 单声道 16bit PCM WAV。
async function toWav16k(blob: Blob): Promise<Blob> {
  const buf = await blob.arrayBuffer()
  const Ctx: typeof AudioContext = (window.AudioContext || (window as any).webkitAudioContext)
  const ctx = new Ctx()
  let decoded: AudioBuffer
  try { decoded = await ctx.decodeAudioData(buf) } finally { ctx.close() }
  const rate = 16000
  const frames = Math.max(1, Math.ceil(decoded.duration * rate))
  const off = new OfflineAudioContext(1, frames, rate)
  const src = off.createBufferSource()
  src.buffer = decoded
  src.connect(off.destination)
  src.start()
  const rendered = await off.startRendering()
  return encodeWav(rendered.getChannelData(0), rate)
}

function encodeWav(samples: Float32Array, rate: number): Blob {
  const out = new ArrayBuffer(44 + samples.length * 2)
  const v = new DataView(out)
  const str = (off: number, s: string) => { for (let i = 0; i < s.length; i++) v.setUint8(off + i, s.charCodeAt(i)) }
  str(0, 'RIFF'); v.setUint32(4, 36 + samples.length * 2, true); str(8, 'WAVE')
  str(12, 'fmt '); v.setUint32(16, 16, true); v.setUint16(20, 1, true); v.setUint16(22, 1, true)
  v.setUint32(24, rate, true); v.setUint32(28, rate * 2, true); v.setUint16(32, 2, true); v.setUint16(34, 16, true)
  str(36, 'data'); v.setUint32(40, samples.length * 2, true)
  let off = 44
  for (let i = 0; i < samples.length; i++) {
    const s = Math.max(-1, Math.min(1, samples[i]))
    v.setInt16(off, s < 0 ? s * 0x8000 : s * 0x7fff, true)
    off += 2
  }
  return new Blob([out], { type: 'audio/wav' })
}

export default VoiceInput
