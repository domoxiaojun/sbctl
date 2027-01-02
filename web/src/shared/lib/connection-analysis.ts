import type { Schema } from '@/api/types'

export const dimensions = {
  source_ips: { label: '来源 IP', field: 'source_ip', key: 'conn_source_ip' },
  users: { label: '用户', field: 'user_id', key: 'user_id' },
  domains: { label: '域名', field: 'domain', key: 'conn_domain' },
  destination_ips: { label: '目标 IP', field: 'destination_ip', key: 'conn_ip' },
  destination_ports: { label: '目标端口', field: 'destination_port', key: 'conn_port' },
  source_countries: { label: '来源国家/地区', field: 'source_country', key: 'conn_source_country' },
  destination_countries: { label: '目标国家/地区', field: 'destination_country', key: 'conn_destination_country' },
  source_asns: { label: '来源运营商 (ASN)', field: 'source_asn', key: 'conn_source_asn' },
  destination_asns: { label: '目标运营商 (ASN)', field: 'destination_asn', key: 'conn_destination_asn' },
  networks: { label: '传输层', field: 'network', key: 'conn_network' },
  ip_versions: { label: 'IP 版本', field: 'ip_version', key: 'conn_ip_version' },
  protocols: { label: '入站协议', field: 'protocol', key: 'protocol' },
  inbounds: { label: '入站标签', field: 'inbound', key: 'conn_inbound' },
  outbounds: { label: '出站标签', field: 'outbound', key: 'outbound' },
  outbound_types: { label: '出站类型', field: 'outbound_type', key: 'conn_outbound_type' },
  rules: { label: '路由规则', field: 'rule', key: 'conn_rule' },
  destinations: { label: '路由目标', field: 'destination', key: 'conn_destination' },
  nodes: { label: '节点', field: 'node', key: 'node' },
} as const
export const filterDimensions = {
  ...dimensions,
  sources: { label: '来源地址', field: 'source', key: 'conn_source' },
} as const
export const quickDimensions = ['source_ips', 'domains', 'inbounds', 'outbounds'] as const
export const metrics = { bytes: '总流量', connections: '连接数', upload: '上传', download: '下载' } as const
export const TRAFFIC_DIRECTION_HINT = '按客户端会话方向统计：↓ 下载 = 目标站→节点→客户端，↑ 上传 = 客户端→节点→目标站'
export type Dimension = keyof typeof dimensions
export type Metric = keyof typeof metrics
export type FilterDimension = keyof typeof filterDimensions
export type PortGroup = 'web' | 'dns' | 'ssh_rdp' | 'mail' | 'sensitive' | 'high_ports'
export type TrafficDirection = 'upload_heavy' | 'download_heavy'
export type LiveRankDimension = 'source_ips' | 'source_regions' | 'nodes' | 'domains' | 'destination_ips'
export type AnalysisSearch = Partial<Record<(typeof filterDimensions)[FilterDimension]['key'], string>> & {
  conn_q?: string
  conn_from_ts?: string
  conn_to_ts?: string
  conn_min_bytes?: number
  conn_min_duration?: number
  conn_direction?: TrafficDirection
  conn_port_group?: PortGroup
  conn_exclude_direct?: boolean
  conn_exclude_relay?: boolean
  conn_exclude_source_ips?: string
  conn_dimension?: Dimension
  conn_metric?: Metric
  conn_trend?: 'hour' | 'day'
  conn_sort?: 'started_at' | 'bytes' | 'upload' | 'download'
  conn_order?: 'asc' | 'desc'
  conn_page?: number
  minute_range?: 60 | 360 | 1440
  minute_to?: string
  live_dimension?: LiveRankDimension
}

export function searchText(value: unknown, maxLen: number): string | undefined {
  if (typeof value === 'string') return value ? value.slice(0, maxLen) : undefined
  if (typeof value === 'number' && Number.isFinite(value)) return String(value).slice(0, maxLen)
  if (typeof value === 'boolean') return String(value)
  return undefined
}

const PORT_GROUPS: readonly PortGroup[] = ['web', 'dns', 'ssh_rdp', 'mail', 'sensitive', 'high_ports']
const CONN_SORTS = ['started_at', 'bytes', 'upload', 'download'] as const

