import { controlState } from '@/lib/node-view'
import { Link } from '@tanstack/react-router'
import { Progress, Tag } from 'antd'
import { Server } from 'lucide-react'
import { NodeLatencySummaryBadge } from '@/components/business/latency-badge'
import { DataFreshness, StatusBadge } from '@/components/business/status'
import { accountingModeNames, formatBytes, formatRate } from '@/lib/format'
import type { Filters, Node } from '@/api/types'

export function NodeLink({ node, search }: { node: Node; search: Filters }) {
  return <Link to="/nodes/$nodeId" params={{ nodeId: node.id }} search={search} className="entity-link">
    <div className="entity-icon"><Server size={17} aria-hidden /></div>
    <div className="min-w-0">
      <strong className="wrap-anywhere">{node.name}</strong>
      <small><code>{node.id}</code> <span>· {node.location}</span></small>
    </div>
  </Link>
}

export function ProtocolSummary({ node }: { node: Node }) {
  const current = node.inbounds.filter(i => i.active)
  return node.quality.sampled_at ? <div className="space-y-1">
    <div className="flex flex-wrap gap-1">{[...new Set(current.map(i => i.protocol))].map(p => <Tag key={p} className="!m-0">{p.toUpperCase()}</Tag>)}</div>
    <p className="text-xs text-muted-foreground">{current.length} 个入口 · {node.outbounds.filter(o => o.active).length} 个出站</p>
  </div> : <span className="text-xs text-muted-foreground">等待容器快照同步</span>
}

export function LiveRateSummary({ node }: { node: Node }) {
  if (!node.live_fresh) return <span className="text-xs text-muted-foreground">暂无实时采样</span>
  return <div className="space-y-0.5 tabular-nums text-xs">
    {node.live_rate_valid === false ? <div>等待下一次速率采样</div> : <div className="flex flex-wrap gap-x-2">
      <span className="whitespace-nowrap">↓ <strong>{formatRate(node.download_bps)}</strong></span>
      <span className="whitespace-nowrap">↑ {formatRate(node.upload_bps)}</span>
    </div>}
    <div className="text-muted-foreground">{node.active_connections} 活跃连接</div>
  </div>
}

export function NodeStatusSummary({ node }: { node: Node }) {
  return <div className="space-y-1.5">
    <div className="flex flex-wrap items-center gap-1.5">
      <NodeStatusBadge node={node} />
      <NodeLatencySummaryBadge probe={node.endpoint_probe} />
    </div>
    <p className="text-xs text-muted-foreground">{controlState(node)}</p>
    <DataFreshness quality={node.quality} compact />
  </div>
}

export function NodeStatusBadge({ node }: { node: Node }) {
  if (!node.enabled) return <StatusBadge status="paused" />
  return <StatusBadge status={node.status === 'offline' && node.agent_state === 'unregistered' ? 'unregistered' : node.status} />
}

export function BillingBar({ node }: { node: Node }) {
  const b = node.billing
  if (b.state === 'unconfigured' || b.quota_bytes === '0') {
    return <span className="text-xs text-muted-foreground">未设月配额</span>
  }
  if (b.completeness === 'unavailable') return <div className="space-y-1"><span className="text-xs text-muted-foreground">用量未知 · 本周期暂无记录</span>{b.auto_drained && <span className="protocol-tag text-destructive border-destructive/30 ml-1">已自动熔断</span>}</div>
  const partial = b.completeness === 'partial'
  const barWidth = Math.min(100, Math.max(0, b.used_percent))
  const tone = b.state === 'exceeded' ? 'var(--destructive)' : b.state === 'warning' ? 'var(--warning)' : 'var(--primary)'
  const tzNote = b.cycle_timezone && b.cycle_timezone !== 'Asia/Singapore' ? ` · ${b.cycle_timezone}` : ''
  return <div className="min-w-36">
    <div className="flex items-center justify-between gap-2 text-xs tabular-nums">
      <span>{partial && '至少 '}{formatBytes(b.used_bytes)} / {formatBytes(b.quota_bytes)}</span>
      <strong className={b.state === 'exceeded' ? 'text-destructive' : b.state === 'warning' ? 'text-warning' : ''}>{partial && '≥ '}{b.used_percent.toFixed(1)}%</strong>
    </div>
    <Progress percent={barWidth} size={['100%', 5]} showInfo={false} strokeColor={tone} railColor="var(--muted)" aria-label="账期流量使用比例" />
    <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
      <span>{partial && '记录不完整 · '}每月 {b.reset_day} 日重置 · {accountingModeNames[b.accounting_mode]}{tzNote}</span>
      {b.source === 'host_interface' && <span className="protocol-tag">网卡口径</span>}
      {b.auto_drained && <span className="protocol-tag text-destructive border-destructive/30">已自动熔断</span>}
    </div>
    {(BigInt(b.boundary_upload_bytes ?? '0') > 0n || BigInt(b.boundary_download_bytes ?? '0') > 0n) && <p className="text-xs text-muted-foreground">跨账期归属待定，上传最多 {formatBytes(b.boundary_upload_bytes ?? '0')}，下载最多 {formatBytes(b.boundary_download_bytes ?? '0')}。配额提醒按已确认用量计算。</p>}
  </div>
}
