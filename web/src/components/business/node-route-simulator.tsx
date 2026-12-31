import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Button as AntButton, Input as AntInput, InputNumber, Select, Tag } from 'antd'
import { FlaskConical } from 'lucide-react'
import { api } from '@/api/client'
import { toast } from '@/lib/toast'
import { IPGeoBadge } from './ip-geo-badge'

export function NodeRouteSimulator({
  nodeId,
  userOptions,
}: {
  nodeId: string
  userOptions: Array<{ value: string; label: string }>
}) {
  const [simTarget, setSimTarget] = useState('')
  const [simPort, setSimPort] = useState<number>(443)
  const [simNetwork, setSimNetwork] = useState<'tcp' | 'udp'>('tcp')
  const [simAuthUser, setSimAuthUser] = useState<string>('')

  const simulateMutation = useMutation({
    mutationFn: () => {
      const trimmed = simTarget.trim()
      const looksLikeIP = /^[0-9.]+$/.test(trimmed) || trimmed.includes(':')
      return api.simulateNodeRoute(nodeId, {
        ...(trimmed ? (looksLikeIP ? { ip: trimmed } : { domain: trimmed }) : {}),
        ...(simPort > 0 ? { port: simPort } : {}),
        network: simNetwork,
        ...(simAuthUser.trim() ? { auth_user: simAuthUser.trim() } : {}),
      })
    },
    onError: err => toast.error(err.message),
  })

  return (
    <div className="rounded-lg border bg-muted/15 p-4 space-y-3" aria-label="路由命中模拟器">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-sm font-medium">
          <FlaskConical size={15} className="text-primary" />
          <span>路由规则测试</span>
        </div>
        <span className="text-xs text-muted-foreground">按当前已同步快照顺序演算规则命中、出站去向与审计封禁</span>
      </div>
      <div className="grid gap-2.5 sm:grid-cols-[minmax(0,1fr)_180px_100px_90px_auto] items-center">
        <AntInput
          size="small"
          aria-label="模拟目标域名或 IP"
          placeholder="输入域名或 IP，例如 claude.ai、1.1.1.1"
          value={simTarget}
          onChange={e => setSimTarget(e.target.value)}
          onPressEnter={() => { if (simTarget.trim() || simAuthUser.trim()) simulateMutation.mutate() }}
        />
        <Select
          size="small"
          allowClear
          showSearch
          aria-label="模拟用户身份"
          placeholder="用户 auth_user（可选）"
          value={simAuthUser || undefined}
          onChange={v => setSimAuthUser(v ?? '')}
          options={userOptions}
        />
        <InputNumber size="small" aria-label="模拟目标端口" min={0} max={65535} style={{ width: '100%' }} value={simPort} onChange={v => setSimPort(Number(v) || 0)} />
        <Select
          size="small"
          aria-label="模拟传输协议"
          value={simNetwork}
          onChange={v => setSimNetwork(v as 'tcp' | 'udp')}
          options={[{ value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]}
        />
        <AntButton
          size="small"
          type="primary"
          icon={<FlaskConical size={12} />}
          loading={simulateMutation.isPending}
          disabled={!simTarget.trim() && simPort <= 0 && !simAuthUser.trim()}
          onClick={() => simulateMutation.mutate()}
        >
          模拟命中
        </AntButton>
      </div>
      {simulateMutation.data && (
        <div className="rounded-md border bg-background p-3 space-y-2 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <Tag color={simulateMutation.data.action === 'reject' ? 'error' : simulateMutation.data.outbound === 'direct' ? 'success' : 'blue'} className="!m-0">
              {simulateMutation.data.action === 'reject'
                ? (simulateMutation.data.audit_blocked ? '全局审计封禁 (reject)' : '拦截 (reject)')
                : `出站 → ${simulateMutation.data.outbound || simulateMutation.data.final_outbound}${simulateMutation.data.outbound_type ? ` (${simulateMutation.data.outbound_type})` : ''}`}
            </Tag>
            {simulateMutation.data.matched && simulateMutation.data.rule_index > 0 ? (
              <span className="font-medium">命中规则 #{simulateMutation.data.rule_index}</span>
            ) : (
              <span className="text-muted-foreground">走默认出口 final={simulateMutation.data.final_outbound}</span>
            )}
            <span className="text-muted-foreground">· {simulateMutation.data.reason}</span>
            {simulateMutation.data.ip_geo && <IPGeoBadge ip={simTarget.trim()} geo={simulateMutation.data.ip_geo} />}
          </div>
          {simulateMutation.data.warnings.length > 0 && (
            <p className="text-[11px] text-amber-600 dark:text-amber-400">{simulateMutation.data.warnings.join('；')}</p>
          )}
          {simulateMutation.data.trace.length > 0 && (
            <details className="text-[11px] text-muted-foreground">
              <summary className="cursor-pointer hover:text-foreground">展开逐条演算轨迹（共检查 {simulateMutation.data.trace.length} 条规则）</summary>
              <ul className="mt-1.5 space-y-0.5 pl-2 font-mono">
                {simulateMutation.data.trace.map(step => (
                  <li key={step.index}>
                    #{step.index} [{step.matched ? 'HIT' : 'skip'}] {step.action}{step.outbound ? `→${step.outbound}` : ''} · {step.reason}
                  </li>
                ))}
              </ul>
            </details>
          )}
        </div>
      )}
    </div>
  )
}
