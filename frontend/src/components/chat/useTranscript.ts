// 轮询会话转录(JSONL)，按**字节偏移**增量拉取，自动归一为 Msg[]。
//
// offset 在这一层是**不透明游标**：只原样回传、只比大小（变小=文件被换过，重来）。
// 后端 2026-08-30 把它从行号改成字节偏移，这里一行没动——行号逼着后端每次轮询
// 从第 1 行重数一遍，一次请求就分配一整个文件（见 internal/api/transcript-read.go）。
// Claude 与 Codex 共用，只是 path 不同(transcript / codex-transcript)。
import { useCallback, useEffect, useMemo, useSyncExternalStore } from 'react'
import { api } from '../../api'
import { usePageActive } from '../../page-activity'
import { pollWhileVisible } from '../../visible-poll'
import { useWorkspaceStateStore } from '../../view-state'
import type { ViewStateScope, WorkspaceStateStore } from '../../workspace-state'
import { currentNodeId, useCurrentNodeId } from '../cluster/node-url'
import type { Block, Msg } from './types'
import type { RawStatus } from './status'

export const FIRST_PAGE = 50

type Snapshot = {
  msgs: Msg[]
  err: string
  status: RawStatus
  resolvedFile?: string
  conversation?: string
  serverPending?: boolean
  hasEarlier: boolean
  offset: number
  before?: number
  tail: number
}
const empty: Snapshot = { msgs: [], err: '', status: {}, hasEarlier: false, offset: 0, tail: FIRST_PAGE }
type Options = { identity?: string; active?: boolean; source?: string; busy?: boolean; interval?: number }
type Reader = { interval: number; adaptive: boolean; busy?: boolean }
type Feed = ReturnType<typeof createFeed>
const openFeeds = new WeakMap<WorkspaceStateStore, Map<string, Feed>>()

function feedsFor(store: WorkspaceStateStore) {
  let feeds = openFeeds.get(store)
  if (!feeds) { feeds = new Map(); openFeeds.set(store, feeds) }
  return feeds
}

