import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ClipboardEventHandler,
  type DragEventHandler,
  type KeyboardEventHandler,
  type ReactNode,
} from 'react'
import { Input, Spin } from 'antd'
import { isAgentKind } from '../../agent-kind'
import { makeClipboardImageFile, upload } from '../../api'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
  ArrowUp,
  AtSignIcon,
  CloseIcon,
  FileTextIcon,
  PaperclipIcon,
  PlusIcon,
  StopIcon,
} from '../../icons'
import { useLayout } from '../../layout'
import { nodeApi } from '../cluster/node-url'
import {
  activeMentionAtCursor,
  applyMentionText,
  filterMentionCandidates,
  type ComposerMentionCandidate,
} from './composer-mention'
import VoiceInput from './VoiceInput'
import './conversation.css'

export type { ComposerMentionCandidate }

export type ComposerAttachmentItem = {
  id: string
  name: string
  path: string
  size?: number
  mimeType?: string
  isImage?: boolean
  uploading?: boolean
}

export type ComposerFileUploadConfig = {
  directory?: string
  imageDirectory?: string
  disabled?: boolean
  items: ComposerAttachmentItem[]
  onItemsChange: (
    updater: ComposerAttachmentItem[] | ((prev: ComposerAttachmentItem[]) => ComposerAttachmentItem[]),
  ) => void
  onUpload?: (dir: string, files: File[]) => Promise<{ dir: string; saved: string[] }>
  onError?: (reason: string) => void
  maxFiles?: number
}

export type ComposerVoiceConfig = {
  scope: string
  accent?: string
  hotkey?: boolean
  disabled?: boolean
}

type Action = {
  label: string
  disabled?: boolean
  pending?: boolean
  icon?: ReactNode
  force?: boolean
  onClick: () => void
}

type Props = {
  value: string
  onChange: (value: string) => void
  label: string
  placeholder: string
  disabled?: boolean
  maxLength?: number
  id?: string
  className?: string
  minRows?: number
  send: Action
  stop?: Action
  hasAttachments?: boolean
  /** Hide model/reasoning settings slot cleanly (e.g. Swarm group chat). Defaults to true. */
  showModelPicker?: boolean
  /** Unified @mention candidates for typing `@` or clicking the `@` trigger button. */
  mentions?: ComposerMentionCandidate[]
  /** Unified material/file upload with preview chips, drag-drop, and clipboard image paste. */
  fileUpload?: ComposerFileUploadConfig
  /** Unified voice input configuration (renders VoiceInput inline when `voice` node is not passed). */
  voiceConfig?: ComposerVoiceConfig
  /** Optional channel/mode toggle pill rendered in the leading control group. */
  modeSlot?: ReactNode
  leading?: ReactNode
  settings?: ReactNode
  voice?: ReactNode
  attachments?: ReactNode
  header?: ReactNode
  suggestions?: ReactNode
  status?: ReactNode
  options?: ReactNode
  onPaste?: ClipboardEventHandler<HTMLTextAreaElement>
  onKeyDown?: KeyboardEventHandler<HTMLTextAreaElement>
}

let nextAttachmentSeq = 0

function attachmentName(path: string, fallback: string): string {
  const normalized = path.replace(/\\/g, '/')
  const base = normalized.slice(normalized.lastIndexOf('/') + 1)
  return base || fallback
}

