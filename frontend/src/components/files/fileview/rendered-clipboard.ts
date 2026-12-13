// Extract and copy rendered preview content as rich HTML + readable plain text.

export interface RenderedClipboardPayload {
  html: string
  text: string
}

const SKIP_ELEMENTS = new Set(['SCRIPT', 'NOSCRIPT', 'STYLE', 'BUTTON'])
const BLOCK_ELEMENTS = new Set([
  'ADDRESS', 'ARTICLE', 'ASIDE', 'BLOCKQUOTE', 'DD', 'DETAILS', 'DIALOG', 'DIV', 'DL', 'DT',
  'FIELDSET', 'FIGCAPTION', 'FIGURE', 'FOOTER', 'FORM', 'H1', 'H2', 'H3', 'H4', 'H5', 'H6',
  'HEADER', 'HGROUP', 'HR', 'LI', 'MAIN', 'NAV', 'OL', 'P', 'PRE', 'SECTION', 'TABLE', 'UL',
])
const TABLE_BORDER_STYLE = 'border: 1px solid #d0d7de; padding: 4px 8px; text-align: left;'

function keepAttributes(el: Element, allowed: readonly string[]) {
  for (const name of Array.from(el.attributes, (attr) => attr.name)) {
    if (!allowed.includes(name.toLowerCase())) el.removeAttribute(name)
  }
}

function isSvgNode(node: Element): boolean {
  return node.tagName.toLowerCase() === 'svg' || node.namespaceURI === 'http://www.w3.org/2000/svg'
}

function sanitizeNode(node: Element, preserveInlineStyles: boolean) {
  if (isSvgNode(node)) return

  const tag = node.tagName
  if (tag === 'A') {
    const href = node.getAttribute('href')
    keepAttributes(node, preserveInlineStyles ? ['href', 'title', 'style'] : ['href', 'title'])
    if (href && /^javascript:/i.test(href.trim())) node.removeAttribute('href')
  } else if (tag === 'IMG') {
    keepAttributes(node, preserveInlineStyles ? ['src', 'alt', 'title', 'width', 'height', 'style'] : ['src', 'alt', 'title', 'width', 'height'])
  } else if (tag === 'TD' || tag === 'TH') {
    keepAttributes(node, preserveInlineStyles ? ['colspan', 'rowspan', 'align', 'style'] : ['colspan', 'rowspan', 'align'])
    if (!preserveInlineStyles) node.setAttribute('style', TABLE_BORDER_STYLE)
  } else if (tag === 'TABLE') {
    keepAttributes(node, preserveInlineStyles ? ['style'] : [])
    if (!preserveInlineStyles) node.setAttribute('style', 'border-collapse: collapse;')
  } else if (tag === 'OL') {
    keepAttributes(node, preserveInlineStyles ? ['start', 'type', 'style'] : ['start', 'type'])
  } else if (tag === 'INPUT') {
    const checked = (node as HTMLInputElement).checked
    keepAttributes(node, ['type', 'checked', 'disabled'])
    if (checked) node.setAttribute('checked', '')
    else node.removeAttribute('checked')
  } else {
    keepAttributes(node, preserveInlineStyles ? ['style'] : [])
  }

  if (preserveInlineStyles) {
    const style = node.getAttribute('style')
    if (style && style.includes('var(--')) node.removeAttribute('style')
  }
}

function resolveLiveUrls(source: HTMLElement, clone: HTMLElement) {
  const srcLinks = source.querySelectorAll('a[href]')
  const dstLinks = clone.querySelectorAll('a[href]')
  for (let i = 0; i < Math.min(srcLinks.length, dstLinks.length); i++) {
    const resolved = (srcLinks[i] as HTMLAnchorElement).href
    if (resolved) dstLinks[i].setAttribute('href', resolved)
  }
  const srcImages = source.querySelectorAll('img[src]')
  const dstImages = clone.querySelectorAll('img[src]')
  for (let i = 0; i < Math.min(srcImages.length, dstImages.length); i++) {
    const resolved = (srcImages[i] as HTMLImageElement).src
    if (resolved) dstImages[i].setAttribute('src', resolved)
  }
}

