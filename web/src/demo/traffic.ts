import type { Schema } from '../api/types'
import { bucketTime, dimensions, filterDimensions, metricValue, type Dimension, type Metric } from '../lib/connection-analysis'
import { calendarDate, dateError, hourlyAllowed, sortTraffic, trafficTotals, trafficViewDateError } from '../lib/traffic'

type State = { nodes: Schema['Node'][] }

const DEMO_GEO_BY_IP: Record<string, Schema['IPGeolocation']> = {
 '198.51.100.10': { source: 'ipip', country_code: 'CN', country: '中国', subdivision: '广东省', city: '深圳市', district: '南山区', isp: '电信', asn: 4134, as_org: 'Chinanet', database_date: '2026-12-23' },
 '198.51.100.11': { source: 'ipip', country_code: 'CN', country: '中国', subdivision: '上海市', isp: '电信', asn: 4812, as_org: 'China Telecom (Group)', database_date: '2026-12-23' },
 '198.51.100.12': { source: 'ipip', country_code: 'CN', country: '中国', subdivision: '北京市', isp: '联通', asn: 4808, as_org: 'China Unicom Beijing', database_date: '2026-12-23' },
 '2001:db8:1::2': { source: 'maxmind', country_code: 'JP', country: '日本', subdivision: '东京都', city: '东京', asn: 2497, as_org: 'Internet Initiative Japan Inc.', accuracy_radius_km: 20, database_date: '2026-12-25' },
 '192.0.2.10': { source: 'maxmind', country_code: 'US', country: '美国', subdivision: '加利福尼亚州', city: '圣何塞', asn: 15169, as_org: 'Google LLC', accuracy_radius_km: 25, database_date: '2026-12-25' },
 '2001:db8::2': { source: 'maxmind', country_code: 'JP', country: '日本', subdivision: '东京都', city: '东京', asn: 2516, as_org: 'KDDI CORPORATION', accuracy_radius_km: 20, database_date: '2026-12-25' },
 '104.18.1.10': { source: 'maxmind', country_code: 'US', country: '美国', subdivision: '加利福尼亚州', city: '旧金山', asn: 13335, as_org: 'Cloudflare, Inc.', accuracy_radius_km: 15, database_date: '2026-12-25' },
 '104.18.2.10': { source: 'maxmind', country_code: 'SG', country: '新加坡', asn: 3758, as_org: 'SingNet', accuracy_radius_km: 10, database_date: '2026-12-25' },
 '104.18.3.10': { source: 'maxmind', country_code: 'HK', country: '香港', asn: 9269, as_org: 'Hong Kong Broadband Network Ltd.', accuracy_radius_km: 10, database_date: '2026-12-25' },
 '104.18.4.10': { source: 'maxmind', country_code: 'JP', country: '日本', subdivision: '东京都', city: '东京', asn: 7500, as_org: 'WIDE Project', accuracy_radius_km: 20, database_date: '2026-12-25' },
 '104.18.5.10': { source: 'maxmind', country_code: 'GB', country: '英国', city: '伦敦', asn: 2818, as_org: 'BBC', accuracy_radius_km: 20, database_date: '2026-12-25' },
 '104.18.6.10': { source: 'maxmind', country_code: 'DE', country: '德国', subdivision: '萨克森自由州', city: 'Falkenstein', asn: 24940, as_org: 'Hetzner Online GmbH', accuracy_radius_km: 20, database_date: '2026-12-25' },
 '8.8.8.8': { source: 'maxmind', country_code: 'US', country: '美国', asn: 15169, as_org: 'Google LLC', is_anycast: true, accuracy_radius_km: 1000, database_date: '2026-12-25' },
 '1.1.1.1': { source: 'maxmind', country_code: 'AU', country: '澳大利亚', asn: 13335, as_org: 'Cloudflare, Inc.', is_anycast: true, database_date: '2026-12-25' },
}

export function demoGeoLookup(raw?: string): Schema['IPGeolocation'] | undefined {
 if (!raw) return undefined
 let clean = raw.trim()
 if (clean.startsWith('[')) {
  const idx = clean.indexOf(']')
  if (idx > 1) clean = clean.slice(1, idx)
 } else if ((clean.match(/:/g)?.length ?? 0) === 1) {
  clean = clean.slice(0, clean.indexOf(':'))
 }
 return DEMO_GEO_BY_IP[clean]
}

const DEMO_SENSITIVE_PORTS = new Set([22, 23, 25, 135, 139, 445, 1433, 3306, 3389, 5432, 6379])
const DEMO_PORT_GROUPS: Record<string, (p: number) => boolean> = {
 web: p => [80, 443, 8080, 8443].includes(p),
 dns: p => [53, 853, 5353].includes(p),
 ssh_rdp: p => [22, 3389, 5900].includes(p),
 mail: p => [25, 110, 143, 465, 587, 993, 995].includes(p),
 sensitive: p => DEMO_SENSITIVE_PORTS.has(p),
 high_ports: p => p >= 10000,
}

