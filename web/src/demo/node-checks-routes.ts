import type { Schema } from '../api/types'
import { type DemoRequest } from './state'

export function nodeChecksRoutes({ state, now, getOrInitLedger, save, json, fail, p, method, body, key, signature }: DemoRequest) {
  if (method === 'POST' && /^\/nodes\/[^/]+\/ledger\/replace$/.test(p)) {
    const id = p.split('/')[2]
    if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
    const prev = String(body?.previous_ledger_id ?? ''), next = String(body?.ledger_id ?? '')
    if (!prev || !next || prev === next) return fail('LEDGER_REPLACEMENT_INVALID', '新旧账本身份无效', 422)
    const ledger = getOrInitLedger(id)
    if (!ledger.pending_replacement || ledger.pending_replacement.previous_ledger_id !== prev || ledger.pending_replacement.new_ledger_id !== next) {
      return fail('LEDGER_REPLACEMENT_INVALID', '缺少匹配的待替换账本', 409)
    }
    ledger.history.unshift({ ledger_id: prev, replaced_by: next, registered_at: new Date(now()).toISOString(), source_checksum: `sha256:${next.slice(0, 8)}` })
    ledger.current_ledger_id = next
    ledger.observation_error = null
    ledger.pending_replacement = null
    const result: Schema['ReplaceNodeLedgerResult'] = { node_id: id, previous_ledger_id: prev, ledger_id: next, replaced: true }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (method === 'POST' && /^\/nodes\/[^/]+\/tls-check$/.test(p)) {
    const id = p.split('/')[2]
    const node = state.nodes.find(n => n.id === id)
    if (!node) return fail('NOT_FOUND', '节点不存在', 404)
    const checkedAt = new Date(now()).toISOString()
    const entries: Schema['NodeTLSCheckEntry'][] = node.inbounds.map((inb, idx) => (
      inb.protocol === 'tuic' || inb.protocol === 'hysteria2'
        ? { inbound_id: inb.inbound_id ?? `inb_${id}_${idx}`, tag: inb.tag, protocol: inb.protocol, server: node.public_host, port: inb.port, sni: node.public_host, status: 'udp_skipped', error: 'QUIC/UDP 入口跳过 TCP TLS 握手探测' }
        : { inbound_id: inb.inbound_id ?? `inb_${id}_${idx}`, tag: inb.tag, protocol: inb.protocol, server: node.public_host, port: inb.port, sni: node.public_host, status: 'ok', trusted: true, days_remaining: 68, not_after: new Date(now() + 68 * 86400_000).toISOString(), issuer: "Let's Encrypt R11" }
    ))
    const result: Schema['NodeTLSCheck'] = { node_id: id, checked_at: checkedAt, status: entries.length && entries.every(e => e.status === 'udp_skipped') ? 'udp_skipped' : 'ok', entries }
    getOrInitLedger(id).tls_check = result
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (method === 'POST' && /^\/nodes\/[^/]+\/probe$/.test(p)) {
    const id = p.split('/')[2]
    const node = state.nodes.find(n => n.id === id)
    if (!node) return fail('NOT_FOUND', '节点不存在', 404)
    const checkedAt = new Date(now()).toISOString()
    const eps = node.managed_endpoints ?? []
    const entries: Schema['NodeEndpointProbeEntry'][] = eps.map((ep, idx) => {
      if (ep.protocol === 'tuic' || ep.protocol === 'hysteria2') {
        return {
          inbound_id: ep.inbound_id,
          tag: ep.tag,
          protocol: ep.protocol,
          server: ep.server || node.public_host,
          port: ep.port,
          transport: 'udp',
          status: 'udp_skipped',
          reachable: false,
          latency_ms: null,
          error: 'UDP/QUIC 入口跳过 TCP 测速',
        }
      }
      const ok = node.status !== 'offline'
      return {
        inbound_id: ep.inbound_id,
        tag: ep.tag,
        protocol: ep.protocol,
        server: ep.server || node.public_host,
        port: ep.port,
        transport: 'tcp',
        status: ok ? 'ok' : 'error',
        reachable: ok,
        latency_ms: ok ? 24 + idx * 11 : null,
        ...(ok ? { tls_days_remaining: 68 } : { error: '连接超时（演示离线节点）' }),
      }
    })
    const tcpEntries = entries.filter(e => e.transport === 'tcp')
    const tcpOk = tcpEntries.filter(e => e.reachable).length
    const status: Schema['NodeEndpointProbe']['status'] =
      entries.length === 0 ? 'empty' : !tcpEntries.length ? 'udp_skipped' : tcpOk === 0 ? 'error' : tcpOk < tcpEntries.length ? 'degraded' : 'ok'
    const result: Schema['NodeEndpointProbe'] = { node_id: id, checked_at: checkedAt, status, entries }
    node.endpoint_probe = result
    const latencies = tcpEntries.map(e => e.latency_ms).filter((v): v is number => typeof v === 'number')
    state.nodeProbeHistory ??= {}
    const prevHist = state.nodeProbeHistory[id] ?? []
    state.nodeProbeHistory[id] = [
      ...prevHist,
      {
        id: (prevHist.at(-1)?.id ?? 0) + 1,
        checked_at: checkedAt,
        status,
        reachable_count: tcpOk,
        total_tcp_count: tcpEntries.length,
        min_latency_ms: latencies.length ? Math.min(...latencies) : null,
      },
    ].slice(-48)
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
}
