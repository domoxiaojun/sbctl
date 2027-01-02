import type { Schema } from '@/api/types'
import { portServiceInfo } from '@/shared/lib/ip-geo'

export type BlockCategory = 'audit_policy' | 'rule_set' | 'route_rule' | 'default_block'

export type BlockReasonDetail = {
  blocked: boolean
  category: BlockCategory
  categoryLabel: string
  summary: string
  tags: string[]
  rawRule: string
  auditPolicyMatched?: string
  hint?: string
}

type ParsedCondition = {
  key: string
  values: string[]
  raw: string
}

const SMTP_PORTS = new Set([25, 465, 587])
const SENSITIVE_PORTS = new Set([22, 23, 135, 139, 445, 1433, 3306, 3389, 5432, 6379])

export function isBlockedConnection(row: Pick<Schema['TrafficConnection'], 'outbound' | 'outbound_type'>): boolean {
  const ot = (row.outbound_type || '').trim().toLowerCase()
  const ob = (row.outbound || '').trim().toLowerCase()
  return ot === 'block' || ot === 'reject' || ob === 'block' || ob === 'reject'
}

export function parseRuleConditions(rawRule?: string): { inverted: boolean; items: ParsedCondition[] } {
  const trimmed = (rawRule || '').trim()
  if (!trimmed) return { inverted: false, items: [] }

  // Strip trailing "=> action" if present
  let body = trimmed.replace(/\s*=>\s*.*$/, '').trim()
  let inverted = false
  if (body.startsWith('!(') && body.endsWith(')')) {
    inverted = true
    body = body.slice(2, -1).trim()
  }

  const items: ParsedCondition[] = []
  // Match key=[v1 v2 ...] or key=value tokens from sing-box Rule.String()
  const tokenRe = /([a-z0-9_]+)=(\[[^\]]*\]|[^\s)&|]+)/gi
  let match: RegExpExecArray | null
  while ((match = tokenRe.exec(body)) !== null) {
    const key = match[1].toLowerCase()
    const rawVal = match[2]
    const values = rawVal.startsWith('[') && rawVal.endsWith(']')
      ? rawVal.slice(1, -1).trim().split(/\s+/).filter(Boolean)
      : [rawVal]
    items.push({ key, values, raw: match[0] })
  }
  return { inverted, items }
}

function classifyRuleSetTag(tag: string): string {
  const lower = tag.toLowerCase()
  if (/ads|adblock|advert|track|telemetry|privacy/.test(lower)) return '广告/追踪拦截规则集'
  if (/malware|phish|threat|scam|botnet/.test(lower)) return '安全/恶意站点规则集'
  if (/porn|nsfw|adult/.test(lower)) return '成人内容过滤规则集'
  if (/cn|china|geolocation-cn/.test(lower)) return '中国大陆规则集'
  if (/private|lan|local/.test(lower)) return '内网/局域网规则集'
  return '外部规则集'
}

function formatProtocolLabel(proto: string): string {
  const lower = proto.toLowerCase()
  switch (lower) {
    case 'bittorrent':
      return 'BitTorrent (BT/P2P)'
    case 'quic':
      return 'QUIC (UDP/443)'
    case 'dns':
      return 'DNS'
    case 'tls':
      return 'TLS'
    case 'http':
      return 'HTTP'
    case 'ssh':
      return 'SSH'
    case 'rdp':
      return 'RDP'
    default:
      return proto.toUpperCase()
  }
}

function findMatchedDomainSuffix(domain: string | undefined, suffixes: string[]): string | undefined {
  if (!domain) return undefined
  const host = domain.toLowerCase().replace(/\.$/, '')
  for (const s of suffixes) {
    const norm = s.toLowerCase().replace(/^\./, '').replace(/\.$/, '')
    if (!norm) continue
    if (host === norm || host.endsWith(`.${norm}`)) return s
  }
  return undefined
}

