// 对话页外壳：滚动区 / 交互选择框 / 输入发送。
// 会话名、切回终端、文件面板都在上方的会话工具条里，这里不再重复一行头部。
// Claude、Codex 共用，差异只在 accent、占位文案与消息渲染(renderMessage)。
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { atPaths } from '../../agent-paths'
import { Button, App as AntApp } from 'antd'
import { api, upload, makeClipboardImageFile } from '../../api'
import { PromptPanel } from '../prompt'
import { useI18n } from '../../i18n'
import VoiceInput from './VoiceInput'
import type { Block, Msg } from './types'
import { groupRuns } from './runs'
import { ToolRun } from './ToolRun'
import { LiveTail } from './LiveTail'
import { useLayout } from '../../layout'
import { ArrowToBottom, ArrowUp, ChevronDown, CloseIcon, FileTextIcon, PaperclipIcon, TerminalIcon } from '../../icons'
import { SESSION_MIME, buildIntro, canDrop, readDrag, type SessionDrag } from '../shell/session-drop'
import { sessionDraftKey } from './session-draft'
import { reachEarlierTop } from './earlier-autoload'
import { useAgentDraft } from '../agent/chat/useAgentDraft'
import { useGatewaySessionModelTitle } from '../capabilities/gateway/gateway-model-catalog'
import { currentNodeId, nodeApi } from '../cluster/node-url'
import { IMG_EXT } from '../files/file-format'
import { useWorkspaceStateStore } from '../../view-state'
import { sessionDisplay } from '../sessions/session-label'
import { ChatActionsProvider } from './actions'
import type { TaskIndex } from './tasks'
import ConversationComposer, { type ComposerAttachmentItem } from './ConversationComposer'
import { ComposerPlus } from './ComposerPlus'
import { StatusBar, type StatusActions } from './StatusBar'
import type { AgentStatus } from './status'

// 排队中气泡的会话名 → 队列。模块级、不随组件卸载清空（见下方注释）。
// 数量很小（几条文本），且已发出的会话消息很快就会被转录对账掉，不会无限增长。
const outboxStore = new Map<string, { id: number; text: string }[]>()
type ReadingPosition = { height: number; top: number; firstId: string }
type ReadingState = { position: ReadingPosition; limit: number; atBottom: boolean; seen: number }
const firstPosition: ReadingPosition = { height: 0, top: 0, firstId: '' }
const READING_STORAGE_PREFIX = 'roami.chat.reading:'

function readingStorageKey(node: string | null, name: string, agent?: string): string {
  return READING_STORAGE_PREFIX + JSON.stringify([node || 'local', name, agent || ''])
}

function readPersistedReading(key: string): ReadingState | undefined {
  try {
    const raw = sessionStorage.getItem(key)
    if (!raw) return undefined
    const parsed = JSON.parse(raw) as Partial<ReadingState> | null
    if (!parsed || typeof parsed !== 'object' || !parsed.position) return undefined
    const top = Number(parsed.position.top)
    const height = Number(parsed.position.height)
    const limit = Number(parsed.limit)
    const seen = Number(parsed.seen)
    if (!Number.isFinite(top) || !Number.isFinite(height)) return undefined
    return {
      position: { top: Math.max(0, top), height: Math.max(0, height), firstId: typeof parsed.position.firstId === 'string' ? parsed.position.firstId : '' },
      limit: Number.isFinite(limit) && limit >= 200 ? limit : 200,
      atBottom: parsed.atBottom !== false || top <= 0,
      seen: Number.isFinite(seen) && seen >= 0 ? seen : 0,
    }
  } catch {
    return undefined
  }
}

function writePersistedReading(key: string, state: ReadingState): void {
  try {
    sessionStorage.setItem(key, JSON.stringify(state))
  } catch {
    // Best-effort reading position cache.
  }
}

