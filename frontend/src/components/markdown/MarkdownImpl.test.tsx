// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import Markdown from './MarkdownImpl'
import { RestrictedMarkdown } from './markdown-resource-policy'
import { setCurrentNode } from '../cluster/node-url'
import { resetStack, stackSize } from '../shell/useBackDismiss'

const device = vi.hoisted(() => ({ phone: true }))
vi.mock('../../layout', () => ({ useLayout: () => device }))
vi.mock('../files/fileview/FileView', () => ({ FileView: ({ path }: { path: string }) => <div data-testid="file-view">{path}</div> }))
vi.mock('../documents/DocumentPreview', async importOriginal => ({ ...await importOriginal<any>(), default: ({ src, name }: { src: string; name: string }) => <div data-testid="document-preview" data-src={src}>{name}</div> }))

beforeEach(() => { vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, headers: new Headers() }))) })
afterEach(() => { cleanup(); resetStack(); device.phone = true; setCurrentNode(null); vi.unstubAllGlobals() })

const show = (href = '/api/file/serve/tmp/demo.html', onLinkClick?: (href: string, event: React.MouseEvent<HTMLAnchorElement>) => void) => render(
  <I18nProvider><Markdown onLinkClick={onLinkClick}>{`[demo](${href})`}</Markdown></I18nProvider>,
)

describe('Markdown mobile file navigation', () => {
  it('can render private reviews without loading model-authored image URLs', () => {
    const content = 'Review evidence.\n\n![untrusted image](https://example.invalid/image?evidence=private)'
    const { container } = render(<I18nProvider><Markdown allowImages={false}>{content}</Markdown></I18nProvider>)
    expect(screen.getByText('Review evidence.')).toBeTruthy()
    expect(container.querySelector('img')).toBeNull()
  })
  it('previews PDF and PPTX artifacts and keeps a named download on the originating node', async () => {
    vi.mocked(fetch).mockResolvedValueOnce(new Response(JSON.stringify({ data: { id: 'report', name: '架构.pptx', mimeType: 'application/vnd.openxmlformats-officedocument.presentationml.presentation', sizeBytes: 512 } }), { headers: { 'Content-Type': 'application/json' } }))
    show('/n/other/api/agent/artifacts/report/content')
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    const preview = await screen.findByTestId('document-preview')
    expect(preview.textContent).toBe('架构.pptx')
    expect(preview.getAttribute('data-src')).toContain('/n/other/api/agent/artifacts/report/content')
    const download = screen.getByRole('link', { name: /下载|Download/ })
    expect(download.getAttribute('download')).toBe('架构.pptx')
    expect(download.getAttribute('href')).toContain('/n/other/api/agent/artifacts/report/content?dl=1')
    expect(download.closest('.tt-mobile-subpage-head')).toBeTruthy()
    expect(document.querySelector('.document-preview-download')).toBeNull()
  })
  it('opens one full-screen preview and returns without leaving the conversation', async () => {
    show()
    const originalURL = location.href
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    const frame = await screen.findByTitle('demo.html')
    expect(frame.getAttribute('src')).toContain('/api/file/serve/tmp/demo.html')
    expect(stackSize()).toBe(1)
    expect(location.href).toBe(originalURL)
    fireEvent.click(screen.getByRole('button', { name: /返回|Back/ }))
    await waitFor(() => expect(screen.queryByTitle('demo.html')).toBeNull())
    expect(screen.getByRole('link', { name: 'demo' })).toBeTruthy()
    expect(stackSize()).toBe(0)
  })
  it('uses the existing viewer for query paths', async () => {
    show('/api/file/raw?path=%2Ftmp%2Fnotes.md')
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    expect((await screen.findByTestId('file-view')).textContent).toBe('/tmp/notes.md')
  })
  it('opens PDF query paths directly with one return bar and a header download', async () => {
    show('/api/file/raw?path=%2Ftmp%2Freport.pdf')
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    const preview = await screen.findByTestId('document-preview')
    expect(preview.getAttribute('data-src')).toContain('/api/file/raw?path=%2Ftmp%2Freport.pdf')
    expect(screen.queryByTestId('file-view')).toBeNull()
    const download = screen.getByRole('link', { name: /下载|Download/ })
    expect(download.getAttribute('href')).toContain('&dl=1')
    expect(download.getAttribute('download')).toBe('report.pdf')
    expect(download.closest('.tt-mobile-subpage-head')).toBeTruthy()
    expect(document.querySelectorAll('.tt-mobile-subpage-head')).toHaveLength(1)
  })
  it('resolves relative aliases before rendering Markdown', async () => {
    vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { headers: { 'X-Roami-File-Path': encodeURIComponent('/workspace/docs/说明.md') } }))
    show('/api/file/docs/说明.md')
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    expect((await screen.findByTestId('file-view')).textContent).toBe('/workspace/docs/说明.md')
    expect(fetch).toHaveBeenCalledWith(expect.stringContaining('/api/file/docs/'), expect.objectContaining({ method: 'HEAD', cache: 'no-store' }))
  })
  it('keeps the return bar available when a file cannot load', async () => {
    vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { status: 404 }))
    show('/api/file/tmp/missing.md')
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    expect((await screen.findByRole('alert')).textContent).toContain('404')
    fireEvent.click(screen.getByRole('button', { name: /返回|Back/ }))
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  })
  it('closes with the system back action', async () => {
    show()
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    await screen.findByTitle('demo.html')
    window.dispatchEvent(new PopStateEvent('popstate'))
    await waitFor(() => expect(screen.queryByTitle('demo.html')).toBeNull())
  })
  it('preserves desktop navigation and explicit click handlers', async () => {
    device.phone = false
    show()
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    expect(screen.queryByTitle('demo.html')).toBeNull()
    cleanup()
    device.phone = true
    show(undefined, (_, event) => event.preventDefault())
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    expect(screen.queryByTitle('demo.html')).toBeNull()
  })
})