function matchAuditPolicyHint(
  row: Pick<Schema['TrafficConnection'], 'domain' | 'destination_port' | 'destination_ip'>,
  conditions: ParsedCondition[],
  policy?: Schema['TrafficAuditPolicy'],
): string | undefined {
  if (!policy) return undefined
  const condMap = new Map<string, string[]>()
  for (const c of conditions) {
    condMap.set(c.key, [...(condMap.get(c.key) ?? []), ...c.values])
  }

  if (policy.block_bittorrent && condMap.get('protocol')?.some(v => v.toLowerCase() === 'bittorrent')) {
    return '全局拦截规则：禁止 BitTorrent'
  }
  if (policy.block_private_ip && condMap.get('ip_is_private')?.some(v => v === 'true')) {
    return '全局拦截规则：禁止访问内网 / 私有 IP'
  }
  const port = row.destination_port
  if (port) {
    if (policy.block_smtp && SMTP_PORTS.has(port)) {
      return `全局拦截规则：禁止 SMTP 邮件端口 (:${port})`
    }
    if (policy.block_sensitive_ports && SENSITIVE_PORTS.has(port)) {
      const svc = portServiceInfo(port)
      return `全局拦截规则：禁止敏感端口 (:${port}${svc ? ` ${svc.name}` : ''})`
    }
    if (policy.blocked_ports?.includes(port)) {
      return `全局拦截规则：自定义拦截端口 :${port}`
    }
  }
  if (row.domain) {
    const host = row.domain.toLowerCase().replace(/\.$/, '')
    if (policy.blocked_domains?.some(d => d.toLowerCase() === host)) {
      return `全局拦截规则：拦截域名 ${host}`
    }
    const suffix = findMatchedDomainSuffix(host, policy.blocked_domain_suffixes ?? [])
    if (suffix) {
      return `全局拦截规则：拦截域名后缀 ${suffix}`
    }
  }
  return undefined
}

function formatPortTag(portStr: string): string {
  const num = Number(portStr)
  const svc = Number.isFinite(num) ? portServiceInfo(num) : undefined
  return svc ? `:${portStr} (${svc.name})` : `:${portStr}`
}

