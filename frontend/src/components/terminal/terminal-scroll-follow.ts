export type ScrollFollowDir = 'up' | 'down' | null

export interface TerminalScrollFollow {
  readonly enabled: boolean
  readonly following: boolean
  setEnabled: (enabled: boolean) => boolean
  onUserWheel: (deltaY: number, isNativeNormal: boolean, atBottom: boolean) => void
  onSendScroll: (dir: string, atBottomAfter: boolean) => void
  onScrollbarPointerDown: () => void
  onScrollbarPointerUp: (atBottom: boolean) => void
  onShiftPageKey: () => void
  onViewportScroll: (atBottom: boolean) => boolean
  shouldPinAfterWrite: (wasAtBottomBeforeWrite: boolean, isNormal: boolean) => boolean
}

// Detects CSI ... 3 J (ED 3: erase scrollback) in raw terminal output without string decoding.
export function containsEraseScrollback(data: Uint8Array): boolean {
  for (let i = 0; i + 3 < data.length; i++) {
    if (data[i] !== 0x1b || data[i + 1] !== 0x5b) continue
    let j = i + 2
    let param = 0
    let hasDigit = false
    let hasEraseScrollback = false
    while (j < data.length) {
      const b = data[j]
      if (b >= 0x30 && b <= 0x39) {
        param = param * 10 + (b - 0x30)
        hasDigit = true
        j++
        continue
      }
      if (b === 0x3b) {
        if (hasDigit && param === 3) hasEraseScrollback = true
        param = 0
        hasDigit = false
        j++
        continue
      }
      if (b === 0x4a) {
        if (hasEraseScrollback || (hasDigit && param === 3)) return true
      }
      if (b === 0x1b) j--
      break
    }
    i = j
  }
  return false
}

// Restores relative distance from bottom when a full clear+reprint (CSI 3J) wipes scrollback
// while the user was scrolled up reading history, preventing the viewport from stranding at row 0.
export function scrollRestoreTarget(
  baseY: number,
  linesFromBottom: number,
  pinToBottom: boolean,
  clearsScrollback: boolean,
): number | null {
  if (pinToBottom || !clearsScrollback || linesFromBottom <= 0 || baseY <= 0) return null
  return Math.max(0, baseY - linesFromBottom)
}

// Tracks bottom-follow intent for normal-screen terminals so long redraws keep the viewport
// pinned to latest output without fighting manual wheel, touch, or scrollbar drags.
export function createTerminalScrollFollow(initialEnabled = false): TerminalScrollFollow {
  let enabled = initialEnabled
  let following = initialEnabled
  let scrollbarDragging = false
  let lastUserDir: ScrollFollowDir = null

  return {
    get enabled() {
      return enabled
    },
    get following() {
      return following
    },
    setEnabled(next: boolean) {
      enabled = next
      following = next
      scrollbarDragging = false
      lastUserDir = null
      return following
    },
    onUserWheel(deltaY: number, isNativeNormal: boolean, atBottom: boolean) {
      if (deltaY < 0) {
        following = false
        lastUserDir = 'up'
      } else if (deltaY > 0) {
        lastUserDir = 'down'
        if (isNativeNormal && enabled && atBottom) {
          following = true
        }
      }
    },
    onSendScroll(dir: string, atBottomAfter: boolean) {
      if (dir === 'bottom') {
        following = enabled
        lastUserDir = 'down'
      } else if (dir === 'up') {
        following = false
        lastUserDir = 'up'
      } else if (dir === 'down') {
        lastUserDir = 'down'
        following = enabled && atBottomAfter
      }
    },
    onScrollbarPointerDown() {
      scrollbarDragging = true
      following = false
      lastUserDir = null
    },
    onScrollbarPointerUp(atBottom: boolean) {
      if (!scrollbarDragging) return
      scrollbarDragging = false
      if (enabled && atBottom) {
        following = true
      }
    },
    onShiftPageKey() {
      following = false
      lastUserDir = null
    },
    onViewportScroll(atBottom: boolean) {
      if (!enabled || scrollbarDragging) return false
      if (following) return !atBottom
      if (lastUserDir === 'down' && atBottom) {
        following = true
      }
      return false
    },
    shouldPinAfterWrite(wasAtBottomBeforeWrite: boolean, isNormal: boolean) {
      if (!isNormal || !enabled || scrollbarDragging) return false
      if (following) return true
      if (wasAtBottomBeforeWrite && lastUserDir !== 'up') {
        following = true
        return true
      }
      return false
    },
  }
}
