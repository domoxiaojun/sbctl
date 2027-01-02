import type { Schema } from '@/api/types'

export type FirewallTool = 'ufw' | 'firewalld' | 'iptables' | 'nftables'
export type TransportProto = 'tcp' | 'udp'
export type ListenStack = 'dual' | 'ipv4' | 'ipv6'
export type AddressFamily = 'ipv4' | 'ipv6' | 'domain' | 'empty'

export type FirewallInboundInput = {
  protocol?: string
  port?: number
  listen?: string
  tag?: string
}

export type FirewallPortRule = {
  port: number
  transports: TransportProto[]
  stack: ListenStack
  tags: string[]
}

export function stripIPv6Brackets(raw: string): string {
  const s = raw.trim()
  if (s.startsWith('[') && s.endsWith(']')) return s.slice(1, -1).trim()
  return s
}

export function isIPv4Literal(raw: string): boolean {
  const s = stripIPv6Brackets(raw)
  if (!/^\d{1,3}(\.\d{1,3}){3}$/.test(s)) return false
  return s.split('.').every(part => {
    const n = Number(part)
    return n >= 0 && n <= 255 && String(n) === part
  })
}

export function isIPv6Literal(raw: string): boolean {
  let s = stripIPv6Brackets(raw)
  if (!s || !s.includes(':')) return false
  const zoneIdx = s.indexOf('%')
  if (zoneIdx !== -1) s = s.slice(0, zoneIdx)
  if (!/^[0-9a-fA-F:.]+$/.test(s)) return false

  // Handle IPv4-embedded IPv6 suffix (e.g. ::ffff:192.0.2.1)
  const lastColon = s.lastIndexOf(':')
  if (s.includes('.')) {
    const v4Part = s.slice(lastColon + 1)
    if (!isIPv4Literal(v4Part)) return false
    s = `${s.slice(0, lastColon)}:0:0`
  }

  const parts = s.split('::')
  if (parts.length > 2) return false
  const left = parts[0] ? parts[0].split(':') : []
  const right = parts.length === 2 && parts[1] ? parts[1].split(':') : []
  const validGroup = (g: string) => /^[0-9a-fA-F]{1,4}$/.test(g)
  if (!left.every(validGroup) || !right.every(validGroup)) return false
  if (parts.length === 1) return left.length === 8
  return left.length + right.length < 8
}

export function isIPLiteral(raw?: string | null): boolean {
  if (!raw) return false
  return isIPv4Literal(raw) || isIPv6Literal(raw)
}

export function detectAddressFamily(host?: string | null): AddressFamily {
  const s = stripIPv6Brackets(host ?? '')
  if (!s) return 'empty'
  if (isIPv4Literal(s)) return 'ipv4'
  if (isIPv6Literal(s)) return 'ipv6'
  return 'domain'
}

export function addressFamilyLabel(host?: string | null): string {
  const fam = detectAddressFamily(host)
  if (fam === 'ipv6') return 'IPv6'
  if (fam === 'ipv4') return 'IPv4'
  if (fam === 'domain') return '域名'
  return ''
}

export function formatHostPort(host?: string | null, port?: number | null): string {
  const clean = stripIPv6Brackets(host ?? '')
  const hasPort = typeof port === 'number' && Number.isInteger(port) && port > 0
  if (!clean) return hasPort ? `:${port}` : '—'
  const formattedHost = isIPv6Literal(clean) ? `[${clean}]` : clean
  return hasPort ? `${formattedHost}:${port}` : formattedHost
}

const RESERVED_DOMAIN_SUFFIXES = ['.local', '.localdomain', '.internal', '.lan', '.invalid', '.localhost', '.home.arpa']

export function isValidPublicDomain(raw?: string | null): boolean {
  const s = (raw ?? '').trim().replace(/\.$/, '').toLowerCase()
  if (!s || s.length > 253 || !s.includes('.') || isIPLiteral(s)) return false
  if (!/^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{1,61}[a-z0-9]$/.test(s)) return false
  return !RESERVED_DOMAIN_SUFFIXES.some(suffix => s.endsWith(suffix))
}

const OWN_TLS_CERT_PROTOCOLS = new Set(['anytls', 'tuic', 'hysteria2', 'trojan'])

/**
 * Infer a node's own TLS domain from TLS check results (already Reality-free)
 * or managed TLS-certificate endpoints, never picking Reality camouflage SNIs.
 */
export function suggestTlsDomainFromNode(
  node: { managed_endpoints?: { protocol?: string; sni?: string }[] },
  tlsEntries?: Pick<Schema['NodeTLSCheckEntry'], 'sni'>[],
): string {
  const counts = new Map<string, number>()
  const addCandidate = (raw?: string | null) => {
    const s = (raw ?? '').trim().replace(/\.$/, '').toLowerCase()
    if (!isValidPublicDomain(s)) return
    counts.set(s, (counts.get(s) ?? 0) + 1)
  }

  for (const entry of tlsEntries ?? []) {
    addCandidate(entry.sni)
  }
  for (const ep of node.managed_endpoints ?? []) {
    if (OWN_TLS_CERT_PROTOCOLS.has((ep.protocol ?? '').toLowerCase())) {
      addCandidate(ep.sni)
    }
  }

  let best = ''
  let bestCount = 0
  for (const [dom, count] of counts) {
    if (count > bestCount) {
      best = dom
      bestCount = count
    }
  }
  return best
}

export function transportsForProtocol(protocol?: string): TransportProto[] {
  const p = (protocol ?? '').trim().toLowerCase()
  if (p === 'tuic' || p === 'hysteria2' || p === 'hysteria') return ['udp']
  if (
    p === 'shadowsocks' ||
    p === 'shadowsocks_2022' ||
    p === 'shadowsocks_legacy' ||
    p === 'socks' ||
    p === 'mixed' ||
    p === 'direct'
  ) {
    return ['tcp', 'udp']
  }
  return ['tcp']
}