function demoFilterNodes(nodes: Schema['Node'][], params: URLSearchParams) {
 const raw = (params.get('nodes') || params.get('node') || '').trim()
 if (!raw) return nodes
 const set = new Set(raw.split(',').map(s => s.trim()).filter(Boolean))
 return set.size ? nodes.filter(n => set.has(n.id)) : nodes
}

export function demoTraffic(state: State, params: URLSearchParams, now: number): Schema['TrafficReport'] {
 const from = params.get('from') || '', to = params.get('to') || ''
 const scope = (['inbounds', 'local', 'outbounds'].includes(params.get('scope') || '') ? params.get('scope') : 'inbounds') as Schema['TrafficReport']['scope']
 const requested = params.get('granularity'), granularity = requested === 'hour' || requested === 'month' ? requested : 'day'
 if (dateError(from, to)) throw new Error(dateError(from, to))
 if (granularity === 'hour' && !hourlyAllowed(from, to)) throw new Error('按小时查看最多选择 7 天')
 const selected = demoFilterNodes(state.nodes, params)
 const q = (params.get('q') || '').toLowerCase(), protocol = params.get('protocol'), outbound = params.get('outbound'), activity = params.get('activity')
 const factor = from ? 10n : 1n
 const bytes = <T extends { upload_bytes: string; download_bytes: string }>(r: T) => ({ ...r, upload_bytes: (BigInt(r.upload_bytes) / factor).toString(), download_bytes: (BigInt(r.download_bytes) / factor).toString() })
 const nodes = selected.map(n => {
  const inbounds = n.inbounds.filter(i => (!protocol || i.protocol === protocol) && (!q || `${i.tag} ${i.protocol} ${i.port} ${n.name}`.toLowerCase().includes(q)) && (!activity || i.active === (activity === 'active'))).map(bytes)
  const outbounds = n.outbounds.filter(o => (!outbound || o.tag === outbound) && (!q || `${o.tag} ${n.name}`.toLowerCase().includes(q)) && (!activity || o.active === (activity === 'active'))).map(bytes)
  const local_users = n.local_users.filter(u => (!params.get('local_user') || u.name === params.get('local_user')) && (!q || `${u.name} ${n.name}`.toLowerCase().includes(q)) && (!activity || u.active === (activity === 'active'))).map(bytes)
  const inSum = trafficTotals(inbounds), outSum = trafficTotals(outbounds)
  return { ...n, inbounds, outbounds, local_users, inbound_upload_bytes: inSum.upload_bytes, inbound_download_bytes: inSum.download_bytes, outbound_upload_bytes: outSum.upload_bytes, outbound_download_bytes: outSum.download_bytes }
 })
 const yearAgo = new Date(now + 8 * 3600_000); yearAgo.setUTCDate(1); yearAgo.setUTCMonth(yearAgo.getUTCMonth() - 11)
 const trendFrom = from || (granularity === 'month' ? yearAgo.toISOString().slice(0, 10) : calendarDate(now - (granularity === 'hour' ? 1 : 6) * 86400000)), trendTo = to || calendarDate(now)
 const days: string[] = []
 for (let ms = Date.parse(trendFrom); ms <= Date.parse(trendTo); ms += 86400000) days.push(new Date(ms).toISOString().slice(0, 10))
 const historyStart = calendarDate(now - 14 * 86400000), available = days.filter(day => day >= historyStart)
 const rows = scope === 'local' ? nodes.flatMap(n => n.local_users) : scope === 'outbounds' ? nodes.flatMap(n => n.outbounds) : nodes.flatMap(n => n.inbounds)
 const total = trafficTotals(rows)
 const trend: Schema['TrafficDay'][] = days.map(day => {
  if (!nodes.length || !available.includes(day)) return { date: day, upload_bytes: null, download_bytes: null, status: 'unavailable' }
  const divide = (value: string) => {
   const period = BigInt(value) / (from ? 1n : 10n), size = BigInt(available.length)
   return (period / size + (day === available.at(-1) ? period % size : 0n)).toString()
  }
  return { date: day, upload_bytes: divide(total.upload_bytes), download_bytes: divide(total.download_bytes), status: 'partial' }
 })
 const currentHour = new Date(now + 8 * 3600_000).toISOString().slice(0, 13)
 const hours: Schema['TrafficDay'][] = trend.flatMap(day => {
  const labels = Array.from({ length: 24 }, (_, hour) => `${day.date}T${String(hour).padStart(2, '0')}`).filter(label => label <= currentHour)
  return labels.map((label, index) => {
   if (day.upload_bytes === null || day.download_bytes === null) return { date: `${label}:00`, upload_bytes: null, download_bytes: null, status: 'unavailable' as const }
   const share = (value: string) => (BigInt(value) / BigInt(labels.length) + (index === labels.length - 1 ? BigInt(value) % BigInt(labels.length) : 0n)).toString()
   return { date: `${label}:00`, upload_bytes: share(day.upload_bytes), download_bytes: share(day.download_bytes), status: day.status }
  })
 })
 const months: Schema['TrafficDay'][] = []
 for (const day of trend) {
  let month = months.at(-1)
  if (month?.date !== day.date.slice(0, 7)) months.push(month = { date: day.date.slice(0, 7), upload_bytes: null, download_bytes: null, status: day.status })
  if (day.status !== month.status) month.status = 'partial'
  if (day.upload_bytes === null || day.download_bytes === null) continue
  month.upload_bytes = (BigInt(month.upload_bytes ?? '0') + BigInt(day.upload_bytes)).toString()
  month.download_bytes = (BigInt(month.download_bytes ?? '0') + BigInt(day.download_bytes)).toString()
 }
 return { nodes, periods: nodes.map(n => ({ node_id: n.id, history_started_at: n.quality.started_at, status: !from ? 'cumulative' : available.length ? 'partial' : 'unavailable' })), from, to, scope, granularity, trend: granularity === 'hour' ? hours : granularity === 'month' ? months : trend, trend_from: trendFrom, trend_to: trendTo, timezone: 'Asia/Singapore', as_of: new Date(now).toISOString() }
}

