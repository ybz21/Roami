// @vitest-environment jsdom
import { useState } from 'react'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import ConversationComposer, {
  type ComposerAttachmentItem,
  type ComposerMentionCandidate,
} from './ConversationComposer'

const layout = vi.hoisted(() => ({ phone: false, landscape: false, coarse: false }))
vi.mock('../../layout', () => ({ useLayout: () => layout }))
vi.mock('./VoiceInput', () => ({
  default: ({ onResult, scope }: { onResult: (text: string) => void; scope?: string }) => (
    <button type="button" data-testid="mock-voice-btn" data-scope={scope} onClick={() => onResult('dictated note')}>
      Voice
    </button>
  ),
}))
vi.mock('antd', () => ({
  Input: {
    TextArea: ({ autoSize: _auto, variant: _variant, ...props }: any) => <textarea {...props} />,
  },
  Spin: () => <span role="progressbar" />,
}))

afterEach(() => {
  cleanup()
  layout.phone = false
})

const show = (extra: any = {}) => {
  const send = vi.fn()
  const stop = vi.fn()
  const onKeyDown = vi.fn()
  const page = render(
    <ConversationComposer
      value="Keep this draft"
      onChange={vi.fn()}
      label="Message"
      placeholder="Message"
      send={{ label: 'Send', onClick: send }}
      onKeyDown={onKeyDown}
      {...extra}
    />,
  )
  return { ...page, send, stop, onKeyDown }
}

it('submits on desktop Enter, while composition and Shift+Enter preserve the draft', () => {
  const page = show()
  const input = screen.getByRole('textbox')
  fireEvent.compositionStart(input)
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(page.send).not.toHaveBeenCalled()
  fireEvent.compositionEnd(input)
  fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 })
  fireEvent.keyDown(input, { key: 'Enter', shiftKey: true })
  expect(page.send).not.toHaveBeenCalled()
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(page.send).toHaveBeenCalledTimes(1)
})

it('keeps phone Enter as a newline even when command suggestions are open', () => {
  layout.phone = true
  const page = show()
  fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Enter' })
  expect(page.onKeyDown).not.toHaveBeenCalled()
  expect(page.send).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(page.send).toHaveBeenCalledTimes(1)
})

