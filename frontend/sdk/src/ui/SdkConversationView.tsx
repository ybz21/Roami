import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { AgentModelOption, SkillInput, TranscriptBlock } from '../client'
import type { ChatTimelineItem } from '../react'
import {
  ArchiveIcon,
  ArrowUpIcon,
  BotIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  EditIcon,
  FileIcon,
  MicIcon,
  PaperclipIcon,
  PlusIcon,
  SearchIcon,
  StopIcon,
  TerminalIcon,
} from './icons'

export type EffortLevel = 'default' | 'low' | 'medium' | 'high'

export interface SdkConversationViewProps {
  messages: ChatTimelineItem[]
  awaitingReply: boolean
  busy: boolean
  agent?: string
  agentDisplayName: string
  model?: string
  defaultModel?: string
  availableModels?: AgentModelOption[]
  modelSwitchMode?: 'slash_command' | 'restart'
  effort?: EffortLevel
  sessionTitle?: string
  workdir?: string
  draft: string
  onDraftChange: (next: string) => void
  onSend: () => void
  onInterrupt: () => void
  onChangeModel?: (model: string) => void
  onChangeEffort?: (effort: EffortLevel) => void
  onCommand?: (command: string) => void
  onFilePick: (files: FileList | null) => void
  onVoiceToggle: () => void
  onOpenFile?: (path: string) => void
  onSwitchToTerminal?: () => void
  onInsertSkill?: (name: string) => void
  enabledSkills: SkillInput[]
  tailLines: string[]
  tailRunning: boolean
  showLiveTail: boolean
  onToggleLiveTail: () => void
  allowFileUpload: boolean
  allowVoiceInput: boolean
  allowTerminal: boolean
  recording: boolean
  transcribing: boolean
  voiceNote: string | null
  zh: boolean
  messagesEndRef: React.RefObject<HTMLDivElement>
}

const AGENT_MODEL_PRESETS: Record<string, string[]> = {
  claude: ['claude-sonnet-4-6', 'claude-opus-4-6', 'claude-haiku-4-5'],
  codex: ['gpt-5.4', 'gpt-5.3-codex', 'o3'],
  mcode: ['MiniMax-M2.5', 'MiniMax-Text-01'],
  opencode: ['claude-sonnet-4-6', 'gpt-5.4'],
  pi: ['claude-sonnet-4-6', 'gpt-5.4'],
  antigravity: ['gemini-2.5-pro', 'claude-sonnet-4-6'],
  roami: ['auto'],
}

function effortDisplay(effort: EffortLevel, zh: boolean): string {
  if (effort === 'low') return zh ? '低' : 'Low'
  if (effort === 'medium') return zh ? '中' : 'Medium'
  if (effort === 'high') return zh ? '高' : 'High'
  return zh ? '默认' : 'Default'
}

interface ToolInputParsed {
  command?: string
  description?: string
  file_path?: string
  path?: string
  pattern?: string
  skill?: string
  query?: string
  [key: string]: unknown
}

function parseToolInput(raw?: string): ToolInputParsed {
  if (!raw) return {}
  try {
    const parsed = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? (parsed as ToolInputParsed) : {}
  } catch {
    return {}
  }
}

function shortenPath(p: string, workdir?: string): string {
  if (!p) return ''
  if (workdir && p.startsWith(workdir + '/')) {
    return p.slice(workdir.length + 1)
  }
  return p
}

function lineCountLabel(text: string | undefined, zh: boolean): string {
  if (!text) return ''
  const count = text.split('\n').length
  if (count <= 0) return ''
  return zh ? `${count} 行` : `${count} lines`
}

function formatClock(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false })
}

