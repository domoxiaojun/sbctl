import type { Schema } from '../api/types'
import { demoPublications } from './subscription-publications'
import { type DemoRequest } from './state'
import { paginate } from './paginate'

export function queriesRoutes({ state, now, getOrInitLedger, save, json, fail, url, p, method, f }: DemoRequest) {
  if (method === 'GET') {
    if (p === '/nodes') return json(paginate(state.nodes, f))
    if (/^\/nodes\/[^/]+\/billing\/history$/.test(p)) {
      const node = state.nodes.find(n => n.id === p.split('/')[2])
      if (!node) return fail('NOT_FOUND', '节点不存在', 404)
      const count = Math.min(12, Math.max(1, Number(url.searchParams.get('cycles') || 6)))
      const baseMonth = Date.parse(node.billing.cycle_from + 'T00:00:00Z')
      const cycles: Schema['NodeBillingView'][] = Array.from({ length: count }, (_, i) => {
        const dt = new Date(baseMonth)
        dt.setUTCMonth(dt.getUTCMonth() - i)
        const from = dt.toISOString().slice(0, 10)
        const end = new Date(Date.UTC(dt.getUTCFullYear(), dt.getUTCMonth() + 1, 0)).toISOString().slice(0, 10)
        const factor = i === 0 ? 100n : BigInt(Math.max(20, 95 - i * 12))
        const used = (BigInt(node.billing.used_bytes) * factor / 100n).toString()
        const quota = BigInt(node.billing.quota_bytes)
        const pct = quota > 0n ? Math.round(Number(BigInt(used) * 10000n / quota)) / 100 : 0
        return { ...node.billing, used_bytes: used, upload_bytes: (BigInt(used) / 4n).toString(), download_bytes: (BigInt(used) * 3n / 4n).toString(), interface_used_bytes: (BigInt(used) * 102n / 100n).toString(), used_percent: pct, cycle_from: from, cycle_to: end, auto_drained: i === 0 ? node.billing.auto_drained : false, state: quota === 0n ? 'unconfigured' : pct >= 100 ? 'exceeded' : pct >= node.billing.warn_percent ? 'warning' : 'normal' }
      })
      return json({ node_id: node.id, cycles } satisfies Schema['NodeBillingHistory'])
    }
    if (/^\/nodes\/[^/]+\/routes$/.test(p)) {
      const id = p.split('/')[2]
      if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
      return json({ node_id: id, routes: state.nodeRoutes?.[id] ?? [] } satisfies Schema['NodeRoutes'])
    }
    if (/^\/nodes\/[^/]+\/ledger$/.test(p)) {
      const id = p.split('/')[2]
      if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
      save(); return json(getOrInitLedger(id))
    }
    if (/^\/nodes\/[^/]+\/probe\/history$/.test(p)) {
      const id = p.split('/')[2]
      const node = state.nodes.find(n => n.id === id)
      if (!node) return fail('NOT_FOUND', '节点不存在', 404)
      state.nodeProbeHistory ??= {}
      if (!state.nodeProbeHistory[id]) {
        const baseLatency = node.region === 'hk' ? 28 : node.region === 'jp' ? 52 : node.region === 'sg' ? 46 : 138
        const tcpTotal = Math.max(1, (node.managed_endpoints ?? []).filter(e => e.protocol !== 'tuic' && e.protocol !== 'hysteria2').length)
        state.nodeProbeHistory[id] = Array.from({ length: 12 }, (_, idx) => {
          const offsetMs = (11 - idx) * 2 * 3600_000
          const offline = node.status === 'offline' && idx >= 10
          const jitter = ((idx * 7 + id.length * 3) % 19) - 8
          const min = offline ? null : Math.max(8, baseLatency + jitter)
          return {
            id: idx + 1,
            checked_at: new Date(now() - offsetMs).toISOString(),
            status: offline ? 'error' : 'ok',
            reachable_count: offline ? 0 : tcpTotal,
            total_tcp_count: tcpTotal,
            min_latency_ms: min,
          }
        })
      }
      return json({ node_id: id, items: state.nodeProbeHistory[id] } satisfies Schema['NodeProbeHistory'])
    }
    if (/^\/nodes\/[^/]+\/config\/history$/.test(p)) {
      const id = p.split('/')[2]
      const node = state.nodes.find(n => n.id === id)
      if (!node) return fail('NOT_FOUND', '节点不存在', 404)
      state.nodeConfigHistory ??= {}
      if (!state.nodeConfigHistory[id]) {
        state.nodeConfigHistory[id] = [
          {
            id: 2,
            event_seq: 2,
            semantic_hash: '2'.repeat(64),
            source: 'controller',
            state: 'synced',
            summary: '主控下发配置快照（事件 #2）',
            created_at: new Date(now() - 600_000).toISOString(),
            config: {
              log: { level: 'info', timestamp: true },
              dns: { servers: [{ type: 'local', tag: 'local' }] },
              route: { rules: [{ inbound: ['anytls-in', 'tuic-in'], action: 'sniff' }], final: 'direct' },
              inbounds: node.inbounds.map(i => ({ tag: i.tag, type: i.protocol, listen: '::', listen_port: i.port, users: [{ name: 'usr_demo', password: '••••••' }] })),
            },
          },
          {
            id: 1,
            event_seq: 1,
            semantic_hash: '1'.repeat(64),
            source: 'external',
            state: 'synced',
            summary: '检测到节点外部修改（事件 #1）',
            created_at: new Date(now() - 7200_000).toISOString(),
            config: {
              log: { level: 'warn', timestamp: true },
              dns: { servers: [{ type: 'local', tag: 'local' }] },
              route: { rules: [{ inbound: ['anytls-in'], action: 'sniff' }], final: 'direct' },
              inbounds: node.inbounds.slice(0, 1).map(i => ({ tag: i.tag, type: i.protocol, listen: '::', listen_port: i.port, users: [{ name: 'local_user', password: '••••••' }] })),
            },
          },
        ]
      }
      return json({ node_id: id, items: state.nodeConfigHistory[id] } satisfies Schema['NodeConfigHistory'])
    }
    if (/^\/users\/[^/]+\/subscription-access$/.test(p)) {
      const id = p.split('/')[2]
      if (!state.users.some(u => u.id === id)) return fail('NOT_FOUND', '用户不存在', 404)
      const isRisk = id === state.users[0]?.id
      const items: Schema['SubscriptionAccessItem'][] = isRisk
        ? [
          { at: new Date(now() - 120_000).toISOString(), ip: '198.51.100.18', ip_location: '香港 (HK)', user_agent: 'Clash-Verge/2.1.0', client_name: 'Clash Verge', format: 'clash.yaml', status: 'delivered' },
          { at: new Date(now() - 900_000).toISOString(), ip: '192.0.2.77', ip_location: '日本 · 东京 (JP)', user_agent: 'Shadowrocket/2.2.58', client_name: 'Shadowrocket', format: 'v2ray.txt', status: 'delivered' },
          { at: new Date(now() - 2400_000).toISOString(), ip: '203.0.113.88', ip_location: '新加坡 (SG)', user_agent: 'SFA/1.12.0 sing-box', client_name: 'sing-box', format: 'sing-box-profile.json', status: 'delivered' },
          { at: new Date(now() - 3600_000).toISOString(), ip: '203.0.113.42', ip_location: '美国 (US)', user_agent: 'TelegramBot (like TwitterBot)', client_name: 'Telegram Bot', format: 'adaptive', status: 'blocked_bot' },
        ]
        : [
          { at: new Date(now() - 120_000).toISOString(), ip: '198.51.100.18', ip_location: '香港 (HK)', user_agent: 'Mihomo/1.18.9', client_name: 'Mihomo', format: 'mihomo.yaml', status: 'delivered' },
          { at: new Date(now() - 3600_000).toISOString(), ip: '203.0.113.42', ip_location: '美国 (US)', user_agent: 'TelegramBot (like TwitterBot)', client_name: 'Telegram Bot', format: 'adaptive', status: 'blocked_bot' },
        ]
      return json({
        user_id: id,
        unique_ips_24h: isRisk ? 3 : 2,
        unique_locations_24h: isRisk ? 3 : 1,
        blocked_count: 1,
        leak_warning: isRisk,
        anomaly_reasons: isRisk ? ['24 小时内从 3 个不同地区拉取订阅'] : [],
        items,
      } satisfies Schema['SubscriptionAccessReport'])
    }
    if (p === '/users') return json(paginate(state.users.filter(u=>f.archived==='all' || u.archived===(f.archived==='true')), f))
    if (/^\/users\/[^/]+\/audit$/.test(p)) return json(state.userAudits?.[p.split('/')[2]] ?? [])
    if (p === '/operations') return json(paginate(state.operations, { ...f, sort: 'created' }))
    if (p === '/alerts') return json(paginate(state.alerts, f))
    if (p.startsWith('/requests/')) { const result = state.requests[p.split('/')[2]]; return result ? json({ operation_id: result.operation_id }) : fail('NOT_FOUND', '没有找到该请求，可检查操作列表。', 404) }
    if (/^\/users\/[^/]+\/subscription\/publications$/.test(p)) {
      const user = state.users.find(u => u.id === p.split('/')[2])
      if (!user) return fail('NOT_FOUND', '用户订阅不存在', 404)
      const values = url.searchParams.getAll('revision')
      if (values.length > 1 || (values.length && !/^[1-9]\d*$/.test(values[0]))) return fail('INVALID_REQUEST', '发布版本必须是正整数', 422)
      const result = demoPublications(state, user, values.length ? Number(values[0]) : null)
      return result ? json(result) : fail('NOT_FOUND', '该用户没有此版本的发布明细', 404)
    }
    if (/^\/users\/[^/]+\/subscription$/.test(p)) { const u = state.users.find(u => u.id === p.split('/')[2]); return u ? json({ state: u.subscription_state, published_nodes: new Set(state.publications?.[u.id]?.at(-1)?.entries.map(e => e.node_id)).size, total_nodes: u.node_count }) : fail('NOT_FOUND', '用户不存在。', 404) }
    for (const [prefix, items] of [['nodes', state.nodes], ['users', state.users], ['operations', state.operations]] as const) {
      if (p.startsWith(`/${prefix}/`)) { const item = items.find(x => x.id === p.split('/')[2]); return item ? json(item) : fail('NOT_FOUND', '记录不存在。', 404) }
    }
  }
}