it('shows stop in the primary position when empty and retains both actions with a draft', () => {
  const stop = vi.fn()
  const send = vi.fn()
  const props = {
    value: '',
    onChange: vi.fn(),
    label: 'Message',
    placeholder: 'Message',
    send: { label: 'Send', onClick: send },
    stop: { label: 'Stop', onClick: stop },
  }
  const page = render(<ConversationComposer {...props} />)
  expect(screen.queryByRole('button', { name: 'Send' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  expect(stop).toHaveBeenCalledTimes(1)
  page.rerender(<ConversationComposer {...props} value="Continue with this" />)
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(send).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('button', { name: 'Stop' })).toBeTruthy()
})

it('allows attachment-only messages and keeps settings independent from form submission', () => {
  const mode = vi.fn()
  const page = show({
    value: '',
    hasAttachments: true,
    leading: <button type="button" onClick={mode}>Mode</button>,
  })
  fireEvent.click(screen.getByRole('button', { name: 'Mode' }))
  expect(mode).toHaveBeenCalledTimes(1)
  expect(page.send).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(page.send).toHaveBeenCalledTimes(1)
})

it('hides model picker when showModelPicker is false while preserving it by default', () => {
  const { rerender } = render(
    <ConversationComposer
      value="hello"
      onChange={vi.fn()}
      label="Message"
      placeholder="Message"
      settings={<button type="button">Model Picker</button>}
      send={{ label: 'Send', onClick: vi.fn() }}
    />,
  )
  expect(screen.getByRole('button', { name: 'Model Picker' })).toBeTruthy()

  rerender(
    <ConversationComposer
      value="hello"
      onChange={vi.fn()}
      label="Message"
      placeholder="Message"
      showModelPicker={false}
      settings={<button type="button">Model Picker</button>}
      send={{ label: 'Send', onClick: vi.fn() }}
    />,
  )
  expect(screen.queryByRole('button', { name: 'Model Picker' })).toBeNull()
})

it('supports @mention autocomplete with keyboard navigation and quick @ trigger button', () => {
  const candidates: ComposerMentionCandidate[] = [
    { id: 'all', name: 'all', handle: 'all', hint: 'Everyone' },
    { id: 'm1', name: 'Main', handle: 'Main', executor: 'claude', hint: 'Lead' },
    { id: 'm2', name: 'Analyst', handle: 'Analyst', executor: 'codex', hint: 'Member' },
  ]
  const send = vi.fn()

  function Harness() {
    const [val, setVal] = useState('')
    return (
      <ConversationComposer
        value={val}
        onChange={setVal}
        label="Group"
        placeholder="Group"
        showModelPicker={false}
        mentions={candidates}
        send={{ label: 'Send', onClick: send }}
      />
    )
  }

  render(<Harness />)
  const input = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Group' })

  // Type @ to trigger mention listbox
  fireEvent.change(input, { target: { value: 'Hi @', selectionStart: 4 } })
  const listbox = screen.getByRole('listbox')
  expect(listbox).toBeTruthy()

  // ArrowDown moves from @all -> @Main, Enter selects @Main without submitting
  fireEvent.keyDown(input, { key: 'ArrowDown' })
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(input.value).toBe('Hi @Main ')
  expect(send).not.toHaveBeenCalled()

  // Quick @ button toggles listbox and inserts selected candidate
  fireEvent.click(screen.getByRole('button', { name: 'swarm.chat.mentionMember' }))
  fireEvent.click(screen.getByRole('option', { name: /@Analyst/ }))
  expect(input.value).toBe('Hi @Main @Analyst ')
})

it('handles unified file uploads, attachment chips, removal, and voice transcription insertion', async () => {
  const uploadMock = vi.fn().mockResolvedValue({
    dir: '/workspace/demo',
    saved: ['/workspace/demo/brief.md'],
  })
  const send = vi.fn()

  function Harness() {
    const [val, setVal] = useState('')
    const [items, setItems] = useState<ComposerAttachmentItem[]>([])
    return (
      <ConversationComposer
        value={val}
        onChange={setVal}
        label="Swarm"
        placeholder="Swarm"
        showModelPicker={false}
        fileUpload={{
          directory: '/workspace/demo',
          items,
          onItemsChange: setItems,
          onUpload: uploadMock,
        }}
        voiceConfig={{ scope: 'swarm-v2:test' }}
        send={{ label: 'Send', onClick: send }}
      />
    )
  }

  const { container } = render(<Harness />)
  const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
  const file = new File(['hello'], 'brief.md', { type: 'text/markdown' })
  fireEvent.change(fileInput, { target: { files: [file] } })

  await waitFor(() => {
    expect(uploadMock).toHaveBeenCalledWith('/workspace/demo', [file])
    expect(screen.getByText('brief.md')).toBeTruthy()
  })

  // Attachment-only submission is enabled
  const sendBtn = screen.getByRole<HTMLButtonElement>('button', { name: 'Send' })
  expect(sendBtn.disabled).toBe(false)
  fireEvent.click(sendBtn)
  expect(send).toHaveBeenCalledTimes(1)

  // Remove attachment chip disables empty send
  fireEvent.click(screen.getByRole('button', { name: 'agent.composer.removeFile' }))
  expect(screen.queryByText('brief.md')).toBeNull()

  // Voice button appends recognized text
  fireEvent.click(screen.getByTestId('mock-voice-btn'))
  expect(screen.getByRole<HTMLTextAreaElement>('textbox').value).toBe('dictated note ')
})

it('cancels pending mention rAF and ignores late upload callbacks after unmount (P2-6)', async () => {
  let resolveUpload!: (value: { dir: string; saved: string[] }) => void
  const uploadMock = vi.fn(() => new Promise<{ dir: string; saved: string[] }>(resolve => {
    resolveUpload = resolve
  }))
  const onItemsChange = vi.fn()
  const onError = vi.fn()
  const cancelSpy = vi.spyOn(window, 'cancelAnimationFrame')

  const { container, unmount } = render(
    <ConversationComposer
      value="Hi @"
      onChange={vi.fn()}
      label="Swarm"
      placeholder="Swarm"
      showModelPicker={false}
      mentions={[{ id: 'm1', name: 'Main', handle: 'Main' }]}
      fileUpload={{
        directory: '/workspace/demo',
        items: [],
        onItemsChange,
        onUpload: uploadMock,
        onError,
      }}
      send={{ label: 'Send', onClick: vi.fn() }}
    />,
  )

  // Trigger mention selection via unified + menu (schedules rAF) and start an upload
  fireEvent.click(screen.getByRole('button', { name: 'agent.composer.more' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'swarm.chat.mentionMember' }))
  fireEvent.click(screen.getByRole('option', { name: /@Main/ }))

  const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
  const file = new File(['data'], 'late.md', { type: 'text/markdown' })
  fireEvent.change(fileInput, { target: { files: [file] } })
  expect(onItemsChange).toHaveBeenCalledTimes(1)

  // Unmount before rAF fires and before upload resolves
  unmount()
  expect(cancelSpy).toHaveBeenCalled()

  resolveUpload({ dir: '/workspace/demo', saved: ['/workspace/demo/late.md'] })
  await Promise.resolve()
  await Promise.resolve()

  // No late state updates after unmount
  expect(onItemsChange).toHaveBeenCalledTimes(1)
  expect(onError).not.toHaveBeenCalled()
  cancelSpy.mockRestore()
})
