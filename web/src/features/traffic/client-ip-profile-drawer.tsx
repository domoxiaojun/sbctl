import { useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Drawer, Tag } from 'antd'
import {
  Activity, ArrowDown, ArrowUp, Ban, Copy, Filter, Globe, Laptop,
  MapPin, Server, ShieldAlert, User,
} from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { copyText, extractDateTimeParts, formatAxisTime, formatBytes, formatSliceRange, totalBytes } from '@/shared/lib/format'
import { formatGeoLocation, formatGeoNetwork, formatGeoSource } from '@/shared/lib/ip-geo'
import { identifyService, serviceToneClass, type ServiceMatch } from '@/shared/lib/service-intel'
import { resolveUserDisplay, sharePercent } from '@/shared/lib/connection-analysis'
import { useTimezone } from '@/shared/lib/timezone'
import { toast } from '@/shared/lib/toast'
import type { TrafficFilters } from '@/shared/lib/traffic'
import type { UserRef } from './traffic-context'
import { DataState } from '@/shared/ui/common'
import { useIsMobile } from '@/shared/hooks/use-mobile'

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
  relayNodeName,
  onClose,
  onFilter,
  onExclude,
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
  relayNodeName?: string
  onClose: () => void
  onFilter: (patch: TrafficFilters) => void
  onExclude?: (ip: string) => void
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
          summary_by: 'domains,nodes,users',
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
    const srcSummary = report.summary.source_ips?.find(r => r.name === ip)
    const geo = srcSummary?.geo ?? items.find(i => i.source_geo)?.source_geo
    const resolvedRelay = relayNodeName || srcSummary?.relay_node_name || items.find(i => i.relay_node_name)?.relay_node_name
    const up = BigInt(report.upload_bytes || '0')
    const down = BigInt(report.download_bytes || '0')
    const tot = up + down
    const upPct = sharePercent(up, tot)
    const downPct = tot > 0n ? Math.max(0, Number((100 - upPct).toFixed(1))) : 0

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
    const userRows = (report.summary.users ?? []).map(u => ({
      id: u.name,
      label: resolveUserDisplay(u.name, u.label, userNameMap),
      bytes: totalBytes(u),
      connections: u.connections,
    }))
    if (userRows.length === 0) {
      const seen = new Set<string>()
      for (const item of items) {
        if (!item.user_id || seen.has(item.user_id)) continue
        seen.add(item.user_id)
        userRows.push({
          id: item.user_id,
          label: resolveUserDisplay(item.user_id, item.user_name, userNameMap),
          bytes: '0',
          connections: 0,
        })
      }
    }
    const nodeRows = (report.summary.nodes ?? []).slice(0, 6)
    const insights = report.audit_insights
    const anomalies = insights?.anomaly_connections
      ?? ((insights?.blocked_connections ?? 0) + (insights?.sensitive_port_connections ?? 0) + (insights?.upload_heavy_connections ?? 0))

    return { geo, resolvedRelay, up, down, tot, upPct, downPct, apps, rhythm, rhythmMax: rhythmMax > 0n ? rhythmMax : 1n, userRows, nodeRows, insights, anomalies, topItems }
  }, [report, ip, timeZone, relayNodeName, userNameMap])

  const isV6 = Boolean(ip && ip.includes(':'))

  return (
    <Drawer
      open={Boolean(ip)}
      onClose={onClose}
      size={isMobile ? '100%' : 580}
      styles={{ body: { padding: isMobile ? '16px 16px max(24px, env(safe-area-inset-bottom))' : '16px 20px 24px' } }}
      title={
        <div className="min-w-0 space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <Laptop size={15} className="shrink-0 text-primary" />
            <code className="truncate font-mono text-sm font-semibold text-foreground">{ip ?? ''}</code>
            {ip && <Tag color={isV6 ? 'purple' : 'blue'} className="!m-0 text-[10.5px]">{isV6 ? 'IPv6' : 'IPv4'}</Tag>}
            {profile?.resolvedRelay && (
              <Tag color="geekblue" className="!m-0 text-[10.5px]">中转节点 · {profile.resolvedRelay}</Tag>
            )}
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
          <div className="text-[11.5px] font-normal text-muted-foreground">
            来源 IP 详情 · {fromTs && toTs ? formatSliceRange(fromTs, toTs) : from && to ? `${from} ~ ${to}` : '最近 24 小时'}
            {node ? ` · ${node.split(',').map(id => nodeNames.get(id.trim()) ?? id.trim()).join('、')}` : ''}
          </div>
        </div>
      }
      extra={
        ip && (
          <div className="flex items-center gap-1.5">
            {onExclude && (
              <AntButton
                size="small"
                icon={<Ban size={12} />}
                onClick={() => {
                  onExclude(ip)
                  onClose()
                }}
              >
                排除此 IP
              </AntButton>
            )}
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
              仅看此 IP
            </AntButton>
          </div>
        )
      }
    >
      {!ip ? null : query.isPending && !profile ? (
        <DataState loading />
      ) : query.isError && !profile ? (
        <DataState error={query.error} retry={() => { void query.refetch() }} />
      ) : profile ? (
        <div className="divide-y divide-[var(--soft-border)] rounded-xl border border-[var(--glass-border)] bg-[var(--glass-bg)]">
          {/* Section 1: Geo & Network Identity */}
          <section className="space-y-2 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                <MapPin size={13} className="text-primary" />
                归属地与运营商
              </span>
              {profile.geo && (
                <span className="text-[11px] text-muted-foreground">{formatGeoSource(profile.geo)}</span>
              )}
            </div>
            {profile.geo ? (
              <div className="space-y-0.5 text-xs">
                <div className="text-sm font-semibold text-foreground">{formatGeoLocation(profile.geo)}</div>
                {formatGeoNetwork(profile.geo, false) && (
                  <div className="text-muted-foreground">{formatGeoNetwork(profile.geo, false)}</div>
                )}
              </div>
            ) : (
              <p className="text-xs text-muted-foreground">暂无该 IP 的离线归属地记录。</p>
            )}
            {profile.userRows.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 pt-1 text-xs">
                <span className="inline-flex items-center gap-1 text-muted-foreground">
                  <User size={11} className="text-primary" aria-hidden />
                  关联账号
                </span>
                {profile.userRows.map(u => (
                  <button
                    key={u.id}
                    type="button"
                    title={u.connections > 0 ? `${u.label} (${u.id}) · ${formatBytes(u.bytes)} · ${u.connections} 条连接 · 点击按此用户筛选` : `${u.label} (${u.id}) · 点击按此用户筛选`}
                    onClick={() => {
                      onFilter({ user_id: u.id })
                      onClose()
                    }}
                    className="inline-flex items-center gap-1 rounded-md border border-primary/30 bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary transition-colors hover:bg-primary/20"
                  >
                    <span>{u.label}</span>
                    {u.connections > 0 && (
                      <span className="text-[10px] opacity-80 tabular-nums">{formatBytes(u.bytes)}</span>
                    )}
                  </button>
                ))}
              </div>
            )}
          </section>

          {/* Section 2: Traffic & Anomaly Counters */}
          <section className="grid divide-y divide-[var(--soft-border)] sm:grid-cols-2 sm:divide-x sm:divide-y-0">
            <div className="space-y-2 p-4">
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
              <div className="flex items-center justify-between text-[11.5px] text-muted-foreground tabular-nums">
                <span className="inline-flex items-center gap-1"><ArrowDown size={11} className="text-[var(--chart-1)]" />{formatBytes(profile.down.toString())}</span>
                <span className="inline-flex items-center gap-1"><ArrowUp size={11} className="text-[var(--chart-2)]" />{formatBytes(profile.up.toString())}</span>
              </div>
            </div>

            <div className="space-y-2.5 p-4">
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1.5">
                  <ShieldAlert size={13} className={profile.anomalies > 0 ? 'text-amber-500' : 'text-emerald-500'} />
                  异常与拦截统计
                </span>
                <Tag color={profile.anomalies > 0 ? 'warning' : 'success'} className="!m-0 text-[10.5px]">
                  {profile.anomalies > 0 ? '需关注' : '正常'}
                </Tag>
              </div>
              <div className="grid grid-cols-3 divide-x divide-[var(--soft-border)] rounded-lg bg-[var(--surface-well)] py-2 text-center text-xs tabular-nums">
                <div className="px-2">
                  <div className="font-semibold text-foreground">{profile.insights?.blocked_connections ?? 0}</div>
                  <div className="mt-0.5 text-[10.5px] text-muted-foreground">被拦截</div>
                </div>
                <div className="px-2">
                  <div className="font-semibold text-foreground">{profile.insights?.sensitive_port_connections ?? 0}</div>
                  <div className="mt-0.5 text-[10.5px] text-muted-foreground">敏感端口</div>
                </div>
                <div className="px-2">
                  <div className="font-semibold text-foreground">{profile.insights?.upload_heavy_connections ?? 0}</div>
                  <div className="mt-0.5 text-[10.5px] text-muted-foreground">高上传</div>
                </div>
              </div>
            </div>
          </section>

          {/* Section 3: 24h Hourly Activity */}
          <section className="space-y-2.5 p-4">
            <div className="flex items-center justify-between text-xs">
              <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
                <Activity size={13} className="text-primary" />
                {`24 小时活跃分布（${tzLabel}）`}
              </span>
              <span className="text-[11px] text-muted-foreground">颜色越深表示该时段流量越多</span>
            </div>
            <div className="grid grid-cols-24 gap-1">
              {profile.rhythm.map((val, hour) => {
                const rawRatio = val > 0n ? Math.min(1, Number((val * 10000n) / profile.rhythmMax) / 10000) : 0
                const ratio = rawRatio > 0 ? Math.max(0.14, Math.pow(rawRatio, 0.7)) : 0
                return (
                  <div key={hour} className="space-y-1 text-center">
                    <div
                      title={`${String(hour).padStart(2, '0')}:00 · ${formatBytes(val.toString())}`}
                      className="h-6 w-full rounded-[3px]"
                      style={{
                        background: ratio > 0
                          ? `color-mix(in srgb, var(--chart-1) ${Math.round(ratio * 100)}%, transparent)`
                          : 'color-mix(in srgb, var(--muted) 65%, transparent)',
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

          {/* Section 4: Top Domains + Connected Nodes */}
          <section className="grid divide-y divide-[var(--soft-border)] sm:grid-cols-2 sm:divide-x sm:divide-y-0">
            <div className="space-y-2.5 p-4">
              <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                <Globe size={13} className="text-primary" />
                常访应用与域名
              </div>
              {profile.apps.length > 0 ? (
                <ul className="space-y-2 text-xs">
                  {profile.apps.map(app => {
                    const pct = sharePercent(app.bytes, profile.tot)
                    return (
                      <li key={app.id} className="space-y-1">
                        <div className="grid grid-cols-[minmax(0,1fr)_auto_38px] items-center gap-x-2">
                          <span className={`justify-self-start truncate rounded border px-1.5 py-0 text-[10.5px] font-medium ${serviceToneClass(app.tone)}`}>
                            {app.name}
                          </span>
                          <span className="font-medium tabular-nums text-foreground">
                            {formatBytes(app.bytes.toString())}
                          </span>
                          <span className="text-right text-[10.5px] tabular-nums text-muted-foreground">
                            {pct.toFixed(1)}%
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

            <div className="space-y-2.5 p-4">
              <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                <Server size={13} className="text-primary" />
                连接的节点
              </div>
              {profile.nodeRows.length > 0 ? (
                <ul className="space-y-2 text-xs">
                  {profile.nodeRows.map(n => {
                    const b = BigInt(totalBytes(n))
                    const pct = sharePercent(b, profile.tot)
                    return (
                      <li key={n.name} className="space-y-1">
                        <div className="grid grid-cols-[minmax(0,1fr)_auto_48px] items-center gap-x-2">
                          <span className="truncate font-medium text-foreground">{nodeNames.get(n.name) ?? n.name}</span>
                          <span className="tabular-nums text-foreground">{formatBytes(b.toString())}</span>
                          <span className="text-right text-[10.5px] tabular-nums text-muted-foreground">{n.connections} 条</span>
                        </div>
                        <div className="h-1 overflow-hidden rounded-full bg-muted">
                          <div className="h-full rounded-full bg-[var(--chart-1)]/80" style={{ width: `${pct}%` }} />
                        </div>
                      </li>
                    )
                  })}
                </ul>
              ) : (
                <p className="text-xs text-muted-foreground">暂无节点记录。</p>
              )}
            </div>
          </section>

          {/* Section 5: Top Heavy Connections */}
          <section className="p-4">
            <div className="mb-2 flex items-center justify-between text-xs">
              <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
                <Globe size={13} className="text-primary" />
                高流量连接
              </span>
              <span className="text-[11px] text-muted-foreground">按总流量降序前 {profile.topItems.length} 条</span>
            </div>
            {profile.topItems.length > 0 ? (
              <div className="divide-y divide-[var(--soft-border)]">
                {profile.topItems.map(row => {
                  const rowTot = String(BigInt(row.upload_bytes || '0') + BigInt(row.download_bytes || '0'))
                  const svc = identifyService({ domain: row.domain, ip: row.destination_ip, geo: row.destination_geo })
                  return (
                    <button
                      key={`${row.node_id}/${row.connection_id}`}
                      type="button"
                      onClick={() => onInspectConnection?.(row)}
                      className="flex w-full items-center justify-between gap-3 py-2 text-left text-xs transition-colors hover:text-primary"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <span className="truncate font-medium text-foreground">{row.domain || row.destination_ip || '未知目标'}</span>
                          {svc && (
                            <span className={`shrink-0 rounded border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(svc.tone)}`}>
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