function cleanRenderedTree(root: HTMLElement, preserveInlineStyles: boolean): HTMLElement {
  const clone = root.cloneNode(true) as HTMLElement
  resolveLiveUrls(root, clone)

  // Drop scripts, styles, and UI controls such as CodeBox copy buttons.
  for (const el of Array.from(clone.querySelectorAll('script, noscript, style, button, .cc-copy'))) {
    el.remove()
  }

  // Unwrap CodeBox wrappers and flatten highlight.js spans into clean <pre><code>.
  for (const box of Array.from(clone.querySelectorAll('.cc-codebox'))) {
    const pre = box.querySelector('pre')
    if (!pre) {
      box.remove()
      continue
    }
    const code = pre.querySelector('code')
    if (code) {
      code.textContent = (code.textContent ?? '').replace(/\n$/, '')
      code.removeAttribute('class')
      code.removeAttribute('style')
    }
    pre.removeAttribute('class')
    pre.removeAttribute('style')
    box.replaceWith(pre)
  }

  for (const el of Array.from(clone.querySelectorAll('*'))) {
    sanitizeNode(el, preserveInlineStyles)
  }

  // Unwrap redundant single wrapper <div>s (e.g. MarkdownImpl's root container).
  let unwrapped: HTMLElement = clone
  while (
    unwrapped.children.length === 1 &&
    unwrapped.firstElementChild?.tagName === 'DIV' &&
    Array.from(unwrapped.childNodes).every((n) => n.nodeType !== Node.TEXT_NODE || !(n.textContent || '').trim())
  ) {
    unwrapped = unwrapped.firstElementChild as HTMLElement
  }
  return unwrapped
}

function collapseInlineSpaces(text: string): string {
  return text.replace(/\s+/g, ' ')
}

function inlineText(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return collapseInlineSpaces(node.textContent || '')
  if (node.nodeType !== Node.ELEMENT_NODE) return ''
  const el = node as Element
  if (SKIP_ELEMENTS.has(el.tagName) || isSvgNode(el)) return ''
  if (el.tagName === 'BR') return '\n'
  if (el.tagName === 'IMG') return el.getAttribute('alt') || ''
  if (el.tagName === 'INPUT' && (el as HTMLInputElement).type === 'checkbox') {
    return (el as HTMLInputElement).checked ? '[x] ' : '[ ] '
  }
  if (el.tagName === 'PRE') return el.textContent || ''
  let out = ''
  for (const child of Array.from(el.childNodes)) out += inlineText(child)
  return out
}

function cleanLine(text: string): string {
  return text
    .split('\n')
    .map((line) => line.replace(/[ \t]+/g, ' ').trim())
    .join('\n')
    .trim()
}

function tableToText(table: Element): string {
  const rows: string[] = []
  for (const tr of Array.from(table.querySelectorAll('tr'))) {
    if (tr.closest('table') !== table) continue
    const cells = Array.from(tr.children)
      .filter((c) => c.tagName === 'TH' || c.tagName === 'TD')
      .map((cell) => cleanLine(inlineText(cell)).replace(/\n+/g, ' '))
    if (cells.length) rows.push(cells.join('\t'))
  }
  return rows.join('\n')
}

function listItemToText(li: Element, prefix: string, depth: number): string {
  const indent = '  '.repeat(depth)
  const firstCheckbox = li.querySelector(':scope > input[type="checkbox"], :scope > p:first-child > input[type="checkbox"]')
  const marker = firstCheckbox ? indent : indent + prefix
  const lines: string[] = []
  let inlineBuf = ''

  const flushInline = () => {
    const cleaned = cleanLine(inlineBuf)
    inlineBuf = ''
    if (!cleaned) return
    if (lines.length === 0) lines.push(marker + cleaned)
    else lines.push(indent + '  ' + cleaned)
  }

  for (const child of Array.from(li.childNodes)) {
    if (child.nodeType === Node.ELEMENT_NODE) {
      const el = child as Element
      if (el.tagName === 'UL' || el.tagName === 'OL') {
        flushInline()
        const nested = listToText(el, depth + 1)
        if (nested) lines.push(nested)
        continue
      }
      if (BLOCK_ELEMENTS.has(el.tagName)) {
        flushInline()
        const block = elementToText(el, depth + 1)
        if (block) {
          if (lines.length === 0) lines.push(marker + block)
          else lines.push(block.split('\n').map((l) => indent + '  ' + l).join('\n'))
        }
        continue
      }
    }
    inlineBuf += inlineText(child)
  }
  flushInline()
  return lines.join('\n')
}

