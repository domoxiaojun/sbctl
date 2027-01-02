import { useMemo, useState } from 'react'
import { Tag } from 'antd'
import { ChevronDown, ChevronRight, Filter, Globe, Laptop, Server, User } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { formatBytes, formatTime } from '@/shared/lib/format'
import { formatGeoLocation, formatGeoNetwork, normalizeIpLiteral } from '@/shared/lib/ip-geo'
import { identifyService, serviceToneClass, type ServiceMatch } from '@/shared/lib/service-intel'
import { resolveUserDisplay, sharePercent } from '@/shared/lib/connection-analysis'
import type { TrafficFilters } from '@/shared/lib/traffic'

export type ConnectionViewMode = 'table' | 'by_user' | 'by_source' | 'by_target'

type GroupedBucket = {
  key: string
  title: string
  subtitle?: string
  service?: ServiceMatch | null
  filterPatch?: TrafficFilters
  rows: Schema['TrafficConnection'][]
  upload: bigint
  download: bigint
  total: bigint
  nodes: string[]
  users: Array<{ id: string; label: string }>
  sourceIps: string[]
  topServices: ServiceMatch[]
}

export function ConnectionGroupedView({
  mode,
  items,
  nodeNames,
  userNames,
  onFilter,
  onSelectRow,
  onInspectSourceIp,
}: {
  mode: 'by_user' | 'by_source' | 'by_target'
  items: Schema['TrafficConnection'][]
  nodeNames: Map<string, string>
  userNames?: ReadonlyMap<string, string>
  onFilter: (patch: TrafficFilters) => void
  onSelectRow: (row: Schema['TrafficConnection']) => void
  onInspectSourceIp?: (ip: string) => void
}) {
  const [expandedKeys, setExpandedKeys] = useState<Record<string, boolean>>({})

  const groups = useMemo<GroupedBucket[]>(() => {
    const map = new Map<string, {
      key: string
      title: string
      subtitle?: string
      service?: ServiceMatch | null
      filterPatch?: TrafficFilters
      rows: Schema['TrafficConnection'][]
      upload: bigint
      download: bigint
      nodes: Set<string>
      users: Map<string, string>
      sourceIps: Set<string>
      services: Map<string, { match: ServiceMatch; bytes: bigint }>
    }>()

    for (const row of items) {
      const srcIp = row.source_ip || normalizeIpLiteral(row.source)
      const dstIp = row.destination_ip || normalizeIpLiteral(row.destination)
      const userLabel = resolveUserDisplay(row.user_id, row.user_name, userNames)
      const svc = identifyService({ domain: row.domain, ip: dstIp, geo: row.destination_geo })
      const up = BigInt(row.upload_bytes || '0')
      const down = BigInt(row.download_bytes || '0')
      const tot = up + down

      let key: string
      let title: string
      let subtitle: string | undefined
      let filterPatch: TrafficFilters | undefined
      let groupService: ServiceMatch | null = null

      if (mode === 'by_user') {
        if (row.user_id) {
          key = `user:${row.user_id}`
          title = userLabel
          subtitle = userLabel !== row.user_id ? row.user_id : undefined
          filterPatch = { user_id: row.user_id }
        } else {
          key = '__unattributed_user__'
          title = '未归属连接'
          subtitle = '匿名、共享密码或端口转发连接'
        }
      } else if (mode === 'by_source') {
        key = srcIp || '__unknown_source__'
        title = srcIp || '未记录来源 IP'
        if (row.source_geo) {
          const loc = formatGeoLocation(row.source_geo)
          const net = formatGeoNetwork(row.source_geo, true)
          subtitle = [loc, net].filter(Boolean).join(' · ')
        }
        if (srcIp) filterPatch = { conn_source_ip: srcIp }
      } else {
        if (svc) {
          key = `svc:${svc.id}`
          title = svc.name
          subtitle = svc.categoryLabel
          groupService = svc
        } else if (row.domain) {
          key = `dom:${row.domain}`
          title = row.domain
          filterPatch = { conn_domain: row.domain }
        } else if (dstIp) {
          key = `ip:${dstIp}`
          title = dstIp
          subtitle = row.destination_geo ? formatGeoLocation(row.destination_geo) : undefined
          filterPatch = { conn_ip: dstIp }
        } else {
          key = '__unknown_target__'
          title = '未记录目标'
        }
      }

      let bucket = map.get(key)
      if (!bucket) {
        bucket = {
          key,
          title,
          subtitle,
          service: groupService,
          filterPatch,
          rows: [],
          upload: 0n,
          download: 0n,
          nodes: new Set<string>(),
          users: new Map<string, string>(),
          sourceIps: new Set<string>(),
          services: new Map(),
        }
        map.set(key, bucket)
      }
      if (!bucket.subtitle && subtitle) bucket.subtitle = subtitle
      bucket.rows.push(row)
      bucket.upload += up
      bucket.download += down
      bucket.nodes.add(nodeNames.get(row.node_id) ?? row.node_id)
      if (row.user_id) bucket.users.set(row.user_id, userLabel)
      if (srcIp) bucket.sourceIps.add(srcIp)
      if (svc) {
        const prev = bucket.services.get(svc.id)
        if (prev) prev.bytes += tot
        else bucket.services.set(svc.id, { match: svc, bytes: tot })
      }
    }

    return [...map.values()]
      .map(b => ({
        key: b.key,
        title: b.title,
        subtitle: b.subtitle,
        service: b.service,
        filterPatch: b.filterPatch,
        rows: b.rows,
        upload: b.upload,
        download: b.download,
        total: b.upload + b.download,
        nodes: [...b.nodes],
        users: [...b.users.entries()].map(([id, label]) => ({ id, label })),
        sourceIps: [...b.sourceIps],
        topServices: [...b.services.values()]
          .sort((a, c) => (c.bytes > a.bytes ? 1 : c.bytes < a.bytes ? -1 : 0))
          .slice(0, 4)
          .map(s => s.match),
      }))
      .sort((a, b) => (b.total > a.total ? 1 : b.total < a.total ? -1 : b.rows.length - a.rows.length))
  }, [items, mode, nodeNames, userNames])

  const grandTotal = useMemo(() => groups.reduce((acc, g) => acc + g.total, 0n), [groups])

  const toggle = (key: string) => setExpandedKeys(prev => ({ ...prev, [key]: !prev[key] }))

  if (!groups.length) {
    return <p className="py-6 text-center text-sm text-muted-foreground">当前页没有可分组的连接记录。</p>
  }

  return (
    <div className="space-y-2">
      <div className="text-[11px] text-muted-foreground">
        {`基于当前页 ${items.length} 条连接自动聚合成 ${groups.length} 个${mode === 'by_user' ? '用户分组' : mode === 'by_source' ? '发起客户端画像' : '目标服务分组'}；展开卡片可点击任意子连接查看完整详情。`}
      </div>
      <div className="grid gap-2.5">
        {groups.map(group => {
          const open = Boolean(expandedKeys[group.key])
          const pct = sharePercent(group.total, grandTotal)
          const upPct = sharePercent(group.upload, group.total)
          const downPct = group.total > 0n ? Math.max(0, Number((100 - upPct).toFixed(1))) : 0

          return (
            <div key={group.key} className="overflow-hidden rounded-xl border border-border/75 bg-card/75 transition-colors hover:border-border">
              <div className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-3">
                <button
                  type="button"
                  onClick={() => toggle(group.key)}
                  className="flex min-w-0 flex-1 items-start gap-2.5 text-left"
                  aria-expanded={open}
                >
                  <span className="mt-0.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                    {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                  </span>
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      {mode === 'by_user' ? (
                        <User size={13} className="shrink-0 text-primary" aria-hidden />
                      ) : mode === 'by_source' ? (
                        <Laptop size={13} className="shrink-0 text-primary" aria-hidden />
                      ) : (
                        <Globe size={13} className="shrink-0 text-primary" aria-hidden />
                      )}
                      <span className={`truncate text-sm font-semibold text-foreground ${mode === 'by_source' ? 'font-mono' : ''}`}>
                        {group.title}
                      </span>
                      {group.service && (
                        <span className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[10.5px] font-medium ${serviceToneClass(group.service.tone)}`}>
                          {group.service.categoryLabel}
                        </span>
                      )}
                      {mode !== 'by_user' && group.users.slice(0, 3).map(u => (
                        <Tag key={u.id} color="blue" className="!m-0 inline-flex items-center gap-1 text-[10.5px]">
                          <User size={10} className="inline shrink-0" aria-hidden />
                          <span>{u.label}</span>
                        </Tag>
                      ))}
                      {mode !== 'by_user' && group.users.length > 3 && (
                        <Tag className="!m-0 text-[10.5px]">+{group.users.length - 3} 人</Tag>
                      )}
                      <Tag className="!m-0 text-[11px] tabular-nums">{group.rows.length} 条连接</Tag>
                    </div>
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
                      {group.subtitle && <span className={`truncate ${mode === 'by_user' ? 'font-mono' : ''}`}>{group.subtitle}</span>}
                      {mode === 'by_user' && group.sourceIps.length > 0 && (
                        <span className="inline-flex items-center gap-1 font-mono">
                          <Laptop size={11} aria-hidden />
                          {group.sourceIps.slice(0, 2).join('、')}{group.sourceIps.length > 2 ? ` 等 ${group.sourceIps.length} 个 IP` : ''}
                        </span>
                      )}
                      <span className="inline-flex items-center gap-1">
                        <Server size={11} aria-hidden />
                        {group.nodes.slice(0, 3).join('、')}{group.nodes.length > 3 ? ` 等 ${group.nodes.length} 台` : ''}
                      </span>
                      {(mode === 'by_source' || mode === 'by_user') && group.topServices.length > 0 && (
                        <span className="inline-flex flex-wrap items-center gap-1">
                          {group.topServices.map(s => (
                            <span
                              key={s.id}
                              className={`inline-flex items-center rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(s.tone)}`}
                            >
                              {s.name}
                            </span>
                          ))}
                        </span>
                      )}
                    </div>
                  </div>
                </button>

                <div className="flex shrink-0 items-center gap-3">
                  <div className="w-36 text-right tabular-nums">
                    <div className="text-sm font-semibold text-foreground">
                      {formatBytes(group.total.toString())}
                      <span className="ml-1.5 text-xs font-normal text-muted-foreground">{pct}%</span>
                    </div>
                    <div className="mt-1 flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
                      <span style={{ width: `${downPct}%`, background: 'var(--chart-1)' }} />
                      <span style={{ width: `${upPct}%`, background: 'var(--chart-2)' }} />
                    </div>
                    <div className="mt-0.5 text-[10.5px] text-muted-foreground">
                      ↓ {formatBytes(group.download.toString())} · ↑ {formatBytes(group.upload.toString())}
                    </div>
                  </div>
                  {mode === 'by_source' && group.key !== '__unknown_source__' && onInspectSourceIp && (
                    <button
                      type="button"
                      onClick={() => onInspectSourceIp(group.key)}
                      className="inline-flex h-8 items-center gap-1 rounded-lg border border-border/80 bg-card px-2.5 text-xs font-medium text-foreground transition-colors hover:border-primary/50 hover:text-primary"
                    >
                      360° 画像
                    </button>
                  )}
                  {group.filterPatch && (
                    <button
                      type="button"
                      onClick={() => onFilter(group.filterPatch!)}
                      className="inline-flex h-8 items-center gap-1 rounded-lg border border-primary/30 bg-primary/8 px-2.5 text-xs font-medium text-primary transition-colors hover:border-primary/60 hover:bg-primary/15"
                    >
                      <Filter size={11} />
                      筛选
                    </button>
                  )}
                </div>
              </div>

              {open && (
                <div className="border-t border-border/60 bg-muted/15 px-3.5 py-2">
                  <div className="divide-y divide-border/50">
                    {group.rows.map(row => {
                      const dstIp = row.destination_ip || normalizeIpLiteral(row.destination)
                      const srcIp = row.source_ip || normalizeIpLiteral(row.source)
                      const rowUser = resolveUserDisplay(row.user_id, row.user_name, userNames)
                      const rowTot = String(BigInt(row.upload_bytes || '0') + BigInt(row.download_bytes || '0'))
                      const svc = identifyService({ domain: row.domain, ip: dstIp, geo: row.destination_geo })
                      return (
                        <button
                          key={`${row.node_id}/${row.connection_id}`}
                          type="button"
                          onClick={() => onSelectRow(row)}
                          className="flex w-full flex-wrap items-center justify-between gap-2 py-2 text-left text-xs transition-colors hover:text-primary"
                        >
                          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                            <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                              {formatTime(row.started_at, true)}
                            </span>
                            {mode === 'by_user' && srcIp && (
                              <span className="shrink-0 font-mono text-[11px] text-muted-foreground">{srcIp}</span>
                            )}
                            {mode !== 'by_user' && rowUser && (
                              <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-primary/10 px-1.5 py-0 text-[10px] font-medium text-primary">
                                <User size={9} aria-hidden />
                                {rowUser}
                              </span>
                            )}
                            <span className="truncate font-medium text-foreground">
                              {mode === 'by_target'
                                ? (srcIp || '未记录来源')
                                : (row.domain || dstIp || '未记录目标')}
                            </span>
                            {mode === 'by_target' && (row.domain || dstIp) && (
                              <span className="truncate font-mono text-[11px] text-muted-foreground">
                                → {row.domain || dstIp}
                              </span>
                            )}
                            {svc && mode !== 'by_target' && (
                              <span className={`rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(svc.tone)}`}>
                                {svc.name}
                              </span>
                            )}
                            <span className="text-[11px] text-muted-foreground">
                              {nodeNames.get(row.node_id) ?? row.node_id} · {row.outbound || row.outbound_type || '—'}
                            </span>
                          </div>
                          <div className="flex shrink-0 items-center gap-2 tabular-nums">
                            <span className="font-semibold text-foreground">{formatBytes(rowTot)}</span>
                            <ChevronRight size={13} className="text-muted-foreground" />
                          </div>
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}
            </div>
          )
        })}
      </div>
    </div>
  )
}
