export interface TerminalDimensions { cols: number; rows: number }

// 首次 attach 已通过 WebSocket query 携带真实尺寸，不需要再故意 cols-1 → cols 抖两次。
// 原生窗格由服务端 VT 快照与 focus 消息精确同步尺寸，无需自动抖动；仅旧 tmux 在真实尺寸变化或强制重同步时 jiggle。
export function shouldJiggleAfterAttach(
  previous: TerminalDimensions | null,
  current: TerminalDimensions,
  forced: boolean,
  nativePane = false,
): boolean {
  if (nativePane) return false
  if (forced) return true
  return !!previous && (previous.cols !== current.cols || previous.rows !== current.rows)
}

/** 久置回前台要修到哪一层，见 resumeHealFor。 */
export type ResumeHeal = 'none' | 'renderer' | 'renderer+content'

/** 超过这么久没回来，就当作内容也已经坏了。 */
export const RESUME_RESYNC_MS = 10000

// 「花屏」分两层，修法相反，所以离开时长决定修到哪一层：
//   渲染器层——画布/纹理图集坏了，缓冲里的内容其实是对的，重建渲染器就好；
//   内容层——旧 tmux 久置期间被其他客户端改尺寸后，需抖尺寸触发双 SIGWINCH 逼 TUI 重排。
// 原生窗格回前台已通过 focus 同步真实尺寸，只需重建渲染器，不再发虚假 cols-1→cols 双 SIGWINCH。
export function resumeHealFor(awayMs: number, nativePane = false): ResumeHeal {
  if (awayMs <= 1500) return 'none'
  if (nativePane) return 'renderer'
  return awayMs > RESUME_RESYNC_MS ? 'renderer+content' : 'renderer'
}
