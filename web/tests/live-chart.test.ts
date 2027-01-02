import { describe, expect, it } from 'vitest'
import { buildLiveChartSeries, formatCompactAxisRate } from '@/shared/lib/live-chart'

describe('buildLiveChartSeries', () => {
  it('keeps line continuous when rate_nodes fluctuates slightly across buckets', () => {
    const base = Date.parse('2027-01-01T01:50:00Z')
    const history = [
      { timestamp: new Date(base).toISOString(), download_bps: 1000_000, upload_bps: 100_000, active_connections: 100, sampled_nodes: 17, rate_nodes: 17 },
      { timestamp: new Date(base + 5_000).toISOString(), download_bps: 1200_000, upload_bps: 150_000, active_connections: 105, sampled_nodes: 16, rate_nodes: 16 },
      { timestamp: new Date(base + 10_000).toISOString(), download_bps: 1500_000, upload_bps: 200_000, active_connections: 110, sampled_nodes: 17, rate_nodes: 17 },
    ]
    const series = buildLiveChartSeries(history, new Date(base + 10_000).toISOString(), 300)
    expect(series.hasData).toBe(true)
    expect(series.points).toHaveLength(3)
    expect(series.points.every(p => p.downloadBps !== null && p.uploadBps !== null)).toBe(true)
    expect(series.peakDown).toBe(1500_000)
    expect(series.peakUp).toBe(200_000)
    expect(series.avgDown).toBe(1233_333)
  })

  it('inserts a gap break only on true telemetry outages (>25s)', () => {
    const base = Date.parse('2027-01-01T01:45:00Z')
    const history = [
      { timestamp: new Date(base).toISOString(), download_bps: 500_000, upload_bps: 50_000, active_connections: 10, sampled_nodes: 5, rate_nodes: 5 },
      { timestamp: new Date(base + 45_000).toISOString(), download_bps: 800_000, upload_bps: 80_000, active_connections: 15, sampled_nodes: 5, rate_nodes: 5 },
    ]
    const series = buildLiveChartSeries(history, new Date(base + 45_000).toISOString(), 300)
    expect(series.points).toHaveLength(3)
    expect(series.points[1].downloadBps).toBeNull()
    expect(series.points[1].uploadBps).toBeNull()
  })

  it('filters points by selected time window (60s vs 300s)', () => {
    const base = Date.parse('2027-01-01T01:45:00Z')
    const history = [
      { timestamp: new Date(base).toISOString(), download_bps: 400_000, upload_bps: 40_000, active_connections: 10, sampled_nodes: 5, rate_nodes: 5 },
      { timestamp: new Date(base + 260_000).toISOString(), download_bps: 900_000, upload_bps: 90_000, active_connections: 20, sampled_nodes: 5, rate_nodes: 5 },
    ]
    const s60 = buildLiveChartSeries(history, new Date(base + 260_000).toISOString(), 60)
    const s300 = buildLiveChartSeries(history, new Date(base + 260_000).toISOString(), 300)
    expect(s60.validCount).toBe(1)
    expect(s300.validCount).toBe(2)
  })

  it('formats compact axis labels cleanly', () => {
    expect(formatCompactAxisRate(0)).toBe('0')
    expect(formatCompactAxisRate(512)).toBe('512 B/s')
    expect(formatCompactAxisRate(1536)).toBe('1.5 K/s')
    expect(formatCompactAxisRate(1.5 * 1024 * 1024)).toBe('1.5 M/s')
  })
})
