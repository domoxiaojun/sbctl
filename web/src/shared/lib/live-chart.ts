import type { Schema } from '@/api/types'
import { formatClockTime } from '@/shared/lib/format'

export type LiveWindowSeconds = 60 | 180 | 300

export type LiveChartPoint = {
  ts: number
  timestamp: string
  timeLabel: string
  downloadBps: number | null
  uploadBps: number | null
  totalBps: number | null
  activeConnections: number
  sampledNodes: number
  rateNodes: number
}

export type LiveChartSeries = {
  points: LiveChartPoint[]
  hasData: boolean
  maxRate: number
  peakDown: number
  avgDown: number
  peakUp: number
  avgUp: number
  validCount: number
}

// Break the line only on genuine telemetry outages (> 25s without any valid sample),
// never when 1 node out of N momentarily arrives in the next bucket.
const LIVE_GAP_BREAK_MS = 25_000

export function buildLiveChartSeries(
  history: Schema['LivePoint'][],
  asOf: string,
  windowSeconds: LiveWindowSeconds,
  liveAnchor?: {
    timestamp: string
    downloadBps: number
    uploadBps: number
    activeConnections: number
    sampledNodes: number
    rateNodes: number
  },
  timeZone?: string,
): LiveChartSeries {
  const asOfMs = Date.parse(asOf) || Date.now()
  const raw: { ts: number; point: Schema['LivePoint'] }[] = []
  for (const p of history) {
    const ts = Date.parse(p.timestamp)
    if (!Number.isFinite(ts)) continue
    raw.push({ ts, point: p })
  }
  // Always sort chronologically before inspecting or smoothing the trailing anchor bucket.
  raw.sort((a, b) => a.ts - b.ts)

  if (liveAnchor && liveAnchor.rateNodes > 0) {
    const anchorTs = Date.parse(liveAnchor.timestamp) || asOfMs
    const lastTs = raw.at(-1)?.ts ?? 0
    if (anchorTs > lastTs + 1_000) {
      raw.push({
        ts: anchorTs,
        point: {
          timestamp: new Date(anchorTs).toISOString(),
          download_bps: liveAnchor.downloadBps,
          upload_bps: liveAnchor.uploadBps,
          active_connections: liveAnchor.activeConnections,
          sampled_nodes: liveAnchor.sampledNodes,
          rate_nodes: liveAnchor.rateNodes,
        },
      })
    } else if (raw.length > 0 && anchorTs >= lastTs - 5_000) {
      // Smooth the trailing in-progress bucket with the live aggregate so the right edge matches the KPI cards.
      const tail = raw[raw.length - 1]
      const tailRateNodes = tail.point.rate_nodes ?? tail.point.sampled_nodes
      if (liveAnchor.rateNodes >= tailRateNodes) {
        raw[raw.length - 1] = {
          ts: Math.max(tail.ts, anchorTs),
          point: {
            timestamp: new Date(Math.max(tail.ts, anchorTs)).toISOString(),
            download_bps: liveAnchor.downloadBps,
            upload_bps: liveAnchor.uploadBps,
            active_connections: liveAnchor.activeConnections,
            sampled_nodes: liveAnchor.sampledNodes,
            rate_nodes: liveAnchor.rateNodes,
          },
        }
      }
    }
  }

  const endMs = Math.max(asOfMs, raw.at(-1)?.ts ?? asOfMs)
  const cutoffMs = endMs - windowSeconds * 1000
  const inWindow = raw.filter(item => item.ts >= cutoffMs)

  const points: LiveChartPoint[] = []
  let peakDown = 0
  let peakUp = 0
  let sumDown = 0
  let sumUp = 0
  let validCount = 0
  let prevValidTs = 0

  for (const { ts, point } of inWindow) {
    const rateNodes = point.rate_nodes ?? point.sampled_nodes
    const valid = rateNodes > 0
    if (valid && prevValidTs > 0 && ts - prevValidTs > LIVE_GAP_BREAK_MS) {
      const gapTs = Math.round((prevValidTs + ts) / 2)
      points.push({
        ts: gapTs,
        timestamp: new Date(gapTs).toISOString(),
        timeLabel: formatClockTime(gapTs, timeZone),
        downloadBps: null,
        uploadBps: null,
        totalBps: null,
        activeConnections: 0,
        sampledNodes: 0,
        rateNodes: 0,
      })
    }
    const down = valid ? Math.max(0, point.download_bps) : null
    const up = valid ? Math.max(0, point.upload_bps) : null
    if (valid && down !== null && up !== null) {
      if (down > peakDown) peakDown = down
      if (up > peakUp) peakUp = up
      sumDown += down
      sumUp += up
      validCount++
      prevValidTs = ts
    }
    points.push({
      ts,
      timestamp: point.timestamp,
      timeLabel: formatClockTime(ts, timeZone),
      downloadBps: down,
      uploadBps: up,
      totalBps: down !== null && up !== null ? down + up : null,
      activeConnections: point.active_connections,
      sampledNodes: point.sampled_nodes,
      rateNodes,
    })
  }

  const maxPeak = Math.max(peakDown, peakUp)
  const maxRate = maxPeak > 0 ? Math.ceil(maxPeak * 1.15) : 1024

  return {
    points,
    hasData: validCount > 0,
    maxRate,
    peakDown,
    avgDown: validCount > 0 ? Math.round(sumDown / validCount) : 0,
    peakUp,
    avgUp: validCount > 0 ? Math.round(sumUp / validCount) : 0,
    validCount,
  }
}

export function formatCompactAxisRate(bps: number): string {
  if (!Number.isFinite(bps) || bps <= 0) return '0'
  if (bps < 1024) return `${Math.round(bps)} B/s`
  const kib = bps / 1024
  if (kib < 1024) return `${kib >= 100 ? Math.round(kib) : kib.toFixed(1)} K/s`
  const mib = kib / 1024
  if (mib < 1024) return `${mib >= 100 ? Math.round(mib) : mib.toFixed(1)} M/s`
  return `${(mib / 1024).toFixed(2)} G/s`
}
