import { createContext, useContext, useEffect, useSyncExternalStore, type DependencyList, type EffectCallback, type ReactNode } from 'react'

const PageActivity = createContext(true)
const RouteActivity = createContext(true)
const subscribeVisibility = (listener: () => void) => {
  document.addEventListener('visibilitychange', listener)
  return () => document.removeEventListener('visibilitychange', listener)
}
const documentVisible = () => !document.hidden

export function PageActivityProvider({ active, children }: { active: boolean; children: ReactNode }) {
  const visible = useSyncExternalStore(subscribeVisibility, documentVisible, () => true)
  return (
    <RouteActivity.Provider value={active}>
      <PageActivity.Provider value={active && visible}>{children}</PageActivity.Provider>
    </RouteActivity.Provider>
  )
}

export function usePageActive() { return useContext(PageActivity) }
export function useRouteActive() { return useContext(RouteActivity) }

// Suspend subscriptions and recurring work without discarding the page's local state.
export function usePageEffect(effect: EffectCallback, dependencies?: DependencyList) {
  const active = usePageActive()
  useEffect(() => active ? effect() : undefined, dependencies ? [active, ...dependencies] : undefined)
}

// Track route visibility only; lets long-lived resources (like Terminal) handle document.hidden via self-heal.
export function useRouteEffect(effect: EffectCallback, dependencies?: DependencyList) {
  const active = useRouteActive()
  useEffect(() => active ? effect() : undefined, dependencies ? [active, ...dependencies] : undefined)
}