export function demoTrafficLive(state: State, params: URLSearchParams, now: number): Schema['LiveTraffic'] {
 const selected = demoFilterNodes(state.nodes, params)
 const reporting = selected.filter(n => n.live_fresh)
 const measured = reporting.filter(n => n.live_rate_valid !== false)
 const points: Schema['LivePoint'][] = Array.from({ length: reporting.length ? 24 : 0 }, (_, idx) => {
  const wave = 0.75 + 0.25 * Math.sin((now / 2000) + idx * 0.45)
  const up = Math.round(measured.reduce((s, n) => s + n.upload_bps, 0) * wave)
  const down = Math.round(measured.reduce((s, n) => s + n.download_bps, 0) * wave)
  const act = reporting.reduce((s, n) => s + n.active_connections, 0)
  return { timestamp: new Date(now - (23 - idx) * 2000).toISOString(), upload_bps: up, download_bps: down, active_connections: act, sampled_nodes: reporting.length, rate_nodes: measured.length }
 })
 const nodes: Schema['LiveNode'][] = reporting.map(n => ({
  node_id: n.id,
  sampled_at: new Date(now).toISOString(),
  received_at: new Date(now).toISOString(),
  fresh: n.live_fresh, rate_valid: n.live_rate_valid !== false,
  upload_bps: n.upload_bps,
  download_bps: n.download_bps,
  active_connections: n.active_connections,
  inbounds: n.inbounds.map(i => ({ tag: i.tag, upload_bps: Math.round(n.upload_bps / 2), download_bps: Math.round(n.download_bps / 2) })),
  outbounds: n.outbounds.map(o => ({ tag: o.tag, upload_bps: Math.round(n.upload_bps / 2), download_bps: Math.round(n.download_bps / 2) })),
  history: points.slice(-12).map(p => ({ ...p, sampled_nodes: 1, rate_nodes: n.live_rate_valid === false ? 0 : 1, upload_bps: n.upload_bps, download_bps: n.download_bps, active_connections: n.active_connections })),
 }))
 const active_items: Schema['TrafficConnection'][] = selected.filter(n => n.live_fresh).slice(0, 6).map((n, idx) => {
  const srcIp = idx % 3 === 2 ? '2001:db8:1::2' : `198.51.100.${10 + (idx % 3)}`
  const dstIp = `104.18.${idx + 1}.10`
  const port = idx === 3 ? 22 : 443
  return {
   node_id: n.id,
   connection_id: `live-${n.id}-${idx}`,
   inbound_id: '',
   inbound: 'anytls-in',
   inbound_type: 'anytls',
   network: idx % 2 === 0 ? 'tcp' : 'udp',
   domain: idx % 2 === 0 ? 'stream.example.com' : 'api.github.com',
   destination: `${dstIp}:${port}`,
   destination_ip: dstIp,
   destination_port: port,
   source: `${srcIp.includes(':') ? `[${srcIp}]` : srcIp}:52000`,
   source_ip: srcIp,
   source_geo: demoGeoLookup(srcIp),
   destination_geo: demoGeoLookup(dstIp),
   outbound: idx % 2 === 0 ? 'warp-out' : 'direct',
   outbound_type: idx % 2 === 0 ? 'wireguard' : 'direct',
   chain: [idx % 2 === 0 ? 'warp-out' : 'direct'],
   rule: idx % 2 === 0 ? 'geosite:streaming' : 'final',
   upload_bytes: String((idx + 1) * 32768),
   download_bytes: String((idx + 1) * 1048576),
   upload_bps: n.live_rate_valid === false ? 0 : Math.max(1024, Math.round(n.upload_bps / (idx + 1))),
   download_bps: n.live_rate_valid === false ? 0 : Math.max(8192, Math.round(n.download_bps / (idx + 1))),
   started_at: new Date(now - (idx + 1) * 15_000).toISOString(),
   closed_at: '',
  }
 })
 const latest = points.at(-1) ?? { upload_bps: 0, download_bps: 0, active_connections: 0 }
 return {
  as_of: new Date(now).toISOString(),
  sampled_at: reporting.length ? new Date(now).toISOString() : null,
  fresh_node_count: reporting.length,
  rate_node_count: measured.length,
  expected_node_count: selected.length,
  upload_bps: latest.upload_bps,
  download_bps: latest.download_bps,
  active_connections: latest.active_connections,
  nodes,
  history: points,
  active_items,
  rankings: liveRankingFixtures(reporting),
  ip_geolocation: { world: 'ready', asn: 'ready', china_ipv4: 'ready', china_ipv6: 'ready' },
 }
}

