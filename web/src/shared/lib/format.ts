import { getActiveLocale } from '@/shared/lib/i18n'
import { getActiveTimeZone } from '@/shared/lib/timezone'

function parseSafeBigInt(input: unknown): bigint | null {
  if (typeof input === 'bigint') return input
  if (typeof input === 'number') return Number.isFinite(input) && Number.isInteger(input) ? BigInt(input) : null
  if (typeof input !== 'string') return null
  const trimmed = input.trim()
  if (!/^-?\d+$/.test(trimmed)) return null
  try {
    return BigInt(trimmed)
  } catch {
    return null
  }
}

export function totalBytes(row: { upload_bytes?: string | null; download_bytes?: string | null }) {
  const up = parseSafeBigInt(row?.upload_bytes) ?? 0n
  const down = parseSafeBigInt(row?.download_bytes) ?? 0n
  return (up + down).toString()
}

export function byteParts(input: string): { value: string; unit: string } {
  const value = parseSafeBigInt(input)
  if (value === null) return { value: '—', unit: '' }
  if (value < 0n) throw new RangeError('Byte counts must be nonnegative')
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB']
  let index = 0, divisor = 1n
  while (index < units.length - 1 && value >= divisor * 1024n) { index++; divisor *= 1024n }
  const whole = value / divisor, fraction = (value % divisor) * 100n / divisor
  return { value: `${whole.toLocaleString('en-US')}${index > 0 ? `.${fraction.toString().padStart(2, '0')}` : ''}`, unit: units[index] }
}

export function formatBytes(input: string | null | undefined) {
  if (input === null || input === undefined || input === '') return '—'
  try {
    const p = byteParts(input)
    return p.unit ? `${p.value} ${p.unit}` : p.value
  } catch {
    return '—'
  }
}

export function generateIdempotencyKey(): string {
  if (typeof crypto !== 'undefined') {
    if (typeof crypto.randomUUID === 'function') {
      return crypto.randomUUID()
    }
    if (typeof crypto.getRandomValues === 'function') {
      const bytes = new Uint8Array(16)
      crypto.getRandomValues(bytes)
      bytes[6] = (bytes[6] & 0x0f) | 0x40
      bytes[8] = (bytes[8] & 0x3f) | 0x80
      const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
      return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
    }
  }
  return `k_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 12)}${Math.random().toString(36).slice(2, 10)}`
}

