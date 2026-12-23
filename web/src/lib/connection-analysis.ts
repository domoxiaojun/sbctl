import type { Schema } from '@/api/types'

export const dimensions = {
  source_ips: { label: '来源 IP', field: 'source_ip', key: 'conn_source_ip' },
  domains: { label: '域名', field: 'domain', key: 'conn_domain' },
  destination_ips: { label: '目标 IP', field: 'destination_ip', key: 'conn_ip' },
  destination_ports: { label: '目标端口', field: 'destination_port', key: 'conn_port' },
  networks: { label: '传输层', field: 'network', key: 'conn_network' },
  protocols: { label: '入站协议', field: 'protocol', key: 'protocol' },
  inbounds: { label: '入站标签', field: 'inbound', key: 'conn_inbound' },
  outbounds: { label: '出站标签', field: 'outbound', key: 'outbound' },
  rules: { label: '路由规则', field: 'rule', key: 'conn_rule' },
  destinations: { label: '路由目标', field: 'destination', key: 'conn_destination' },
  nodes: { label: '节点', field: 'node', key: 'node' },
} as const
export const filterDimensions = {
  ...dimensions,
  sources: { label: '来源地址', field: 'source', key: 'conn_source' },
  outbound_types: { label: '出站协议', field: 'outbound_type', key: 'conn_outbound_type' },
} as const
export const quickDimensions = ['source_ips', 'domains', 'inbounds', 'outbounds'] as const
export const metrics = { bytes: '总流量', connections: '连接数', upload: '上传', download: '下载' } as const
export type Dimension = keyof typeof dimensions
export type Metric = keyof typeof metrics
export type FilterDimension = keyof typeof filterDimensions
export type AnalysisSearch = Partial<Record<(typeof filterDimensions)[FilterDimension]['key'], string>> & {
  conn_dimension?: Dimension
  conn_metric?: Metric
  conn_trend?: 'hour' | 'day'
  conn_sort?: 'started_at' | 'bytes' | 'upload' | 'download'
  conn_order?: 'asc' | 'desc'
  conn_page?: number
  minute_range?: 60 | 360 | 1440
  minute_to?: string
  live_dimension?: 'domains' | 'destination_ips'
}

export function searchText(value: unknown, maxLen: number): string | undefined {
  if (typeof value === 'string') return value ? value.slice(0, maxLen) : undefined
  if (typeof value === 'number' && Number.isFinite(value)) return String(value).slice(0, maxLen)
  if (typeof value === 'boolean') return String(value)
  return undefined
}

export function analysisSearch(raw: Record<string, unknown>): AnalysisSearch {
  const search: AnalysisSearch = {}
  for (const { key } of Object.values(filterDimensions)) {
    const parsed = searchText(raw[key], 512)
    if (parsed) search[key] = parsed
  }
  if (typeof raw.conn_dimension === 'string' && Object.hasOwn(dimensions, raw.conn_dimension)) search.conn_dimension = raw.conn_dimension as Dimension
  if (typeof raw.conn_metric === 'string' && Object.hasOwn(metrics, raw.conn_metric)) search.conn_metric = raw.conn_metric as Metric
  if (raw.conn_trend === 'hour' || raw.conn_trend === 'day') search.conn_trend = raw.conn_trend
  if (['started_at', 'bytes', 'upload', 'download'].includes(String(raw.conn_sort))) search.conn_sort = raw.conn_sort as AnalysisSearch['conn_sort']
  if (raw.conn_order === 'asc' || raw.conn_order === 'desc') search.conn_order = raw.conn_order
  const page = Number(raw.conn_page)
  if (Number.isSafeInteger(page) && page > 1) search.conn_page = Math.min(page, 100000)
  const range = Number(raw.minute_range)
  if (range === 60 || range === 360 || range === 1440) search.minute_range = range
  if (typeof raw.minute_to === 'string' && /T.*(?:Z|[+-]\d{2}:\d{2})$/.test(raw.minute_to) && Number.isFinite(Date.parse(raw.minute_to))) search.minute_to = raw.minute_to
  if (raw.live_dimension === 'destination_ips') search.live_dimension = raw.live_dimension
  return search
}

export function metricValue(row: Pick<Schema['TrafficConnectionSummary'], 'connections' | 'upload_bytes' | 'download_bytes'>, metric: Metric): bigint {
  if (metric === 'connections') return BigInt(row.connections)
  if (metric === 'upload') return BigInt(row.upload_bytes)
  if (metric === 'download') return BigInt(row.download_bytes)
  return BigInt(row.upload_bytes) + BigInt(row.download_bytes)
}

export function bucketTime(stamp: number, interval: 'hour' | 'day') {
  const duration = interval === 'hour' ? 3_600_000 : 86_400_000, offset = 8 * 3_600_000
  return Math.floor((stamp + offset) / duration) * duration - offset
}

export function sharePercent(part: bigint, whole: bigint): number {
  if (whole <= 0n || part <= 0n) return 0
  const scaled = Number((part * 1000n) / whole) / 10
  return Math.min(100, Math.max(0, scaled))
}

export function averageBytes(total: bigint, count: number): string {
  if (count <= 0 || total <= 0n) return '0'
  return (total / BigInt(count)).toString()
}

export function formatDuration(startedAt: string, closedAt?: string): string {
  if (!closedAt) return ''
  const start = Date.parse(startedAt), end = Date.parse(closedAt)
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return ''
  const sec = Math.floor((end - start) / 1000)
  if (sec < 1) return '<1s'
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60), remSec = sec % 60
  if (min < 60) return remSec ? `${min}m ${remSec}s` : `${min}m`
  const hr = Math.floor(min / 60), remMin = min % 60
  return remMin ? `${hr}h ${remMin}m` : `${hr}h`
}