describe('local file deliveries', () => {
  it('keeps a historical Main file URI clickable on the originating node', () => {
    device.phone = false
    setCurrentNode('project-node')
    show('file:///home/ai/codes/roami-promotion/materials/2026-11-09/reflection/main-review.md')
    expect(screen.getByText('demo').getAttribute('href')).toBe('/n/project-node/api/file/home/ai/codes/roami-promotion/materials/2026-11-09/reflection/main-review.md')
  })

  it('uses the existing phone preview for file URI deliveries', async () => {
    show('file:///tmp/report.html')
    fireEvent.click(screen.getByRole('link', { name: 'demo' }))
    expect((await screen.findByTitle('report.html')).getAttribute('src')).toContain('/api/file/tmp/report.html')
    expect(stackSize()).toBe(1)
    fireEvent.click(screen.getByRole('button', { name: /返回|Back/ }))
    await waitFor(() => expect(screen.queryByTitle('report.html')).toBeNull())
    expect(stackSize()).toBe(0)
  })

  it.each(['file://other-node/tmp/report.html', 'file:///tmp/%00report', 'javascript:alert(1)', 'data:text/html,private'])('does not activate unsupported or unsafe URI: %s', href => {
    show(href)
    expect(screen.getByText('demo').getAttribute('href')).toBeFalsy()
  })
})

it('keeps team Markdown from fetching images or resolving arbitrary host paths', () => {
  const reference = (label: string, url: string) => `[${label}](${url})`
  const content = [
    '![remote](https://fixture.invalid/beacon.png)',
    '![protocol relative](//fixture.invalid/beacon.png)',
    '![reference][beacon]',
    '![local](file:///home/worker/local.png)',
    '![same origin](/api/file/home/worker/local.png)',
    '<img src="https://fixture.invalid/raw.png">',
    reference('file URI', 'file:///home/worker/log.md'),
    reference('raw path', '/home/worker/log.md'),
    reference('file API', '/api/file/raw?path=%2Fhome%2Fworker%2Flog.md'),
    reference('artifact', '/api/agent/artifacts/current-run/content'),
    reference('ordinary link', 'https://fixture.invalid/docs'),
    ['```mermaid', 'graph TD; A --> B;', '```'].join('\n'),
    '[beacon]: https://fixture.invalid/reference.png',
  ].join('\n\n')
  const resolveHref = vi.fn((href: string) => '/api/file' + href)
  const { container } = render(<I18nProvider><RestrictedMarkdown.Provider value={true}>
    <Markdown resolveHref={resolveHref}>{content}</Markdown>
  </RestrictedMarkdown.Provider></I18nProvider>)
  expect(container.querySelector('img, svg.mermaid, [src]')).toBeNull()
  expect(resolveHref).not.toHaveBeenCalled()
  for (const label of ['file URI', 'raw path', 'file API']) expect(screen.getByText(label).getAttribute('href')).toBeFalsy()
  expect(screen.getByRole('link', { name: 'artifact' }).getAttribute('href')).toBe('/api/agent/artifacts/current-run/content')
  expect(screen.getByRole('link', { name: 'ordinary link' }).getAttribute('href')).toBe('https://fixture.invalid/docs')
  expect(screen.getByText('graph TD; A --> B;')).toBeTruthy()
})