function createFeed(scope: ViewStateScope, node: string | null, name: string, path: string, file?: string, identity?: string) {
  const liveBinding = path === 'antigravity-transcript'
  // 快照留到切回时即时显示（stale-while-revalidate）。绑定换了 identity 就换了 scope key，天然隔离；
  // 同绑定的转录重写由 load() 的 file 哈希重校验兜住。先清空再异步重载正是切标签闪屏/落顶的根因。
  let current = scope.get<Snapshot>('snapshot') || empty
  let revision = 0, quiet = 0
  let validate = true
  let source: string | undefined
  let earlier: AbortController | undefined
  let poll: ReturnType<typeof pollWhileVisible> | undefined
  // 手动翻页被恢复撤销（abort/异 file）后才置位：恢复提交新快照时据此重试一次。
  // 区别于「在途请求」——正常同版本轮询不置位，避免绕过在途检查重复发同一 before 请求。
  let manualRetryPending = false
  let runLoadEarlier: () => void = () => {}
  // 一次手动翻页从点击持有意图与完成结果：跨版本撤销/重试延续到真正 prepend 或终态，
  // 返回的 promise 直到那时才 resolve，UI 等它再展示旧页。
  let manualResolve: (() => void) | undefined
  let manualPromise: Promise<void> | undefined
  const finishManual = () => {
    manualRetryPending = false
    const r = manualResolve; manualResolve = undefined; manualPromise = undefined
    r?.()
  }
  const readers = new Set<Reader>()
  const basePath = `/sessions/${encodeURIComponent(name)}/${path}`

  const update = (next: Snapshot) => {
    if (Object.keys(next).every(key => Object.is(next[key as keyof Snapshot], current[key as keyof Snapshot])) &&
        Object.keys(next).length === Object.keys(current).length) return
    current = next
    scope.set('snapshot', next, 'cache')
  }
  const eligible = (signal: AbortSignal, requestRevision: number) =>
    !signal.aborted && currentNodeId() === node && requestRevision === revision

  const invalidate = (next: Snapshot = empty) => {
    revision++
    earlier?.abort()
    update(next)
  }
  const failure = (error: unknown) => {
    const e = error as Error & { status?: number }
    const denied = e?.status === 401 || e?.status === 403 || e?.message === 'UNAUTHORIZED'
    validate = true
    const err = e?.message || String(error)
    if (denied || liveBinding) invalidate({ ...empty, err })
    else update({ ...current, err })
  }
  const load = async (signal: AbortSignal) => {
    if (currentNodeId() !== node) return
    const requestRevision = revision, snapshot = current
    const cursor = snapshot.offset
    const requestedFile = validate && !liveBinding && path !== 'transcript' ? file : snapshot.resolvedFile || file
    const query = new URLSearchParams({ offset: String(cursor), boff: '1' })
    // liveBinding 重校验：file 哈希一变后端就 replace 整窗。tail 必须盖住已加载的窗口（含 before
    // 翻来的更早页），否则后台生成期间切回，重校验把历史覆盖回 tail-50、锚点失配落顶。换绑由
    // identity 进 scope key 隔离、从空起步，不走这里。
    const tail = liveBinding ? Math.max(snapshot.tail, snapshot.msgs.length) : snapshot.tail
    if (cursor === 0 || path === 'pi-transcript' || liveBinding) query.set('tail', String(tail))
    if (requestedFile) query.set('file', requestedFile)
    if (liveBinding && identity) query.set('binding', identity)
    const abort = () => {
      if (requestRevision === revision && readers.size && !document.hidden && currentNodeId() === node) {
        failure(new Error('Transcript request aborted'))
      }
    }
    if (liveBinding) signal.addEventListener('abort', abort, { once: true })
    try {
      const { data: d } = await api('GET', basePath + '?' + query, undefined, { signal })
      if (!eligible(signal, requestRevision)) return
      // 绑定有效但读取期间投影正在写入：后端给可重试标记。保留快照与游标（不闪空、不丢锚点），
      // 下一轮重校验。会话失效/权限错误才走 empty() 清空。
      if (d.retry) { quiet = 0; return }
      validate = false

      const resolvedFile = typeof d.file === 'string' ? d.file : current.resolvedFile
      const conversation = typeof d.conversation === 'string' ? d.conversation : current.conversation
      const sameConversation = liveBinding && !!conversation && conversation === snapshot.conversation
      const incrementalAppend = liveBinding && d.append === true && sameConversation && d.replace !== true
      const replaced = !incrementalAppend && resolvedFile !== current.resolvedFile && current.resolvedFile !== undefined
      const truncated = typeof d.nextOffset === 'number' && d.nextOffset < cursor
      if (replaced || truncated) {
        revision++
        if (earlier && manualPromise) manualRetryPending = true // 在途手动请求被撤销，待恢复后重试一次
        earlier?.abort()
        quiet = 0
        if (cursor > 0 && !liveBinding) {
          update({ ...empty, resolvedFile, tail: current.tail })
          return
        }
      }
      const loopRevision = revision
      const previous = replaced || truncated ? empty : current
      const replaceWindow = (path === 'pi-transcript' || liveBinding) && d.replace === true
      const messages: Msg[] = d.messages || []
      const page = cursor === 0 || replaceWindow
      let msgs: Msg[]
      let winBefore = page ? d.before : previous.before
      let winHasEarlier = page && typeof d.truncated === 'boolean' ? d.truncated : previous.hasEarlier
      if (replaceWindow) {
        msgs = messages
        // 投影版本变化（replaced）且同一对话：旧前缀的内容与偏移可能已失效（原地改写、追加超出尾窗），
        // 不拼旧缓存——从新版本尾窗向前分页盖住阅读锚点（已加载最早条）再整段更新，保证序列连续、内容新鲜。
        // 换绑/新对话（conversation 变）不保旧 span，直接整窗替换。
        if (liveBinding && replaced && sameConversation && messages.length && snapshot.msgs.length) {
          const target = Number(snapshot.msgs[0].id)
          let beforeCursor = typeof d.before === 'number' ? d.before : 0
          let guard = 0
          while (Number(msgs[0].id) > target && beforeCursor > 0 && guard++ < 200) {
            const q2 = new URLSearchParams({ before: String(beforeCursor), tail: String(FIRST_PAGE), boff: '1', file: resolvedFile })
            if (identity) q2.set('binding', identity)
            const { data: pd } = await api('GET', basePath + '?' + q2, undefined, { signal })
            if (signal.aborted || currentNodeId() !== node || revision !== loopRevision) return
            // 追页期间投影又变：后端按契约拒旧 file 的 before 请求。丢弃这轮失效追页、保留现有阅读快照
            // （锚点不缩短），下一轮从新版本重试——绝不能把未盖住锚点的部分窗提交进去。
            if (pd.file !== resolvedFile) return
            if (!pd.messages?.length) break
            msgs = [...pd.messages, ...msgs]
            beforeCursor = typeof pd.before === 'number' ? pd.before : 0
            winHasEarlier = pd.truncated === true
          }
          winBefore = beforeCursor
        }
      } else {
        msgs = mergeMessages(previous.msgs, messages, path === 'opencode-transcript' || path === 'mcode-transcript')
      }
      const offset = typeof d.nextOffset === 'number' ? d.nextOffset : previous.offset
      const pending = typeof d.pending === 'boolean' ? d.pending : previous.serverPending
      quiet = msgs === previous.msgs && offset === cursor && !!resolvedFile && !(pending ?? isPending(msgs)) ? quiet + 1 : 0
      update({
        msgs, offset, resolvedFile, conversation, serverPending: pending, tail: current.tail, err: '',
        status: mergeStatus(previous.status, d.status, d.quota),
        before: winBefore,
        hasEarlier: winHasEarlier,
      })
      // 新快照已提交：仅当手动请求被撤销（manualRetryPending）才用新游标重试一次；
      // 正常同版本轮询不重试，避免重复发同一 before 请求。换绑则终止。
      if (manualRetryPending) {
        manualRetryPending = false
        if (sameConversation) runLoadEarlier()
        else finishManual()
      }
    } catch (error) {
      if (eligible(signal, requestRevision)) failure(error)
      throw error
    } finally {
      if (liveBinding) signal.removeEventListener('abort', abort)
    }
  }
  const refresh = () => { quiet = 0; void poll?.refresh() }
  const setSource = (hint?: string) => {
    if (!hint || source === hint) return
    source = hint
    if (current.resolvedFile && current.resolvedFile !== hint) {
      revision++
      validate = true
      earlier?.abort()
      update(empty)
      refresh()
    }
  }
  const visibility = () => {
    if (!document.hidden) return
    validate = true; quiet = 0; earlier?.abort()
  }
  const attach = (reader: Reader, onEmpty: () => void) => {
    readers.add(reader)
    if (!poll) {
      document.addEventListener('visibilitychange', visibility)
      poll = pollWhileVisible(load, () => {
        const interval = Math.min(...Array.from(readers, r => r.interval))
        return quiet >= 3 && Array.from(readers).every(r => r.adaptive && !r.busy) ? 10_000 : interval
      })
    }
    return () => {
      readers.delete(reader)
      if (readers.size) return
      document.removeEventListener('visibilitychange', visibility)
      poll?.stop()
      earlier?.abort()
      finishManual() // 最后 reader 离开：结束在途手动翻页，resolve UI 等待的 promise，按钮恢复可重试
      onEmpty()
    }
  }
  const fetchEarlier = async () => {
    const { before, resolvedFile } = current
    if (before === undefined) {
      revision++
      validate = true
      update({ ...empty, tail: current.tail + FIRST_PAGE })
      refresh()
      finishManual()
      return
    }
    if (before <= 0 || !resolvedFile) { finishManual(); return }
    if (earlier && !earlier.signal.aborted) return // 同一游标最多一次在途请求，重试入口去重
    const controller = new AbortController(), requestRevision = revision
    earlier = controller
    try {
      const query = new URLSearchParams({ before: String(before), tail: String(FIRST_PAGE), boff: '1', file: resolvedFile })
      if (liveBinding && identity) query.set('binding', identity)
      const { data: d } = await api('GET', basePath + '?' + query, undefined, { signal: controller.signal })
      // 回调归属：仅当本请求仍是在途请求（earlier===controller）才影响状态；已被替换的请求
      // 迟到回调直接退出，不再置 manualRetryPending，避免下一次轮询重复安排同一页。
      if (!eligible(controller.signal, requestRevision)) { if (earlier === controller) manualRetryPending = true; return }
      if (d.file !== resolvedFile) {
        // 投影已变：不清空当前快照、不动 revision（不杀在途追页）；标记待新游标重试。
        if (liveBinding) { if (earlier === controller) { manualRetryPending = true; refresh() } }
        else finishManual()
        return
      }
      // 迟到成功也要核对归属：已被替换的请求不得再 prepend（避免重复翻页）。
      if (earlier !== controller) return
      update({ ...current, before: d.before, hasEarlier: d.truncated === true, err: '', msgs: d.messages?.length ? [...d.messages, ...current.msgs] : current.msgs })
      finishManual()
    } catch (error) {
      // 真失败才终止；被撤销且仍是在途请求才标记待重试，已被替换则直接退出。
      if (eligible(controller.signal, requestRevision)) { failure(error); finishManual() }
      else if (earlier === controller) manualRetryPending = true
    } finally {
      if (earlier === controller) earlier = undefined
    }
  }
  const loadEarlier = () => {
    if (earlier || !readers.size || document.hidden || currentNodeId() !== node) return manualPromise ?? Promise.resolve()
    if (!manualPromise) {
      manualPromise = new Promise<void>(res => { manualResolve = res })
      void fetchEarlier()
    }
    return manualPromise
  }
  runLoadEarlier = () => { void fetchEarlier() }
  return { attach, setSource, refresh, loadEarlier }
}

