import { useSyncExternalStore } from 'react'

export const DEFAULT_TIMEZONE = 'Asia/Singapore'
const storageKey = 'sbctl-timezone'
const changeEvent = 'sbctl-timezone-changed'

export const TIMEZONE_OPTIONS = [
  { value: 'Asia/Singapore', label: 'Asia/Singapore (UTC+8)' },
  { value: 'Asia/Shanghai', label: 'Asia/Shanghai (中国标准时间 UTC+8)' },
  { value: 'Asia/Hong_Kong', label: 'Asia/Hong_Kong (中国香港 UTC+8)' },
  { value: 'Asia/Tokyo', label: 'Asia/Tokyo (日本标准时间 UTC+9)' },
  { value: 'UTC', label: 'UTC (协调世界时)' },
  { value: 'America/Los_Angeles', label: 'America/Los_Angeles (太平洋时间)' },
  { value: 'America/New_York', label: 'America/New_York (美东时间)' },
  { value: 'Europe/London', label: 'Europe/London (伦敦时间)' },
  { value: 'Europe/Berlin', label: 'Europe/Berlin (中欧时间)' },
  { value: 'local', label: '跟随浏览器本地时区' },
] as const

const validValues = new Set<string>(TIMEZONE_OPTIONS.map(o => o.value))

export function isValidTimeZone(tz: string): boolean {
  if (!tz) return false
  if (tz === 'local') return true
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: tz }).format(new Date(0))
    return true
  } catch {
    return false
  }
}

export function getTimeZonePreference(): string {
  try {
    if (typeof localStorage === 'undefined') return DEFAULT_TIMEZONE
    const saved = localStorage.getItem(storageKey)
    if (saved && (validValues.has(saved) || isValidTimeZone(saved))) return saved
  } catch { /* ignore storage restrictions */ }
  return DEFAULT_TIMEZONE
}

export function resolveTimeZone(pref?: string): string {
  const candidate = pref && pref !== 'local' ? pref : undefined
  if (candidate && isValidTimeZone(candidate)) return candidate
  if (pref === 'local') {
    try {
      const local = Intl.DateTimeFormat().resolvedOptions().timeZone
      if (local && isValidTimeZone(local)) return local
    } catch { /* fallback */ }
    return 'UTC'
  }
  return DEFAULT_TIMEZONE
}

export function getActiveTimeZone(): string {
  return resolveTimeZone(getTimeZonePreference())
}

export function getTimeZoneLabel(pref?: string): string {
  const chosen = pref ?? getTimeZonePreference()
  if (chosen === 'local') {
    const resolved = resolveTimeZone('local')
    return `本地时区 (${resolved})`
  }
  return resolvedLabel(chosen)
}

function resolvedLabel(tz: string): string {
  return tz
}

export function setTimeZonePreference(tz: string): void {
  const next = (tz === 'local' || isValidTimeZone(tz)) ? tz : DEFAULT_TIMEZONE
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(storageKey, next)
  } catch { /* ignore storage restrictions */ }
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new Event(changeEvent))
  }
}

function subscribe(onChange: () => void) {
  if (typeof window === 'undefined') return () => {}
  const onStorage = (e: StorageEvent) => { if (e.key === storageKey) onChange() }
  window.addEventListener(changeEvent, onChange)
  window.addEventListener('storage', onStorage)
  return () => {
    window.removeEventListener(changeEvent, onChange)
    window.removeEventListener('storage', onStorage)
  }
}

export function useTimezone() {
  const preference = useSyncExternalStore(subscribe, getTimeZonePreference, () => DEFAULT_TIMEZONE)
  return {
    preference,
    timeZone: resolveTimeZone(preference),
    label: getTimeZoneLabel(preference),
    setPreference: setTimeZonePreference,
  }
}

function wallParts(ms: number, timeZone: string) {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hourCycle: 'h23',
  }).formatToParts(new Date(ms))
  const get = (type: string) => Number(parts.find(p => p.type === type)?.value ?? 0)
  return {
    year: get('year'),
    month: get('month'),
    day: get('day'),
    hour: get('hour'),
    minute: get('minute'),
    second: get('second'),
  }
}

function timeZoneOffsetMs(utcMs: number, timeZone: string): number {
  const p = wallParts(utcMs, timeZone)
  const wallAsUTC = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second, 0)
  return wallAsUTC - utcMs
}

export function formatDateTimeLocalInput(iso?: string | null, timeZone?: string): string {
  if (!iso) return ''
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms)) return ''
  const tz = resolveTimeZone(timeZone ?? getTimeZonePreference())
  const p = wallParts(ms, tz)
  const pad = (v: number) => String(v).padStart(2, '0')
  return `${String(p.year).padStart(4, '0')}-${pad(p.month)}-${pad(p.day)}T${pad(p.hour)}:${pad(p.minute)}`
}

export function parseDateTimeLocalInput(raw: string, timeZone?: string, original?: string | null): string | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/.exec(trimmed)
  if (!m) throw new Error('到期时间格式无效')
  const [, y, mo, d, h, mi, s] = m
  const wallUTC = Date.UTC(Number(y), Number(mo) - 1, Number(d), Number(h), Number(mi), Number(s || 0), 0)
  const tz = resolveTimeZone(timeZone ?? getTimeZonePreference())
  // Editing another field must preserve the original offset and sub-minute precision.
  if (original && formatDateTimeLocalInput(original, tz) === trimmed) return original
  const day = 86_400_000
  const offsets = new Set([wallUTC - day, wallUTC, wallUTC + day].map(ms => timeZoneOffsetMs(ms, tz)))
  const candidates = [...offsets].map(offset => wallUTC - offset).filter(ms => {
    const p = wallParts(ms, tz)
    return p.year === Number(y) && p.month === Number(mo) && p.day === Number(d) &&
      p.hour === Number(h) && p.minute === Number(mi) && p.second === Number(s || 0)
  })
  if (!candidates.length) throw new Error(`该日期或时间在 ${tz} 不存在，请选择其他时间。`)
  if (candidates.length > 1) throw new Error(`该时间在 ${tz} 出现两次，请选择其他时间或切换至 UTC 后设置。`)
  return new Date(candidates[0]).toISOString()
}
