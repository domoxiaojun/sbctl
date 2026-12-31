import type { Node, Schema, User } from '@/api/types'

function hashSeed(input: string): number {
  let h = 2166136261
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i)
    h = Math.imul(h, 16777619)
  }
  return Math.abs(h)
}

function makeRng(seed: number) {
  let s = seed || 1
  return () => {
    s = (Math.imul(s, 1664525) + 1013904223) >>> 0
    return s / 4294967296
  }
}

export function buildDemoUserTrafficDetail(
  user: User,
  nodes: Node[],
  params: { granularity: 'day' | 'hour'; days: number; node?: string; from?: string; to?: string },
): Schema['UserTrafficDetail'] {
  const { granularity, node: nodeFilter, from, to } = params
  const filterSet = nodeFilter ? new Set(nodeFilter.split(',').map(s => s.trim()).filter(Boolean)) : null
  const days = from && to
    ? Math.max(1, Math.min(90, Math.round((Date.parse(to) - Date.parse(from)) / 86400_000) + 1))
    : params.days
  const rand = makeRng(hashSeed(`${user.id}:${granularity}:${days}:${from ?? ''}:${to ?? ''}:${nodeFilter ?? ''}`))
  const now = to ? Date.parse(`${to}T23:00:00+08:00`) : Date.now()
  const activeNodes = (filterSet && filterSet.size > 0
    ? nodes.filter(n => filterSet.has(n.id))
    : nodes.slice(0, Math.max(1, Math.min(4, user.node_count || 3))))
  const series: Schema['UserTrafficPoint'][] = []

  let totalUp = 0n
  let totalDown = 0n
  const count = granularity === 'hour' ? Math.min(days, 7) * 24 : days
  const stepMs = granularity === 'hour' ? 3600_000 : 86400_000
  const endMs = granularity === 'hour'
    ? Math.floor(now / 3600_000) * 3600_000
    : Math.floor(now / 86400_000) * 86400_000

  const scale = filterSet && filterSet.size > 0 ? Math.min(1, 0.35 * filterSet.size) : 1
  for (let i = count - 1; i >= 0; i--) {
    const t = new Date(endMs - i * stepMs)
    const hourFactor = granularity === 'hour'
      ? (0.35 + Math.sin(((t.getHours() - 6) / 24) * Math.PI * 2) * 0.45 + 0.5)
      : 1
    const baseDown = granularity === 'hour' ? 180_000_000 : 2_600_000_000
    const down = BigInt(Math.round(baseDown * scale * hourFactor * (0.35 + rand() * 1.45)))
    const up = BigInt(Math.round(Number(down) * (0.09 + rand() * 0.14)))
    totalUp += up
    totalDown += down
    const iso = t.toISOString()
    series.push({
      bucket: granularity === 'hour' ? iso.slice(0, 13) : iso.slice(0, 10),
      stamp: iso,
      upload_bytes: up.toString(),
      download_bytes: down.toString(),
      total_bytes: (up + down).toString(),
    })
  }
  const grandTotal = totalUp + totalDown

  const distribute = (items: { key: string; label: string; weight: number; connBase: number }[]): Schema['UserTrafficBucket'][] => {
    const sumW = items.reduce((s, x) => s + x.weight, 0) || 1
    return items.map(item => {
      const ratio = item.weight / sumW
      const up = BigInt(Math.round(Number(totalUp) * ratio))
      const down = BigInt(Math.round(Number(totalDown) * ratio))
      const tot = up + down
      return {
        key: item.key,
        label: item.label,
        upload_bytes: up.toString(),
        download_bytes: down.toString(),
        total_bytes: tot.toString(),
        share_percent: Math.round(ratio * 1000) / 10,
        connections: Math.max(1, Math.round(item.connBase * (days / 7) * scale * (0.7 + rand() * 0.6))),
      }
    }).sort((a, b) => Number(BigInt(b.total_bytes) - BigInt(a.total_bytes)))
  }

  const nodeBuckets = distribute(
    activeNodes.map((n, idx) => ({
      key: n.id,
      label: n.name,
      weight: Math.max(1, 5 - idx + rand() * 2),
      connBase: 420 - idx * 70,
    })),
  )

  const protocolBuckets = distribute([
    { key: 'anytls', label: 'ANYTLS', weight: 46 + rand() * 14, connBase: 560 },
    { key: 'tuic', label: 'TUIC', weight: 28 + rand() * 12, connBase: 380 },
    { key: 'vless', label: 'VLESS', weight: 16 + rand() * 10, connBase: 240 },
    { key: 'hysteria2', label: 'HYSTERIA2', weight: 10 + rand() * 8, connBase: 160 },
  ])

  const domainBuckets = distribute([
    { key: 'googlevideo.com', label: 'googlevideo.com', weight: 32 + rand() * 8, connBase: 310 },
    { key: 'youtube.com', label: 'youtube.com', weight: 16 + rand() * 5, connBase: 220 },
    { key: 'chatgpt.com', label: 'chatgpt.com', weight: 13 + rand() * 6, connBase: 190 },
    { key: 'api.anthropic.com', label: 'api.anthropic.com', weight: 10 + rand() * 5, connBase: 150 },
    { key: 'nflxvideo.net', label: 'nflxvideo.net', weight: 9 + rand() * 5, connBase: 95 },
    { key: 'github.com', label: 'github.com', weight: 7 + rand() * 4, connBase: 140 },
    { key: 'cdn.discordapp.com', label: 'cdn.discordapp.com', weight: 5 + rand() * 3, connBase: 110 },
    { key: 'x.com', label: 'x.com', weight: 4 + rand() * 3, connBase: 90 },
    { key: 'telegram.org', label: 'telegram.org', weight: 4 + rand() * 2, connBase: 75 },
  ])

  const ruleBuckets = distribute([
    { key: 'direct', label: 'direct', weight: 58, connBase: 720 },
    { key: 'rule_set=geosite-openai -> warp-out', label: 'rule_set=geosite-openai → warp-out', weight: 24, connBase: 340 },
    { key: 'rule_set=geosite-netflix -> jp-residential', label: 'rule_set=geosite-netflix → jp-residential', weight: 18, connBase: 210 },
  ])

  const totalConns = protocolBuckets.reduce((s, x) => s + x.connections, 0)
  const sampleDomains = ['googlevideo.com', 'chatgpt.com', 'api.anthropic.com', 'github.com', 'youtube.com', 'nflxvideo.net', 'x.com']
  const sampleProtos = ['anytls', 'tuic', 'vless', 'hysteria2']
  const recent_connections: Schema['UserRecentConnection'][] = Array.from({ length: 12 }, (_, idx) => {
    const n = activeNodes[idx % activeNodes.length] ?? nodes[0]
    const dom = sampleDomains[idx % sampleDomains.length]
    const proto = sampleProtos[idx % sampleProtos.length]
    const down = Math.round((8 + rand() * 240) * 1024 * 1024)
    const up = Math.round(down * (0.08 + rand() * 0.15))
    const started = new Date(now - (idx * 7 + 2) * 60_000).toISOString()
    return {
      node_id: n?.id ?? 'sg-01',
      node_name: n?.name ?? '新加坡 01',
      connection_id: `conn-${user.id}-${idx + 1}`,
      inbound: `${proto}-in`,
      inbound_type: proto,
      network: proto === 'tuic' || proto === 'hysteria2' ? 'udp' : 'tcp',
      domain: dom,
      destination: `${dom}:443`,
      destination_ip: `104.18.${10 + idx}.${20 + idx * 3}`,
      destination_port: 443,
      outbound: dom.includes('chatgpt') || dom.includes('anthropic') ? 'warp-out' : 'direct',
      rule: dom.includes('chatgpt') || dom.includes('anthropic') ? 'rule_set=geosite-openai' : 'final',
      upload_bytes: String(up),
      download_bytes: String(down),
      started_at: started,
      closed_at: new Date(Date.parse(started) + 95_000).toISOString(),
    }
  })

  return {
    user_id: user.id,
    display_name: user.display_name,
    granularity,
    days,
    from: series[0]?.stamp ?? new Date(now - stepMs).toISOString(),
    to: new Date(now).toISOString(),
    timezone: 'Asia/Singapore',
    summary: {
      upload_bytes: totalUp.toString(),
      download_bytes: totalDown.toString(),
      total_bytes: grandTotal.toString(),
      active_nodes: nodeBuckets.length,
      connection_count: totalConns,
      attribution_available: true,
    },
    series,
    nodes: nodeBuckets,
    protocols: protocolBuckets,
    domains: domainBuckets,
    rules: ruleBuckets,
    recent_connections,
  }
}