/** Lightweight safe Markdown renderer for assistant prose (code fences, headings, bold, inline code, lists). */
function renderMarkdown(text: string): ReactNode {
  const parts = text.split(/(```[\s\S]*?```)/g)
  return parts.map((segment, idx) => {
    if (segment.startsWith('```') && segment.endsWith('```')) {
      const body = segment.slice(3, -3)
      const nl = body.indexOf('\n')
      const lang = nl >= 0 ? body.slice(0, nl).trim() : ''
      const code = nl >= 0 ? body.slice(nl + 1) : body
      return (
        <div key={idx} className="roami-sdk-md-code">
          {lang && <div className="roami-sdk-md-lang">{lang}</div>}
          <pre>
            <code>{code}</code>
          </pre>
        </div>
      )
    }
    const lines = segment.split('\n')
    return (
      <div key={idx} className="roami-sdk-md-block">
        {lines.map((line, li) => {
          const trimmed = line.trim()
          if (!trimmed) return <div key={li} className="roami-sdk-md-gap" />
          if (trimmed.startsWith('### ')) {
            return (
              <h4 key={li} className="roami-sdk-md-h">
                {renderInline(trimmed.slice(4))}
              </h4>
            )
          }
          if (trimmed.startsWith('## ')) {
            return (
              <h3 key={li} className="roami-sdk-md-h">
                {renderInline(trimmed.slice(3))}
              </h3>
            )
          }
          if (trimmed.startsWith('# ')) {
            return (
              <h2 key={li} className="roami-sdk-md-h">
                {renderInline(trimmed.slice(2))}
              </h2>
            )
          }
          if (/^[-*]\s+/.test(trimmed)) {
            return (
              <div key={li} className="roami-sdk-md-li">
                <span className="roami-sdk-md-bullet" />
                <span>{renderInline(trimmed.replace(/^[-*]\s+/, ''))}</span>
              </div>
            )
          }
          return (
            <p key={li} className="roami-sdk-md-p">
              {renderInline(line)}
            </p>
          )
        })}
      </div>
    )
  })
}

