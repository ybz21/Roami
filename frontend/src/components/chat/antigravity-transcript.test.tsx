// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import { App as AntApp } from 'antd'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider } from '../../view-state'
import AntigravityChat from './AntigravityChat'
import { useTranscript } from './useTranscript'
import type { ReactNode } from 'react'

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const api = vi.hoisted(() => vi.fn())
vi.mock('../../api', () => ({ api: (...args: unknown[]) => api(...args), upload: vi.fn(), makeClipboardImageFile: vi.fn() }))
beforeEach(() => {
  localStorage.clear()
  localStorage.setItem('ttmux-locale', 'zh-CN')
  vi.stubGlobal('CSS', { escape: (s: string) => s })
  vi.stubGlobal('ResizeObserver', ResizeObserverStub)
  vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({
    matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn(), addListener: vi.fn(), removeListener: vi.fn(),
  }))
})
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

const Wrapper = ({ children }: { children: ReactNode }) => <I18nProvider><AntApp><WorkspaceStateProvider>{children}</WorkspaceStateProvider></AntApp></I18nProvider>
const result = (file: string, id: string) => ({ data: { file, nextOffset: file ? 100 : 0, replace: true,
  messages: id ? [{ id, role: 'assistant', blocks: [{ kind: 'text', text: id }] }] : [] } })

it('replaces the active conversation and revalidates when reopened', async () => {
  api.mockReset().mockResolvedValueOnce(result('stream-a', 'first')).mockResolvedValueOnce(result('stream-b', 'second'))
    .mockResolvedValue({ data: { file: 'stream-b', nextOffset: 100, messages: [] } })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.map(m => m.id)).toEqual(['second']))
  expect(api.mock.calls[0][1]).toContain('binding=launch')
  api.mockResolvedValue(result('', ''))
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  // 切回先显示缓存（不闪屏/不落顶），重校验到达后再清掉失效绑定
  expect(hook.result.current.msgs.map(m => m.id)).toEqual(['second'])
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe(''))
  expect(hook.result.current.msgs).toEqual([])
})

it('clears a visible snapshot when the next poll times out', async () => {
  vi.useFakeTimers()
  try {
    api.mockReset().mockResolvedValueOnce(result('stream-a', 'first'))
      .mockImplementation((_method, _path, _body, { signal }) => new Promise((_, reject) => {
        signal.addEventListener('abort', () => reject(new Error('aborted')), { once: true })
      }))
    const hook = renderHook(() => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', interval: 30 }),
      { wrapper: Wrapper })
    await act(async () => { await vi.advanceTimersByTimeAsync(1) })
    expect(hook.result.current.msgs.map(m => m.id)).toEqual(['first'])
    await act(async () => { await vi.advanceTimersByTimeAsync(15_030) })
    expect(api).toHaveBeenCalledTimes(2)
    expect(hook.result.current.msgs).toEqual([])
    expect(hook.result.current.err).toBeTruthy()
  } finally {
    cleanup()
    vi.useRealTimers()
  }
})

it.each(['', 'stream-b'])('keeps the snapshot and revalidates when pagination returns file %j', async invalidFile => {
  const first = result('stream-a', 'first')
  api.mockReset().mockResolvedValueOnce({ data: { ...first.data, before: 20, truncated: true } })
    .mockResolvedValueOnce(result(invalidFile, ''))
    .mockResolvedValue(result('', ''))
  const hook = renderHook(() => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch' }),
    { wrapper: Wrapper })
  await waitFor(() => expect(hook.result.current.hasEarlier).toBe(true))
  await act(async () => { await hook.result.current.loadEarlier() })
  expect(api.mock.calls[1][1]).toContain('before=20')
  // 投影已变：不清空重置，用当前游标重校验（offset=100）交恢复处理，而非 offset=0 全量重置
  expect(api.mock.calls[2][1]).toContain('offset=100')
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe(''))
  expect(hook.result.current.msgs).toEqual([])
})

