// @vitest-environment jsdom
import { App as AntApp } from 'antd'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { WorkspaceStateStore } from '../../../workspace-state'
import { I18nProvider } from '../../../i18n'
import { FileWorkspaceStateProvider } from '../file-workspace-state'
import { api } from '../../../api'
import { FileView } from './FileView'

const SAMPLE_MD = [
  '# 本周工作 (12/7 - 12/13)',
  '',
  '## 本周大事',
  '',
  '- **Blade Agent** 推进核心服务 Go 化。',
  '- 完成部署补齐。',
  '',
  '```ts',
  'const done = true',
  '```',
].join('\n')

vi.mock('../../../api', () => ({ api: vi.fn() }))
vi.mock('../../../agent-registry', () => ({ useRegisteredAgents: () => [] }))
vi.mock('../../../theme', () => ({ useThemeMode: () => ({ mode: 'dark' }) }))
vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: false, size: 'desktop', pointer: 'fine' }) }))
vi.mock('../../markdown/Markdown', () => import('../../markdown/MarkdownImpl'))
vi.mock('./CodeView', () => ({ CodeView: ({ value }: any) => <textarea aria-label="editor" value={value} readOnly /> }))

function readBlob(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(reader.error)
    reader.readAsText(blob)
  })
}

class FakeClipboardItem {
  data: Record<string, Blob>
  constructor(data: Record<string, Blob>) { this.data = data }
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

beforeEach(() => {
  localStorage.setItem('ttmux-locale', 'zh-CN')
  vi.mocked(api).mockReset()
  vi.mocked(api).mockResolvedValue({ data: { content: SAMPLE_MD, mtime: 1 } })
})

it('copies rendered HTML and readable plain text when clicking copy in markdown preview mode', async () => {
  const write = vi.fn(async () => {})
  const writeText = vi.fn(async () => {})
  vi.stubGlobal('ClipboardItem', FakeClipboardItem)
  Object.defineProperty(navigator, 'clipboard', { value: { write, writeText }, configurable: true })

  const memory = new WorkspaceStateStore().scope('files')
  render(
    <I18nProvider>
      <AntApp>
        <FileWorkspaceStateProvider scope={memory}>
          <FileView path="/workspace/周报-2026-12-07.md" accent="var(--accent)" inline tabbed forcePreview onClose={() => {}} onOpenPath={() => {}} />
        </FileWorkspaceStateProvider>
      </AntApp>
    </I18nProvider>,
  )

  await screen.findByRole('heading', { name: '本周工作 (12/7 - 12/13)' })
  fireEvent.click(screen.getByRole('button', { name: '复制渲染内容' }))

  await waitFor(() => expect(write).toHaveBeenCalledTimes(1))
  expect(writeText).not.toHaveBeenCalled()

  const [items] = write.mock.calls[0] as unknown as [[FakeClipboardItem]]
  const html = await readBlob(items[0].data['text/html'])
  const text = await readBlob(items[0].data['text/plain'])

  expect(html).toContain('<h1>本周工作 (12/7 - 12/13)</h1>')
  expect(html).toContain('<strong>Blade Agent</strong>')
  expect(html).toContain('<pre><code>const done = true</code></pre>')
  expect(html).not.toContain('cc-copy')
  expect(html).not.toContain('var(--')

  expect(text).toContain('本周工作 (12/7 - 12/13)')
  expect(text).toContain('• Blade Agent 推进核心服务 Go 化。')
  expect(text).toContain('const done = true')
  expect(text).not.toContain('##')
  expect(text).not.toContain('**')
  expect(text).not.toContain('复制')
})

it('copies raw markdown source when clicking copy in markdown source mode', async () => {
  const write = vi.fn(async () => {})
  const writeText = vi.fn(async () => {})
  vi.stubGlobal('ClipboardItem', FakeClipboardItem)
  Object.defineProperty(navigator, 'clipboard', { value: { write, writeText }, configurable: true })

  const memory = new WorkspaceStateStore().scope('files')
  render(
    <I18nProvider>
      <AntApp>
        <FileWorkspaceStateProvider scope={memory}>
          <FileView path="/workspace/周报-2026-12-07.md" accent="var(--accent)" inline tabbed onClose={() => {}} onOpenPath={() => {}} />
        </FileWorkspaceStateProvider>
      </AntApp>
    </I18nProvider>,
  )

  await screen.findByRole('textbox', { name: 'editor' })
  fireEvent.click(screen.getByRole('button', { name: '复制文件内容' }))

  await waitFor(() => expect(writeText).toHaveBeenCalledWith(SAMPLE_MD))
  expect(write).not.toHaveBeenCalled()
})
