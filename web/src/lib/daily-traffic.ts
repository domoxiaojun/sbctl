import type { Schema } from '@/api/types'

export type DailyTrafficWindow = 7 | 14 | 30

export type DailyTrafficBar = {
  item: Schema['OverviewDailyTrafficItem']
  unavailable: boolean
  isZero: boolean
  heightPct: number
  downloadPct: number
  uploadPct: number
  shortDate: string
}

function parseNonNegativeBigInt(raw: string | null | undefined): bigint | null {
  if (raw === null || raw === undefined || raw === '') return null
  if (!/^\d+$/.test(raw)) return null
  try {
    return BigInt(raw)
  } catch {
    return null
  }
}

export function resolveDailyTotalBytes(item: Schema['OverviewDailyTrafficItem']): string | null {
  if (item.status === 'unavailable' || item.upload_bytes === null || item.download_bytes === null) {
    return null
  }
  if (item.total_bytes !== null && item.total_bytes !== undefined && /^\d+$/.test(item.total_bytes)) {
    return item.total_bytes
  }
  const up = parseNonNegativeBigInt(item.upload_bytes)
  const down = parseNonNegativeBigInt(item.download_bytes)
  if (up === null || down === null) return null
  return (up + down).toString()
}

export function buildDailyTrafficBars(
  items: readonly Schema['OverviewDailyTrafficItem'][],
  todayDate: string,
  todayLabel: string,
): DailyTrafficBar[] {
  const totals = items.map(item => parseNonNegativeBigInt(resolveDailyTotalBytes(item)))
  let maxTotal = 0n
  for (const total of totals) {
    if (total !== null && total > maxTotal) maxTotal = total
  }
  return items.map((item, idx) => {
    const total = totals[idx]
    const up = parseNonNegativeBigInt(item.upload_bytes)
    const down = parseNonNegativeBigInt(item.download_bytes)
    const unavailable = item.status === 'unavailable' || total === null || up === null || down === null
    const isZero = !unavailable && total === 0n
    let heightPct = 0
    let downloadPct = 0
    let uploadPct = 0
    if (!unavailable && total > 0n && maxTotal > 0n) {
      const scaled = Number((total * 1000n) / maxTotal) / 10
      heightPct = Math.max(8, Math.min(100, scaled))
      const rawDown = Number((down * 1000n) / total) / 10
      if (down === 0n) {
        downloadPct = 0
        uploadPct = 100
      } else if (up === 0n) {
        downloadPct = 100
        uploadPct = 0
      } else {
        downloadPct = Math.max(12, Math.min(88, rawDown))
        uploadPct = 100 - downloadPct
      }
    }
    const shortDate = item.date === todayDate ? todayLabel : item.date.slice(5).replace('-', '/')
    return { item, unavailable, isZero, heightPct, downloadPct, uploadPct, shortDate }
  })
}

export function shouldShowDailyTick(index: number, count: number): boolean {
  if (count <= 7) return true
  if (index === 0 || index === count - 1) return true
  if (count <= 14) return index % 2 === 1 && index < count - 1
  const step = Math.round((count - 1) / 3)
  return index === step || index === step * 2
}