it('keeps the conversation visible across a tab switch instead of flashing empty', async () => {
  api.mockReset().mockResolvedValue(result('stream-a', 'hello'))
  const view = render(<AntigravityChat name="agy-sess" identity="linux:42:99" active />, { wrapper: Wrapper })
  expect(await screen.findByText('hello')).toBeTruthy()
  // 切到别的标签（active=false）再切回：缓存快照即时复现，不闪「加载对话记录…」
  view.rerender(<AntigravityChat name="agy-sess" identity="linux:42:99" active={false} />)
  view.rerender(<AntigravityChat name="agy-sess" identity="linux:42:99" active />)
  expect(screen.getByText('hello')).toBeTruthy()
  expect(screen.queryByText('加载对话记录…')).toBeNull()
})

// 版本化转录 mock：按 offset/before/tail/file 对当前版本真实切片，模拟后端尾窗 + 向前分页。
const offsets = (a: number, b: number) => { const r: number[] = []; for (let x = a; x <= b; x += 10) r.push(x); return r }
type Version = { file: string; conv: string; offs: number[]; text?: Record<number, string> }
function transcriptMock(getVersion: () => Version) {
  return (_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    const v = getVersion()
    const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: v.text?.[o] ?? String(o) }] }))
    if (before > 0) {
      const cand = v.offs.filter(o => o < before), page = cand.slice(-tail)
      return Promise.resolve({ data: { file: v.file, conversation: v.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length } })
    }
    if (offset > 0 && reqFile === v.file) return Promise.resolve({ data: { file: v.file, conversation: v.conv, nextOffset: offset, messages: [] } })
    const page = v.offs.slice(-tail)
    return Promise.resolve({ data: { file: v.file, conversation: v.conv, nextOffset: v.offs.length ? v.offs[v.offs.length - 1] + 10 : 0, replace: true, truncated: v.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) } })
  }
}
const loadAndPage = async (hook: { result: { current: any } }) => {
  await waitFor(() => expect(hook.result.current.msgs.length).toBe(50))
  await act(async () => { await hook.result.current.loadEarlier() })
}

it('pages the new version back to the anchor so the sequence stays continuous after a large append', async () => {
  // 已加载 10..1000，切走时后台追加 110 条（1010..2100）：新尾窗从 1110 起，盲拼会丢 1010..1100。
  let version: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  api.mockReset().mockImplementation(transcriptMock(() => version))
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await loadAndPage(hook)
  expect(hook.result.current.msgs.map((m: any) => m.id)).toEqual(offsets(10, 1000).map(String))
  version = { file: 'hashB', conv: 'convA', offs: offsets(10, 2100) }
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  expect(hook.result.current.msgs[0].id).toBe('10')
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe('hashB'))
  // 序列连续无缺口：10..2100 全在，阅读锚点 10 保留
  expect(hook.result.current.msgs.map((m: any) => m.id)).toEqual(offsets(10, 2100).map(String))
})

it('refreshes rewritten content from the new version instead of trusting the cached prefix', async () => {
  // 首行/inode 不变、改写已加载的第二行（id 10）并追加 1010：conversation 身份不变，但旧前缀内容已失效。
  let version: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  api.mockReset().mockImplementation(transcriptMock(() => version))
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await loadAndPage(hook)
  expect(hook.result.current.msgs.find((m: any) => m.id === '10').blocks[0].text).toBe('10')
  version = { file: 'hashB', conv: 'convA', offs: offsets(10, 1010), text: { 10: 'rewritten' } }
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe('hashB'))
  // 改写内容更新（非旧缓存），且序列连续
  expect(hook.result.current.msgs.find((m: any) => m.id === '10').blocks[0].text).toBe('rewritten')
  expect(hook.result.current.msgs.map((m: any) => m.id)).toEqual(offsets(10, 1010).map(String))
})

