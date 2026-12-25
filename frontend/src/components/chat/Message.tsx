// 一条消息的渲染。Claude 与 Codex 共用这一份——此前两边各写一份近乎重复的气泡，
// 结果同一个「思考」在两页长得不一样。差异收敛成一个 side 参数（强调色 + 思考/推理的叫法）。
//
// 排版要点：助手消息按「正文段 / 工具段」分开——正文进气泡，**工具段平铺全宽不套气泡**。
// 工具本来就不是「说的话」，塞进气泡里等于给每次 Read 描一道框，一屏十几次就全是框。
import { memo, useContext, useEffect, useRef, useState, type ReactNode, type ComponentProps } from 'react'
import Markdown from '../markdown/Markdown'
import { RestrictedMarkdown } from '../markdown/markdown-resource-policy'
import { Collapsible, copyText, localizeSentinels } from './blocks'
import { Timestamp } from '../Timestamp'
import { useI18n } from '../../i18n'
import type { Block, Msg } from './types'
import { LooseResult, ToolView } from './tool-render'
import { CheckIcon, CopyIcon, FileTextIcon, TerminalIcon } from '../../icons'
import { useChatActions } from './actions'
import { splitAtPaths } from '../../agent-paths'
import { isClaudeLocalRecord } from './claude-local-records'
import { noticePrefixOf } from '../shell/session-drop'
import { IMG_EXT } from '../files/file-format'
import { MentionedImage } from './MentionedImage'
import './conversation.css'

export const CODEX_ACCENT = 'var(--accent)'

export type Side = 'claude' | 'codex' | 'opencode' | 'pi' | 'native' | 'antigravity' | 'mcode'
type ResolveHref = ComponentProps<typeof Markdown>['resolveHref']

// 后端对 redacted_thinking 只能给个占位；文案在前端出，后端不写死中文（见 internal/api/claude.go）
const REDACTED_THINKING = '[redacted_thinking]'

const isToolBlock = (b: Block) => b.kind === 'tool_use' || b.kind === 'tool_result'

// 把连续的同类块并成段：正文段进气泡，工具段平铺。
function segments(blocks: Block[]): { tool: boolean; blocks: Block[] }[] {
  const out: { tool: boolean; blocks: Block[] }[] = []
  for (const b of blocks) {
    const tool = isToolBlock(b)
    const last = out[out.length - 1]
    if (last && last.tool === tool) last.blocks.push(b)
    else out.push({ tool, blocks: [b] })
  }
  return out
}

function messageText(m: Msg): string {
  return m.blocks.map((b) => (b.kind === 'tool_use' ? b.input || '' : b.text || '')).filter(Boolean).join('\n\n')
}

// 消息尾巴：时间 + 统一 SVG 图标钮。工具段不给尾巴——那不是「谁说的话」。
function Footer({ m, actions, onCopy }: { m: Msg; actions?: ReactNode; onCopy?: () => Promise<boolean> | boolean }) {
  const { t } = useI18n()
  const [copied, setCopied] = useState(false)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current) }, [])
  const handleCopy = async () => {
    const ok = onCopy ? await onCopy() : await copyText(messageText(m))
    if (!ok) return
    setCopied(true)
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => setCopied(false), 1500)
  }
  const copyLabel = copied ? t('common.copied') : t('common.copy')
  return (
    <span className="conversation-message-footer" style={{ display: 'inline-flex', alignSelf: 'flex-start', alignItems: 'center', gap: 'var(--sp-2)', fontSize: 'var(--fs-meta)', color: 'var(--text-dimmer)', padding: '0 var(--sp-1)' }}>
      {m.ts && <Timestamp value={m.ts} />}
      <button type="button" className={'cc-msg-copy conversation-copy-icon' + (copied ? ' is-copied' : '')} aria-label={copyLabel} title={copyLabel} onClick={() => { void handleCopy() }}>{copied ? <CheckIcon size={15} /> : <CopyIcon size={15} />}</button>{actions}
    </span>
  )
}

