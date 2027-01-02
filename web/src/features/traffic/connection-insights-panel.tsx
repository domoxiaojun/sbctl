import { lazy, Suspense, useDeferredValue, useMemo, useState } from 'react'
import { Segmented, Tag } from 'antd'
import {
  Ban, BarChart3, Download, Flame, GitFork, Grid2x2, LayoutGrid, MapPin, Maximize2, Radar, Search, Server, User,
} from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { DataState, FilterSelect } from '@/shared/ui/common'
import { IPGeoBadge } from '@/shared/ui/ip-geo-badge'
import {
  bucketTime, dimensions, formatUserRefsCompact, formatUserRefsFull, metrics, metricValue, resolveUserDisplay, sharePercent, type Dimension, type Metric,
} from '@/shared/lib/connection-analysis'
import { formatBytes, usageChartScale } from '@/shared/lib/format'
import { formatGeoLocation, formatGeoNetwork, portServiceInfo } from '@/shared/lib/ip-geo'
import { identifyService, serviceToneClass } from '@/shared/lib/service-intel'
import { connectionRankingCsv, downloadTrafficCsv, parseSelectedNodes, type TrafficFilters } from '@/shared/lib/traffic'
import type { ConnectionBarPoint, TimelineAnnotation } from './analysis-chart'
import { GeoHint } from './traffic-connection-row'
import type { SankeySourceUserInfo } from './traffic-flow-sankey'

const ConnectionBarChart = lazy(() => import('./analysis-chart').then(m => ({ default: m.ConnectionBarChart })))
const TrafficSourceRegionsPanel = lazy(() => import('./traffic-source-regions').then(m => ({ default: m.TrafficSourceRegionsPanel })))
const TrafficAppTreemap = lazy(() => import('./traffic-app-treemap').then(m => ({ default: m.TrafficAppTreemap })))
const TrafficFlowSankey = lazy(() => import('./traffic-flow-sankey').then(m => ({ default: m.TrafficFlowSankey })))
const TrafficActivityHeatmap = lazy(() => import('./traffic-activity-heatmap').then(m => ({ default: m.TrafficActivityHeatmap })))
const TrafficNodeHealthMatrix = lazy(() => import('./traffic-node-matrix').then(m => ({ default: m.TrafficNodeHealthMatrix })))
const MultiDimAuditMatrix = lazy(() => import('./traffic-audit-matrix').then(m => ({ default: m.MultiDimAuditMatrix })))

const MAX_INLINE_RANK_ITEMS = 200
const MAX_TREND_POINTS = 360

function parseBytesSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

export type InsightTab = 'trend' | 'regions' | 'treemap' | 'flow' | 'heatmap' | 'nodes' | 'matrix'

