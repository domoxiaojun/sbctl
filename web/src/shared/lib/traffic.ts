import type { Schema } from '@/api/types'
import { csvSafeCell, totalBytes } from '@/shared/lib/format'
import { formatGeoLocation, formatGeoNetwork } from '@/shared/lib/ip-geo'
import { analysisSearch, dimensions, formatUserRefsFull, metrics, searchText, type Dimension, type Metric, type AnalysisSearch } from '@/shared/lib/connection-analysis'

export type TrafficFilters = AnalysisSearch & {
 q?: string; node?: string; user_id?: string; protocol?: string; outbound?: string; activity?: string; local_user?: string;
 from?: string; to?: string; scope?: 'inbounds' | 'local' | 'outbounds'; sort?: 'name' | 'bytes' | 'created'; granularity?: 'hour' | 'month';
 traffic_view?: TrafficView
}

export function parseSelectedNodes(node?: string): string[] {
 if (!node) return []
 const seen = new Set<string>()
 const out: string[] = []
 for (const part of node.split(',')) {
  const id = part.trim()
  if (id && !seen.has(id)) {
   seen.add(id)
   out.push(id)
  }
 }
 return out
}

export function formatSelectedNodes(ids: string[]): string | undefined {
 const unique = [...new Set(ids.map(id => id.trim()).filter(Boolean))]
 return unique.length ? unique.join(',') : undefined
}
export const trafficViews = [
 { value: 'live', label: '实时' },
 { value: 'minutes', label: '分钟' },
 { value: 'connections', label: '历史连接' },
 { value: 'managed-users', label: '授权用户' },
 { value: 'ledger', label: '用量总览' },
] as const
export type TrafficView = (typeof trafficViews)[number]['value']

export function trafficSearch(raw: Record<string, unknown>): TrafficFilters {
 const text = (key: string, max = 100) => searchText(raw[key], max)
 return {
  ...analysisSearch(raw),
  traffic_view: trafficViews.find(({ value }) => value === raw.traffic_view)?.value,
  local_user: text('local_user'),
  outbound: text('outbound'),
  node: text('node', 1200),
  user_id: text('user_id'),
  protocol: text('protocol'),
  activity: ['active', 'removed'].includes(String(raw.activity)) ? String(raw.activity) : undefined,
  from: text('from'),
  to: text('to'),
  scope: ['inbounds', 'local', 'outbounds'].includes(String(raw.scope)) ? raw.scope as TrafficFilters['scope'] : undefined,
  granularity: raw.granularity === 'hour' || raw.granularity === 'month' ? raw.granularity : undefined,
 }
}