it('discards stale paging and keeps the anchor when the projection changes again mid-page', async () => {
  // A→B→C：重校验到 B 开始追页，追页期间投影变 C，后端拒旧 file 的 before 请求。
  // 必须丢弃失效追页、保留锚点 10，下一轮从 C 重试——不能提交未盖住锚点的部分窗。
  const A: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  const B: Version = { file: 'hashB', conv: 'convA', offs: offsets(10, 2100) }
  const C: Version = { file: 'hashC', conv: 'convA', offs: offsets(10, 2200) }
  let version = A
  const serve = (v: Version, q: URLSearchParams) => {
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
    if (before > 0) {
      if (reqFile !== v.file) return { file: '', nextOffset: 0, replace: true, messages: [] } // 后端契约：拒旧 file
      const cand = v.offs.filter(o => o < before), page = cand.slice(-tail)
      return { file: v.file, conversation: v.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length }
    }
    if (offset > 0 && reqFile === v.file) return { file: v.file, conversation: v.conv, nextOffset: offset, messages: [] }
    const page = v.offs.slice(-tail)
    return { file: v.file, conversation: v.conv, nextOffset: v.offs[v.offs.length - 1] + 10, replace: true, truncated: v.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) }
  }
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const offset = Number(q.get('offset')), reqFile = q.get('file')
    if (offset > 0 && reqFile !== version.file && version.file === 'hashB') {
      const data = serve(B, q); version = C; return Promise.resolve({ data }) // 回 B 窗后投影立刻变 C
    }
    return Promise.resolve({ data: serve(version, q) })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await loadAndPage(hook)
  version = B
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe('hashC'))
  // 锚点 10 保住（非部分窗首条），序列连续到 2200
  expect(hook.result.current.msgs[0].id).toBe('10')
  expect(hook.result.current.msgs.map((m: any) => m.id)).toEqual(offsets(10, 2200).map(String))
})

it('keeps the snapshot when manual load-earlier races a blocked background revalidation', async () => {
  // 保留 A 的 100 条，阻塞 B 的后台追页，再触发 loadEarlier：它用 A 旧游标被后端拒，
  // 不能清空快照（100→0），也不能因 revision 变化杀掉 B 的追页。
  const A: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  const B: Version = { file: 'hashB', conv: 'convA', offs: offsets(10, 2100) }
  let version = A, blockB = false
  api.mockReset().mockImplementation((_m: string, url: string, _b: unknown, opts: { signal?: AbortSignal }) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
    if (before > 0) {
      if (reqFile === 'hashB' && blockB) return new Promise((_res, rej) => { opts.signal?.addEventListener('abort', () => rej(new Error('aborted')), { once: true }) })
      if (reqFile !== version.file) return Promise.resolve({ data: { file: '', nextOffset: 0, replace: true, messages: [] } })
      const cand = version.offs.filter(o => o < before), page = cand.slice(-tail)
      return Promise.resolve({ data: { file: version.file, conversation: version.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length } })
    }
    if (offset > 0 && reqFile === version.file) return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: offset, messages: [] } })
    const page = version.offs.slice(-tail)
    return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: version.offs[version.offs.length - 1] + 10, replace: true, truncated: version.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) } })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await loadAndPage(hook)
  expect(hook.result.current.msgs.length).toBe(100)
  version = B; blockB = true
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  await act(async () => {}) // 让重校验启动并阻塞在 B 追页
  act(() => { void hook.result.current.loadEarlier() }) // 触发手动翻页（deferred 跨重试，不等待完成）
  await act(async () => {})
  expect(hook.result.current.msgs.length).toBe(100) // 快照保留，不闪空
})

it('retries the manual load-earlier with the recovered cursor after revalidation commits', async () => {
  // 阻塞 B 的 before=610 追页，点击 loadEarlier（A 旧游标被拒）；释放 B 后恢复完成首条停 110，
  // 须用新游标 before=110 续取 10..100，而不是丢掉这次手动操作。
  const A: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  const B: Version = { file: 'hashB', conv: 'convA', offs: offsets(10, 1100) }
  let version = A
  let releaseBlock!: () => void
  const blocked = new Promise<void>(res => { releaseBlock = res })
  const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
  const beforePage = (v: Version, before: number, tail: number) => {
    const cand = v.offs.filter(o => o < before), page = cand.slice(-tail)
    return { file: v.file, conversation: v.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length }
  }
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    if (before > 0) {
      if (reqFile !== version.file) return Promise.resolve({ data: { file: '', nextOffset: 0, replace: true, messages: [] } })
      if (before === 610) return blocked.then(() => ({ data: beforePage(version, before, tail) }))
      return Promise.resolve({ data: beforePage(version, before, tail) })
    }
    if (offset > 0 && reqFile === version.file) return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: offset, messages: [] } })
    const page = version.offs.slice(-tail)
    return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: version.offs[version.offs.length - 1] + 10, replace: true, truncated: version.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) } })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.length).toBe(50)) // 缓存 [510..1000]，before=510
  version = B
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  await act(async () => {}) // 重校验启动，追页阻塞在 before=610
  act(() => { void hook.result.current.loadEarlier() }) // A 旧游标被拒，挂起（deferred 跨重试）
  await act(async () => {})
  releaseBlock()
  await waitFor(() => expect(hook.result.current.msgs[0]?.id).toBe('10'))
  expect(hook.result.current.msgs.map((m: any) => m.id)).toEqual(offsets(10, 1100).map(String))
})

