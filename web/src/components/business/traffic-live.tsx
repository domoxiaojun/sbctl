import { useCallback, useEffect, useId, useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Segmented, Select, Tag } from 'antd'
import {
  Activity, ArrowDownLeft, ArrowUpRight, ChevronDown, ChevronRight,
  Download, Laptop, Maximize2, Pause, Play, Radar, Radio, Search, Server, User, X,
} from 'lucide-react'
import { Area, AreaChart, CartesianGrid, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { FilterSelect } from './common'
import { ConnectionDetailDrawer } from './connection-detail-drawer'
import { ClientIPProfileDrawer } from './client-ip-profile-drawer'
import { NocWallboard } from './noc-wallboard'
import { IPGeoBadge } from './ip-geo-badge'
import { QuickBlockTrigger } from './traffic-quick-block'
import type { UserRef } from './traffic-context'
import type { Region } from '@/components/atlas/regions'
import { formatGeoLocation, formatGeoNetwork, normalizeIpLiteral, portServiceInfo } from '@/lib/ip-geo'
import { identifyService, serviceToneClass, type ServiceMatch } from '@/lib/service-intel'
import { explainBlockedConnection } from '@/lib/block-reason'
import { TRAFFIC_DIRECTION_HINT } from '@/lib/connection-analysis'
import { SortableTh } from './sortable-header'
import { sortRows, toggleSort, type SortDir, type SortState } from '@/lib/table-sort'
import { downloadTrafficCsv, liveRankingCsv, liveSourceIpRankingCsv, type TrafficFilters } from '@/lib/traffic'
import type { LiveRankDimension } from '@/lib/connection-analysis'
import { formatBytes, formatClockTime, formatRate, formatTime } from '@/lib/format'
import { buildLiveChartSeries, formatCompactAxisRate, type LiveChartPoint, type LiveWindowSeconds } from '@/lib/live-chart'
import { aggregateLiveSourceIpRegions } from '@/lib/source-ip-regions'
import { useTimezone } from '@/lib/timezone'
import { useIsMobile } from '@/hooks/use-mobile'

function parseBytesSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

type TooltipPayloadItem = {
  payload?: LiveChartPoint
}

function LiveRateTooltip({
  active,
  payload,
  expected,
}: {
  active?: boolean
  payload?: TooltipPayloadItem[]
  expected: number
}) {
  const pt = active && payload && payload.length > 0 ? payload[0]?.payload : undefined
  if (!pt || (pt.downloadBps === null && pt.uploadBps === null)) return null
  const down = pt.downloadBps ?? 0
  const up = pt.uploadBps ?? 0
  return (
    <div className="min-w-44 rounded-xl border border-border/80 bg-card/92 px-3 py-2.5 text-xs shadow-lg backdrop-blur-xl">
      <div className="mb-1.5 flex items-center justify-between gap-3 border-b border-border/60 pb-1.5">
        <span className="font-mono font-semibold text-foreground tabular-nums">{pt.timeLabel}</span>
        <span className="text-[11px] text-muted-foreground tabular-nums">
          {expected > 0 ? `${pt.rateNodes}/${expected} 台` : `${pt.rateNodes} 台`}
        </span>
      </div>
      <div className="space-y-1 tabular-nums">
        <div className="flex items-center justify-between gap-4">
          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
            <span className="h-2 w-2 rounded-full bg-[var(--chart-1)]" />下载
          </span>
          <strong className="font-semibold text-foreground">{formatRate(down)}</strong>
        </div>
        <div className="flex items-center justify-between gap-4">
          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
            <span className="h-2 w-2 rounded-full bg-[var(--chart-2)]" />上传
          </span>
          <strong className="font-semibold text-foreground">{formatRate(up)}</strong>
        </div>
        <div className="mt-1 flex items-center justify-between gap-4 border-t border-border/50 pt-1 text-[11px] text-muted-foreground">
          <span>总吞吐 {formatRate(down + up)}</span>
          <span>{pt.activeConnections} 连接</span>
        </div>
      </div>
    </div>
  )
}

function LiveThroughputPanel({
  live,
  rateNodes,
  hasSamples,
}: {
  live: Schema['LiveTraffic']
  rateNodes: number
  hasSamples: boolean
}) {
  const gradId = useId().replace(/:/g, '')
  const { timeZone } = useTimezone()
  const [windowSec, setWindowSec] = useState<LiveWindowSeconds>(300)
  const [visibleSeries, setVisibleSeries] = useState<{ down: boolean; up: boolean }>({ down: true, up: true })

  const series = useMemo(
    () =>
      buildLiveChartSeries(
        live.history,
        live.as_of,
        windowSec,
        rateNodes > 0
          ? {
              timestamp: live.sampled_at || live.as_of,
              downloadBps: live.download_bps,
              uploadBps: live.upload_bps,
              activeConnections: live.active_connections,
              sampledNodes: live.fresh_node_count,
              rateNodes,
            }
          : undefined,
        timeZone,
      ),
    [live.history, live.as_of, live.sampled_at, live.download_bps, live.upload_bps, live.active_connections, live.fresh_node_count, rateNodes, windowSec, timeZone],
  )

  const toggleSeries = (key: 'down' | 'up') => {
    setVisibleSeries(prev => {
      const next = { ...prev, [key]: !prev[key] }
      if (!next.down && !next.up) return prev
      return next
    })
  }

  const totalLive = Math.max(0, live.download_bps) + Math.max(0, live.upload_bps)
  const downShare = totalLive > 0 ? Math.max(4, Math.min(96, Math.round((live.download_bps / totalLive) * 100))) : 50

  return (
    <div className="min-w-0 space-y-3.5 px-4 py-4 sm:p-5">
      {rateNodes > 0 ? (
        <div className="space-y-2">
          <div className="grid grid-cols-2 gap-2.5">
            <div className="kpi-tile px-3.5 py-2.5" data-accent="primary" title={TRAFFIC_DIRECTION_HINT}>
              <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <ArrowDownLeft size={13} className="text-[var(--chart-1)]" aria-hidden />
                  下载
                </span>
                {series.hasData && (
                  <span className="hidden text-[11px] text-muted-foreground tabular-nums sm:inline">
                    峰值 {formatRate(series.peakDown)}
                  </span>
                )}
              </div>
              <div className="numeric mt-1 break-words text-xl font-bold tracking-tight text-foreground sm:text-2xl">
                {formatRate(live.download_bps)}
              </div>
              {series.hasData && (
                <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
                  均值 {formatRate(series.avgDown)}
                </div>
              )}
            </div>

            <div className="kpi-tile px-3.5 py-2.5" data-accent="cyan" title={TRAFFIC_DIRECTION_HINT}>
              <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <ArrowUpRight size={13} className="text-[var(--chart-2)]" aria-hidden />
                  上传
                </span>
                {series.hasData && (
                  <span className="hidden text-[11px] text-muted-foreground tabular-nums sm:inline">
                    峰值 {formatRate(series.peakUp)}
                  </span>
                )}
              </div>
              <div className="numeric mt-1 break-words text-xl font-bold tracking-tight text-foreground sm:text-2xl">
                {formatRate(live.upload_bps)}
              </div>
              {series.hasData && (
                <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
                  均值 {formatRate(series.avgUp)}
                </div>
              )}
            </div>
          </div>

          <div className="flex h-1 w-full overflow-hidden rounded-full bg-muted/60" aria-hidden="true">
            <div
              className="h-full rounded-l-full transition-[width] duration-300"
              style={{ width: `${downShare}%`, background: 'linear-gradient(90deg, var(--chart-1), color-mix(in srgb, var(--chart-1) 72%, var(--chart-2)))' }}
            />
            <div
              className="h-full rounded-r-full transition-[width] duration-300"
              style={{ width: `${100 - downShare}%`, background: 'var(--chart-2)' }}
            />
          </div>
        </div>
      ) : (
        <p className="pb-1 text-sm text-muted-foreground">{hasSamples ? '等待下一次速率采样' : '暂无实时采样'}</p>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="切换显示通道">
          <button
            type="button"
            aria-pressed={visibleSeries.down}
            onClick={() => toggleSeries('down')}
            className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11.5px] font-medium transition-all ${
              visibleSeries.down
                ? 'border-[var(--chart-1)]/45 bg-[var(--chart-1)]/12 text-foreground'
                : 'border-border/60 bg-transparent text-muted-foreground opacity-60 hover:opacity-100'
            }`}
          >
            <span className="h-2 w-2 rounded-full bg-[var(--chart-1)]" />
            下载
          </button>
          <button
            type="button"
            aria-pressed={visibleSeries.up}
            onClick={() => toggleSeries('up')}
            className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11.5px] font-medium transition-all ${
              visibleSeries.up
                ? 'border-[var(--chart-2)]/45 bg-[var(--chart-2)]/12 text-foreground'
                : 'border-border/60 bg-transparent text-muted-foreground opacity-60 hover:opacity-100'
            }`}
          >
            <span className="h-2 w-2 rounded-full bg-[var(--chart-2)]" />
            上传
          </button>
        </div>
        <Segmented
          size="small"
          aria-label="实时速率时间窗口"
          value={windowSec}
          onChange={v => setWindowSec(v as LiveWindowSeconds)}
          options={[
            { label: '1 分钟', value: 60 },
            { label: '3 分钟', value: 180 },
            { label: '5 分钟', value: 300 },
          ]}
        />
      </div>

      {!series.hasData ? (
        <div className="grid h-52 place-items-center rounded-xl border border-dashed border-border/70 bg-muted/20 text-xs text-muted-foreground">
          当前时间窗口暂无有效速率采样
        </div>
      ) : (
        <div className="h-52 w-full select-none" role="img" aria-label="实时上下行速率趋势图">
          <ResponsiveContainer width="100%" height="100%">
            <AreaChart data={series.points} margin={{ top: 10, right: 10, left: -4, bottom: 0 }}>
              <defs>
                <linearGradient id={`live-down-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--chart-1)" stopOpacity={0.34} />
                  <stop offset="68%" stopColor="var(--chart-1)" stopOpacity={0.08} />
                  <stop offset="100%" stopColor="var(--chart-1)" stopOpacity={0} />
                </linearGradient>
                <linearGradient id={`live-up-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--chart-2)" stopOpacity={0.28} />
                  <stop offset="68%" stopColor="var(--chart-2)" stopOpacity={0.06} />
                  <stop offset="100%" stopColor="var(--chart-2)" stopOpacity={0} />
                </linearGradient>
              </defs>
              <CartesianGrid strokeDasharray="3 4" stroke="var(--border)" strokeOpacity={0.55} vertical={false} />
              <XAxis
                dataKey="timeLabel"
                minTickGap={42}
                tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                tickLine={false}
                axisLine={false}
              />
              <YAxis
                domain={[0, series.maxRate]}
                tickFormatter={val => formatCompactAxisRate(Number(val))}
                tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                tickLine={false}
                axisLine={false}
                width={58}
                tickCount={4}
              />
              <Tooltip
                cursor={{ stroke: 'var(--primary)', strokeOpacity: 0.45, strokeWidth: 1, strokeDasharray: '3 3' }}
                content={<LiveRateTooltip expected={live.expected_node_count} />}
              />
              {visibleSeries.down && series.avgDown > 0 && (
                <ReferenceLine y={series.avgDown} stroke="var(--chart-1)" strokeOpacity={0.32} strokeDasharray="4 4" />
              )}
              {visibleSeries.down && (
                <Area
                  type="monotone"
                  dataKey="downloadBps"
                  name="下载"
                  stroke="var(--chart-1)"
                  strokeWidth={2.2}
                  fill={`url(#live-down-${gradId})`}
                  dot={series.validCount <= 2 ? { r: 3, fill: 'var(--chart-1)', strokeWidth: 0 } : false}
                  activeDot={{ r: 4.5, fill: 'var(--chart-1)', stroke: 'var(--card)', strokeWidth: 2 }}
                  connectNulls={false}
                  isAnimationActive={false}
                />
              )}
              {visibleSeries.up && (
                <Area
                  type="monotone"
                  dataKey="uploadBps"
                  name="上传"
                  stroke="var(--chart-2)"
                  strokeWidth={1.9}
                  fill={`url(#live-up-${gradId})`}
                  dot={series.validCount <= 2 ? { r: 2.5, fill: 'var(--chart-2)', strokeWidth: 0 } : false}
                  activeDot={{ r: 4, fill: 'var(--chart-2)', stroke: 'var(--card)', strokeWidth: 2 }}
                  connectNulls={false}
                  isAnimationActive={false}
                />
              )}
            </AreaChart>
          </ResponsiveContainer>
        </div>
      )}
    </div>
  )
}

type LiveNodeRef = { id: string; name: string; region?: string; enabled?: boolean }
type LiveProps = {
  node?: string
  userId?: string
  nodes?: LiveNodeRef[]
  users?: UserRef[]
  search: TrafficFilters
  update: (next: TrafficFilters) => void
  onDrill: (dimension: 'domains' | 'destination_ips' | 'source_ips', target: string) => void
}

type ActiveConnSortKey = 'source' | 'inbound' | 'target' | 'outbound' | 'bps' | 'bytes' | 'started_at'

function LiveRanksPanel({
  live,
  nodeNames,
  dimension,
  onChangeDimension,
  onSelectSourceIp,
  onInspectSourceIp,
  onSelectNode,
  onDrill,
}: {
  live: Schema['LiveTraffic']
  nodeNames: Map<string, string>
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

  // Derive live Top Source IPs directly from active_items (with live bps + GeoCN).
  const liveSourceRows = useMemo(() => {
    const map = new Map<string, {
      ip: string
      upBps: number
      downBps: number
      bytes: bigint
      conns: number
      geo?: Schema['IPGeolocation']
    }>()
    for (const item of live.active_items ?? []) {
      const ip = item.source_ip || normalizeIpLiteral(item.source)
      if (!ip) continue
      const prev = map.get(ip)
      const bytes = BigInt(item.upload_bytes || '0') + BigInt(item.download_bytes || '0')
      const up = Math.max(0, item.upload_bps ?? 0)
      const down = Math.max(0, item.download_bps ?? 0)
      if (prev) {
        prev.upBps += up
        prev.downBps += down
        prev.bytes += bytes
        prev.conns++
        if (!prev.geo && item.source_geo) prev.geo = item.source_geo
      } else {
        map.set(ip, { ip, upBps: up, downBps: down, bytes, conns: 1, geo: item.source_geo })
      }
    }
    return [...map.values()].sort((a, b) => (b.upBps + b.downBps) - (a.upBps + a.downBps) || (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : b.conns - a.conns))
  }, [live.active_items])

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
      return `${row.ip} ${geoLine}`.toLowerCase().includes(q)
    })
  }, [liveSourceRows, sourceIpFilter])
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
            导出全量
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
            {liveSourceRows.length > 10 && (
              <div className="relative">
                <Search size={12} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" />
                <input
                  type="search"
                  value={sourceIpFilter}
                  onChange={e => setSourceIpFilter(e.target.value)}
                  placeholder={`在全部 ${liveSourceRows.length} 个在线来源 IP 中筛选 IP / 地区 / 运营商…`}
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
                      <li key={row.ip} className="flex items-center gap-1">
                        <button
                          type="button"
                          onClick={() => onSelectSourceIp(row.ip)}
                          className="group min-w-0 flex-1 py-2 text-left text-xs hover:text-primary"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex min-w-0 items-center gap-2">
                              <span className={`min-w-5 shrink-0 text-[11px] tabular-nums ${rankNum <= 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                                {String(rankNum).padStart(2, '0')}
                              </span>
                              <code className="truncate font-mono font-medium text-foreground group-hover:text-primary">{row.ip}</code>
                            </div>
                            <span className="shrink-0 font-semibold tabular-nums text-foreground">
                              {rate > 0 ? formatRate(rate) : formatBytes(row.bytes.toString())}
                            </span>
                          </div>
                          <div className="ml-6 mt-1 h-1 overflow-hidden rounded-full bg-muted">
                            <div className="h-full rounded-full bg-[var(--chart-1)]/80" style={{ width: `${pct}%` }} />
                          </div>
                          <div className="ml-6 mt-1 flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
                            <span className="truncate">{geoLine || '离线库未命中'}</span>
                            <span className="shrink-0 tabular-nums">{`${row.conns} 活跃 · ${formatBytes(row.bytes.toString())}`}</span>
                          </div>
                        </button>
                        <button
                          type="button"
                          title={`查看 ${row.ip} 360° 行为档案`}
                          aria-label={`查看 ${row.ip} 360° 行为档案`}
                          onClick={() => onInspectSourceIp(row.ip)}
                          className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-primary/12 hover:text-primary"
                        >
                          <Radar size={13} />
                        </button>
                      </li>
                    )
                  })}
                </ol>
                {filteredLiveSourceRows.length > 30 && (
                  <div className="flex items-center justify-between border-t border-border/50 pt-1.5 text-[11px] text-muted-foreground tabular-nums">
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
            <div className="flex items-center justify-between text-[11px] text-muted-foreground tabular-nums">
              <span>当前在线 {totalLiveUniqueIps.toLocaleString()} 个独立发起 IP · 覆盖 {liveSourceRegions.length} 个地区</span>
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
                          <span className={`w-4 shrink-0 text-[11px] tabular-nums ${idx < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                            {String(idx + 1).padStart(2, '0')}
                          </span>
                          <span className="truncate font-medium text-foreground group-hover:text-primary">{reg.label}</span>
                        </div>
                        <span className="shrink-0 rounded-full bg-primary/12 px-2 py-0 text-[11px] font-semibold text-primary tabular-nums">
                          {reg.uniqueIps} IP · {share}%
                        </span>
                      </div>
                      <div className="ml-6 mt-1 h-1 overflow-hidden rounded-full bg-muted">
                        <div className="h-full rounded-full bg-[var(--chart-1)]/80" style={{ width: `${pct}%` }} />
                      </div>
                      <div className="ml-6 mt-1 flex items-center justify-between gap-2 text-[11px] text-muted-foreground tabular-nums">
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
                          <div key={item.ip} className="flex items-center justify-between gap-1.5 text-[11px]">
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
                              title={`查看 ${item.ip} 360° 行为档案`}
                              aria-label={`查看 ${item.ip} 360° 行为档案`}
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
                            className="pt-0.5 text-[11px] font-medium text-primary hover:underline"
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
                        <span className={`w-4 shrink-0 text-[11px] tabular-nums ${idx < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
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
                    <div className="ml-6 mt-1 flex items-center justify-between gap-2 text-[11px] text-muted-foreground tabular-nums">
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
                        <span className={`w-4 shrink-0 text-[11px] tabular-nums ${idx < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                          {String(idx + 1).padStart(2, '0')}
                        </span>
                        <span className={`truncate font-medium text-foreground group-hover:text-primary ${isDomain ? '' : 'font-mono'}`} title={row.name}>
                          {row.name}
                        </span>
                        {appMatch && (
                          <span className={`shrink-0 rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(appMatch.tone)}`}>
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
                    <div className="ml-6 mt-1 flex items-center justify-between gap-2 text-[11px] text-muted-foreground tabular-nums">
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

export function TrafficLivePanel({ node, userId, nodes = [], users = [], search, update, onDrill }: LiveProps) {
  const isMobile = useIsMobile()
  const scopeKey = `${node ?? ''}|${userId ?? ''}`
  const [stream, setStream] = useState<{ scopeKey: string; data: Schema['LiveTraffic']; connected: boolean } | null>(null)
  const streamData = stream?.scopeKey === scopeKey ? stream?.data : undefined
  const streamConnected = Boolean(streamData && stream?.connected)
  const [showActive, setShowActive] = useState(true)
  const [liveViewMode, setLiveViewMode] = useState<'table' | 'by_source'>('table')
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({})
  const [selectedConnKey, setSelectedConnKey] = useState<string | null>(null)
  const [externalDetailRow, setExternalDetailRow] = useState<Schema['TrafficConnection'] | null>(null)
  const [inspectedSourceIp, setInspectedSourceIp] = useState<string | null>(null)
  const [wallboardOpen, setWallboardOpen] = useState(false)
  const [activeFilter, setActiveFilter] = useState('')
  const [activeSourceIp, setActiveSourceIp] = useState<string | undefined>(undefined)
  const [activeNet, setActiveNet] = useState<'all' | 'tcp' | 'udp'>('all')
  const [hideDirect, setHideDirect] = useState(false)
  const [activeSort, setActiveSort] = useState<SortState<ActiveConnSortKey>>({ key: 'bps', dir: 'desc' })
  const handleActiveSort = (column: ActiveConnSortKey, defaultDir: SortDir) => setActiveSort(prev => toggleSort(prev, column, defaultDir))
  const [frozen, setFrozen] = useState<{ scopeKey: string; data: Schema['LiveTraffic'] } | null>(null)
  const [visible, setVisible] = useState(() => typeof document === 'undefined' ? true : document.visibilityState !== 'hidden')
  const [online, setOnline] = useState(() => typeof navigator === 'undefined' ? true : navigator.onLine !== false)
  const [fallbackArmedFor, setFallbackArmedFor] = useState<{ scopeKey: string; armed: boolean }>(() => ({
    scopeKey,
    armed: typeof EventSource === 'undefined',
  }))
  const fallbackArmed = typeof EventSource === 'undefined' || (fallbackArmedFor.scopeKey === scopeKey && fallbackArmedFor.armed)
  const frozenData = frozen && frozen.scopeKey === scopeKey ? frozen.data : undefined
  const isFrozen = Boolean(frozenData)
  const markDisconnected = useCallback(() => setStream(previous => previous?.connected ? { ...previous, connected: false } : previous), [])

  const nodeNames = useMemo(() => new Map(nodes.map(n => [n.id, n.name])), [nodes])
  const nodeRegions = useMemo(() => {
    const map = new Map<string, string>()
    for (const n of nodes) if (n.region) map.set(n.id, n.region)
    return map
  }, [nodes])
  const activeUserName = userId ? (users.find(u => u.id === userId)?.display_name || userId) : undefined
  const rankDimension: LiveRankDimension = search.live_dimension ?? 'source_ips'

  useEffect(() => {
    if (typeof document === 'undefined') return
    const onVisibility = () => {
      setVisible(document.visibilityState !== 'hidden')
      if (document.visibilityState === 'hidden') markDisconnected()
    }
    document.addEventListener('visibilitychange', onVisibility)
    return () => document.removeEventListener('visibilitychange', onVisibility)
  }, [markDisconnected])

  useEffect(() => {
    if (typeof window === 'undefined') return
    const onOnline = () => setOnline(true)
    const onOffline = () => { setOnline(false); markDisconnected() }
    window.addEventListener('online', onOnline)
    window.addEventListener('offline', onOffline)
    return () => {
      window.removeEventListener('online', onOnline)
      window.removeEventListener('offline', onOffline)
    }
  }, [markDisconnected])

  useEffect(() => {
    if (!visible || !online || isFrozen || typeof EventSource === 'undefined') return
    const qs = new URLSearchParams()
    if (node) qs.set('node', node)
    if (userId) qs.set('user_id', userId)
    const url = `/api/v1/traffic/live/stream${qs.toString() ? `?${qs.toString()}` : ''}`
    let closed = false
    let attempt = 0
    let es: EventSource | null = null
    let heartbeatTimeout: number | undefined
    let reconnectTimeout: number | undefined
    const fallbackTimer = window.setTimeout(() => { if (!closed) setFallbackArmedFor({ scopeKey, armed: true }) }, 1_500)

    const closeStream = () => {
      window.clearTimeout(heartbeatTimeout)
      if (es) {
        es.close()
        es = null
      }
    }

    const scheduleReconnect = () => {
      if (closed) return
      markDisconnected()
      setFallbackArmedFor({ scopeKey, armed: true })
      const base = Math.min(30_000, 3_000 * 2 ** Math.min(attempt, 4))
      const delay = Math.round(base * (0.8 + Math.random() * 0.4))
      attempt++
      window.clearTimeout(reconnectTimeout)
      reconnectTimeout = window.setTimeout(connect, delay)
    }

    const armTimeout = (current: EventSource) => {
      window.clearTimeout(heartbeatTimeout)
      heartbeatTimeout = window.setTimeout(() => {
        if (es === current) {
          closeStream()
          scheduleReconnect()
        }
      }, 15_000)
    }

    function connect() {
      if (closed) return
      closeStream()
      const current = new EventSource(url, { withCredentials: true })
      es = current
      armTimeout(current)
      current.onmessage = event => {
        if (closed || es !== current) return
        try {
          const parsed = JSON.parse(event.data) as Schema['LiveTraffic']
          if (!parsed || !Array.isArray(parsed.history) || !Array.isArray(parsed.active_items)) return
          attempt = 0
          window.clearTimeout(fallbackTimer)
          armTimeout(current)
          setFallbackArmedFor({ scopeKey, armed: false })
          setStream({ scopeKey, data: parsed, connected: true })
        } catch {
          // ignore malformed frame
        }
      }
      current.onerror = () => {
        if (es !== current) return
        closeStream()
        scheduleReconnect()
      }
    }

    connect()
    return () => {
      closed = true
      window.clearTimeout(fallbackTimer)
      window.clearTimeout(reconnectTimeout)
      closeStream()
    }
  }, [node, userId, scopeKey, visible, online, isFrozen, markDisconnected])

  const fallback = useQuery({
    queryKey: ['traffic-live', node ?? '', userId ?? ''],
    queryFn: ({ signal }) => api.trafficLive(node, signal, userId),
    enabled: visible && online && !isFrozen && fallbackArmed && !streamConnected,
    refetchInterval: 2_500,
  })

  const latest = streamConnected ? streamData : [streamData, fallback.data].reduce<Schema['LiveTraffic'] | undefined>((newest, candidate) =>
    candidate && (!newest || Date.parse(candidate.as_of) > Date.parse(newest.as_of)) ? candidate : newest, undefined)
  const live = frozenData ?? latest

  const wallboardRegions = useMemo<Region[]>(() => {
    const freshByNode = new Map((live?.nodes ?? []).map(n => [n.node_id, n.fresh]))
    const hasLiveNodes = freshByNode.size > 0
    const selectedSet = node ? new Set(node.split(',').map(s => s.trim()).filter(Boolean)) : null
    const map = new Map<string, Region>()
    for (const n of nodes) {
      if (n.enabled === false) continue
      if (selectedSet && !selectedSet.has(n.id)) continue
      const code = (n.region || 'zz').trim().toLowerCase()
      const isOnline = hasLiveNodes ? Boolean(freshByNode.get(n.id)) : false
      const cur = map.get(code)
      if (cur) {
        cur.node_count++
        if (isOnline) cur.online_count++
      } else {
        map.set(code, { id: code, name: code.toUpperCase(), node_count: 1, online_count: isOnline ? 1 : 0 })
      }
    }
    return [...map.values()]
  }, [nodes, node, live?.nodes])

  const wallboardScopeLabel = useMemo(() => {
    const parts: string[] = []
    if (node) {
      const ids = node.split(',').map(s => s.trim()).filter(Boolean)
      if (ids.length === 1) parts.push(`节点：${nodeNames.get(ids[0]) ?? ids[0]}`)
      else if (ids.length > 1) parts.push(`已选 ${ids.length} 台节点`)
    }
    if (activeUserName) parts.push(`用户：${activeUserName}`)
    return parts.length ? parts.join(' · ') : undefined
  }, [node, nodeNames, activeUserName])

  const activeSourceOptions = useMemo(() => {
    const raw = live?.active_items ?? []
    const byIp = new Map<string, { ip: string; count: number; rate: number; geo: string }>()
    for (const item of raw) {
      const ip = item.source_ip || normalizeIpLiteral(item.source)
      if (!ip) continue
      const rate = Math.max(0, item.upload_bps ?? 0) + Math.max(0, item.download_bps ?? 0)
      const existing = byIp.get(ip)
      if (existing) {
        existing.count++
        existing.rate += rate
      } else {
        byIp.set(ip, { ip, count: 1, rate, geo: item.source_geo ? formatGeoLocation(item.source_geo) : '' })
      }
    }
    const list = [...byIp.values()].sort((a, b) => b.rate - a.rate || b.count - a.count || a.ip.localeCompare(b.ip))
    return list.map(entry => ({
      value: entry.ip,
      searchText: `${entry.ip} ${entry.geo}`.toLowerCase(),
      shortLabel: entry.ip,
      label: (
        <div className="py-0.5 text-xs">
          <div className="flex items-center justify-between gap-2">
            <code className="truncate font-mono font-medium">{entry.ip}</code>
            <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
              {entry.rate > 0 ? `${formatRate(entry.rate)} · ` : ''}{entry.count} 条
            </span>
          </div>
          {entry.geo && <div className="truncate text-[11px] text-muted-foreground">{entry.geo}</div>}
        </div>
      ),
    }))
  }, [live?.active_items])

  const filteredActive = useMemo(() => {
    const raw = live?.active_items ?? []
    const q = activeFilter.trim().toLowerCase()
    const filtered = raw.filter(item => {
      if (userId && item.user_id !== userId) return false
      if (hideDirect && (item.inbound_type || '').toLowerCase() === 'direct') return false
      if (activeNet !== 'all' && (item.network || '').toLowerCase() !== activeNet) return false
      const srcIp = item.source_ip || normalizeIpLiteral(item.source)
      if (activeSourceIp && srcIp !== activeSourceIp) return false
      if (!q) return true
      return [
        item.node_id, nodeNames.get(item.node_id), item.inbound, item.inbound_type, item.domain, item.destination_ip,
        item.destination, srcIp, item.outbound, item.rule, item.user_id,
        item.source_geo?.country, item.source_geo?.city, item.destination_geo?.country, item.destination_geo?.city,
      ].filter(Boolean).join(' ').toLowerCase().includes(q)
    })
    return sortRows(filtered, activeSort, {
      source: item => item.source_ip || normalizeIpLiteral(item.source) || '',
      inbound: item => `${item.node_id} ${item.inbound || ''}`,
      target: item => item.domain || item.destination_ip || '',
      outbound: item => item.outbound || '',
      bps: item => (item.upload_bps ?? -1) + (item.download_bps ?? -1),
      bytes: item => parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes),
      started_at: item => Date.parse(item.started_at || '') || 0,
    }, item => item.connection_id)
  }, [live?.active_items, userId, activeFilter, activeSourceIp, activeNet, hideDirect, activeSort, nodeNames])

  const groupedBySource = useMemo(() => {
    const map = new Map<string, {
      ip: string
      geo?: Schema['IPGeolocation']
      upBps: number
      downBps: number
      bytes: bigint
      rows: Schema['TrafficConnection'][]
      services: Map<string, ServiceMatch>
      nodes: Set<string>
    }>()
    for (const item of filteredActive) {
      const ip = item.source_ip || normalizeIpLiteral(item.source) || '未记录来源 IP'
      const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
      const svc = identifyService({ domain: item.domain, ip: dstIp, geo: item.destination_geo })
      const up = Math.max(0, item.upload_bps ?? 0)
      const down = Math.max(0, item.download_bps ?? 0)
      const bytes = parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)
      let g = map.get(ip)
      if (!g) {
        g = { ip, geo: item.source_geo, upBps: 0, downBps: 0, bytes: 0n, rows: [], services: new Map(), nodes: new Set() }
        map.set(ip, g)
      }
      if (!g.geo && item.source_geo) g.geo = item.source_geo
      g.upBps += up
      g.downBps += down
      g.bytes += bytes
      g.rows.push(item)
      g.nodes.add(nodeNames.get(item.node_id) ?? item.node_id)
      if (svc) g.services.set(svc.id, svc)
    }
    return [...map.values()].sort((a, b) =>
      (b.upBps + b.downBps) - (a.upBps + a.downBps) ||
      (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : a.ip.localeCompare(b.ip)),
    )
  }, [filteredActive, nodeNames])

  const selectedIndex = useMemo(() => {
    if (!selectedConnKey) return -1
    return filteredActive.findIndex(item => `${item.node_id}/${item.connection_id}` === selectedConnKey)
  }, [filteredActive, selectedConnKey])
  const selectedRow = selectedIndex >= 0 ? filteredActive[selectedIndex] : externalDetailRow

  if (!live) {
    return (
      <section className="flex flex-wrap items-center justify-between gap-3 rounded-xl border bg-card p-4 text-sm text-muted-foreground" aria-live="polite">
        <span>{!online ? '网络已断开，无法获取实时数据' : fallback.isError ? `实时数据暂时无法连接${fallback.error?.message ? `（${fallback.error.message}）` : ''}` : '正在连接实时数据…'}</span>
        {online && fallback.isError && (
          <Button type="button" size="sm" variant="outline" onClick={() => { void fallback.refetch() }}>重试连接</Button>
        )}
      </section>
    )
  }
  const hasSamples = live.fresh_node_count > 0
  const rateNodes = live.rate_node_count ?? live.fresh_node_count
  const mode = frozenData ? '已暂停' : !online ? '网络离线' : !visible ? '后台暂停' : streamConnected ? '实时推送' : fallback.isError ? '连接异常' : latest === streamData ? '重连中' : '定时刷新'

  const handleDrawerFilter = (patch: TrafficFilters) => {
    update({ traffic_view: 'connections', ...patch })
  }

  return (
    <div className="min-w-0 space-y-4">
      <section className="panel min-w-0 overflow-hidden" aria-label="实时速率与热点排行">
        <header className="panel-header-band flex flex-wrap items-center justify-between gap-2 px-4 py-3 sm:px-5">
          <div className="flex min-w-0 flex-wrap items-center gap-2.5">
            <Radio size={15} className={streamConnected && !frozenData ? 'text-primary' : 'text-muted-foreground'} aria-hidden />
            <h2 className="text-sm font-semibold">实时态势</h2>
            <span className={`inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium ${
              streamConnected && !frozenData
                ? 'border-[var(--chart-2)]/35 bg-[var(--chart-2)]/10 text-foreground'
                : 'border-border/70 bg-muted/60 text-muted-foreground'
            }`}>
              {streamConnected && !frozenData && <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-[var(--chart-2)]" />}
              {mode}
            </span>
            <span className="text-xs text-muted-foreground tabular-nums">
              {`${live.fresh_node_count}/${live.expected_node_count} 台上报${live.sampled_at ? ` · ${formatTime(live.sampled_at, true)}` : ''}`}
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <AntButton
              size="small"
              icon={<Maximize2 size={12} className="text-primary" />}
              onClick={() => setWallboardOpen(true)}
            >
              态势大屏
            </AntButton>
            {(hasSamples || frozenData) && (
              <AntButton
                size="small"
                type={frozenData ? 'primary' : 'default'}
                icon={frozenData ? <Play size={13} /> : <Pause size={13} />}
                onClick={() => setFrozen(frozenData ? null : latest ? { scopeKey, data: latest } : null)}
              >
                {frozenData ? '恢复刷新' : '暂停冻结'}
              </AntButton>
            )}
            {hasSamples && (
              <AntButton
                size="small"
                icon={<Activity size={13} />}
                aria-expanded={showActive}
                aria-controls="traffic-live-connections"
                onClick={() => setShowActive(v => !v)}
              >
                {showActive ? `收起活跃连接 (${live.active_connections})` : `展开活跃连接 (${live.active_connections})`}
              </AntButton>
            )}
          </div>
        </header>

        <div className="grid min-w-0 xl:grid-cols-[minmax(0,1.35fr)_minmax(0,1fr)]">
          <LiveThroughputPanel live={live} rateNodes={rateNodes} hasSamples={hasSamples} />
          <LiveRanksPanel
            live={live}
            nodeNames={nodeNames}
            dimension={rankDimension}
            onChangeDimension={dim => update({ live_dimension: dim })}
            onSelectSourceIp={ip => {
              setActiveSourceIp(prev => (prev === ip ? undefined : ip))
              setShowActive(true)
            }}
            onInspectSourceIp={ip => setInspectedSourceIp(ip)}
            onSelectNode={nid => update({ node: node === nid ? undefined : nid })}
            onDrill={onDrill}
          />
        </div>
      </section>

      {hasSamples && showActive && (
        <section id="traffic-live-connections" className="panel min-w-0 space-y-3 p-3.5 sm:p-4" aria-label="实时活跃连接">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2.5">
              <h3 className="text-sm font-semibold text-foreground">
                实时活跃连接
                <span className="ml-1.5 text-xs font-normal text-muted-foreground tabular-nums">
                  ({filteredActive.length}{filteredActive.length !== (live.active_items?.length ?? 0) ? ` / ${live.active_items?.length ?? 0}` : ''})
                </span>
              </h3>
              <Segmented
                size="small"
                aria-label="实时连接展示模式"
                value={liveViewMode}
                onChange={v => setLiveViewMode(v as 'table' | 'by_source')}
                options={[
                  { value: 'table', label: '平铺连接' },
                  { value: 'by_source', label: '按发起 IP 分组' },
                ]}
              />
              {userId && (
                <Tag color="blue" closable onClose={() => update({ user_id: undefined })} className="!m-0 text-[11px]">
                  <span className="inline-flex items-center gap-1">
                    <User size={11} />
                    用户：{activeUserName}（实时速率与排行已按该用户聚合）
                  </span>
                </Tag>
              )}
            </div>

            <div className="grid w-full grid-cols-2 items-center gap-2 sm:flex sm:w-auto sm:flex-wrap">
              <Select
                allowClear
                showSearch
                size="middle"
                aria-label="按发起连接 IP 筛选实时连接"
                className="col-span-2 w-full sm:col-span-1 sm:w-56"
                placeholder={
                  <span className="inline-flex items-center gap-1.5 text-xs">
                    <Laptop size={12} className="text-primary" />
                    <span>选择发起连接 IP</span>
                  </span>
                }
                value={activeSourceIp}
                optionLabelProp="shortLabel"
                filterOption={(q, opt) => (opt?.searchText ?? '').includes(q.trim().toLowerCase())}
                options={activeSourceOptions}
                onChange={val => setActiveSourceIp(val || undefined)}
                popupMatchSelectWidth={300}
              />
              <div className="relative col-span-2 sm:col-span-1">
                <Search size={13} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden />
                <Input
                  className="h-8 w-full pl-8 pr-6 text-xs sm:w-52"
                  aria-label="筛选实时活跃连接"
                  placeholder="搜索域名 / IP / 节点 / 出站…"
                  value={activeFilter}
                  onChange={e => setActiveFilter(e.target.value)}
                />
                {activeFilter && (
                  <button
                    type="button"
                    aria-label="清空实时搜索"
                    onClick={() => setActiveFilter('')}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                  >
                    <X size={12} />
                  </button>
                )}
              </div>
              <FilterSelect
                label="实时传输层过滤"
                triggerClassName="!h-8 !min-h-8 text-xs"
                value={activeNet}
                onChange={v => setActiveNet(v as 'all' | 'tcp' | 'udp')}
                options={[{ value: 'all', label: 'TCP/UDP' }, { value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]}
              />
              <AntButton
                size="middle"
                type={hideDirect ? 'primary' : 'default'}
                className="w-full !text-xs sm:w-auto"
                onClick={() => setHideDirect(v => !v)}
              >
                隐藏 L4
              </AntButton>
            </div>
          </div>

          {liveViewMode === 'by_source' ? (
            groupedBySource.length > 0 ? (
              <div className="grid gap-2">
                {groupedBySource.map(group => {
                  const open = Boolean(expandedGroups[group.ip])
                  const rate = group.upBps + group.downBps
                  const geoLine = group.geo ? [formatGeoLocation(group.geo), formatGeoNetwork(group.geo, true)].filter(Boolean).join(' · ') : ''
                  return (
                    <div key={group.ip} className="overflow-hidden rounded-xl border border-border/75 bg-card/75">
                      <div className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-2.5">
                        <button
                          type="button"
                          onClick={() => setExpandedGroups(prev => ({ ...prev, [group.ip]: !prev[group.ip] }))}
                          className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                        >
                          <span className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                            {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                          </span>
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <code className="truncate font-mono text-xs font-semibold text-foreground">{group.ip}</code>
                              <Tag className="!m-0 text-[10.5px] tabular-nums">{group.rows.length} 活跃</Tag>
                              {[...group.services.values()].slice(0, 4).map(s => (
                                <span key={s.id} className={`rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(s.tone)}`}>
                                  {s.name}
                                </span>
                              ))}
                            </div>
                            <div className="mt-0.5 flex flex-wrap items-center gap-x-3 text-[11px] text-muted-foreground">
                              {geoLine && <span className="truncate">{geoLine}</span>}
                              <span>{[...group.nodes].slice(0, 3).join('、')}</span>
                            </div>
                          </div>
                        </button>
                        <div className="flex shrink-0 items-center gap-3 text-right text-xs tabular-nums">
                          <div>
                            <div className="font-semibold text-foreground">{rate > 0 ? formatRate(rate) : formatBytes(group.bytes.toString())}</div>
                            <div className="text-[11px] text-muted-foreground">↓ {formatRate(group.downBps)} · ↑ {formatRate(group.upBps)}</div>
                          </div>
                          {group.ip !== '未记录来源 IP' && (
                            <div className="flex items-center gap-1.5">
                              <AntButton size="small" onClick={() => setInspectedSourceIp(group.ip)}>
                                360° 画像
                              </AntButton>
                              <AntButton size="small" onClick={() => onDrill('source_ips', group.ip)}>
                                历史审计
                              </AntButton>
                            </div>
                          )}
                        </div>
                      </div>
                      {open && (
                        <div className="divide-y divide-border/50 border-t border-border/60 bg-muted/15 px-3.5 py-1.5">
                          {group.rows.map(item => {
                            const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
                            const itemRate = Math.max(0, item.upload_bps ?? 0) + Math.max(0, item.download_bps ?? 0)
                            return (
                              <button
                                key={`${item.node_id}/${item.connection_id}`}
                                type="button"
                                onClick={() => setSelectedConnKey(`${item.node_id}/${item.connection_id}`)}
                                className="flex w-full flex-wrap items-center justify-between gap-2 py-1.5 text-left text-xs hover:text-primary"
                              >
                                <div className="flex min-w-0 items-center gap-2">
                                  <span className="truncate font-medium text-foreground">{item.domain || dstIp || '未知目标'}</span>
                                  <span className="text-[11px] text-muted-foreground">
                                    {nodeNames.get(item.node_id) ?? item.node_id} · {item.outbound || '—'}
                                  </span>
                                </div>
                                <div className="flex shrink-0 items-center gap-2 tabular-nums">
                                  <span className="font-medium text-foreground">{itemRate > 0 ? formatRate(itemRate) : formatBytes(String(BigInt(item.upload_bytes || '0') + BigInt(item.download_bytes || '0')))}</span>
                                  <ChevronRight size={13} className="text-muted-foreground" />
                                </div>
                              </button>
                            )
                          })}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            ) : (
              <p className="py-6 text-center text-xs text-muted-foreground">没有匹配筛选条件的实时连接。</p>
            )
          ) : isMobile ? (
            filteredActive.length > 0 ? (
              <div className="surface-well space-y-2 rounded-xl p-2">
                {filteredActive.map(item => {
                  const rowKey = `${item.node_id}/${item.connection_id}`
                  const srcIp = item.source_ip || normalizeIpLiteral(item.source)
                  const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
                  const svc = portServiceInfo(item.destination_port)
                  const appMatch = identifyService({ domain: item.domain, ip: dstIp, geo: item.destination_geo })
                  const isL4Forward = (item.inbound_type || '').toLowerCase() === 'direct'
                  const blockReason = explainBlockedConnection(item)
                  const nodeLabel = nodeNames.get(item.node_id) ?? item.node_id
                  const itemRate = Math.max(0, item.upload_bps ?? 0) + Math.max(0, item.download_bps ?? 0)
                  const totalBytesStr = formatBytes(String(parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)))
                  return (
                    <div
                      key={rowKey}
                      role="button"
                      tabIndex={0}
                      onClick={() => setSelectedConnKey(rowKey)}
                      onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); setSelectedConnKey(rowKey) } }}
                      className={`space-y-1.5 rounded-xl border border-[var(--tile-border)] bg-card px-3 py-2.5 text-xs shadow-xs transition-colors active:bg-primary/[0.08] ${
                        selectedConnKey === rowKey ? 'border-primary/50 bg-primary/[0.06]' : ''
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="truncate font-semibold text-foreground">
                              {item.domain || dstIp || '目标未知'}
                            </span>
                            {appMatch && (
                              <span className={`shrink-0 rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(appMatch.tone)}`}>
                                {appMatch.name}
                              </span>
                            )}
                            {isL4Forward && <Tag color="orange" className="!m-0 shrink-0 text-[10px] leading-4">L4</Tag>}
                            {svc && !appMatch && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 shrink-0 text-[10px] leading-4">{svc.name}</Tag>}
                          </div>
                        </div>
                        <div className="shrink-0 text-right tabular-nums">
                          <div className="font-semibold text-foreground">
                            {itemRate > 0 ? formatRate(itemRate) : totalBytesStr}
                          </div>
                          <div className="text-[10.5px] text-muted-foreground">
                            {itemRate > 0 ? totalBytesStr : formatClockTime(item.started_at)}
                          </div>
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-0.5 text-[11px] text-muted-foreground">
                        <span className="min-w-0 truncate">
                          <code className="font-mono text-primary">{srcIp || '未记录'}</code>
                          {item.source_geo ? ` · ${formatGeoLocation(item.source_geo)}` : ''}
                        </span>
                        <span className="shrink-0 tabular-nums">
                          {nodeLabel} → {item.outbound || '—'}
                          {blockReason.blocked && <Tag color="error" className="!ml-1 !mr-0 text-[10px] leading-4">拦截</Tag>}
                        </span>
                      </div>
                      {blockReason.blocked && (
                        <div className="truncate text-[11px] font-medium text-destructive/90">
                          {blockReason.summary}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            ) : (
              <p className="py-6 text-center text-xs text-muted-foreground">
                {activeFilter || activeSourceIp || userId || activeNet !== 'all' || hideDirect
                  ? '没有匹配筛选条件的实时活跃连接。'
                  : '当前没有活跃传输连接。'}
              </p>
            )
          ) : (
            <div className="overflow-x-auto rounded-xl border border-border/75">
              <table className="w-full text-xs">
                <thead className="bg-muted/60">
                  <tr className="border-b text-left text-muted-foreground">
                    <SortableTh column="source" label="发起 IP / 归属地" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="target" label="目标应用 / 域名 / IP" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="inbound" label="节点 / 入站" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="outbound" label="出站 / 规则" sort={activeSort} onSort={handleActiveSort} defaultDir="asc" className="px-3 py-2" />
                    <SortableTh column="bps" label="实时速率" sort={activeSort} onSort={handleActiveSort} align="right" className="px-3 py-2" />
                    <SortableTh column="bytes" label="已传输" sort={activeSort} onSort={handleActiveSort} align="right" className="px-3 py-2" />
                    <th className="w-9 px-2 py-2" scope="col"><span className="sr-only">详情</span></th>
                  </tr>
                </thead>
                <tbody>
                  {filteredActive.map(item => {
                    const rowKey = `${item.node_id}/${item.connection_id}`
                    const srcIp = item.source_ip || normalizeIpLiteral(item.source)
                    const dstIp = item.destination_ip || normalizeIpLiteral(item.destination)
                    const svc = portServiceInfo(item.destination_port)
                    const appMatch = identifyService({ domain: item.domain, ip: dstIp, geo: item.destination_geo })
                    const isL4Forward = (item.inbound_type || '').toLowerCase() === 'direct'
                    const blockReason = explainBlockedConnection(item)
                    const nodeLabel = nodeNames.get(item.node_id) ?? item.node_id
                    return (
                      <tr
                        key={rowKey}
                        onClick={e => {
                          if ((e.target as HTMLElement).closest('button, a, [role="dialog"]')) return
                          setSelectedConnKey(rowKey)
                        }}
                        className={`group/row cursor-pointer border-b align-middle transition-colors last:border-0 ${
                          selectedConnKey === rowKey ? 'bg-primary/[0.08]' : 'hover:bg-primary/[0.04]'
                        }`}
                      >
                        <td className="max-w-44 px-3 py-2">
                          {srcIp ? (
                            <button
                              type="button"
                              className="block truncate font-mono text-primary hover:underline text-left"
                              onClick={() => onDrill('source_ips', srcIp)}
                            >
                              {srcIp}
                            </button>
                          ) : <span className="text-muted-foreground">未记录</span>}
                          {item.source_geo ? (
                            <div className="mt-0.5 truncate text-[11px] text-muted-foreground">{formatGeoLocation(item.source_geo)}</div>
                          ) : srcIp ? (
                            <div className="mt-0.5"><IPGeoBadge ip={srcIp} label="来源 IP" /></div>
                          ) : null}
                        </td>
                        <td className="max-w-64 px-3 py-2">
                          <div className="flex items-center gap-1.5">
                            <span className="min-w-0 truncate font-medium">
                              {item.domain ? (
                                <button type="button" className="truncate text-foreground hover:text-primary hover:underline text-left" onClick={() => onDrill('domains', item.domain)}>
                                  {item.domain}
                                </button>
                              ) : dstIp ? (
                                <button type="button" className="font-mono text-foreground hover:text-primary hover:underline" onClick={() => onDrill('destination_ips', dstIp)}>
                                  {dstIp}
                                </button>
                              ) : (
                                <span className="text-muted-foreground">目标未知</span>
                              )}
                            </span>
                            {appMatch && (
                              <span className={`shrink-0 rounded-full border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(appMatch.tone)}`}>
                                {appMatch.name}
                              </span>
                            )}
                            {isL4Forward && <Tag color="orange" className="!m-0 shrink-0 text-[10px] leading-4">L4</Tag>}
                            {svc && !appMatch && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 shrink-0 text-[10px] leading-4">{svc.name}</Tag>}
                            <span className="shrink-0 transition-opacity sm:opacity-0 sm:group-hover/row:opacity-100 sm:focus-within:opacity-100" onClick={e => e.stopPropagation()}>
                              <QuickBlockTrigger domain={item.domain} destinationIp={dstIp} destinationPort={item.destination_port} nodeId={item.node_id} />
                            </span>
                          </div>
                          <div className="mt-0.5 truncate text-[11px] text-muted-foreground tabular-nums">
                            {[
                              dstIp && item.domain ? dstIp : '',
                              item.destination_port ? `:${item.destination_port}` : '',
                              item.destination_geo ? formatGeoLocation(item.destination_geo) : '',
                            ].filter(Boolean).join(' · ') || '—'}
                          </div>
                        </td>
                        <td className="whitespace-nowrap px-3 py-2">
                          <div className="font-medium text-foreground">{nodeLabel}</div>
                          <div className="mt-0.5 font-mono text-[11px] text-muted-foreground">
                            {item.inbound || '—'}{item.inbound_type ? ` · ${item.inbound_type.toUpperCase()}` : ''}
                          </div>
                        </td>
                        <td className="max-w-52 px-3 py-2">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate font-medium text-foreground">{item.outbound || '—'}</span>
                            {blockReason.blocked && <Tag color="error" className="!m-0 shrink-0 text-[10px]">拦截</Tag>}
                          </div>
                          {blockReason.blocked ? (
                            <div
                              className="mt-0.5 truncate text-[11px] font-medium text-destructive/90"
                              title={blockReason.rawRule ? `${blockReason.summary}\n原始规则：${blockReason.rawRule}` : blockReason.summary}
                            >
                              {blockReason.summary}
                            </div>
                          ) : (
                            <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground" title={item.rule || undefined}>
                              {item.rule || '—'}
                            </div>
                          )}
                        </td>
                        <td className="whitespace-nowrap px-3 py-2 text-right tabular-nums">
                          {item.upload_bps !== undefined || item.download_bps !== undefined ? (
                            <>
                              <div className="font-semibold text-foreground">↓ {formatRate(item.download_bps ?? 0)}</div>
                              <div className="text-[11px] text-muted-foreground">↑ {formatRate(item.upload_bps ?? 0)}</div>
                            </>
                          ) : <span className="text-muted-foreground">采样中</span>}
                        </td>
                        <td className="whitespace-nowrap px-3 py-2 text-right tabular-nums">
                          <div className="font-semibold text-foreground">{formatBytes(String(parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)))}</div>
                          <div className="text-[11px] text-muted-foreground">{formatClockTime(item.started_at)}</div>
                        </td>
                        <td className="w-9 px-2 py-2 text-right">
                          <button
                            type="button"
                            aria-label="连接详情"
                            onClick={() => setSelectedConnKey(rowKey)}
                            className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-muted-foreground hover:bg-primary/12 hover:text-primary"
                          >
                            <ChevronRight size={14} />
                          </button>
                        </td>
                      </tr>
                    )
                  })}
                  {!filteredActive.length && (
                    <tr>
                      <td colSpan={7} className="py-6 text-center text-muted-foreground">
                        {activeFilter || activeSourceIp || userId || activeNet !== 'all' || hideDirect
                          ? '没有匹配筛选条件的实时活跃连接。'
                          : '当前没有活跃传输连接。'}
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}

      <ConnectionDetailDrawer
        row={selectedRow}
        nodeNames={nodeNames}
        index={selectedIndex >= 0 ? selectedIndex : 0}
        total={selectedIndex >= 0 ? filteredActive.length : (externalDetailRow ? 1 : 0)}
        onNavigate={nextIdx => {
          const target = filteredActive[nextIdx]
          if (target) {
            setExternalDetailRow(null)
            setSelectedConnKey(`${target.node_id}/${target.connection_id}`)
          }
        }}
        onClose={() => {
          setSelectedConnKey(null)
          setExternalDetailRow(null)
        }}
        onFilter={handleDrawerFilter}
        onInspectSourceIp={ip => setInspectedSourceIp(ip)}
      />
      <ClientIPProfileDrawer
        ip={inspectedSourceIp}
        node={node}
        userId={userId}
        users={users}
        nodeNames={nodeNames}
        onClose={() => setInspectedSourceIp(null)}
        onFilter={handleDrawerFilter}
        onInspectConnection={row => {
          setInspectedSourceIp(null)
          setSelectedConnKey(null)
          setExternalDetailRow(row)
        }}
      />
      <NocWallboard
        open={wallboardOpen}
        onClose={() => setWallboardOpen(false)}
        regions={wallboardRegions}
        nodeRegions={nodeRegions}
        nodeNames={nodeNames}
        externalLive={live}
        externalConnected={streamConnected}
        scopeLabel={wallboardScopeLabel}
      />
    </div>
  )
}
