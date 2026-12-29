import type { Schema } from '../api/types'
import { demoHostInterface, demoManagedUserTraffic, demoTraffic, demoTrafficConnections, demoTrafficLive, demoTrafficMinutes } from './traffic'
import { type DemoRequest } from './state'

export function overviewRoutes({ state, now, json, fail, url, p, method, body }: DemoRequest) {
  if (p === '/overview') {
    const reporting = state.nodes.filter(n => n.live_fresh)
    const measured = reporting.filter(n => n.live_rate_valid !== false)
    const regions = [...new Set(state.nodes.map(n => n.region))].map(id => {
      const nodes = state.nodes.filter(n => n.region === id)
      const fresh = nodes.filter(n => n.live_fresh)
      const rates = fresh.filter(n => n.live_rate_valid !== false)
      return {
        id, name: nodes[0].location, node_count: nodes.length,
        online_count: nodes.filter(n => n.status === 'online').length,
        snapshot: {
          degraded_count: nodes.filter(n => n.status === 'degraded').length,
          offline_count: nodes.filter(n => n.status === 'offline').length,
          fresh_node_count: fresh.length, rate_node_count: rates.length,
          upload_bps: rates.reduce((s, n) => s + n.upload_bps, 0),
          download_bps: rates.reduce((s, n) => s + n.download_bps, 0),
          active_connections: fresh.reduce((s, n) => s + n.active_connections, 0),
        },
      }
    })
    return json({
      fresh_node_count: reporting.length, rate_node_count: measured.length,
      node_count: state.nodes.length, online_count: state.nodes.filter(n => n.status === 'online').length,
      degraded_count: state.nodes.filter(n => n.status === 'degraded').length, offline_count: state.nodes.filter(n => n.status === 'offline').length,
      user_count: state.users.filter(u => u.status !== 'disabled').length, pending_count: state.operations.filter(op => op.state !== 'completed').length,
      upload_bps: measured.reduce((s, n) => s + n.upload_bps, 0), download_bps: measured.reduce((s, n) => s + n.download_bps, 0),
      active_connections: reporting.reduce((s, n) => s + n.active_connections, 0), regions, operations: state.operations.slice(0, 3),
      alerts: state.alerts.filter(a => a.state === 'open'), as_of: new Date(now()).toISOString(),
    } satisfies Schema['Overview'])
  }
  if (p === '/traffic') { try { return json(demoTraffic(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '日期范围无效。', 422) } }
  if (p === '/traffic/interface') {
    const node = state.nodes.find(n => n.id === url.searchParams.get('node'))
    return node ? json(demoHostInterface(node, url.searchParams.get('interface'), now())) : fail('NOT_FOUND', '节点不存在', 404)
  }
  if (p === '/traffic/live/minutes') { try { return json(demoTrafficMinutes(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '分钟回看范围无效。', 422) } }
  if (p === '/traffic/live') return json(demoTrafficLive(state, url.searchParams, now()))
  if (p === '/traffic/ip-locations' && method === 'POST') {
    const addresses: string[] = body?.addresses ?? []
    if (!addresses.length || addresses.length > 100) return fail('INVALID_REQUEST', '请提供 1 至 100 个地址', 422)
    return json({ items: addresses.map((ip): Schema['IPLocationResult'] => {
      if (/^(10\.|192\.168\.|127\.|100\.64\.|::1$|fd)/i.test(ip)) return { state: 'non_public' }
      return { state: 'found', geo: ip.includes(':') ? { source: 'ip2region', country: '中国', country_code: 'CN', subdivision: '广东', city: '深圳' } : { source: 'maxmind', country: '日本', country_code: 'JP', city: '东京', accuracy_radius_km: 30 } }
    }) } satisfies Schema['IPLocationBatch'])
  }
  if (p === '/traffic/managed-users') { try { return json(demoManagedUserTraffic(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '日期范围无效。', 422) } }
  if (p === '/traffic/connections') { try { return json(demoTrafficConnections(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '日期范围无效。', 422) } }
}
