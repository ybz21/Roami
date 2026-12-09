import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { usePreferences, savePreferences } from '../preferences'
import {
  STORAGE_KEY,
  detectLocale,
  normalizeLocale,
  publishLocale,
  subscribeLocale,
  translate,
  type Locale,
} from './locale-store'

export { subscribeLocale, translate, type Locale }

type I18nValue = {
  locale: Locale
  setLocale: (locale: Locale) => void
  t: (key: string, vars?: Record<string, string | number>) => string
}

const I18nCtx = createContext<I18nValue>({
  locale: 'zh-CN',
  setLocale: () => {},
  t: (key) => key,
})

export function I18nProvider({ children }: { children: ReactNode }) {
  const [prefs] = usePreferences()
  const [locale, setLocaleState] = useState<Locale>(detectLocale)

  useEffect(() => {
    const synced = normalizeLocale(prefs.locale)
    if (synced) setLocaleState(synced)
  }, [prefs.locale])

  useEffect(() => {
    publishLocale(locale)
  }, [locale])

  const value = useMemo<I18nValue>(() => {
    const setLocale = (next: Locale) => {
      publishLocale(next)
      setLocaleState(next)
      savePreferences({ locale: next })
      try { localStorage.setItem(STORAGE_KEY, next) } catch {}
      document.documentElement.lang = next
    }
    const t = (key: string, vars?: Record<string, string | number>) => translate(key, vars, locale)
    return { locale, setLocale, t }
  }, [locale])

  document.documentElement.lang = locale

  return <I18nCtx.Provider value={value}>{children}</I18nCtx.Provider>
}

export function useI18n() {
  return useContext(I18nCtx)
}
