/* eslint-disable react-refresh/only-export-components */
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { zhCN } from '@/shared/locales/zh-CN'

import type { Locale } from '@/shared/locales/types'
export type { Locale }

export const LOCALE_OPTIONS: ReadonlyArray<{ value: Locale; label: string; short: string }> = [
  { value: 'zh-CN', label: '简体中文', short: '简' },
  { value: 'zh-TW', label: '繁體中文', short: '繁' },
  { value: 'en-US', label: 'English (Beta)', short: 'EN' },
]

const STORAGE_KEY = 'sbctl-locale'

type Bundle = typeof zhCN
type RuntimeTranslator = (zhText: string, locale: Locale) => string

const loadedBundles: Partial<Record<Locale, Bundle>> = {
  'zh-CN': zhCN,
}
let loadedRuntimeTranslator: RuntimeTranslator | null = null

async function loadLocaleAssets(locale: Locale): Promise<{ bundle: Bundle; translate: RuntimeTranslator | null }> {
  if (locale === 'zh-CN') return { bundle: zhCN, translate: null }
  const [bundle, runtimeMod] = await Promise.all([
    loadedBundles[locale]
      ? Promise.resolve(loadedBundles[locale]!)
      : (locale === 'zh-TW'
          ? import('@/shared/locales/zh-TW').then(m => m.zhTW as unknown as Bundle)
          : import('@/shared/locales/en-US').then(m => m.enUS as unknown as Bundle)),
    loadedRuntimeTranslator
      ? Promise.resolve(loadedRuntimeTranslator)
      : import('@/shared/locales/runtime-i18n').then(m => m.translateRuntimeText),
  ])
  loadedBundles[locale] = bundle
  loadedRuntimeTranslator = runtimeMod
  return { bundle, translate: runtimeMod }
}

let activeLocale: Locale = 'zh-CN'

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
const textLastWritten = new WeakMap<Text, string>()
const attrOriginals = new WeakMap<Element, Map<string, string>>()
const attrLastWritten = new WeakMap<Element, Map<string, string>>()

export function getActiveLocale(): Locale {
  return activeLocale
}

export function translateActiveText(zhText: string): string {
  if (activeLocale === 'zh-CN' || !loadedRuntimeTranslator) return zhText
  return loadedRuntimeTranslator(zhText, activeLocale)
}

function shouldSkipElement(el: Element | null): boolean {
  let cur: Element | null = el
  while (cur) {
    if (SKIP_TAGS.has(cur.tagName.toUpperCase()) || cur.hasAttribute('data-no-i18n')) return true
    cur = cur.parentElement
  }
  return false
}

function translateAttrOnElement(el: Element, locale: Locale, translate: RuntimeTranslator | null) {
  for (const attr of TRANSLATABLE_ATTRS) {
    const curAttr = el.getAttribute(attr)
    if (!curAttr) continue
    let map = attrOriginals.get(el)
    let writtenMap = attrLastWritten.get(el)
    const lastWritten = writtenMap?.get(attr)
    if (lastWritten !== undefined && curAttr !== lastWritten) {
      if (/[\u4e00-\u9fff]/.test(curAttr)) {
        if (!map) { map = new Map(); attrOriginals.set(el, map) }
        map.set(attr, curAttr)
      } else {
        map?.delete(attr)
        writtenMap?.delete(attr)
        continue
      }
    } else if ((!map || !map.has(attr)) && /[\u4e00-\u9fff]/.test(curAttr)) {
      if (!map) { map = new Map(); attrOriginals.set(el, map) }
      map.set(attr, curAttr)
    }
    const base = map?.get(attr)
    if (!base) continue
    const next = locale === 'zh-CN' || !translate ? base : translate(base, locale)
    if (!writtenMap) { writtenMap = new Map(); attrLastWritten.set(el, writtenMap) }
    writtenMap.set(attr, next)
    if (next !== curAttr) el.setAttribute(attr, next)
  }
}

