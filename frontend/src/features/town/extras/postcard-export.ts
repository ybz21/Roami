import { getExtrasCopy } from './extras-copy'
import { isTownThemeFilterId, type TownThemeFilterId } from './theme-filters'

export const POSTCARD_TARGET_WIDTH = 2048
export const POSTCARD_FOOTER_HEIGHT = 128
export const POSTCARD_MIN_STAGE_HEIGHT = 768
export const POSTCARD_MAX_STAGE_HEIGHT = 1536
export const POSTCARD_MAX_CITY_NAME_LENGTH = 32

export interface TownPostcardInput {
  cityName?: string
  cityLevel: number
  livability: number
  filterId?: TownThemeFilterId
  locale?: string
  capturedAt?: Date | number
  /**
   * Optional explicit deny-list of private strings (project names, PR titles, session names)
   * guaranteed to be scrubbed if they ever appear in cityName.
   */
  redactStrings?: readonly string[]
}

export interface SanitizedPostcardMetadata {
  cityName: string
  cityLevel: number
  livability: number
  filterId: TownThemeFilterId
  dateStamp: string
  locale: string
}

export interface PostcardFooterLines {
  title: string
  subtitle: string
  watermark: string
}

export interface RenderTownPostcardOptions extends TownPostcardInput {
  sourceCanvas: HTMLCanvasElement
  /** Optional hook run immediately before drawImage (e.g. flush WebGL frame with HUD hidden). */
  beforeCapture?: () => void
  /** Optional canvas factory for deterministic testing. */
  createCanvas?: (width: number, height: number) => HTMLCanvasElement
}

export interface RenderedTownPostcard {
  canvas: HTMLCanvasElement
  width: number
  height: number
  filename: string
  metadata: SanitizedPostcardMetadata
  footer: PostcardFooterLines
  /** Exact strings drawn onto the offscreen 2D canvas, useful for redaction verification. */
  renderedTexts: string[]
}

export interface ExportTownPostcardOptions extends RenderTownPostcardOptions {
  /** Set false to render & encode without clicking a download anchor. */
  triggerDownload?: boolean
}

export interface ExportTownPostcardResult {
  filename: string
  width: number
  height: number
  byteSize: number
  metadata: SanitizedPostcardMetadata
  footer: PostcardFooterLines
  renderedTexts: string[]
  blob: Blob | null
}

const PRIVATE_INPUT_KEYS = [
  'project',
  'projectId',
  'projectName',
  'projects',
  'pr',
  'prTitle',
  'prTitles',
  'pullRequest',
  'session',
  'sessionId',
  'sessionName',
  'sessionNames',
  'swarm',
  'swarmId',
  'swarmName',
  'districtBindings',
  'buildingBindings',
  'bindings',
  'labels',
] as const

function collectAccidentalPrivateStrings(raw: Record<string, unknown>): string[] {
  const out: string[] = []
  const visit = (value: unknown) => {
    if (typeof value === 'string') {
      const trimmed = value.trim()
      if (trimmed.length >= 2) out.push(trimmed)
      return
    }
    if (Array.isArray(value)) {
      for (const item of value) visit(item)
      return
    }
    if (value && typeof value === 'object') {
      for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
        visit(k)
        visit(v)
      }
    }
  }
  for (const key of PRIVATE_INPUT_KEYS) {
    if (key in raw) visit(raw[key])
  }
  return out
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

/**
 * Scrubs any project/PR/session/repo/path/URL patterns from the city title.
 * Always falls back to the generic "Roami City" label if nothing safe remains.
 */