function ConnectionTrend({
  trendRows,
  rangeFrom,
  rangeTo,
  metric,
  interval,
  activeRange,
  annotations,
  onSelectBar,
  onBrushRange,
}: {
  trendRows?: NonNullable<Schema['TrafficConnectionReport']['trend']>
  rangeFrom: string
  rangeTo: string
  metric: Metric
  interval: 'hour' | 'day'
  activeRange?: { from: string; to: string }
  annotations?: TimelineAnnotation[]
  onSelectBar?: (point: ConnectionBarPoint) => void
  onBrushRange?: (startStamp: string, endStamp: string) => void
}) {
  if (!trendRows) return <p className="text-sm text-muted-foreground">未取得分时连接记录。</p>
  const rows = new Map(trendRows.map(p => [Date.parse(p.timestamp), p]))
  const scale = usageChartScale(trendRows)
  const start = bucketTime(Date.parse(rangeFrom), interval)
  const end = Date.parse(rangeTo)
  const duration = interval === 'hour' ? 3_600_000 : 86_400_000
  const stacked = metric === 'bytes'
  const points: ConnectionBarPoint[] = []
  if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) {
    return <p className="text-sm text-muted-foreground">未取得有效时间区间。</p>
  }
  const effectiveStart = (end - start) / duration > MAX_TREND_POINTS
    ? end - MAX_TREND_POINTS * duration
    : start
  for (let t = effectiveStart; t < end; t += duration) {
    const item = rows.get(t)
    if (!item) {
      points.push({ stamp: new Date(t).toISOString(), upload: null, download: null, value: null, detail: '无已同步记录' })
      continue
    }
    const val = metricValue(item, metric)
    const total = parseBytesSafe(item.upload_bytes) + parseBytesSafe(item.download_bytes)
    points.push({
      stamp: new Date(t).toISOString(),
      upload: stacked ? scale.value(item.upload_bytes) : null,
      download: stacked ? scale.value(item.download_bytes) : null,
      value: stacked ? null : metric === 'connections' ? Number(val) : scale.value(String(val)),
      detail: metric === 'connections' ? `${val.toLocaleString()} 条连接` : formatBytes(String(val)),
      uploadText: formatBytes(item.upload_bytes),
      downloadText: formatBytes(item.download_bytes),
      totalText: formatBytes(total.toString()),
      connections: item.connections,
    })
  }
  return (
    <Suspense fallback={<div className="h-52 sm:h-60" />}>
      <ConnectionBarChart
        title="已结束连接随建立时间分布"
        points={points}
        stacked={stacked}
        seriesLabel={metrics[metric]}
        format={n => metric === 'connections' ? String(Math.round(n)) : `${Number(n.toFixed(1))} ${scale.unit}`}
        activeRange={activeRange}
        annotations={annotations}
        onSelectBar={onSelectBar}
        onBrushRange={onBrushRange}
      />
    </Suspense>
  )
}