it('keeps the click intent when recovery aborts the in-flight manual request', async () => {
  // 卡住 B 尾窗后点击（A 手动请求在途），先释放 B：B 先到会 abort 在途 A 请求。
  // 意图须在点击时就持有，恢复提交后用新游标续取到 10，而非随 abort 丢失。
  const A: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  const B: Version = { file: 'hashB', conv: 'convA', offs: offsets(10, 1100) }
  let version = A
  let releaseTail!: () => void
  const tailGate = new Promise<void>(res => { releaseTail = res })
  const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
  const beforePage = (v: Version, before: number, tail: number) => {
    const cand = v.offs.filter(o => o < before), page = cand.slice(-tail)
    return { file: v.file, conversation: v.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length }
  }
  const tailWindow = (v: Version, tail: number) => {
    const page = v.offs.slice(-tail)
    return { file: v.file, conversation: v.conv, nextOffset: v.offs[v.offs.length - 1] + 10, replace: true, truncated: v.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) }
  }
  api.mockReset().mockImplementation((_m: string, url: string, _b: unknown, opts: { signal?: AbortSignal }) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    if (before > 0) {
      if (reqFile !== version.file) return new Promise((_res, rej) => { opts.signal?.addEventListener('abort', () => rej(new Error('aborted')), { once: true }) }) // A 手动在途
      return Promise.resolve({ data: beforePage(version, before, tail) })
    }
    if (offset > 0 && reqFile === 'hashA' && version === B) return tailGate.then(() => ({ data: tailWindow(B, tail) })) // 卡 B 尾窗
    if (offset > 0 && reqFile === version.file) return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: offset, messages: [] } })
    return Promise.resolve({ data: tailWindow(version, tail) })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.length).toBe(50))
  version = B
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  await act(async () => {}) // B 尾窗请求挂起
  act(() => { void hook.result.current.loadEarlier() }) // A 手动请求在途
  await act(async () => {})
  releaseTail() // B 尾窗先到 → abort A 手动 → 恢复 → 重试
  await waitFor(() => expect(hook.result.current.msgs[0]?.id).toBe('10'))
  expect(hook.result.current.msgs.map((m: any) => m.id)).toEqual(offsets(10, 1100).map(String))
})

it('does not duplicate the manual page on a same-version poll while it is in flight', async () => {
  // 卡住一次翻页，跑一次无变化轮询，再释放：只应 prepend 一次（100 条），不能重复发同一 before 请求（150）。
  const offs = offsets(10, 1000)
  const slice = (a: number[]) => a.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
  let release!: () => void
  const gate = new Promise<void>(res => { release = res })
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50
    if (before > 0) return gate.then(() => ({ data: { file: 'hashA', conversation: 'convA', messages: slice(offs.filter(o => o < before).slice(-tail)), before: 10, truncated: false } }))
    if (offset > 0) return Promise.resolve({ data: { file: 'hashA', conversation: 'convA', nextOffset: offset, messages: [] } }) // 无变化轮询
    return Promise.resolve({ data: { file: 'hashA', conversation: 'convA', nextOffset: 1010, replace: true, truncated: true, before: 510, messages: slice(offs.slice(-tail)) } })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.length).toBe(50))
  act(() => { void hook.result.current.loadEarlier() }) // before=510 在途
  await act(async () => { await new Promise(r => setTimeout(r, 50)) }) // 一次无变化轮询
  release()
  await act(async () => {})
  expect(hook.result.current.msgs.length).toBe(100)
})

