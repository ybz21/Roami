import zhCN from './locales/zh-CN'
import enUS from './locales/en-US'

export type Locale = 'zh-CN' | 'en-US'
type Dict = Record<string, string>

export const STORAGE_KEY = 'ttmux-locale'
const SUPPORTED: Locale[] = ['zh-CN', 'en-US']
const DICTS: Record<Locale, Dict> = { 'zh-CN': zhCN, 'en-US': enUS }

export function normalizeLocale(value: string | null | undefined): Locale | null {
  if (!value) return null
  const lower = value.toLowerCase()
  if (lower === 'zh-cn' || lower === 'zh') return 'zh-CN'
  if (lower === 'en-us' || lower.startsWith('en')) return 'en-US'
  return null
}

export function detectLocale(): Locale {
  try {
    const saved = normalizeLocale(localStorage.getItem(STORAGE_KEY))
    if (saved) return saved
  } catch {}
  const langs = typeof navigator === 'undefined' ? [] : [navigator.language, ...(navigator.languages || [])]
  for (const lang of langs) {
    const normalized = normalizeLocale(lang)
    if (normalized && SUPPORTED.includes(normalized)) return normalized
  }
  return 'zh-CN'
}

function interpolate(template: string, vars?: Record<string, string | number>) {
  if (!vars) return template
  return template.replace(/\{(\w+)\}/g, (_, name) => String(vars[name] ?? `{${name}}`))
}

let activeLocale: Locale = detectLocale()
const localeListeners = new Set<() => void>()

export function currentLocale(): Locale {
  return activeLocale
}

export function publishLocale(next: Locale) {
  if (activeLocale === next) return
  activeLocale = next
  localeListeners.forEach((fn) => fn())
}

export function translate(key: string, vars?: Record<string, string | number>, locale: Locale = activeLocale): string {
  const template = DICTS[locale][key] ?? DICTS['zh-CN'][key] ?? key
  return interpolate(template, vars)
}

export function subscribeLocale(fn: () => void) {
  localeListeners.add(fn)
  return () => localeListeners.delete(fn)
}
