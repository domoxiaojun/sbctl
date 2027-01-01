import { useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Drawer, Tag } from 'antd'
import {
  Activity, ArrowDownLeft, ArrowUpRight, Copy, Filter, Globe, Laptop,
  MapPin, Server, ShieldAlert, Sparkles,
} from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { copyText, extractDateTimeParts, formatAxisTime, formatBytes, formatSliceRange, totalBytes } from '@/lib/format'
import { formatGeoLocation, formatGeoNetwork, formatGeoSource } from '@/lib/ip-geo'
import { identifyService, serviceToneClass, type ServiceMatch } from '@/lib/service-intel'
import { sharePercent } from '@/lib/connection-analysis'
import { useTimezone } from '@/lib/timezone'
import { toast } from '@/lib/toast'
import type { TrafficFilters } from '@/lib/traffic'
import type { UserRef } from './traffic-context'
import { DataState } from './common'
import { useIsMobile } from '@/hooks/use-mobile'

export function ClientIPProfileDrawer({
  ip,
  node,
  userId,
  users = [],
  from,
  to,
  fromTs,
  toTs,
  nodeNames,
  onClose,
  onFilter,
  onInspectConnection,
}: {
  ip: string | null
  node?: string
  userId?: string
  users?: UserRef[]
  from?: string
  to?: string
  fromTs?: string
  toTs?: string
  nodeNames: Map<string, string>
  onClose: () => void
  onFilter: (patch: TrafficFilters) => void
  onInspectConnection?: (row: Schema['TrafficConnection']) => void
}) {
  const isMobile = useIsMobile()
  const { timeZone, label: tzLabel } = useTimezone()
  const userNameMap = useMemo(() => new Map(users.map(u => [u.id, u.display_name || u.id])), [users])
  const query = useQuery({
    queryKey: ['client-ip-profile', ip, node ?? '', userId ?? '', from ?? '', to ?? '', fromTs ?? '', toTs ?? ''],
    queryFn: ({ signal }) =>
      api.trafficConnections(
        {
          source_ip: ip!,
          node: node || undefined,
          user_id: userId || undefined,
          from,
          to,
          from_ts: fromTs,
          to_ts: toTs,
          summary_by: 'domains,nodes',
          rank_by: 'bytes',
          trend_by: 'hour',
          sort: 'bytes',
          order: 'desc',
          page: 1,
          page_size: 20,
          match: 'exact',
        },
        signal,
      ),
    enabled: Boolean(ip),
    staleTime: 25_000,
  })

  const report = query.data

  const profile = useMemo(() => {
    if (!report) return null
    const items = report.items ?? []
    const geo = report.summary.source_ips?.find(r => r.name === ip)?.geo ?? items.find(i => i.source_geo)?.source_geo
    const up = BigInt(report.upload_bytes || '0')
    const down = BigInt(report.download_bytes || '0')
    const tot = up + down
    const upPct = sharePercent(up, tot)
    const downPct = tot > 0n ? Math.max(0, Number((100 - upPct).toFixed(1))) : 0

    // Cluster top domains into human-readable apps.
    const appMap = new Map<string, { id: string; name: string; tone: ServiceMatch['tone']; bytes: bigint; conns: number }>()
    for (const d of report.summary.domains ?? []) {
      const b = BigInt(totalBytes(d))
      const svc = identifyService({ domain: d.name })
      const key = svc ? `svc:${svc.id}` : `dom:${d.name}`
      const name = svc ? svc.name : d.name
      const tone: ServiceMatch['tone'] = svc ? svc.tone : 'slate'
      const cur = appMap.get(key)
      if (cur) {
        cur.bytes += b
        cur.conns += d.connections
      } else {
        appMap.set(key, { id: key, name, tone, bytes: b, conns: d.connections })
      }
    }
    const apps = [...appMap.values()].sort((a, b) => (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : b.conns - a.conns)).slice(0, 6)

    // Build 24h rhythm vector from activity_heatmap using bigint arithmetic, converted into the active display timezone.
    const rhythm = Array.from({ length: 24 }, () => 0n)
    for (const cell of report.activity_heatmap ?? []) {
      if (cell.hour >= 0 && cell.hour < 24) {
        const hh = String(cell.hour).padStart(2, '0')
        const ms = Date.parse(`${cell.day}T${hh}:00:00+08:00`)
        const parts = Number.isFinite(ms) ? extractDateTimeParts(ms, timeZone) : null
        const targetHour = parts ? Number(parts.hour) : cell.hour
        if (targetHour >= 0 && targetHour < 24) {
          try {
            rhythm[targetHour] += BigInt(cell.bytes || '0')
          } catch {
            // ignore malformed bytes
          }
        }
      }
    }
    const rhythmMax = rhythm.reduce((m, v) => (v > m ? v : m), 0n)
    const topItems = items.slice(0, 10)

    const userIds = [...new Set(items.map(i => i.user_id).filter((u): u is string => Boolean(u)))]
    const nodeRows = (report.summary.nodes ?? []).slice(0, 6)
    const insights = report.audit_insights
    const anomalies = insights?.anomaly_connections
      ?? ((insights?.blocked_connections ?? 0) + (insights?.sensitive_port_connections ?? 0) + (insights?.upload_heavy_connections ?? 0))

    return { geo, up, down, tot, upPct, downPct, apps, rhythm, rhythmMax: rhythmMax > 0n ? rhythmMax : 1n, userIds, nodeRows, insights, anomalies, topItems }
  }, [report, ip, timeZone])

  const isV6 = Boolean(ip && ip.includes(':'))

  return (
    <Drawer
      open={Boolean(ip)}
      onClose={onClose}
      size={isMobile ? '100%' : 580}
      styles={{ body: { padding: isMobile ? '14px 14px max(24px, env(safe-area-inset-bottom))' : '16px 20px 24px' } }}
      title={
        <div className="min-w-0 space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <Laptop size={15} className="shrink-0 text-primary" />
            <code className="truncate font-mono text-sm font-semibold text-foreground">{ip ?? ''}</code>
            {ip && <Tag color={isV6 ? 'purple' : 'blue'} className="!m-0 text-[10.5px]">{isV6 ? 'IPv6' : 'IPv4'}</Tag>}
            {ip && (
              <button
                type="button"
                aria-label="复制来源 IP"
                onClick={() => {
                  void copyText(ip).then(ok => ok && toast.success('已复制来源 IP'))
                }}
                className="inline-flex h-6 w-6 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <Copy size={12} />
              </button>
            )}
          </div>
          <div className="text-[11px] font-normal text-muted-foreground">
            发起客户端 360° 行为档案 · {fromTs && toTs ? formatSliceRange(fromTs, toTs) : from && to ? `${from} ~ ${to}` : '最近 24 小时'}
            {node ? ` · ${node.split(',').map(id => nodeNames.get(id.trim()) ?? id.trim()).join('、')}` : ''}
          </div>
        </div>
      }
      extra={
        ip && (
          <AntButton
            size="small"
            type="primary"
            ghost
            icon={<Filter size={12} />}
            onClick={() => {
              onFilter({ conn_source_ip: ip })
              onClose()
            }}
          >
            筛选此 IP
          </AntButton>
        )
      }
    >
      {!ip ? null : query.isPending && !profile ? (
        <DataState loading />
      ) : query.isError && !profile ? (
        <DataState error={query.error} retry={() => { void query.refetch() }} />
      ) : profile ? (
        <div className="space-y-4">
          {/* Card 1: Geo & Network Identity */}
          <section className="rounded-2xl border border-border/75 bg-muted/25 p-4 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground">
                <MapPin size={13} className="text-primary" />
                地理归属与运营商画像
              </span>
              {profile.geo && (
                <span className="text-[11px] text-muted-foreground">{formatGeoSource(profile.geo)}</span>
              )}
            </div>
            {profile.geo ? (
              <div className="space-y-1 text-xs">
                <div className="text-sm font-semibold text-foreground">{formatGeoLocation(profile.geo)}</div>
                {formatGeoNetwork(profile.geo, false) && (
                  <div className="text-muted-foreground">{formatGeoNetwork(profile.geo, false)}</div>
                )}
              </div>
            ) : (
              <p className="text-xs text-muted-foreground">离线归属库未命中此 IP。</p>
            )}
            {profile.userIds.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 border-t border-border/50 pt-2 text-xs">
                <span className="text-muted-foreground">关联账号：</span>
                {profile.userIds.map(uid => (
                  <Tag key={uid} color="blue" className="!m-0 text-[11px]">
                    {userNameMap.get(uid) ?? uid}
                  </Tag>
                ))}
              </div>
            )}
          </section>

          {/* Card 2: Throughput + Anomaly Posture */}
          <section className="grid gap-3 sm:grid-cols-2">
            <div className="rounded-2xl border border-border/75 bg-card/70 p-3.5 space-y-2">
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span>累计流量</span>
                <span className="tabular-nums">{report?.total.toLocaleString()} 条连接</span>
              </div>
              <div className="text-xl font-semibold tracking-tight tabular-nums text-foreground">
                {formatBytes(profile.tot.toString())}
              </div>
              <div className="flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
                <span style={{ width: `${profile.downPct}%`, background: 'var(--chart-1)' }} />
                <span style={{ width: `${profile.upPct}%`, background: 'var(--chart-2)' }} />
              </div>
              <div className="flex items-center justify-between text-[11px] text-muted-foreground tabular-nums">
                <span className="inline-flex items-center gap-0.5"><ArrowDownLeft size={11} className="text-[var(--chart-1)]" />{formatBytes(profile.down.toString())}</span>
                <span className="inline-flex items-center gap-0.5"><ArrowUpRight size={11} className="text-[var(--chart-2)]" />{formatBytes(profile.up.toString())}</span>
              </div>
            </div>

            <div className={`rounded-2xl border p-3.5 space-y-2 ${profile.anomalies > 0 ? 'border-amber-500/40 bg-amber-500/[0.05]' : 'border-border/75 bg-card/70'}`}>
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1">
                  <ShieldAlert size={13} className={profile.anomalies > 0 ? 'text-amber-500' : 'text-emerald-500'} />
                  行为风险评估
                </span>
                <Tag color={profile.anomalies > 0 ? 'warning' : 'success'} className="!m-0 text-[10.5px]">
                  {profile.anomalies > 0 ? '需关注' : '正常'}
                </Tag>
              </div>
              <div className="grid grid-cols-3 gap-1.5 pt-1 text-center text-xs tabular-nums">
                <div className="rounded-lg bg-muted/40 px-2 py-1.5">
                  <div className="font-semibold text-foreground">{profile.insights?.blocked_connections ?? 0}</div>
                  <div className="text-[10px] text-muted-foreground">被拦截</div>
                </div>
                <div className="rounded-lg bg-muted/40 px-2 py-1.5">
                  <div className="font-semibold text-foreground">{profile.insights?.sensitive_port_connections ?? 0}</div>
                  <div className="text-[10px] text-muted-foreground">敏感端口</div>
                </div>
                <div className="rounded-lg bg-muted/40 px-2 py-1.5">
                  <div className="font-semibold text-foreground">{profile.insights?.upload_heavy_connections ?? 0}</div>
                  <div className="text-[10px] text-muted-foreground">高上传</div>
                </div>
              </div>
            </div>
          </section>

          {/* Card 3: 24h Activity Rhythm Strip */}
          <section className="rounded-2xl border border-border/75 bg-card/70 p-4 space-y-2.5">
            <div className="flex items-center justify-between text-xs">
              <span className="inline-flex items-center gap-1.5 font-semibold text-foreground">
                <Activity size={13} className="text-primary" />
                {`24 小时活跃节律（${tzLabel}）`}
              </span>
              <span className="text-[11px] text-muted-foreground">色块越亮代表该时段流量越集中</span>
            </div>
            <div className="grid grid-cols-24 gap-1">
              {profile.rhythm.map((val, hour) => {
                const rawRatio = val > 0n ? Math.min(1, Number((val * 10000n) / profile.rhythmMax) / 10000) : 0
                const ratio = rawRatio > 0 ? Math.max(0.14, Math.pow(rawRatio, 0.7)) : 0
                return (
                  <div key={hour} className="space-y-1 text-center">
                    <div
                      title={`${String(hour).padStart(2, '0')}:00 · ${formatBytes(val.toString())}`}
                      className="h-7 w-full rounded-[4px]"
                      style={{
                        background: ratio > 0
                          ? `color-mix(in srgb, var(--chart-1) ${Math.round(ratio * 100)}%, transparent)`
                          : 'color-mix(in srgb, var(--muted) 45%, transparent)',
                      }}
                    />
                    {hour % 4 === 0 && (
                      <div className="font-mono text-[9.5px] text-muted-foreground tabular-nums">{String(hour).padStart(2, '0')}</div>
                    )}
                  </div>
                )
              })}
            </div>
          </section>

          {/* Card 4: Top Apps + Nodes Used */}
          <section className="grid gap-3 sm:grid-cols-2">
            <div className="rounded-2xl border border-border/75 bg-card/70 p-3.5 space-y-2.5">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
                <Sparkles size={13} className="text-primary" />
                常访应用 / 域名
              </div>
              {profile.apps.length > 0 ? (
                <ul className="space-y-2 text-xs">
                  {profile.apps.map(app => {
                    const pct = sharePercent(app.bytes, profile.tot)
                    return (
                      <li key={app.id} className="space-y-1">
                        <div className="flex items-center justify-between gap-2">
                          <span className={`truncate rounded-full border px-2 py-0 text-[10.5px] font-medium ${serviceToneClass(app.tone)}`}>
                            {app.name}
                          </span>
                          <span className="shrink-0 font-medium tabular-nums text-foreground">
                            {formatBytes(app.bytes.toString())} <span className="text-[10.5px] text-muted-foreground">{pct}%</span>
                          </span>
                        </div>
                        <div className="h-1 overflow-hidden rounded-full bg-muted">
                          <div className="h-full rounded-full bg-primary/75" style={{ width: `${pct}%` }} />
                        </div>
                      </li>
                    )
                  })}
                </ul>
              ) : (
                <p className="text-xs text-muted-foreground">暂无域名记录。</p>
              )}
            </div>

            <div className="rounded-2xl border border-border/75 bg-card/70 p-3.5 space-y-2.5">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
                <Server size={13} className="text-primary" />
                经过代理节点
              </div>
              {profile.nodeRows.length > 0 ? (
                <ul className="space-y-2 text-xs">
                  {profile.nodeRows.map(n => {
                    const b = BigInt(totalBytes(n))
                    const pct = sharePercent(b, profile.tot)
                    return (
                      <li key={n.name} className="space-y-1">
                        <div className="flex items-center justify-between gap-2">
                          <span className="truncate font-medium text-foreground">{nodeNames.get(n.name) ?? n.name}</span>
                          <span className="shrink-0 tabular-nums text-muted-foreground">
                            {formatBytes(b.toString())} · {n.connections} 条
                          </span>
                        </div>
                        <div className="h-1 overflow-hidden rounded-full bg-muted">
                          <div className="h-full rounded-full bg-[var(--chart-1)]/80" style={{ width: `${pct}%` }} />
                        </div>
                      </li>
                    )
                  })}
                </ul>
              ) : (
                <p className="text-xs text-muted-foreground">暂无节点归因。</p>
              )}
            </div>
          </section>

          {/* Card 5: Top Heavy Connections */}
          <section className="rounded-2xl border border-border/75 bg-card/70 p-3.5 space-y-2">
            <div className="flex items-center justify-between text-xs">
              <span className="inline-flex items-center gap-1.5 font-semibold text-foreground">
                <Globe size={13} className="text-primary" />
                高流量连接记录
              </span>
              <span className="text-[11px] text-muted-foreground">按总流量降序前 {profile.topItems.length} 条</span>
            </div>
            {profile.topItems.length > 0 ? (
              <div className="divide-y divide-border/50">
                {profile.topItems.map(row => {
                  const rowTot = String(BigInt(row.upload_bytes || '0') + BigInt(row.download_bytes || '0'))
                  const svc = identifyService({ domain: row.domain, ip: row.destination_ip, geo: row.destination_geo })
                  return (
                    <button
                      key={`${row.node_id}/${row.connection_id}`}
                      type="button"
                      onClick={() => onInspectConnection?.(row)}
                      className="flex w-full items-center justify-between gap-2 py-2 text-left text-xs transition-colors hover:text-primary"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <span className="truncate font-medium text-foreground">{row.domain || row.destination_ip || '未知目标'}</span>
                          {svc && (
                            <span className={`shrink-0 rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(svc.tone)}`}>
                              {svc.name}
                            </span>
                          )}
                        </div>
                        <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
                          {formatAxisTime(row.started_at)} · {nodeNames.get(row.node_id) ?? row.node_id} · {row.outbound || '—'}
                        </div>
                      </div>
                      <strong className="shrink-0 tabular-nums text-foreground">{formatBytes(rowTot)}</strong>
                    </button>
                  )
                })}
              </div>
            ) : (
              <p className="py-4 text-center text-xs text-muted-foreground">暂无连接记录。</p>
            )}
          </section>
        </div>
      ) : null}
    </Drawer>
  )
}
