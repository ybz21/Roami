// Unified conversation message and block contract (8 standard block types + custom fallback).
export type MessageRole = 'user' | 'assistant' | 'system'

export type MessageState = 'streaming' | 'queued' | 'completed' | 'interrupted' | 'failed'

export interface MessageAuthorBadge {
  label: string
  tone?: 'default' | 'accent' | 'ok' | 'warn' | 'danger' | 'swarm'
}

export interface MessageAuthor {
  id: string
  name: string
  role?: string
  avatar?: string
  agentKind?: string
  badges?: MessageAuthorBadge[]
}

export interface QuestionOption {
  label: string
  description?: string
}

export interface TextBlock {
  kind: 'text'
  text: string
}

export interface ThinkingBlock {
  kind: 'thinking'
  text: string
  label?: string
}

export interface ToolUseBlock {
  kind: 'tool_use'
  id: string
  name: string
  input?: string
}

export interface ToolResultBlock {
  kind: 'tool_result'
  toolUseId: string
  text?: string
  isError?: boolean
}

export interface AttachmentBlock {
  kind: 'attachment'
  id: string
  name: string
  url: string
  mimeType?: string
  sizeBytes?: number
}

export interface QuoteBlock {
  kind: 'quote'
  author?: string
  excerpt: string
  targetId?: string
}

export interface QuestionBlock {
  kind: 'question'
  prompt: string
  options: QuestionOption[]
  answered?: string
}

export interface StatusBlock {
  kind: 'status'
  state: 'progress' | 'blocked' | 'completed' | 'failed'
  title: string
  detail?: string
}

export interface NoticeBlock {
  kind: 'notice'
  tone?: 'info' | 'warn' | 'danger'
  title: string
  detail?: string
  collapsible?: boolean
}

export interface CustomBlock {
  kind: 'custom'
  customType: string
  payload: unknown
  fallbackText?: string
}

export type CanonicalBlock =
  | TextBlock
  | ThinkingBlock
  | ToolUseBlock
  | ToolResultBlock
  | AttachmentBlock
  | QuoteBlock
  | QuestionBlock
  | StatusBlock
  | NoticeBlock
  | CustomBlock

export type StandardBlockKind = Exclude<CanonicalBlock['kind'], 'custom'>
export type BlockKind = CanonicalBlock['kind']

// Backwards-compatible block shape for legacy renderers that access fields without narrowing.
export interface Block {
  kind: BlockKind | (string & {})
  text?: string
  label?: string
  name?: string
  input?: string
  id?: string
  toolUseId?: string
  isError?: boolean
  url?: string
  mimeType?: string
  sizeBytes?: number
  author?: string
  excerpt?: string
  targetId?: string
  prompt?: string
  options?: QuestionOption[]
  answered?: string
  state?: 'progress' | 'blocked' | 'completed' | 'failed'
  title?: string
  detail?: string
  tone?: 'info' | 'warn' | 'danger'
  collapsible?: boolean
  customType?: string
  payload?: unknown
  fallbackText?: string
}

export function isCustomBlock(block: Block): block is CustomBlock {
  return block.kind === 'custom' && typeof block.customType === 'string'
}

export interface Msg {
  role: string
  blocks: Block[]
  ts?: string
  id?: string
  final?: boolean
  author?: MessageAuthor
  state?: MessageState
  source?: 'claude_local_command' | 'claude_local_output' | 'claude_local_notice'
  sourcePromptId?: string
  localRelated?: Msg[]
}

export type ConversationItem = Msg

export type NativeMainTurn = { id: string; startedMs?: number }
