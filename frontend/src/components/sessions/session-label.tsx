// 会话展示名的全局小表。
//
// 会话名 = 会话 id（2026-0728-1808-0000）：不可变、不重名、无前缀歧义
// 匹配的歧义，所以 API/WS/URL 一律用它当 handle。但 id 不是给人读的，界面统一
// 显示「名字（id）」——名字就是这里存的展示名。
//
// 用一张模块级小表 + useSyncExternalStore 而不是层层传 props：终端标签、页头、
// 文件区、对话页都要显示名字，它们分散在各处，但数据源只有会话列表那一份轮询。
import { useSyncExternalStore } from 'react'
import { agentName } from '../../agent-kind'
import { currentLocale, subscribeLocale, translate } from '../../i18n/locale-store'
import { useSessionProject } from './session-project'
import { nativeSessionId } from './session-record'

const SYSTEM_SESSION_TITLES = new Set([
  'swarm.session.restore',
  'swarm.session.rebuild',
  'swarm.session.prepare',
  'execution.session.managed',
])

const RESTORE_PROMPT_RE = /restore this conversation.*readiness/i
const REBUILD_PROMPT_RE = /replacement persistent session.*readiness/i
const PREPARE_PROMPT_RE = /confirm readiness with ready|reply(?:ing)? with(?: exactly)? (?:roami_)?ready|prepare this persistent session/i
const SYSTEM_PROMPT_RE = /^(?:continue the bound conversation\.|roami delegated task \[|\{)/i
const TASK_HEADING_RE = /^#\s*(?:任务|task)\s*[:：]\s*(.*)$/i

export type SessionLabelMeta = {
  createdBy?: string
  agent?: string
  name?: string
  nativeSessionId?: string
}

let labels: Record<string, string> = {}
let metaByName: Record<string, SessionLabelMeta> = {}
let managedLabels: Record<string, string> = {}
let labelRevision = 0
const listeners = new Set<() => void>()

function emit() {
  labelRevision += 1
  listeners.forEach((fn) => fn())
}

function isSyntheticLabel(raw?: string | null, name?: string): boolean {
  if (!raw) return true
  const trimmed = raw.trim()
  if (!trimmed || (name && trimmed === name)) return true
  return (
    SYSTEM_SESSION_TITLES.has(trimmed) ||
    RESTORE_PROMPT_RE.test(trimmed) ||
    REBUILD_PROMPT_RE.test(trimmed) ||
    PREPARE_PROMPT_RE.test(trimmed) ||
    SYSTEM_PROMPT_RE.test(trimmed) ||
    TASK_HEADING_RE.test(trimmed)
  )
}

export function formatSessionLabel(raw?: string | null, meta?: SessionLabelMeta): string {
  const name = meta?.name
  const semantic = name ? managedLabels[name] : undefined
  if (semantic && isSyntheticLabel(raw, name)) return semantic
  const trimmed = (raw || '').trim()
  if (!trimmed) {
    if (meta?.createdBy === 'agent-execution') {
      return meta.agent
        ? translate('execution.session.managedBy', { name: agentName(meta.agent) })
        : translate('execution.session.managed')
    }
    return ''
  }
  if (SYSTEM_SESSION_TITLES.has(trimmed)) return translate(trimmed)
  if (RESTORE_PROMPT_RE.test(trimmed)) return translate('swarm.session.restore')
  if (REBUILD_PROMPT_RE.test(trimmed)) return translate('swarm.session.rebuild')
  if (PREPARE_PROMPT_RE.test(trimmed)) return translate('swarm.session.prepare')
  if (SYSTEM_PROMPT_RE.test(trimmed)) {
    return meta?.agent
      ? translate('execution.session.managedBy', { name: agentName(meta.agent) })
      : translate('execution.session.managed')
  }
  const heading = trimmed.match(TASK_HEADING_RE)
  if (heading) {
    const rest = heading[1].split('\n')[0].trim()
    if (rest) return rest
  }
  if (name && trimmed === name && meta?.createdBy === 'agent-execution') {
    return meta.agent
      ? translate('execution.session.managedBy', { name: agentName(meta.agent) })
      : translate('execution.session.managed')
  }
  return trimmed
}

/** 用最新的会话列表刷新展示名表（{会话名: 展示名}）。内容没变就不触发重渲染。 */
export function setSessionLabels(next: Record<string, string>, nextMeta?: Record<string, SessionLabelMeta>) {
  const keys = Object.keys(next)
  const labelsSame = keys.length === Object.keys(labels).length && keys.every((k) => labels[k] === next[k])
  const metaKeys = nextMeta ? Object.keys(nextMeta) : []
  const metaSame = !nextMeta
    ? true
    : metaKeys.length === Object.keys(metaByName).length && metaKeys.every((k) => {
      const a = metaByName[k], b = nextMeta[k]
      return a?.createdBy === b?.createdBy && a?.agent === b?.agent && a?.name === b?.name && a?.nativeSessionId === b?.nativeSessionId
    })
  if (labelsSame && metaSame) return
  labels = next
  if (nextMeta) metaByName = nextMeta
  emit()
}

/** 用团队目录补充受管会话（Main / 成员）的语义角色名。 */
export function setManagedSessionLabels(next: Record<string, string>) {
  const keys = Object.keys(next)
  if (keys.length === Object.keys(managedLabels).length && keys.every((k) => managedLabels[k] === next[k])) return
  managedLabels = next
  emit()
}

/** 就地改一个会话的展示名（改名后立刻生效，不等下一轮列表轮询）。 */
export function updateSessionLabel(name: string, label: string) {
  if (!name || labels[name] === label) return
  labels = { ...labels, [name]: label }
  emit()
}

/** 会话的展示名；没登记过就退回会话名本身。 */
export function sessionLabel(name?: string | null): string {
  if (!name) return ''
  const meta = metaByName[name] ? { ...metaByName[name], name } : { name }
  return formatSessionLabel(labels[name], meta) || name
}

/** 展示口径「名字（id）」的纯文本形式（document.title、tooltip、确认框文案用）。 */
export function sessionDisplay(name?: string | null): string {
  if (!name) return ''
  const label = sessionLabel(name)
  return label === name ? name : `${label}（${name}）`
}

function subscribe(fn: () => void) {
  listeners.add(fn)
  const unsubscribeLocale = subscribeLocale(fn)
  return () => {
    listeners.delete(fn)
    unsubscribeLocale()
  }
}

/** 解析外部会话绑定的内置智能体运行时 ID（仅用于视图装饰边界）。 */
export function sessionNativeId(name?: string | null): string | null {
  if (!name) return null
  return nativeSessionId(name) || metaByName[name]?.nativeSessionId || null
}

export function useSessionNativeId(name?: string | null): string | null {
  return useSyncExternalStore(subscribe, () => sessionNativeId(name), () => sessionNativeId(name))
}

export function useSessionLabel(name?: string | null): string {
  return useSyncExternalStore(subscribe, () => sessionLabel(name), () => sessionLabel(name))
}

export function useSessionLabelRevision(): string {
  const snapshot = () => `${labelRevision}:${currentLocale()}`
  return useSyncExternalStore(subscribe, snapshot, snapshot)
}

/**
 * 标签用的会话名，**中间省略**（14 §7.1）。
 *
 * 末尾省略在这里是错的：会话名往往共享前缀（`feat/mobile-shell-v2` /
 * `feat/mobile-shell-v3`、同项目下一串同名任务），末尾省略之后几个标签长得一模一样。
 * 尾巴留 6 个字符就够把它们区分开。
 *
 * 不用 JS 量宽度：拆成「头（可收缩 + ellipsis）＋尾（不收缩）」两段，
 * 省略号出现的位置由 CSS 决定，随标签宽度自适应。
 */
export function TabName({ name, project = true }: { name: string; project?: boolean }) {
  const label = useSessionLabel(name)
  const proj = useSessionProject(project ? name : null)
  const tail = label.length > 10 ? label.slice(-6) : ''
  return (
    <span className="tt-name">
      {/* 项目前缀先被截：窄标签下"哪个会话"比"哪个项目"更要紧（13 §5 / 14 §6.3.2） */}
      {proj && <span className="pj">{proj.name} ·</span>}
      <span className="h">{tail ? label.slice(0, -6) : label}</span>
      {tail && <span className="tl">{tail}</span>}
    </span>
  )
}

/** 会话标题：名字为主，id 跟在后面弱化显示（名字缺失时只显示 id）。 */
export function SessionTitle({ name, showId = true, style }: { name: string; showId?: boolean; style?: React.CSSProperties }) {
  const label = useSessionLabel(name)
  return (
    <span style={style}>
      {label}
      {showId && label !== name && (
        <span style={{ opacity: 0.5, fontSize: 'var(--fs-meta)', marginLeft: 4, fontWeight: 400 }}>({name})</span>
      )}
    </span>
  )
}