it('ignores a superseded manual request late callback so the page is not retried twice', async () => {
  // B 撤销 A 手动请求并启动第一次 B 重试后，已撤销的 A Promise 才迟到 reject：
  // 不能再置 manualRetryPending 触发第二次 B 重试（重复 prepend 同一页）。
  const A: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  const B: Version = { file: 'hashB', conv: 'convA', offs: offsets(10, 1100) }
  let version = A
  let rejectA!: (e: Error) => void
  let releaseRetry!: () => void
  const retryGate = new Promise<void>(res => { releaseRetry = res })
  let before110Calls = 0
  const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
  const beforePage = (v: Version, before: number, tail: number) => {
    const cand = v.offs.filter(o => o < before), page = cand.slice(-tail)
    return { file: v.file, conversation: v.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length }
  }
  const tailWindow = (v: Version, tail: number) => {
    const page = v.offs.slice(-tail)
    return { file: v.file, conversation: v.conv, nextOffset: v.offs[v.offs.length - 1] + 10, replace: true, truncated: v.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) }
  }
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    if (before > 0) {
      if (reqFile === 'hashA') return new Promise((_res, rej) => { rejectA = rej }) // A 手动，控制迟到 reject
      if (before === 110) { before110Calls++; return retryGate.then(() => ({ data: beforePage(version, before, tail) })) } // 重试在途门控
      return Promise.resolve({ data: beforePage(version, before, tail) })
    }
    if (offset > 0 && reqFile === version.file) return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: offset, messages: [] } })
    return Promise.resolve({ data: tailWindow(version, tail) })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.length).toBe(50))
  act(() => { void hook.result.current.loadEarlier() }) // A before=510 在途
  await act(async () => {})
  version = B
  await act(async () => { await new Promise(r => setTimeout(r, 50)) }) // B 恢复 + 第一次重试 before=110（在途门控）
  await waitFor(() => expect(before110Calls).toBe(1))
  rejectA(new Error('aborted')) // A 迟到 reject（第一次 B 重试仍在途）
  await act(async () => { await new Promise(r => setTimeout(r, 50)) }) // B 无变化轮询：不能安排第二次重试
  releaseRetry()
  await act(async () => {})
  const ids = hook.result.current.msgs.map((m: any) => m.id)
  expect(before110Calls).toBe(1)
  expect(ids.length).toBe(new Set(ids).size) // 无重复
})

it('keeps the snapshot and anchor when the first switch-back read hits a transient write', async () => {
  // 切回首轮读取撞上转录正在写入：后端给 retry 标记（非 empty），保留快照与游标，下轮恢复到锚点。
  const A: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  const B: Version = { file: 'hashB', conv: 'convA', offs: offsets(10, 1600) }
  let version = A, retryOnce = true
  const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
  const beforePage = (v: Version, before: number, tail: number) => {
    const cand = v.offs.filter(o => o < before), page = cand.slice(-tail)
    return { file: v.file, conversation: v.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length }
  }
  const tailWindow = (v: Version, tail: number) => {
    const page = v.offs.slice(-tail)
    return { file: v.file, conversation: v.conv, nextOffset: v.offs[v.offs.length - 1] + 10, replace: true, truncated: v.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) }
  }
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    if (before > 0) return Promise.resolve({ data: beforePage(version, before, tail) })
    if (offset > 0 && reqFile === 'hashA' && version === B) {
      if (retryOnce) { retryOnce = false; return Promise.resolve({ data: { retry: true } }) } // 读取期间版本变动
      return Promise.resolve({ data: tailWindow(B, tail) })
    }
    if (offset > 0 && reqFile === version.file) return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: offset, messages: [] } })
    return Promise.resolve({ data: tailWindow(version, tail) })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await loadAndPage(hook) // 100 条 [10..1000]，锚点 10
  version = B
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe('hashB'))
  // 锚点 10 保住（非闪空后落到 1110），序列连续到 1600
  expect(hook.result.current.msgs[0].id).toBe('10')
  expect(hook.result.current.msgs.map((m: any) => m.id)).toEqual(offsets(10, 1600).map(String))
})

