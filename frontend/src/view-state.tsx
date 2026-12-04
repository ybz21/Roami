import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type Dispatch, type MutableRefObject, type ReactNode, type SetStateAction } from 'react'
import { readPersisted, WorkspaceStateStore, writePersisted, type StatePolicy, type ViewStateScope } from './workspace-state'

const WorkspaceState = createContext<WorkspaceStateStore | null>(null)
const ViewState = createContext<ViewStateScope | null>(null)
const PageRetention = createContext(() => () => {})

export function WorkspaceStateProvider({ store, children }: { store?: WorkspaceStateStore; children: ReactNode }) {
  const parent = useContext(WorkspaceState)
  const owned = useRef<WorkspaceStateStore>()
  if (!store && !parent && !owned.current) owned.current = new WorkspaceStateStore()
  const state = store || parent || owned.current!
  useEffect(() => {
    if (parent === state) return
    const warn = (event: BeforeUnloadEvent) => { if (state.hasDrafts()) { event.preventDefault(); event.returnValue = '' } }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [parent, state])
  return <WorkspaceState.Provider value={state}>{children}</WorkspaceState.Provider>
}
export function useWorkspaceStateStore() {
  const parent = useContext(WorkspaceState)
  const owned = useRef<WorkspaceStateStore>()
  if (!parent && !owned.current) owned.current = new WorkspaceStateStore()
  return parent || owned.current!
}
export function ViewStateProvider({ scope, retain, children }: { scope: ViewStateScope; retain?: () => () => void; children: ReactNode }) {
  const inherited = useContext(PageRetention)
  return <ViewState.Provider value={scope}><PageRetention.Provider value={retain || inherited}>{children}</PageRetention.Provider></ViewState.Provider>
}
export function useViewRetention() { return useContext(PageRetention) }

export function useViewScope(override?: ViewStateScope | null) {
  const parent = useContext(ViewState), store = useWorkspaceStateStore(), id = useId()
  const inherited = override === null ? null : override || parent
  const scope = useMemo(() => inherited || store.scope('instance', id), [inherited, store, id])
  useEffect(() => () => { if (!inherited) scope.clear() }, [inherited, scope])
  return scope
}

export type ViewStatePolicy<T> = StatePolicy | ((value: T) => StatePolicy)

export function useViewState<T,>(key: string, initial: T | (() => T), options?: { scope?: ViewStateScope | null; policy?: ViewStatePolicy<T> }): [T, Dispatch<SetStateAction<T>>] {
  const scope = useViewScope(options?.scope)
  const [fallback] = useState(() => typeof initial === 'function' ? (initial as () => T)() : initial)
  const policyFor = (value: T) => typeof options?.policy === 'function' ? options.policy(value) : options?.policy
  scope.initialize(key, fallback, policyFor(fallback))
  const snapshot = useCallback(() => (scope.has(key) ? scope.get<T>(key) as T : fallback), [scope, key, fallback])
  const subscribe = useCallback((listener: () => void) => scope.subscribe(key, listener), [scope, key])
  const value = useSyncExternalStore(subscribe, snapshot, snapshot)
  const setValue: Dispatch<SetStateAction<T>> = useCallback(action => {
    const previous = (scope.has(key) ? scope.get<T>(key) as T : fallback)
    const next = typeof action === 'function' ? (action as (value: T) => T)(previous) : action
    scope.set(key, next, policyFor(next))
  }, [scope, key, fallback, options?.policy])
  return [value, setValue]
}

// A reload-safe view state: storage only mirrors the scoped in-memory value.
export function usePersistedViewState<T,>(key: string, persistedKey: string, initial: T | (() => T), options: { policy?: ViewStatePolicy<T>; parse?: (raw: string) => T; serialize?: (value: T) => string | null } = {}): [T, Dispatch<SetStateAction<T>>] {
  const parseRef = useRef(options.parse), serializeRef = useRef(options.serialize)
  parseRef.current = options.parse; serializeRef.current = options.serialize
  const parse = (raw: string) => parseRef.current ? parseRef.current(raw) : JSON.parse(raw) as T
  const serialize = useCallback((value: T) => serializeRef.current ? serializeRef.current(value) : value == null ? null : JSON.stringify(value), [])
  const fallback = useMemo(() => {
    const seed = () => typeof initial === 'function' ? (initial as () => T)() : initial
    const raw = readPersisted(persistedKey)
    if (raw === null) return seed()
    try { return parse(raw) } catch { return seed() }
    // The persisted key identifies the value; later closures only affect its next read.
  }, [persistedKey])
  const [value, setValue] = useViewState<T>(key, fallback, { policy: options.policy })
  const [hydratedKey, setHydratedKey] = useState(persistedKey)
  useEffect(() => {
    if (hydratedKey === persistedKey) return
    setValue(fallback); setHydratedKey(persistedKey)
  }, [hydratedKey, persistedKey, fallback, setValue])
  useEffect(() => {
    if (hydratedKey !== persistedKey) return
    writePersisted(persistedKey, serialize(value))
  }, [hydratedKey, persistedKey, value, serialize])
  return [value, setValue]
}

// A ref-shaped adapter stores the value, never the React ref or a resource instance.
export function useViewRef<T,>(key: string, initial: T, policy: StatePolicy = 'view'): MutableRefObject<T> {
  const scope = useViewScope()
  return useMemo(() => ({ get current() { return (scope.has(key) ? scope.get<T>(key) as T : initial) }, set current(value: T) { scope.set(key, value, policy) } }), [scope, key, policy])
}