export function csvSafeCell(v: unknown): string {
  let s = v === null || v === undefined ? '' : String(v)
  if (/^(?:[\t\r\n]|\s*[=+\-@])/.test(s)) s = `'${s}`
  if (/[",\r\n]/.test(s)) s = `"${s.replaceAll('"', '""')}"`
  return s
}

export function formatUptime(seconds: number, unknownLabel?: string): string {
  if (!Number.isFinite(seconds) || seconds < 0) {
    return unknownLabel ?? '0 秒'
  }
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days} 天 ${hours} 小时`
  if (hours > 0) return `${hours} 小时 ${mins} 分钟`
  return mins > 0 ? `${mins} 分钟` : `${Math.max(0, Math.floor(seconds))} 秒`
}

export function exactBytes(input: string | null | undefined) {
  const value = parseSafeBigInt(input)
  if (value === null || value < 0n) return '—'
  const unit = getActiveLocale() === 'en-US' ? 'bytes' : '字节'
  return `${value.toLocaleString('en-US')} ${unit}`
}

export function formatRate(bytesPerSecond: number | null | undefined) {
  if (typeof bytesPerSecond !== 'number' || !Number.isFinite(bytesPerSecond) || bytesPerSecond <= 0) return '0 B/s'
  const units = ['B/s', 'KiB/s', 'MiB/s', 'GiB/s', 'TiB/s']
  let index = 0, value = bytesPerSecond
  while (index < units.length - 1 && value >= 1024) { index++; value /= 1024 }
  return `${index === 0 ? Math.round(value) : value >= 100 ? value.toFixed(1) : value.toFixed(2)} ${units[index]}`
}

export function usageChartScale(items: { upload_bytes?: string | null; download_bytes?: string | null }[]) {
  const maximum = items.reduce((max, row) => {
    const value = parseSafeBigInt(totalBytes(row)) ?? 0n
    return value > max ? value : max
  }, 0n)
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB']
  let index = 0, divisor = 1
  while (index < units.length - 1 && maximum >= BigInt(divisor) * 1024n) { index++; divisor *= 1024 }
  return {
    unit: units[index],
    value: (bytes: string) => {
      const parsed = parseSafeBigInt(bytes)
      if (parsed === null || parsed < 0n) return 0
      return Number(parsed) / divisor
    },
  }
}

const timeFmtCache = new Map<string, Intl.DateTimeFormat>()

function getTimeFormatter(tz: string, full: boolean, locale: string): Intl.DateTimeFormat {
  const key = `${locale}|${tz}|${full ? '1' : '0'}`
  let fmt = timeFmtCache.get(key)
  if (!fmt) {
    fmt = new Intl.DateTimeFormat(locale, {
      timeZone: tz,
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      ...(full ? { year: 'numeric', second: '2-digit' } : {}),
      hour12: false,
    })
    if (timeFmtCache.size > 64) timeFmtCache.clear()
    timeFmtCache.set(key, fmt)
  }
  return fmt
}

export function formatTime(value: string | null | undefined, full = false, timeZone?: string) {
  if (!value) return '尚无记录'
  const ms = Date.parse(value)
  if (!Number.isFinite(ms)) return '—'
  try {
    return getTimeFormatter(timeZone ?? getActiveTimeZone(), full, getActiveLocale()).format(ms)
  } catch {
    return '—'
  }
}

const partsFmtCache = new Map<string, Intl.DateTimeFormat>()

function getPartsFormatter(tz: string): Intl.DateTimeFormat {
  let fmt = partsFmtCache.get(tz)
  if (!fmt) {
    fmt = new Intl.DateTimeFormat('en-US', {
      timeZone: tz,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hourCycle: 'h23',
    })
    if (partsFmtCache.size > 32) partsFmtCache.clear()
    partsFmtCache.set(tz, fmt)
  }
  return fmt
}

type DateTimeParts = {
  year: string
  month: string
  day: string
  hour: string
  minute: string
  second: string
}

function toTimestampMs(value: string | number | Date | null | undefined): number {
  if (value === null || value === undefined || value === '') return Number.NaN
  if (typeof value === 'number') return value
  if (value instanceof Date) return value.getTime()
  return Date.parse(value)
}

export function extractDateTimeParts(
  value: string | number | Date | null | undefined,
  timeZone?: string,
): DateTimeParts | null {
  const ms = toTimestampMs(value)
  if (!Number.isFinite(ms)) return null
  try {
    const parts = getPartsFormatter(timeZone ?? getActiveTimeZone()).formatToParts(ms)
    const out: DateTimeParts = { year: '', month: '', day: '', hour: '00', minute: '00', second: '00' }
    for (const p of parts) {
      if (p.type === 'year') out.year = p.value
      else if (p.type === 'month') out.month = p.value
      else if (p.type === 'day') out.day = p.value
      else if (p.type === 'hour') out.hour = p.value === '24' ? '00' : p.value
      else if (p.type === 'minute') out.minute = p.value
      else if (p.type === 'second') out.second = p.value
    }
    if (!out.year || !out.month || !out.day) return null
    return out
  } catch {
    return null
  }
}

/** Compact chart axis / badge timestamp: MM/DD HH:mm (locale-independent, timezone-aware). */
export function formatAxisTime(value: string | number | Date | null | undefined, timeZone?: string): string {
  const p = extractDateTimeParts(value, timeZone)
  return p ? `${p.month}/${p.day} ${p.hour}:${p.minute}` : '—'
}

/** Compact time-of-day: HH:mm (timezone-aware). */
export function formatTimeOfDay(value: string | number | Date | null | undefined, timeZone?: string): string {
  const p = extractDateTimeParts(value, timeZone)
  return p ? `${p.hour}:${p.minute}` : '—'
}

/** Live clock label: HH:mm:ss (timezone-aware). */
export function formatClockTime(value: string | number | Date | null | undefined, timeZone?: string): string {
  const p = extractDateTimeParts(value, timeZone)
  return p ? `${p.hour}:${p.minute}:${p.second}` : ''
}

/** Wallboard / full timestamp: YYYY-MM-DD HH:mm:ss (timezone-aware). */
export function formatFullClockDateTime(value: string | number | Date | null | undefined, timeZone?: string): string {
  const p = extractDateTimeParts(value, timeZone)
  return p ? `${p.year}-${p.month}-${p.day} ${p.hour}:${p.minute}:${p.second}` : '—'
}

/** Calendar date key in active timezone: YYYY-MM-DD. */
export function formatDateKeyInTimeZone(value: string | number | Date, timeZone?: string): string {
  const p = extractDateTimeParts(value, timeZone)
  return p ? `${p.year}-${p.month}-${p.day}` : ''
}

/** Human-readable exact slice range; collapses duplicate date only when both ends fall on the same day. */
export function formatSliceRange(fromIso: string, toIso: string, timeZone?: string): string {
  const start = extractDateTimeParts(fromIso, timeZone)
  const end = extractDateTimeParts(toIso, timeZone)
  if (!start || !end) return `${fromIso} ~ ${toIso}`
  const sameDay = start.year === end.year && start.month === end.month && start.day === end.day
  if (sameDay) {
    return `${start.month}/${start.day} ${start.hour}:${start.minute} ~ ${end.hour}:${end.minute}`
  }
  return `${start.month}/${start.day} ${start.hour}:${start.minute} ~ ${end.month}/${end.day} ${end.hour}:${end.minute}`
}

/** Parse a user-typed local timestamp (`YYYY-MM-DD HH:mm` or `HH:mm`) in the active IANA timezone into UTC ms. */
export function parseTimeInTimeZone(input: string, timeZone?: string, referenceMs = Date.now()): number | null {
  const trimmed = input.trim().replace(/\//g, '-')
  if (!trimmed) return null
  const tz = timeZone ?? getActiveTimeZone()

  let year: number
  let month: number
  let day: number
  let hour: number
  let minute: number

  const fullMatch = /^(\d{4})-(\d{1,2})-(\d{1,2})[ T](\d{1,2}):(\d{2})$/.exec(trimmed)
  const timeOnlyMatch = /^(\d{1,2}):(\d{2})$/.exec(trimmed)
  if (fullMatch) {
    year = Number(fullMatch[1])
    month = Number(fullMatch[2])
    day = Number(fullMatch[3])
    hour = Number(fullMatch[4])
    minute = Number(fullMatch[5])
  } else if (timeOnlyMatch) {
    const ref = extractDateTimeParts(referenceMs, tz)
    if (!ref) return null
    year = Number(ref.year)
    month = Number(ref.month)
    day = Number(ref.day)
    hour = Number(timeOnlyMatch[1])
    minute = Number(timeOnlyMatch[2])
  } else {
    return null
  }

  if (month < 1 || month > 12 || day < 1 || day > 31 || hour < 0 || hour > 23 || minute < 0 || minute > 59) {
    return null
  }
  // Verify calendar day (e.g. reject Feb 30).
  const targetAsUtc = Date.UTC(year, month - 1, day, hour, minute, 0, 0)
  const checkUtc = new Date(targetAsUtc)
  if (checkUtc.getUTCFullYear() !== year || checkUtc.getUTCMonth() !== month - 1 || checkUtc.getUTCDate() !== day) {
    return null
  }
  // Iteratively converge from UTC guess to exact epoch matching wall-clock in `tz` (handles DST cleanly).
  let guess = targetAsUtc
  for (let i = 0; i < 3; i++) {
    const got = extractDateTimeParts(guess, tz)
    if (!got) return null
    const gotAsUtc = Date.UTC(
      Number(got.year),
      Number(got.month) - 1,
      Number(got.day),
      Number(got.hour),
      Number(got.minute),
      0,
      0,
    )
    const diff = targetAsUtc - gotAsUtc
    if (diff === 0) break
    guess += diff
  }
  return guess
}

export const operationNames = { create_user: '添加用户', batch_create_users: '批量新增用户', disable_user: '禁用用户', enable_user: '重新启用', update_grants: '调整授权', rotate_credentials: '轮换凭证', publish: '发布配置' } as const
export const accountingModeNames = { both: '双向合计', download_only: '仅计下载', upload_only: '仅计上传', max_direction: '单向取大' } as const

export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch { /* Fallback to execCommand in insecure context */ }
  try {
    const area = document.createElement('textarea')
    area.value = text
    area.setAttribute('readonly', '')
    area.style.position = 'fixed'
    area.style.opacity = '0'
    area.style.pointerEvents = 'none'
    document.body.appendChild(area)
    area.focus()
    area.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(area)
    return ok
  } catch {
    return false
  }
}
