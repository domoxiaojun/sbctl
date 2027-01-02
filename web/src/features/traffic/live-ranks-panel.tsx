import { useMemo, useState } from 'react'
import { Segmented, Tag } from 'antd'
import { ChevronDown, ChevronRight, Download, Radar, Search, Server } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { resolveUserDisplay, type LiveRankDimension } from '@/shared/lib/connection-analysis'
import { formatBytes, formatRate } from '@/shared/lib/format'
import { formatGeoLocation, formatGeoNetwork, normalizeIpLiteral } from '@/shared/lib/ip-geo'
import { identifyService, serviceToneClass } from '@/shared/lib/service-intel'
import { aggregateLiveSourceIpRegions } from '@/shared/lib/source-ip-regions'
import { downloadTrafficCsv, liveRankingCsv, liveSourceIpRankingCsv } from '@/shared/lib/traffic'

function parseBytesSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

type LiveProps = {
  onDrill: (dimension: 'domains' | 'destination_ips' | 'source_ips', target: string) => void
}

export function LiveRanksPanel({
  live,
  nodeNames,
  userNames,
  dimension,
  onChangeDimension,
  onSelectSourceIp,
  onInspectSourceIp,
  onSelectNode,
  onDrill,
}: {
  live: Schema['LiveTraffic']
  nodeNames: Map<string, string>
  userNames: ReadonlyMap<string, string>
  dimension: LiveRankDimension
  onChangeDimension: (d: LiveRankDimension) => void
  onSelectSourceIp: (ip: string) => void
  onInspectSourceIp: (ip: string) => void
  onSelectNode: (nodeId: string) => void
  onDrill: LiveProps['onDrill']
}) {
  const rank = live.rankings
  const [expandedRegionKey, setExpandedRegionKey] = useState<string | null>(null)
  const [expandedAllRegionIps, setExpandedAllRegionIps] = useState<Record<string, boolean>>({})
  const [sourceIpFilter, setSourceIpFilter] = useState('')
  const [showAllSourceIps, setShowAllSourceIps] = useState(false)

  const liveSourceRegions = useMemo(
    () => aggregateLiveSourceIpRegions(live.active_items ?? []),
    [live.active_items],
  )
  const totalLiveUniqueIps = useMemo(
    () => liveSourceRegions.reduce((sum, r) => sum + r.uniqueIps, 0),
    [liveSourceRegions],
  )
  const maxRegionIps = liveSourceRegions[0] ? Math.max(1, liveSourceRegions[0].uniqueIps) : 1

  // Derive live Top Source IPs directly from active_items (with live bps + GeoCN + users).
  const liveSourceRows = useMemo(() => {
    const map = new Map<string, {
      ip: string
      upBps: number
      downBps: number
      bytes: bigint
      conns: number
      geo?: Schema['IPGeolocation']
      userMap: Map<string, string>
    }>()
    for (const item of live.active_items ?? []) {
      const ip = item.source_ip || normalizeIpLiteral(item.source)
      if (!ip) continue
      const prev = map.get(ip)
      const bytes = parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)
      const up = Math.max(0, item.upload_bps ?? 0)
      const down = Math.max(0, item.download_bps ?? 0)
      const uDisplay = resolveUserDisplay(item.user_id, item.user_name, userNames)
      if (prev) {
        prev.upBps += up
        prev.downBps += down
        prev.bytes += bytes
        prev.conns++
        if (!prev.geo && item.source_geo) prev.geo = item.source_geo
        if (item.user_id && uDisplay) prev.userMap.set(item.user_id, uDisplay)
      } else {
        const userMap = new Map<string, string>()
        if (item.user_id && uDisplay) userMap.set(item.user_id, uDisplay)
        map.set(ip, { ip, upBps: up, downBps: down, bytes, conns: 1, geo: item.source_geo, userMap })
      }
    }
    return [...map.values()]
      .map(entry => ({
        ip: entry.ip,
        upBps: entry.upBps,
        downBps: entry.downBps,
        bytes: entry.bytes,
        conns: entry.conns,
        geo: entry.geo,
        users: [...entry.userMap.values()],
        userIds: [...entry.userMap.keys()],
      }))
      .sort((a, b) => (b.upBps + b.downBps) - (a.upBps + a.downBps) || (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : b.conns - a.conns))
  }, [live.active_items, userNames])

  // Derive live Top Nodes directly from live.nodes.
  const liveNodeRows = useMemo(() => {
    return [...(live.nodes ?? [])]
      .filter(n => n.fresh)
      .sort((a, b) => (b.upload_bps + b.download_bps) - (a.upload_bps + a.download_bps) || b.active_connections - a.active_connections)
  }, [live.nodes])

  const domainRows = useMemo(() => {
    const raw = dimension === 'domains' ? (rank?.domains ?? []) : (rank?.destination_ips ?? [])
    return [...raw].sort((a, b) => (b.upload_bps + b.download_bps) - (a.upload_bps + a.download_bps))
  }, [rank, dimension])

  const maxSourceRate = liveSourceRows[0] ? Math.max(1, liveSourceRows[0].upBps + liveSourceRows[0].downBps) : 1
  const filteredLiveSourceRows = useMemo(() => {
    const q = sourceIpFilter.trim().toLowerCase()
    const indexed = liveSourceRows.map((row, idx) => ({ row, rank: idx + 1 }))
    if (!q) return indexed
    return indexed.filter(({ row }) => {
      const geoLine = row.geo ? `${formatGeoLocation(row.geo)} ${formatGeoNetwork(row.geo, true)}` : ''
      return `${row.ip} ${row.users.join(' ')} ${row.userIds.join(' ')} ${geoLine}`.toLowerCase().includes(q)
    })
  }, [liveSourceRows, sourceIpFilter])
  const activeSampleCount = live.active_items?.length ?? 0
  const activeTotalCount = live.active_connections ?? activeSampleCount
  const isActiveSampled = activeTotalCount > activeSampleCount && activeSampleCount > 0
  const visibleLiveSourceRows = showAllSourceIps ? filteredLiveSourceRows : filteredLiveSourceRows.slice(0, 30)
  const maxNodeRate = liveNodeRows[0] ? Math.max(1, liveNodeRows[0].upload_bps + liveNodeRows[0].download_bps) : 1
  const maxTargetRate = domainRows[0] ? Math.max(1, domainRows[0].upload_bps + domainRows[0].download_bps) : 1

  return (
    <section className="min-w-0 space-y-3 border-t p-4 sm:p-5 xl:border-l xl:border-t-0" aria-label="实时热点排行">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="mobile-scroll-x w-full sm:w-auto">
          <Segmented
            size="small"
            aria-label="实时排行维度"
            value={dimension}
            onChange={v => onChangeDimension(v as LiveRankDimension)}
            options={[
              { value: 'source_ips', label: liveSourceRows.length > 0 ? `来源 IP (${liveSourceRows.length})` : '来源 IP' },
              { value: 'source_regions', label: '来源地区' },
              { value: 'nodes', label: '节点速率' },
              { value: 'domains', label: '域名' },
              { value: 'destination_ips', label: '目标 IP' },
            ]}
          />
        </div>
        {dimension === 'source_ips' && liveSourceRows.length > 0 && (
          <button
            type="button"
            onClick={() => downloadTrafficCsv(liveSourceIpRankingCsv(live, liveSourceRows), 'sbctl-live-rank-source_ips.csv')}
            className="inline-flex items-center gap-1 text-xs text-muted-foreground transition-colors hover:text-primary"
          >
            <Download size={12} />
            {isActiveSampled ? '导出采样' : '导出全量'}
          </button>
        )}
        {(dimension === 'domains' || dimension === 'destination_ips') && domainRows.length > 0 && (
          <button
            type="button"
            onClick={() => downloadTrafficCsv(liveRankingCsv(live, dimension), `sbctl-live-rank-${dimension}.csv`)}
            className="inline-flex items-center gap-1 text-xs text-muted-foreground transition-colors hover:text-primary"
          >
            <Download size={12} />
            导出
          </button>
        )}
      </div>

      {dimension === 'source_ips' && (
        liveSourceRows.length > 0 ? (
          <div className="space-y-2">
            {isActiveSampled && (
              <p className="text-xs text-muted-foreground tabular-nums">
                当前基于速率靠前的 {activeSampleCount.toLocaleString()} / {activeTotalCount.toLocaleString()} 条活跃连接采样统计。
              </p>
            )}
            {liveSourceRows.length > 10 && (
              <div className="relative">
                <Search size={12} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" />
                <input
                  type="search"
                  value={sourceIpFilter}
                  onChange={e => setSourceIpFilter(e.target.value)}
                  placeholder={`在${isActiveSampled ? '已采样 ' : '全部 '}${liveSourceRows.length} 个在线来源 IP 中筛选 IP / 地区 / 运营商…`}
                  aria-label="筛选实时来源 IP"
                  data-bwignore="true"
                  data-1p-ignore="true"
                  data-lpignore="true"
                  data-form-type="other"
                  autoComplete="off"
                  className="h-7 w-full rounded-lg border border-border/70 bg-[var(--surface-well)] pl-7 pr-2.5 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary/50 focus:outline-none"
                />
              </div>
            )}
            {visibleLiveSourceRows.length > 0 ? (
              <>
                <ol className="max-h-72 divide-y divide-border/50 overflow-y-auto pr-1">
                  {visibleLiveSourceRows.map(({ row, rank: rankNum }) => {
                    const rate = row.upBps + row.downBps
                    const pct = Math.max(4, Math.min(100, Math.round((rate / maxSourceRate) * 100)))
                    const geoLine = row.geo ? [formatGeoLocation(row.geo), formatGeoNetwork(row.geo, true)].filter(Boolean).join(' · ') : ''
                    return (
                      <li key={row.ip} className="flex items-start gap-2">
                        <button
                          type="button"
                          onClick={() => onSelectSourceIp(row.ip)}
                          className="group min-w-0 flex-1 py-2 text-left text-xs hover:text-primary"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex min-w-0 items-center gap-1.5">
                              <span className={`min-w-5 shrink-0 text-xs tabular-nums ${rankNum <= 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                                {String(rankNum).padStart(2, '0')}
                              </span>
                              <code className="truncate font-mono font-medium text-foreground group-hover:text-primary">{row.ip}</code>
                              {row.users.length > 0 && (
                                <Tag color="blue" title={row.users.join('、')} className="m-0 shrink-0 font-sans text-xs leading-4">
                                  {row.users.length === 1 ? row.users[0] : `${row.users[0]} 等 ${row.users.length} 人`}
                                </Tag>
                              )}
                            </div>
                            <span className="shrink-0 font-semibold tabular-nums text-foreground">
                              {rate > 0 ? formatRate(rate) : formatBytes(row.bytes.toString())}
                            </span>
                          </div>
                          <div className="ml-6 mt-1.5 h-1 overflow-hidden rounded-full bg-muted">
                            <div className="h-full rounded-full bg-[var(--chart-1)]/80" style={{ width: `${pct}%` }} />
                          </div>
                          <div className="ml-6 mt-1 flex items-center justify-between gap-2 text-xs text-muted-foreground">
                            <span className="truncate">{geoLine || '未知归属地'}</span>
                            <span className="shrink-0 tabular-nums">{`${row.conns} 活跃 · ${formatBytes(row.bytes.toString())}`}</span>
                          </div>
                        </button>
                        <button
                          type="button"
                          title={`查看 ${row.ip} 来源 IP 详情`}
                          aria-label={`查看 ${row.ip} 来源 IP 详情`}
                          onClick={() => onInspectSourceIp(row.ip)}
                          className="mt-1.5 inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-primary"
                        >
                          <Radar size={13} />
                        </button>
                      </li>
                    )
                  })}
                </ol>
                {filteredLiveSourceRows.length > 30 && (
                  <div className="flex items-center justify-between border-t border-border/50 pt-1.5 text-xs text-muted-foreground tabular-nums">
                    <span>已显示 {visibleLiveSourceRows.length} / {filteredLiveSourceRows.length} 个在线来源 IP</span>
                    <button
                      type="button"
                      onClick={() => setShowAllSourceIps(v => !v)}
                      className="font-medium text-primary hover:underline"
                    >
                      {showAllSourceIps ? '收起至前 30' : `展开全部 (${filteredLiveSourceRows.length})`}
                    </button>
                  </div>
                )}
              </>
            ) : (
              <p className="py-6 text-center text-xs text-muted-foreground">没有匹配该关键词的活跃来源 IP。</p>
            )}
          </div>
        ) : (
          <p className="py-8 text-center text-xs text-muted-foreground">当前没有可统计的活跃来源 IP。</p>
        )
      )}

      {dimension === 'source_regions' && (
        liveSourceRegions.length > 0 ? (
          <div className="space-y-2">
            <div className="flex items-center justify-between text-xs text-muted-foreground tabular-nums">
              <span>当前在线 {totalLiveUniqueIps.toLocaleString()} 个独立来源 IP · 覆盖 {liveSourceRegions.length} 个地区</span>
              <span>点击展开地区 IP</span>
            </div>
            <ol className="max-h-60 divide-y divide-border/50 overflow-y-auto pr-1">
              {liveSourceRegions.map((reg, idx) => {
                const pct = Math.max(4, Math.min(100, Math.round((reg.uniqueIps / maxRegionIps) * 100)))
                const share = totalLiveUniqueIps > 0 ? ((reg.uniqueIps / totalLiveUniqueIps) * 100).toFixed(1) : '0.0'
                const rate = reg.uploadBps + reg.downloadBps
                const expanded = expandedRegionKey === reg.key
                return (
                  <li key={reg.key} className="py-1.5">
                    <button
                      type="button"
                      aria-expanded={expanded}
                      onClick={() => setExpandedRegionKey(prev => prev === reg.key ? null : reg.key)}
                      className="group w-full py-0.5 text-left text-xs hover:text-primary"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-1.5">
                          <span className="text-muted-foreground">{expanded ? <ChevronDown size={12} /> : <ChevronRight size={12} />}</span>
                          <span className={`w-4 shrink-0 text-xs tabular-nums ${idx < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                            {String(idx + 1).padStart(2, '0')}
                          </span>
                          <span className="truncate font-medium text-foreground group-hover:text-primary">{reg.label}</span>
                        </div>
                        <span className="shrink-0 rounded-full bg-primary/12 px-2 py-0 text-xs font-semibold text-primary tabular-nums">
                          {reg.uniqueIps} IP · {share}%
                        </span>
                      </div>
                      <div className="ml-6 mt-1 h-1 overflow-hidden rounded-full bg-muted">
                        <div className="h-full rounded-full bg-[var(--chart-1)]/80" style={{ width: `${pct}%` }} />
                      </div>
                      <div className="ml-6 mt-1 flex items-center justify-between gap-2 text-xs text-muted-foreground tabular-nums">
                        <span className="truncate">
                          {reg.cities.length > 0
                            ? reg.cities.slice(0, 3).map(c => `${c.label}(${c.uniqueIps})`).join(' · ')
                            : `v4 ${reg.ipv4Ips} · v6 ${reg.ipv6Ips}`}
                        </span>
                        <span className="shrink-0">{`${reg.activeConnections} 活跃${rate > 0 ? ` · ${formatRate(rate)}` : ''}`}</span>
                      </div>
                    </button>
                    {expanded && (
                      <div className="ml-6 mt-1.5 space-y-1 rounded-lg border border-border/60 bg-muted/20 p-2">
                        {(expandedAllRegionIps[reg.key] ? reg.ips : reg.ips.slice(0, 8)).map(item => (
                          <div key={item.ip} className="flex items-center justify-between gap-1.5 text-xs">
                            <button
                              type="button"
                              onClick={() => onSelectSourceIp(item.ip)}
                              className="min-w-0 flex-1 truncate text-left font-mono text-foreground hover:text-primary"
                              title={item.location ? `${item.ip} (${item.location})` : item.ip}
                            >
                              {item.ip}
                              {item.location && <span className="ml-1.5 font-sans text-muted-foreground">{item.location}</span>}
                            </button>
                            <span className="shrink-0 tabular-nums text-muted-foreground">{item.activeConnections} 条</span>
                            <button
                              type="button"
                              title={`查看 ${item.ip} 来源 IP 详情`}
                              aria-label={`查看 ${item.ip} 来源 IP 详情`}
                              onClick={() => onInspectSourceIp(item.ip)}
                              className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-primary/12 hover:text-primary"
                            >
                              <Radar size={11} />
                            </button>
                          </div>
                        ))}
                        {reg.ips.length > 8 && (
                          <button
                            type="button"
                            onClick={() => setExpandedAllRegionIps(prev => ({ ...prev, [reg.key]: !prev[reg.key] }))}
                            className="pt-0.5 text-xs font-medium text-primary hover:underline"
                          >
                            {expandedAllRegionIps[reg.key] ? '收起' : `展开该地区全部 ${reg.ips.length} 个 IP`}
                          </button>
                        )}
                      </div>
                    )}
                  </li>
                )
              })}
            </ol>
          </div>
        ) : (
          <p className="py-8 text-center text-xs text-muted-foreground">当前没有可统计的在线来源地区。</p>
        )
      )}

      {dimension === 'nodes' && (
        liveNodeRows.length > 0 ? (
          <ol className="max-h-68 divide-y divide-border/50 overflow-y-auto pr-1">
            {liveNodeRows.map((n, idx) => {
              const rate = n.upload_bps + n.download_bps
              const pct = Math.max(4, Math.min(100, Math.round((rate / maxNodeRate) * 100)))
              const name = nodeNames.get(n.node_id) ?? n.node_id
              return (
                <li key={n.node_id}>
                  <button
                    type="button"
                    onClick={() => onSelectNode(n.node_id)}
                    className="group w-full py-2 text-left text-xs hover:text-primary"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-2">
                        <span className={`w-4 shrink-0 text-xs tabular-nums ${idx < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                          {String(idx + 1).padStart(2, '0')}
                        </span>
                        <Server size={12} className="shrink-0 text-primary/80" />
                        <span className="truncate font-medium text-foreground group-hover:text-primary">{name}</span>
                      </div>
                      <span className="shrink-0 font-semibold tabular-nums text-foreground">
                        {n.rate_valid ? formatRate(rate) : '采样中'}
                      </span>
                    </div>
                    <div className="ml-6 mt-1 h-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full bg-primary/80" style={{ width: `${pct}%` }} />
                    </div>
                    <div className="ml-6 mt-1 flex items-center justify-between gap-2 text-xs text-muted-foreground tabular-nums">
                      <span>↓ {formatRate(n.download_bps)} · ↑ {formatRate(n.upload_bps)}</span>
                      <span>{n.active_connections} 活跃连接</span>
                    </div>
                  </button>
                </li>
              )
            })}
          </ol>
        ) : (
          <p className="py-8 text-center text-xs text-muted-foreground">当前没有在线上报节点。</p>
        )
      )}

      {(dimension === 'domains' || dimension === 'destination_ips') && (
        !rank?.sampled_nodes ? (
          <p className="py-8 text-center text-xs text-muted-foreground">暂无支持目标排行的有效节点采样。</p>
        ) : domainRows.length > 0 ? (
          <ol className="max-h-68 divide-y divide-border/50 overflow-y-auto pr-1">
            {domainRows.slice(0, 20).map((row, idx) => {
              const rate = row.upload_bps + row.download_bps
              const pct = Math.max(4, Math.min(100, Math.round((rate / maxTargetRate) * 100)))
              const isDomain = dimension === 'domains'
              const appMatch = isDomain
                ? identifyService({ domain: row.name })
                : identifyService({ ip: row.name, geo: row.geo })
              const totBytes = String(parseBytesSafe(row.upload_bytes) + parseBytesSafe(row.download_bytes))
              return (
                <li key={row.name}>
                  <button
                    type="button"
                    onClick={() => onDrill(dimension, row.name)}
                    className="group w-full py-2 text-left text-xs hover:text-primary"
                    aria-label={`查看 ${row.name} 的历史连接`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-1.5">
                        <span className={`w-4 shrink-0 text-xs tabular-nums ${idx < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                          {String(idx + 1).padStart(2, '0')}
                        </span>
                        <span className={`truncate font-medium text-foreground group-hover:text-primary ${isDomain ? '' : 'font-mono'}`} title={row.name}>
                          {row.name}
                        </span>
                        {appMatch && (
                          <span className={`shrink-0 rounded-full border px-1.5 py-0 text-xs font-medium ${serviceToneClass(appMatch.tone)}`}>
                            {appMatch.name}
                          </span>
                        )}
                      </div>
                      <span className="shrink-0 font-semibold tabular-nums text-foreground">
                        {rate > 0 ? formatRate(rate) : formatBytes(totBytes)}
                      </span>
                    </div>
                    <div className="ml-6 mt-1 h-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full bg-[var(--chart-1)]/75" style={{ width: `${pct}%` }} />
                    </div>
                    <div className="ml-6 mt-1 flex items-center justify-between gap-2 text-xs text-muted-foreground tabular-nums">
                      <span className="truncate">
                        {!isDomain && row.geo ? formatGeoLocation(row.geo) : `↓ ${formatRate(row.download_bps)} · ↑ ${formatRate(row.upload_bps)}`}
                      </span>
                      <span className="shrink-0">{`${row.active_connections} 活跃 · ${formatBytes(totBytes)}`}</span>
                    </div>
                  </button>
                </li>
              )
            })}
          </ol>
        ) : (
          <p className="py-8 text-center text-xs text-muted-foreground">当前没有可归属的活跃目标。</p>
        )
      )}
    </section>
  )
}

