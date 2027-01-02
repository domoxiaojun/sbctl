import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Button as AntButton, Descriptions, Divider, Drawer, Progress, Space, Statistic, Tag } from 'antd'
import { ArrowRight, ArrowUpRight, Copy, Eye, Settings2, Wrench } from '@/shared/ui/icons'
import type { Filters, Node } from '@/api/types'
import { IPGeoBadge } from '@/shared/ui/ip-geo-badge'
import { StatusBadge } from '@/shared/ui/status'
import { accountingModeNames, copyText, formatBytes, formatRate, formatTime } from '@/shared/lib/format'
import { compareProtocolInbounds } from '@/shared/lib/protocol-sort'
import { toast } from '@/shared/lib/toast'
import { useIsMobile } from '@/shared/hooks/use-mobile'

const addressModeLabels: Record<string, string> = {
  dual_stack: '双栈主域名',
  split_v4_v6: 'IPv4 / IPv6 拆条',
  ipv4_only: '仅 IPv4',
  ipv6_only: '仅 IPv6',
}

export function NodeQuickDrawerButton({ node, listSearch }: { node: Node; listSearch: Filters }) {
  const [open, setOpen] = useState(false)
  const isMobile = useIsMobile()
  const activeInbounds = node.inbounds
    .filter(i => i.active)
    .sort((a, b) => compareProtocolInbounds({ tag: a.tag, protocol: a.protocol, port: a.port, enabled: true }, { tag: b.tag, protocol: b.protocol, port: b.port, enabled: true }))
  const billing = node.billing
  const hasBilling = billing.state !== 'unconfigured' && billing.quota_bytes !== '0'
  const billingPct = Math.min(100, Math.max(0, billing.used_percent))
  const statusKey = !node.enabled ? 'paused' : (node.status === 'offline' && node.agent_state === 'unregistered' ? 'unregistered' : node.status)

  return <>
    <AntButton size="small" icon={<Eye size={13} />} aria-label={`快速预览节点：${node.name}`} onClick={() => setOpen(true)}>
      预览
    </AntButton>
    <Drawer
      open={open}
      onClose={() => setOpen(false)}
      size={isMobile ? '100%' : 560}
      destroyOnHidden
      title={<div className="flex flex-wrap items-center gap-2 pr-4">
        <span className="truncate font-semibold">{node.name}</span>
        <StatusBadge status={statusKey} />
      </div>}
      extra={<Link to="/nodes/$nodeId" params={{ nodeId: node.id }} search={listSearch} onClick={() => setOpen(false)} className="inline-flex items-center gap-1 text-sm font-medium text-primary hover:underline">
        节点工作区 <ArrowRight size={13} />
      </Link>}
    >
      <div className="space-y-5">
        <div className="grid grid-cols-3 gap-2 sm:gap-2.5">
          <div className="rounded-lg border bg-muted/20 p-2.5 sm:p-3">
            <Statistic title="实时下载" value={node.live_fresh && node.live_rate_valid !== false ? formatRate(node.download_bps) : '—'} styles={{ content: { fontSize: isMobile ? 13 : 16, fontWeight: 650 } }} />
          </div>
          <div className="rounded-lg border bg-muted/20 p-2.5 sm:p-3">
            <Statistic title="实时上传" value={node.live_fresh && node.live_rate_valid !== false ? formatRate(node.upload_bps) : '—'} styles={{ content: { fontSize: isMobile ? 13 : 16, fontWeight: 650 } }} />
          </div>
          <div className="rounded-lg border bg-muted/20 p-2.5 sm:p-3">
            <Statistic title="活跃连接" value={node.live_fresh ? node.active_connections : '—'} styles={{ content: { fontSize: isMobile ? 13 : 16, fontWeight: 650 } }} />
          </div>
        </div>

        <Space wrap size={[8, 8]}>
          <Link to="/nodes/$nodeId" params={{ nodeId: node.id }} search={{ ...listSearch, node_view: 'config' }} onClick={() => setOpen(false)}>
            <AntButton size="small" type="primary" icon={<Settings2 size={13} />}>配置与协议</AntButton>
          </Link>
          <Link to="/nodes/$nodeId" params={{ nodeId: node.id }} search={{ ...listSearch, node_view: 'tasks' }} onClick={() => setOpen(false)}>
            <AntButton size="small" icon={<Wrench size={13} />}>管理任务</AntButton>
          </Link>
          <Link to="/usage" search={{ node: node.id, traffic_view: 'ledger' }} onClick={() => setOpen(false)}>
            <AntButton size="small" icon={<ArrowUpRight size={13} />}>节点流量</AntButton>
          </Link>
        </Space>

        {hasBilling && (
          <div className="rounded-lg border bg-muted/15 p-3.5 space-y-1.5">
            <div className="flex items-center justify-between text-xs">
              <span className="font-medium">月度流量配额（每月 {billing.reset_day} 日重置 · {accountingModeNames[billing.accounting_mode]}）</span>
              {billing.completeness !== 'unavailable' && (
                <strong className={`tabular-nums ${billing.state === 'exceeded' ? 'text-destructive' : billing.state === 'warning' ? 'text-warning' : ''}`}>
                  {billing.used_percent.toFixed(1)}%
                </strong>
              )}
            </div>
            {billing.completeness === 'unavailable' ? (
              <div className="text-xs text-muted-foreground">
                用量未知（本周期暂无采样记录）
                {billing.auto_drained && <Tag color="error" className="!ml-2 !m-0">已自动熔断</Tag>}
              </div>
            ) : (
              <>
                <Progress
                  percent={billingPct}
                  size="small"
                  showInfo={false}
                  strokeColor={billing.state === 'exceeded' ? 'var(--destructive)' : billing.state === 'warning' ? 'var(--warning)' : 'var(--primary)'}
                />
                <div className="text-xs text-muted-foreground tabular-nums">
                  已用 {billing.completeness === 'partial' ? '≥' : ''}{formatBytes(billing.used_bytes)} / {formatBytes(billing.quota_bytes)}
                  {billing.auto_drained && <Tag color="error" className="!ml-2 !m-0">已自动熔断</Tag>}
                </div>
              </>
            )}
          </div>
        )}

        <Descriptions column={1} size="small" bordered>
          <Descriptions.Item label="节点 ID">
            <Space size={6}>
              <code className="break-all text-xs">{node.id}</code>
              <AntButton size="small" type="text" icon={<Copy size={12} />} aria-label="复制节点 ID" onClick={() => {
                void copyText(node.id).then(ok => { if (ok) toast.success('已复制节点 ID') })
              }} />
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label="位置 / 地区">{node.location} ({node.region})</Descriptions.Item>
          <Descriptions.Item label="管理 IP">
            <span className="inline-flex flex-wrap items-center gap-1.5">
              <code className="text-xs break-all">{node.management_address}</code>
              <IPGeoBadge ip={node.management_address} geo={node.management_geo} label="管理 IP" />
            </span>
          </Descriptions.Item>
          <Descriptions.Item label="公网主域名"><code>{node.public_host || '未设置'}</code></Descriptions.Item>
          {(node.public_ipv4 || node.public_ipv6) && (
            <Descriptions.Item label="独立 IPv4 / IPv6">
              <Space orientation="vertical" size={4}>
                {node.public_ipv4 && <span className="inline-flex flex-wrap items-center gap-1.5"><code className="text-xs">IPv4: {node.public_ipv4}</code><IPGeoBadge ip={node.public_ipv4} geo={node.public_ipv4_geo} label="IPv4" /></span>}
                {node.public_ipv6 && <span className="inline-flex flex-wrap items-center gap-1.5"><code className="text-xs">IPv6: {node.public_ipv6}</code><IPGeoBadge ip={node.public_ipv6} geo={node.public_ipv6_geo} label="IPv6" /></span>}
              </Space>
            </Descriptions.Item>
          )}
          <Descriptions.Item label="订阅地址模式">
            <Tag color="blue" className="!m-0">{addressModeLabels[node.subscription_address_mode ?? 'dual_stack'] ?? node.subscription_address_mode}</Tag>
          </Descriptions.Item>
          <Descriptions.Item label="连接状态">
            {node.agent_state === 'online' ? '在线' : node.agent_state === 'offline' ? '失联' : '未登记'}
            {node.agent_version && ` · v${node.agent_version}`}
            {node.agent_last_seen && <span className="ml-1.5 text-xs text-muted-foreground">({formatTime(node.agent_last_seen)})</span>}
          </Descriptions.Item>
          <Descriptions.Item label="授权用户">{node.users_count} 位</Descriptions.Item>
        </Descriptions>

        <Divider className="!my-2" />

        <div>
          <div className="mb-2 text-xs font-medium text-muted-foreground">活跃协议入口（{activeInbounds.length}）</div>
          {activeInbounds.length > 0 ? (
            <ul className="divide-y rounded-lg border">
              {activeInbounds.map(inb => (
                <li key={`${inb.tag}-${inb.port}`} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                  <Space size={6}>
                    <Tag color="geekblue" className="!m-0">{inb.protocol.toUpperCase()}</Tag>
                    <strong className="font-medium">{inb.tag}</strong>
                    {inb.port > 0 && <code className="text-muted-foreground">:{inb.port}</code>}
                  </Space>
                  <span className="tabular-nums text-muted-foreground">↑ {formatBytes(inb.upload_bytes)} · ↓ {formatBytes(inb.download_bytes)}</span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-xs text-muted-foreground">暂无活跃入站快照。</p>
          )}
        </div>
      </div>
    </Drawer>
  </>
}
