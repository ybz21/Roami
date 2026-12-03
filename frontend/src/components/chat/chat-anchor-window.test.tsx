// @vitest-environment jsdom
// 离底阅读时渲染窗必须盖住实际锚点：feed 追页补齐到 210 条后，若仍按 limit=200 截尾，
// 旧长消息（锚点）退出 DOM，高度差补偿把 scrollTop 钳到 0。贴底则保持截尾、新增消息可见。
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useState } from 'react'
import { App as AntApp } from 'antd'
import { act, cleanup, fireEvent, render } from '@testing-library/react'
import { ChatShell } from './ChatShell'
import { I18nProvider } from '../../i18n'

class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
beforeEach(() => {
  localStorage.clear()
  localStorage.setItem('ttmux-locale', 'zh-CN')
  vi.stubGlobal('ResizeObserver', ResizeObserverStub)
  vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn(), addListener: vi.fn(), removeListener: vi.fn() }))
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ data: {} }), { status: 200 })))
})
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

const mk = (n: number) => Array.from({ length: n }, (_, i) => ({ id: 'm' + i, role: 'assistant', blocks: [{ kind: 'text', text: 'm' + i }] }))
// 前 10 条是「旧长消息」（高 100），其余高 10：截尾丢掉它们会让渲染窗总高骤降。
const heightOf = (id: string) => (Number(id.slice(1)) < 10 ? 100 : 10)
const shell = (msgs: any[]) => (
  <I18nProvider><AntApp>
    <ChatShell name="anchor-window" accent="var(--accent)" placeholder="说点什么" messages={msgs}
      renderMessage={(m) => <div data-mid={m.id}>{m.id}</div>} />
  </AntApp></I18nProvider>
)
function mount(msgs: any[]) {
  const view = render(shell(msgs))
  const transcript = view.container.querySelector('.conversation-transcript') as HTMLDivElement
  const box = transcript.parentElement as HTMLDivElement
  Object.defineProperty(box, 'clientHeight', { configurable: true, value: 500 })
  Object.defineProperty(box, 'scrollHeight', {
    configurable: true,
    get: () => [...transcript.querySelectorAll('[data-mid]')].reduce((s, el) => s + heightOf(el.getAttribute('data-mid')!), 0),
  })
  return { view, transcript, box }
}

it('keeps the off-bottom anchor rendered and the scroll position when the feed pages past the limit', () => {
  const { view, transcript, box } = mount(mk(200))
  box.scrollTop = box.scrollHeight; fireEvent.scroll(box) // 先贴底建立锚点高度
  box.scrollTop = 200; fireEvent.scroll(box) // 再停在旧长消息内（离底）
  expect(box.scrollTop).toBe(200)
  view.rerender(shell(mk(210))) // feed 追页补齐到 210
  expect(transcript.querySelector('[data-mid="m0"]')).toBeTruthy() // 锚点仍在 DOM
  expect(box.scrollTop).toBe(200) // 滚动保留，不落顶
})

it('still renders the newest messages when pinned to the bottom', () => {
  const { view, transcript, box } = mount(mk(200))
  box.scrollTop = box.scrollHeight; fireEvent.scroll(box) // 贴底
  view.rerender(shell(mk(210)))
  expect(transcript.querySelector('[data-mid="m209"]')).toBeTruthy() // 新增消息可见
  expect(box.scrollTop).toBe(box.scrollHeight)
})

it('reveals the newly loaded earlier page off-bottom instead of cutting it at the anchor', async () => {
  const earlierPage = Array.from({ length: 50 }, (_, i) => ({ id: 'e' + i, role: 'assistant', blocks: [{ kind: 'text', text: 'e' + i }] }))
  let setMsgs: any
  const loadEarlier = vi.fn(async () => { setMsgs((m: any[]) => [...earlierPage, ...m]) })
  function Harness() {
    const [msgs, s] = useState<any[]>(mk(200))
    setMsgs = s
    return <I18nProvider><AntApp>
      <ChatShell name="reveal" accent="var(--accent)" placeholder="说点什么" messages={msgs} hasEarlier onLoadEarlier={loadEarlier}
        renderMessage={(m) => <div data-mid={m.id}>{m.id}</div>} />
    </AntApp></I18nProvider>
  }
  const view = render(<Harness />)
  const transcript = view.container.querySelector('.conversation-transcript') as HTMLDivElement
  const box = transcript.parentElement as HTMLDivElement
  Object.defineProperty(box, 'clientHeight', { configurable: true, value: 500 })
  Object.defineProperty(box, 'scrollHeight', {
    configurable: true,
    get: () => [...transcript.querySelectorAll('[data-mid]')].reduce((s, el) => s + heightOf(el.getAttribute('data-mid')!), 0),
  })
  box.scrollTop = box.scrollHeight; fireEvent.scroll(box)
  box.scrollTop = 200; fireEvent.scroll(box) // 离底，锚点 m0
  await act(async () => { setMsgs(mk(650)) }) // feed 追页补齐到 650
  await act(async () => { fireEvent.click(view.getByRole('button', { name: '加载更早的消息' })) })
  expect(loadEarlier).toHaveBeenCalledTimes(1)
  // 新前缀进入 DOM（不被锚点渲染窗截掉），阅读位置保留
  expect(transcript.querySelector('[data-mid="e0"]')).toBeTruthy()
  expect(box.scrollTop).toBeGreaterThan(0)
})