function renderInline(line: string): ReactNode {
  const tokens = line.split(/(`[^`]+`|\*\*[^*]+\*\*)/g)
  return tokens.map((tok, i) => {
    if (tok.startsWith('`') && tok.endsWith('`') && tok.length > 2) {
      return (
        <code key={i} className="roami-sdk-inline-code">
          {tok.slice(1, -1)}
        </code>
      )
    }
    if (tok.startsWith('**') && tok.endsWith('**') && tok.length > 4) {
      return <strong key={i}>{tok.slice(2, -2)}</strong>
    }
    return <span key={i}>{tok}</span>
  })
}

function ToolCallCard({
  block,
  result,
  workdir,
  onOpenFile,
  zh,
}: {
  block: TranscriptBlock
  result?: TranscriptBlock
  workdir?: string
  onOpenFile?: (path: string) => void
  zh: boolean
}) {
  const [open, setOpen] = useState(false)
  const name = block.name || 'Tool'
  const lower = name.toLowerCase()
  const input = parseToolInput(block.input)
  const isError = Boolean(result?.isError)
  const isBash = lower === 'bash' || lower === 'run_command' || lower === 'shell'
  const isRead = lower === 'read' || lower === 'read_file' || lower === 'view_file'
  const isEdit = lower === 'edit' || lower === 'write' || lower === 'edit_file' || lower === 'write_file' || lower === 'notebookedit'

  const filePath = String(input.file_path || input.path || '')
  const relPath = shortenPath(filePath, workdir)

  let summary = ''
  let subtitle = ''
  if (isBash) {
    summary = `$ ${String(input.command || '').trim() || name}`
    subtitle = String(input.description || '')
  } else if (isRead || isEdit) {
    summary = `${lower} ${relPath || filePath || ''}`.trim()
  } else if (lower === 'skill') {
    summary = `Skill(${String(input.skill || '')})`
  } else if (input.pattern || input.query) {
    summary = `${name} ${String(input.pattern || input.query)}`
  } else {
    summary = name
  }

  const metaBadge = isError
    ? zh ? '失败' : 'Error'
    : result?.text
      ? isRead
        ? `+${result.text.split('\n').length}`
        : lineCountLabel(result.text, zh)
      : ''

  return (
    <div className={`roami-sdk-toolcard ${isError ? 'is-error' : ''} ${isBash ? 'is-bash' : ''}`}>
      <button
        type="button"
        className="roami-sdk-toolcard-head"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <span className="roami-sdk-toolcard-chev">
          {open ? <ChevronDownIcon /> : <ChevronRightIcon />}
        </span>
        <span className="roami-sdk-toolcard-ico">
          {isBash ? <TerminalIcon /> : isEdit ? <EditIcon /> : <FileIcon />}
        </span>
        <span className="roami-sdk-toolcard-title" title={summary}>
          {summary}
        </span>
        {relPath && (isRead || isEdit) && onOpenFile && (
          <span
            role="button"
            tabIndex={0}
            className="roami-sdk-toolcard-open"
            onClick={(e) => {
              e.stopPropagation()
              onOpenFile(relPath)
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                e.stopPropagation()
                onOpenFile(relPath)
              }
            }}
          >
            {zh ? '查看' : 'Open'}
          </span>
        )}
        {metaBadge && <span className={`roami-sdk-toolcard-meta ${isError ? 'is-error' : ''}`}>{metaBadge}</span>}
      </button>
      {subtitle && !open && <div className="roami-sdk-toolcard-sub">{subtitle}</div>}
      {open && (
        <div className="roami-sdk-toolcard-body">
          {block.input && (
            <pre className="roami-sdk-toolcard-pre">{block.input}</pre>
          )}
          {result?.text && (
            <pre className={`roami-sdk-toolcard-pre ${isError ? 'is-error' : ''}`}>{result.text}</pre>
          )}
          {!result?.text && !block.input && (
            <div className="roami-sdk-toolcard-empty">{zh ? '无输出详情' : 'No output'}</div>
          )}
        </div>
      )}
    </div>
  )
}

export function SdkConversationView(props: SdkConversationViewProps) {
  const {
    messages,
    awaitingReply,
    busy,
    agent = '',
    agentDisplayName,
    model = '',
    defaultModel = '',
    availableModels,
    modelSwitchMode,
    effort = 'default',
    sessionTitle,
    workdir,
    draft,
    onDraftChange,
    onSend,
    onInterrupt,
    onChangeModel,
    onChangeEffort,
    onCommand,
    onFilePick,
    onVoiceToggle,
    onOpenFile,
    onSwitchToTerminal,
    onInsertSkill,
    enabledSkills,
    tailLines,
    tailRunning,
    showLiveTail,
    onToggleLiveTail,
    allowFileUpload,
    allowVoiceInput,
    allowTerminal,
    recording,
    transcribing,
    voiceNote,
    zh,
    messagesEndRef,
  } = props

  const fileInputRef = useRef<HTMLInputElement>(null)
  const composerRef = useRef<HTMLDivElement>(null)
  const composingRef = useRef(false)
  const [composerMenu, setComposerMenu] = useState<'none' | 'plus' | 'model' | 'effort'>('none')
  const [customModelDraft, setCustomModelDraft] = useState('')

  useEffect(() => {
    if (composerMenu === 'none') return
    const onPointerDown = (e: MouseEvent) => {
      if (composerRef.current && !composerRef.current.contains(e.target as Node)) {
        setComposerMenu('none')
      }
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setComposerMenu('none')
    }
    document.addEventListener('mousedown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('mousedown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [composerMenu])

  const resolvedSwitchMode: 'slash_command' | 'restart' =
    modelSwitchMode || (agent === 'mcode' ? 'restart' : 'slash_command')

  const modelOptions = useMemo<AgentModelOption[]>(() => {
    const list: AgentModelOption[] = []
    const seen = new Set<string>()
    const add = (opt: AgentModelOption) => {
      const id = opt.id.trim()
      if (!id || seen.has(id.toLowerCase())) return
      seen.add(id.toLowerCase())
      list.push({ id, label: opt.label.trim() || id, provider: opt.provider })
    }
    if (availableModels && availableModels.length > 0) {
      for (const m of availableModels) add(m)
    } else {
      const base = AGENT_MODEL_PRESETS[agent] || ['claude-sonnet-4-6', 'gpt-5.4']
      for (const id of base) add({ id, label: id })
    }
    const active = (model || defaultModel).trim()
    if (active && !seen.has(active.toLowerCase())) {
      const shortLabel = active.includes('/') ? active.split('/').pop() || active : active
      list.unshift({ id: active, label: shortLabel })
    }
    return list
  }, [agent, availableModels, defaultModel, model])

  const activeModelId = (model || defaultModel).trim()
  const activeModelLabel = useMemo(() => {
    if (!activeModelId) return ''
    const matched = modelOptions.find((m) => m.id.toLowerCase() === activeModelId.toLowerCase())
    if (matched) return matched.label
    return activeModelId.includes('/') ? activeModelId.split('/').pop() || activeModelId : activeModelId
  }, [activeModelId, modelOptions])

  const showEffort = resolvedSwitchMode === 'slash_command' && (agent === 'claude' || agent === 'codex')
  const stopOnly = awaitingReply && !draft.trim()
  const submitDraft = () => {
    if (busy || !draft.trim()) return
    onSend()
  }

  const pickModel = (next: string) => {
    const trimmed = next.trim()
    if (!trimmed) return
    setComposerMenu('none')
    setCustomModelDraft('')
    onChangeModel?.(trimmed)
  }

  const triggerInteractiveModel = () => {
    setComposerMenu('none')
    onCommand?.('/model')
    if (allowTerminal && !showLiveTail) onToggleLiveTail()
  }

  // Pair every tool_result with its originating tool_use ID so results attach inside the tool card
  // instead of flooding the conversation with separate "Tool Result" bubbles.
  const { pairedResults, displayMessages } = useMemo(() => {
    const map = new Map<string, TranscriptBlock>()
    for (const m of messages) {
      for (const b of m.blocks || []) {
        if (b.kind === 'tool_result' && b.toolUseId) {
          map.set(b.toolUseId, b)
        }
      }
    }
    const filtered = messages.filter((m) => {
      if (m.role === 'tool') {
        // Keep only orphan tool_results that couldn't be paired with any tool_use.
        const orphans = (m.blocks || []).filter((b) => b.kind !== 'tool_result' || !b.toolUseId)
        return orphans.length > 0
      }
      return true
    })
    return { pairedResults: map, displayMessages: filtered }
  }, [messages])

  return (
    <>
      <div className="roami-sdk-messages">
        {displayMessages.length === 0 ? (
          <div className="roami-sdk-empty-stage">
            <div className="roami-sdk-empty-title">
              {sessionTitle && sessionTitle !== '新对话' ? sessionTitle : agentDisplayName}
            </div>
            <div className="roami-sdk-empty-desc">
              {allowTerminal
                ? zh
                  ? '直接输入指令、拖拽或上传文件，或使用语音输入；底部可随时展开原生实时输出。'
                  : 'Send a message, attach files, or use voice input; expand live native output below anytime.'
                : zh
                  ? '直接输入指令、拖拽或上传文件，或使用语音输入。'
                  : 'Send a message, attach files, or use voice input.'}
            </div>
          </div>
        ) : (
          displayMessages.map((m) => {
            if (m.role === 'system') {
              return (
                <div key={m.id} className="roami-sdk-msg system">
                  <div className="roami-sdk-msg-bubble">{m.text}</div>
                </div>
              )
            }
            if (m.role === 'user') {
              return (
                <div key={m.id} className="roami-sdk-msg user">
                  <div className="roami-sdk-msg-bubble">{m.text}</div>
                  {m.timestamp && <div className="roami-sdk-msg-time">{formatClock(m.timestamp)}</div>}
                </div>
              )
            }

            const blocks = m.blocks && m.blocks.length > 0 ? m.blocks : m.text ? [{ kind: 'text', text: m.text }] : []
            if (blocks.length === 0) return null

            return (
              <div key={m.id} className="roami-sdk-msg assistant">
                <div className="roami-sdk-turn-blocks">
                  {blocks.map((block, idx) => {
                    if (block.kind === 'thinking' && block.text?.trim()) {
                      return (
                        <details key={idx} className="roami-sdk-thinking">
                          <summary>
                            <ChevronRightIcon />
                            <span>{zh ? '推理' : 'Reasoning'}</span>
                          </summary>
                          <pre className="roami-sdk-thinking-body">{block.text}</pre>
                        </details>
                      )
                    }
                    if (block.kind === 'tool_use') {
                      const matched = block.id ? pairedResults.get(block.id) : undefined
                      return (
                        <ToolCallCard
                          key={block.id || idx}
                          block={block}
                          result={matched}
                          workdir={workdir}
                          onOpenFile={onOpenFile}
                          zh={zh}
                        />
                      )
                    }
                    if (block.kind === 'text' && block.text?.trim()) {
                      return (
                        <div key={idx} className="roami-sdk-prose">
                          {renderMarkdown(block.text)}
                        </div>
                      )
                    }
                    return null
                  })}
                </div>
                {m.timestamp && <div className="roami-sdk-msg-time">{formatClock(m.timestamp)}</div>}
              </div>
            )
          })
        )}

        {awaitingReply && (
          <div className="roami-sdk-typing" role="status">
            <span className="roami-sdk-dot warn" />
            <span>{zh ? '智能体正在思考与执行…' : 'Agent is working…'}</span>
          </div>
        )}
        <div ref={messagesEndRef} />
      </div>

      {/* Collapsible Live Terminal Tail (matching Roami native LiveTail) */}
      {allowTerminal && (
        <div className={`roami-sdk-livetail ${showLiveTail ? 'open' : ''}`}>
          <div className="roami-sdk-livetail-bar">
            <button
              type="button"
              className="roami-sdk-livetail-toggle"
              aria-expanded={showLiveTail}
              onClick={onToggleLiveTail}
            >
              {showLiveTail ? <ChevronDownIcon /> : <ChevronRightIcon />}
              <span className={`roami-sdk-dot ${tailRunning ? 'ok' : ''}`} />
              <span>{zh ? '实时输出（原生）' : 'Live output (native)'}</span>
            </button>
            {onSwitchToTerminal && (
              <button
                type="button"
                className="roami-sdk-chip"
                onClick={onSwitchToTerminal}
              >
                {zh ? '切到原生模式' : 'Switch to native'}
              </button>
            )}
          </div>
          {showLiveTail && (
            <pre className="roami-sdk-livetail-pre">
              {tailLines.length > 0
                ? tailLines.join('\n')
                : zh
                  ? '等待智能体实时输出…'
                  : 'Waiting for live agent output…'}
            </pre>
          )}
        </div>
      )}

      {/* Roami-style ConversationComposer */}
      <div className="roami-sdk-composer" ref={composerRef}>
        {allowFileUpload && (
          <input
            ref={fileInputRef}
            type="file"
            multiple
            style={{ display: 'none' }}
            aria-label={zh ? '上传文件' : 'Upload files'}
            onChange={(e) => {
              onFilePick(e.target.files)
              e.target.value = ''
            }}
          />
        )}

        {/* Popover: ComposerPlus ("+" menu) */}
        {composerMenu === 'plus' && (
          <div className="roami-sdk-plus-menu" role="menu" aria-label={zh ? '更多操作' : 'More actions'}>
            <div className="roami-sdk-plus-grp">
              <div className="roami-sdk-plus-head">{zh ? '带入上下文' : 'Context'}</div>
              {allowFileUpload && (
                <button
                  type="button"
                  role="menuitem"
                  className="roami-sdk-plus-row"
                  disabled={busy}
                  onClick={() => {
                    setComposerMenu('none')
                    fileInputRef.current?.click()
                  }}
                >
                  <span className="ic"><PaperclipIcon /></span>
                  <span className="nm">{zh ? '上传文件到工作区' : 'Upload files to workspace'}</span>
                </button>
              )}
              {enabledSkills.map((s) => (
                <button
                  key={s.id || s.name}
                  type="button"
                  role="menuitem"
                  className="roami-sdk-plus-row"
                  onClick={() => {
                    setComposerMenu('none')
                    onInsertSkill?.(s.name)
                  }}
                >
                  <span className="ic"><FileIcon /></span>
                  <span className="nm">/{s.name}</span>
                  <span className="val">Skill</span>
                </button>
              ))}
            </div>

            <div className="roami-sdk-plus-grp">
              <div className="roami-sdk-plus-head">{zh ? '本轮运行' : 'This turn'}</div>
              <button
                type="button"
                role="menuitem"
                className="roami-sdk-plus-row"
                onClick={() => setComposerMenu('model')}
              >
                <span className="ic"><BotIcon /></span>
                <span className="nm">{zh ? '切换模型' : 'Switch model'}</span>
                <span className="val">{activeModelLabel || (zh ? '默认' : 'Default')}</span>
              </button>
              <button
                type="button"
                role="menuitem"
                className="roami-sdk-plus-row"
                disabled={busy}
                onClick={() => {
                  setComposerMenu('none')
                  onCommand?.('/compact')
                }}
              >
                <span className="ic"><ArchiveIcon /></span>
                <span className="nm">{zh ? '压缩上下文' : 'Compact context'}</span>
                <kbd>/compact</kbd>
              </button>
              <button
                type="button"
                role="menuitem"
                className="roami-sdk-plus-row"
                disabled={busy}
                onClick={() => {
                  setComposerMenu('none')
                  onCommand?.('/review')
                }}
              >
                <span className="ic"><SearchIcon /></span>
                <span className="nm">{zh ? '代码审查' : 'Code review'}</span>
                <kbd>/review</kbd>
              </button>
            </div>
          </div>
        )}

        {/* Popover: Model Picker */}
        {composerMenu === 'model' && (
          <div className="roami-sdk-plus-menu roami-sdk-model-menu" role="menu" aria-label={zh ? '切换模型' : 'Switch model'}>
            <div className="roami-sdk-plus-grp">
              <div className="roami-sdk-plus-head">{zh ? '选择模型' : 'Select model'}</div>
              {modelOptions.map((m) => {
                const isSelected = activeModelId !== '' && activeModelId.toLowerCase() === m.id.toLowerCase()
                return (
                  <button
                    key={m.id}
                    type="button"
                    role="menuitemradio"
                    aria-checked={isSelected}
                    className="roami-sdk-plus-row"
                    title={m.provider ? `${m.label} · ${m.provider}` : m.id}
                    onClick={() => pickModel(m.id)}
                  >
                    <span className="ic">{isSelected ? <CheckIcon /> : <BotIcon />}</span>
                    <span className="nm">{m.label}</span>
                    {isSelected ? (
                      <span className="val">{zh ? '当前' : 'Active'}</span>
                    ) : m.provider ? (
                      <span className="val">{m.provider}</span>
                    ) : null}
                  </button>
                )
              })}
            </div>
            {resolvedSwitchMode === 'slash_command' && (
              <div className="roami-sdk-plus-grp">
                <form
                  className="roami-sdk-model-custom"
                  onSubmit={(e) => {
                    e.preventDefault()
                    pickModel(customModelDraft)
                  }}
                >
                  <input
                    value={customModelDraft}
                    onChange={(e) => setCustomModelDraft(e.target.value)}
                    placeholder={zh ? '输入自定义模型名…' : 'Custom model name…'}
                    aria-label={zh ? '自定义模型名' : 'Custom model name'}
                  />
                  <button type="submit" className="roami-sdk-chip" disabled={!customModelDraft.trim()}>
                    {zh ? '切换' : 'Apply'}
                  </button>
                </form>
                {allowTerminal && (
                  <button
                    type="button"
                    role="menuitem"
                    className="roami-sdk-plus-row"
                    onClick={triggerInteractiveModel}
                  >
                    <span className="ic"><TerminalIcon /></span>
                    <span className="nm">{zh ? '在原生模式交互选择' : 'Interactive picker in native view'}</span>
                    <kbd>/model</kbd>
                  </button>
                )}
              </div>
            )}
          </div>
        )}

        {/* Popover: Thinking / Effort Picker */}
        {composerMenu === 'effort' && (
          <div className="roami-sdk-plus-menu roami-sdk-effort-menu" role="menu" aria-label={zh ? '思考强度' : 'Reasoning effort'}>
            <div className="roami-sdk-plus-grp">
              <div className="roami-sdk-plus-head">{zh ? '思考强度' : 'Reasoning effort'}</div>
              {(['default', 'low', 'medium', 'high'] as EffortLevel[]).map((lvl) => (
                <button
                  key={lvl}
                  type="button"
                  role="menuitemradio"
                  aria-checked={effort === lvl}
                  className="roami-sdk-plus-row"
                  onClick={() => {
                    setComposerMenu('none')
                    onChangeEffort?.(lvl)
                  }}
                >
                  <span className="ic">{effort === lvl ? <CheckIcon /> : null}</span>
                  <span className="nm">{effortDisplay(lvl, zh)}</span>
                  <span className="val">{lvl}</span>
                </button>
              ))}
            </div>
          </div>
        )}

        <form
          className="roami-sdk-composer-box"
          onSubmit={(e) => {
            e.preventDefault()
            submitDraft()
          }}
        >
          <textarea
            value={draft}
            onChange={(e) => onDraftChange(e.target.value)}
            placeholder={
              zh
                ? `给 ${sessionTitle || agentDisplayName} 发消息…`
                : `Message ${sessionTitle || agentDisplayName}…`
            }
            onCompositionStart={() => { composingRef.current = true }}
            onCompositionEnd={() => { composingRef.current = false }}
            onKeyDown={(e) => {
              if (composingRef.current || e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return
              if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault()
                submitDraft()
              }
            }}
          />
          {voiceNote && <div className="roami-sdk-voice-note">{voiceNote}</div>}

          <div className="roami-sdk-composer-bar">
            <div className="roami-sdk-composer-leading">
              <button
                type="button"
                className={`roami-sdk-pill ico ${composerMenu === 'plus' ? 'on' : ''}`}
                aria-label={zh ? '更多操作' : 'More actions'}
                aria-expanded={composerMenu === 'plus'}
                title={zh ? '上传文件、Skill、压缩上下文' : 'Files, skills, commands'}
                onClick={() => setComposerMenu((m) => (m === 'plus' ? 'none' : 'plus'))}
              >
                <PlusIcon />
              </button>
            </div>

            <div className="roami-sdk-composer-settings">
              <button
                type="button"
                className={`roami-sdk-pill model ${composerMenu === 'model' ? 'on' : ''}`}
                aria-label={zh ? '切换模型' : 'Switch model'}
                aria-expanded={composerMenu === 'model'}
                onClick={() => setComposerMenu((m) => (m === 'model' ? 'none' : 'model'))}
              >
                <span>{activeModelLabel || (zh ? '模型' : 'Model')}</span>
                <ChevronDownIcon />
              </button>
              {showEffort && (
                <button
                  type="button"
                  className={`roami-sdk-pill thinking ${composerMenu === 'effort' ? 'on' : ''}`}
                  aria-label={zh ? '思考强度' : 'Reasoning effort'}
                  aria-expanded={composerMenu === 'effort'}
                  onClick={() => setComposerMenu((m) => (m === 'effort' ? 'none' : 'effort'))}
                >
                  <span>{effortDisplay(effort, zh)}</span>
                </button>
              )}
            </div>

            <div className="roami-sdk-composer-end">
              {allowVoiceInput && (
                <button
                  type="button"
                  className={`roami-sdk-pill ico ${recording ? 'rec' : ''}`}
                  disabled={transcribing}
                  aria-label={
                    recording
                      ? zh ? '停止语音输入' : 'Stop voice input'
                      : zh ? '语音输入' : 'Voice input'
                  }
                  aria-pressed={recording}
                  onClick={onVoiceToggle}
                >
                  <MicIcon />
                </button>
              )}
              {awaitingReply && !stopOnly && (
                <button
                  type="button"
                  className="roami-sdk-pill ico"
                  aria-label={zh ? '中止当前执行' : 'Stop execution'}
                  onClick={onInterrupt}
                >
                  <StopIcon />
                </button>
              )}
              {stopOnly ? (
                <button
                  type="button"
                  className="roami-sdk-send stop"
                  aria-label={zh ? '中止当前执行' : 'Stop execution'}
                  onClick={onInterrupt}
                >
                  <StopIcon />
                </button>
              ) : (
                <button
                  type="submit"
                  className="roami-sdk-send"
                  aria-label={zh ? '发送' : 'Send'}
                  disabled={busy || !draft.trim()}
                >
                  <ArrowUpIcon />
                </button>
              )}
            </div>
          </div>
        </form>
      </div>
    </>
  )
}