export function useTranscript(name: string, file: string | undefined, path: string, options: number | Options = 1500) {
  const store = useWorkspaceStateStore(), node = useCurrentNodeId(), pageActive = usePageActive()
  const active = pageActive && (typeof options === 'number' || options.active !== false)
  const interval = typeof options === 'number' ? options : options.interval ?? 1500
  const adaptive = path !== 'antigravity-transcript' && typeof options !== 'number'
  const identity = typeof options === 'number' ? undefined : options.identity
  const source = typeof options === 'number' ? undefined : options.source
  const busy = typeof options === 'number' ? undefined : options.busy
  const key = JSON.stringify([node, name, identity || '', path, file || ''])
  const scope = useMemo(() => store.node(node).child('session-transcript', key), [store, node, key])
  const subscribe = useCallback((listener: () => void) => active ? scope.subscribe('snapshot', listener) : () => {}, [scope, active])
  const getSnapshot = useCallback(() => scope.get<Snapshot>('snapshot') || empty, [scope])
  const snapshot = useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
  // The reader stays registered across busy-state updates so an in-flight fetch isn't cancelled.
  const reader = useMemo<Reader>(() => ({ interval, adaptive }), [interval, adaptive, key])
  reader.busy = busy

  useEffect(() => {
    if (!active || !name) return
    const feeds = feedsFor(store)
    let feed = feeds.get(key)
    if (!feed) { feed = createFeed(scope, node, name, path, file, identity); feeds.set(key, feed) }
    return feed.attach(reader, () => feeds.delete(key))
  }, [active, file, identity, key, name, node, path, reader, scope, store])

  useEffect(() => {
    if (active) feedsFor(store).get(key)?.setSource(source)
  }, [active, key, source, store])

  const refresh = useCallback(() => feedsFor(store).get(key)?.refresh(), [key, store])
  useEffect(() => { if (active && busy) refresh() }, [active, busy, refresh])
  const loadEarlier = useCallback(async () => feedsFor(store).get(key)?.loadEarlier(), [key, store])
  return { ...snapshot, refresh, loadEarlier }
}