// Bookmarks from the combined page have no view parameter. Keep their
// filters intact and open the view they most specifically refer to.
export function resolveTrafficView(search: TrafficFilters, hash = ''): TrafficView {
 if (search.traffic_view) return search.traffic_view
 if (hash.replace(/^#/, '') === 'connection-analysis') return 'connections'
 if (search.minute_range || search.minute_to) return 'minutes'
 if (Object.entries(search).some(([key, value]) => key.startsWith('conn_') && value !== undefined)) return 'connections'
 if (search.live_dimension) return 'live'
 if (search.node || search.user_id || search.from || search.to || search.scope || search.protocol || search.outbound || search.q || search.activity || search.local_user || search.granularity || search.sort) return 'ledger'
 return 'live'
}

export function updateTrafficSearch(previous: TrafficFilters, next: TrafficFilters, view: TrafficView): TrafficFilters {
 const resetPage = (['node', 'user_id', 'protocol', 'outbound', 'from', 'to'] as const)
  .some(key => Object.hasOwn(next, key) && (previous[key] || '') !== (next[key] || ''))
 return {
  ...trafficSearch(previous),
  q: previous.q,
  sort: previous.sort,
  traffic_view: view,
  ...(resetPage ? { conn_page: undefined } : {}),
  ...next,
 }
}
// Start a fresh attribution drill-down: only the ledger row and its date
// scope should constrain the result, not any earlier connection filters.
export function sourceIpDrill(node: string, inbound: string, dates: Pick<TrafficFilters, 'from' | 'to'>): TrafficFilters {
 return { traffic_view: 'connections', node, conn_inbound: inbound, from: dates.from, to: dates.to, conn_dimension: 'source_ips', conn_metric: 'bytes', conn_sort: 'bytes' }
}

export function calendarDate(value = Date.now()) { return new Date(value + 8 * 3600_000).toISOString().slice(0, 10) }
export function presetDates(preset: string, now = Date.now()) {
 const today = calendarDate(now)
 if (preset === 'all') return { from: '', to: '' }
 if (preset === 'month') return { from: today.slice(0, 7) + '-01', to: today }
 const days = preset === 'month30' ? 29 : preset === 'week' ? 6 : preset === 'yesterday' ? 1 : 0
 return { from: calendarDate(now - days * 86400_000), to: preset === 'yesterday' ? calendarDate(now - 86400_000) : today }
}
export function dateError(from?: string, to?: string) {
 if (!from && !to) return ''
 if (!from || !to) return '请选择开始日期和结束日期。'
 const valid = (day: string) => /^\d{4}-\d{2}-\d{2}$/.test(day) && Number.isFinite(Date.parse(day)) && new Date(day).toISOString().slice(0, 10) === day
 if (!valid(from) || !valid(to)) return '请输入有效日期。'
 if (from > to) return '结束日期不能早于开始日期。'
 if (to > calendarDate()) return '结束日期不能晚于今天。'
 if (Date.parse(to) - Date.parse(from) > 365 * 86400_000) return '一次最多查询 366 天。'
 return ''
}
export function trafficViewDateError(from?: string, to?: string, mode: 'ledger' | 'connections' | 'managed-users' = 'ledger') {
 const invalid = dateError(from, to)
 if (invalid || !from || !to || mode === 'ledger') return invalid
 if (Date.parse(to) - Date.parse(from) < 90 * 86_400_000) return ''
 return mode === 'connections' ? '连接明细最多查询 90 天。' : '授权用户用量最多查询 90 天。'
}
// 按小时趋势一次最多 7 天；未选日期时服务端返回最近两天。
export function hourlyAllowed(from?: string, to?: string) {
 return !from || !to || Date.parse(to) - Date.parse(from) <= 6 * 86400_000
}
// 某个月在统计时区内的起止日期，结束日期不超过今天。
export function monthRange(month: string, now = Date.now()) {
 const [year, index] = month.split('-').map(Number), last = new Date(Date.UTC(year, index, 0)).toISOString().slice(0, 10), today = calendarDate(now)
 return { from: `${month}-01`, to: last > today ? today : last }
}
export function sortTraffic<T extends { upload_bytes: string; download_bytes: string }>(rows: T[], sort: string | undefined, name: (row: T) => string) {
 return [...rows].sort((a,b) => { if (sort !== 'name') { const diff = BigInt(totalBytes(b)) - BigInt(totalBytes(a)); if (diff !== 0n) return diff > 0n ? 1 : -1 } return name(a).localeCompare(name(b)) })
}
export function trafficTotals(rows: { upload_bytes: string; download_bytes: string }[]) {
 return rows.reduce((sum,row) => ({upload_bytes:(BigInt(sum.upload_bytes)+BigInt(row.upload_bytes)).toString(),download_bytes:(BigInt(sum.download_bytes)+BigInt(row.download_bytes)).toString()}), {upload_bytes:'0',download_bytes:'0'})
}
export function knownTrafficNodes(report: Schema['TrafficReport']) {
 const unavailable = new Set(report.periods.filter(p => p.status === 'unavailable').map(p => p.node_id))
 // Lifetime counters need a real snapshot. Historical windows may be available
 // from archived ledgers even when the current runtime has not yet sampled.
 return report.nodes.filter(n => !unavailable.has(n.id) && (report.from || n.quality.sampled_at))
}

export function minuteNavigation(report: Pick<Schema['LiveMinuteReport'], 'from' | 'to' | 'as_of' | 'retention_days'>, minutes: number) {
 const minute = 60_000
 const limit = (Math.floor(Date.parse(report.as_of) / minute) + 1) * minute
 const oldest = limit - report.retention_days * 86_400_000
 const from = Date.parse(report.from), next = Date.parse(report.to) + minutes * minute
 return {
  oldest,
  // Server windows are [from, to); as_of may have seconds inside the last bucket.
  earlier: from > oldest ? report.from : undefined,
  later: next < limit ? new Date(next).toISOString() : undefined,
 }
}

export type TrafficRank = { id: string; name: string; upload_bytes: string; download_bytes: string; filter: TrafficFilters }
export function trafficProtocolLabel(protocol: string) { return protocol === 'unknown' ? '历史协议未区分' : protocol.toUpperCase() }
export function trafficRankings(report: Schema['TrafficReport'], scope: TrafficFilters['scope'] = 'inbounds') {
 const nodes = knownTrafficNodes(report)
 const byNode = new Map<string, TrafficRank>(), byIdentity = new Map<string, TrafficRank>()
 const add = (map: Map<string, TrafficRank>, id: string, name: string, row: { upload_bytes: string; download_bytes: string }, filter: TrafficFilters) => {
  const old = map.get(id)
  map.set(id, { id, name, ...trafficTotals(old ? [old, row] : [row]), filter })
 }
 for (const node of nodes) {
  const rows = scope === 'local' ? node.local_users : scope === 'outbounds' ? node.outbounds : node.inbounds
  add(byNode, node.id, node.name, trafficTotals(rows), { node: node.id })
  if (scope === 'inbounds') for (const row of node.inbounds) add(byIdentity, row.protocol, trafficProtocolLabel(row.protocol), row, { protocol: row.protocol })
  else if (scope === 'outbounds') for (const row of node.outbounds) add(byIdentity, row.tag, row.tag, row, { outbound: row.tag })
  else for (const row of node.local_users) add(byIdentity, JSON.stringify([node.id, row.name]), `${row.name} · ${node.name}`, row, { node: node.id, local_user: row.name })
 }
 return { nodes: sortTraffic([...byNode.values()], 'bytes', r => r.name), identities: sortTraffic([...byIdentity.values()], 'bytes', r => r.name) }
}

export function trafficCsv(report: Schema['TrafficReport'], scope: TrafficFilters['scope'] = 'inbounds') {
 const range = report.from && report.to ? `${report.from} 至 ${report.to}` : '全部累计'
 const state = (active: boolean) => active ? '当前' : '已移除'
 const nodes = knownTrafficNodes(report)
 const table = scope === 'local'
  ? [['节点', '节点 ID', '本地用户', '记录状态', '上传字节', '下载字节', '合计字节', '首次纳入采集', '统计范围'], ...nodes.flatMap(n => n.local_users.map(u => [n.name, n.id, u.name, state(u.active), u.upload_bytes, u.download_bytes, totalBytes(u), u.started_at, range]))]
  : scope === 'outbounds'
  ? [['节点', '节点 ID', '出站标签', '记录状态', '上传字节', '下载字节', '合计字节', '首次纳入采集', '统计范围'], ...nodes.flatMap(n => n.outbounds.map(o => [n.name, n.id, o.tag, state(o.active), o.upload_bytes, o.download_bytes, totalBytes(o), o.started_at, range]))]
  : [['节点', '节点 ID', '入口', '协议', '端口', '记录状态', '上传字节', '下载字节', '合计字节', '首次纳入采集', '统计范围'], ...nodes.flatMap(n => n.inbounds.map(i => [n.name, n.id, i.tag, i.protocol, i.port, state(i.active), i.upload_bytes, i.download_bytes, totalBytes(i), i.started_at, range]))]
 return csvDocument(table)
}
function csvDocument(rows: (string | number)[][]) {
 return '\uFEFF' + rows.map(row => row.map(csvSafeCell).join(',')).join('\r\n') + '\r\n'
}
export function connectionRankingCsv(
 report: Schema['TrafficConnectionReport'],
 dimension: Dimension,
 metric: Metric,
 overrideRows?: Schema['TrafficConnectionSummary'][],
) {
 const rows = overrideRows ?? report.summary[dimension] ?? []
 const includeGeo = dimension === 'source_ips' || dimension === 'destination_ips'
 const includeUsers = dimension === 'source_ips'
 const includeUserLabel = dimension === 'users'
 const header = includeUsers
  ? ['排名', '维度', '值', '对应用户', '归属地', '运营商/ASN', '指标', '连接数', '上传字节', '下载字节', '合计字节', '开始时间', '结束时间（不含）', '排行条数', '节点历史缺口']
  : includeGeo
  ? ['排名', '维度', '值', '归属地', '运营商/ASN', '指标', '连接数', '上传字节', '下载字节', '合计字节', '开始时间', '结束时间（不含）', '排行条数', '节点历史缺口']
  : includeUserLabel
  ? ['排名', '维度', '用户名称', '用户 ID', '指标', '连接数', '上传字节', '下载字节', '合计字节', '开始时间', '结束时间（不含）', '排行条数', '节点历史缺口']
  : ['排名', '维度', '值', '指标', '连接数', '上传字节', '下载字节', '合计字节', '开始时间', '结束时间（不含）', '排行条数', '节点历史缺口']
 return csvDocument([header, ...rows.map((r, i) => includeUsers
  ? [i + 1, dimensions[dimension].label, r.name, formatUserRefsFull(r.users, r.user_count), r.geo ? formatGeoLocation(r.geo) : '', r.geo ? formatGeoNetwork(r.geo, true) : '', metrics[metric], r.connections, r.upload_bytes, r.download_bytes, String(BigInt(r.upload_bytes) + BigInt(r.download_bytes)), report.from, report.to, rows.length, report.history_gap ? '有' : '未标记']
  : includeGeo
  ? [i + 1, dimensions[dimension].label, r.name, r.geo ? formatGeoLocation(r.geo) : '', r.geo ? formatGeoNetwork(r.geo, true) : '', metrics[metric], r.connections, r.upload_bytes, r.download_bytes, String(BigInt(r.upload_bytes) + BigInt(r.download_bytes)), report.from, report.to, rows.length, report.history_gap ? '有' : '未标记']
  : includeUserLabel
  ? [i + 1, dimensions[dimension].label, r.label || r.name, r.name, metrics[metric], r.connections, r.upload_bytes, r.download_bytes, String(BigInt(r.upload_bytes) + BigInt(r.download_bytes)), report.from, report.to, rows.length, report.history_gap ? '有' : '未标记']
  : [i + 1, dimensions[dimension].label, r.name, metrics[metric], r.connections, r.upload_bytes, r.download_bytes, String(BigInt(r.upload_bytes) + BigInt(r.download_bytes)), report.from, report.to, rows.length, report.history_gap ? '有' : '未标记'],
 )])
}
export function liveSourceIpRankingCsv(
 live: Schema['LiveTraffic'],
 rows: Array<{ ip: string; upBps: number; downBps: number; bytes: bigint; conns: number; geo?: Schema['IPGeolocation']; users?: string[] }>,
) {
 const header = ['排名', '来源 IP', '对应用户', '归属地', '运营商/ASN', '活跃连接数', '上传速率 B/s', '下载速率 B/s', '合计速率 B/s', '当前连接累计字节', '最近采样']
 return csvDocument([header, ...rows.map((r, i) => [
  i + 1,
  r.ip,
  r.users?.join('、') ?? '',
  r.geo ? formatGeoLocation(r.geo) : '',
  r.geo ? formatGeoNetwork(r.geo, true) : '',
  r.conns,
  r.upBps,
  r.downBps,
  r.upBps + r.downBps,
  r.bytes.toString(),
  live.sampled_at ?? '',
 ])])
}
export function liveRankingCsv(live: Schema['LiveTraffic'], dimension: 'domains' | 'destination_ips') {
 const rank = live.rankings
 const rows = rank?.[dimension] ?? []
 const header = ['排名', '维度', '值', '活跃连接数', '已传输上传字节', '已传输下载字节', '观测上传 B/s', '观测下载 B/s', '最近采样', '排行条数', '目标覆盖节点', '速率覆盖节点', '应采节点', '候选截断节点']
 return csvDocument([header, ...rows.map((r, i) => {
   const known = rank && rank.rate_nodes > 0 && (rank.rate_nodes === rank.sampled_nodes || r.upload_bps + r.download_bps > 0)
   return [i + 1, dimensions[dimension].label, r.name, r.active_connections, r.upload_bytes, r.download_bytes, known ? r.upload_bps : '', known ? r.download_bps : '', live.sampled_at ?? '', rows.length, rank?.sampled_nodes ?? 0, rank?.rate_nodes ?? 0, live.expected_node_count, (dimension === 'domains' ? rank?.domain_truncated_nodes : rank?.ip_truncated_nodes) ?? 0]
 })])
}
export function downloadTrafficCsv(content: string, filename: string) {
 const url = URL.createObjectURL(new Blob([content], { type: 'text/csv;charset=utf-8' }))
 const link = document.createElement('a'); link.href = url; link.download = filename; link.click()
 window.setTimeout(() => URL.revokeObjectURL(url), 0)
}