export function buildDemoUserConnectionsAudit(
  user: User,
  nodes: Node[],
  qs: URLSearchParams,
): Schema['UserConnectionsAuditPage'] {
  const rand = makeRng(hashSeed(`${user.id}:full-audit`))
  const now = Date.now()
  const activeNodes = nodes.slice(0, Math.max(1, Math.min(4, user.node_count || 3)))
  const domains = [
    { domain: 'googlevideo.com', ip: '142.250.199.14', geo: '美国 · Google', port: 443, outbound: 'direct', rule: 'final', blocked: false },
    { domain: 'youtube.com', ip: '142.250.190.78', geo: '美国 · Google', port: 443, outbound: 'direct', rule: 'final', blocked: false },
    { domain: 'chatgpt.com', ip: '104.18.32.47', geo: '美国 · Cloudflare', port: 443, outbound: 'warp-out', rule: 'rule_set=geosite-openai', blocked: false },
    { domain: 'api.anthropic.com', ip: '160.79.104.10', geo: '美国 · Anthropic', port: 443, outbound: 'warp-out', rule: 'rule_set=geosite-anthropic', blocked: false },
    { domain: 'nflxvideo.net', ip: '45.57.90.12', geo: '日本 · Netflix', port: 443, outbound: 'jp-residential', rule: 'rule_set=geosite-netflix', blocked: false },
    { domain: 'github.com', ip: '140.82.114.4', geo: '美国 · GitHub', port: 443, outbound: 'direct', rule: 'final', blocked: false },
    { domain: 'cdn.discordapp.com', ip: '162.159.133.233', geo: '美国 · Cloudflare', port: 443, outbound: 'direct', rule: 'final', blocked: false },
    { domain: 'x.com', ip: '104.244.42.65', geo: '美国 · X Corp', port: 443, outbound: 'direct', rule: 'final', blocked: false },
    { domain: 'telegram.org', ip: '149.154.167.99', geo: '荷兰 · Telegram', port: 443, outbound: 'direct', rule: 'final', blocked: false },
    { domain: 'tracker.opentrackr.org', ip: '193.37.214.12', geo: '荷兰 · BitTorrent', port: 6881, outbound: 'block', rule: 'protocol=bittorrent (action=reject)', blocked: true },
    { domain: 'smtp.mail-relay.invalid', ip: '198.51.100.77', geo: '德国 · SMTP', port: 25, outbound: 'block', rule: 'port=25 (action=reject)', blocked: true },
    { domain: 'ads.doubleclick.net', ip: '142.250.66.226', geo: '新加坡 · Google Ads', port: 443, outbound: 'block', rule: 'rule_set=geosite-category-ads-all (action=reject)', blocked: true },
  ]
  const srcPeers = [
    { ip: '116.231.42.18', geo: '中国 · 上海 电信' },
    { ip: '223.104.19.85', geo: '中国 · 北京 移动' },
    { ip: '113.108.92.41', geo: '中国 · 广州 联通' },
    { ip: '218.104.71.103', geo: '中国 · 杭州 电信' },
  ]
  const protos = ['anytls', 'tuic', 'vless', 'hysteria2']

  const all: Schema['UserAuditConnection'][] = Array.from({ length: 180 }, (_, idx) => {
    const n = activeNodes[idx % activeNodes.length] ?? nodes[0]
    const entry = domains[Math.floor(rand() * domains.length)]
    const peer = srcPeers[Math.floor(rand() * srcPeers.length)]
    const proto = protos[Math.floor(rand() * protos.length)]
    const net = proto === 'tuic' || proto === 'hysteria2' ? 'udp' : 'tcp'
    const down = entry.blocked ? 0 : Math.round((2 + rand() * 320) * 1024 * 1024)
    const up = entry.blocked ? Math.round(512 + rand() * 4096) : Math.round(down * (0.06 + rand() * 0.16))
    const startedMs = now - (idx * 19 + Math.floor(rand() * 14)) * 60_000
    return {
      node_id: n?.id ?? 'sg-01',
      node_name: n?.name ?? '新加坡 01',
      connection_id: `audit-${user.id}-${String(180 - idx).padStart(4, '0')}`,
      inbound: `${proto}-in`,
      inbound_type: proto,
      network: net,
      source_ip: peer.ip,
      source_geo: peer.geo,
      domain: entry.domain,
      destination: `${entry.domain}:${entry.port}`,
      destination_ip: entry.ip,
      destination_port: entry.port,
      destination_geo: entry.geo,
      outbound: entry.outbound,
      outbound_type: entry.blocked ? 'block' : entry.outbound === 'direct' ? 'direct' : 'wireguard',
      rule: entry.rule,
      blocked: entry.blocked,
      upload_bytes: String(up),
      download_bytes: String(down),
      total_bytes: String(up + down),
      started_at: new Date(startedMs).toISOString(),
      closed_at: new Date(startedMs + Math.round((15 + rand() * 240) * 1000)).toISOString(),
    }
  })

  const q = (qs.get('q') ?? '').trim().toLowerCase()
  const node = (qs.get('node') ?? '').trim()
  const protocol = (qs.get('protocol') ?? '').trim().toLowerCase()
  const network = (qs.get('network') ?? '').trim().toLowerCase()
  const domain = (qs.get('domain') ?? '').trim().toLowerCase()
  const sourceIp = (qs.get('source_ip') ?? '').trim()
  const destIp = (qs.get('destination_ip') ?? '').trim()
  const port = Number(qs.get('port') ?? '')
  const outbound = (qs.get('outbound') ?? '').trim()
  const rule = (qs.get('rule') ?? '').trim().toLowerCase()
  const blockedOnly = qs.get('blocked') === 'true'
  const excludeDirect = qs.get('exclude_direct') === 'true' || qs.get('exclude_direct') === '1'
  const sort = (qs.get('sort') ?? 'started_at').trim().toLowerCase()
  const page = Math.max(1, Number(qs.get('page') ?? 1) || 1)
  const pageSize = Math.min(200, Math.max(1, Number(qs.get('page_size') ?? 20) || 20))

  const filtered = all.filter(item => {
    if (node && item.node_id !== node) return false
    if (protocol && item.inbound_type.toLowerCase() !== protocol) return false
    if (network && item.network.toLowerCase() !== network) return false
    if (domain && item.domain.toLowerCase() !== domain && !item.domain.toLowerCase().endsWith('.' + domain)) return false
    if (sourceIp && item.source_ip !== sourceIp) return false
    if (destIp && item.destination_ip !== destIp) return false
    if (Number.isFinite(port) && port > 0 && item.destination_port !== port) return false
    if (outbound && item.outbound !== outbound) return false
    if (rule && !item.rule.toLowerCase().includes(rule)) return false
    if (blockedOnly && !item.blocked) return false
    if (excludeDirect && item.inbound_type.toLowerCase() === 'direct') return false
    if (q) {
      const hay = `${item.domain} ${item.destination} ${item.destination_ip} ${item.source_ip} ${item.source_geo ?? ''} ${item.destination_geo ?? ''} ${item.inbound} ${item.inbound_type} ${item.outbound} ${item.rule}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })

  filtered.sort((a, b) => {
    if (sort === 'bytes') return Number(BigInt(b.total_bytes) - BigInt(a.total_bytes))
    if (sort === 'download') return Number(BigInt(b.download_bytes) - BigInt(a.download_bytes))
    if (sort === 'upload') return Number(BigInt(b.upload_bytes) - BigInt(a.upload_bytes))
    return b.started_at.localeCompare(a.started_at)
  })

  const totalUp = filtered.reduce((acc, r) => acc + BigInt(r.upload_bytes), 0n)
  const totalDown = filtered.reduce((acc, r) => acc + BigInt(r.download_bytes), 0n)
  const startIdx = (page - 1) * pageSize
  return {
    user_id: user.id,
    display_name: user.display_name,
    from: new Date(now - 14 * 86400_000).toISOString(),
    to: new Date(now).toISOString(),
    page,
    page_size: pageSize,
    total: filtered.length,
    total_upload_bytes: totalUp.toString(),
    total_download_bytes: totalDown.toString(),
    total_bytes: (totalUp + totalDown).toString(),
    items: filtered.slice(startIdx, startIdx + pageSize),
  }
}
