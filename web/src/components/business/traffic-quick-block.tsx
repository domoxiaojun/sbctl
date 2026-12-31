import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Button, Dropdown, Modal, type MenuProps } from 'antd'
import { ShieldBan } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { generateIdempotencyKey } from '@/lib/format'
import { toast } from '@/lib/toast'

function parentDomainSuffix(domain: string): string {
  const parts = domain.toLowerCase().trim().replace(/\.$/, '').split('.').filter(Boolean)
  if (parts.length <= 2) return parts.join('.')
  return parts.slice(-2).join('.')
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
  const blockMutation = useMutation({
    mutationFn: (input: Schema['TrafficQuickBlockInput']) => api.quickBlockTraffic(input, generateIdempotencyKey()),
    onSuccess: res => {
      client.setQueryData(['audit-policy'], res)
      const queued = (res.submitted_jobs ?? []).filter(j => j.status === 'queued').length
      toast.success(`已将 ${res.blocked_value} 加入审计封禁并热同步至 ${queued} 台节点`)
    },
    onError: err => toast.error(err.message),
  })

  const confirmAndBlock = (label: string, input: Schema['TrafficQuickBlockInput']) => {
    Modal.confirm({
      title: `确认执行「${label}」？`,
      content: input.scope === 'all'
        ? '该规则将写入全局流量审计策略，并向所有已启用服务端节点推送路由热更新。'
        : `该规则将仅对节点 ${input.node_id} 生效并触发路由热更新。`,
      okText: '确认封禁',
      okType: 'danger',
      cancelText: '取消',
      onOk: () => blockMutation.mutateAsync(input),
    })
  }

  const items: NonNullable<MenuProps['items']> = []
  const cleanDom = (domain || '').trim()
  const cleanIp = (destinationIp || '').trim()
  if (cleanDom) {
    items.push({
      key: 'dom-all',
      label: `全网屏蔽域名 ${cleanDom}`,
      onClick: () => confirmAndBlock(`全网屏蔽域名 ${cleanDom}`, { kind: 'domain', value: cleanDom, scope: 'all' }),
    })
    const suffix = parentDomainSuffix(cleanDom)
    if (suffix && suffix !== cleanDom) {
      items.push({
        key: 'suf-all',
        label: `全网屏蔽主域后缀 *.${suffix}`,
        onClick: () => confirmAndBlock(`全网屏蔽主域后缀 *.${suffix}`, { kind: 'domain_suffix', value: suffix, scope: 'all' }),
      })
    }
    if (nodeId) {
      items.push({
        key: 'dom-node',
        label: `仅本节点屏蔽域名 ${cleanDom}`,
        onClick: () => confirmAndBlock(`仅本节点屏蔽域名 ${cleanDom}`, { kind: 'domain', value: cleanDom, scope: 'node', node_id: nodeId }),
      })
    }
  }
  if (cleanIp) {
    items.push({
      key: 'ip-all',
      label: `全网屏蔽目标 IP ${cleanIp}`,
      onClick: () => confirmAndBlock(`全网屏蔽目标 IP ${cleanIp}`, { kind: 'ip_cidr', value: cleanIp, scope: 'all' }),
    })
  }
  if (destinationPort && destinationPort > 0) {
    items.push({
      key: 'port-all',
      label: `全网屏蔽目标端口 :${destinationPort}`,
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
        className="!h-6 !px-1.5 text-[11px]"
        aria-label={`一键屏蔽 ${cleanDom || cleanIp}`}
      >
        屏蔽
      </Button>
    </Dropdown>
  )
}
