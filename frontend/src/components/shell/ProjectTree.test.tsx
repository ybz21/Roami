// @vitest-environment jsdom
import React from 'react'
import { afterEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { I18nProvider } from '../../i18n'
import antigravityLogo from '../../assets/agents/antigravity.svg'
import { setManagedSessionLabels } from '../sessions/session-label'
import { ProjectTree } from './ProjectTree'
import type { TreeTask } from './task-tree'

vi.mock('../../agent-registry', () => ({
  useRegisteredAgents: () => [
    { kind: 'native', displayName: 'Roami', driverMode: 'api', interactive: true },
    { kind: 'antigravity', displayName: 'Antigravity CLI', interactive: true },
  ],
}))

afterEach(() => { setManagedSessionLabels({}); cleanup() })
const task = (path: string, name: string, sessions: TreeTask['sessions']): TreeTask => ({ key: `wt:${path}`, path, name, branch: 'fix/rsi', ahead: 0, unfinished: false, sessions })

it('handles the first close menu click without opening the session row', async () => {
  const open = vi.fn()
  const close = vi.fn()
  render(<I18nProvider><ProjectTree tree={{ projects: [], loose: [{ name: 'test-session', label: 'Test session' }] }} activeTask={null} activeSession={null} onProject={vi.fn()} onSession={open} onKill={close} /></I18nProvider>)
  fireEvent.contextMenu(screen.getByRole('button', { name: 'Test session' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: /关闭会话|Close session/ }))
  expect(close).toHaveBeenCalledOnce()
  expect(close).toHaveBeenCalledWith('test-session')
  expect(open).not.toHaveBeenCalled()
})

it('shows the Antigravity logo in the session derive menu and keeps the selected parent', async () => {
  const derive = vi.fn()
  const worktree = task('/rsi', 'Session workspace', [{ name: 'parent', label: 'Parent session' }])
  render(<I18nProvider><ProjectTree tree={{ projects: [{ key: 'p', name: 'Roami', dir: '/repo', needs: 0, tasks: [worktree] }], loose: [] }} activeTask={null} activeSession={null} onProject={vi.fn()} onSession={vi.fn()} onNewInTask={derive} /></I18nProvider>)
  fireEvent.contextMenu(screen.getByRole('button', { name: 'Parent session' }))
  const entry = await screen.findByRole('menuitem', { name: 'Antigravity CLI' })
  expect(entry.querySelector('img')?.getAttribute('src')).toBe(antigravityLogo)
  fireEvent.click(entry)
  expect(derive).toHaveBeenCalledWith(worktree.key, 'antigravity', 'parent')

  fireEvent.contextMenu(screen.getByRole('button', { name: 'Parent session' }))
  const roamiEntry = await screen.findByRole('menuitem', { name: 'Roami' })
  fireEvent.click(roamiEntry)
  expect(derive).toHaveBeenCalledWith(worktree.key, 'native', 'parent')
})

it('shows recorded descendants under their parent and opens a child in its actual workspace', () => {
  const root = task('/rsi', 'RSI主任务', [{ name: 'parent', label: 'RSI修复', agent: 'codex' }, { name: 'child', label: '答案回归', parent: 'parent' }, { name: 'grandchild', label: '数值验证', parent: 'child' }])
  const separate = task('/verify', '独立验证', [{ name: 'cross', label: '跨区验证', parent: 'parent', agent: 'codex', at: Math.floor(Date.now() / 1000) - 180 }])
  const open = vi.fn()
  render(<I18nProvider><ProjectTree tree={{ projects: [{ key: 'p', name: 'Roami', dir: '/repo', needs: 0, tasks: [root, separate] }], loose: [] }} activeTask={separate.key} activeSession="cross" onProject={vi.fn()} onSession={open} /></I18nProvider>)
  const parent = screen.getByText('RSI修复').closest('.tt-tree-session-branch')!
  const child = screen.getByText('答案回归').closest('.tt-tree-session-branch')!
  const grandchild = screen.getByText('数值验证')
  expect(parent.querySelector('.tt-tree-children')?.contains(child)).toBe(true)
  expect(child.querySelector('.tt-tree-children')?.contains(grandchild)).toBe(true)
  const cross = screen.getByText('跨区验证').closest('button')!
  expect(parent.contains(cross)).toBe(true)
  expect(cross.querySelector('.tm')?.textContent).toBe('3m')
  expect(document.querySelector('.tt-tree .tt-session-location')).toBeNull()
  expect(screen.queryByText('fix/rsi')).toBeNull()
  expect(screen.queryByText('RSI主任务')).toBeNull()
  expect(screen.queryByText('独立验证')).toBeNull()
  expect(screen.queryByText(/工作区|Workspace|worktree/)).toBeNull()
  expect(cross.getAttribute('aria-current')).toBe('true')
  fireEvent.click(cross)
  expect(open).toHaveBeenCalledWith(separate.key, 'cross')
  expect(document.querySelectorAll('.tt-tree-row.on').length).toBe(1)
})

it('nests children across worktrees beneath a compact single-session parent without duplicating either', () => {
  const root = task('/rsi', 'RSI修复', [{ name: 'parent', label: 'RSI修复' }])
  const child = task('/check', 'RSI回归', [{ name: 'child', label: 'RSI回归', parent: 'parent' }])
  render(<ProjectTree tree={{ projects: [{ key: 'p', name: 'Roami', dir: '/repo', needs: 0, tasks: [root, child] }], loose: [] }} activeTask={null} activeSession={null} onProject={vi.fn()} onSession={vi.fn()} />)
  expect(screen.getAllByText('RSI修复').length).toBe(1)
  expect(screen.getAllByText('RSI回归').length).toBe(1)
  expect(screen.getByText('RSI修复').closest('.tt-tree-session-branch')?.querySelector('.tt-tree-children')?.contains(screen.getByText('RSI回归'))).toBe(true)
})

it('keeps unrelated sessions in one directory at the same level without a directory header', () => {
  const same = task('/same', '不应出现的目录标题', [{ name: 'a', label: '修复' }, { name: 'b', label: '独立检查' }])
  render(<ProjectTree tree={{ projects: [{ key: 'p', name: 'Roami', dir: '/repo', needs: 0, tasks: [same] }], loose: [] }} activeTask={null} activeSession={null} onProject={vi.fn()} onSession={vi.fn()} />)
  const roots = document.querySelector('.tt-tree-roots')!
  expect(roots.children.length).toBe(2)
  expect(screen.queryByText('不应出现的目录标题')).toBeNull()
  expect(document.querySelector('.tt-tree-children')).toBeNull()
})

it('opens the bound Swarm separately from an independent session in the same directory', () => {
  const openSwarm = vi.fn(), openSession = vi.fn()
  const worktree = task('/project', 'Project workspace', [
    { name: 'main-generation-2', label: 'Team Main' },
    { name: 'member', label: 'Team member' },
    { name: 'independent', label: 'Independent review', parent: 'member' },
  ])
  render(<I18nProvider><ProjectTree tree={{ projects: [{ key: 'promo', name: 'Promotion', dir: '/project', needs: 0, tasks: [worktree] }], loose: [{ name: 'main-generation-1', label: 'Retained Main' }] }}
    projectSwarms={[{ projectId: 'promo', id: 'swarm-id', name: 'Production team', state: 'blocked', pending: 1 }]}
    managedSwarmSessions={new Set(['main-generation-1', 'main-generation-2', 'member'])}
    activeSwarmProject="promo" activeTask={null} activeSession={null} onProject={vi.fn()} onSession={openSession} onSwarm={openSwarm} /></I18nProvider>)
  const entry = screen.getByRole('button', { name: 'Production team' })
  expect(entry.getAttribute('aria-current')).toBe('page')
  expect(screen.queryByText('Team Main')).toBeNull()
  expect(screen.queryByText('Team member')).toBeNull()
  expect(screen.queryByText('Retained Main')).toBeNull()
  fireEvent.click(entry)
  expect(openSwarm).toHaveBeenCalledWith('promo')
  expect(openSession).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Independent review' }))
  expect(openSession).toHaveBeenCalledWith('wt:/project', 'independent')
})

it('ages session labels when the session directory is unchanged', () => {
  vi.useFakeTimers()
  try {
    vi.setSystemTime(new Date('2026-11-23T02:00:00Z'))
    const at = Date.now() / 1000 - 10
    render(<I18nProvider><ProjectTree tree={{ projects: [], loose: [{ name: 'idle', label: 'Idle session', at }] }} activeTask={null} activeSession={null} onProject={vi.fn()} onSession={vi.fn()} /></I18nProvider>)
    const label = screen.getByText('Idle session').closest('button')!.querySelector('.tm')!
    expect(label.textContent).toMatch(/刚刚|Just now/i)
    act(() => { vi.advanceTimersByTime(70_000) })
    expect(label.textContent).toBe('1m')
  } finally {
    cleanup()
    vi.useRealTimers()
  }
})

it('keeps a child indented when its parent is hidden as a managed swarm session', () => {
  const root = task('/repo', '仓库梳理', [
    { name: 'leader', label: '仓库代码结构梳理报告' },
    { name: 'pr10', label: 'PR-10', parent: 'leader' },
    { name: 'rev10', label: 'review', parent: 'pr10' },
  ])
  // pr10 is a swarm member: its own row is hidden, but rev10 must stay grouped under the
  // family instead of collapsing to a flat root (the "sometimes indented, sometimes not" bug).
  render(<I18nProvider><ProjectTree tree={{ projects: [{ key: 'p', name: 'Roami', dir: '/repo', needs: 0, tasks: [root] }], loose: [] }}
    activeTask={null} activeSession={null} managedSwarmSessions={new Set(['pr10'])} onProject={vi.fn()} onSession={vi.fn()} /></I18nProvider>)
  expect(screen.queryByText('PR-10')).toBeNull()
  const leader = screen.getByText('仓库代码结构梳理报告').closest('.tt-tree-session-branch')!
  const rev = screen.getByText('review').closest('.tt-tree-session-branch')!
  expect(leader.querySelector('.tt-tree-children')?.contains(rev)).toBe(true)
})

it('groups managed agent-execution sessions and replaces raw readiness prompts with readable labels', () => {
  const open = vi.fn()
  setManagedSessionLabels({ 'exec-main': 'Alpha Team · Main' })
  const worktree = task('/repo', 'Workspace', [
    { name: 'user-1', label: 'Interactive work', agent: 'claude' },
    { name: 'exec-main', label: 'Restore this conversation and confirm readiness with READY. Take no actions.', agent: 'antigravity', createdBy: 'agent-execution' },
    { name: 'exec-prep', label: 'Prepare this persistent session and confirm readiness with READY.', agent: 'pi', createdBy: 'agent-execution' },
  ])
  render(<I18nProvider><ProjectTree tree={{ projects: [{ key: 'p', name: 'Roami', dir: '/repo', needs: 0, tasks: [worktree] }], loose: [] }}
    activeTask={null} activeSession={null} onProject={vi.fn()} onSession={open} /></I18nProvider>)
  expect(screen.queryByText(/confirm readiness with READY/i)).toBeNull()
  const managedGroup = screen.getByRole('group', { name: /受管会话|Managed sessions/ })
  expect(managedGroup.contains(screen.getByText('Alpha Team · Main'))).toBe(true)
  expect(managedGroup.contains(screen.getByText(/准备团队会话|Prepare team session/))).toBe(true)
  expect(managedGroup.contains(screen.getByText('Interactive work'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Alpha Team · Main' }))
  expect(open).toHaveBeenCalledWith('wt:/repo', 'exec-main')
})

it('shows agent icon and lifecycle status for attention and preparing sessions', () => {
  const worktree = task('/repo', 'Workspace', [
    { name: 'failed-agy', label: '2026-1215-1346-yyms', agent: 'antigravity', lifecycle: 'attention' },
    { name: 'prep-agy', label: '2026-1215-1347-prep', agent: 'antigravity', lifecycle: 'preparing' },
  ])
  render(<I18nProvider><ProjectTree tree={{ projects: [{ key: 'p', name: 'Roami', dir: '/repo', needs: 0, tasks: [worktree] }], loose: [] }}
    activeTask={null} activeSession={null} onProject={vi.fn()} onSession={vi.fn()} /></I18nProvider>)
  const failedRow = screen.getByText('2026-1215-1346-yyms').closest('button')!
  expect(failedRow.querySelector('img')?.getAttribute('src')).toBe(antigravityLogo)
  expect(failedRow.querySelector('.dot.error')).not.toBeNull()
  expect(failedRow.querySelector('.tm.error')?.textContent).toMatch(/需要处理|Needs attention/)
  const prepRow = screen.getByText('2026-1215-1347-prep').closest('button')!
  expect(prepRow.querySelector('img')?.getAttribute('src')).toBe(antigravityLogo)
  expect(prepRow.querySelector('.dot.prep')).not.toBeNull()
  expect(prepRow.querySelector('.tm')?.textContent).toMatch(/准备中|Preparing/)
})

it('hides Swarm member sessions from the project sidebar even without an explicit managedSwarmSessions set', () => {
  const worktree = task('/promo', 'Roami promotion', [
    { name: 'user-regular', label: 'Regular session', agent: 'claude' },
    { name: 'swarm-sw-63020cb63-mem-3893yjcu-62472725', label: 'Roami宣传执行/Main', agent: 'mcode' },
    { name: 'swarm-sw-63020cb63-7b87658e704b-613dadf4', label: 'Roami宣传执行/数据分析', agent: 'mcode' },
    { name: 'sw-swarm-main-6a17', label: 'Swarm/Main', agent: 'mcode' },
    { name: 'sw-swarm-backend-a539', label: 'Swarm/后端安全', agent: 'codex' },
  ])
  render(<I18nProvider><ProjectTree
    tree={{
      projects: [{ key: 'promo', name: 'Roami 宣传', dir: '/promo', needs: 0, tasks: [worktree] }],
      loose: [
        { name: 'swarm-sw-a1b2c3d4-mem-1-deadbeef', label: 'Loose Swarm Member' },
        { name: 'sw-swarm-qa-22f4', label: 'Swarm/验收与治理' },
      ],
    }}
    activeTask={null} activeSession={null} onProject={vi.fn()} onSession={vi.fn()}
  /></I18nProvider>)
  expect(screen.getByText('Regular session')).toBeTruthy()
  expect(screen.queryByText('Roami宣传执行/Main')).toBeNull()
  expect(screen.queryByText('Roami宣传执行/数据分析')).toBeNull()
  expect(screen.queryByText('Swarm/Main')).toBeNull()
  expect(screen.queryByText('Swarm/后端安全')).toBeNull()
  expect(screen.queryByText('Loose Swarm Member')).toBeNull()
  expect(screen.queryByText('Swarm/验收与治理')).toBeNull()
})

it('drags a session row as a session reference for the conversation area', () => {
  const worktree = task('/rsi', 'Session workspace', [{ name: 'worker', label: 'Worker', agent: 'codex', worktree: '/repo/.wt/a' }])
  render(<I18nProvider><ProjectTree tree={{ projects: [{ key: 'p', name: 'Roami', dir: '/repo', needs: 0, tasks: [worktree] }], loose: [] }} activeTask={null} activeSession={null} onProject={vi.fn()} onSession={vi.fn()} /></I18nProvider>)
  const row = screen.getByRole('button', { name: 'Worker' })
  expect(row.getAttribute('draggable')).toBe('true')
  const data: Record<string, string> = {}
  fireEvent.dragStart(row, { dataTransfer: { setData: (k: string, v: string) => { data[k] = v }, effectAllowed: '' } })
  expect(JSON.parse(data['application/x-tt-session'])).toMatchObject({ id: 'worker', label: 'Worker', project: 'Roami', dir: '/repo/.wt/a', agent: 'codex' })
})

it('opens the creation dialog directly from the project plus button without a dropdown menu', () => {
  const onNewTask = vi.fn()
  const onOpenOkr = vi.fn()
  render(<I18nProvider><ProjectTree
    tree={{
      projects: [
        { key: 'p-plain', name: 'Plain Project', dir: '/plain', needs: 0, tasks: [] },
        { key: 'p-okr', name: 'OKR Project', dir: '/okr', needs: 0, tasks: [] },
      ],
      loose: [],
    }}
    projectOkrIds={new Set(['p-okr'])}
    activeTask={null}
    activeSession={null}
    onProject={vi.fn()}
    onSession={vi.fn()}
    onNewTask={onNewTask}
    onOpenOkr={onOpenOkr}
  /></I18nProvider>)

  const addButtons = screen.getAllByRole('button', { name: /新建|New/ })
  fireEvent.click(addButtons[0])
  expect(onNewTask).toHaveBeenCalledWith('/plain')
  expect(screen.queryByRole('menuitem')).toBeNull()

  fireEvent.click(addButtons[1])
  expect(onNewTask).toHaveBeenCalledWith('/okr')
})

it('renders merged OKR team rows, standalone OKR rows, and independent project Swarm v2 teams without duplicates', () => {
  const onSwarm = vi.fn()
  const onOpenSwarm = vi.fn()
  const onOpenOkr = vi.fn()
  render(<I18nProvider><ProjectTree
    tree={{
      projects: [
        { key: 'promo', name: 'Promo', dir: '/promo', needs: 0, tasks: [] },
        { key: 'solo-okr', name: 'Solo OKR', dir: '/solo', needs: 0, tasks: [] },
      ],
      loose: [],
    }}
    projectSwarms={[{ projectId: 'promo', id: 'sw-okr', name: 'Promo Growth Team', state: 'running', pending: 0 }]}
    projectOkrIds={new Set(['promo', 'solo-okr'])}
    projectV2Swarms={[
      { id: 'sw-okr', name: 'Promo Growth Team', projectId: 'promo', projectDir: '/promo', paused: false, archived: false, createdMs: 1, updatedMs: 2, memberCount: 4, workingCount: 2 },
      { id: 'sw-dev', name: 'Docs Squad', projectId: 'promo', projectDir: '/promo', paused: false, archived: false, createdMs: 1, updatedMs: 3, memberCount: 3, workingCount: 1 },
      { id: 'sw-arch', name: 'Archived Squad', projectId: 'promo', projectDir: '/promo', paused: false, archived: true, createdMs: 1, updatedMs: 1, memberCount: 2, workingCount: 0 },
    ]}
    activeTask={null}
    activeSession={null}
    onProject={vi.fn()}
    onSession={vi.fn()}
    onSwarm={onSwarm}
    onOpenSwarm={onOpenSwarm}
    onOpenOkr={onOpenOkr}
  /></I18nProvider>)

  // Bound OKR team appears once (merged) and opens OKR swarm
  expect(screen.getAllByText('Promo Growth Team')).toHaveLength(1)
  expect(screen.queryByText('Archived Squad')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: /Promo Growth Team/ }))
  expect(onSwarm).toHaveBeenCalledWith('promo')

  // Independent Swarm v2 team opens standalone swarm workspace
  fireEvent.click(screen.getByRole('button', { name: /Docs Squad/ }))
  expect(onOpenSwarm).toHaveBeenCalledWith('sw-dev')

  // Project with OKR but no bound team shows standalone OKR row
  const soloOkrBtn = screen.getByRole('button', { name: 'OKR' })
  fireEvent.click(soloOkrBtn)
  expect(onOpenOkr).toHaveBeenCalledWith('solo-okr', false)
})

it('opens a context menu on standalone Swarm rows to delete the team', async () => {
  const onOpenSwarm = vi.fn()
  const onDeleteSwarm = vi.fn()
  const team = { id: 'sw-dev', name: 'Docs Squad', projectId: 'promo', projectDir: '/promo', paused: false, archived: false, createdMs: 1, updatedMs: 3, memberCount: 3, workingCount: 1 }
  render(<I18nProvider><ProjectTree
    tree={{ projects: [{ key: 'promo', name: 'Promo', dir: '/promo', needs: 0, tasks: [] }], loose: [] }}
    projectV2Swarms={[team]}
    activeTask={null}
    activeSession={null}
    onProject={vi.fn()}
    onSession={vi.fn()}
    onOpenSwarm={onOpenSwarm}
    onDeleteSwarm={onDeleteSwarm}
  /></I18nProvider>)

  fireEvent.contextMenu(screen.getByRole('button', { name: /Docs Squad/ }))
  fireEvent.click(await screen.findByRole('menuitem', { name: /删除团队|Delete team/ }))
  expect(onDeleteSwarm).toHaveBeenCalledOnce()
  expect(onDeleteSwarm).toHaveBeenCalledWith(team)
  expect(onOpenSwarm).not.toHaveBeenCalled()
})
