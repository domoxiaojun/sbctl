import { useEffect } from 'react'
import { Link } from '@tanstack/react-router'
import { Button as AntButton, Drawer, Tag } from 'antd'
import {
  ArrowDownLeft, ArrowLeftRight, ArrowRight, ArrowUpRight,
  ChevronLeft, ChevronRight, Clock, Copy, Filter, Globe, Info, MapPin, Network, Route, Server, ShieldBan, User,
} from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { copyText, exactBytes, formatBytes, formatRate, formatTime } from '@/shared/lib/format'
import type { TrafficFilters } from '@/shared/lib/traffic'
import { formatDuration, resolveUserDisplay, sharePercent, TRAFFIC_DIRECTION_HINT } from '@/shared/lib/connection-analysis'
import { explainBlockedConnection } from '@/shared/lib/block-reason'
import { formatGeoLocation, formatGeoNetwork, formatGeoSource, normalizeIpLiteral, portServiceInfo } from '@/shared/lib/ip-geo'
import { identifyService, serviceToneClass } from '@/shared/lib/service-intel'
import { toast } from '@/shared/lib/toast'
import { IPGeoBadge } from '@/shared/ui/ip-geo-badge'
import { QuickBlockTrigger } from './traffic-quick-block'
import { useIsMobile } from '@/shared/hooks/use-mobile'

const domainSources: Record<string, string> = {
  requested: '请求域名',
  routed: '路由域名',
  metadata: '连接元数据',
}

function durationSeconds(startedAt?: string, closedAt?: string): number {
  if (!startedAt || !closedAt) return 0
  const ms = Date.parse(closedAt) - Date.parse(startedAt)
  return Number.isFinite(ms) && ms > 0 ? ms / 1000 : 0
}

function CopyMiniButton({ value, label }: { value: string; label: string }) {
  return (
    <button
      type="button"
      title={`复制${label}`}
      aria-label={`复制${label}`}
      onClick={() => {
        void copyText(value).then(ok => {
          if (ok) toast.success(`已复制${label}`)
          else toast.warning('复制失败')
        })
      }}
      className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
    >
      <Copy size={12} />
    </button>
  )
}

function FilterChipButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="inline-flex items-center gap-1 rounded-full border border-primary/30 bg-primary/8 px-2 py-0.5 text-[11px] font-medium text-primary transition-colors hover:border-primary/60 hover:bg-primary/15"
    >
      <Filter size={10} />
      {label}
    </button>
  )
}

function GeoDetailBlock({ label, geo, ip }: { label: string; geo?: Schema['IPGeolocation']; ip?: string }) {
  if (!geo) {
    return ip ? <IPGeoBadge ip={ip} label={label} /> : <span className="text-xs text-muted-foreground">未记录归属地</span>
  }
  const location = formatGeoLocation(geo)
  const network = formatGeoNetwork(geo, false)
  const source = formatGeoSource(geo)
  return (
    <div className="space-y-0.5 text-xs">
      <div className="flex flex-wrap items-center gap-1.5 text-foreground">
        <MapPin size={12} className="shrink-0 text-primary" aria-hidden />
        <span>{location}</span>
      </div>
      {network && <div className="pl-4 text-[11px] text-muted-foreground">{network}</div>}
      {source && <div className="pl-4 text-[11px] text-muted-foreground/85">{source}</div>}
    </div>
  )
}

