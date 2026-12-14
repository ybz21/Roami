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

// Tracks bottom-follow intent for normal-screen TUIs (such as agy) so long redraws keep
// the viewport pinned to latest output without fighting manual wheel, touch, or scrollbar drags.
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
