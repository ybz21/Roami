// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react'
import { expect, it } from 'vitest'
import { WorkspaceStateStore } from '../../workspace-state'
import { FileWorkspaceStateProvider, useFileWorkspaceState } from './file-workspace-state'

it('uses node scopes in the same store to restore file workspaces', () => {
  const store = new WorkspaceStateStore(), first = store.scope('node', 'first', 'files'), second = store.scope('node', 'second', 'files')
  const wrapper = ({ children }: { children: React.ReactNode }) => <FileWorkspaceStateProvider scope={first}>{children}</FileWorkspaceStateProvider>
  const page = renderHook(() => useFileWorkspaceState('tabs', ['one']), { wrapper })
  act(() => page.result.current[1](tabs => [...tabs, 'two']))
  page.unmount()
  expect(second.get('tabs')).toBeUndefined()
  const restored = renderHook(() => useFileWorkspaceState('tabs', []), { wrapper })
  expect(restored.result.current[0]).toEqual(['one', 'two'])
  restored.unmount()
  expect(new WorkspaceStateStore().scope('node', 'first', 'files').get('tabs')).toBeUndefined()
})

it('persists and restores Files page state across full store reloads when persistKey is set', () => {
  localStorage.clear()
  const persistKey = 'roami.files.page:null'
  const firstStore = new WorkspaceStateStore()
  const firstWrapper = ({ children }: { children: React.ReactNode }) => (
    <FileWorkspaceStateProvider scope={firstStore.node(null).child('page', 'files')} persistKey={persistKey}>
      {children}
    </FileWorkspaceStateProvider>
  )
  const mounted = renderHook(() => ({
    path: useFileWorkspaceState('browser.path', ''),
    filesA: useFileWorkspaceState<string[]>('workspace.filesA', []),
    activeA: useFileWorkspaceState<string | null>('workspace.activeA', null),
    showHidden: useFileWorkspaceState('browser.showHidden', false),
  }), { wrapper: firstWrapper })

  act(() => {
    mounted.result.current.path[1]('/home/ai/.gemini')
    mounted.result.current.filesA[1](['/home/ai/.gemini/plans-dark.png'])
    mounted.result.current.activeA[1]('/home/ai/.gemini/plans-dark.png')
    mounted.result.current.showHidden[1](true)
  })
  mounted.unmount()

  // Simulate full browser refresh: brand-new WorkspaceStateStore instance.
  const reloadedStore = new WorkspaceStateStore()
  const reloadedWrapper = ({ children }: { children: React.ReactNode }) => (
    <FileWorkspaceStateProvider scope={reloadedStore.node(null).child('page', 'files')} persistKey={persistKey}>
      {children}
    </FileWorkspaceStateProvider>
  )
  const restored = renderHook(() => ({
    path: useFileWorkspaceState('browser.path', ''),
    filesA: useFileWorkspaceState<string[]>('workspace.filesA', []),
    activeA: useFileWorkspaceState<string | null>('workspace.activeA', null),
    showHidden: useFileWorkspaceState('browser.showHidden', false),
  }), { wrapper: reloadedWrapper })

  expect(restored.result.current.path[0]).toBe('/home/ai/.gemini')
  expect(restored.result.current.filesA[0]).toEqual(['/home/ai/.gemini/plans-dark.png'])
  expect(restored.result.current.activeA[0]).toBe('/home/ai/.gemini/plans-dark.png')
  expect(restored.result.current.showHidden[0]).toBe(true)
  restored.unmount()
  localStorage.clear()
})