function Prose({ blocks, accent, side, resolveHref, allowImages }: { allowImages?: boolean; blocks: Block[]; accent: string; side: Side; resolveHref?: ResolveHref }) {
  const { t } = useI18n()
  const thinkLabel = side === 'claude' ? t('chat.thinking') : t('chat.reasoning')
  return (
    <>
      {blocks.map((b, i) => {
        if (b.kind === 'thinking') {
          const text = b.text === REDACTED_THINKING ? t('chat.thinkingRedacted') : localizeSentinels(b.text || '', t)
          return <Collapsible key={i} label={thinkLabel} text={text} color="var(--text-dim)" />
        }
        return <Markdown key={i} accent={accent} resolveHref={resolveHref} allowImages={allowImages}>{localizeSentinels(b.text || '', t)}</Markdown>
      })}
    </>
  )
}

// 用户气泡：左侧实心块。命令小标、命令回显、系统提醒都挪到气泡外，
// 免得白字压在实心底色上再套一层折叠框。
const isImagePath = (p: string) => IMG_EXT.includes((p.split('.').pop() || '').toLowerCase())

/**
 * 正文里被 @ 引用的图片就地换成缩略图卡片，其余文字照常走 Markdown。
 *
 * 就地替换而不是「正文照旧、图片另起一排」：路径常常嵌在句子里（「看看 @/tmp/a.png
 * 这个问题」），把它抽到底下，句子就断在半空；而留在原地又等于把同一件事说两遍。
 */
function MentionedFileChip({ path, onAccent }: { path: string; onAccent?: boolean }) {
  const { openFile } = useChatActions()
  const name = path.split('/').filter(Boolean).pop() || path
  const shown = name.length > 36 ? `${name.slice(0, 22)}…${name.slice(-11)}` : name
  return (
    <button
      type="button"
      className={`tt-atfile${onAccent ? ' on-accent' : ''}`}
      title={path}
      onClick={() => openFile?.(path)}
    >
      <FileTextIcon size={13} />
      <span>{shown}</span>
    </button>
  )
}

function BodyWithImages({ text, accent, allowImages = true }: { text: string; accent: string; allowImages?: boolean }) {
  const restricted = useContext(RestrictedMarkdown)
  const onAccent = accent === '#fff' || accent === 'var(--on-accent)'
  if (!allowImages || restricted) return <Markdown accent={accent} allowImages={false}>{text}</Markdown>
  const segs = splitAtPaths(text, (path, structured) => structured || isImagePath(path))
  if (segs.length === 1 && segs[0].kind === 'text') return <Markdown accent={accent}>{text}</Markdown>
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 'var(--sp-1)', alignItems: 'flex-start' }}>
      {segs.map((sg, i) => (sg.kind === 'path'
        ? (isImagePath(sg.path)
          ? <MentionedImage key={i} path={sg.path} onAccent={onAccent} />
          : <MentionedFileChip key={i} path={sg.path} onAccent={onAccent} />)
        : <Markdown key={i} accent={accent}>{sg.text}</Markdown>))}
    </div>
  )
}

/** 整条消息就是 Roami 的注入：第一个文本块以标记开头（改名前的 `[Roam]` 也认） */
function isRoamNotice(m: Msg): boolean {
  const first = m.blocks.find((b) => b.kind === 'text')
  return noticePrefixOf(first?.text) !== null
}

function RoamNotice({ m }: { m: Msg }) {
  const { t } = useI18n()
  const text = m.blocks.filter((b) => b.kind === 'text').map((b) => b.text || '').join('\n')
  const prefix = noticePrefixOf(text) || ''
  // 默认收起：它是给 Agent 看的上下文，人只要知道「这儿发生过一次注入」就够了
  return (
    <div className="cc-msg" data-msg-id={m.id} style={{ margin: 'var(--sp-1) 0' }}>
      <Collapsible label={t('chat.roamNotice')} text={prefix ? text.replace(prefix, '') : text} color="var(--text-dimmer)" />
    </div>
  )
}