function applyLocaleToNode(root: Node, locale: Locale, translate: RuntimeTranslator | null) {
  if (root.nodeType === Node.TEXT_NODE) {
    const node = root as Text
    if (shouldSkipElement(node.parentElement)) return
    const curVal = node.nodeValue ?? ''
    if (!curVal.trim()) return
    const lastWritten = textLastWritten.get(node)
    if (lastWritten !== undefined && curVal !== lastWritten) {
      if (/[\u4e00-\u9fff]/.test(curVal)) {
        textOriginals.set(node, curVal)
      } else {
        textOriginals.delete(node)
        textLastWritten.delete(node)
        return
      }
    } else if (!textOriginals.has(node) && /[\u4e00-\u9fff]/.test(curVal)) {
      textOriginals.set(node, curVal)
    }
    const base = textOriginals.get(node)
    if (!base) return
    const next = locale === 'zh-CN' || !translate ? base : translate(base, locale)
    textLastWritten.set(node, next)
    if (next !== curVal) node.nodeValue = next
    return
  }

  if (root.nodeType !== Node.ELEMENT_NODE) return
  const el = root as Element
  if (shouldSkipElement(el)) return

  translateAttrOnElement(el, locale, translate)

  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT)
  let current = walker.nextNode()
  while (current) {
    if (current.nodeType === Node.TEXT_NODE) {
      applyLocaleToNode(current, locale, translate)
    } else if (current.nodeType === Node.ELEMENT_NODE) {
      const childEl = current as Element
      if (!shouldSkipElement(childEl)) {
        translateAttrOnElement(childEl, locale, translate)
      }
    }
    current = walker.nextNode()
  }
}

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
  const [loadedMap, setLoadedMap] = useState<Partial<Record<Locale, Bundle>>>(() => ({ ...loadedBundles }))
  const [translator, setTranslator] = useState<RuntimeTranslator | null>(() => loadedRuntimeTranslator)
  const bundle = loadedMap[locale] ?? zhCN

  const setLocale = useCallback((next: Locale) => {
    activeLocale = next
    setLocaleState(next)
    try {
      localStorage.setItem(STORAGE_KEY, next)
    } catch { /* ignore */ }
  }, [])

  useEffect(() => {
    if (locale === 'zh-CN' || (loadedBundles[locale] && loadedRuntimeTranslator)) return
    let cancelled = false
    void loadLocaleAssets(locale).then(({ bundle: nextBundle, translate }) => {
      if (cancelled) return
      setLoadedMap(prev => (prev[locale] === nextBundle ? prev : { ...prev, [locale]: nextBundle }))
      setTranslator(() => translate)
    })
    return () => { cancelled = true }
  }, [locale])

  useEffect(() => {
    activeLocale = locale
    document.documentElement.lang = locale
    document.title = bundle.app.title

    if (typeof document === 'undefined' || !document.body) return
    if (locale !== 'zh-CN' && !translator) return

    applyLocaleToNode(document.body, locale, translator)
    if (locale === 'zh-CN') return

    let scheduled = false
    const pendingNodes = new Set<Node>()
    const flush = () => {
      scheduled = false
      const batch = [...pendingNodes]
      pendingNodes.clear()
      for (const n of batch) applyLocaleToNode(n, locale, translator)
    }
    const observer = new MutationObserver(mutations => {
      for (const mut of mutations) {
        if (mut.type === 'characterData' || mut.type === 'attributes') {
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
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      characterData: true,
      attributes: true,
      attributeFilter: [...TRANSLATABLE_ATTRS],
    })
    return () => observer.disconnect()
  }, [locale, bundle, translator])

  const tr = useCallback((zhText: string) => (locale === 'zh-CN' || !translator ? zhText : translator(zhText, locale)), [locale, translator])

  const value = useMemo<I18nContextValue>(() => ({
    locale,
    setLocale,
    m: bundle,
    t: formatMessage,
    tr,
  }), [locale, setLocale, bundle, tr])

  return <I18nContext value={value}>{children}</I18nContext>
}

export function useI18n() {
  return useContext(I18nContext)
}