function liveRankingFixtures(nodes: Schema['Node'][]) {
  const measured = nodes.filter(n => n.live_rate_valid !== false)
  const targets = (ip: boolean): Schema['LiveTarget'][] => [0, 1].map(index => {
    const share = index ? 0.3 : 0.5
    const name = ip ? ['192.0.2.10', '2001:db8::2'][index] : ['example-1.com', 'example-2.com'][index]
    return {
      name,
      active_connections: nodes.reduce((s, n) => s + Math.floor(n.active_connections * share), 0),
      upload_bps: measured.reduce((s, n) => s + Math.floor(n.upload_bps * share), 0),
      download_bps: measured.reduce((s, n) => s + Math.floor(n.download_bps * share), 0),
      upload_bytes: String(nodes.length * (2 - index) * 198654),
      download_bytes: String(nodes.length * (2 - index) * 624171),
      ...(ip ? { geo: demoGeoLookup(name) } : {}),
    }
  }).filter(row => row.active_connections > 0)
  const domains = targets(false), destination_ips = targets(true)
  return { sampled_nodes: nodes.length, rate_nodes: measured.length, truncated_nodes: 0, domain_truncated_nodes: 0, ip_truncated_nodes: 0, domain_connections: domains.reduce((s, r) => s + r.active_connections, 0), ip_connections: destination_ips.reduce((s, r) => s + r.active_connections, 0), domains, destination_ips }
}

export function demoTrafficMinutes(state: State, params: URLSearchParams, now: number): Schema['LiveMinuteReport'] {
  const nodes = demoFilterNodes(state.nodes, params), reporting = nodes.filter(n => n.live_fresh)
  const minutes = Number(params.get('minutes') || 60)
  const end = params.has('to') ? Math.floor(Date.parse(params.get('to')!) / 60_000) * 60_000 : (Math.floor(now / 60_000) + 1) * 60_000
  if (![60, 360, 1440].includes(minutes) || !Number.isFinite(end) || end > (Math.floor(now / 60_000) + 1) * 60_000 || end <= now - 7 * 86_400_000) throw Error('回看区间无效')
  const start = Math.max(end - minutes * 60_000, Math.ceil((now - 7 * 86_400_000) / 60_000) * 60_000)
  const points = Array.from({ length: Math.round((end - start) / 60_000) }, (_, i) => {
    const stamp = start + i * 60_000, wave = 0.6 + 0.3 * Math.sin(stamp / 240_000)
    const sampled = i % 15 === 0 ? [] : reporting
    const measured = sampled.filter(n => n.live_rate_valid !== false)
    return { timestamp: new Date(stamp).toISOString(), rate_nodes: measured.length, rate_sample_count: measured.length * 10, sampled_nodes: sampled.length, sample_count: sampled.length * 10,
      avg_upload_bps: measured.length ? measured.reduce((s, n) => s + Math.round(n.upload_bps * wave), 0) : null,
      avg_download_bps: measured.length ? measured.reduce((s, n) => s + Math.round(n.download_bps * wave), 0) : null,
      peak_node_upload_bps: measured.length ? Math.max(...measured.map(n => Math.round(n.upload_bps * (wave + 0.3)))) : null,
      peak_node_download_bps: measured.length ? Math.max(...measured.map(n => Math.round(n.download_bps * (wave + 0.3)))) : null,
      avg_active_connections: sampled.length ? Math.round(sampled.reduce((s, n) => s + n.active_connections, 0) * wave) : null,
    }
  })
  return { as_of: new Date(now).toISOString(), from: new Date(start).toISOString(), to: new Date(end).toISOString(), retention_days: 7, expected_node_count: nodes.length, points }
}