function formatAttachmentBytes(bytes?: number): string {
  if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return ''
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

export default function ConversationComposer({
  value,
  onChange,
  label,
  placeholder,
  disabled,
  maxLength,
  id,
  className = '',
  minRows = 1,
  send,
  stop,
  hasAttachments,
  showModelPicker = true,
  mentions,
  fileUpload,
  voiceConfig,
  modeSlot,
  leading,
  settings,
  voice,
  attachments,
  header,
  suggestions,
  status,
  options,
  onPaste,
  onKeyDown,
}: Props) {
  const { t } = useI18n()
  const { phone, landscape } = useLayout()
  const composing = useRef(false)
  const mountedRef = useRef(true)
  const mentionRafRef = useRef<number | null>(null)
  const formRef = useRef<HTMLFormElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const plusWrapRef = useRef<HTMLDivElement>(null)
  const valueRef = useRef(value)
  valueRef.current = value

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      if (mentionRafRef.current !== null) {
        window.cancelAnimationFrame(mentionRafRef.current)
        mentionRafRef.current = null
      }
    }
  }, [])

  const [cursorPos, setCursorPos] = useState(value.length)
  const [mentionPickerManual, setMentionPickerManual] = useState(false)
  const [dismissedMentionAt, setDismissedMentionAt] = useState<number | null>(null)
  const [mentionIndex, setMentionIndex] = useState(0)
  const [dragging, setDragging] = useState(false)
  const [plusOpen, setPlusOpen] = useState(false)

  useEffect(() => {
    if (!plusOpen) return
    const onPointerDown = (event: MouseEvent) => {
      if (!plusWrapRef.current?.contains(event.target as Node | null)) {
        setPlusOpen(false)
      }
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setPlusOpen(false)
    }
    document.addEventListener('mousedown', onPointerDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onPointerDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [plusOpen])

  const hasUnifiedPlus = Boolean(fileUpload && mentions && mentions.length > 0)

  const mentionMatch = useMemo(
    () => (mentions && mentions.length > 0 ? activeMentionAtCursor(value, cursorPos) : null),
    [mentions, value, cursorPos],
  )
  const mentionQuery = mentionMatch ? mentionMatch.query : ''
  const mentionActive = Boolean(
    mentions
    && mentions.length > 0
    && (mentionPickerManual || (mentionMatch !== null && dismissedMentionAt !== mentionMatch.start)),
  )
  const mentionOptions = useMemo(
    () => (mentionActive && mentions ? filterMentionCandidates(mentions, mentionQuery) : []),
    [mentionActive, mentions, mentionQuery],
  )

  useEffect(() => {
    setMentionIndex(0)
  }, [mentionQuery, mentionActive])

  const getTextarea = () => formRef.current?.querySelector<HTMLTextAreaElement>('textarea') ?? null

  const syncCursor = () => {
    const el = getTextarea()
    if (el && typeof el.selectionStart === 'number') setCursorPos(el.selectionStart)
  }

  const selectMention = useCallback((candidate: ComposerMentionCandidate) => {
    const el = getTextarea()
    const currentCursor = el && typeof el.selectionStart === 'number' ? el.selectionStart : valueRef.current.length
    const activeMatch = activeMentionAtCursor(valueRef.current, currentCursor)
    const { nextValue, nextCursor } = applyMentionText(valueRef.current, candidate, activeMatch, currentCursor)
    onChange(nextValue)
    setMentionPickerManual(false)
    setDismissedMentionAt(null)
    setCursorPos(nextCursor)
    if (mentionRafRef.current !== null) window.cancelAnimationFrame(mentionRafRef.current)
    mentionRafRef.current = window.requestAnimationFrame(() => {
      mentionRafRef.current = null
      if (!mountedRef.current) return
      const textarea = getTextarea()
      if (textarea) {
        textarea.focus()
        textarea.setSelectionRange(nextCursor, nextCursor)
      }
    })
  }, [onChange])

  const handleUploadFiles = useCallback(async (files: File[]) => {
    if (!fileUpload || disabled || fileUpload.disabled || !files.length) return
    const limit = fileUpload.maxFiles ?? 12
    const existingCount = fileUpload.items.length
    const accepted = files.slice(0, Math.max(0, limit - existingCount))
    if (!accepted.length) return

    const uploader = fileUpload.onUpload ?? upload
    const targetDir = fileUpload.directory || '/tmp'
    const imageDir = fileUpload.imageDirectory || fileUpload.directory || '/tmp'

    const batch = accepted.map(file => ({
      file,
      tempId: `att-${++nextAttachmentSeq}`,
      isImage: file.type.startsWith('image/'),
    }))

    fileUpload.onItemsChange(prev => [
      ...prev,
      ...batch.map(entry => ({
        id: entry.tempId,
        name: entry.file.name,
        path: '',
        size: entry.file.size,
        mimeType: entry.file.type,
        isImage: entry.isImage,
        uploading: true,
      })),
    ])

    const runGroup = async (entries: typeof batch, dir: string) => {
      if (!entries.length) return
      try {
        const res = await uploader(dir, entries.map(item => item.file))
        if (!mountedRef.current) return
        const savedPaths = Array.isArray(res?.saved) ? res.saved : []
        fileUpload.onItemsChange(prev => prev.map(item => {
          const idx = entries.findIndex(entry => entry.tempId === item.id)
          if (idx < 0) return item
          const savedPath = savedPaths[idx] || ''
          if (!savedPath) return { ...item, uploading: false }
          return {
            ...item,
            path: savedPath,
            name: attachmentName(savedPath, item.name),
            uploading: false,
          }
        }).filter(item => item.uploading || Boolean(item.path)))
      } catch (cause) {
        if (!mountedRef.current) return
        const ids = new Set(entries.map(item => item.tempId))
        fileUpload.onItemsChange(prev => prev.filter(item => !ids.has(item.id)))
        const reason = cause instanceof Error ? cause.message : String(cause)
        fileUpload.onError?.(t('chat.uploadFailed', { message: reason }))
      }
    }

    const imageEntries = batch.filter(entry => entry.isImage)
    const otherEntries = batch.filter(entry => !entry.isImage)
    if (imageDir === targetDir) {
      await runGroup(batch, targetDir)
    } else {
      await runGroup(imageEntries, imageDir)
      await runGroup(otherEntries, targetDir)
    }
  }, [fileUpload, disabled, t])

  const removeAttachment = (attachmentId: string) => {
    if (!fileUpload) return
    fileUpload.onItemsChange(prev => prev.filter(item => item.id !== attachmentId))
  }

  const handlePaste: ClipboardEventHandler<HTMLTextAreaElement> = event => {
    onPaste?.(event)
    if (event.defaultPrevented || !fileUpload || disabled || fileUpload.disabled) return
    const clipboardItems = event.clipboardData?.items
    if (!clipboardItems) return
    const pastedImages: File[] = []
    for (let i = 0; i < clipboardItems.length; i++) {
      const item = clipboardItems[i]
      if (item.type.startsWith('image/')) {
        const file = item.getAsFile()
        if (file) {
          pastedImages.push(makeClipboardImageFile(file, item.type, pastedImages.length))
          break
        }
      }
    }
    if (pastedImages.length > 0) {
      event.preventDefault()
      void handleUploadFiles(pastedImages)
    }
  }

  const handleDragOver: DragEventHandler<HTMLFormElement> = event => {
    if (!fileUpload || disabled || fileUpload.disabled) return
    if (!Array.from(event.dataTransfer?.types || []).includes('Files')) return
    event.preventDefault()
    event.stopPropagation()
    event.dataTransfer.dropEffect = 'copy'
    if (!dragging) setDragging(true)
  }

  const handleDragLeave: DragEventHandler<HTMLFormElement> = event => {
    if (!dragging) return
    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
      setDragging(false)
    }
  }

  const handleDrop: DragEventHandler<HTMLFormElement> = event => {
    if (!fileUpload || disabled || fileUpload.disabled) return
    if (!event.dataTransfer?.files?.length) return
    event.preventDefault()
    event.stopPropagation()
    setDragging(false)
    void handleUploadFiles(Array.from(event.dataTransfer.files))
  }

  const uploadedItems = fileUpload?.items || []
  const uploadingAny = uploadedItems.some(item => item.uploading)
  const readyUploadedCount = uploadedItems.filter(item => !item.uploading && Boolean(item.path)).length
  const effectiveHasAttachments = Boolean(hasAttachments) || readyUploadedCount > 0

  const stopOnly = !!stop && !value.trim() && !effectiveHasAttachments
  const sendDisabled = Boolean(
    disabled
    || send.disabled
    || send.pending
    || uploadingAny
    || (!value.trim() && !effectiveHasAttachments),
  )
  const submit = () => {
    if (!sendDisabled) send.onClick()
  }
  const keepKeyboard = (event: React.MouseEvent) => {
    if (phone) event.preventDefault()
  }

  const appendVoiceText = useCallback((text: string) => {
    const trimmed = text.trim()
    if (!trimmed) return
    const prev = valueRef.current
    const next = prev ? `${prev.replace(/\s*$/, '')} ${trimmed} ` : `${trimmed} `
    onChange(next)
    setCursorPos(next.length)
  }, [onChange])

  const voiceNode = voice !== undefined
    ? voice
    : voiceConfig
      ? (
        <VoiceInput
          inline
          scope={voiceConfig.scope}
          hotkey={voiceConfig.hotkey}
          disabled={disabled || voiceConfig.disabled}
          accent={voiceConfig.accent || 'var(--accent)'}
          onResult={appendVoiceText}
        />
      )
      : null

  const builtInAttachmentNode = fileUpload && uploadedItems.length > 0 ? (
    <div className="conversation-composer-attachments" role="list" aria-label={t('agent.composer.addFiles')}>
      {uploadedItems.map(item => (
        <span key={item.id} className="conversation-composer-chip" role="listitem" data-uploading={item.uploading || undefined}>
          {item.uploading ? (
            <Spin size="small" />
          ) : item.isImage && item.path ? (
            <img
              className="conversation-composer-chip-thumb"
              src={nodeApi(`/file/raw?path=${encodeURIComponent(item.path)}`)}
              alt={item.name}
            />
          ) : (
            <FileTextIcon size={14} />
          )}
          <span className="conversation-composer-chip-name" title={item.path || item.name}>{item.name}</span>
          {item.size ? <span className="conversation-composer-chip-size">{formatAttachmentBytes(item.size)}</span> : null}
          <button
            type="button"
            className="conversation-composer-chip-remove"
            aria-label={t('agent.composer.removeFile', { name: item.name })}
            onMouseDown={keepKeyboard}
            onClick={() => removeAttachment(item.id)}
          >
            <CloseIcon size={12} />
          </button>
        </span>
      ))}
    </div>
  ) : null

  return (
    <form
      ref={formRef}
      className={`tt-composer conversation-composer${dragging ? ' is-dragging' : ''}${className ? ' ' + className : ''}`}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
      onSubmit={event => {
        event.preventDefault()
        submit()
      }}
    >
      {dragging && (
        <div className="conversation-composer-drop-overlay" aria-hidden="true">
          <PaperclipIcon size={16} />
          <span>{t('agent.composer.dropFiles')}</span>
        </div>
      )}

      {mentionOptions.length > 0 && (
        <div
          className="conversation-composer-mentions"
          role="listbox"
          aria-label={t('swarm.chat.mentionSuggestions')}
        >
          {mentionOptions.map((candidate, idx) => {
            const active = idx === (mentionIndex % mentionOptions.length)
            return (
              <button
                key={candidate.id}
                type="button"
                role="option"
                aria-selected={active}
                className="conversation-composer-mention-item"
                data-active={active || undefined}
                onMouseDown={event => event.preventDefault()}
                onClick={() => selectMention(candidate)}
              >
                {candidate.executor ? (
                  <span className="tt-agentmark" aria-hidden="true">
                    <AgentLogo kind={isAgentKind(candidate.executor) ? candidate.executor : 'native'} size={14} />
                  </span>
                ) : (
                  <AtSignIcon size={13} />
                )}
                <span className="conversation-composer-mention-name">{`@${candidate.handle}`}</span>
                {candidate.name !== candidate.handle && (
                  <span className="conversation-composer-mention-alias">{candidate.name}</span>
                )}
                {candidate.hint && (
                  <span className="conversation-composer-mention-hint">{candidate.hint}</span>
                )}
              </button>
            )
          })}
        </div>
      )}

      {header}
      {builtInAttachmentNode}
      {attachments}

      <Input.TextArea
        id={id}
        variant="borderless"
        aria-label={label}
        placeholder={placeholder}
        value={value}
        disabled={disabled}
        maxLength={maxLength}
        autoSize={{ minRows: phone && landscape ? 1 : minRows, maxRows: phone ? (landscape ? 2 : 5) : 8 }}
        onChange={event => {
          const next = event.target.value
          onChange(next)
          setDismissedMentionAt(null)
          const pos = typeof event.target.selectionStart === 'number' ? event.target.selectionStart : next.length
          setCursorPos(pos)
          if (mentionPickerManual && !next.includes('@')) setMentionPickerManual(false)
        }}
        onClick={syncCursor}
        onKeyUp={syncCursor}
        onPaste={handlePaste}
        onCompositionStart={() => { composing.current = true }}
        onCompositionEnd={() => { composing.current = false }}
        onKeyDown={event => {
          if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return
          if (mentionOptions.length > 0) {
            if (event.key === 'ArrowDown') {
              event.preventDefault()
              setMentionIndex(idx => (idx + 1) % mentionOptions.length)
              return
            }
            if (event.key === 'ArrowUp') {
              event.preventDefault()
              setMentionIndex(idx => (idx - 1 + mentionOptions.length) % mentionOptions.length)
              return
            }
            if ((event.key === 'Enter' && !event.shiftKey) || event.key === 'Tab') {
              event.preventDefault()
              const picked = mentionOptions[mentionIndex % mentionOptions.length] || mentionOptions[0]
              if (picked) selectMention(picked)
              return
            }
            if (event.key === 'Escape') {
              event.preventDefault()
              setMentionPickerManual(false)
              if (mentionMatch) setDismissedMentionAt(mentionMatch.start)
              return
            }
          }
          if (phone && event.key === 'Enter') return
          onKeyDown?.(event)
          if (!event.defaultPrevented && !phone && event.key === 'Enter' && !event.shiftKey) {
            event.preventDefault()
            submit()
          }
        }}
      />

      {suggestions}
      {status}
      {options && <div className="conversation-composer-options">{options}</div>}

      {fileUpload && (
        <input
          ref={fileInputRef}
          type="file"
          multiple
          className="conversation-composer-file-input"
          aria-label={t('agent.composer.addFiles')}
          onChange={event => {
            const files = Array.from(event.target.files || [])
            event.target.value = ''
            if (files.length) void handleUploadFiles(files)
          }}
        />
      )}

      <div className="tt-cbar conversation-composer-bar">
        <div className="tt-cgrp conversation-composer-leading">
          {hasUnifiedPlus && fileUpload && mentions ? (
            <div ref={plusWrapRef} className="conversation-composer-plus-wrap">
              <button
                type="button"
                className={`tt-pill ico${plusOpen ? ' on' : ''}`}
                aria-label={t('agent.composer.more')}
                title={t('agent.composer.more')}
                aria-haspopup="menu"
                aria-expanded={plusOpen}
                disabled={disabled}
                onMouseDown={keepKeyboard}
                onClick={() => setPlusOpen(open => !open)}
              >
                <PlusIcon size={16} />
              </button>
              {plusOpen && (
                <div
                  className="conversation-composer-plus-menu"
                  role="menu"
                  aria-label={t('agent.composer.more')}
                >
                  <button
                    type="button"
                    role="menuitem"
                    className="conversation-composer-plus-item"
                    disabled={disabled || fileUpload.disabled}
                    onMouseDown={keepKeyboard}
                    onClick={() => {
                      setPlusOpen(false)
                      fileInputRef.current?.click()
                    }}
                  >
                    <PaperclipIcon size={15} />
                    <span>{t('agent.composer.addFiles')}</span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="conversation-composer-plus-item"
                    disabled={disabled}
                    onMouseDown={keepKeyboard}
                    onClick={() => {
                      setPlusOpen(false)
                      setDismissedMentionAt(null)
                      setMentionPickerManual(true)
                    }}
                  >
                    <AtSignIcon size={15} />
                    <span>{t('swarm.chat.mentionMember')}</span>
                  </button>
                </div>
              )}
            </div>
          ) : (
            <>
              {fileUpload && (
                <button
                  type="button"
                  className="tt-pill ico"
                  aria-label={t('agent.composer.addFiles')}
                  title={t('agent.composer.addFiles')}
                  disabled={disabled || fileUpload.disabled}
                  onMouseDown={keepKeyboard}
                  onClick={() => fileInputRef.current?.click()}
                >
                  <PaperclipIcon size={15} />
                </button>
              )}
              {mentions && mentions.length > 0 && (
                <button
                  type="button"
                  className={`tt-pill ico${mentionActive ? ' on' : ''}`}
                  aria-label={t('swarm.chat.mentionMember')}
                  title={t('swarm.chat.mentionMember')}
                  aria-expanded={mentionActive}
                  disabled={disabled}
                  onMouseDown={keepKeyboard}
                  onClick={() => {
                    setDismissedMentionAt(null)
                    setMentionPickerManual(open => !open)
                  }}
                >
                  <AtSignIcon size={15} />
                </button>
              )}
            </>
          )}
          {modeSlot}
          {leading}
        </div>

        <div className="conversation-composer-settings">
          {showModelPicker ? settings : null}
        </div>

        <div className="tt-cend conversation-composer-end">
          {voiceNode}
          {stop && !stopOnly && (
            <button
              type="button"
              className="tt-pill ico"
              aria-label={stop.label}
              disabled={stop.disabled}
              onMouseDown={keepKeyboard}
              onClick={stop.onClick}
            >
              <StopIcon size={14} />
            </button>
          )}
          {stopOnly ? (
            <button
              type="button"
              className={`tt-send stop${stop?.force ? ' force' : ''}`}
              aria-label={stop!.label}
              disabled={stop!.disabled}
              onMouseDown={keepKeyboard}
              onClick={stop!.onClick}
            >
              <StopIcon size={14} />
            </button>
          ) : (
            <button
              type="submit"
              className="tt-send"
              aria-label={send.label}
              aria-busy={send.pending || undefined}
              disabled={sendDisabled}
              onMouseDown={keepKeyboard}
            >
              {send.pending ? <Spin size="small" /> : send.icon || <ArrowUp size={16} />}
            </button>
          )}
        </div>
      </div>
    </form>
  )
}
