import { useCallback, useEffect, useState } from 'react'
import { savePreferences, usePreferences } from '../../preferences'

export type SessionViewMode = 'chat' | 'terminal'

export const SESSION_VIEW_MODE_KEY = 'roami.session.viewMode'
const CHANGE_EVENT = 'roami:session-view-mode'

export function readStoredSessionViewMode(): SessionViewMode | null {
  try {
    const raw = localStorage.getItem(SESSION_VIEW_MODE_KEY)
    return raw === 'chat' || raw === 'terminal' ? raw : null
  } catch {
    return null
  }
}

export function writeGlobalSessionViewMode(mode: SessionViewMode): void {
  try {
    localStorage.setItem(SESSION_VIEW_MODE_KEY, mode)
  } catch {
    // Keep in-memory state when storage is unavailable.
  }
  void savePreferences({ sessionViewMode: mode })
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent<SessionViewMode>(CHANGE_EVENT, { detail: mode }))
  }
}

/**
 * 通用会话渲染模式记忆（所有会话与 Swarm 成员共用，不再逐个会话反复开关）。
 * 优先读同步 localStorage 镜像（保证首帧不闪，且测试中清空 localStorage 后立刻反映），
 * 同时联动服务端 /preferences 与跨组件事件广播。
 */
export function useSessionViewMode(): [SessionViewMode | null, (mode: SessionViewMode) => void] {
  // Subscribe to preferences so async /preferences load triggers a re-read after mirroring to localStorage.
  usePreferences()
  const [, setTick] = useState(0)

  useEffect(() => {
    const sync = () => setTick(n => n + 1)
    window.addEventListener(CHANGE_EVENT, sync)
    window.addEventListener('storage', sync)
    return () => {
      window.removeEventListener(CHANGE_EVENT, sync)
      window.removeEventListener('storage', sync)
    }
  }, [])

  const mode = readStoredSessionViewMode()

  const setMode = useCallback((next: SessionViewMode) => {
    writeGlobalSessionViewMode(next)
    setTick(n => n + 1)
  }, [])

  return [mode, setMode]
}