export function explainBlockedConnection(
  row: Pick<Schema['TrafficConnection'], 'outbound' | 'outbound_type' | 'rule' | 'domain' | 'destination_ip' | 'destination_port' | 'network' | 'inbound'>,
  auditPolicy?: Schema['TrafficAuditPolicy'],
): BlockReasonDetail {
  const blocked = isBlockedConnection(row)
  const rawRule = (row.rule || '').trim()
  if (!blocked) {
    return {
      blocked: false,
      category: 'route_rule',
      categoryLabel: '路由规则',
      summary: rawRule || '默认路由放行',
      tags: [],
      rawRule,
    }
  }

  // Case 1: Empty rule or explicit "final" -> dropped by default block/reject outbound
  if (!rawRule || rawRule.toLowerCase() === 'final') {
    const isReject = (row.outbound_type || '').toLowerCase() === 'reject' || (row.outbound || '').toLowerCase() === 'reject'
    const policyGuess = matchAuditPolicyHint(row, [], auditPolicy)
    return {
      blocked: true,
      category: policyGuess ? 'audit_policy' : 'default_block',
      categoryLabel: policyGuess ? '疑似命中审查封禁' : '默认出站拦截',
      summary: isReject
        ? '被节点 reject 动作拒绝（未回传具体规则表达式）'
        : `未命中放行规则，落入拦截出站「${row.outbound || 'block'}」`,
      tags: [
        `出站: ${row.outbound || row.outbound_type || 'block'}`,
        ...(row.destination_port ? [`端口 ${formatPortTag(String(row.destination_port))}`] : []),
      ],
      rawRule,
      auditPolicyMatched: policyGuess,
      hint: rawRule
        ? '命中路由表末尾 final 默认兜底规则，转发至拦截出站。'
        : '节点未回传具体规则表达式：常见于未匹配前置放行规则而落入默认 block 出站，或旧版规则/模板配置直接指定了 block 出站。可在「节点详情 → 路由与分流」中核查该节点路由表。',
    }
  }

  const { inverted, items } = parseRuleConditions(rawRule)
  const auditMatch = matchAuditPolicyHint(row, items, auditPolicy)
  const tags: string[] = []
  const reasons: string[] = []
  let hasRuleSet = false

  for (const cond of items) {
    switch (cond.key) {
      case 'protocol': {
        const labels = cond.values.map(formatProtocolLabel)
        reasons.push(`禁止协议：${labels.join(' / ')}`)
        tags.push(`协议: ${labels.join(', ')}`)
        break
      }
      case 'ip_is_private': {
        if (cond.values.includes('true')) {
          reasons.push('禁止访问内网 / 私有 IP 地址')
          tags.push('内网 / 私有 IP')
        }
        break
      }
      case 'rule_set': {
        hasRuleSet = true
        const firstKind = classifyRuleSetTag(cond.values[0] || '')
        const listText = cond.values.length <= 2 ? cond.values.join(', ') : `${cond.values.slice(0, 2).join(', ')} 等 ${cond.values.length} 项`
        reasons.push(`命中${firstKind}（${listText}）`)
        for (const rs of cond.values.slice(0, 3)) {
          tags.push(`规则集: ${rs}`)
        }
        if (cond.values.length > 3) tags.push(`+${cond.values.length - 3} 个规则集`)
        break
      }
      case 'domain': {
        const hit = row.domain && cond.values.find(v => v.toLowerCase() === row.domain.toLowerCase())
        if (hit) {
          reasons.push(`命中封禁域名：${hit}`)
          tags.push(`域名: ${hit}`)
        } else {
          const sample = cond.values.slice(0, 2).join(', ')
          reasons.push(`命中域名拦截规则（${sample}${cond.values.length > 2 ? ` 等 ${cond.values.length} 个` : ''}）`)
          tags.push(`域名 (${cond.values.length})`)
        }
        break
      }
      case 'domain_suffix': {
        const hit = findMatchedDomainSuffix(row.domain, cond.values)
        if (hit) {
          reasons.push(`命中域名后缀拦截：${hit}`)
          tags.push(`域名后缀: ${hit}`)
        } else {
          const sample = cond.values.slice(0, 2).join(', ')
          reasons.push(`命中域名后缀规则（${sample}${cond.values.length > 2 ? ` 等 ${cond.values.length} 个` : ''}）`)
          tags.push(`域名后缀 (${cond.values.length})`)
        }
        break
      }
      case 'domain_keyword': {
        const hit = row.domain && cond.values.find(v => row.domain.toLowerCase().includes(v.toLowerCase()))
        reasons.push(hit ? `域名包含封禁关键词「${hit}」` : `命中域名关键词规则（${cond.values.slice(0, 2).join(', ')}）`)
        tags.push(`关键词: ${hit || cond.values[0]}`)
        break
      }
      case 'domain_regex': {
        reasons.push('命中域名正则拦截规则')
        tags.push('域名正则')
        break
      }
      case 'port': {
        const curPort = row.destination_port ? String(row.destination_port) : ''
        const hit = curPort && cond.values.includes(curPort) ? curPort : ''
        if (hit) {
          const portLabel = formatPortTag(hit)
          reasons.push(`命中封禁目标端口 ${portLabel}`)
          tags.push(`端口 ${portLabel}`)
        } else {
          const preview = cond.values.slice(0, 3).map(formatPortTag).join(', ')
          reasons.push(`命中端口拦截规则（${preview}${cond.values.length > 3 ? ` 等 ${cond.values.length} 个` : ''}）`)
          tags.push(`端口 (${cond.values.length})`)
        }
        break
      }
      case 'port_range': {
        reasons.push(`命中端口范围拦截（${cond.values.join(', ')}）`)
        tags.push(`端口段: ${cond.values[0]}`)
        break
      }
      case 'ip_cidr': {
        const sample = cond.values.slice(0, 2).join(', ')
        reasons.push(`命中目标 IP / CIDR 拦截（${sample}${cond.values.length > 2 ? ` 等 ${cond.values.length} 段` : ''}）`)
        tags.push(`目标网段: ${cond.values[0]}`)
        break
      }
      case 'source_ip_cidr': {
        reasons.push(`命中来源 IP 网段拦截（${cond.values.slice(0, 2).join(', ')}）`)
        tags.push(`来源网段: ${cond.values[0]}`)
        break
      }
      case 'network': {
        const nets = cond.values.map(v => v.toUpperCase()).join('/')
        reasons.push(`命中传输协议拦截（${nets}）`)
        tags.push(`传输层: ${nets}`)
        break
      }
      case 'inbound': {
        tags.push(`入站: ${cond.values.join(', ')}`)
        break
      }
      case 'auth_user': {
        tags.push(`用户: ${cond.values.join(', ')}`)
        break
      }
      default: {
        tags.push(`${cond.key}=${cond.values.slice(0, 2).join(',')}`)
        break
      }
    }
  }

  // Fallback for legacy geosite:/geoip: style strings or custom descriptions
  if (reasons.length === 0) {
    const lower = rawRule.toLowerCase()
    if (lower.includes('geosite:') || lower.includes('geoip:')) {
      hasRuleSet = true
      reasons.push(`命中地理/分类规则（${rawRule}）`)
      tags.push(rawRule)
    } else {
      reasons.push(`命中路由拦截规则：${rawRule}`)
    }
  }

  const summaryPrefix = inverted ? '反向规则命中：' : ''
  const summary = `${summaryPrefix}${reasons.slice(0, 2).join(' 且 ')}`

  const category: BlockCategory = auditMatch
    ? 'audit_policy'
    : hasRuleSet
      ? 'rule_set'
      : 'route_rule'

  const categoryLabel = category === 'audit_policy'
    ? '全局审查封禁'
    : category === 'rule_set'
      ? '规则集拦截'
      : '节点路由规则'

  return {
    blocked: true,
    category,
    categoryLabel,
    summary,
    tags,
    rawRule,
    auditPolicyMatched: auditMatch,
  }
}