it('does not prepend a superseded manual request that succeeds late', async () => {
  // 旧手动请求被恢复撤销后迟到「成功」：eligible/归属检查须挡住，不重复 prepend。
  const A: Version = { file: 'hashA', conv: 'convA', offs: offsets(10, 1000) }
  const B: Version = { file: 'hashB', conv: 'convA', offs: offsets(10, 1100) }
  let version = A
  let releaseA!: () => void
  const gateA = new Promise<void>(res => { releaseA = res })
  const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
  const beforePage = (v: Version, before: number, tail: number) => {
    const cand = v.offs.filter(o => o < before), page = cand.slice(-tail)
    return { file: v.file, conversation: v.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length }
  }
  const tailWindow = (v: Version, tail: number) => {
    const page = v.offs.slice(-tail)
    return { file: v.file, conversation: v.conv, nextOffset: v.offs[v.offs.length - 1] + 10, replace: true, truncated: v.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) }
  }
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    if (before > 0) {
      if (reqFile === 'hashA') return gateA.then(() => ({ data: beforePage(A, before, tail) })) // 迟到成功（忽略 abort）
      return Promise.resolve({ data: beforePage(version, before, tail) })
    }
    if (offset > 0 && reqFile === version.file) return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: offset, messages: [] } })
    return Promise.resolve({ data: tailWindow(version, tail) })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.length).toBe(50))
  act(() => { void hook.result.current.loadEarlier() }) // A before=510 在途
  await act(async () => {})
  version = B
  await act(async () => { await new Promise(r => setTimeout(r, 50)) }) // B 恢复 + 重试 before=110 → [10..1100]
  await waitFor(() => expect(hook.result.current.msgs[0]?.id).toBe('10'))
  releaseA() // A 迟到成功
  await act(async () => {})
  const ids = hook.result.current.msgs.map((m: any) => m.id)
  expect(ids).toEqual(offsets(10, 1100).map(String)) // 无重复
})

it('recovers the anchor after an atomic file replace (inode change) keeps the same conversation', async () => {
  // 同一绑定转录被原子替换：inode 变但 conversation（Process:Generation:ID）不变。
  // 前端须按同一对话向新版本补页恢复锚点 510，而非当成新对话从 610 起清空。
  const A: Version = { file: 'hashA', conv: 'convA', offs: offsets(510, 1500) }
  const B: Version = { file: 'hashB', conv: 'convA', offs: offsets(510, 1600) }
  let version = A
  const slice = (offs: number[]) => offs.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
  const beforePage = (v: Version, before: number, tail: number) => {
    const cand = v.offs.filter(o => o < before), page = cand.slice(-tail)
    return { file: v.file, conversation: v.conv, messages: slice(page), before: page.length ? page[0] : 0, truncated: cand.length > page.length }
  }
  const tailWindow = (v: Version, tail: number) => {
    const page = v.offs.slice(-tail)
    return { file: v.file, conversation: v.conv, nextOffset: v.offs[v.offs.length - 1] + 10, replace: true, truncated: v.offs.length > page.length, before: page.length ? page[0] : 0, messages: slice(page) }
  }
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = Number(q.get('before')), offset = Number(q.get('offset')), tail = Number(q.get('tail')) || 50, reqFile = q.get('file')
    if (before > 0) return Promise.resolve({ data: beforePage(version, before, tail) })
    if (offset > 0 && reqFile === version.file) return Promise.resolve({ data: { file: version.file, conversation: version.conv, nextOffset: offset, messages: [] } })
    return Promise.resolve({ data: tailWindow(version, tail) })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.length).toBe(50))
  await act(async () => { await hook.result.current.loadEarlier() })
  expect(hook.result.current.msgs[0].id).toBe('510') // 100 条 [510..1500]，锚点 510
  version = B // 原子替换 + 追加，conversation 不变
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe('hashB'))
  expect(hook.result.current.msgs[0].id).toBe('510')
  expect(hook.result.current.msgs.map((m: any) => m.id)).toEqual(offsets(510, 1600).map(String))
})