function mergeMessages(current: Msg[], messages: Msg[], mergeById: boolean) {
  if (!messages.length) return current
  if (!mergeById) return [...current, ...messages]
  const ids = new Map<string, number>()
  const merged = [...current]
  let changed = false
  current.forEach((item, i) => { if (item.id) ids.set(item.id, i) })
  for (const item of messages) {
    const index = item.id ? ids.get(item.id) : undefined
    if (index === undefined) {
      if (item.id) ids.set(item.id, merged.length)
      merged.push(item)
      changed = true
    } else if (JSON.stringify(merged[index]) !== JSON.stringify(item)) {
      merged[index] = item
      changed = true
    }
  }
  return changed ? merged : current
}

// 只有非空字段才覆盖：后端每轮只回它这次扫到的东西，缺的字段不该把已知值抹掉。
// 没有任何字段变化时返回 prev 本身：React 靠引用相等跳过整棵对话树的重渲染，
// 而这个函数每 1.5s 被调一次——每次都造新对象等于每 1.5s 白重渲染一次几百条消息。
function mergeStatus(prev: RawStatus, next: RawStatus | undefined, quota?: number): RawStatus {
  const out: RawStatus = { ...prev }
  let changed = false
  for (const [k, v] of Object.entries(next || {})) {
    if (v !== '' && v !== 0 && v != null && (prev as any)[k] !== v) { (out as any)[k] = v; changed = true }
  }
  if (typeof quota === 'number' && quota > 0 && prev.quota !== quota) { out.quota = quota; changed = true }
  return changed ? out : prev
}

