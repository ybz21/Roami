// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { WorkspaceStateStore } from '../../workspace-state'
import {
  filesPageMemoryKey,
  hydrateFilesPageScope,
  loadFilesPageMemory,
  subscribeFilesPageMemory,
} from './files-page-memory'

describe('files-page-memory', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => localStorage.clear())

  it('isolates local node from a remote node named local', () => {
    expect(filesPageMemoryKey(null)).toBe('roami.files.page:null')
    expect(filesPageMemoryKey('local')).toBe('roami.files.page:"local"')
    expect(filesPageMemoryKey('node-2')).toBe('roami.files.page:"node-2"')
    expect(filesPageMemoryKey(null)).not.toBe(filesPageMemoryKey('local'))
  })

  it('persists workspace and browser state and restores it into a fresh store after reload', () => {
    const key = filesPageMemoryKey(null)
    const firstStore = new WorkspaceStateStore()
    const firstScope = firstStore.node(null).child('page', 'files')
    const stop = subscribeFilesPageMemory(firstScope, key)

    firstScope.set('browser.path', '/home/ai/.gemini/plans-shots')
    firstScope.set('browser.history', ['', '/home/ai/.gemini/plans-shots'])
    firstScope.set('browser.histIdx', 1)
    firstScope.set('browser.showHidden', true)
    firstScope.set('browser.sortKey', 'mtime')
    firstScope.set('workspace.treeOpen', false)
    firstScope.set('workspace.filesA', ['/home/ai/.gemini/plans-shots/plans-dark.png'])
    firstScope.set('workspace.activeA', '/home/ai/.gemini/plans-shots/plans-dark.png')
    firstScope.set('workspace.filesB', ['/home/ai/notes.md'])
    firstScope.set('workspace.activeB', '/home/ai/notes.md')
    firstScope.set('workspace.focus', 'B')
    firstScope.set('workspace.swapped', true)
    firstScope.set('mobileFile', '/home/ai/.gemini/plans-shots/plans-dark.png')
    // Cache and unsaved drafts must stay out of localStorage.
    firstScope.set('browser.data', { path: '/home/ai', parent: '/', entries: [] }, 'cache')
    firstScope.child('file', '/home/ai/notes.md', 'source').set('edit', { draft: 'secret' }, 'draft')
    stop()

    const raw = localStorage.getItem(key) || ''
    expect(raw).not.toContain('entries')
    expect(raw).not.toContain('secret')

    const reloadedStore = new WorkspaceStateStore()
    const reloadedScope = reloadedStore.node(null).child('page', 'files')
    hydrateFilesPageScope(reloadedScope, key)

    expect(reloadedScope.get('browser.path')).toBe('/home/ai/.gemini/plans-shots')
    expect(reloadedScope.get('browser.history')).toEqual(['', '/home/ai/.gemini/plans-shots'])
    expect(reloadedScope.get('browser.histIdx')).toBe(1)
    expect(reloadedScope.get('browser.showHidden')).toBe(true)
    expect(reloadedScope.get('browser.sortKey')).toBe('mtime')
    expect(reloadedScope.get('workspace.treeOpen')).toBe(false)
    expect(reloadedScope.get('workspace.filesA')).toEqual(['/home/ai/.gemini/plans-shots/plans-dark.png'])
    expect(reloadedScope.get('workspace.activeA')).toBe('/home/ai/.gemini/plans-shots/plans-dark.png')
    expect(reloadedScope.get('workspace.filesB')).toEqual(['/home/ai/notes.md'])
    expect(reloadedScope.get('workspace.activeB')).toBe('/home/ai/notes.md')
    expect(reloadedScope.get('workspace.focus')).toBe('B')
    expect(reloadedScope.get('workspace.swapped')).toBe(true)
    expect(reloadedScope.get('mobileFile')).toBe('/home/ai/.gemini/plans-shots/plans-dark.png')
    expect(reloadedScope.has('browser.data')).toBe(false)
  })

  it('does not overwrite already-populated in-memory state when hydrating', () => {
    const key = filesPageMemoryKey(null)
    localStorage.setItem(key, JSON.stringify({ path: '/from-disk', showHidden: false }))

    const scope = new WorkspaceStateStore().node(null).child('page', 'files')
    scope.set('browser.path', '/live-in-memory')
    hydrateFilesPageScope(scope, key)

    expect(scope.get('browser.path')).toBe('/live-in-memory')
    expect(scope.get('browser.showHidden')).toBe(false)
  })

  it('sanitizes corrupt or inconsistent persisted snapshots', () => {
    const key = filesPageMemoryKey('remote')
    localStorage.setItem(key, '{bad json')
    expect(loadFilesPageMemory(key)).toBeNull()

    const longHistory = Array.from({ length: 60 }, (_, i) => `/dir-${i}`)
    localStorage.setItem(key, JSON.stringify({
      path: '/dir-55',
      history: longHistory,
      histIdx: 55,
      sortKey: 'invalid-sort',
      filesA: ['/a.txt', '/a.txt', '', 42, '/b.txt'],
      activeA: '/missing.txt',
      filesB: [],
      activeB: '/ghost.txt',
      focus: 'B',
    }))

    const sanitized = loadFilesPageMemory(key)!
    expect(sanitized.history).toHaveLength(50)
    expect(sanitized.history?.[0]).toBe('/dir-10')
    expect(sanitized.histIdx).toBe(45)
    expect(sanitized.sortKey).toBeUndefined()
    expect(sanitized.filesA).toEqual(['/a.txt', '/b.txt'])
    expect(sanitized.activeA).toBe('/a.txt')
    expect(sanitized.filesB).toEqual([])
    expect(sanitized.activeB).toBeNull()
    expect(sanitized.focus).toBe('A')
  })

  it('keeps saved memory intact if the in-memory scope is cleared on page tab close', () => {
    const key = filesPageMemoryKey(null)
    const scope = new WorkspaceStateStore().node(null).child('page', 'files')
    const stop = subscribeFilesPageMemory(scope, key)
    scope.set('browser.path', '/home/ai/codes')
    scope.clear()
    stop()

    expect(loadFilesPageMemory(key)?.path).toBe('/home/ai/codes')
  })

  it('flushes non-default state that arrived before subscription starts', () => {
    const key = filesPageMemoryKey(null)
    const scope = new WorkspaceStateStore().node(null).child('page', 'files')
    scope.set('workspace.filesA', ['/home/ai/opened-via-intent.md'])
    scope.set('workspace.activeA', '/home/ai/opened-via-intent.md')
    const stop = subscribeFilesPageMemory(scope, key)
    stop()

    expect(loadFilesPageMemory(key)).toMatchObject({
      filesA: ['/home/ai/opened-via-intent.md'],
      activeA: '/home/ai/opened-via-intent.md',
    })
  })
})