function UserMessage({ m, accent, allowImages, footerActions, onCopy }: { m: Msg; accent: string; allowImages?: boolean; footerActions?: ReactNode; onCopy?: () => Promise<boolean> | boolean }) {
  return <div className="cc-msg" data-msg-id={m.id} style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', margin: 'var(--sp-1) 0', gap: 'var(--sp-1)' }}>
    <div className="conversation-user-bubble">
      {m.blocks.map((block, index) => block.text && (/<!--|<\/?[a-z][^>]*>/i.test(block.text) ?
        <span className="conversation-literal-text" key={index}>{block.text}</span> :
        <BodyWithImages key={index} text={block.text} accent="var(--on-accent)" allowImages={allowImages} />))}
    </div>
    <Footer m={m} actions={footerActions} onCopy={onCopy} />
  </div>
}

function ClaudeLocalRecord({ m }: { m: Msg }) {
  const { t } = useI18n()
  const raw = messageText(m)
  const command = m.source === 'claude_local_command' ? /<command-name>(\/[\w-]+)<\/command-name>|^\s*(\/[\w-]+)/.exec(raw) : null
  const label = m.source === 'claude_local_command' ? t('chat.localCommand') :
    m.source === 'claude_local_output' ? t('chat.commandOutput') : t('chat.localNotice')
  const entries = [m, ...(m.localRelated || [])]
  return <details className="conversation-local-record" data-msg-id={m.id}>
    <summary><TerminalIcon size={14} />{command && <code>{command[1] || command[2]}</code>}{label}{m.ts && <Timestamp value={m.ts} />}</summary>
    {entries.map((entry, index) => <pre key={entry.id || index}>{messageText(entry)}</pre>)}
  </details>
}

export const ChatMessage = memo(function ChatMessage({ m, results, side, resolveHref, footerActions, onCopy, allowImages }: { allowImages?: boolean; m: Msg; results: Record<string, Block>; side: Side; resolveHref?: ResolveHref; footerActions?: ReactNode; onCopy?: () => Promise<boolean> | boolean }) {
  const accent = 'var(--accent)'

  // Roam 自己塞进去的那段话（如「旁边还有一个会话」的介绍词）：它是经
  // SendPromptSubmit 投进输入框并回车的，转录里就记成一个 user turn——可它不是
  // 你说的话，画成用户气泡会把对话搅浑。收成一条可展开的通知。
  if (side === 'claude' && isClaudeLocalRecord(m)) return <ClaudeLocalRecord m={m} />
  if (m.role === 'user' && isRoamNotice(m)) return <RoamNotice m={m} />
  if (m.role === 'user') return <UserMessage m={m} accent={accent} allowImages={allowImages} footerActions={footerActions} onCopy={onCopy} />

  const segs = segments(m.blocks)
  const hasProse = segs.some((sg) => !sg.tool)
  return (
    <div className="cc-msg" data-msg-id={m.id} data-side={side} style={{ display: 'flex', flexDirection: 'column', alignItems: 'stretch', margin: 'var(--sp-1) 0', gap: 'var(--sp-1)' }}>
      {segs.map((sg, i) => (sg.tool ? (
        <div key={i} style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
          {sg.blocks.map((b, j): ReactNode => (
            b.kind === 'tool_use'
              ? <ToolView key={j} block={b} result={b.id ? results[b.id] : undefined} />
              : <LooseResult key={j} block={b} />
          ))}
        </div>
      ) : (
        <div key={i} className="conversation-message-prose">
          <Prose blocks={sg.blocks} accent={accent} side={side} resolveHref={resolveHref} allowImages={allowImages} />
        </div>
      )))}
      {hasProse && <Footer m={m} actions={footerActions} onCopy={onCopy} />}
    </div>
  )
})