it('resets the window when the conversation identity changes on revalidation', async () => {
  const mk = (ids: number[]) => ids.map(id => ({ id: String(id), role: 'assistant', blocks: [{ kind: 'text', text: String(id) }] }))
  let switched = false
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const offset = Number(q.get('offset')), reqFile = q.get('file')
    if (offset === 0) return Promise.resolve({ data: { file: 'hashA', conversation: 'convA', nextOffset: 1000, replace: true, truncated: false, messages: mk([10, 20, 30]) } })
    // 换绑/新对话：conversation 身份变 → 整窗替换，不合并旧历史
    if (switched && reqFile !== 'hashB') return Promise.resolve({ data: { file: 'hashB', conversation: 'convB', nextOffset: 2000, replace: true, truncated: false, messages: mk([5, 6]) } })
    return Promise.resolve({ data: { file: switched ? 'hashB' : 'hashA', conversation: switched ? 'convB' : 'convA', nextOffset: offset, messages: [] } })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.map(m => m.id)).toEqual(['10', '20', '30']))
  switched = true
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe('hashB'))
  expect(hook.result.current.msgs.map(m => m.id)).toEqual(['5', '6'])
})

it('shows a permissions hint when the transcript cannot be read', async () => {
  api.mockReset().mockRejectedValue(new Error('ANTIGRAVITY_TRANSCRIPT_PERMISSIONS'))
  render(<AntigravityChat name="agy-sess" identity="linux:42:99" active />, { wrapper: Wrapper })
  expect(await screen.findByText(/请检查节点上 ~\/.gemini/)).toBeTruthy()
  expect(screen.queryByText('暂无对话记录。')).toBeNull()
})