export function demoTrafficConnections(state: State, params: URLSearchParams, now: number): Schema['TrafficConnectionReport'] {
  const from = params.get('from'), to = params.get('to')
  const start = from ? Date.parse(from + 'T00:00:00+08:00') : now - 86_400_000
  const end = to ? Date.parse(to + 'T00:00:00+08:00') + 86_400_000 : now
  if (!!from !== !!to || !Number.isFinite(start) || !Number.isFinite(end) || end <= start || end - start > 90 * 86_400_000) throw Error('连接明细日期无效')
  const selected = demoFilterNodes(state.nodes, params)
  const columns = { source_ips: 'source_ip', domains: 'domain', destination_ips: 'destination_ip', destination_ports: 'destination_port', networks: 'network', protocols: 'inbound_type', inbounds: 'inbound', outbounds: 'outbound', rules: 'rule', destinations: 'destination', nodes: 'node_id', sources: 'source', outbound_types: 'outbound_type' } as const
  const qStr = (params.get('q') || '').trim().toLowerCase()
  const minBytes = Number(params.get('min_bytes') || 0)
  const minDur = Number(params.get('min_duration_sec') || 0)
  const direction = params.get('direction') || ''
  const portGroup = params.get('port_group') || ''
  const ipVersion = params.get('ip_version') || ''
  const excludeDirect = params.get('exclude_direct') === '1' || params.get('exclude_direct') === 'true'
  const srcCountry = (params.get('source_country') || '').toUpperCase()
  const dstCountry = (params.get('destination_country') || '').toUpperCase()
  const normAsn = (v: string | null) => {
    const s = (v || '').trim().toUpperCase()
    if (!s) return ''
    return s.startsWith('AS') ? s : `AS${s}`
  }
  const srcAsn = normAsn(params.get('source_asn'))
  const dstAsn = normAsn(params.get('destination_asn'))

  const items: Schema['TrafficConnection'][] = []
  for (const [nodeIdx, node] of selected.entries()) for (const [index, inbound] of node.inbounds.filter(i => i.active).slice(0, 4).entries()) {
    const odd = index % 2 === 1
    const domain = `example-${index + 1}.com`
    const ip = odd ? '2001:db8::2' : '192.0.2.10'
    const isSensitiveRow = index === 1 && nodeIdx % 3 === 1
    const isBlockedRow = index === 1 && nodeIdx % 3 === 2
    const port = isSensitiveRow ? 22 : odd ? 8443 : 443
    const source_ip = index % 4 === 2 ? undefined : odd ? '2001:db8:1::2' : '198.51.100.10'
    const source = !source_ip ? '' : `${odd ? '[' + source_ip + ']' : source_ip}:${50_000 + index}`
    const started = now - (index + 1) * 3_600_000 - 1000 * Number(node.id.match(/\d+$/)?.[0] ?? 0)
    const durationMs = (index === 0 && nodeIdx === 0) ? 780_000 : 60_000
    const uploadBytes = isSensitiveRow ? 3_145_728 : (index + 1) * 2048
    const downloadBytes = (index === 0 && nodeIdx === 0) ? 62_914_560 : isSensitiveRow ? 524_288 : (4 - index) * 65536
    const outbound = isBlockedRow ? 'block' : odd ? 'direct' : 'warp-out'
    const outbound_type = isBlockedRow ? 'block' : odd ? 'direct' : 'wireguard'
    const row: Schema['TrafficConnection'] = {
      node_id: node.id, connection_id: `demo-${node.id}-${index}`, inbound_id: inbound.inbound_id ?? '', inbound: inbound.tag, inbound_type: inbound.protocol, network: odd ? 'udp' : 'tcp',
      domain, domain_source: 'requested', requested_destination: `${domain}:${port}`, destination: `${odd ? '[' + ip + ']' : ip}:${port}`, destination_ip: ip, destination_port: port, source, source_ip,
      source_geo: demoGeoLookup(source_ip),
      destination_geo: demoGeoLookup(ip),
      outbound, outbound_type, chain: [outbound], rule: isBlockedRow ? 'geosite:category-ads' : odd ? 'final' : 'geosite:streaming',
      upload_bytes: String(uploadBytes), download_bytes: String(downloadBytes), started_at: new Date(started).toISOString(), closed_at: new Date(started + durationMs).toISOString(),
    }
    const baseMatch = started >= start && started < end && Object.entries(filterDimensions).every(([id, def]) => {
      if (id === 'ip_versions' || id === 'source_countries' || id === 'destination_countries' || id === 'source_asns' || id === 'destination_asns') return true
      const value = params.get(def.field); if (!value) return true
      const observed = String(row[columns[id as keyof typeof columns]] ?? '')
      return params.get('match') === 'exact' || ['node', 'protocol', 'source_ip', 'destination_ip', 'destination_port', 'network', 'outbound_type'].includes(def.field) ? observed === value : observed.includes(value)
    })
    if (!baseMatch) continue
    if (qStr && ![row.domain, row.destination, row.destination_ip, row.source_ip, row.inbound, row.outbound, row.rule].filter(Boolean).join(' ').toLowerCase().includes(qStr)) continue
    if (minBytes > 0 && uploadBytes + downloadBytes < minBytes) continue
    if (minDur > 0 && durationMs / 1000 < minDur) continue
    if (direction === 'upload_heavy' && !(uploadBytes > downloadBytes)) continue
    if (direction === 'download_heavy' && !(downloadBytes >= uploadBytes)) continue
    if (portGroup && DEMO_PORT_GROUPS[portGroup] && !DEMO_PORT_GROUPS[portGroup](port)) continue
    if (ipVersion === 'ipv4' && ip.includes(':')) continue
    if (ipVersion === 'ipv6' && !ip.includes(':')) continue
    if (excludeDirect && row.inbound_type.toLowerCase() === 'direct') continue
    if (srcCountry && (row.source_geo?.country_code ?? '') !== srcCountry) continue
    if (dstCountry && (row.destination_geo?.country_code ?? '') !== dstCountry) continue
    if (srcAsn && (row.source_geo?.asn ? `AS${row.source_geo.asn}` : '') !== srcAsn) continue
    if (dstAsn && (row.destination_geo?.asn ? `AS${row.destination_geo.asn}` : '') !== dstAsn) continue
    items.push(row)
  }

  const rankMetric = (params.get('rank_by') ?? 'bytes') as Metric
  const rawSummaryBy = params.get('summary_by')
  const requested = rawSummaryBy === 'none'
    ? []
    : [...new Set([
      ...(rawSummaryBy ?? 'domains,destinations,rules,outbounds').split(','),
      'outbound_types', 'destination_ports', 'source_countries', 'destination_countries', 'source_asns', 'destination_asns',
    ])]
  const summary: Schema['TrafficConnectionReport']['summary'] = { domains: [], destinations: [], rules: [], outbounds: [] }
  for (const id of requested) {
    if (!Object.hasOwn(dimensions, id)) continue
    const dimension = id as Dimension, counts = new Map<string, Schema['TrafficConnectionSummary']>()
    for (const item of items) {
      let name: string
      let label: string | undefined
      let geo: Schema['IPGeolocation'] | undefined
      if (dimension === 'ip_versions') {
        name = item.destination_ip?.includes(':') ? 'ipv6' : item.destination_ip ? 'ipv4' : ''
      } else if (dimension === 'source_countries') {
        name = item.source_geo?.country_code ?? ''
        label = item.source_geo?.country
      } else if (dimension === 'destination_countries') {
        name = item.destination_geo?.country_code ?? ''
        label = item.destination_geo?.country
      } else if (dimension === 'source_asns') {
        name = item.source_geo?.asn ? `AS${item.source_geo.asn}` : ''
        label = name && item.source_geo?.as_org ? `${name} ${item.source_geo.as_org}` : name
      } else if (dimension === 'destination_asns') {
        name = item.destination_geo?.asn ? `AS${item.destination_geo.asn}` : ''
        label = name && item.destination_geo?.as_org ? `${name} ${item.destination_geo.as_org}` : name
      } else {
        name = String(item[columns[dimension as keyof typeof columns]] ?? '')
        if (dimension === 'source_ips') geo = item.source_geo
        if (dimension === 'destination_ips') geo = item.destination_geo
      }
      if (!name) continue
      const old = counts.get(name)
      counts.set(name, {
        name,
        ...(label ? { label } : old?.label ? { label: old.label } : {}),
        ...(geo ? { geo } : old?.geo ? { geo: old.geo } : {}),
        connections: (old?.connections ?? 0) + 1,
        upload_bytes: String(BigInt(old?.upload_bytes ?? 0) + BigInt(item.upload_bytes)),
        download_bytes: String(BigInt(old?.download_bytes ?? 0) + BigInt(item.download_bytes)),
      })
    }
    summary[dimension] = [...counts.values()].sort((a, b) => { const diff = metricValue(b, rankMetric) - metricValue(a, rankMetric); return diff === 0n ? a.name.localeCompare(b.name) : diff > 0n ? 1 : -1 }).slice(0, 20)
  }

  // Compute audit_insights
  const uniqSrc = new Set<string>(), uniqDom = new Set<string>(), uniqDst = new Set<string>()
  let tcpCnt = 0, udpCnt = 0, v4Cnt = 0, v6Cnt = 0, upHeavyCnt = 0, sensCnt = 0, blockCnt = 0, largeCnt = 0, longCnt = 0, directCnt = 0
  let tcpB = 0n, udpB = 0n, v4B = 0n, v6B = 0n, upHeavyB = 0n, sensB = 0n, blockB = 0n, largeB = 0n
  for (const item of items) {
    if (item.inbound_type.toLowerCase() === 'direct') directCnt++
    if (item.source_ip) uniqSrc.add(item.source_ip)
    if (item.domain) uniqDom.add(item.domain)
    if (item.destination_ip) uniqDst.add(item.destination_ip)
    const up = BigInt(item.upload_bytes), down = BigInt(item.download_bytes), tot = up + down
    if (item.network === 'tcp') { tcpCnt++; tcpB += tot } else if (item.network === 'udp') { udpCnt++; udpB += tot }
    if (item.destination_ip?.includes(':')) { v6Cnt++; v6B += tot } else if (item.destination_ip) { v4Cnt++; v4B += tot }
    if (up > down && tot >= 1_048_576n) { upHeavyCnt++; upHeavyB += tot }
    if (item.destination_port && DEMO_SENSITIVE_PORTS.has(item.destination_port)) { sensCnt++; sensB += tot }
    if (item.outbound_type === 'block' || item.outbound === 'block') { blockCnt++; blockB += tot }
    if (tot >= 52_428_800n) { largeCnt++; largeB += tot }
    if (item.closed_at && (Date.parse(item.closed_at) - Date.parse(item.started_at)) >= 600_000) longCnt++
  }
  const audit_insights: Schema['TrafficAuditInsights'] = {
    unique_source_ips: uniqSrc.size, unique_domains: uniqDom.size, unique_destination_ips: uniqDst.size,
    tcp_connections: tcpCnt, tcp_bytes: tcpB.toString(), udp_connections: udpCnt, udp_bytes: udpB.toString(),
    ipv4_connections: v4Cnt, ipv4_bytes: v4B.toString(), ipv6_connections: v6Cnt, ipv6_bytes: v6B.toString(),
    upload_heavy_connections: upHeavyCnt, upload_heavy_bytes: upHeavyB.toString(),
    sensitive_port_connections: sensCnt, sensitive_port_bytes: sensB.toString(),
    blocked_connections: blockCnt, blocked_bytes: blockB.toString(),
    large_connections: largeCnt, large_bytes: largeB.toString(), long_connections: longCnt,
    direct_connections: directCnt,
  }

  const interval = params.get('trend_by'), buckets = new Map<string, { timestamp: string; connections: number; upload_bytes: string; download_bytes: string }>()
  if (interval === 'hour' || interval === 'day') for (const item of items) {
    const timestamp = new Date(bucketTime(Date.parse(item.started_at), interval)).toISOString(), previous = buckets.get(timestamp)
    buckets.set(timestamp, { timestamp, connections: (previous?.connections ?? 0) + 1, upload_bytes: String(BigInt(previous?.upload_bytes ?? 0) + BigInt(item.upload_bytes)), download_bytes: String(BigInt(previous?.download_bytes ?? 0) + BigInt(item.download_bytes)) })
  }
  const sort = params.get('sort') ?? 'started_at', directionNum = params.get('order') === 'asc' ? 1 : -1
  items.sort((a, b) => { const diff = sort === 'started_at' ? BigInt(Date.parse(a.started_at) - Date.parse(b.started_at)) : metricValue({ ...a, connections: 1 }, sort as Metric) - metricValue({ ...b, connections: 1 }, sort as Metric); return directionNum * (diff === 0n ? a.connection_id.localeCompare(b.connection_id) : diff > 0n ? 1 : -1) })
  const page = Number(params.get('page') || 1), page_size = Number(params.get('page_size') || 100)
  const unknownSources = items.filter(item => !item.source_ip)
  return {
    source_ip_unattributed: { connections: unknownSources.length, ...trafficTotals(unknownSources) },
    items: items.slice((page - 1) * page_size, page * page_size),
    ...trafficTotals(items),
    total: items.length,
    page, page_size,
    retention_days: 90,
    history_gap: false,
    history_gap_nodes: [],
    from: new Date(start).toISOString(),
    to: new Date(end).toISOString(),
    as_of: new Date(now).toISOString(),
    summary,
    audit_insights,
    ip_geolocation: { world: 'ready', asn: 'ready', china_ipv4: 'ready', china_ipv6: 'ready' },
    ...(interval && { trend: [...buckets.values()].sort((a, b) => a.timestamp.localeCompare(b.timestamp)) }),
  }
}

