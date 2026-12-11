import { useMemo, useRef, useState, type ReactNode } from 'react'
import type { SkillInput, TranscriptBlock } from '../client'
import type { ChatTimelineItem } from '../react'
import {
  ChevronDownIcon,
  ChevronRightIcon,
  EditIcon,
  FileIcon,
  MicIcon,
  PaperclipIcon,
  SendIcon,
  StopIcon,
  TerminalIcon,
} from './icons'

export interface SdkConversationViewProps {
  messages: ChatTimelineItem[]
  awaitingReply: boolean
  busy: boolean
  agentDisplayName: string
  sessionTitle?: string
  workdir?: string
  draft: string
  onDraftChange: (next: string) => void
  onSend: () => void
  onInterrupt: () => void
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
    agentDisplayName,
    sessionTitle,
    workdir,
    draft,
    onDraftChange,
    onSend,
    onInterrupt,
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
              {zh
                ? '直接输入指令、拖拽或上传文件，或使用语音输入；底部可随时展开实时终端。'
                : 'Send a message, attach files, or use voice input; expand Live Terminal below anytime.'}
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
              <span>{zh ? '实时输出（终端）' : 'Live output (terminal)'}</span>
            </button>
            {onSwitchToTerminal && (
              <button
                type="button"
                className="roami-sdk-chip"
                onClick={onSwitchToTerminal}
              >
                {zh ? '切到原生终端' : 'Open terminal'}
              </button>
            )}
          </div>
          {showLiveTail && (
            <pre className="roami-sdk-livetail-pre">
              {tailLines.length > 0
                ? tailLines.join('\n')
                : zh
                  ? '等待终端输出…'
                  : 'Waiting for terminal output…'}
            </pre>
          )}
        </div>
      )}

      {/* Roami-style Composer */}
      <div className="roami-sdk-composer">
        <div className="roami-sdk-composer-box">
          <textarea
            value={draft}
            onChange={(e) => onDraftChange(e.target.value)}
            placeholder={
              zh
                ? `给 ${sessionTitle || agentDisplayName} 发消息…（Ctrl/Cmd+Enter 发送）`
                : `Message ${sessionTitle || agentDisplayName}… (Ctrl/Cmd+Enter to send)`
            }
            onKeyDown={(e) => {
              if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                e.preventDefault()
                onSend()
              }
            }}
          />
          {voiceNote && <div className="roami-sdk-voice-note">{voiceNote}</div>}
          <div className="roami-sdk-composer-foot">
            <div className="roami-sdk-chips">
              {allowFileUpload && (
                <>
                  <input
                    ref={fileInputRef}
                    type="file"
                    multiple
                    style={{ display: 'none' }}
                    onChange={(e) => {
                      onFilePick(e.target.files)
                      e.target.value = ''
                    }}
                  />
                  <button
                    type="button"
                    className="roami-sdk-icon-btn"
                    disabled={busy}
                    aria-label={zh ? '上传文件' : 'Upload files'}
                    onClick={() => fileInputRef.current?.click()}
                  >
                    <PaperclipIcon />
                  </button>
                </>
              )}
              {enabledSkills.map((s) => (
                <button
                  key={s.id || s.name}
                  type="button"
                  className="roami-sdk-chip"
                  onClick={() => onInsertSkill?.(s.name)}
                >
                  /{s.name}
                </button>
              ))}
            </div>
            <div className="roami-sdk-composer-actions">
              {allowVoiceInput && (
                <button
                  type="button"
                  className={`roami-sdk-icon-btn ${recording ? 'recording' : ''}`}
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
                  {(recording || transcribing) && (
                    <span>{recording ? (zh ? '录音中' : 'Rec') : zh ? '识别中' : '…'}</span>
                  )}
                </button>
              )}
              {awaitingReply ? (
                <button
                  type="button"
                  className="roami-sdk-btn-stop"
                  aria-label={zh ? '中止当前执行' : 'Stop execution'}
                  onClick={onInterrupt}
                >
                  <StopIcon />
                  <span>{zh ? '停止' : 'Stop'}</span>
                </button>
              ) : (
                <button
                  type="button"
                  className="roami-sdk-btn-primary"
                  disabled={busy || !draft.trim()}
                  onClick={onSend}
                >
                  <SendIcon />
                  <span>{zh ? '发送' : 'Send'}</span>
                </button>
              )}
            </div>
          </div>
        </div>
      </div>
    </>
  )
}
