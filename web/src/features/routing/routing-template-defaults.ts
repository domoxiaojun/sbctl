import type { Schema } from '@/api/types'

export type RoutingTemplate = Schema['RoutingTemplate']
export type RoutingRuleSet = Schema['RoutingRuleSet']
export type RoutingTemplateRule = Schema['RoutingTemplateRule']
export type NodeBindingView = Schema['NodeRoutingBindingView']

export const MATCH_TYPE_OPTIONS: { value: RoutingTemplateRule['match_type']; label: string; placeholder: string }[] = [
  { value: 'rule_set', label: '规则集 (rule_set)', placeholder: 'geosite-openai, geosite-anthropic' },
  { value: 'domain_suffix', label: '域名后缀 (domain_suffix)', placeholder: 'openai.com, anthropic.com' },
  { value: 'domain', label: '精确域名 (domain)', placeholder: 'api.example.com' },
  { value: 'domain_keyword', label: '域名关键词 (domain_keyword)', placeholder: 'netflix, disney' },
  { value: 'ip_cidr', label: 'IP 网段 (ip_cidr)', placeholder: '1.1.1.0/24, 8.8.8.8/32' },
  { value: 'protocol', label: '协议 (protocol)', placeholder: 'bittorrent, dns, quic' },
  { value: 'port', label: '目标端口 (port)', placeholder: '25, 465, 587' },
  { value: 'inbound', label: '入站标签 (inbound)', placeholder: 'vless-reality-in' },
  { value: 'ip_is_private', label: '私有/局域网 IP', placeholder: '' },
]

export const ACTION_OPTIONS: { value: RoutingTemplateRule['action']; label: string }[] = [
  { value: 'route', label: '转发到出站 (route)' },
  { value: 'reject', label: '拦截 (reject)' },
  { value: 'sniff', label: '协议嗅探 (sniff)' },
  { value: 'hijack-dns', label: '劫持 DNS (hijack-dns)' },
  { value: 'resolve', label: '解析域名 (resolve)' },
]

export function emptyRule(idx: number): RoutingTemplateRule {
  return {
    id: `rule-${Date.now()}-${idx}`,
    name: '',
    enabled: true,
    match_type: 'domain_suffix',
    values: [],
    action: 'route',
    outbound: 'direct',
  }
}

export function emptyTemplate(): RoutingTemplate {
  return {
    id: '',
    name: '',
    description: '',
    rule_sets: [],
    rules: [emptyRule(1)],
    final_outbound: '',
  }
}