export function demoManagedUserTraffic(state: State & { users: Schema['User'][]; groups: Schema['Group'][] }, params: URLSearchParams, now: number): Schema['ManagedUserTrafficReport'] {
  const from = params.get('from') || '', to = params.get('to') || ''
  if (trafficViewDateError(from, to, 'managed-users')) throw Error('授权用户流量日期无效')
  const qStr = (params.get('q') || '').trim().toLowerCase()
  const scope = from ? 'period' : 'cumulative'
  const nodes = demoFilterNodes(state.nodes, params)
  const sampled = from && to < calendarDate(now - 7 * 86_400_000) ? [] : nodes.filter(n => n.quality.sampled_at)
  const available = new Set(sampled.map(n => n.id))
  const nodeById = new Map(nodes.map(n => [n.id, n]))
  const attributed = state.users.flatMap((u, index) => {
    if (qStr && !`${u.display_name} ${u.id}`.toLowerCase().includes(qStr)) return []
    const covered = [...new Set(state.groups.filter(g => u.group_ids.includes(g.id)).flatMap(g => g.node_ids.filter(id => available.has(id))))]
    if (!covered.length) return []
    const unit = BigInt(index + 1) * (from ? 4096n : 32768n)
    const node_breakdown: Schema['ManagedUserNodeBreakdown'][] = covered.map((nid, nIdx) => {
      const nUp = unit * BigInt(nIdx + 1)
      return {
        node_id: nid,
        node_name: nodeById.get(nid)?.name ?? nid,
        upload_bytes: nUp.toString(),
        download_bytes: (nUp * 4n).toString(),
      }
    }).sort((a, b) => {
      const diff = (BigInt(b.upload_bytes) + BigInt(b.download_bytes)) - (BigInt(a.upload_bytes) + BigInt(a.download_bytes))
      return diff === 0n ? a.node_id.localeCompare(b.node_id) : diff > 0n ? 1 : -1
    })
    const sum = trafficTotals(node_breakdown)
    return [{
      user_id: u.id,
      name: u.display_name,
      status: u.status,
      quota_limit_bytes: u.quota_limit_bytes,
      quota_used_bytes: u.quota_used_bytes,
      quota_used_percent: u.quota_used_percent,
      quota_state: u.quota_state === 'unknown' ? 'unconfigured' : u.quota_state,
      upload_bytes: sum.upload_bytes,
      download_bytes: sum.download_bytes,
      node_breakdown,
    }]
  })
  return {
    from, to, scope, rows: sortTraffic(attributed, 'bytes', row => row.name).slice(0, 50), total_users: attributed.length,
    sampled_nodes: sampled.length, selected_nodes: nodes.length, attribution_incomplete: !!from || sampled.length < nodes.length,
  }
}