export function detectListenStack(listen?: string): ListenStack {
  const s = stripIPv6Brackets(listen ?? '')
  if (!s || s === '::') return 'dual'
  if (s === '0.0.0.0' || isIPv4Literal(s)) return 'ipv4'
  if (isIPv6Literal(s)) return 'ipv6'
  return 'dual'
}

function mergeStack(a: ListenStack, b: ListenStack): ListenStack {
  if (a === b) return a
  return 'dual'
}

export function collectFirewallRules(inputs: FirewallInboundInput[]): FirewallPortRule[] {
  const map = new Map<number, { tcp: boolean; udp: boolean; stack: ListenStack; tags: Set<string> }>()
  for (const item of inputs) {
    const port = typeof item.port === 'number' ? Math.trunc(item.port) : Number(item.port)
    if (!Number.isInteger(port) || port < 1 || port > 65535) continue
    const transports = transportsForProtocol(item.protocol)
    const stack = detectListenStack(item.listen)
    const existing = map.get(port)
    if (existing) {
      if (transports.includes('tcp')) existing.tcp = true
      if (transports.includes('udp')) existing.udp = true
      existing.stack = mergeStack(existing.stack, stack)
      if (item.tag?.trim()) existing.tags.add(item.tag.trim())
    } else {
      const tags = new Set<string>()
      if (item.tag?.trim()) tags.add(item.tag.trim())
      map.set(port, {
        tcp: transports.includes('tcp'),
        udp: transports.includes('udp'),
        stack,
        tags,
      })
    }
  }
  return [...map.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([port, v]) => ({
      port,
      transports: [...(v.tcp ? (['tcp'] as const) : []), ...(v.udp ? (['udp'] as const) : [])],
      stack: v.stack,
      tags: [...v.tags],
    }))
}

export function listenStackLabel(stack: ListenStack): string {
  if (stack === 'ipv4') return '仅 IPv4'
  if (stack === 'ipv6') return '仅 IPv6'
  return 'IPv4 + IPv6'
}

export function buildFirewallCommand(
  tool: FirewallTool,
  rules: FirewallPortRule[],
): { command: string; needsIPv6: boolean; notes: string[] } {
  if (!rules.length) {
    return { command: '', needsIPv6: false, notes: [] }
  }
  const needsIPv6 = rules.some(r => r.stack === 'dual' || r.stack === 'ipv6')
  const needsIPv4 = rules.some(r => r.stack === 'dual' || r.stack === 'ipv4')

  if (tool === 'ufw') {
    const lines: string[] = []
    for (const r of rules) {
      for (const proto of r.transports) {
        if (r.stack === 'ipv6') {
          lines.push(`ufw allow to ::/0 port ${r.port} proto ${proto}`)
        } else {
          lines.push(`ufw allow ${r.port}/${proto}`)
        }
      }
    }
    lines.push('ufw reload')
    const notes: string[] = []
    if (needsIPv6) {
      notes.push('如需 IPv6 放行，请先确认 /etc/default/ufw 中 IPV6=yes，执行后用 ufw status verbose 核对每个端口是否同时存在 IPv4 与 (v6) 规则。')
    }
    notes.push('若 VPS 厂商控制台配有外层安全组 / 防火墙，也需同步放行上述端口。')
    return { command: lines.join('\n'), needsIPv6, notes }
  }

  if (tool === 'firewalld') {
    const lines: string[] = []
    for (const r of rules) {
      for (const proto of r.transports) {
        lines.push(`firewall-cmd --permanent --add-port=${r.port}/${proto}`)
      }
    }
    lines.push('firewall-cmd --reload')
    return {
      command: lines.join('\n'),
      needsIPv6,
      notes: [
        'firewalld 的 --add-port 会同时对 IPv4 与 IPv6 生效。',
        '若 VPS 厂商控制台配有外层安全组 / 防火墙，也需同步放行上述端口。',
      ],
    }
  }

  if (tool === 'iptables') {
    const lines: string[] = []
    if (needsIPv4) {
      for (const r of rules) {
        if (r.stack === 'ipv6') continue
        for (const proto of r.transports) {
          lines.push(`iptables -I INPUT -p ${proto} --dport ${r.port} -j ACCEPT`)
        }
      }
    }
    if (needsIPv6) {
      for (const r of rules) {
        if (r.stack === 'ipv4') continue
        for (const proto of r.transports) {
          lines.push(`ip6tables -I INPUT -p ${proto} --dport ${r.port} -j ACCEPT`)
        }
      }
    }
    return {
      command: lines.join('\n'),
      needsIPv6,
      notes: [
        '若 VPS 已启用 UFW 或 firewalld，请优先切回对应标签执行，避免规则被重载覆盖；纯 iptables 环境请按需执行 netfilter-persistent save 持久化。',
        '若 VPS 厂商控制台配有外层安全组 / 防火墙，也需同步放行上述端口。',
      ],
    }
  }

  // nftables
  const lines: string[] = []
  for (const r of rules) {
    for (const proto of r.transports) {
      lines.push(`nft add rule inet filter input ${proto} dport ${r.port} accept`)
    }
  }
  return {
    command: lines.join('\n'),
    needsIPv6,
    notes: [
      '请先通过 nft list ruleset 确认本机表名与输入链名（默认示例为 inet filter input），修改后同步保存到 /etc/nftables.conf。',
      '若 VPS 厂商控制台配有外层安全组 / 防火墙，也需同步放行上述端口。',
    ],
  }
}
