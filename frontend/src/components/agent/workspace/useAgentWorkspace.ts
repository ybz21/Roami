import { useState } from 'react'

export type WorkspaceTab = 'tasks' | 'messages' | 'memory' | 'calendar'
type Workspace = { open: boolean; tab: WorkspaceTab }
const tabs = new Set(['tasks', 'messages', 'memory', 'calendar'])
function storedWorkspace(key: string): Workspace {
  try {
    const value = JSON.parse(localStorage.getItem(key) || 'null')
    if (typeof value?.open === 'boolean') {
      const tab = value.tab === 'activity' ? 'tasks' : value.tab === 'reminders' ? 'messages' : value.tab
      return { open: value.open, tab: tabs.has(tab) ? tab : 'tasks' }
    }
  } catch {}
  return { open: false, tab: 'tasks' }
}
export function useAgentWorkspace(node: string | null) {
  const key = `roami.agent.workspace.${node || 'local'}`
  const [states, setStates] = useState<Record<string, Workspace>>(() => ({ [key]: storedWorkspace(key) }))
  const value = states[key] || storedWorkspace(key)
  const change = (patch: Partial<Workspace>) => {
    const next = { ...value, ...patch }
    setStates(current => ({ ...current, [key]: next }))
    try { localStorage.setItem(key, JSON.stringify(next)) } catch {}
  }
  return { ...value, change }
}