export function demoHostInterface(node: Schema['Node'], name: string | null, now: number): Schema['HostInterfaceReport'] {
  const today = calendarDate(now), firstDay = today.slice(0, 8) + '01'
  const lastDay = new Date(Date.UTC(Number(today.slice(0, 4)), Number(today.slice(5, 7)), 0)).toISOString().slice(0, 10)
  const interfaces = node.id === 'sg-01' ? ['ens3', 'eth1'] : node.id === 'sg-02' ? ['ens4'] : []
  const selected = name || interfaces[0] || null
  const result: Schema['HostInterfaceReport'] = {
    node_id: node.id, source: 'host_interface', active_interface: interfaces[0] ?? null, selected_interface: selected, interfaces,
    state: 'unavailable', observed_from: null, sampled_at: null, received_at: null, sample_count: 0, gap_count: 0, last_gap_at: null, last_gap_reason: null,
    observed_rx_bytes: null, observed_tx_bytes: null, rx_bps: null, tx_bps: null, cycle_rx_bytes: null, cycle_tx_bytes: null,
    cycle_from: firstDay, cycle_to: lastDay, reset_day: 1, cycle_coverage: 'unavailable', cycle_covered_seconds: 0,
    cycle_elapsed_seconds: (now - Date.parse(firstDay + 'T00:00:00+08:00')) / 1000, history_from: firstDay, history_to: today, days: [],
  }
  if (!selected || !interfaces.includes(selected)) return result
  const time = new Date(now - (selected === 'eth1' ? 3600_000 : 2000)).toISOString()
  Object.assign(result, { sampled_at: time, received_at: time, observed_from: time, state: 'baseline', sample_count: 1 })
  if (selected === 'ens4') return result
  return { ...result, state: selected === 'eth1' ? 'inactive' : 'fresh', sample_count: 21, observed_from: new Date(now - 6 * 3600_000).toISOString(),
    observed_rx_bytes: '8388608', observed_tx_bytes: '1048576', rx_bps: selected === 'eth1' ? null : 0, tx_bps: selected === 'eth1' ? null : 2048,
    cycle_rx_bytes: '8388608', cycle_tx_bytes: '1048576', cycle_coverage: 'partial', cycle_covered_seconds: Math.min(100, result.cycle_elapsed_seconds),
    gap_count: 1, last_gap_at: new Date(now - 3600_000).toISOString(), last_gap_reason: 'interface_changed',
    days: [{ day: today, rx_bytes: '8388608', tx_bytes: '1048576', sample_count: 21, covered_seconds: 100, gap_count: 1, boundary_rx_bytes: null, boundary_tx_bytes: null }],
  }
}