export function ConnectionInsightsPanel({
  report,
  search,
  nodes,
  nodeNames,
  userNames,
  sourceUserMap,
  insightTab,
  setInsightTab,
  metric,
  interval,
  dimension,
  metricDenominator,
  hasTimeSlice,
  effectiveTrend,
  timelineAnnotations,
  handleSelectTrendBar,
  handleBrushTrendRange,
  maxSourceIpLimit,
  setMaxSourceIpLimit,
  setFullSourceIpOpen,
  setInspectedSourceIp,
  excludeSourceIp,
  sourceGeoMap,
  heavyInsightsQuery,
  effectiveFlowLinks,
  effectiveHeatmap,
  effectiveNodeHourly,
  effectiveMatrixTo,
  change,
}: {
  report: Schema['TrafficConnectionReport']
  search: TrafficFilters
  nodes: Array<{ id: string; name: string }>
  nodeNames: Map<string, string>
  userNames: ReadonlyMap<string, string>
  sourceUserMap: ReadonlyMap<string, SankeySourceUserInfo>
  insightTab: InsightTab
  setInsightTab: (next: InsightTab) => void
  metric: Metric
  interval: 'hour' | 'day'
  dimension: Dimension
  metricDenominator: bigint
  hasTimeSlice: boolean
  effectiveTrend: {
    rows?: NonNullable<Schema['TrafficConnectionReport']['trend']>
    from: string
    to: string
  } | null
  timelineAnnotations: TimelineAnnotation[]
  handleSelectTrendBar: (pt: ConnectionBarPoint) => void
  handleBrushTrendRange: (startStamp: string, endStamp: string) => void
  maxSourceIpLimit: boolean
  setMaxSourceIpLimit: (next: boolean) => void
  setFullSourceIpOpen: (open: boolean) => void
  setInspectedSourceIp: (ip: string | null) => void
  excludeSourceIp: (ip: string) => void
  sourceGeoMap: Map<string, Schema['IPGeolocation']>
  heavyInsightsQuery: { isPending: boolean; error: Error | null; refetch: () => unknown }
  effectiveFlowLinks?: Schema['TrafficConnectionReport']['flow_links']
  effectiveHeatmap?: Schema['TrafficConnectionReport']['activity_heatmap']
  effectiveNodeHourly?: Schema['TrafficConnectionReport']['node_hourly']
  effectiveMatrixTo?: string
  change: (next: TrafficFilters) => void
}) {
  const [rankSearch, setRankSearch] = useState('')
  const deferredRankSearch = useDeferredValue(rankSearch)
  const [rankVisibleCount, setRankVisibleCount] = useState(50)

  const rankings = useMemo(() => report.summary[dimension] ?? [], [report.summary, dimension])
  const rankingTotalCount = report.summary_totals?.[dimension] ?? rankings.length
  const filteredRankings = useMemo(() => {
    const q = deferredRankSearch.trim().toLowerCase()
    if (!q) return rankings.map((row, idx) => ({ row, rank: idx + 1 }))
    const out: Array<{ row: Schema['TrafficConnectionSummary']; rank: number }> = []
    for (let i = 0; i < rankings.length; i++) {
      const row = rankings[i]
      const loc = row.geo ? formatGeoLocation(row.geo) : ''
      const net = row.geo ? formatGeoNetwork(row.geo, true) : ''
      const userHint = dimension === 'users'
        ? (userNames.get(row.name) ?? '')
        : formatUserRefsFull(row.users, row.user_count, userNames)
      const userIdsText = row.users?.map(u => u.id).join(' ') ?? ''
      const hay = `${row.name} ${row.label ?? ''} ${userHint} ${userIdsText} ${loc} ${net}`.toLowerCase()
      if (hay.includes(q)) out.push({ row, rank: i + 1 })
    }
    return out
  }, [rankings, deferredRankSearch, dimension, userNames])
  const effectiveVisibleCount = Math.min(rankVisibleCount, MAX_INLINE_RANK_ITEMS)
  const visibleRankings = useMemo(
    () => filteredRankings.slice(0, effectiveVisibleCount),
    [filteredRankings, effectiveVisibleCount],
  )
  const rangeSpanDays = effectiveTrend
    ? (Date.parse(effectiveTrend.to) - Date.parse(effectiveTrend.from)) / 86_400_000
    : 1
  const hourlyDisabled = Number.isFinite(rangeSpanDays) && rangeSpanDays > 14
  const sourceCoverage = report.source_ip_unattributed

  return (
            <div className="panel min-w-0 overflow-hidden">
              <div className="panel-header-band flex flex-wrap items-center justify-between gap-2 px-3 py-2.5 sm:px-4">
                <div className="mobile-scroll-x w-full sm:w-auto">
                  <Segmented
                    size="small"
                    aria-label="切换分析视图"
                    value={insightTab}
                    onChange={v => setInsightTab(v as InsightTab)}
                    options={[
                      {
                        value: 'trend',
                        label: (
                          <span className="inline-flex items-center gap-1 px-0.5">
                            <BarChart3 size={12} />
                            <span>趋势与排行</span>
                          </span>
                        ),
                      },
                      {
                        value: 'regions',
                        label: (
                          <span className="inline-flex items-center gap-1 px-0.5">
                            <MapPin size={12} />
                            <span>来源地区</span>
                            {(report.source_ip_regions?.length ?? 0) > 0 && (
                              <span className="rounded-full bg-primary/15 px-1.5 text-xs font-semibold text-primary tabular-nums">
                                {report.source_ip_regions!.length}
                              </span>
                            )}
                          </span>
                        ),
                      },
                      {
                        value: 'treemap',
                        label: (
                          <span className="inline-flex items-center gap-1 px-0.5">
                            <Grid2x2 size={12} />
                            <span>应用占比</span>
                          </span>
                        ),
                      },
                      {
                        value: 'flow',
                        label: (
                          <span className="inline-flex items-center gap-1 px-0.5">
                            <GitFork size={12} />
                            <span>流量流向</span>
                          </span>
                        ),
                      },
                      {
                        value: 'heatmap',
                        label: (
                          <span className="inline-flex items-center gap-1 px-0.5">
                            <Flame size={12} />
                            <span>时段热力</span>
                          </span>
                        ),
                      },
                      {
                        value: 'nodes',
                        label: (
                          <span className="inline-flex items-center gap-1 px-0.5">
                            <Server size={12} />
                            <span>节点分时</span>
                          </span>
                        ),
                      },
                      {
                        value: 'matrix',
                        label: (
                          <span className="inline-flex items-center gap-1 px-0.5">
                            <LayoutGrid size={12} />
                            <span>分布概览</span>
                          </span>
                        ),
                      },
                    ]}
                  />
                </div>

                {insightTab === 'trend' && (
                  <div className="flex flex-wrap items-center gap-2">
                    <FilterSelect
                      label="历史排行指标"
                      value={metric}
                      onChange={v => change({ conn_metric: v as Metric })}
                      options={Object.entries(metrics).map(([value, label]) => ({ value, label }))}
                      triggerClassName="!h-7 !min-h-7 text-xs"
                    />
                    <Segmented
                      size="small"
                      aria-label="连接趋势粒度"
                      value={interval}
                      onChange={v => change({ conn_trend: v as 'hour' | 'day', conn_from_ts: undefined, conn_to_ts: undefined })}
                      options={[
                        { value: 'hour', label: '按小时', disabled: hourlyDisabled },
                        { value: 'day', label: '按日' },
                      ]}
                    />
                  </div>
                )}
              </div>

              <div className="p-3.5 sm:p-4">
                {insightTab === 'trend' && (
                  <div className="grid gap-4 xl:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)]">
                    <div className="min-w-0">
                      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                        <h3 className="text-xs font-semibold text-foreground">
                          {hasTimeSlice ? '流量分布（点击柱子切换时段）' : '连接流量时间分布'}
                        </h3>
                        {hasTimeSlice && (
                          <button
                            type="button"
                            onClick={() => change({ conn_from_ts: undefined, conn_to_ts: undefined })}
                            className="text-xs font-medium text-primary hover:underline"
                          >
                            恢复全时段
                          </button>
                        )}
                      </div>
                      {effectiveTrend && (
                        <ConnectionTrend
                          trendRows={effectiveTrend.rows}
                          rangeFrom={effectiveTrend.from}
                          rangeTo={effectiveTrend.to}
                          metric={metric}
                          interval={interval}
                          activeRange={hasTimeSlice && search.conn_from_ts && search.conn_to_ts ? { from: search.conn_from_ts, to: search.conn_to_ts } : undefined}
                          annotations={timelineAnnotations}
                          onSelectBar={handleSelectTrendBar}
                          onBrushRange={handleBrushTrendRange}
                        />
                      )}
                    </div>

                    <div className="min-w-0 border-t border-border/60 pt-3 xl:border-l xl:border-t-0 xl:pl-4 xl:pt-0">
                      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-xs font-semibold text-foreground">热门</span>
                          <FilterSelect
                            label="历史排行维度"
                            value={dimension}
                            onChange={v => {
                              setRankSearch('')
                              setRankVisibleCount(50)
                              change({ conn_dimension: v as Dimension })
                            }}
                            options={Object.entries(dimensions).map(([value, d]) => ({ value, label: d.label }))}
                            triggerClassName="!h-7 !min-h-7 text-xs"
                          />
                          {rankingTotalCount > 0 && (
                            <span className="rounded-full bg-[var(--surface-well)] px-2 py-0.5 text-xs font-medium text-muted-foreground tabular-nums">
                              共 {rankingTotalCount.toLocaleString()}
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-2.5">
                          {dimension === 'source_ips' && rankings.length > 0 && (
                            <button
                              type="button"
                              onClick={() => setFullSourceIpOpen(true)}
                              className="inline-flex items-center gap-1 text-xs font-medium text-primary transition-colors hover:underline"
                            >
                              <Maximize2 size={12} />
                              <span>全量表格</span>
                            </button>
                          )}
                          <button
                            type="button"
                            disabled={!rankings.length}
                            onClick={() => downloadTrafficCsv(connectionRankingCsv(report, dimension, metric), `sbctl-history-rank-${dimension}-${metric}.csv`)}
                            className="inline-flex items-center gap-1 text-xs text-muted-foreground transition-colors hover:text-primary disabled:opacity-40"
                          >
                            <Download size={12} />
                            <span>导出排行</span>
                          </button>
                        </div>
                      </div>

                      {rankings.length > 20 && (
                        <div className="relative mb-2">
                          <Search size={12} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" />
                          <input
                            type="search"
                            value={rankSearch}
                            onChange={e => {
                              setRankSearch(e.target.value)
                              setRankVisibleCount(50)
                            }}
                            placeholder={`在 ${rankings.length.toLocaleString()} 条${dimensions[dimension].label}中快速筛选…`}
                            aria-label={`搜索${dimensions[dimension].label}排行`}
                            data-bwignore="true"
                            data-1p-ignore="true"
                            data-lpignore="true"
                            data-form-type="other"
                            autoComplete="off"
                            className="h-7 w-full rounded-lg border border-border/70 bg-[var(--surface-well)] pl-7 pr-2.5 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary/50 focus:outline-none"
                          />
                        </div>
                      )}

                      {visibleRankings.length ? (
                        <>
                          <ol className={`divide-y divide-border/50 ${visibleRankings.length > 5 ? 'max-h-[300px] overflow-y-auto pr-1' : ''}`}>
                            {visibleRankings.map(({ row, rank }) => {
                              const rowVal = metricValue(row, metric)
                              const pct = sharePercent(rowVal, metricDenominator)
                              const isIpDim = dimension === 'source_ips' || dimension === 'destination_ips'
                              const isUserDim = dimension === 'users'
                              const isCountryDim = dimension === 'source_countries' || dimension === 'destination_countries'
                              const displayName = dimension === 'nodes'
                                ? (nodeNames.get(row.name) ?? row.name)
                                : isUserDim
                                  ? resolveUserDisplay(row.name, row.label, userNames)
                                  : isCountryDim && row.label
                                    ? `${row.label} (${row.name})`
                                    : row.name
                              const srcUserCompact = dimension === 'source_ips'
                                ? formatUserRefsCompact(row.users, row.user_count, userNames)
                                : ''
                              const srcUserFull = dimension === 'source_ips'
                                ? formatUserRefsFull(row.users, row.user_count, userNames)
                                : ''
                              const svc = dimension === 'destination_ports' ? portServiceInfo(row.name) : null
                              const appMatch = dimension === 'domains'
                                ? identifyService({ domain: row.name })
                                : dimension === 'destination_ips'
                                  ? identifyService({ ip: row.name, geo: row.geo })
                                  : null
                              return (
                                <li key={row.name} className="group/item flex items-center gap-1.5">
                                  <button
                                    type="button"
                                    className="group min-w-0 flex-1 py-2 text-left text-xs hover:text-primary focus-visible:outline-ring"
                                    onClick={() => change({ [dimensions[dimension].key]: row.name })}
                                    aria-label={`筛选${dimensions[dimension].label} ${displayName}`}
                                  >
                                    <div className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2">
                                      <span className={`min-w-5 text-xs tabular-nums ${rank <= 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                                        {String(rank).padStart(2, '0')}
                                      </span>
                                      <span className="min-w-0">
                                        <span title={displayName} className={`flex items-center gap-1.5 ${isIpDim ? 'font-mono text-xs' : 'font-medium text-foreground group-hover:text-primary'}`}>
                                          {isUserDim && <User size={11} className="shrink-0 text-primary/80" aria-hidden />}
                                          <span className="truncate">{displayName}</span>
                                          {srcUserCompact && (
                                            <Tag color="blue" title={srcUserFull} className="m-0 shrink-0 font-sans text-xs leading-4">
                                              {srcUserCompact}
                                            </Tag>
                                          )}
                                          {dimension === 'source_ips' && row.relay_node_name && (
                                            <Tag color="geekblue" className="m-0 shrink-0 text-xs leading-4">中转 · {row.relay_node_name}</Tag>
                                          )}
                                          {appMatch && (
                                            <span className={`shrink-0 rounded border px-1.5 py-0 text-xs font-medium ${serviceToneClass(appMatch.tone)}`}>
                                              {appMatch.name}
                                            </span>
                                          )}
                                          {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="m-0 shrink-0 text-xs leading-4">{svc.name}</Tag>}
                                        </span>
                                        {isUserDim && displayName !== row.name ? (
                                          <span className="mt-0.5 block truncate font-mono text-xs text-muted-foreground">{row.name}</span>
                                        ) : row.geo ? (
                                          <span className="mt-0.5 block truncate"><GeoHint label={dimension === 'source_ips' ? '来源 IP' : '目标 IP'} geo={row.geo} compact /></span>
                                        ) : isIpDim ? (
                                          <span className="mt-0.5 block"><IPGeoBadge ip={row.name} /></span>
                                        ) : null}
                                      </span>
                                      <span className="text-right tabular-nums">
                                        <span className="font-semibold text-foreground">{metric === 'connections' ? `${row.connections.toLocaleString()} 条` : formatBytes(String(rowVal))}</span>
                                        <span className="ml-1.5 inline-block w-10 text-right text-xs text-muted-foreground">{pct.toFixed(1)}%</span>
                                      </span>
                                    </div>
                                    <div className="ml-6 mt-1.5 h-1 overflow-hidden rounded-full bg-muted" aria-hidden>
                                      <div className="h-full rounded-full bg-primary/75 transition-all" style={{ width: `${pct}%` }} />
                                    </div>
                                  </button>
                                  {dimension === 'source_ips' && (
                                    <div className="flex shrink-0 items-center gap-0.5">
                                      <button
                                        type="button"
                                        title={`查看 ${row.name} 来源 IP 详情`}
                                        aria-label={`查看 ${row.name} 来源 IP 详情`}
                                        onClick={() => setInspectedSourceIp(row.name)}
                                        className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-primary"
                                      >
                                        <Radar size={13} />
                                      </button>
                                      <button
                                        type="button"
                                        title={`排除来源 IP ${row.name}`}
                                        aria-label={`排除来源 IP ${row.name}`}
                                        onClick={() => excludeSourceIp(row.name)}
                                        className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-destructive"
                                      >
                                        <Ban size={12.5} />
                                      </button>
                                    </div>
                                  )}
                                </li>
                              )
                            })}
                          </ol>
                          {(filteredRankings.length > visibleRankings.length || (dimension === 'source_ips' && rankingTotalCount > rankings.length && !maxSourceIpLimit)) && (
                            <div className="mt-2 flex flex-wrap items-center justify-between gap-2 border-t border-border/50 pt-2 text-xs">
                              <span className="text-muted-foreground tabular-nums">
                                已显示 {visibleRankings.length.toLocaleString()} / {filteredRankings.length.toLocaleString()} 条
                                {rankingTotalCount > rankings.length ? `（总计 ${rankingTotalCount.toLocaleString()}）` : ''}
                              </span>
                              <div className="flex items-center gap-2.5">
                                {filteredRankings.length > visibleRankings.length && (
                                  <>
                                    {visibleRankings.length < MAX_INLINE_RANK_ITEMS && (
                                      <button
                                        type="button"
                                        onClick={() => setRankVisibleCount(c => Math.min(MAX_INLINE_RANK_ITEMS, c + 50))}
                                        className="font-medium text-primary hover:underline"
                                      >
                                        加载更多 (+50)
                                      </button>
                                    )}
                                    {dimension === 'source_ips' && filteredRankings.length > MAX_INLINE_RANK_ITEMS && (
                                      <button
                                        type="button"
                                        onClick={() => setFullSourceIpOpen(true)}
                                        className="font-medium text-primary hover:underline"
                                      >
                                        在分页全量表格中查看
                                      </button>
                                    )}
                                  </>
                                )}
                                {dimension === 'source_ips' && rankingTotalCount > rankings.length && !maxSourceIpLimit && (
                                  <button
                                    type="button"
                                    onClick={() => setMaxSourceIpLimit(true)}
                                    className="font-medium text-primary hover:underline"
                                  >
                                    拉取至 10,000 上限
                                  </button>
                                )}
                              </div>
                            </div>
                          )}
                        </>
                      ) : (
                        <p className="py-8 text-center text-xs text-muted-foreground">
                          {rankSearch.trim() ? '没有匹配该关键词的排行项。' : '此维度暂无已归属记录。'}
                        </p>
                      )}

                      {dimension === 'source_ips' && sourceCoverage && sourceCoverage.connections > 0 && (
                        <p className="mt-2 border-t border-border/50 pt-1.5 text-xs text-muted-foreground tabular-nums">
                          {`另有 ${sourceCoverage.connections.toLocaleString()} 条未记录来源 IP 连接（↑ ${formatBytes(sourceCoverage.upload_bytes)} · ↓ ${formatBytes(sourceCoverage.download_bytes)}）`}
                        </p>
                      )}
                    </div>
                  </div>
                )}

                {insightTab === 'regions' && (
                  <Suspense fallback={<DataState loading />}><TrafficSourceRegionsPanel
                    regions={report.source_ip_regions}
                    rangeFrom={report.from}
                    rangeTo={report.to}
                    activeSourceCountry={search.conn_source_country}
                    userNames={userNames}
                    onFilter={change}
                    onInspectSourceIp={ip => setInspectedSourceIp(ip)}
                  /></Suspense>
                )}

                {insightTab === 'treemap' && (
                  <Suspense fallback={<DataState loading />}><TrafficAppTreemap
                    domains={report.summary.domains}
                    destinationIps={report.summary.destination_ips}
                    onFilter={change}
                  /></Suspense>
                )}

                {insightTab === 'flow' && (
                  heavyInsightsQuery.isPending && !(effectiveFlowLinks?.length) ? (
                    <DataState loading error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : heavyInsightsQuery.error && !(effectiveFlowLinks?.length) ? (
                    <DataState loading={false} error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : (
                    <Suspense fallback={<DataState loading />}><TrafficFlowSankey
                      links={effectiveFlowLinks ?? []}
                      nodeNames={nodeNames}
                      sourceGeoMap={sourceGeoMap}
                      sourceUserMap={sourceUserMap}
                      onFilter={change}
                    /></Suspense>
                  )
                )}

                {insightTab === 'heatmap' && (
                  heavyInsightsQuery.isPending && !(effectiveHeatmap?.length) ? (
                    <DataState loading error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : heavyInsightsQuery.error && !(effectiveHeatmap?.length) ? (
                    <DataState loading={false} error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : (
                    <Suspense fallback={<DataState loading />}><TrafficActivityHeatmap
                      cells={effectiveHeatmap}
                      activeFromTs={search.conn_from_ts}
                      activeToTs={search.conn_to_ts}
                      onSelectHour={(fromIso, toIso) => {
                        if (search.conn_from_ts === fromIso && search.conn_to_ts === toIso) {
                          change({ conn_from_ts: undefined, conn_to_ts: undefined })
                        } else {
                          change({ conn_from_ts: fromIso, conn_to_ts: toIso })
                        }
                      }}
                    /></Suspense>
                  )
                )}

                {insightTab === 'nodes' && (
                  heavyInsightsQuery.isPending && !(effectiveNodeHourly?.length) ? (
                    <DataState loading error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : heavyInsightsQuery.error && !(effectiveNodeHourly?.length) ? (
                    <DataState loading={false} error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : (
                    <Suspense fallback={<DataState loading />}><TrafficNodeHealthMatrix
                      nodeHourly={effectiveNodeHourly}
                      nodes={nodes}
                      gapNodes={report.history_gap_nodes}
                      rangeTo={effectiveMatrixTo}
                      activeNodeId={search.node}
                      selectedNodes={parseSelectedNodes(search.node)}
                      activeFromTs={search.conn_from_ts}
                      activeToTs={search.conn_to_ts}
                      onSelectNode={nid => change({ node: search.node === nid ? undefined : nid })}
                      onSelectNodeHour={(nid, fromIso, toIso) => {
                        if (search.node === nid && search.conn_from_ts === fromIso && search.conn_to_ts === toIso) {
                          change({ conn_from_ts: undefined, conn_to_ts: undefined })
                        } else {
                          change({ node: nid, conn_from_ts: fromIso, conn_to_ts: toIso })
                        }
                      }}
                    /></Suspense>
                  )
                )}

                {insightTab === 'matrix' && (
                  <Suspense fallback={<DataState loading />}><MultiDimAuditMatrix report={report} onFilter={change} /></Suspense>
                )}
              </div>
            </div>
  )
}
