import { lazy, Suspense } from 'react'
import type { Schema } from '@/api/types'
import { formatBytes, usageChartScale } from '@/lib/format'
import { bucketTime, metrics, metricValue, type Metric } from '@/lib/connection-analysis'
import type { ConnectionBarPoint } from './analysis-chart'

const ConnectionBarChart = lazy(() => import('./analysis-chart').then(m => ({ default: m.ConnectionBarChart })))

export function ConnectionTrend({ report, metric, interval }: { report: Schema['TrafficConnectionReport']; metric: Metric; interval: 'hour' | 'day' }) {
  if (!report.trend) return <p className="text-sm text-muted-foreground">未取得分时连接记录。</p>
  const rows = new Map(report.trend.map(p => [Date.parse(p.timestamp), p]))
  const scale = usageChartScale(report.trend)
  const start = bucketTime(Date.parse(report.from), interval), end = Date.parse(report.to)
  const duration = interval === 'hour' ? 3_600_000 : 86_400_000
  const stacked = metric === 'bytes'
  const points: ConnectionBarPoint[] = []
  for (let t = start; t < end; t += duration) {
    const item = rows.get(t)
    if (!item) {
      points.push({ stamp: new Date(t).toISOString(), upload: null, download: null, value: null, detail: '无已同步记录' })
      continue
    }
    const val = metricValue(item, metric)
    const total = BigInt(item.upload_bytes) + BigInt(item.download_bytes)
    points.push({
      stamp: new Date(t).toISOString(),
      upload: stacked ? scale.value(item.upload_bytes) : null,
      download: stacked ? scale.value(item.download_bytes) : null,
      value: stacked ? null : metric === 'connections' ? Number(val) : scale.value(String(val)),
      detail: metric === 'connections' ? `${val.toLocaleString()} 条连接` : formatBytes(String(val)),
      uploadText: formatBytes(item.upload_bytes),
      downloadText: formatBytes(item.download_bytes),
      totalText: formatBytes(total.toString()),
      connections: item.connections,
    })
  }
  return <Suspense fallback={<div className="h-48 sm:h-56" />}>
    <ConnectionBarChart
      title="已结束连接随建立时间分布"
      points={points}
      stacked={stacked}
      seriesLabel={metrics[metric]}
      format={n => metric === 'connections' ? String(Math.round(n)) : `${Number(n.toFixed(1))} ${scale.unit}`}
    />
  </Suspense>
}