export function sanitizePostcardCityName(
  rawName: string | undefined,
  extraRedactTerms: readonly string[] = [],
  fallback = 'Roami City',
): string {
  if (!rawName || typeof rawName !== 'string') return fallback

  let text = rawName.replace(/[\r\n\t\u0000-\u001f\u007f]+/g, ' ')

  // Scrub explicit private terms (project names, full PR titles, session names) longest-first
  // before pattern regexes strip prefixes like "PR #123".
  const sortedTerms = [...extraRedactTerms]
    .map((term) => term.trim())
    .filter((term) => term.length >= 2)
    .sort((a, b) => b.length - a.length)
  for (const clean of sortedTerms) {
    text = text.replace(new RegExp(escapeRegExp(clean), 'gi'), ' ')
  }

  text = text
    // Strip URLs and Unix/Windows paths
    .replace(/https?:\/\/\S+/gi, ' ')
    .replace(/(?:^|\s)(?:\/[\w.-]+){2,}/g, ' ')
    .replace(/[A-Za-z]:\\[^\s]+/g, ' ')
    // Strip tagged private metadata such as "project:foo", "session=bar", "swarm:baz", "branch:main"
    .replace(/\b(?:project|repo|session|swarm|branch|pr|issue|binding)\s*[:=#]\s*\S+/gi, ' ')
    // Strip PR references like "PR #123" or standalone "#1234"
    .replace(/\bPR\s*#?\d+\b/gi, ' ')
    .replace(/(^|\s)#\d+\b/g, ' ')
    // Strip owner/repo slugs
    .replace(/\b[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+\b/g, ' ')

  text = text.replace(/\s{2,}/g, ' ').trim()
  if (!text) return fallback
  return text.slice(0, POSTCARD_MAX_CITY_NAME_LENGTH).trim() || fallback
}

function formatDateStamp(input?: Date | number): string {
  const date = input instanceof Date ? input : typeof input === 'number' ? new Date(input) : new Date()
  if (Number.isNaN(date.getTime())) return new Date().toISOString().slice(0, 10)
  const y = date.getFullYear()
  const m = String(date.getMonth() + 1).padStart(2, '0')
  const d = String(date.getDate()).padStart(2, '0')
  return `${y}-${m}-${d}`
}

/**
 * Strictly constructs allowlisted, redacted postcard metadata.
 * Any private Roami bindings, project names, PR titles, or session names are stripped.
 */
export function buildSanitizedPostcardMetadata(input: TownPostcardInput): SanitizedPostcardMetadata {
  const rawRecord = input as unknown as Record<string, unknown>
  const extraRedactions = [
    ...(input.redactStrings ?? []),
    ...collectAccidentalPrivateStrings(rawRecord),
  ]
  const locale = input.locale || 'zh-CN'
  const copy = getExtrasCopy(locale)
  const cityName = sanitizePostcardCityName(
    input.cityName,
    extraRedactions,
    copy.postcardDefaultCityName,
  )
  const cityLevel = Math.max(1, Math.min(99, Math.round(Number(input.cityLevel) || 1)))
  const livability = Math.max(0, Math.min(100, Math.round(Number(input.livability) || 60)))
  const filterId: TownThemeFilterId = isTownThemeFilterId(input.filterId) ? input.filterId : 'clear'
  const dateStamp = formatDateStamp(input.capturedAt)

  return {
    cityName,
    cityLevel,
    livability,
    filterId,
    dateStamp,
    locale,
  }
}

export function buildPostcardFooterLines(metadata: SanitizedPostcardMetadata): PostcardFooterLines {
  const copy = getExtrasCopy(metadata.locale)
  const filterName = copy.filterNames[metadata.filterId]
  return {
    title: metadata.cityName,
    subtitle: `Lv.${metadata.cityLevel} · ${copy.postcardLivabilityLabel} ${metadata.livability}% · ${filterName}`,
    watermark: `Roami City · ${metadata.dateStamp}`,
  }
}

export function buildPostcardFilename(metadata: SanitizedPostcardMetadata): string {
  return `roami-city-lv${metadata.cityLevel}-${metadata.dateStamp}.png`
}

interface PostcardPalette {
  stageBg: string
  footerBg: string
  divider: string
  titleColor: string
  subtitleColor: string
  accentColor: string
}

function readPostcardPalette(): PostcardPalette {
  const fallback: PostcardPalette = {
    stageBg: 'rgb(13, 17, 23)',
    footerBg: 'rgb(22, 27, 34)',
    divider: 'rgb(33, 38, 45)',
    titleColor: 'rgb(230, 237, 243)',
    subtitleColor: 'rgb(139, 148, 158)',
    accentColor: 'rgb(88, 166, 255)',
  }
  if (typeof window === 'undefined' || typeof document === 'undefined' || !window.getComputedStyle) {
    return fallback
  }
  const styles = window.getComputedStyle(document.documentElement)
  const pick = (token: string, def: string) => styles.getPropertyValue(token).trim() || def
  return {
    stageBg: pick('--bg-base', fallback.stageBg),
    footerBg: pick('--bg-container', fallback.footerBg),
    divider: pick('--border-subtle', fallback.divider),
    titleColor: pick('--text-bright', fallback.titleColor),
    subtitleColor: pick('--text-dim', fallback.subtitleColor),
    accentColor: pick('--accent', fallback.accentColor),
  }
}

function computeStageHeight(sourceCanvas: HTMLCanvasElement): number {
  const srcW = sourceCanvas.width || 16
  const srcH = sourceCanvas.height || 9
  const aspect = srcH / Math.max(1, srcW)
  const ideal = Math.round(POSTCARD_TARGET_WIDTH * aspect)
  return Math.max(POSTCARD_MIN_STAGE_HEIGHT, Math.min(POSTCARD_MAX_STAGE_HEIGHT, ideal))
}

/**
 * Composes an offscreen 2048px aerial postcard canvas with a minimal redacted footer watermark.
 */
export function renderTownPostcardCanvas(options: RenderTownPostcardOptions): RenderedTownPostcard {
  const { sourceCanvas, beforeCapture, createCanvas } = options
  const metadata = buildSanitizedPostcardMetadata(options)
  const footer = buildPostcardFooterLines(metadata)
  const filename = buildPostcardFilename(metadata)

  const stageHeight = computeStageHeight(sourceCanvas)
  const totalWidth = POSTCARD_TARGET_WIDTH
  const totalHeight = stageHeight + POSTCARD_FOOTER_HEIGHT

  const canvas = createCanvas
    ? createCanvas(totalWidth, totalHeight)
    : Object.assign(document.createElement('canvas'), { width: totalWidth, height: totalHeight })
  canvas.width = totalWidth
  canvas.height = totalHeight

  const ctx = canvas.getContext('2d')
  if (!ctx) {
    throw new Error('POSTCARD_CANVAS_2D_UNAVAILABLE')
  }

  const palette = readPostcardPalette()

  // Flush a fresh WebGL frame right before capture when requested.
  beforeCapture?.()

  // 1. Aerial city stage (cover-scaled cleanly to 2048px width without distortion)
  ctx.fillStyle = palette.stageBg
  ctx.fillRect(0, 0, totalWidth, totalHeight)
  ctx.imageSmoothingEnabled = true
  if ('imageSmoothingQuality' in ctx) {
    ctx.imageSmoothingQuality = 'high'
  }
  ctx.drawImage(sourceCanvas, 0, 0, totalWidth, stageHeight)

  // 2. Minimal footer bar
  ctx.fillStyle = palette.footerBg
  ctx.fillRect(0, stageHeight, totalWidth, POSTCARD_FOOTER_HEIGHT)

  ctx.fillStyle = palette.divider
  ctx.fillRect(0, stageHeight, totalWidth, 2)

  // Subtle accent bar at left edge of footer
  ctx.fillStyle = palette.accentColor
  ctx.fillRect(48, stageHeight + 34, 6, 60)

  const renderedTexts: string[] = []
  const drawText = (text: string, x: number, y: number, align: CanvasTextAlign = 'left') => {
    ctx.textAlign = align
    ctx.fillText(text, x, y)
    renderedTexts.push(text)
  }

  ctx.textBaseline = 'middle'

  // Left: redacted city name + level / livability / filter
  ctx.fillStyle = palette.titleColor
  ctx.font = '600 34px Inter, -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif'
  drawText(footer.title, 74, stageHeight + 48, 'left')

  ctx.fillStyle = palette.subtitleColor
  ctx.font = '500 22px Inter, -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif'
  drawText(footer.subtitle, 74, stageHeight + 86, 'left')

  // Right: minimal watermark
  ctx.fillStyle = palette.subtitleColor
  ctx.font = '500 22px Inter, -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif'
  drawText(footer.watermark, totalWidth - 48, stageHeight + 66, 'right')

  return {
    canvas,
    width: totalWidth,
    height: totalHeight,
    filename,
    metadata,
    footer,
    renderedTexts,
  }
}

function canvasToPngBlob(canvas: HTMLCanvasElement): Promise<Blob | null> {
  if (typeof canvas.toBlob === 'function') {
    return new Promise((resolve) => {
      canvas.toBlob((blob) => resolve(blob), 'image/png')
    })
  }
  return Promise.resolve(null)
}

function triggerFileDownload(blob: Blob | null, canvas: HTMLCanvasElement, filename: string): void {
  if (typeof document === 'undefined') return
  const link = document.createElement('a')
  link.download = filename
  link.rel = 'noopener'

  if (blob && typeof URL !== 'undefined' && typeof URL.createObjectURL === 'function') {
    const objectUrl = URL.createObjectURL(blob)
    link.href = objectUrl
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    URL.revokeObjectURL(objectUrl)
    return
  }

  if (typeof canvas.toDataURL === 'function') {
    link.href = canvas.toDataURL('image/png')
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
  }
}

/**
 * Renders a 2048px redacted aerial PNG postcard from the WebGL canvas and triggers download.
 */
export async function exportTownPostcard(
  options: ExportTownPostcardOptions,
): Promise<ExportTownPostcardResult> {
  const rendered = renderTownPostcardCanvas(options)
  const blob = await canvasToPngBlob(rendered.canvas)
  if (options.triggerDownload !== false) {
    triggerFileDownload(blob, rendered.canvas, rendered.filename)
  }

  return {
    filename: rendered.filename,
    width: rendered.width,
    height: rendered.height,
    byteSize: blob?.size ?? 0,
    metadata: rendered.metadata,
    footer: rendered.footer,
    renderedTexts: rendered.renderedTexts,
    blob,
  }
}