export function ChatShell({ name, sessionIdentity, accent, placeholder, messages, results, renderMessage, pending, busy, liveOutput = true, mainTurnId, error, onOpenFile, tasks, status, onOpenGit, hasEarlier, onLoadEarlier, onTranscriptRefresh, agent, emptyHint, active, onSend, onCommand, onStop, stopDisabled, blockedReason, readOnly = false, draftKey: customDraftKey, uploadDirectory, sendLabel, composerDisabled = false, composerLeading, composerSettings, notices, afterTranscript, showPromptPanel = true, showOutbox = true }: {
  /** 这条 composer 发给谁：左端那枚亮着的 agent pill（22 设计 §3.3） */
  onSend?: (text: string) => Promise<void>
  onCommand?: (text: string) => Promise<void>
  onStop?: () => void
  stopDisabled?: boolean
  blockedReason?: string
  readOnly?: boolean
  draftKey?: string
  uploadDirectory?: string
  sendLabel?: string
  composerDisabled?: boolean
  composerLeading?: (actions: { pickFiles: () => void }) => ReactNode
  composerSettings?: ReactNode
  notices?: ReactNode
  afterTranscript?: ReactNode
  showPromptPanel?: boolean
  showOutbox?: boolean
  agent?: string
  /** 还没有对话文件（agent 刚起、一句没说）：显示这句而不是「加载中」 */
  emptyHint?: ReactNode
  name: string
  sessionIdentity?: string
  accent: string
  placeholder: string
  messages: Msg[]
  /** tool_use id → tool_result。给了就把相邻的同族工具并成运行组（设计 16） */
  results?: Record<string, Block>
  renderMessage: (m: Msg, i: number) => ReactNode
  pending?: ReactNode
  busy?: boolean
  liveOutput?: boolean
  mainTurnId?: string
  error?: string
  onOpenFile?: (path: string, line?: number) => void
  tasks?: TaskIndex
  status?: AgentStatus
  onOpenGit?: () => void
  /** 后端首屏截过头：还有更早的没取过来 */
  hasEarlier?: boolean
  /** 把首屏窗口放大一档重取（往回翻） */
  onLoadEarlier?: () => void | Promise<void>
  onTranscriptRefresh?: () => void
  /**
   * 是不是当前标签。所有跑着 agent 的会话对话都常驻挂着（切标签只翻 visibility），
   * 不在前台的那几份不渲染消息列表——否则点一下标签，N 份 × 200 条消息一起重建 DOM、
   * 各做一次同步回流，切换要卡好几秒。
   */
  active?: boolean
}) {
  const live = active !== false
  const modelTitle = useGatewaySessionModelTitle(status?.model, live)
  const store = useWorkspaceStateStore(), node = currentNodeId()
  const readingScope = useMemo(() => store.node(node).child('conversation', name, sessionIdentity || '', agent || ''),
    [store, node, name, sessionIdentity, agent])
  const readingKey = useMemo(() => readingStorageKey(node, name, agent), [node, name, agent])
  const saved = useMemo(() => {
    const mem = readingScope.get<ReadingState>('scroll')
    if (mem) return mem
    return readPersistedReading(readingKey)
  }, [readingScope, readingKey])
  const draftKey = customDraftKey || sessionDraftKey(name)
  const [input, editInput] = useAgentDraft(draftKey)
  const inputRef = useRef(input); inputRef.current = input
  const setInput = (value: string | ((previous: string) => string)) => {
    const next = typeof value === 'function' ? value(inputRef.current) : value
    inputRef.current = next; editInput(next)
    try { if (next) localStorage.setItem(draftKey, next); else localStorage.removeItem(draftKey) } catch { /* Keep editing without storage. */ }
  }
  const [sending, setSending] = useState(false)
  const [sendErr, setSendErr] = useState('')
  const [showJump, setShowJump] = useState(false)
  // 未读：上滚离底之后新来了几条。贴底时恒为 0（看得见就不叫未读）。
  const [unread, setUnread] = useState(0)
  const seenCount = useRef(saved?.seen || 0)
  const [limit, setLimit] = useState(saved?.limit || 200) // 只渲染最近 N 条，超长转录不卡
  const [dragOver, setDragOver] = useState(false)
  const [dropMode, setDropMode] = useState<'upload' | 'path' | 'session'>('upload')
  const [uploading, setUploading] = useState(false)
  const boxRef = useRef<HTMLDivElement>(null)
  const transcriptRef = useRef<HTMLDivElement>(null)
  const fileRef = useRef<HTMLInputElement>(null)
  const atBottom = useRef(saved ? (saved.atBottom || saved.position.top <= 0) : true)
  const anchor = useRef(saved?.position || firstPosition)
  const pendingRestoreTop = useRef<number | null>(saved && !saved.atBottom && saved.position.top > 0 ? saved.position.top : null)
  const programmaticScroll = useRef<{ top: number; height: number } | null>(null)
  const { message } = AntApp.useApp()
  const { t } = useI18n()
  // 手机窄屏：输入区换成「文本框独占一行 + 按钮行」竖排，避免挤成一坨
  const { phone: isMobile } = useLayout()
  // 语音按钮的显隐跟终端工具条那颗「语音输入」开关是同一个偏好：关了就整个页面都不出现麦克风。
  // 触屏上点按钮不夺走文本框焦点 → 软键盘不收起 → 布局不回弹，click 不会落空（同 App 的 noBlur）。
  const noBlur = (e: React.MouseEvent) => { if (isMobile) e.preventDefault() }

  const [attachedFiles, setAttachedFiles] = useState<ComposerAttachmentItem[]>([])
  useEffect(() => { setAttachedFiles([]) }, [draftKey])

  const normalizeAttachedPath = (raw: string) => {
    const trimmed = raw.trim()
    const m = /^@file\[path=([^\]]+)\]$/.exec(trimmed)
    if (m) return m[1].trim()
    return trimmed.startsWith('@') ? trimmed.slice(1).trim() : trimmed
  }

  const addAttachedPaths = (paths: string[]) => {
    const cleaned = paths.map(normalizeAttachedPath).filter(Boolean)
    if (!cleaned.length) return
    setAttachedFiles((prev) => {
      const seen = new Set(prev.map((item) => item.path))
      const added: ComposerAttachmentItem[] = []
      for (const path of cleaned) {
        if (seen.has(path)) continue
        seen.add(path)
        const name = path.split('/').filter(Boolean).pop() || path
        const ext = (name.split('.').pop() || '').toLowerCase()
        added.push({
          id: `${path}:${Date.now()}:${Math.random().toString(36).slice(2, 6)}`,
          name,
          path,
          isImage: IMG_EXT.includes(ext),
        })
      }
      return added.length ? [...prev, ...added] : prev
    })
  }

  // 把文本追加进输入框末尾（语音识别结果共用）
  const appendText = (s: string) => setInput((v) => (v ? v.replace(/\s*$/, ' ') : '') + s + ' ')
  // 拖拽/点击「@」插入的文件以芯片形式挂在输入区上方，发送时自动拼成 @file[path=...]
  const insertPath = (p: string) => addAttachedPaths([p])
  // 对话视图里拖进来一个会话：和终端那边同一件事，同一段介绍词
  const introduce = async (drag: SessionDrag) => {
    if (blockedReason) { setSendErr(blockedReason); return }
    const v = canDrop(drag, { id: name, node: currentNodeId() || '', hasAgent: true })
    if (!v.ok) {
      message.warning(t(v.why === 'cross' ? 'pair.crossNode' : 'pair.noAgent', { name: drag.label || drag.id }))
      return
    }
    try {
      const text = buildIntro(drag, name, t)
      if (onSend) await onSend(text)
      else await api('POST', '/tasks/_/send', { sess: name, msg: text, activity: 'dialogue' })
      message.success(t('pair.sent', { name: sessionDisplay(name), peer: drag.label || drag.id }))
    } catch (e: any) { message.error(e.message) }
  }

  // 图片上传到 /tmp 并以缩略图芯片挂到输入区（不把原始路径文字塞进文本框）
  const uploadImagesToTmp = async (images: File[]) => {
    if (!images.length) return
    const res = await upload('/tmp', images)
    addAttachedPaths(res.saved)
    message.success(t('chat.uploadedFiles', { count: images.length, dir: '/tmp' }))
  }

  // 普通文件上传到会话工作目录并以文件芯片挂到输入区
  const uploadFilesToCwd = async (files: File[]) => {
    if (!files.length) return
    const dir = uploadDirectory || (await api('GET', `/sessions/${encodeURIComponent(name)}/cwd`))?.data?.dir
    if (!dir) { message.error(t('chat.cwdMissing')); return }
    const res = await upload(dir, files)
    addAttachedPaths(res.saved)
    message.success(t('chat.uploadedFiles', { count: res.saved.length, dir }))
  }

  // 拖拽/📎 选择：图片走 /tmp+绝对路径（同 Ctrl+V），其余文件走工作目录+文件名。
  // 注意入参可能是 <input> 的 FileList——调用方须在本函数返回前(await 前)就取好，
  // 因为重置 input.value 会清空该 FileList（手机端上传图片报 NO_FILE 的根因）。
  const doUpload = async (files: FileList | File[]) => {
    const all = Array.from(files)
    if (!all.length || uploading) return
    setUploading(true)
    try {
      await uploadImagesToTmp(all.filter((f) => f.type.startsWith('image/')))
      await uploadFilesToCwd(all.filter((f) => !f.type.startsWith('image/')))
    } catch (e: any) { message.error(t('chat.uploadFailed', { message: e.message })) }
    finally { setUploading(false) }
  }

  const onPaste = async (e: React.ClipboardEvent) => {
    if (!e.clipboardData?.items) return
    // 一次粘贴只取一张图：同一张截图常以多种 MIME 重复出现，全收会插入两次 @路径
    const imageFiles: File[] = []
    for (let i = 0; i < e.clipboardData.items.length; i++) {
      const item = e.clipboardData.items[i]
      if (item.type.startsWith('image/')) {
        const f = item.getAsFile()
        if (f) { imageFiles.push(makeClipboardImageFile(f, item.type, imageFiles.length)); break }
      }
    }
    if (imageFiles.length > 0) {
      e.preventDefault()
      if (uploading) return
      setUploading(true)
      try { await uploadImagesToTmp(imageFiles) }
      catch (err: any) { message.error(t('chat.uploadFailed', { message: err.message })) }
      finally { setUploading(false) }
    }
  }

  // TUI 会把用户刚发的那句回显在框里，实时回显要按它去重
  const lastUserText = useMemo(() => {
    for (let i = messages.length - 1; i >= 0; i--) {
      if (messages[i].role === 'user') return messages[i].blocks.map((b) => b.text || '').join('\n').trim()
    }
    return ''
  }, [messages])

  // 离底阅读时渲染窗必须盖住实际锚点：feed 追页补齐后若仍按 limit 截尾，锚点退出 DOM、scrollTop 落顶。
  // 贴底则保持截尾——只看最近一屏，新增消息可见。
  const anchorIdx = !atBottom.current && anchor.current.firstId ? messages.findIndex(m => m.id === anchor.current.firstId) : -1
  const renderLimit = anchorIdx >= 0 ? Math.max(limit, messages.length - anchorIdx) : limit
  const hidden = Math.max(0, messages.length - renderLimit)
  // 必须 memo：slice 每次都是新数组，下面的分组 useMemo 和 layout effect 全靠它的引用判「没变」
  const visible = useMemo(() => (hidden > 0 ? messages.slice(-renderLimit) : messages), [messages, renderLimit, hidden])
  // 连着的同族工具调用并成运行组（设计 16）。分组只能在这一层做：Claude 每次工具调用
  // 单独成一条消息，一串 5 条命令就是 5 条消息，消息内部的分段对它无能为力。
  const items = useMemo(() => (results ? groupRuns(visible, results) : null), [visible, results])

  // 贴底时自动跟随新消息；用户上滚后不打扰，改成累计未读。
  //
  // 离底时还要「锚住」：新消息一来，只渲染最近 N 条的窗口就往前滑，顶上那几条被摘掉，
  // 剩下的内容整体上移——你读着读着字自己往上跑，手感就是「滚不上去、老被拽回底部」。
  // 所以顶部身份一变就按高度差回补 scrollTop，让眼皮底下那段纹丝不动。
  // 必须是 useLayoutEffect：它在 paint 之前跑完，补位是「本来就没动过」；
  // 放在 useEffect 里补，用户会先看见跳一下再跳回来。
  const wasLive = useRef(false)
  const saveReading = () => {
    const next: ReadingState = {
      position: anchor.current, limit, atBottom: atBottom.current, seen: seenCount.current,
    }
    readingScope.set('scroll', next, 'cache')
    writePersistedReading(readingKey, next)
  }
  const applyScrollTop = (el: HTMLDivElement, top: number) => {
    el.scrollTop = top
    programmaticScroll.current = el.scrollHeight > 0 ? { top: el.scrollTop, height: el.scrollHeight } : null
  }
  useLayoutEffect(() => {
    const box = boxRef.current
    const transcript = transcriptRef.current
    if (!live || !box || !transcript || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => {
      if (box.clientHeight === 0) return
      if (atBottom.current) {
        applyScrollTop(box, box.scrollHeight)
        anchor.current = { ...anchor.current, height: box.scrollHeight, top: box.scrollTop }
      } else if (pendingRestoreTop.current !== null) {
        applyScrollTop(box, pendingRestoreTop.current)
        if (box.scrollHeight >= pendingRestoreTop.current + box.clientHeight) {
          anchor.current = { ...anchor.current, height: box.scrollHeight, top: box.scrollTop }
          pendingRestoreTop.current = null
        }
      }
    })
    observer.observe(transcript)
    observer.observe(box)
    return () => observer.disconnect()
  }, [live])


  // 滑到接近顶部就自己往回翻一页，不用先去找那颗按钮。
  // 首屏窗口里还有没渲染的（hidden>0）先放本地的，放完再去后端要更早的。
  const earlierArmed = useRef(true)
  const loadingEarlier = useRef(false)
  const pendingReveal = useRef(false)
  const wasFetchingEarlier = useRef(false)
  const [fetchingEarlier, setFetchingEarlier] = useState(false)
  const loadOlder = () => {
    if (loadingEarlier.current) return
    // 从「实际已渲染窗口」扩展，而非基础 limit：离底时 renderLimit 可能已为盖锚点而远大于 limit。
    if (hidden > 0) { setLimit(Math.max(limit, renderLimit) + 200); return }
    if (!onLoadEarlier) return
    loadingEarlier.current = true; setFetchingEarlier(true); pendingReveal.current = true
    // 同步抛错也要走收尾，否则在途标记永远挂着、按钮再也点不动
    try { void Promise.resolve(onLoadEarlier()).finally(() => { loadingEarlier.current = false; setFetchingEarlier(false) }) }
    catch { loadingEarlier.current = false; setFetchingEarlier(false); pendingReveal.current = false }
  }
  // 显示新页关联「手动翻页真正完成」：onLoadEarlier 的 promise 跨版本撤销/重试延续到真正 prepend
  // 或终态才 resolve，fetchingEarlier 随之由真转假。中间的恢复提交/尾部追加不消费请求；完成后
  // 扩展渲染窗显示新前缀，阅读位置由下方高度差补偿保留。
  useLayoutEffect(() => {
    const done = wasFetchingEarlier.current && !fetchingEarlier
    wasFetchingEarlier.current = fetchingEarlier
    if (pendingReveal.current && done) {
      pendingReveal.current = false
      if (hidden > 0) setLimit(Math.max(limit, renderLimit) + 200)
    }
  }, [fetchingEarlier, messages, hidden, renderLimit, limit])
  const reachEarlier = (el: HTMLDivElement) => {
    if (!(hidden > 0 || hasEarlier)) return
    const next = reachEarlierTop(earlierArmed.current, el.scrollTop, el.scrollHeight - el.clientHeight)
    earlierArmed.current = next.armed
    if (next.load) loadOlder()
  }

  const onScroll = () => {
    const el = boxRef.current
    // Removing hidden messages or zero-height hidden tabs also fires a scroll event as the browser clamps scrollTop.
    if (!el || !live || !wasLive.current) return
    if (el.clientHeight === 0 && el.scrollHeight === 0) return
    if (programmaticScroll.current !== null) {
      const expected = programmaticScroll.current
      programmaticScroll.current = null
      if (expected.height === el.scrollHeight && Math.abs(el.scrollTop - expected.top) <= 1) return
    }
    pendingRestoreTop.current = null
    // 锚点跟着手走：补位要用「此刻」的位置和高度。只靠上面那个布局效应记录的话，
    // 纯上滚（没有新消息、不触发重渲染）这段时间里锚点停在很久以前的底部位置，
    // 插进来的更早一页就会按错误的高度差补位，一下弹走。
    const scrolledUp = anchor.current.height > 0 && el.scrollTop < anchor.current.top - 1
    // Resizing the composer or transcript can move the bottom without a user scroll.
    atBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80 || (atBottom.current && !scrolledUp)
    anchor.current = { height: el.scrollHeight, top: el.scrollTop, firstId: visible[0]?.id || '' }
    setShowJump(!atBottom.current)
    if (atBottom.current) { seenCount.current = messages.length; setUnread(0) }
    saveReading()
    reachEarlier(el)
  }

  const jump = () => {
    atBottom.current = true; pendingRestoreTop.current = null; setShowJump(false)
    seenCount.current = messages.length; setUnread(0)
    if (boxRef.current) applyScrollTop(boxRef.current, boxRef.current.scrollHeight)
    saveReading()
  }

  /**
   * 发出去了、但还没出现在转录里的消息。
   *
   * Agent 正忙的时候，消息进的是 TUI 自己的排队区（「Press up to edit queued messages」），
   * 它不在转录文件里——而这一页画的就是转录。于是从用户视角看：打了一句、按了回车、
   * 输入框清空了，然后什么都没有，连自己刚说了什么都翻不到。这里本地留一份，画成
   * 「排队中」的气泡，等它真进转录（下面那个 effect 按原文对账）再撤掉。
   */
  // 存在组件外的模块级表，不是 useState 的初值：手机上切会话会把没在看的那个从 DOM 里摘掉
  //（同一时间只挂一个终端连接），ChatShell 跟着卸载，state 初始化一次就清零了——
  // 于是"切一下会话再切回来，排队中的气泡凭空消失"，其实消息已经发出去、真排在 TUI 队列里，
  // 消失的只是本地这个提示气泡。按会话名存到组件外面，卸载/重挂都读得到同一份。
  const [outbox, setOutboxState] = useState<{ id: number; text: string }[]>(() => readOnly || !showOutbox ? [] : outboxStore.get(name) || [])
  useLayoutEffect(() => {
    const el = boxRef.current
    if (!live) { wasLive.current = false; return }
    // agy 停在顶部（top <= 0）再切回时看最新（贴底）；用户刻意停在中间位置则保留上次浏览处。
    if (!wasLive.current && agent === 'antigravity' && anchor.current.top <= 0) atBottom.current = true
    if (!el || !visible.length) return
    const firstId = visible[0]?.id || ''
    let rafId: number | null = null
    if (atBottom.current) {
      applyScrollTop(el, el.scrollHeight)
      seenCount.current = messages.length
      setUnread(0)
      setShowJump(false)
      if (!wasLive.current && typeof requestAnimationFrame === 'function') {
        rafId = requestAnimationFrame(() => {
          if (boxRef.current && atBottom.current) {
            applyScrollTop(boxRef.current, boxRef.current.scrollHeight)
            anchor.current = { ...anchor.current, height: boxRef.current.scrollHeight, top: boxRef.current.scrollTop }
          }
        })
      }
    } else {
      if (anchor.current.firstId && firstId !== anchor.current.firstId) {
        applyScrollTop(el, anchor.current.top + (el.scrollHeight - anchor.current.height))
        pendingRestoreTop.current = null
      } else if (!wasLive.current) {
        const targetTop = pendingRestoreTop.current ?? anchor.current.top
        applyScrollTop(el, targetTop)
        if (el.clientHeight > 0 && el.scrollHeight >= targetTop + el.clientHeight) {
          pendingRestoreTop.current = null
        } else {
          pendingRestoreTop.current = targetTop
        }
      }
      setShowJump(true)
      setUnread(Math.max(0, messages.length - seenCount.current))
    }
    wasLive.current = true
    anchor.current = { height: el.scrollHeight, top: el.scrollTop, firstId }
    saveReading()
    return () => { if (rafId !== null) cancelAnimationFrame(rafId) }
  }, [messages, outbox.length, pending, visible, live, readingScope])
  const setOutbox = (fn: (q: { id: number; text: string }[]) => { id: number; text: string }[]) => {
    setOutboxState((q) => {
      const next = fn(q)
      if (next.length) outboxStore.set(name, next)
      else outboxStore.delete(name)
      return next
    })
  }
  // 会话名变了（同一个 ChatShell 实例被换绑到另一个会话，理论上不会发生，防御一下）：重新挂载那份
  const lastName = useRef(name)
  useEffect(() => {
    if (readOnly || lastName.current === name) return
    lastName.current = name
    setOutboxState(outboxStore.get(name) || [])
  }, [name, readOnly])
  // 兜底：忙完了就把排队区清空。按原文对账是主路，但转录里的用户消息可能被加工过
  //（命令展开、系统提醒拼进同一条），万一对不上，这条保证气泡不会永远挂着——
  //  Agent 闲下来就说明队列已经消化完了。
  const wasBusy = useRef(busy)
  useEffect(() => {
    if (!readOnly && wasBusy.current && !busy) setOutbox(() => [])
    wasBusy.current = busy
  }, [busy, readOnly])
  useEffect(() => {
    if (readOnly) return
    setOutbox((q) => {
      if (!q.length) return q
      // 不按原文逐字比：实测发出去的和转录里的会差一两个字（开头少一个「你」），
      // 逐字比就对不上，同一句话一条已发、一条「排队中」并排挂着。去掉空白后互相包含就算同一句
      const norm = (v: string) => v.replace(/\s+/g, '')
      const said = messages.filter((m) => m.role === 'user').slice(-8)
        .map((m) => norm(m.blocks.map((b) => b.text || '').join('\n')))
      const same = (x: string) => { const n = norm(x); return said.some((v) => v === n || (n.length >= 4 && (v.includes(n) || (v.length >= 4 && n.includes(v))))) }
      const next = q.filter((x) => !same(x.text))
      return next.length === q.length ? q : next
    })
  }, [messages, readOnly])

  const send = async () => {
    const original = input
    const filePrefix = atPaths(attachedFiles.map((item) => item.path || '').filter(Boolean)).trim()
    const text = [filePrefix, original.trim()].filter(Boolean).join(' ')
    if (!text || sending || blockedReason) return
    setSending(true); setSendErr('')
    try {
      if (onSend) await onSend(text)
      else await api('POST', '/tasks/_/send', { sess: name, msg: text, activity: 'dialogue' })
      onTranscriptRefresh?.()
      if (inputRef.current === original) {
        let unchanged = true
        try { unchanged = (localStorage.getItem(draftKey) || '') === original } catch { /* Keep sending without storage. */ }
        if (unchanged) setInput('')
      }
      setAttachedFiles([])
      atBottom.current = true
      if (showOutbox) setOutbox((q) => [...q, { id: q.length ? q[q.length - 1].id + 1 : 1, text }])
    }
    catch (e: any) { if (e?.message) setSendErr(e.message) }
    finally { setSending(false) }
  }

  /**
   * 中断生成，两级。
   *
   * 第一下发 Esc——Claude / Codex 都按它打断当前回合，也是最温和的一档（TUI 回到输入行，
   * 上下文还在）。但 Esc 只是「一个按键」：agent 卡在工具里的时候（跑了十分钟的 bash、
   * 等不到响应的请求），底下那个子进程根本没收到信号，按钮看着按下去了、agent 照跑——
   * 这就是「终止键不生效」。
   *
   * 所以 Esc 发过之后按钮就改口成 Ctrl+C（`.force`，红），再点一下把 ^C 打进 pty：
   * 走的是终端真正的中断路径（SIGINT / TUI 的强制打断），停得下 Esc 停不下的东西。
   *
   * 发完 ^C 锁 2.5 秒：Claude Code 里短时间内连按两次 Ctrl+C 是「退出整个 TUI」，
   * 手快点两下就不是中断而是把 agent 关了。
   */
  const [forceStop, setForceStop] = useState(false)
  const [stopCooling, setStopCooling] = useState(false)
  const coolTimer = useRef<ReturnType<typeof setTimeout>>()
  useEffect(() => () => clearTimeout(coolTimer.current), [])
  // 停下来了就把这枚钮收回「Esc」那一档，下一轮生成重新从温和的开始
  useEffect(() => { if (!busy) { setForceStop(false); setStopCooling(false); clearTimeout(coolTimer.current) } }, [busy])

  const sendKeys = (keys: string[]) =>
    api('POST', `/sessions/${encodeURIComponent(name)}/keys`, { keys }).catch((e: any) => setSendErr(e.message))

  const stop = () => {
    if (stopCooling) return
    if (onCommand) {
      setStopCooling(true)
      void onCommand('/stop').catch((error: Error) => setSendErr(error.message))
      coolTimer.current = setTimeout(() => setStopCooling(false), 2500)
      return
    }
    if (!forceStop) { sendKeys(['Escape']); setForceStop(true); return }
    sendKeys(['C-c'])
    setStopCooling(true)
    coolTimer.current = setTimeout(() => setStopCooling(false), 2500)
  }

  const effort = status?.effort || 'default', effortLabel = t('composer.effort.' + effort)
  const effortText = effortLabel.startsWith('composer.effort.') ? effort : effortLabel
  const errMsg = sendErr || error
  // 工具行里的路径要能点开：用 context 送到最里层，不然要一路穿过工具注册表
  const actions = useMemo(() => ({ openFile: onOpenFile, tasks }), [onOpenFile, tasks])
  const hasStatus = !!(status && (status.tasks || status.quota != null || status.elapsed != null || status.branch))

  // 状态条上每一格自己那件事：这里有会话名（能注入按键、能发消息），再往上传反而绕。
  // 发一条斜杠命令给 agent（/model /compact /review /goal /approvals）：
  // TUI 自己弹选择框，PromptPanel 在页面里接住。状态条和「+」面板共用这一份。
  const sendCommand = (cmd: string) => { (onCommand ? onCommand(cmd) : api('POST', '/tasks/_/send', { sess: name, msg: cmd })).then(() => onTranscriptRefresh?.()).catch((error: Error) => setSendErr(error.message)) }

  const statusActions: StatusActions = useMemo(() => ({
    onOpenGit,
    onCompact: () => sendCommand('/compact'),
    onPickModel: () => sendCommand('/model'),
  }), [name, onOpenGit, onCommand, onTranscriptRefresh])

  // 「+」面板要用的两件事：Shift+Tab 换权限模式，以及上传（走隐藏的 file input）。
  // 换模型 / 压缩上下文与状态条同一份实现（statusActions），面板只是换一种问法。
  // Shift+Tab 对应按键名 BTab；Claude Code 与 Codex 都用它轮换模式（codex 自己的提示
  // 就写着 "shift+tab to cycle"），所以这一条不分端。
  const cycleMode = () => { api('POST', `/sessions/${encodeURIComponent(name)}/keys`, { keys: ['BTab'] }).catch(() => {}) }

  return (
    <ChatActionsProvider value={actions}>
    <div className="session-chat-shell" style={{ display: 'flex', height: '100%', background: 'var(--bg-base)' }}>
      <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', position: 'relative' }}
        onDragEnter={(e) => { e.preventDefault() }}
        onDragOver={(e) => {
          e.preventDefault()
          e.stopPropagation() // 对话区自己接住,别冒泡到 FileWorkspace 分栏层(否则会显示「分栏」提示并抢走 drop)
          if (readOnly) return
          const types = Array.from(e.dataTransfer.types || [])
          const isPath = types.includes('application/x-ttmux-path')
          e.dataTransfer.dropEffect = 'copy'
          setDropMode(types.includes(SESSION_MIME) ? 'session' : isPath ? 'path' : 'upload')
          if (!dragOver) setDragOver(true)
        }}
        onDragLeave={(e) => { if (!e.currentTarget.contains(e.relatedTarget as Node)) setDragOver(false) }}
        onDrop={(e) => {
          e.preventDefault(); e.stopPropagation(); setDragOver(false) // 阻断冒泡:否则分栏层还会再把文件当「开文件」打开一次
          // 会话拖进来 = 告诉这个会话怎么跟对面说话（21 设计）。**必须排在下面那条前面**：
          // 这个处理器无条件接住一切，而 text/plain 一有值就会被当成路径插成 @引用——
          // 于是拖会话进来只会得到一个莫名其妙的 @xxx
          if (readOnly) return
          const drag = readDrag(e.dataTransfer)
          if (drag) { void introduce(drag); return }
          const p = e.dataTransfer.getData('application/x-ttmux-path') || e.dataTransfer.getData('text/plain')
          if (p && !e.dataTransfer.files?.length) { insertPath(p); return } // 从文件侧栏拖来的：插入 @路径
          if (e.dataTransfer?.files?.length) doUpload(e.dataTransfer.files) // 从系统拖来的：上传
        }}>
        {dragOver && (
          <div style={{ position: 'absolute', inset: 0, zIndex: 30, pointerEvents: 'none', display: 'flex', alignItems: 'center', justifyContent: 'center', gap: 'var(--sp-2)', background: 'rgba(0,0,0,0.45)', border: `2px dashed ${accent}`, borderRadius: 'var(--r-card)', color: accent, fontSize: 'var(--fs-lg)', fontWeight: 600 }}>
            {dropMode === 'session' ? <TerminalIcon size={16} /> : dropMode === 'path' ? <FileTextIcon size={16} /> : <PaperclipIcon size={16} />}
            {dropMode === 'session' ? t('pair.dropHint') : dropMode === 'path' ? t('chat.dropInsertPath') : t('chat.dropUpload')}
          </div>
        )}
        <div style={{ position: 'relative', flex: 1, minHeight: 0, display: 'flex' }}>
          <div ref={boxRef} onScroll={onScroll} style={{ flex: 1, minHeight: 0, overflowY: 'auto', overflowAnchor: 'none', overscrollBehavior: 'contain', WebkitOverflowScrolling: 'touch', padding: 'var(--sp-2) var(--sp-4)' }}>
            <div className="conversation-transcript" ref={transcriptRef}>
            {messages.length === 0 && (emptyHint || !pending) && <div className="conversation-transcript-empty">{emptyHint || t('chat.loadingTranscript')}</div>}
            {(hidden > 0 || hasEarlier) && (
              <div style={{ textAlign: 'center', margin: '2px 0 8px' }}>
                {/* 先放本地渲染窗口(手里已有的)，手里这些都放完了再回后端要更早的 */}
                <button type="button" className="tt-act" disabled={fetchingEarlier} onClick={loadOlder}>
                  <ArrowUp size={12} />{fetchingEarlier ? t('agent.pagination.loading') : hidden > 0 ? t('chat.loadEarlier', { count: hidden }) : t('chat.loadEarlierMore')}
                </button>
              </div>
            )}
            {live && (items
              ? items.map((it, i) => (it.kind === 'run'
                ? <ToolRun key={it.run.key} run={it.run} isLast={i === items.length - 1} />
                : renderMessage(it.msg, it.index)))
              : visible.map(renderMessage))}
            {/* 实时回显自带「正在生成」那颗脉冲点，扒不到东西时才退回省略号气泡——
                两个都画等于同一件事说两遍（见截图里那块重复） */}
            {outbox.map((q) => (
              <div key={q.id} className="cc-msg cc-queued" style={{ display: 'flex', justifyContent: 'flex-start', margin: 'var(--sp-1) 0' }}>
                <div style={{ maxWidth: '86%', display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: 'var(--sp-1)' }}>
                  <div style={{ background: accent, borderRadius: 'var(--r-card)', padding: 'var(--sp-2) var(--sp-3)', color: '#fff', opacity: .55, whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>{q.text}</div>
                  <span style={{ fontSize: 'var(--fs-micro)', color: 'var(--text-dimmer)' }}>{t('chat.queued')}</span>
                </div>
              </div>
            ))}
            {live && (busy && liveOutput ? <LiveTail key={mainTurnId} name={name} sessionIdentity={sessionIdentity} accent={accent} idle={pending} lastUser={lastUserText} /> : pending)}
            {afterTranscript}
            </div>
          </div>
          {/* 「回到底部」已并进下方状态条（带未读数）；状态条一个字段都没有时（刚进页面、
              转录还没扫出状态）才退回这颗悬浮钮，免得离底了没处点。 */}
          {showJump && !hasStatus && (readOnly || !unread) && (
            <button type="button" onClick={jump} aria-label={t('chat.jumpToBottom')} title={t('chat.jumpToBottom')}
              style={{ position: 'absolute', right: 14, bottom: 12, width: 34, height: 34, borderRadius: '50%', border: '1px solid var(--border)', background: 'var(--bg-container)', color: accent, cursor: 'pointer', boxShadow: 'var(--card-hover-shadow)', display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
              <ArrowToBottom size={16} />
            </button>
          )}
        </div>
        {/* 交互式选择框（权限确认/选项菜单）：检测到才显示，可点选 */}
        {!readOnly && showPromptPanel && <PromptPanel name={name} sessionIdentity={sessionIdentity} accent={accent} enabled={live} />}
        {blockedReason && <p className="conversation-send-blocked" role="status">{blockedReason}</p>}
        {notices}
        {errMsg && !blockedReason && !notices && <div style={{ color: '#f85149', fontSize: 12, padding: '2px 12px' }}>{errMsg}</div>}
        {!readOnly && <div className="conversation-composer-dock">
          <input ref={fileRef} type="file" multiple style={{ display: 'none' }} onChange={event => { const files = Array.from(event.target.files || []); event.target.value = ''; if (files.length) void doUpload(files) }} />
          <ConversationComposer value={input} onChange={setInput} label={placeholder} placeholder={placeholder} disabled={composerDisabled} onPaste={onPaste}
            hasAttachments={attachedFiles.length > 0}
            attachments={attachedFiles.length > 0 ? (
              <div className="conversation-composer-attachments" role="list" aria-label={t('agent.composer.addFiles')}>
                {attachedFiles.map((item) => (
                  <span key={item.id} className="conversation-composer-chip" role="listitem">
                    {item.isImage && item.path ? (
                      <img className="conversation-composer-chip-thumb" src={nodeApi(`/file/raw?path=${encodeURIComponent(item.path)}`)} alt={item.name} />
                    ) : (
                      <FileTextIcon size={14} />
                    )}
                    <span className="conversation-composer-chip-name" title={item.path || item.name}>{item.name}</span>
                    <button
                      type="button"
                      className="conversation-composer-chip-remove"
                      aria-label={t('agent.composer.removeFile', { name: item.name })}
                      onMouseDown={noBlur}
                      onClick={() => setAttachedFiles((prev) => prev.filter((f) => f.id !== item.id))}
                    >
                      <CloseIcon size={12} />
                    </button>
                  </span>
                ))}
              </div>
            ) : undefined}
            header={(hasStatus || unread > 0) && <StatusBar hideModel status={status || {}} accent={accent} unread={unread} onJump={jump} actions={statusActions} />}
            send={{ label: sendLabel || t('common.send'), disabled: composerDisabled || sending || (!input.trim() && attachedFiles.length === 0) || Boolean(blockedReason), pending: sending, onClick: send }}
            stop={busy ? { label: t(onStop ? 'chat.stop' : forceStop ? 'chat.forceStop' : 'chat.stop'), disabled: onStop ? stopDisabled : stopCooling, force: onStop ? false : forceStop, onClick: onStop || stop } : undefined}
            leading={composerLeading ? composerLeading({ pickFiles: () => fileRef.current?.click() }) : <ComposerPlus name={name} agent={agent} status={status} uploading={uploading} onMouseDown={noBlur} onFiles={() => fileRef.current?.click()} onCycleMode={cycleMode} onCommand={sendCommand} onOpenGit={onOpenGit} />}
            settings={composerSettings !== undefined ? composerSettings : (agent && <><button type="button" className="tt-pill conversation-model" aria-label={t('chat.modelPick')} onClick={() => sendCommand('/model')}><span>{modelTitle || t('chat.model')}</span><ChevronDown size={14} /></button>{(agent === 'codex' || agent === 'claude' || status?.effort) && <button type="button" className="tt-pill conversation-thinking" aria-label={t('agent.reasoning.picker', { effort: effortText })} onClick={() => sendCommand(agent === 'claude' ? '/effort' : '/model')}><span>{effortText}</span></button>}</>)}
            voice={<VoiceInput inline scope={name + ':' + currentNodeId()} hotkey={live} disabled={!live || composerDisabled} accent={accent} onResult={appendText} />} />
        </div>}
      </div>
    </div>
    </ChatActionsProvider>
  )
}