export function analysisSearch(raw: Record<string, unknown>): AnalysisSearch {
  const search: AnalysisSearch = {}
  for (const { key } of Object.values(filterDimensions)) {
    const parsed = searchText(raw[key], 512)
    if (parsed) search[key] = parsed
  }
  const connQ = searchText(raw.conn_q, 256)
  if (connQ) search.conn_q = connQ
  if (typeof raw.conn_from_ts === 'string' && Number.isFinite(Date.parse(raw.conn_from_ts))) search.conn_from_ts = raw.conn_from_ts
  if (typeof raw.conn_to_ts === 'string' && Number.isFinite(Date.parse(raw.conn_to_ts))) search.conn_to_ts = raw.conn_to_ts
  const minBytes = Number(raw.conn_min_bytes)
  if (Number.isSafeInteger(minBytes) && minBytes > 0) search.conn_min_bytes = minBytes
  const minDur = Number(raw.conn_min_duration)
  if (Number.isSafeInteger(minDur) && minDur > 0) search.conn_min_duration = minDur
  if (raw.conn_direction === 'upload_heavy' || raw.conn_direction === 'download_heavy') search.conn_direction = raw.conn_direction
  if (typeof raw.conn_port_group === 'string' && (PORT_GROUPS as readonly string[]).includes(raw.conn_port_group)) search.conn_port_group = raw.conn_port_group as PortGroup
  if (raw.conn_exclude_direct === true || raw.conn_exclude_direct === '1' || raw.conn_exclude_direct === 'true') search.conn_exclude_direct = true
  if (raw.conn_exclude_relay === true || raw.conn_exclude_relay === '1' || raw.conn_exclude_relay === 'true') search.conn_exclude_relay = true
  const excludeIps = searchText(raw.conn_exclude_source_ips, 2400)
  if (excludeIps) search.conn_exclude_source_ips = excludeIps
  if (typeof raw.conn_dimension === 'string' && Object.hasOwn(dimensions, raw.conn_dimension)) search.conn_dimension = raw.conn_dimension as Dimension
  if (typeof raw.conn_metric === 'string' && Object.hasOwn(metrics, raw.conn_metric)) search.conn_metric = raw.conn_metric as Metric
  if (raw.conn_trend === 'hour' || raw.conn_trend === 'day') search.conn_trend = raw.conn_trend
  if (typeof raw.conn_sort === 'string' && (CONN_SORTS as readonly string[]).includes(raw.conn_sort)) search.conn_sort = raw.conn_sort as AnalysisSearch['conn_sort']
  if (raw.conn_order === 'asc' || raw.conn_order === 'desc') search.conn_order = raw.conn_order
  const page = Number(raw.conn_page)
  if (Number.isSafeInteger(page) && page > 1) search.conn_page = Math.min(page, 100000)
  const range = Number(raw.minute_range)
  if (range === 60 || range === 360 || range === 1440) search.minute_range = range
  if (typeof raw.minute_to === 'string' && /T.*(?:Z|[+-]\d{2}:\d{2})$/.test(raw.minute_to) && Number.isFinite(Date.parse(raw.minute_to))) search.minute_to = raw.minute_to
  if (raw.live_dimension === 'destination_ips' || raw.live_dimension === 'source_ips' || raw.live_dimension === 'source_regions' || raw.live_dimension === 'nodes' || raw.live_dimension === 'domains') {
    search.live_dimension = raw.live_dimension
  }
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

export const gapReasonLabels: Record<Schema['TrafficConnectionGapReason'], string> = {
  sequence_skip: '序号跳空',
  cursor_jump: '游标断层',
  initial_offset: '首次接入偏移',
  agent_reported: '节点缓冲溢出',
  legacy_unknown: '历史遗留标记',
}

export function formatGapReason(reason?: string): string {
  if (!reason) return '采集缺口'
  return gapReasonLabels[reason as Schema['TrafficConnectionGapReason']] ?? reason
}

export function resolveUserDisplay(
  userId?: string,
  userName?: string,
  userNames?: ReadonlyMap<string, string>,
): string {
  if (!userId) return ''
  return userName || userNames?.get(userId) || userId
}

export function formatUserRefsCompact(
  users?: ReadonlyArray<Schema['TrafficConnectionUserRef']>,
  userCount?: number,
  userNames?: ReadonlyMap<string, string>,
): string {
  if (!users || users.length === 0) return ''
  const first = resolveUserDisplay(users[0].id, users[0].name, userNames)
  const total = Math.max(userCount ?? 0, users.length)
  if (total <= 1) return first
  return `${first} 等 ${total} 人`
}

export function formatUserRefsFull(
  users?: ReadonlyArray<Schema['TrafficConnectionUserRef']>,
  userCount?: number,
  userNames?: ReadonlyMap<string, string>,
): string {
  if (!users || users.length === 0) return ''
  const names = users.map(u => resolveUserDisplay(u.id, u.name, userNames))
  const total = Math.max(userCount ?? 0, users.length)
  if (total > names.length) {
    return `${names.join('、')} 等共 ${total} 人`
  }
  return names.join('、')
}