it('keeps the reveal request through a tail append while waiting for the earlier page', async () => {
  const earlierPage = Array.from({ length: 50 }, (_, i) => ({ id: 'e' + i, role: 'assistant', blocks: [{ kind: 'text', text: 'e' + i }] }))
  let setMsgs: any, resolveEarlier!: () => void
  const loadEarlier = vi.fn(() => new Promise<void>(res => { resolveEarlier = res }))
  function Harness() {
    const [msgs, s] = useState<any[]>(mk(200))
    setMsgs = s
    return <I18nProvider><AntApp>
      <ChatShell name="reveal-race" accent="var(--accent)" placeholder="说点什么" messages={msgs} hasEarlier onLoadEarlier={loadEarlier}
        renderMessage={(m) => <div data-mid={m.id}>{m.id}</div>} />
    </AntApp></I18nProvider>
  }
  const view = render(<Harness />)
  const transcript = view.container.querySelector('.conversation-transcript') as HTMLDivElement
  const box = transcript.parentElement as HTMLDivElement
  Object.defineProperty(box, 'clientHeight', { configurable: true, value: 500 })
  Object.defineProperty(box, 'scrollHeight', {
    configurable: true,
    get: () => [...transcript.querySelectorAll('[data-mid]')].reduce((s, el) => s + heightOf(el.getAttribute('data-mid')!), 0),
  })
  box.scrollTop = box.scrollHeight; fireEvent.scroll(box)
  box.scrollTop = 200; fireEvent.scroll(box)
  await act(async () => { setMsgs(mk(650)) })
  await act(async () => { fireEvent.click(view.getByRole('button', { name: '加载更早的消息' })) })
  // 等待更早页期间尾部追加一条（首条不变）：不能消费掉显示请求
  await act(async () => { setMsgs((m: any[]) => [...m, { id: 'tail', role: 'assistant', blocks: [{ kind: 'text', text: 'tail' }] }]) })
  // 更早页 prepend 完成：新前缀须进入 DOM
  await act(async () => { setMsgs((m: any[]) => [...earlierPage, ...m]); resolveEarlier() })
  expect(transcript.querySelector('[data-mid="e0"]')).toBeTruthy()
})

it('does not consume the reveal on an intermediate recovery commit before the manual prepend', async () => {
  const earlierPage = Array.from({ length: 50 }, (_, i) => ({ id: 'e' + i, role: 'assistant', blocks: [{ kind: 'text', text: 'e' + i }] }))
  let setMsgs: any, resolveEarlier!: () => void
  const loadEarlier = vi.fn(() => new Promise<void>(res => { resolveEarlier = res }))
  function Harness() {
    const [msgs, s] = useState<any[]>(mk(200))
    setMsgs = s
    return <I18nProvider><AntApp>
      <ChatShell name="reveal-recovery" accent="var(--accent)" placeholder="说点什么" messages={msgs} hasEarlier onLoadEarlier={loadEarlier}
        renderMessage={(m) => <div data-mid={m.id}>{m.id}</div>} />
    </AntApp></I18nProvider>
  }
  const view = render(<Harness />)
  const transcript = view.container.querySelector('.conversation-transcript') as HTMLDivElement
  const box = transcript.parentElement as HTMLDivElement
  Object.defineProperty(box, 'clientHeight', { configurable: true, value: 500 })
  Object.defineProperty(box, 'scrollHeight', {
    configurable: true,
    get: () => [...transcript.querySelectorAll('[data-mid]')].reduce((s, el) => s + heightOf(el.getAttribute('data-mid')!), 0),
  })
  box.scrollTop = box.scrollHeight; fireEvent.scroll(box)
  box.scrollTop = 200; fireEvent.scroll(box)
  await act(async () => { fireEvent.click(view.getByRole('button', { name: '加载更早的消息' })) })
  // 中间恢复提交：整窗换成 r0..r199（首条变、原锚点 m0 消失）——不能消费显示请求
  await act(async () => { setMsgs(Array.from({ length: 200 }, (_, i) => ({ id: 'r' + i, role: 'assistant', blocks: [{ kind: 'text', text: 'r' + i }] }))) })
  expect(transcript.querySelector('[data-mid="e0"]')).toBeNull()
  // 手动翻页真正完成（prepend 旧页）：旧页须进入 DOM
  await act(async () => { setMsgs((m: any[]) => [...earlierPage, ...m]); resolveEarlier() })
  expect(transcript.querySelector('[data-mid="e0"]')).toBeTruthy()
})
it('agy live view shows latest on re-entry instead of restoring a stale top position', () => {
  const agyShell = (msgs: any[], active: boolean) => (
    <I18nProvider><AntApp>
      <ChatShell name="agy-enter" agent="antigravity" accent="var(--accent)" placeholder="说点什么" messages={msgs} active={active}
        renderMessage={(m) => <div data-mid={m.id}>{m.id}</div>} />
    </AntApp></I18nProvider>
  )
  const view = render(agyShell(mk(200), true))
  const transcript = view.container.querySelector('.conversation-transcript') as HTMLDivElement
  const box = transcript.parentElement as HTMLDivElement
  Object.defineProperty(box, 'clientHeight', { configurable: true, value: 500 })
  Object.defineProperty(box, 'scrollHeight', {
    configurable: true,
    get: () => [...transcript.querySelectorAll('[data-mid]')].reduce((s, el) => s + heightOf(el.getAttribute('data-mid')!), 0),
  })
  box.scrollTop = box.scrollHeight; fireEvent.scroll(box)
  box.scrollTop = 0; fireEvent.scroll(box) // 停在顶部（离底）
  expect(box.scrollTop).toBe(0)
  view.rerender(agyShell(mk(200), false)) // 切走
  view.rerender(agyShell(mk(200), true)) // 切回：实时视图看最新
  expect(box.scrollTop).toBe(box.scrollHeight)
})
