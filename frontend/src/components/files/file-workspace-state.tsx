import { createContext, useContext, useEffect, useMemo, type ReactNode } from 'react'
import { WorkspaceStateProvider, useViewScope, useViewState } from '../../view-state'
import type { StatePolicy, ViewStateScope } from '../../workspace-state'
import { hydrateFilesPageScope, subscribeFilesPageMemory } from './files-page-memory'

const FileWorkspaceState = createContext<ViewStateScope | null>(null)

export function FileWorkspaceStateProvider({ scope, persistKey, children }: { scope?: ViewStateScope; persistKey?: string; children: ReactNode }) {
  const inherited = useViewScope(scope)
  // Hydrate missing keys synchronously before children run scope.initialize with defaults.
  useMemo(() => {
    if (persistKey) hydrateFilesPageScope(inherited, persistKey)
  }, [inherited, persistKey])
  useEffect(() => {
    if (!persistKey) return
    return subscribeFilesPageMemory(inherited, persistKey)
  }, [inherited, persistKey])
  return <WorkspaceStateProvider store={inherited.store}><FileWorkspaceState.Provider value={inherited}>{children}</FileWorkspaceState.Provider></WorkspaceStateProvider>
}
export function useFileWorkspaceState<T,>(key: string, initial: T | (() => T), policy?: StatePolicy) {
  const scope = useContext(FileWorkspaceState)
  return useViewState(key, initial, { scope, policy })
}
export function useFileResourceScope(path: string, preview = false) {
  const workspace = useContext(FileWorkspaceState), inherited = useViewScope()
  const parent = workspace || inherited
  return useMemo(() => parent.child('file', path, preview ? 'preview' : 'source'), [parent, path, preview])
}
export function useForgetFilePageView() {
  const workspace = useContext(FileWorkspaceState)
  return (path: string, preview = false) => workspace?.child('file', path, preview ? 'preview' : 'source').clear()
}