export function ConnectionDetailDrawer({
  row,
  nodeNames,
  userNames,
  auditPolicy,
  index,
  total,
  onNavigate,
  onClose,
  onFilter,
  onInspectSourceIp,
}: {
  row: Schema['TrafficConnection'] | null
  nodeNames: Map<string, string>
  userNames?: ReadonlyMap<string, string>
  auditPolicy?: Schema['TrafficAuditPolicy']
  index: number
  total: number
  onNavigate: (nextIndex: number) => void
  onClose: () => void
  onFilter: (patch: TrafficFilters) => void
  onInspectSourceIp?: (ip: string) => void
}) {
  const isMobile = useIsMobile()
  useEffect(() => {
    if (!row) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return
      if (e.key === 'ArrowUp' && index > 0) {
        e.preventDefault()
        onNavigate(index - 1)
      } else if (e.key === 'ArrowDown' && index < total - 1) {
        e.preventDefault()
        onNavigate(index + 1)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [row, index, total, onNavigate])

  if (!row) {
    return <Drawer open={false} onClose={onClose} title="连接详情" />
  }

  const nodeName = nodeNames.get(row.node_id) ?? row.node_id
  const userDisplay = resolveUserDisplay(row.user_id, row.user_name, userNames)
  const isManagedUser = Boolean(row.user_id && (row.user_name || userNames?.has(row.user_id) || row.user_id.startsWith('usr_')))
  const srcIp = row.source_ip || normalizeIpLiteral(row.source)
  const dstIp = row.destination_ip || normalizeIpLiteral(row.destination)
  const svc = portServiceInfo(row.destination_port)
  const appMatch = identifyService({ domain: row.domain, ip: dstIp, geo: row.destination_geo })
  const duration = formatDuration(row.started_at, row.closed_at)
  const durSec = durationSeconds(row.started_at, row.closed_at)
  const blockReason = explainBlockedConnection(row, auditPolicy)
  const blocked = blockReason.blocked
  const isL4Forward = (row.inbound_type || '').toLowerCase() === 'direct'

  const upBig = BigInt(row.upload_bytes || '0')
  const downBig = BigInt(row.download_bytes || '0')
  const totalBig = upBig + downBig
  const upPct = sharePercent(upBig, totalBig)
  const downPct = totalBig > 0n ? Math.max(0, Number((100 - upPct).toFixed(1))) : 0
  const avgBps = durSec >= 1 ? Math.round(Number(totalBig) / durSec) : 0

  const applyFilter = (patch: TrafficFilters) => {
    onFilter(patch)
    onClose()
  }

  const titleText = row.domain || dstIp || '未记录目标'

  return (
    <Drawer
      open={Boolean(row)}
      onClose={onClose}
      size={isMobile ? '100%' : 540}
      styles={{ body: { padding: isMobile ? '14px 14px max(24px, env(safe-area-inset-bottom))' : '18px 20px 24px' } }}
      title={
        <div className="min-w-0 space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="truncate font-semibold text-foreground" title={titleText}>{titleText}</span>
            {appMatch && (
              <span className={`inline-flex shrink-0 items-center rounded-full border px-2 py-0.5 text-[10.5px] font-medium ${serviceToneClass(appMatch.tone)}`}>
                {appMatch.name}
              </span>
            )}
            {row.destination_port && (
              <Tag className="!m-0 font-mono text-[11px] tabular-nums">:{row.destination_port}</Tag>
            )}
            {svc && <Tag color={svc.sensitive ? 'error' : 'blue'} className="!m-0 text-[11px]">{svc.name}</Tag>}
            {isL4Forward && <Tag color="orange" className="!m-0 text-[11px]">L4 转发</Tag>}
            {blocked && <Tag color="error" className="!m-0 text-[11px]">已拦截</Tag>}
          </div>
          <div className="text-[11px] font-normal text-muted-foreground tabular-nums">
            {`连接详情 · 第 ${index + 1} / ${total} 条（支持 ↑ / ↓ 切换）`}
          </div>
        </div>
      }
      extra={
        <div className="flex items-center gap-1.5">
          {!blocked && (
            <QuickBlockTrigger
              domain={row.domain}
              destinationIp={dstIp}
              destinationPort={row.destination_port}
              nodeId={row.node_id}
            />
          )}
          <AntButton
            size="small"
            aria-label="上一条连接"
            disabled={index <= 0}
            icon={<ChevronLeft size={14} />}
            onClick={() => onNavigate(index - 1)}
          />
          <AntButton
            size="small"
            aria-label="下一条连接"
            disabled={index >= total - 1}
            icon={<ChevronRight size={14} />}
            onClick={() => onNavigate(index + 1)}
          />
        </div>
      }
    >
      <div className="space-y-4">
        {/* Card 0: 拦截原因诊断卡（仅对已拦截连接置顶高亮显示） */}
        {blocked && (
          <section
            className="rounded-2xl border border-destructive/40 bg-destructive/[0.07] p-4 space-y-2.5"
            aria-label="拦截原因诊断"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="flex items-center gap-1.5 text-xs font-semibold text-destructive">
                <ShieldBan size={14} className="shrink-0" />
                <span>拦截原因诊断</span>
              </h3>
              <Tag color="error" className="!m-0 text-[11px]">{blockReason.categoryLabel}</Tag>
            </div>
            <p className="text-sm font-semibold leading-snug text-foreground">
              {blockReason.summary}
            </p>
            {blockReason.auditPolicyMatched && (
              <div className="rounded-lg border border-destructive/25 bg-card/75 px-2.5 py-1.5 text-xs text-foreground">
                <span className="font-medium text-destructive">匹配策略：</span>
                <span>{blockReason.auditPolicyMatched}</span>
              </div>
            )}
            {blockReason.tags.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5">
                {blockReason.tags.map((tag, i) => (
                  <span
                    key={`${tag}-${i}`}
                    className="inline-flex items-center rounded-md border border-destructive/25 bg-card/80 px-2 py-0.5 text-[11px] font-medium text-foreground"
                  >
                    {tag}
                  </span>
                ))}
              </div>
            )}
            {blockReason.rawRule ? (
              <div className="space-y-1.5 pt-0.5">
                <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
                  <span>完整命中规则表达式</span>
                  <div className="flex items-center gap-1.5">
                    <FilterChipButton label="按此规则筛选" onClick={() => applyFilter({ conn_rule: blockReason.rawRule })} />
                    <CopyMiniButton value={blockReason.rawRule} label="命中规则" />
                  </div>
                </div>
                <pre className="m-0 max-h-36 overflow-y-auto whitespace-pre-wrap break-all rounded-xl border border-border/70 bg-card/90 px-3 py-2 font-mono text-[11px] leading-relaxed text-foreground">
                  {blockReason.rawRule}
                </pre>
              </div>
            ) : blockReason.hint ? (
              <p className="text-xs leading-relaxed text-muted-foreground">
                {blockReason.hint}
              </p>
            ) : null}
          </section>
        )}

        {/* Card 1: 双向流量统计 */}
        <section className="rounded-2xl border border-border/75 bg-muted/25 p-4 space-y-3" aria-label="连接流量统计">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <div>
              <div className="inline-flex items-center gap-1 text-xs text-muted-foreground" title={TRAFFIC_DIRECTION_HINT}>
                <span>合计传输流量</span>
                <Info size={11} className="opacity-70" aria-hidden />
              </div>
              <div className="mt-0.5 text-2xl font-semibold tracking-tight tabular-nums text-foreground" title={exactBytes(totalBig.toString())}>
                {formatBytes(totalBig.toString())}
              </div>
            </div>
            {avgBps > 0 && (
              <div className="rounded-full border border-border/70 bg-card/70 px-2.5 py-1 text-xs text-muted-foreground tabular-nums">
                平均速率 <strong className="text-foreground">{formatRate(avgBps)}</strong>
              </div>
            )}
          </div>
          <div className="flex h-1.5 w-full overflow-hidden rounded-full bg-muted" aria-hidden="true">
            <div style={{ width: `${downPct}%`, background: 'var(--chart-1)' }} />
            <div style={{ width: `${upPct}%`, background: 'var(--chart-2)' }} />
          </div>
          <div className="grid grid-cols-2 gap-3 pt-0.5 text-xs tabular-nums">
            <div className="rounded-xl border border-border/60 bg-card/65 px-3 py-2" title={TRAFFIC_DIRECTION_HINT}>
              <div className="flex items-center gap-1 text-muted-foreground">
                <ArrowDownLeft size={13} className="text-[var(--chart-1)]" />
                下载 ({downPct}%)
              </div>
              <div className="mt-1 text-sm font-semibold text-foreground" title={exactBytes(row.download_bytes)}>
                {formatBytes(row.download_bytes)}
              </div>
            </div>
            <div className="rounded-xl border border-border/60 bg-card/65 px-3 py-2" title={TRAFFIC_DIRECTION_HINT}>
              <div className="flex items-center gap-1 text-muted-foreground">
                <ArrowUpRight size={13} className="text-[var(--chart-2)]" />
                上传 ({upPct}%)
              </div>
              <div className="mt-1 text-sm font-semibold text-foreground" title={exactBytes(row.upload_bytes)}>
                {formatBytes(row.upload_bytes)}
              </div>
            </div>
          </div>
          <div className="text-[11px] text-muted-foreground/85">{TRAFFIC_DIRECTION_HINT}</div>
        </section>

        {/* Card 2: 时间线与标识 */}
        <section className="rounded-2xl border border-border/75 bg-card/70 p-4 space-y-2.5" aria-label="连接时间线">
          <div className="flex items-center justify-between gap-2">
            <h3 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
              <Clock size={14} className="text-primary" />
              时间线与标识
            </h3>
            {duration && <Tag color="processing" className="!m-0 text-[11px] tabular-nums">持续 {duration}</Tag>}
          </div>
          <div className="grid gap-2 sm:grid-cols-2 text-xs">
            <div className="rounded-xl bg-muted/30 px-3 py-2">
              <div className="text-[11px] text-muted-foreground">建立时间</div>
              <div className="mt-0.5 font-mono font-medium tabular-nums text-foreground">{formatTime(row.started_at, true)}</div>
            </div>
            <div className="rounded-xl bg-muted/30 px-3 py-2">
              <div className="text-[11px] text-muted-foreground">结束时间</div>
              <div className="mt-0.5 font-mono font-medium tabular-nums text-foreground">{row.closed_at ? formatTime(row.closed_at, true) : '—'}</div>
            </div>
          </div>
          <div className="flex items-center justify-between gap-2 rounded-xl bg-muted/25 px-3 py-1.5 text-xs">
            <span className="text-muted-foreground shrink-0">连接 ID</span>
            <div className="flex min-w-0 items-center gap-1">
              <code className="truncate font-mono text-[11px] text-foreground">{row.connection_id}</code>
              <CopyMiniButton value={row.connection_id} label="连接 ID" />
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl bg-muted/25 px-3 py-1.5 text-xs">
            <span className="inline-flex shrink-0 items-center gap-1 text-muted-foreground">
              <User size={12} className="text-primary" aria-hidden />
              归属用户
            </span>
            {row.user_id ? (
              <div className="flex min-w-0 flex-wrap items-center justify-end gap-1.5">
                <span className="truncate font-medium text-foreground">{userDisplay}</span>
                {userDisplay !== row.user_id && (
                  <code className="truncate font-mono text-[11px] text-muted-foreground">{row.user_id}</code>
                )}
                <FilterChipButton label="筛选用户" onClick={() => applyFilter({ user_id: row.user_id })} />
                {isManagedUser && (
                  <Link
                    to="/users/$userId"
                    params={{ userId: row.user_id }}
                    search={{}}
                    onClick={onClose}
                    className="inline-flex items-center gap-0.5 text-[11px] font-medium text-primary hover:underline"
                  >
                    <span>详情</span>
                    <ArrowUpRight size={11} />
                  </Link>
                )}
              </div>
            ) : (
              <span className="text-[11px] text-muted-foreground">
                {isL4Forward ? '未归属（端口转发不携带用户凭据）' : '未归属（匿名、共享密码或节点未上报用户）'}
              </span>
            )}
          </div>
        </section>

        {/* Card 3: 通信端点与归属地（来源 -> 目标） */}
        <section className="rounded-2xl border border-border/75 bg-card/70 p-4 space-y-3" aria-label="来源与目标端点">
          <h3 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
            <ArrowLeftRight size={14} className="text-primary" />
            通信端点与归属地
          </h3>

          <div className="rounded-xl border border-border/60 bg-muted/20 p-3 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[11px] font-medium uppercase tracking-wide text-muted-foreground">来源端 (Client)</span>
              <div className="flex flex-wrap items-center gap-1.5">
                {srcIp && onInspectSourceIp && (
                  <FilterChipButton
                    label="360° 画像"
                    onClick={() => {
                      onClose()
                      onInspectSourceIp(srcIp)
                    }}
                  />
                )}
                {srcIp && <FilterChipButton label="筛选此来源" onClick={() => applyFilter({ conn_source_ip: srcIp })} />}
              </div>
            </div>
            <div className="flex items-center justify-between gap-2">
              <code className="break-all font-mono text-sm font-semibold text-foreground">{srcIp || '未记录'}</code>
              {srcIp && <CopyMiniButton value={srcIp} label="来源 IP" />}
            </div>
            {row.source && row.source !== srcIp && (
              <div className="text-[11px] text-muted-foreground break-all">原始来源：<code className="font-mono">{row.source}</code></div>
            )}
            <GeoDetailBlock label="来源 IP" geo={row.source_geo} ip={srcIp} />
          </div>

          <div className="rounded-xl border border-border/60 bg-muted/20 p-3 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted-foreground">
                <Globe size={12} className="text-primary" />
                目标端 (Target)
                {row.domain_source && (
                  <Tag className="!m-0 text-[10px] leading-4">{domainSources[row.domain_source] ?? row.domain_source}</Tag>
                )}
              </span>
              <div className="flex flex-wrap items-center gap-1">
                {row.domain && <FilterChipButton label="筛选域名" onClick={() => applyFilter({ conn_domain: row.domain })} />}
                {dstIp && <FilterChipButton label="筛选目标 IP" onClick={() => applyFilter({ conn_ip: dstIp })} />}
                {row.destination_port && (
                  <FilterChipButton label={`端口 ${row.destination_port}`} onClick={() => applyFilter({ conn_port: String(row.destination_port) })} />
                )}
              </div>
            </div>
            {row.domain && (
              <div className="flex items-center justify-between gap-2">
                <span className="break-all text-sm font-semibold text-foreground">{row.domain}</span>
                <CopyMiniButton value={row.domain} label="目标域名" />
              </div>
            )}
            {dstIp && (
              <div className="flex items-center justify-between gap-2 text-xs">
                <span className="text-muted-foreground">
                  解析 IP：<code className="font-mono text-foreground">{dstIp}{row.destination_port ? `:${row.destination_port}` : ''}</code>
                </span>
                <CopyMiniButton value={dstIp} label="目标 IP" />
              </div>
            )}
            {row.requested_destination && row.requested_destination !== row.domain && (
              <div className="text-[11px] text-muted-foreground break-all">原始请求：<code className="font-mono">{row.requested_destination}</code></div>
            )}
            {row.destination && row.destination !== row.requested_destination && (
              <div className="text-[11px] text-muted-foreground break-all">路由目标：<code className="font-mono">{row.destination}</code></div>
            )}
            <GeoDetailBlock label="目标 IP" geo={row.destination_geo} ip={dstIp} />
          </div>
        </section>

        {/* Card 4: 路由与代理链路 */}
        <section className="rounded-2xl border border-border/75 bg-card/70 p-4 space-y-3" aria-label="节点与路由链路">
          <h3 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
            <Route size={14} className="text-primary" />
            节点与路由链路
          </h3>

          <div className="flex flex-wrap items-center gap-1.5 rounded-xl bg-muted/30 px-3 py-2.5 text-xs">
            <span className="inline-flex items-center gap-1 rounded-md border bg-card px-2 py-0.5 font-medium text-foreground">
              <Server size={11} className="text-primary" />
              {nodeName}
            </span>
            {row.inbound && (
              <>
                <ArrowRight size={12} className="text-muted-foreground" />
                <span className="rounded-md border bg-card px-2 py-0.5 font-mono text-[11px] text-foreground">{row.inbound}</span>
              </>
            )}
            {(row.chain.length > 0 ? row.chain : (row.outbound ? [row.outbound] : [])).map((hop, idx) => (
              <span key={`${hop}-${idx}`} className="inline-flex items-center gap-1.5">
                <ArrowRight size={12} className="text-muted-foreground" />
                <span className={`rounded-md border px-2 py-0.5 font-mono text-[11px] ${blocked ? 'border-destructive/40 bg-destructive/10 text-destructive' : 'border-primary/30 bg-primary/10 text-primary'}`}>
                  {hop}
                </span>
              </span>
            ))}
          </div>

          <div className="grid gap-2 sm:grid-cols-2 text-xs">
            <div className="flex items-center justify-between gap-2 rounded-xl bg-muted/25 px-3 py-2">
              <div>
                <div className="text-[11px] text-muted-foreground">节点</div>
                <div className="mt-0.5 font-medium text-foreground">{nodeName}</div>
              </div>
              <FilterChipButton label="筛选" onClick={() => applyFilter({ node: row.node_id })} />
            </div>
            <div className="flex items-center justify-between gap-2 rounded-xl bg-muted/25 px-3 py-2">
              <div className="min-w-0">
                <div className="text-[11px] text-muted-foreground">入站 / 协议</div>
                <div className="mt-0.5 truncate font-medium text-foreground">
                  {row.inbound || '—'}
                  {row.inbound_type && <span className="ml-1 font-mono text-[11px] uppercase text-muted-foreground">· {row.inbound_type}</span>}
                </div>
              </div>
              {row.inbound && <FilterChipButton label="筛选" onClick={() => applyFilter({ conn_inbound: row.inbound })} />}
            </div>
            <div className="flex items-center justify-between gap-2 rounded-xl bg-muted/25 px-3 py-2">
              <div className="min-w-0">
                <div className="text-[11px] text-muted-foreground">出站 / 传输层</div>
                <div className="mt-0.5 truncate font-medium text-foreground">
                  {row.outbound || '—'}
                  {row.network && <span className="ml-1 font-mono text-[11px] uppercase text-muted-foreground">· {row.network}</span>}
                </div>
              </div>
              {row.outbound && <FilterChipButton label="筛选" onClick={() => applyFilter({ outbound: row.outbound })} />}
            </div>
            <div className="sm:col-span-2 rounded-xl bg-muted/25 px-3 py-2 space-y-1">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[11px] text-muted-foreground">命中规则</span>
                {row.rule && (
                  <div className="flex items-center gap-1">
                    <FilterChipButton label="筛选此规则" onClick={() => applyFilter({ conn_rule: row.rule })} />
                    <CopyMiniButton value={row.rule} label="命中规则" />
                  </div>
                )}
              </div>
              <div className="break-all font-mono text-[11px] font-medium leading-relaxed text-foreground">
                {row.rule || (blocked ? blockReason.summary : '未记录（走默认路由）')}
              </div>
            </div>
          </div>

          {isL4Forward && (
            <div className="flex items-start gap-2 rounded-xl border border-warning/35 bg-warning/10 px-3 py-2 text-xs text-warning">
              <Network size={14} className="mt-0.5 shrink-0" />
              <span>L4 端口转发（direct 入站）无法解密隧道内部载荷，此处仅可见下一跳或落地服务器地址。</span>
            </div>
          )}
        </section>
      </div>
    </Drawer>
  )
}
