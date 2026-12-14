// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { copyPlainClipboard, copyRenderedClipboard, extractRenderedClipboard } from './rendered-clipboard'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

describe('extractRenderedClipboard', () => {
  it('extracts clean rich HTML and readable plain text from rendered markdown DOM', () => {
    const root = document.createElement('div')
    root.innerHTML = `
      <div style="font-size: 13.5px; line-height: 1.55;">
        <h1 style="font-size: 18px; font-weight: 700;">本周工作 (12/7 - 12/13)</h1>
        <h2 style="font-size: 16px;">本周大事</h2>
        <ul style="margin: 4px 0; padding-left: 20px;">
          <li style="margin: 2px 0;"><strong>Blade Agent</strong> 推进核心服务 Go 化。</li>
          <li style="margin: 2px 0;">完成部署补齐，查看 <a href="/docs/guide.md" target="_blank" style="color: var(--accent);">文档</a>。</li>
        </ul>
        <ol start="3">
          <li>第一步</li>
          <li>第二步</li>
        </ol>
      </div>
    `
    document.body.appendChild(root)

    const payload = extractRenderedClipboard(root)
    expect(payload).not.toBeNull()
    expect(payload!.html).not.toContain('var(--')
    expect(payload!.html).not.toContain('font-size: 13.5px')
    expect(payload!.html).toContain('<h1>本周工作 (12/7 - 12/13)</h1>')
    expect(payload!.html).toContain('<strong>Blade Agent</strong>')
    expect(payload!.html).toContain(`href="${window.location.origin}/docs/guide.md"`)
    expect(payload!.html).toContain('<ol start="3">')

    expect(payload!.text).toBe([
      '本周工作 (12/7 - 12/13)',
      '',
      '本周大事',
      '',
      '• Blade Agent 推进核心服务 Go 化。',
      '• 完成部署补齐，查看 文档。',
      '',
      '3. 第一步',
      '4. 第二步',
    ].join('\n'))
  })

  it('strips CodeBox copy buttons and highlight spans while preserving code formatting', () => {
    const root = document.createElement('div')
    root.innerHTML = `
      <div>
        <p>示例：</p>
        <div class="cc-codebox" style="position: relative;">
          <button class="cc-copy" title="复制">复制</button>
          <pre style="background: var(--bg-base); color: var(--text-bright);"><code class="hljs language-ts"><span class="hljs-keyword">const</span> a = 1;\n<span class="hljs-keyword">const</span> b = 2;\n</code></pre>
        </div>
      </div>
    `
    document.body.appendChild(root)

    const payload = extractRenderedClipboard(root)
    expect(payload).not.toBeNull()
    expect(payload!.html).not.toContain('cc-copy')
    expect(payload!.html).not.toContain('复制')
    expect(payload!.html).not.toContain('hljs')
    expect(payload!.html).toContain('<pre><code>const a = 1;\nconst b = 2;</code></pre>')
    expect(payload!.text).toBe('示例：\n\nconst a = 1;\nconst b = 2;')
  })

  it('handles tables, task lists, nested lists, and skips SVG text noise', () => {
    const root = document.createElement('div')
    root.innerHTML = `
      <div>
        <table>
          <thead><tr><th>项目</th><th>状态</th></tr></thead>
          <tbody><tr><td>Go 迁移</td><td>完成</td></tr></tbody>
        </table>
        <ul>
          <li><input type="checkbox" checked disabled> 已完成项</li>
          <li><input type="checkbox" disabled> 待办项
            <ul><li>子项</li></ul>
          </li>
        </ul>
        <div class="mermaid-rendered"><svg viewBox="0 0 10 10"><style>.node{fill:red}</style><text>A</text></svg></div>
      </div>
    `
    document.body.appendChild(root)

    const payload = extractRenderedClipboard(root)
    expect(payload).not.toBeNull()
    expect(payload!.html).toContain('border-collapse: collapse;')
    expect(payload!.html).toContain('<svg viewBox="0 0 10 10">')
    expect(payload!.text).toBe([
      '项目\t状态',
      'Go 迁移\t完成',
      '',
      '[x] 已完成项',
      '[ ] 待办项',
      '  • 子项',
    ].join('\n'))
  })

  it('removes scripts and var(--) inline styles in preserveInlineStyles mode', () => {
    const root = document.createElement('div')
    root.innerHTML = `
      <h1 style="color: #222;">Report</h1>
      <p style="color: var(--text-dim);">Summary</p>
      <script>alert(1)</script>
    `
    document.body.appendChild(root)

    const payload = extractRenderedClipboard(root, { preserveInlineStyles: true })
    expect(payload).not.toBeNull()
    expect(payload!.html).not.toContain('<script')
    expect(payload!.html).toContain('style="color: #222;"')
    expect(payload!.html).not.toContain('var(--text-dim)')
    expect(payload!.text).toBe('Report\n\nSummary')
  })
})

