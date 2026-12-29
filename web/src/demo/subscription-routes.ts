import type { Schema } from '../api/types'
import { type DemoRequest } from './state'

export function subscriptionRoutes({ state, json, fail, p, method, body }: DemoRequest) {
  if (/^\/users\/[^/]+\/subscription-link$/.test(p)) {
    const u = state.users.find(u => u.id === p.split('/')[2])
    if (!u || u.subscription_state !== 'published') return fail('NOT_READY', '订阅尚未发布，当前不能交付。', 409)
    const revision = state.linkRevisions?.[u.id] ?? u.revision
    const base = `https://subscription.example.invalid/s/DEMO-NOT-A-SECRET-${u.id}-r${revision}`
    const naming = state.notifications?.subscription_naming ?? 'node_id'
    const pubEntries = state.publications?.[u.id]?.at(-1)?.entries ?? []
    const nodes: Schema['SubscriptionNodeURI'][] = pubEntries.map((entry, idx) => {
      const label = naming === 'node_name' ? `${entry.node_name} · ${entry.protocol.toUpperCase()}` : `${entry.node_id}-${entry.protocol.toUpperCase()}`
      const scheme = entry.protocol === 'shadowsocks' ? 'ss' : entry.protocol
      const uri = `${scheme}://DEMO-NOT-A-SECRET-${idx + 1}@${entry.server}:${entry.port}?sni=${encodeURIComponent(entry.sni || entry.server)}#${encodeURIComponent(label)}`
      return { name: label, protocol: entry.protocol, uri }
    })
    return json({
      url: `${base}/surge.conf`,
      adaptive_url: base,
      mihomo_url: `${base}/mihomo.yaml`,
      clash_url: `${base}/clash.yaml`,
      proxies_url: `${base}/proxies.yaml`,
      singbox_url: `${base}/sing-box.json`,
      singbox_profile_url: `${base}/sing-box-profile.json`,
      v2ray_url: `${base}/v2ray.txt`,
      nodes,
    } satisfies Schema['SubscriptionLink'])
  }
  if (method === 'POST' && /^\/users\/[^/]+\/subscription-preview$/.test(p)) {
    const u = state.users.find(x => x.id === p.split('/')[2])
    if (!u || u.subscription_state !== 'published') return fail('NOT_READY', '订阅尚未发布，当前不能预览。', 409)
    const fmt = (['clash.yaml', 'mihomo.yaml', 'sing-box-profile.json', 'sing-box.json', 'surge.conf', 'v2ray.txt', 'proxies.yaml'].includes(body?.format) ? body.format : 'clash.yaml') as NonNullable<Schema['SubscriptionPreviewInput']['format']>
    const rulePreset = state.notifications?.subscription_rule_preset ?? 'balanced'
    const redact = body?.redact !== false
    const pubEntries = state.publications?.[u.id]?.at(-1)?.entries ?? []
    const regionFilter = String(body?.region ?? '').trim().toLowerCase().split(',').map(s => s.trim()).filter(Boolean)
    const protoFilter = String(body?.protocol ?? '').trim().toLowerCase().split(',').map(s => s.trim()).filter(Boolean)
    const stackFilter = String(body?.stack ?? '').trim().toLowerCase()
    const qFilter = String(body?.q ?? '').trim().toLowerCase()
    const naming = state.notifications?.subscription_naming ?? 'node_id'
    const enriched = pubEntries.map((entry, idx) => {
      const node = state.nodes.find(n => n.id === entry.node_id)
      const name = naming === 'node_name' ? `${entry.node_name} · ${entry.protocol.toUpperCase()}` : `${entry.node_id}-${entry.protocol.toUpperCase()}`
      const stack = entry.server.includes(':') ? 'ipv6' : 'ipv4'
      return { ...entry, name, region: (node?.region ?? '').toLowerCase(), stack, idx }
    })
    const filtered = enriched.filter(e => {
      if (regionFilter.length && !regionFilter.includes(e.region)) return false
      if (protoFilter.length && !protoFilter.includes(e.protocol.toLowerCase())) return false
      if (stackFilter && stackFilter !== 'dual' && e.stack !== stackFilter) return false
      if (qFilter && !`${e.name} ${e.node_id} ${e.node_name} ${e.protocol} ${e.region}`.toLowerCase().includes(qFilter)) return false
      return true
    })
    const secretVal = redact ? '••••••' : 'DEMO-NOT-A-SECRET'
    const params = new URLSearchParams()
    if (regionFilter.length) params.set('region', regionFilter.join(','))
    if (protoFilter.length) params.set('protocol', protoFilter.join(','))
    if (stackFilter) params.set('stack', stackFilter)
    if (qFilter) params.set('q', qFilter)
    const queryString = params.size ? `?${params.toString()}` : ''
    const names = filtered.map(e => e.name)
    let content: string
    if (fmt === 'clash.yaml') {
      const proxyLines = filtered.map(e => `  - name: "${e.name}"\n    type: ${e.protocol === 'shadowsocks' ? 'ss' : e.protocol}\n    server: ${e.server}\n    port: ${e.port}\n    password: "${secretVal}"\n    sni: ${e.sni || e.server}`).join('\n')
      const ruleLines = rulePreset === 'global'
        ? '  - MATCH,🚀 节点选择'
        : rulePreset === 'minimal'
          ? '  - IP-CIDR,10.0.0.0/8,DIRECT,no-resolve\n  - IP-CIDR,192.168.0.0/16,DIRECT,no-resolve\n  - MATCH,🚀 节点选择'
          : '  - DOMAIN-SUFFIX,local,DIRECT\n  - GEOIP,LAN,DIRECT,no-resolve\n  - GEOIP,CN,DIRECT,no-resolve\n  - MATCH,🚀 节点选择'
      content = `mixed-port: 7890\nallow-lan: false\nmode: rule\nlog-level: info\nproxies:\n${proxyLines || '  []'}\nproxy-groups:\n  - name: 🚀 节点选择\n    type: select\n    proxies:\n      - ♻️ 自动选择\n${names.map(n => `      - "${n}"`).join('\n')}\n  - name: ♻️ 自动选择\n    type: url-test\n    url: https://www.gstatic.com/generate_204\n    interval: 300\n    proxies:\n${names.map(n => `      - "${n}"`).join('\n')}\nrules:\n${ruleLines}\n`
    } else if (fmt === 'sing-box-profile.json') {
      const outbounds = [
        { type: 'selector', tag: 'proxy', outbounds: ['auto', ...names, 'direct'] },
        { type: 'urltest', tag: 'auto', outbounds: names, url: 'https://www.gstatic.com/generate_204', interval: '5m' },
        ...filtered.map(e => ({ type: e.protocol, tag: e.name, server: e.server, server_port: e.port, password: secretVal })),
        { type: 'direct', tag: 'direct' },
      ]
      content = JSON.stringify({ log: { level: 'info' }, dns: { servers: [{ type: 'https', tag: 'remote', server: '1.1.1.1' }] }, inbounds: [{ type: 'mixed', tag: 'mixed-in', listen: '127.0.0.1', listen_port: 7890 }], outbounds, route: { final: 'proxy', rules: rulePreset === 'global' ? [] : [{ ip_is_private: true, outbound: 'direct' }] } }, null, 2)
    } else if (fmt === 'sing-box.json') {
      content = JSON.stringify({ outbounds: filtered.map(e => ({ type: e.protocol, tag: e.name, server: e.server, server_port: e.port, password: secretVal })) }, null, 2)
    } else if (fmt === 'mihomo.yaml' || fmt === 'proxies.yaml') {
      content = `proxies:\n${filtered.map(e => `  - name: "${e.name}"\n    type: ${e.protocol === 'shadowsocks' ? 'ss' : e.protocol}\n    server: ${e.server}\n    port: ${e.port}\n    password: "${secretVal}"`).join('\n')}\n`
    } else if (fmt === 'surge.conf') {
      content = filtered.map(e => `${e.name} = ${e.protocol}, ${e.server}, ${e.port}, password=${secretVal}, sni=${e.sni || e.server}`).join('\n') + '\n'
    } else {
      content = filtered.map(e => `${e.protocol === 'shadowsocks' ? 'ss' : e.protocol}://${secretVal}@${e.server}:${e.port}#${encodeURIComponent(e.name)}`).join('\n') + '\n'
    }
    return json({
      user_id: u.id,
      format: fmt,
      node_count: filtered.length,
      total_node_count: enriched.length,
      regions: [...new Set(enriched.map(e => e.region).filter(Boolean))].sort(),
      protocols: [...new Set(enriched.map(e => e.protocol.toLowerCase()).filter(Boolean))].sort(),
      query_string: queryString,
      redacted: redact,
      syntax_ok: filtered.length > 0,
      content: filtered.length > 0 ? content : '# 当前筛选条件未匹配任何可用节点\n',
    } satisfies Schema['SubscriptionPreview'])
  }
}
