// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { NewSwarmModal } from './NewSwarmModal'
const test = vi.hoisted(() => ({ api: vi.fn() }))
vi.mock('../../api', () => ({ api: (...args: unknown[]) => test.api(...args) }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../sessions/DirPicker', () => ({ DirPicker: () => null }))
vi.mock('antd', () => ({
  App: { useApp: () => ({ message: { error: vi.fn() } }) },
  Input: Object.assign(({ value, onChange, readOnly }: React.InputHTMLAttributes<HTMLInputElement>) => <input value={value} onChange={onChange} readOnly={readOnly} />, { TextArea: (props: React.TextareaHTMLAttributes<HTMLTextAreaElement>) => <textarea {...props} /> }),
  Select: ({ value, onChange, options }: { value: string; onChange: (value: string) => void; options: { value: string; label: string }[] }) => <select value={value} onChange={event => onChange(event.target.value)}>{options.map(item => <option key={item.value} value={item.value}>{item.label}</option>)}</select>,
  Modal: ({ children, onOk, okText, okButtonProps }: { children: ReactNode; onOk: () => void; okText: string; okButtonProps: { disabled: boolean } }) => <div>{children}<button disabled={okButtonProps.disabled} onClick={onOk}>{okText}</button></div>,
}))
beforeEach(() => {
  test.api.mockReset().mockImplementation(async (_method: string, path: string) => ({ data: path === '/agent/conversations' ? [{ id: 'main', title: 'Main' }] : path === '/agent/main-conversation' ? { id: 'main' } : path === '/projects' ? { projects: [{ key: 'project-id', dir: '/registered' }] } : { id: 'sw-created' } }))
})
afterEach(cleanup)
it.each([
  { projectId: 'project-id', dir: '/registered', target: { kind: 'project', projectId: 'project-id' } },
  { projectId: undefined, dir: '/registered', target: { kind: 'new_session', directory: '/registered' } },
  { projectId: undefined, dir: '', target: { kind: 'new_session', directory: undefined } },
])('takes ownership from the entry point for $target.kind ($dir)', async ({ projectId, dir, target }) => {
  render(<NewSwarmModal open initialDir={dir} projectId={projectId} onClose={vi.fn()} onDone={vi.fn()} />)
  fireEvent.change(screen.getByLabelText('swarm.managed.name'), { target: { value: 'Team' } })
  fireEvent.change(screen.getByLabelText('swarm.managed.goal'), { target: { value: 'Create and verify deliverables' } })
  await waitFor(() => expect((screen.getByRole('button', { name: 'file.create' }) as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(screen.getByRole('button', { name: 'file.create' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms', expect.objectContaining({ target })))
  expect(test.api).not.toHaveBeenCalledWith('GET', '/projects')
  const create = test.api.mock.calls.find(([method, path]) => method === 'POST' && path === '/agent/swarms')
  if (projectId) {
    expect(create?.[2]).not.toHaveProperty('mainConversationId')
    expect(test.api).not.toHaveBeenCalledWith('POST', '/agent/main-conversation')
    expect(screen.queryByLabelText('swarm.managed.main')).toBeNull()
  } else {
    expect(create?.[2]).toHaveProperty('mainConversationId', 'main')
    expect(screen.getByLabelText('swarm.managed.main')).toBeTruthy()
  }
})
