// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import HomeCalendarPanel from './HomeCalendarPanel'

const apiMock = vi.fn()
vi.mock('../../api', () => ({ api: (...args: unknown[]) => apiMock(...args) }))

describe('HomeCalendarPanel', () => {
  afterEach(() => {
    cleanup()
    apiMock.mockReset()
  })

  it('loads heatmap and todos, creates a todo, and dispatches it to agent', async () => {
    const todos: { id: string; day: string; title: string; done: boolean; dispatched?: boolean; createdAt: number }[] = []
    apiMock.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/activity/daily') {
        return { data: { commits: [], usage: [{ at: Math.floor(Date.now() / 1000), dialogues: 3, tasks: 2 }] } }
      }
      if (method === 'GET' && path.startsWith('/activity/journal')) {
        return { data: { summary: {}, todos: [...todos], note: '' } }
      }
      if (method === 'GET' && path.startsWith('/activity/day')) {
        return { data: { projects: [], commits: 0, dialogues: 3, tasks: 2 } }
      }
      if (method === 'POST' && path === '/activity/todos') {
        const item = { id: 'todo-1', day: String(body?.day), title: String(body?.title), done: false, createdAt: 1 }
        todos.unshift(item)
        return { data: item }
      }
      if (method === 'PATCH' && path === '/activity/todos/todo-1') {
        Object.assign(todos[0], body)
        return { data: todos[0] }
      }
      return { data: {} }
    })

    const onDispatch = vi.fn()
    render(<I18nProvider><HomeCalendarPanel onDispatchTodo={onDispatch} /></I18nProvider>)

    const input = await screen.findByPlaceholderText('添加待办，回车确认...')
    fireEvent.change(input, { target: { value: '核对日历待办接口' } })
    fireEvent.keyDown(input, { key: 'Enter' })

    expect(await screen.findByText('核对日历待办接口')).toBeTruthy()

    const dispatchBtn = screen.getByRole('button', { name: '派给智能体' })
    fireEvent.click(dispatchBtn)
    await waitFor(() => expect(onDispatch).toHaveBeenCalledWith('请帮我处理这项待办：核对日历待办接口'))
  })
})