// 把 tool_result 按 tool_use_id 挂回对应 tool_use，并从消息流里隐去已收纳的独立结果气泡。
// Claude、Codex 共用（两端后端都已透出 id / toolUseId）。
export function pairToolResults(msgs: Msg[]): { results: Record<string, Block>; view: Msg[] } {
  const results: Record<string, Block> = {}
  for (const m of msgs) for (const b of m.blocks) if (b.kind === 'tool_result' && b.toolUseId) results[b.toolUseId] = b
  const consumed = new Set<string>()
  for (const m of msgs) for (const b of m.blocks) if (b.kind === 'tool_use' && b.id && results[b.id]) consumed.add(b.id)
  const view = msgs.map((m) => {
    const blocks = m.blocks.filter((b) => !(b.kind === 'tool_result' && b.toolUseId && consumed.has(b.toolUseId)))
    return { ...m, blocks }
  }).filter((m) => m.blocks.length > 0)
  return { results, view }
}

// 「正在生成」判定：最后一轮还没轮到 assistant 收尾(用户刚发 / 工具刚返回 / 正调用工具)。
export function isPending(view: Msg[]): boolean {
  const last = view[view.length - 1]
  if (!last) return false
  if (last.role === 'user' || last.role === 'tool') return true
  if (last.role === 'assistant') return last.blocks[last.blocks.length - 1]?.kind === 'tool_use'
  return false
}

export function hasNativeFinal(view: Msg[], startedMs?: number): boolean {
  const latest = view[view.length - 1]
  return startedMs !== undefined && latest?.final === true && Date.parse(latest.ts || '') >= startedMs
    && latest.blocks.some(block => block.kind === 'text' && !!block.text?.trim())
}
