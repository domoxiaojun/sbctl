/* eslint-disable react-refresh/only-export-components */
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { zhCN } from '@/locales/zh-CN'
import { zhTW } from '@/locales/zh-TW'
import { enUS } from '@/locales/en-US'
import { translateRuntimeText } from '@/locales/runtime-i18n'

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

let activeLocale: Locale = 'zh-CN'

export function getActiveLocale(): Locale {
  return activeLocale
}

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

const SKIP_TAGS = new Set(['SCRIPT', 'STYLE', 'CODE', 'PRE', 'TEXTAREA', 'NOSCRIPT', 'SVG'])
const TRANSLATABLE_ATTRS = ['placeholder', 'aria-label', 'title'] as const

const textOriginals = new WeakMap<Text, string>()
const attrOriginals = new WeakMap<Element, Map<string, string>>()

function shouldSkipElement(el: Element | null): boolean {
  let cur: Element | null = el
  while (cur) {
    if (SKIP_TAGS.has(cur.tagName) || cur.hasAttribute('data-no-i18n')) return true
    cur = cur.parentElement
  }
  return false
}

function applyLocaleToNode(root: Node, locale: Locale) {
  if (root.nodeType === Node.TEXT_NODE) {
    const node = root as Text
    if (shouldSkipElement(node.parentElement)) return
    const curVal = node.nodeValue ?? ''
    if (!curVal.trim()) return
    const orig = textOriginals.get(node) ?? curVal
    if (!textOriginals.has(node) && /[\u4e00-\u9fff]/.test(orig)) {
      textOriginals.set(node, orig)
    }
    const base = textOriginals.get(node)
    if (!base) return
    const next = locale === 'zh-CN' ? base : translateRuntimeText(base, locale)
    if (next !== curVal) node.nodeValue = next
    return
  }

  if (root.nodeType !== Node.ELEMENT_NODE) return
  const el = root as Element
  if (shouldSkipElement(el)) return

  for (const attr of TRANSLATABLE_ATTRS) {
    const curAttr = el.getAttribute(attr)
    if (!curAttr) continue
    let map = attrOriginals.get(el)
    if (!map && /[\u4e00-\u9fff]/.test(curAttr)) {
      map = new Map()
      attrOriginals.set(el, map)
    }
    if (map && !map.has(attr) && /[\u4e00-\u9fff]/.test(curAttr)) {
      map.set(attr, curAttr)
    }
    const base = map?.get(attr)
    if (!base) continue
    const next = locale === 'zh-CN' ? base : translateRuntimeText(base, locale)
    if (next !== curAttr) el.setAttribute(attr, next)
  }

  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT)
  let current = walker.nextNode()
  while (current) {
    if (current.nodeType === Node.TEXT_NODE) {
      applyLocaleToNode(current, locale)
    } else if (current.nodeType === Node.ELEMENT_NODE) {
      const childEl = current as Element
      if (!shouldSkipElement(childEl)) {
        for (const attr of TRANSLATABLE_ATTRS) {
          const curAttr = childEl.getAttribute(attr)
          if (!curAttr) continue
          let map = attrOriginals.get(childEl)
          if (!map && /[\u4e00-\u9fff]/.test(curAttr)) {
            map = new Map()
            attrOriginals.set(childEl, map)
          }
          if (map && !map.has(attr) && /[\u4e00-\u9fff]/.test(curAttr)) {
            map.set(attr, curAttr)
          }
          const base = map?.get(attr)
          if (!base) continue
          const next = locale === 'zh-CN' ? base : translateRuntimeText(base, locale)
          if (next !== curAttr) childEl.setAttribute(attr, next)
        }
      }
    }
    current = walker.nextNode()
  }
}

type Bundle = (typeof bundles)[Locale]

type I18nContextValue = {
  locale: Locale
  setLocale: (next: Locale) => void
  m: Bundle
  t: (template: string, params?: Record<string, string | number>) => string
  tr: (zhText: string) => string
}

const I18nContext = createContext<I18nContextValue>({
  locale: 'zh-CN',
  setLocale: () => {},
  m: zhCN,
  t: formatMessage,
  tr: s => s,
})

export function I18nProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(() => {
    const initial = readStoredLocale()
    activeLocale = initial
    return initial
  })

  const setLocale = useCallback((next: Locale) => {
    activeLocale = next
    setLocaleState(next)
    try {
      localStorage.setItem(STORAGE_KEY, next)
    } catch { /* ignore */ }
  }, [])

  useEffect(() => {
    activeLocale = locale
    document.documentElement.lang = locale
    document.title = bundles[locale].app.title

    if (typeof document === 'undefined' || !document.body) return
    // Restore original zh-CN text when switching back, or translate DOM when zh-TW / en-US.
    applyLocaleToNode(document.body, locale)
    if (locale === 'zh-CN') return

    let scheduled = false
    const pendingNodes = new Set<Node>()
    const flush = () => {
      scheduled = false
      const batch = [...pendingNodes]
      pendingNodes.clear()
      for (const n of batch) applyLocaleToNode(n, locale)
    }
    const observer = new MutationObserver(mutations => {
      for (const mut of mutations) {
        if (mut.type === 'characterData') {
          pendingNodes.add(mut.target)
        } else if (mut.type === 'childList') {
          mut.addedNodes.forEach(n => pendingNodes.add(n))
        }
      }
      if (!scheduled && pendingNodes.size > 0) {
        scheduled = true
        queueMicrotask(flush)
      }
    })
    observer.observe(document.body, { childList: true, subtree: true, characterData: true })
    return () => observer.disconnect()
  }, [locale])

  const tr = useCallback((zhText: string) => translateRuntimeText(zhText, locale), [locale])

  const value = useMemo<I18nContextValue>(() => ({
    locale,
    setLocale,
    m: bundles[locale],
    t: formatMessage,
    tr,
  }), [locale, setLocale, tr])

  return <I18nContext value={value}>{children}</I18nContext>
}

export function useI18n() {
  return useContext(I18nContext)
}
