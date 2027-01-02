import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button, Dropdown, Modal, type MenuProps } from 'antd'
import { ShieldBan } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { isIPLiteral } from '@/shared/lib/firewall-hint'
import { generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

const SMTP_BUILTIN_PORTS = [25, 465, 587] as const
const SENSITIVE_BUILTIN_PORTS = [22, 23, 135, 139, 445, 1433, 3306, 3389, 5432, 6379] as const

// Common multi-label public suffixes (ccTLD second-level zones) and multi-tenant
// cloud/hosting suffixes that must NEVER be offered as *.suffix blocks.
const MULTI_LABEL_PUBLIC_SUFFIXES = new Set([
  'com.cn', 'net.cn', 'org.cn', 'gov.cn', 'edu.cn', 'ac.cn', 'mil.cn',
  'co.jp', 'ne.jp', 'or.jp', 'go.jp', 'ac.jp', 'ed.jp', 'gr.jp',
  'co.uk', 'org.uk', 'gov.uk', 'ac.uk', 'me.uk', 'ltd.uk', 'plc.uk',
  'com.hk', 'org.hk', 'edu.hk', 'gov.hk', 'net.hk',
  'com.tw', 'org.tw', 'edu.tw', 'gov.tw', 'net.tw', 'idv.tw',
  'com.sg', 'org.sg', 'edu.sg', 'gov.sg', 'net.sg',
  'com.au', 'net.au', 'org.au', 'edu.au', 'gov.au',
  'co.kr', 'or.kr', 'ne.kr', 'go.kr', 'ac.kr',
  'com.br', 'net.br', 'org.br', 'gov.br',
  'com.mx', 'org.mx', 'gob.mx',
  'com.in', 'co.in', 'net.in', 'org.in',
  'co.nz', 'net.nz', 'org.nz', 'govt.nz',
  'co.za', 'org.za', 'gov.za',
  'com.tr', 'org.tr', 'gov.tr',
  'com.my', 'net.my', 'org.my',
  'com.vn', 'net.vn', 'org.vn',
  'com.ph', 'com.ar', 'com.ua', 'com.ru', 'co.id', 'or.id', 'co.th', 'in.th', 'eu.org',
  'amazonaws.com', 'googleapis.com', 'cloudfront.net', 'github.io', 'githubusercontent.com',
  'workers.dev', 'pages.dev', 'vercel.app', 'netlify.app', 'azurewebsites.net',
  'herokuapp.com', 'appspot.com', 'firebaseapp.com', 'web.app', 'r2.dev', 'trycloudflare.com',
])

function parentDomainSuffix(domain: string): string {
  const clean = domain.toLowerCase().trim().replace(/\.+$/, '')
  if (!clean || isIPLiteral(clean)) return ''
  const parts = clean.split('.').filter(Boolean)
  if (parts.length <= 2) return ''
  const tld = parts[parts.length - 1]
  if (/^\d+$/.test(tld)) return ''
  const last2 = parts.slice(-2).join('.')
  if (MULTI_LABEL_PUBLIC_SUFFIXES.has(last2)) {
    // e.g. a.b.example.com.cn -> example.com.cn; example.com.cn has only 3 parts so no parent suffix
    if (parts.length <= 3) return ''
    return parts.slice(-3).join('.')
  }
  return last2
}

export function QuickBlockTrigger({
  domain,
  destinationIp,
  destinationPort,
  nodeId,
}: {
  domain?: string
  destinationIp?: string
  destinationPort?: number
  nodeId?: string
}) {
  const client = useQueryClient()
  const policyQuery = useQuery({
    queryKey: ['audit-policy'],
    queryFn: ({ signal }) => api.auditPolicy(signal),
    staleTime: 60_000,
    retry: false,
  })
  const cachedPolicy = policyQuery.data?.policy

  const blockMutation = useMutation({
    mutationFn: (input: Schema['TrafficQuickBlockInput']) => api.quickBlockTraffic(input, generateIdempotencyKey()),
    onSuccess: res => {
      client.setQueryData(['audit-policy'], res)
      const jobs = res.submitted_jobs ?? []
      const queued = jobs.filter(j => j.status === 'queued').length
      if (queued > 0) {
        toast.success(`已将 ${res.blocked_value} 加入全局审计封禁并热同步至 ${queued} 台节点`)
      } else {
        const reason = jobs.find(j => j.message)?.message || '暂无可热同步的在线节点或节点缺少配置快照'
        toast.warning(`已将 ${res.blocked_value} 保存至全局审计策略，但未立即推送节点（${reason}）`)
      }
    },
    onError: err => toast.error(err.message),
  })

  const confirmAndBlock = (label: string, input: Schema['TrafficQuickBlockInput']) => {
    Modal.confirm({
      title: `确认执行「${label}」？`,
      content: input.scope === 'all'
        ? '该规则将写入全局流量审计策略，并向所有已启用服务端节点推送路由热更新。'
        : `该规则将加入全局流量审计策略，本次仅立即推送给节点 ${input.node_id} 执行路由热更新（其他节点后续同步策略时也会继承该规则）。`,
      okText: '确认封禁',
      okType: 'danger',
      cancelText: '取消',
      onOk: () => blockMutation.mutateAsync(input),
    })
  }

  const items: NonNullable<MenuProps['items']> = []
  const cleanDom = (domain || '').trim().toLowerCase().replace(/\.+$/, '')
  const cleanIp = (destinationIp || '').trim()

  const blockedDomains = new Set((cachedPolicy?.blocked_domains ?? []).map(d => d.toLowerCase()))
  const blockedSuffixes = new Set((cachedPolicy?.blocked_domain_suffixes ?? []).map(s => s.toLowerCase()))
  const blockedCidrs = new Set((cachedPolicy?.blocked_ip_cidrs ?? []).map(c => c.toLowerCase()))
  const blockedPorts = new Set<number>(cachedPolicy?.blocked_ports ?? [])
  if (cachedPolicy?.block_smtp) {
    for (const p of SMTP_BUILTIN_PORTS) blockedPorts.add(p)
  }
  if (cachedPolicy?.block_sensitive_ports) {
    for (const p of SENSITIVE_BUILTIN_PORTS) blockedPorts.add(p)
  }

  if (cleanDom) {
    const domBlocked = blockedDomains.has(cleanDom)
    items.push({
      key: 'dom-all',
      disabled: domBlocked,
      label: domBlocked ? `域名 ${cleanDom}（已在规则中）` : `全网屏蔽域名 ${cleanDom}`,
      onClick: () => confirmAndBlock(`全网屏蔽域名 ${cleanDom}`, { kind: 'domain', value: cleanDom, scope: 'all' }),
    })
    const suffix = parentDomainSuffix(cleanDom)
    if (suffix && suffix !== cleanDom) {
      const sufBlocked = blockedSuffixes.has(suffix)
      items.push({
        key: 'suf-all',
        disabled: sufBlocked,
        label: sufBlocked ? `主域后缀 *.${suffix}（已在规则中）` : `全网屏蔽主域后缀 *.${suffix}`,
        onClick: () => confirmAndBlock(`全网屏蔽主域后缀 *.${suffix}`, { kind: 'domain_suffix', value: suffix, scope: 'all' }),
      })
    }
    if (nodeId) {
      items.push({
        key: 'dom-node',
        label: `加入全局策略并仅立即同步本节点 (${cleanDom})`,
        onClick: () => confirmAndBlock(`加入全局策略并立即同步本节点 (${cleanDom})`, { kind: 'domain', value: cleanDom, scope: 'node', node_id: nodeId }),
      })
    }
  }
  if (cleanIp) {
    const ipBlocked = blockedCidrs.has(cleanIp.toLowerCase()) || blockedCidrs.has(`${cleanIp.toLowerCase()}/32`) || blockedCidrs.has(`${cleanIp.toLowerCase()}/128`)
    items.push({
      key: 'ip-all',
      disabled: ipBlocked,
      label: ipBlocked ? `目标 IP ${cleanIp}（已在规则中）` : `全网屏蔽目标 IP ${cleanIp}`,
      onClick: () => confirmAndBlock(`全网屏蔽目标 IP ${cleanIp}`, { kind: 'ip_cidr', value: cleanIp, scope: 'all' }),
    })
  }
  if (destinationPort && destinationPort > 0) {
    const portBlocked = blockedPorts.has(destinationPort)
    items.push({
      key: 'port-all',
      disabled: portBlocked,
      label: portBlocked ? `目标端口 :${destinationPort}（已在规则中）` : `全网屏蔽目标端口 :${destinationPort}`,
      onClick: () => confirmAndBlock(`全网屏蔽目标端口 :${destinationPort}`, { kind: 'port', value: String(destinationPort), scope: 'all' }),
    })
  }
  if (!items.length) return null

  return (
    <Dropdown menu={{ items }} trigger={['click']}>
      <Button
        size="small"
        type="text"
        danger
        loading={blockMutation.isPending}
        icon={<ShieldBan size={12} />}
        className="h-6 px-1.5 text-xs"
        aria-label={`屏蔽 ${cleanDom || cleanIp}`}
      >
        屏蔽
      </Button>
    </Dropdown>
  )
}
