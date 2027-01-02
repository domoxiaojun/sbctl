import type { Locale } from '@/shared/lib/i18n'

export type Region = { id: string; name: string; node_count: number; online_count: number }
export type View = { lon: number; lat: number }

// Regional reference points, not inferred server positions. Unknown codes stay in the picker.
const regionViews: Readonly<Record<string, View>> = Object.freeze(Object.assign(Object.create(null), {
  // East & Southeast Asia
  sg: { lon: 103.8, lat: 1.35 },
  hk: { lon: 114.15, lat: 22.32 },
  mo: { lon: 113.54, lat: 22.19 },
  tw: { lon: 121.0, lat: 23.7 },
  jp: { lon: 137.5, lat: 36.45 },
  kr: { lon: 127.8, lat: 36.3 },
  cn: { lon: 104.0, lat: 35.0 },
  my: { lon: 109.2, lat: 4.2 },
  th: { lon: 101.0, lat: 15.0 },
  vn: { lon: 107.5, lat: 16.0 },
  id: { lon: 118.0, lat: -3.0 },
  ph: { lon: 122.0, lat: 12.8 },
  kh: { lon: 104.9, lat: 12.6 },
  mm: { lon: 96.1, lat: 19.7 },
  // South Asia & Oceania
  in: { lon: 79.0, lat: 22.0 },
  pk: { lon: 69.3, lat: 30.4 },
  bd: { lon: 90.3, lat: 23.7 },
  lk: { lon: 80.7, lat: 7.9 },
  np: { lon: 84.1, lat: 28.4 },
  au: { lon: 134.0, lat: -25.0 },
  nz: { lon: 174.8, lat: -41.3 },
  // North & South America
  us: { lon: -98.5, lat: 39.8 },
  ca: { lon: -106.0, lat: 56.0 },
  mx: { lon: -102.5, lat: 23.6 },
  br: { lon: -52.0, lat: -11.0 },
  ar: { lon: -63.6, lat: -38.4 },
  cl: { lon: -71.5, lat: -35.7 },
  co: { lon: -74.3, lat: 4.6 },
  pe: { lon: -75.0, lat: -9.2 },
  // Western & Northern Europe
  gb: { lon: -2.4, lat: 54.0 },
  uk: { lon: -2.4, lat: 54.0 },
  ie: { lon: -8.2, lat: 53.4 },
  de: { lon: 10.45, lat: 51.15 },
  fr: { lon: 2.3, lat: 46.6 },
  nl: { lon: 5.4, lat: 52.1 },
  be: { lon: 4.5, lat: 50.5 },
  lu: { lon: 6.1, lat: 49.8 },
  ch: { lon: 8.2, lat: 46.8 },
  at: { lon: 14.5, lat: 47.5 },
  it: { lon: 12.6, lat: 42.5 },
  es: { lon: -3.7, lat: 40.4 },
  pt: { lon: -8.2, lat: 39.4 },
  se: { lon: 18.6, lat: 60.1 },
  no: { lon: 8.5, lat: 60.5 },
  fi: { lon: 25.7, lat: 61.9 },
  dk: { lon: 9.5, lat: 56.3 },
  is: { lon: -19.0, lat: 64.9 },
  // Central & Eastern Europe / Eurasia
  pl: { lon: 19.1, lat: 51.9 },
  cz: { lon: 15.5, lat: 49.8 },
  sk: { lon: 19.7, lat: 48.7 },
  hu: { lon: 19.5, lat: 47.2 },
  ro: { lon: 25.0, lat: 45.9 },
  bg: { lon: 25.5, lat: 42.7 },
  gr: { lon: 21.8, lat: 39.1 },
  tr: { lon: 35.2, lat: 39.0 },
  ua: { lon: 31.2, lat: 48.4 },
  ru: { lon: 95.0, lat: 61.5 },
  kz: { lon: 66.9, lat: 48.0 },
  ee: { lon: 25.0, lat: 58.6 },
  lv: { lon: 24.6, lat: 56.9 },
  lt: { lon: 23.9, lat: 55.2 },
  md: { lon: 28.4, lat: 47.4 },
  rs: { lon: 21.0, lat: 44.0 },
  hr: { lon: 15.2, lat: 45.1 },
  si: { lon: 15.0, lat: 46.2 },
  cy: { lon: 33.4, lat: 35.1 },
  mt: { lon: 14.4, lat: 35.9 },
  // Middle East & Africa
  ae: { lon: 54.2, lat: 24.4 },
  sa: { lon: 45.1, lat: 23.9 },
  il: { lon: 34.9, lat: 31.0 },
  qa: { lon: 51.2, lat: 25.4 },
  bh: { lon: 50.6, lat: 26.0 },
  kw: { lon: 47.5, lat: 29.3 },
  om: { lon: 55.9, lat: 21.5 },
  za: { lon: 22.9, lat: -30.6 },
  eg: { lon: 30.8, lat: 26.8 },
  ng: { lon: 8.7, lat: 9.1 },
  ke: { lon: 37.9, lat: -0.02 },
  ma: { lon: -7.1, lat: 31.8 },
}))

export const defaultView: View = { lon: 116, lat: 21 }

export function regionView(id: string): View | undefined {
  return regionViews[id.trim().toLowerCase()]
}

export function isUnknownRegionCode(id: string): boolean {
  const norm = id.trim().toLowerCase()
  return !norm || norm === 'zz' || norm === 'unassigned' || norm === 'unknown'
}

const displayNamesCache = new Map<string, Intl.DisplayNames>()

function getRegionDisplayNames(locale: Locale): Intl.DisplayNames | undefined {
  let cached = displayNamesCache.get(locale)
  if (!cached && typeof Intl !== 'undefined' && typeof Intl.DisplayNames === 'function') {
    cached = new Intl.DisplayNames(locale, { type: 'region', fallback: 'none' })
    displayNamesCache.set(locale, cached)
  }
  return cached
}

export function formatRegionName(id: string, locale: Locale = 'zh-CN', fallbackName?: string): string {
  const raw = id.trim()
  const upper = raw.toUpperCase()
  if (isUnknownRegionCode(raw)) {
    if (locale === 'en-US') return 'Unassigned Region'
    if (locale === 'zh-TW') return '待識別地區'
    return '待识别地区'
  }
  if (locale === 'zh-CN') {
    if (upper === 'HK') return '中国香港'
    if (upper === 'MO') return '中国澳门'
    if (upper === 'TW') return '中国台湾'
    if (upper === 'UK' || upper === 'GB') return '英国'
  } else if (locale === 'zh-TW') {
    if (upper === 'HK') return '香港'
    if (upper === 'MO') return '澳門'
    if (upper === 'TW') return '台灣'
    if (upper === 'UK' || upper === 'GB') return '英國'
  } else if (upper === 'UK') {
    return 'United Kingdom'
  }
  const iso = upper === 'UK' ? 'GB' : upper
  if (/^[A-Z]{2}$/.test(iso) && iso !== 'ZZ') {
    const resolved = getRegionDisplayNames(locale)?.of(iso)
    if (resolved) return resolved
  }
  const fb = fallbackName?.trim()
  if (fb && fb !== '自动接入' && fb !== '待设置') return fb
  return raw || upper
}