function listToText(list: Element, depth: number): string {
  const ordered = list.tagName === 'OL'
  const startAttr = ordered ? Number.parseInt(list.getAttribute('start') || '1', 10) : 1
  let index = Number.isFinite(startAttr) ? startAttr : 1
  const items: string[] = []
  for (const child of Array.from(list.children)) {
    if (child.tagName !== 'LI') continue
    const prefix = ordered ? `${index++}. ` : '• '
    const itemText = listItemToText(child, prefix, depth)
    if (itemText) items.push(itemText)
  }
  return items.join('\n')
}

function elementToText(el: Element, depth = 0): string {
  if (SKIP_ELEMENTS.has(el.tagName) || isSvgNode(el)) return ''
  if (el.tagName === 'HR') return '---'
  if (el.tagName === 'PRE') return (el.textContent || '').replace(/\n$/, '')
  if (el.tagName === 'TABLE') return tableToText(el)
  if (el.tagName === 'UL' || el.tagName === 'OL') return listToText(el, depth)

  const blocks: string[] = []
  let inlineBuf = ''
  const flushInline = () => {
    const cleaned = cleanLine(inlineBuf)
    inlineBuf = ''
    if (cleaned) blocks.push(cleaned)
  }

  for (const child of Array.from(el.childNodes)) {
    if (child.nodeType === Node.ELEMENT_NODE && BLOCK_ELEMENTS.has((child as Element).tagName)) {
      flushInline()
      const block = elementToText(child as Element, depth)
      if (block) blocks.push(block)
    } else {
      inlineBuf += inlineText(child)
    }
  }
  flushInline()
  return blocks.join('\n\n')
}

export function extractRenderedClipboard(
  root: HTMLElement,
  options?: { preserveInlineStyles?: boolean },
): RenderedClipboardPayload | null {
  const preserveInlineStyles = !!options?.preserveInlineStyles
  const cleaned = cleanRenderedTree(root, preserveInlineStyles)
  const html = cleaned.innerHTML.trim()
  const text = elementToText(cleaned).replace(/\n{3,}/g, '\n\n').trim()
  if (!html && !text) return null
  return { html, text }
}

function copyHtmlWithExecCommand(html: string, text: string): boolean {
  let handled = false
  const onCopy = (event: ClipboardEvent) => {
    if (!event.clipboardData) return
    event.preventDefault()
    event.clipboardData.setData('text/html', html)
    event.clipboardData.setData('text/plain', text)
    handled = true
  }

  const host = document.createElement('div')
  host.innerHTML = html
  host.style.position = 'fixed'
  host.style.left = '-9999px'
  host.style.top = '0'
  host.style.opacity = '0'
  host.style.pointerEvents = 'none'
  host.style.userSelect = 'text'
  host.style.color = 'initial'
  host.style.background = 'initial'
  host.setAttribute('aria-hidden', 'true')
  document.body.appendChild(host)

  const selection = window.getSelection()
  const savedRanges: Range[] = []
  if (selection) {
    for (let i = 0; i < selection.rangeCount; i++) {
      savedRanges.push(selection.getRangeAt(i).cloneRange())
    }
    const range = document.createRange()
    range.selectNodeContents(host)
    selection.removeAllRanges()
    selection.addRange(range)
  }

  document.addEventListener('copy', onCopy, true)
  let ok = false
  try {
    ok = document.execCommand('copy')
  } catch {
    ok = false
  } finally {
    document.removeEventListener('copy', onCopy, true)
    if (selection) {
      selection.removeAllRanges()
      for (const range of savedRanges) selection.addRange(range)
    }
    host.remove()
  }
  return ok || handled
}

export async function copyPlainClipboard(text: string): Promise<boolean> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Fall through to textarea copy fallback.
    }
  }
  const field = document.createElement('textarea')
  field.value = text
  field.style.position = 'fixed'
  field.style.opacity = '0'
  document.body.appendChild(field)
  let copied = false
  try {
    field.select()
    copied = document.execCommand('copy')
  } catch {
    copied = false
  } finally {
    field.remove()
  }
  return copied
}

export async function copyRenderedClipboard(payload: RenderedClipboardPayload): Promise<boolean> {
  if (navigator.clipboard?.write && typeof ClipboardItem !== 'undefined') {
    try {
      const item = new ClipboardItem({
        'text/html': new Blob([payload.html], { type: 'text/html' }),
        'text/plain': new Blob([payload.text], { type: 'text/plain' }),
      })
      await navigator.clipboard.write([item])
      return true
    } catch {
      // Fall through to execCommand('copy') rich-text fallback.
    }
  }
  if (copyHtmlWithExecCommand(payload.html, payload.text)) return true
  return copyPlainClipboard(payload.text)
}