function readBlob(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(reader.error)
    reader.readAsText(blob)
  })
}

describe('copyRenderedClipboard', () => {
  it('writes both text/html and text/plain via ClipboardItem when available', async () => {
    const write = vi.fn(async () => {})
    class FakeClipboardItem {
      data: Record<string, Blob>
      constructor(data: Record<string, Blob>) { this.data = data }
    }
    vi.stubGlobal('ClipboardItem', FakeClipboardItem)
    Object.defineProperty(navigator, 'clipboard', { value: { write }, configurable: true })

    const ok = await copyRenderedClipboard({ html: '<h1>Title</h1>', text: 'Title' })
    expect(ok).toBe(true)
    expect(write).toHaveBeenCalledTimes(1)
    const [items] = write.mock.calls[0] as unknown as [[FakeClipboardItem]]
    expect(items[0].data['text/html'].type).toBe('text/html')
    expect(items[0].data['text/plain'].type).toBe('text/plain')
    expect(await readBlob(items[0].data['text/html'])).toBe('<h1>Title</h1>')
    expect(await readBlob(items[0].data['text/plain'])).toBe('Title')
  })

  it('falls back to execCommand copy event with html + plain data and restores selection', async () => {
    Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true })

    const para = document.createElement('p')
    para.textContent = 'existing selection'
    document.body.appendChild(para)
    const initialRange = document.createRange()
    initialRange.selectNodeContents(para)
    const selection = window.getSelection()!
    selection.removeAllRanges()
    selection.addRange(initialRange)

    const written: Record<string, string> = {}
    const execCommand = vi.fn((cmd: string) => {
      if (cmd !== 'copy') return false
      const ev = new Event('copy', { bubbles: true, cancelable: true }) as ClipboardEvent
      Object.defineProperty(ev, 'clipboardData', {
        value: { setData: (type: string, value: string) => { written[type] = value } },
      })
      document.dispatchEvent(ev)
      return true
    })
    Object.defineProperty(document, 'execCommand', { value: execCommand, configurable: true })

    const ok = await copyRenderedClipboard({ html: '<p><strong>Hi</strong></p>', text: 'Hi' })
    expect(ok).toBe(true)
    expect(written['text/html']).toBe('<p><strong>Hi</strong></p>')
    expect(written['text/plain']).toBe('Hi')
    expect(window.getSelection()?.toString()).toBe('existing selection')
  })

  it('falls back to plain text clipboard when rich copy fails', async () => {
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    Object.defineProperty(document, 'execCommand', { value: vi.fn(() => false), configurable: true })

    const ok = await copyRenderedClipboard({ html: '<p>Hi</p>', text: 'Hi' })
    expect(ok).toBe(true)
    expect(writeText).toHaveBeenCalledWith('Hi')
  })
})

describe('copyPlainClipboard', () => {
  it('writes plain text via navigator.clipboard.writeText', async () => {
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })

    expect(await copyPlainClipboard('# raw markdown')).toBe(true)
    expect(writeText).toHaveBeenCalledWith('# raw markdown')
  })
})
