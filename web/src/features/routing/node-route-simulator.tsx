import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Alert, Button as AntButton, Input as AntInput, InputNumber, Select, Tag } from 'antd'
import { FlaskConical } from '@/shared/ui/icons'
import { api } from '@/api/client'
import { isIPLiteral } from '@/shared/lib/firewall-hint'
import { normalizeIpLiteral } from '@/shared/lib/ip-geo'
import { toast } from '@/shared/lib/toast'
import { IPGeoBadge } from '@/shared/ui/ip-geo-badge'

function parseSimTarget(raw: string): { ip?: string; domain?: string; inlinePort?: number } {
  let s = raw.trim()
  if (!s) return {}
  // Strip optional scheme and path (e.g. https://claude.ai/chat -> claude.ai)
  s = s.replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, '').split('/')[0].trim()
  const directIp = normalizeIpLiteral(s)
  if (directIp && isIPLiteral(directIp)) {
    const portMatch = s.startsWith('[') ? /\]:(\d+)$/.exec(s) : /^[^:]+:(\d+)$/.exec(s)
    return { ip: directIp, ...(portMatch ? { inlinePort: Number(portMatch[1]) } : {}) }
  }
  const hostPort = /^([^:]+):(\d+)$/.exec(s)
  if (hostPort) {
    return { domain: hostPort[1], inlinePort: Number(hostPort[2]) }
  }
  return { domain: s }
}

export function NodeRouteSimulator({
  nodeId,
  userOptions,
  inboundOptions = [],
  dirty = false,
}: {
  nodeId: string
  userOptions: Array<{ value: string; label: string }>
  inboundOptions?: Array<{ value: string; label: string }>
  dirty?: boolean
}) {
  const [simTarget, setSimTarget] = useState('')
  const [simPort, setSimPort] = useState<number>(443)
  const [simNetwork, setSimNetwork] = useState<'tcp' | 'udp'>('tcp')
  const [simAuthUser, setSimAuthUser] = useState<string>('')
  const [simInbound, setSimInbound] = useState<string>('')
  const [simProtocol, setSimProtocol] = useState<string>('')
  const [lastQueriedTarget, setLastQueriedTarget] = useState('')

  const simulateMutation = useMutation({
    mutationFn: async () => {
      const parsed = parseSimTarget(simTarget)
      const effectivePort = parsed.inlinePort && parsed.inlinePort <= 65535 ? parsed.inlinePort : simPort
      const queriedTarget = parsed.ip || parsed.domain || ''
      const data = await api.simulateNodeRoute(nodeId, {
        ...(parsed.ip ? { ip: parsed.ip } : parsed.domain ? { domain: parsed.domain } : {}),
        ...(effectivePort > 0 ? { port: effectivePort } : {}),
        network: simNetwork,
        ...(simAuthUser.trim() ? { auth_user: simAuthUser.trim() } : {}),
        ...(simInbound.trim() ? { inbound: simInbound.trim() } : {}),
        ...(simProtocol.trim() ? { protocol: simProtocol.trim() } : {}),
      })
      return { data, queriedTarget }
    },
    onSuccess: ({ queriedTarget }) => setLastQueriedTarget(queriedTarget),
    onError: err => toast.error(err.message),
  })
  const simResult = simulateMutation.data?.data

  return (
    <div className="rounded-lg border bg-muted/15 p-4 space-y-3" aria-label="路由命中模拟器">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-sm font-medium">
          <FlaskConical size={15} className="text-primary" />
          <span>路由规则测试</span>
        </div>
        <span className="text-xs text-muted-foreground">按当前已同步快照顺序演算规则命中、出站去向与审计封禁</span>
      </div>
      {dirty && (
        <Alert
          type="warning"
          showIcon
          title="上方存在未保存的分流草稿，当前模拟器仍按节点「已保存快照」演算（保存并生效后再测试新规则）。"
        />
      )}
      <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-[minmax(0,1fr)_160px_140px_120px_90px_86px_auto] items-center">
        <AntInput
          size="small"
          aria-label="模拟目标域名或 IP"
          placeholder="域名或 IP，如 claude.ai、1.1.1.1"
          value={simTarget}
          onChange={e => setSimTarget(e.target.value)}
          onPressEnter={() => { if (!simulateMutation.isPending && (simTarget.trim() || simAuthUser.trim() || simInbound || simProtocol)) simulateMutation.mutate() }}
        />
        <Select
          size="small"
          allowClear
          showSearch
          aria-label="模拟用户身份"
          placeholder="用户 auth_user"
          value={simAuthUser || undefined}
          onChange={v => setSimAuthUser(v ?? '')}
          options={userOptions}
        />
        <Select
          size="small"
          allowClear
          showSearch
          aria-label="模拟入站标签"
          placeholder="入站 inbound"
          value={simInbound || undefined}
          onChange={v => setSimInbound(v ?? '')}
          options={inboundOptions}
        />
        <Select
          size="small"
          allowClear
          aria-label="模拟探测协议"
          placeholder="协议 protocol"
          value={simProtocol || undefined}
          onChange={v => setSimProtocol(v ?? '')}
          options={[
            { value: 'tls', label: 'TLS' },
            { value: 'http', label: 'HTTP' },
            { value: 'quic', label: 'QUIC' },
            { value: 'dns', label: 'DNS' },
            { value: 'bittorrent', label: 'BitTorrent' },
          ]}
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
          disabled={!simTarget.trim() && simPort <= 0 && !simAuthUser.trim() && !simInbound && !simProtocol}
          onClick={() => simulateMutation.mutate()}
        >
          模拟命中
        </AntButton>
      </div>
      {simResult && (
        <div className="rounded-md border bg-background p-3 space-y-2 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <Tag color={simResult.action === 'reject' ? 'error' : simResult.outbound === 'direct' ? 'success' : 'blue'} className="m-0">
              {simResult.action === 'reject'
                ? (simResult.audit_blocked ? '全局审计封禁 (reject)' : '拦截 (reject)')
                : `出站 → ${simResult.outbound || simResult.final_outbound}${simResult.outbound_type ? ` (${simResult.outbound_type})` : ''}`}
            </Tag>
            {simResult.matched && simResult.rule_index > 0 ? (
              <span className="font-medium">命中规则 #{simResult.rule_index}</span>
            ) : (
              <span className="text-muted-foreground">走默认出口 final={simResult.final_outbound}</span>
            )}
            <span className="text-muted-foreground">· {simResult.reason}</span>
            {simResult.ip_geo && lastQueriedTarget && <IPGeoBadge ip={lastQueriedTarget} geo={simResult.ip_geo} />}
          </div>
          {simResult.warnings.length > 0 && (
            <p className="text-xs text-amber-600 dark:text-amber-400">{simResult.warnings.join('；')}</p>
          )}
          {simResult.trace.length > 0 && (
            <details className="text-xs text-muted-foreground">
              <summary className="cursor-pointer hover:text-foreground">展开逐条匹配过程（共检查 {simResult.trace.length} 条规则）</summary>
              <ul className="mt-1.5 space-y-0.5 pl-2 font-mono">
                {simResult.trace.map(step => (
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
