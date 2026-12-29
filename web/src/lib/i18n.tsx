/* eslint-disable react-refresh/only-export-components */
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { zhCN } from '@/locales/zh-CN'
import { zhTW } from '@/locales/zh-TW'
import { enUS } from '@/locales/en-US'

export type Locale = 'zh-CN' | 'zh-TW' | 'en-US'

export const LOCALE_OPTIONS: ReadonlyArray<{ value: Locale; label: string; short: string }> = [
  { value: 'zh-CN', label: '简体中文', short: '简' },
  { value: 'zh-TW', label: '繁體中文', short: '繁' },
  { value: 'en-US', label: 'English', short: 'EN' },
]

const STORAGE_KEY = 'sbctl-locale'

const bundles = {
  'zh-CN': zhCN,
  'zh-TW': zhTW,
  'en-US': enUS,
} as const

function readStoredLocale(): Locale {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (raw === 'zh-CN' || raw === 'zh-TW' || raw === 'en-US') return raw
  } catch { /* ignore */ }
  return 'zh-CN'
}

export function formatMessage(template: string, params?: Record<string, string | number>): string {
  if (!params) return template
  return template.replace(/\{(\w+)\}/g, (_, key: string) => (key in params ? String(params[key]) : `{${key}}`))
}

type Bundle = (typeof bundles)[Locale]

type I18nContextValue = {
  locale: Locale
  setLocale: (next: Locale) => void
  m: Bundle
  t: (template: string, params?: Record<string, string | number>) => string
}

const I18nContext = createContext<I18nContextValue>({
  locale: 'zh-CN',
  setLocale: () => {},
  m: zhCN,
  t: formatMessage,
})

export function I18nProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(readStoredLocale)

  const setLocale = useCallback((next: Locale) => {
    setLocaleState(next)
    try {
      localStorage.setItem(STORAGE_KEY, next)
    } catch { /* ignore */ }
  }, [])

  useEffect(() => {
    document.documentElement.lang = locale
    document.title = bundles[locale].app.title
  }, [locale])

  const value = useMemo<I18nContextValue>(() => ({
    locale,
    setLocale,
    m: bundles[locale],
    t: formatMessage,
  }), [locale, setLocale])

  return <I18nContext value={value}>{children}</I18nContext>
}

export function useI18n() {
  return useContext(I18nContext)
}