it('renders interactive AntigravityChat with paired tool calls, model status, and composer send', async () => {
  const onSend = vi.fn().mockResolvedValue(undefined)
  api.mockReset().mockResolvedValue({
    data: {
      file: 'stream-rich',
      nextOffset: 240,
      replace: true,
      pending: false,
      status: { model: 'gemini-4-neon-high', used: 12000, window: 1000000 },
      messages: [
        { id: '0', role: 'user', blocks: [{ kind: 'text', text: 'Check tests' }] },
        {
          id: '100', role: 'assistant', blocks: [
            { kind: 'thinking', text: 'Run vitest first' },
            { kind: 'tool_use', id: 'agy-100-0', name: 'run_command', input: JSON.stringify({ command: 'npm test', description: 'Run unit tests' }) },
            { kind: 'text', text: 'All tests passed.' },
          ],
        },
        { id: '200', role: 'tool', blocks: [{ kind: 'tool_result', toolUseId: 'agy-100-0', text: 'ok' }] },
      ],
    },
  })
  render(<AntigravityChat name="agy-sess" identity="linux:42:99" active onSend={onSend} />, { wrapper: Wrapper })
  expect(await screen.findByText('All tests passed.')).toBeTruthy()
  expect(screen.getByText('npm test')).toBeTruthy()
  expect(screen.getByText('gemini-4-neon-high')).toBeTruthy()

  const textarea = screen.getByRole('textbox')
  fireEvent.change(textarea, { target: { value: 'Follow up' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await waitFor(() => expect(onSend).toHaveBeenCalledWith('Follow up'))
})

it('counts paired tool errors in status bar and jumps to the visible call message', async () => {
  const scrollIntoView = vi.fn()
  Element.prototype.scrollIntoView = scrollIntoView
  api.mockReset().mockResolvedValue({
    data: {
      file: 'stream-err',
      nextOffset: 240,
      replace: true,
      pending: false,
      status: { model: 'gemini-4-neon-high', used: 12000, window: 1000000 },
      messages: [
        { id: '0', role: 'user', blocks: [{ kind: 'text', text: 'Run failing check' }] },
        {
          id: '100', role: 'assistant', blocks: [
            { kind: 'tool_use', id: 'agy-100-0', name: 'run_command', input: JSON.stringify({ command: 'false', description: 'Fail command' }) },
          ],
        },
        { id: '200', role: 'tool', blocks: [{ kind: 'tool_result', toolUseId: 'agy-100-0', text: 'Command exited with code 1.', isError: true }] },
        { id: '300', role: 'assistant', blocks: [{ kind: 'text', text: 'The command failed.' }] },
      ],
    },
  })
  const { container } = render(<AntigravityChat name="agy-err" identity="linux:42:99" active />, { wrapper: Wrapper })
  expect(await screen.findByText('The command failed.')).toBeTruthy()
  const errBtn = await screen.findByRole('button', { name: '1' })
  fireEvent.click(errBtn)
  const callEl = container.querySelector('[data-msg-id="100"]')
  expect(callEl).toBeTruthy()
  expect(callEl?.classList.contains('cc-flash')).toBe(true)
  expect(scrollIntoView).toHaveBeenCalledTimes(1)
})

it('re-enables load-earlier after switching away mid-pagination', async () => {
  // 翻页中切走（最后 reader 离开 abort 请求）再切回：UI 等待的 promise 须被结束，按钮恢复可重试。
  const offs = offsets(510, 1000)
  const slice = (a: number[]) => a.map(o => ({ id: String(o), role: 'assistant', blocks: [{ kind: 'text', text: String(o) }] }))
  api.mockReset().mockImplementation((_m: string, url: string, _b: unknown, opts: { signal?: AbortSignal }) => {
    const q = new URLSearchParams(url.split('?')[1])
    if (Number(q.get('before')) > 0) return new Promise((_res, rej) => { opts.signal?.addEventListener('abort', () => rej(new Error('aborted')), { once: true }) })
    return Promise.resolve({ data: { file: 'hashA', conversation: 'convA', nextOffset: 1010, replace: true, truncated: true, before: 510, messages: slice(offs) } })
  })
  const view = render(<AntigravityChat name="agy-detach" identity="linux:42:99" active />, { wrapper: Wrapper })
  const btn = await screen.findByRole('button', { name: /加载更早/ }) as HTMLButtonElement
  fireEvent.click(btn)
  await waitFor(() => expect(btn.disabled).toBe(true))
  view.rerender(<AntigravityChat name="agy-detach" identity="linux:42:99" active={false} />)
  view.rerender(<AntigravityChat name="agy-detach" identity="linux:42:99" active />)
  await waitFor(() => expect(btn.disabled).toBe(false))
})

it('appends incremental agy deltas without replacing prior messages or aborting in-flight pagination', async () => {
  const mk = (id: string, text = id) => ({ id, role: 'assistant', blocks: [{ kind: 'text', text }] })
  let releaseBefore!: () => void
  const beforeGate = new Promise<void>(res => { releaseBefore = res })
  let allowDelta = false
  let sentDelta = false
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const offset = Number(q.get('offset'))
    if (Number(q.get('before')) > 0) {
      return beforeGate.then(() => ({
        data: { file: 'v2:s:100:h1', conversation: 'convA', messages: [mk('10')], before: 0, truncated: false },
      }))
    }
    if (offset === 0) {
      return Promise.resolve({
        data: { file: 'v2:s:100:h1', conversation: 'convA', nextOffset: 100, replace: true, truncated: true, before: 50, messages: [mk('50'), mk('80')] },
      })
    }
    if (allowDelta && !sentDelta) {
      sentDelta = true
      return Promise.resolve({
        data: { file: 'v2:s:140:h2', conversation: 'convA', nextOffset: 140, append: true, messages: [mk('100', 'delta')] },
      })
    }
    return Promise.resolve({
      data: { file: sentDelta ? 'v2:s:140:h2' : 'v2:s:100:h1', conversation: 'convA', nextOffset: sentDelta ? 140 : 100, messages: [] },
    })
  })
  const hook = renderHook(() => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active: true, interval: 30 }),
    { wrapper: Wrapper })
  await waitFor(() => expect(hook.result.current.msgs.map(m => m.id)).toEqual(['50', '80']))
  const firstRef = hook.result.current.msgs[0]

  // Start manual loadEarlier while an incremental append arrives on the tail.
  let loadDone = false
  act(() => { void hook.result.current.loadEarlier().then(() => { loadDone = true }) })
  allowDelta = true
  await waitFor(() => expect(hook.result.current.msgs.map(m => m.id)).toEqual(['50', '80', '100']))
  expect(hook.result.current.msgs[0]).toBe(firstRef) // Prior message reference preserved (no full-window replace).

  releaseBefore()
  await waitFor(() => expect(loadDone).toBe(true))
  expect(hook.result.current.msgs.map(m => m.id)).toEqual(['10', '50', '80', '100'])
  expect(hook.result.current.hasEarlier).toBe(false)
})
