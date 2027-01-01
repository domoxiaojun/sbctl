import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Pagination as AntPagination, Popover, Segmented, Tag } from 'antd'
import {
  AlertTriangle, Ban, BarChart3, CheckCheck, ChevronDown, ChevronLeft, ChevronRight, ChevronUp,
  Download, Flame, GitFork, Grid2x2, Info, LayoutGrid, MapPin, Maximize2, Radar, Search, Server, ShieldAlert, ShieldBan,
} from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { exactBytes, formatBytes, formatTime, generateIdempotencyKey, operationNames, totalBytes, usageChartScale } from '@/lib/format'
import { parseDateTimeLocalInput } from '@/lib/timezone'
import { calendarDate, connectionRankingCsv, downloadTrafficCsv, parseSelectedNodes, type TrafficFilters } from '@/lib/traffic'
import { toast } from '@/lib/toast'
import { useIsMobile } from '@/hooks/use-mobile'
import {
  averageBytes, bucketTime, dimensions, filterDimensions, formatGapReason, metrics, metricValue,
  sharePercent, TRAFFIC_DIRECTION_HINT, type Dimension, type Metric,
} from '@/lib/connection-analysis'
import { DataState, FilterSelect, StaleErrorBanner } from './common'
import { IPGeoBadge } from './ip-geo-badge'
import { geoLoadLabel, formatGeoLocation, formatGeoNetwork, portServiceInfo } from '@/lib/ip-geo'
import { identifyService, serviceToneClass } from '@/lib/service-intel'
import { SortableTh } from './sortable-header'
import { TrafficAuditPolicyModal } from './traffic-audit-policy-modal'
import { ConnectionColumnSettings } from './connection-table-columns'
import { ConnectionDetailDrawer } from './connection-detail-drawer'
import { ClientIPProfileDrawer } from './client-ip-profile-drawer'
import { SourceIpRankingDrawer } from './source-ip-ranking-drawer'
import { ConnectionGroupedView, type ConnectionViewMode } from './connection-grouped-view'
import { ConnectionRow, GeoHint } from './traffic-connection-row'
import { ConnectionFilterBar, type AuditPresetItem, type DimensionCandidate } from './traffic-connection-filters'
import type { UserRef } from './traffic-context'
import { MultiDimAuditMatrix } from './traffic-audit-matrix'
import { TrafficFlowSankey } from './traffic-flow-sankey'
import { TrafficAppTreemap } from './traffic-app-treemap'
import { TrafficActivityHeatmap } from './traffic-activity-heatmap'
import { TrafficNodeHealthMatrix } from './traffic-node-matrix'
import { TrafficSourceRegionsPanel } from './traffic-source-regions'
import {
  loadConnColumnPrefs,
  orderedVisibleColumns,
  type ConnColumnPrefs,
} from '@/lib/connection-columns'
import type { ConnectionBarPoint, TimelineAnnotation } from './analysis-chart'

const ConnectionBarChart = lazy(() => import('./analysis-chart').then(m => ({ default: m.ConnectionBarChart })))
const DEFAULT_PAGE_SIZE = 20

type NodeRef = { id: string; name: string }
type Props = { search: TrafficFilters; update: (next: TrafficFilters) => void; nodes?: NodeRef[]; users?: UserRef[] }
type InsightTab = 'trend' | 'regions' | 'treemap' | 'flow' | 'heatmap' | 'nodes' | 'matrix'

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
  for (let t = start; t < end; t += duration) {
    const item = rows.get(t)
    if (!item) {
      points.push({ stamp: new Date(t).toISOString(), upload: null, download: null, value: null, detail: '无已同步记录' })
      continue
    }
    const val = metricValue(item, metric)
    const total = BigInt(item.upload_bytes) + BigInt(item.download_bytes)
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

export function TrafficConnections({ search, update, nodes = [], users = [] }: Props) {
  const isMobile = useIsMobile()
  const [auditPolicyOpen, setAuditPolicyOpen] = useState(false)
  const [columnPrefs, setColumnPrefs] = useState<ConnColumnPrefs>(() => loadConnColumnPrefs())
  const [selectedRowKey, setSelectedRowKey] = useState<string | null>(null)
  const [externalDetailRow, setExternalDetailRow] = useState<Schema['TrafficConnection'] | null>(null)
  const [inspectedSourceIp, setInspectedSourceIp] = useState<string | null>(null)
  const [fullSourceIpOpen, setFullSourceIpOpen] = useState(false)
  const [maxSourceIpLimit, setMaxSourceIpLimit] = useState(false)
  const [rankSearch, setRankSearch] = useState('')
  const [rankVisibleCount, setRankVisibleCount] = useState(50)
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE)
  const [exportingCsv, setExportingCsv] = useState(false)
  const [insightTab, setInsightTab] = useState<InsightTab>('trend')
  const [analysisCollapsed, setAnalysisCollapsed] = useState(false)
  const queryClient = useQueryClient()
  const [gapPopoverOpen, setGapPopoverOpen] = useState(false)
  const [ackPendingNode, setAckPendingNode] = useState<string | null>(null)
  const [viewMode, setViewMode] = useState<ConnectionViewMode>('table')
  const [sourcePool, setSourcePool] = useState<{ key: string; items: Schema['TrafficConnectionSummary'][] }>({ key: '', items: [] })
  const [trendCache, setTrendCache] = useState<{
    key: string
    from: string
    to: string
    rows: NonNullable<Schema['TrafficConnectionReport']['trend']>
  } | null>(null)
  const [matrixCache, setMatrixCache] = useState<{
    key: string
    to: string
    heatmap?: Schema['TrafficHeatmapCell'][]
    nodeHourly?: Schema['TrafficNodeHourlyCell'][]
  } | null>(null)

  const visibleColumns = useMemo(() => orderedVisibleColumns(columnPrefs), [columnPrefs])
  const visibleSet = useMemo(() => new Set(visibleColumns.map(c => c.id)), [visibleColumns])
  const tableScrollRef = useRef<HTMLDivElement>(null)
  const topScrollRef = useRef<HTMLDivElement>(null)
  const syncingScrollRef = useRef(false)
  const [scrollMeta, setScrollMeta] = useState({ hasOverflow: false, scrollWidth: 0, canLeft: false, canRight: false })

  const measureTableScroll = useCallback(() => {
    const el = tableScrollRef.current
    if (!el) return
    const overflow = el.scrollWidth > el.clientWidth + 2
    const canLeft = el.scrollLeft > 2
    const canRight = el.scrollLeft + el.clientWidth < el.scrollWidth - 2
    setScrollMeta(prev => (
      prev.hasOverflow === overflow &&
      prev.scrollWidth === el.scrollWidth &&
      prev.canLeft === canLeft &&
      prev.canRight === canRight
        ? prev
        : { hasOverflow: overflow, scrollWidth: el.scrollWidth, canLeft, canRight }
    ))
  }, [])

  const syncFromTable = () => {
    if (syncingScrollRef.current) return
    const tableEl = tableScrollRef.current
    const topEl = topScrollRef.current
    if (tableEl && topEl && Math.abs(topEl.scrollLeft - tableEl.scrollLeft) > 1) {
      syncingScrollRef.current = true
      topEl.scrollLeft = tableEl.scrollLeft
      requestAnimationFrame(() => { syncingScrollRef.current = false })
    }
    measureTableScroll()
  }

  const syncFromTop = () => {
    if (syncingScrollRef.current) return
    const tableEl = tableScrollRef.current
    const topEl = topScrollRef.current
    if (tableEl && topEl && Math.abs(tableEl.scrollLeft - topEl.scrollLeft) > 1) {
      syncingScrollRef.current = true
      tableEl.scrollLeft = topEl.scrollLeft
      requestAnimationFrame(() => { syncingScrollRef.current = false })
    }
    measureTableScroll()
  }

  const nudgeTableScroll = (delta: number) => {
    tableScrollRef.current?.scrollBy({ left: delta, behavior: 'smooth' })
  }

  const auditPolicyQuery = useQuery({
    queryKey: ['audit-policy'],
    queryFn: ({ signal }) => api.auditPolicy(signal),
    staleTime: 60_000,
  })
  const opsQuery = useQuery({
    queryKey: ['traffic-timeline-operations'],
    queryFn: ({ signal }) => api.operations({ page: 1, page_size: 40 }, signal),
    staleTime: 60_000,
  })

  const dimension: Dimension = search.conn_dimension ?? 'source_ips'
  const metric = search.conn_metric ?? 'bytes'
  const page = search.conn_page ?? 1
  const days = search.from && search.to ? (Date.parse(search.to) - Date.parse(search.from)) / 86_400_000 + 1 : 1
  const interval = search.conn_trend ?? (days <= 3 ? 'hour' : 'day')
  const activeFilters = Object.values(filterDimensions).filter(d => search[d.key])
  const sortKey = search.conn_sort ?? 'started_at'
  const sortOrder = search.conn_order ?? 'desc'
  const hasTimeSlice = Boolean(search.conn_from_ts && search.conn_to_ts)

  const baseFilterParams: Record<string, string | number | undefined> = {
    ...Object.fromEntries(activeFilters.map(d => [d.field, search[d.key]])),
    user_id: search.user_id,
    q: search.conn_q,
    min_bytes: search.conn_min_bytes,
    min_duration_sec: search.conn_min_duration,
    direction: search.conn_direction,
    port_group: search.conn_port_group,
    exclude_direct: search.conn_exclude_direct ? '1' : undefined,
    exclude_relay: search.conn_exclude_relay ? '1' : undefined,
    exclude_source_ips: search.conn_exclude_source_ips,
    from: search.from,
    to: search.to,
    from_ts: hasTimeSlice ? search.conn_from_ts : undefined,
    to_ts: hasTimeSlice ? search.conn_to_ts : undefined,
    match: 'exact',
  }
  const filterParams: Record<string, string | number | undefined> = {
    ...baseFilterParams,
    sort: sortKey,
    order: sortOrder,
  }
  const requestedRankLimit = dimension === 'source_ips'
    ? (maxSourceIpLimit ? 10000 : 5000)
    : undefined
  const isDefaultPage1 = page === 1 && sortKey === 'started_at' && sortOrder === 'desc'
  const summaryParams: Record<string, string | number | boolean | undefined> = {
    ...baseFilterParams,
    sort: 'started_at',
    order: 'desc',
    page: 1,
    page_size: pageSize,
    summary_by: dimension,
    rank_by: metric,
    rank_limit: requestedRankLimit,
    trend_by: interval,
    include_insights: 'false',
  }
  const query = useQuery({
    queryKey: ['traffic-connections', 'summary', summaryParams],
    queryFn: ({ signal }) => api.trafficConnections(summaryParams, signal),
    placeholderData: keepPreviousData,
    enabled: days <= 90,
    staleTime: 25_000,
    refetchInterval: !hasTimeSlice && (!search.to || search.to >= calendarDate()) ? 60_000 : false,
  })

  // Dedicated pagination/sort query: skips ranking, trend & audit rescan on page > 1 or re-sort.
  const pageItemsParams: Record<string, string | number | boolean | undefined> = {
    ...filterParams,
    page,
    page_size: pageSize,
    summary_by: 'none',
    include_insights: 'false',
  }
  const itemsQuery = useQuery({
    queryKey: ['traffic-connections', 'items', pageItemsParams],
    queryFn: ({ signal }) => api.trafficConnections(pageItemsParams, signal),
    placeholderData: keepPreviousData,
    enabled: days <= 90 && !isDefaultPage1,
    staleTime: 25_000,
  })

  // Heavy visual tabs (Sankey flow, 24x7 activity heatmap, node hourly matrix) are lazy-loaded only when opened.
  const needsHeavyInsights = !analysisCollapsed && days <= 90 && (insightTab === 'flow' || insightTab === 'heatmap' || insightTab === 'nodes')
  const heavyInsightsParams: Record<string, string | number | boolean | undefined> = {
    ...baseFilterParams,
    page: 1,
    page_size: 1,
    summary_by: 'none',
    include_insights: 'true',
  }
  const heavyInsightsQuery = useQuery({
    queryKey: ['traffic-connections', 'heavy-insights', heavyInsightsParams],
    queryFn: ({ signal }) => api.trafficConnections(heavyInsightsParams, signal),
    enabled: needsHeavyInsights,
    staleTime: 60_000,
  })

  const report = query.data
  const items = useMemo(
    () => (isDefaultPage1 ? (report?.items ?? []) : (itemsQuery.data?.items ?? report?.items ?? [])),
    [isDefaultPage1, itemsQuery.data?.items, report?.items],
  )
  const baseFilterKey = useMemo(() => JSON.stringify({
    filters: activeFilters.map(d => [d.field, search[d.key] ?? '']),
    user_id: search.user_id ?? '',
    q: search.conn_q ?? '',
    min_bytes: search.conn_min_bytes ?? '',
    min_duration: search.conn_min_duration ?? '',
    direction: search.conn_direction ?? '',
    port_group: search.conn_port_group ?? '',
    exclude_direct: search.conn_exclude_direct ? '1' : '',
    exclude_relay: search.conn_exclude_relay ? '1' : '',
    exclude_source_ips: search.conn_exclude_source_ips ?? '',
    from: search.from ?? '',
    to: search.to ?? '',
  }), [activeFilters, search])

  const sourcePoolKey = `${search.from ?? ''}|${search.to ?? ''}|${search.node ?? ''}|${search.user_id ?? ''}`
  const liveSourceIps = report?.summary.source_ips
  if (!query.isPlaceholderData && !search.conn_source_ip && !hasTimeSlice && liveSourceIps && liveSourceIps.length > 0 && (sourcePool.key !== sourcePoolKey || sourcePool.items !== liveSourceIps)) {
    setSourcePool({ key: sourcePoolKey, items: liveSourceIps })
  }

  // Remember the full-window trend bars and temporal matrices when the user slices a single hour,
  // so they can hop smoothly across adjacent hours without the chart collapsing to a single cell.
  const trendCacheKey = `${baseFilterKey}|${interval}|${metric}`
  const liveTrend = report?.trend
  if (!query.isPlaceholderData && !hasTimeSlice && report && liveTrend && (trendCache?.key !== trendCacheKey || trendCache.rows !== liveTrend)) {
    setTrendCache({ key: trendCacheKey, from: report.from, to: report.to, rows: liveTrend })
  }
  const liveHeatmap = heavyInsightsQuery.data?.activity_heatmap ?? report?.activity_heatmap
  const liveNodeHourly = heavyInsightsQuery.data?.node_hourly ?? report?.node_hourly
  const liveMatrixTo = heavyInsightsQuery.data?.to ?? report?.to
  if (!query.isPlaceholderData && !hasTimeSlice && liveMatrixTo && (liveHeatmap || liveNodeHourly) && (matrixCache?.key !== baseFilterKey || matrixCache.heatmap !== liveHeatmap || matrixCache.nodeHourly !== liveNodeHourly)) {
    setMatrixCache({ key: baseFilterKey, to: liveMatrixTo, heatmap: liveHeatmap, nodeHourly: liveNodeHourly })
  }

  const sourceIpOptions = useMemo(() => {
    const map = new Map<string, Schema['TrafficConnectionSummary']>()
    const cached = sourcePool.key === sourcePoolKey ? sourcePool.items : []
    for (const row of cached) if (row.name) map.set(row.name, row)
    for (const row of liveSourceIps ?? []) {
      if (row.name && !map.has(row.name)) map.set(row.name, row)
    }
    for (const item of items) {
      const ip = item.source_ip
      if (ip && !map.has(ip)) {
        map.set(ip, {
          name: ip,
          upload_bytes: item.upload_bytes,
          download_bytes: item.download_bytes,
          connections: 1,
          geo: item.source_geo,
        })
      }
    }
    return [...map.values()]
  }, [sourcePool, sourcePoolKey, liveSourceIps, items])

  const sourceGeoMap = useMemo(() => {
    const map = new Map<string, Schema['IPGeolocation']>()
    for (const row of sourceIpOptions) {
      if (row.name && row.geo) map.set(row.name, row.geo)
    }
    return map
  }, [sourceIpOptions])

  const dimensionCandidates = useMemo(() => {
    const fromSummary = (rows?: Schema['TrafficConnectionSummary'][]): DimensionCandidate[] =>
      (rows ?? []).filter(r => r.name).map(r => ({
        value: r.name,
        label: r.label ? `${r.name} (${r.label})` : r.name,
        sub: `${formatBytes(totalBytes(r))} · ${r.connections} 条`,
      }))
    const uniqueValues = (vals: (string | undefined)[]): DimensionCandidate[] => {
      const set = new Set<string>()
      const out: DimensionCandidate[] = []
      for (const v of vals) {
        if (v && !set.has(v)) {
          set.add(v)
          out.push({ value: v, label: v })
        }
      }
      return out
    }
    const mergeUnique = (primary: DimensionCandidate[], extra: DimensionCandidate[]): DimensionCandidate[] => {
      const seen = new Set(primary.map(p => p.value))
      return [...primary, ...extra.filter(e => !seen.has(e.value))]
    }
    return {
      source_ips: sourceIpOptions.map(r => ({
        value: r.name,
        label: r.name,
        sub: `${formatBytes(totalBytes(r))} · ${r.connections} 条`,
      })),
      domains: mergeUnique(fromSummary(report?.summary.domains), uniqueValues(items.map(i => i.domain))),
      destination_ips: mergeUnique(fromSummary(report?.summary.destination_ips), uniqueValues(items.map(i => i.destination_ip))),
      destination_ports: mergeUnique(fromSummary(report?.summary.destination_ports), uniqueValues(items.map(i => i.destination_port ? String(i.destination_port) : undefined))),
      inbounds: mergeUnique(fromSummary(report?.summary.inbounds), uniqueValues(items.map(i => i.inbound))),
      protocols: mergeUnique(fromSummary(report?.summary.protocols), uniqueValues(items.map(i => i.inbound_type))),
      outbounds: mergeUnique(fromSummary(report?.summary.outbounds), uniqueValues(items.map(i => i.outbound))),
      outbound_types: mergeUnique(fromSummary(report?.summary.outbound_types), uniqueValues(items.map(i => i.outbound_type))),
      rules: mergeUnique(fromSummary(report?.summary.rules), uniqueValues(items.map(i => i.rule))),
      source_countries: fromSummary(report?.summary.source_countries),
      destination_countries: fromSummary(report?.summary.destination_countries),
      source_asns: fromSummary(report?.summary.source_asns),
      destination_asns: fromSummary(report?.summary.destination_asns),
    }
  }, [report?.summary, items, sourceIpOptions])

  const selectedIndex = useMemo(() => {
    if (!selectedRowKey) return -1
    return items.findIndex(item => `${item.node_id}/${item.connection_id}` === selectedRowKey)
  }, [items, selectedRowKey])
  const selectedRow = selectedIndex >= 0 ? items[selectedIndex] : externalDetailRow

  useEffect(() => {
    if (viewMode !== 'table') return
    const el = tableScrollRef.current
    if (!el) return
    const syncAndMeasure = () => {
      if (topScrollRef.current && Math.abs(topScrollRef.current.scrollLeft - el.scrollLeft) > 1) {
        topScrollRef.current.scrollLeft = el.scrollLeft
      }
      measureTableScroll()
    }
    const frame = requestAnimationFrame(syncAndMeasure)
    if (typeof ResizeObserver === 'undefined') return () => cancelAnimationFrame(frame)
    const ro = new ResizeObserver(syncAndMeasure)
    ro.observe(el)
    if (el.firstElementChild) ro.observe(el.firstElementChild)
    return () => {
      cancelAnimationFrame(frame)
      ro.disconnect()
    }
  }, [measureTableScroll, visibleColumns, items.length, viewMode])

  const rankings = useMemo(() => report?.summary[dimension] ?? [], [report?.summary, dimension])
  const rankingTotalCount = report?.summary_totals?.[dimension] ?? rankings.length
  const filteredRankings = useMemo(() => {
    const q = rankSearch.trim().toLowerCase()
    if (!q) return rankings.map((row, idx) => ({ row, rank: idx + 1 }))
    const out: Array<{ row: Schema['TrafficConnectionSummary']; rank: number }> = []
    for (let i = 0; i < rankings.length; i++) {
      const row = rankings[i]
      const loc = row.geo ? formatGeoLocation(row.geo) : ''
      const net = row.geo ? formatGeoNetwork(row.geo, true) : ''
      const hay = `${row.name} ${row.label ?? ''} ${loc} ${net}`.toLowerCase()
      if (hay.includes(q)) out.push({ row, rank: i + 1 })
    }
    return out
  }, [rankings, rankSearch])
  const visibleRankings = useMemo(
    () => filteredRankings.slice(0, rankVisibleCount),
    [filteredRankings, rankVisibleCount],
  )
  const sourceCoverage = report?.source_ip_unattributed
  const cutoff = report ? Date.parse(report.as_of) - report.retention_days * 86_400_000 : undefined
  const fromStartMs = (() => {
    if (!search.from) return undefined
    try {
      const iso = parseDateTimeLocalInput(`${search.from}T00:00`)
      return iso ? Date.parse(iso) : undefined
    } catch {
      return Date.parse(`${search.from}T00:00:00Z`)
    }
  })()
  const outsideRetention = cutoff !== undefined && fromStartMs !== undefined && Number.isFinite(fromStartMs) && fromStartMs < cutoff
  const nodeNames = useMemo(() => new Map(nodes.map(n => [n.id, n.name])), [nodes])

  const change = useCallback((next: TrafficFilters) => update({ conn_page: undefined, ...next }), [update])

  const uploadBig = BigInt(report?.upload_bytes ?? '0')
  const downloadBig = BigInt(report?.download_bytes ?? '0')
  const totalBig = uploadBig + downloadBig
  const uploadPct = sharePercent(uploadBig, totalBig)
  const downloadPct = totalBig > 0n ? Math.max(0, Number((100 - uploadPct).toFixed(1))) : 0
  const metricDenominator = metric === 'connections'
    ? BigInt(report?.total ?? 0)
    : metric === 'upload' ? uploadBig : metric === 'download' ? downloadBig : totalBig

  const gapDetails = useMemo<Schema['TrafficConnectionGapDetail'][]>(() => {
    if (report?.history_gap_details && report.history_gap_details.length > 0) {
      return report.history_gap_details
    }
    return (report?.history_gap_nodes ?? []).map(node_id => ({
      node_id,
      count: 1,
      reason: 'legacy_unknown' as const,
      missing_estimate: 0,
    }))
  }, [report?.history_gap_details, report?.history_gap_nodes])

  const ackGapMutation = useMutation({
    mutationFn: async (opts: { nodes?: string[]; before?: string; label?: string }) => {
      setAckPendingNode(opts.nodes?.length === 1 ? opts.nodes[0] : '__all__')
      try {
        return await api.ackTrafficConnectionGaps(
          { nodes: opts.nodes, before: opts.before },
          `ack-conn-gaps-${generateIdempotencyKey()}`,
        )
      } finally {
        setAckPendingNode(null)
      }
    },
    onSuccess: (_res, vars) => {
      if (vars.label) {
        toast.success(`已忽略节点「${vars.label}」的采集缺口提示`)
      } else {
        toast.success('已忽略当前全部连接采集缺口提示')
      }
      if (!vars.nodes || vars.nodes.length === 0 || gapDetails.length <= 1) {
        setGapPopoverOpen(false)
      }
      void queryClient.invalidateQueries({ queryKey: ['traffic-connections'] })
    },
    onError: (err: Error) => {
      toast.error(`忽略失败：${err.message}`)
    },
  })
  const insights = heavyInsightsQuery.data?.audit_insights ?? report?.audit_insights
  const ipv4Bytes = BigInt(insights?.ipv4_bytes ?? '0')
  const ipv6Bytes = BigInt(insights?.ipv6_bytes ?? '0')
  const ipTotal = ipv4Bytes + ipv6Bytes
  const ipv6Pct = sharePercent(ipv6Bytes, ipTotal)
  const anomalyTotal = insights?.anomaly_connections
    ?? ((insights?.blocked_connections ?? 0) + (insights?.sensitive_port_connections ?? 0) + (insights?.upload_heavy_connections ?? 0))

  const handleSelectTrendBar = (pt: ConnectionBarPoint) => {
    const startMs = Date.parse(pt.stamp)
    if (!Number.isFinite(startMs)) return
    const sliceDur = interval === 'hour' ? 3_600_000 : 86_400_000
    const nextFrom = new Date(startMs).toISOString()
    const nextTo = new Date(startMs + sliceDur).toISOString()
    if (search.conn_from_ts === nextFrom && search.conn_to_ts === nextTo) {
      change({ conn_from_ts: undefined, conn_to_ts: undefined })
    } else {
      change({ conn_from_ts: nextFrom, conn_to_ts: nextTo })
    }
  }

  const handleBrushTrendRange = (startStamp: string, endStamp: string) => {
    const sMs = Date.parse(startStamp)
    const eMs = Date.parse(endStamp)
    if (!Number.isFinite(sMs) || !Number.isFinite(eMs)) return
    const sliceDur = interval === 'hour' ? 3_600_000 : 86_400_000
    const lo = Math.min(sMs, eMs)
    const hi = Math.max(sMs, eMs) + sliceDur
    change({ conn_from_ts: new Date(lo).toISOString(), conn_to_ts: new Date(hi).toISOString() })
  }

  const effectiveTrend = useMemo(() => (
    hasTimeSlice && trendCache?.key === trendCacheKey
      ? { rows: trendCache.rows, from: trendCache.from, to: trendCache.to }
      : report
        ? { rows: report.trend, from: report.from, to: report.to }
        : null
  ), [hasTimeSlice, trendCache, trendCacheKey, report])

  const timelineAnnotations = useMemo<TimelineAnnotation[]>(() => {
    const ops = opsQuery.data?.items ?? []
    if (!ops.length || !effectiveTrend) return []
    const rangeStart = bucketTime(Date.parse(effectiveTrend.from), interval)
    const rangeEnd = Date.parse(effectiveTrend.to)
    if (!Number.isFinite(rangeStart) || !Number.isFinite(rangeEnd)) return []
    const out: TimelineAnnotation[] = []
    for (const op of ops) {
      const ts = Date.parse(op.created_at)
      if (!Number.isFinite(ts) || ts < rangeStart || ts >= rangeEnd) continue
      const bucket = new Date(bucketTime(ts, interval)).toISOString()
      out.push({
        id: op.id,
        stamp: op.created_at,
        bucketStamp: bucket,
        label: operationNames[op.kind] ?? op.kind,
        detail: op.subject || (op.targets.length ? `${op.targets.length} 台节点` : '全局变更'),
        tone: op.state === 'failed' || op.state === 'partial' ? 'danger' : 'warning',
      })
    }
    return out
  }, [opsQuery.data?.items, effectiveTrend, interval])

  const effectiveFlowLinks = heavyInsightsQuery.data?.flow_links ?? report?.flow_links
  const effectiveHeatmap = hasTimeSlice && matrixCache?.key === baseFilterKey
    ? matrixCache.heatmap
    : (heavyInsightsQuery.data?.activity_heatmap ?? report?.activity_heatmap)
  const effectiveNodeHourly = hasTimeSlice && matrixCache?.key === baseFilterKey
    ? matrixCache.nodeHourly
    : (heavyInsightsQuery.data?.node_hourly ?? report?.node_hourly)
  const effectiveMatrixTo = hasTimeSlice && matrixCache?.key === baseFilterKey
    ? matrixCache.to
    : (heavyInsightsQuery.data?.to ?? report?.to)

  const toggleUploadHeavy = () => {
    if (search.conn_direction === 'upload_heavy') {
      change({
        conn_direction: undefined,
        ...(search.conn_min_bytes === 1_048_576 ? { conn_min_bytes: undefined } : {}),
      })
    } else {
      change({
        conn_direction: 'upload_heavy',
        ...(search.conn_min_bytes ? {} : { conn_min_bytes: 1_048_576 }),
        conn_sort: 'upload',
        conn_order: 'desc',
      })
    }
  }

  const auditPresets: AuditPresetItem[] = [
    {
      id: 'large',
      label: '大流量 ≥50MiB',
      count: insights?.large_connections,
      active: search.conn_min_bytes === 52_428_800,
      apply: () => change(search.conn_min_bytes === 52_428_800 ? { conn_min_bytes: undefined } : { conn_min_bytes: 52_428_800, conn_sort: 'bytes', conn_order: 'desc' }),
    },
    {
      id: 'upload_heavy',
      label: '高上传',
      count: insights?.upload_heavy_connections,
      active: search.conn_direction === 'upload_heavy',
      tone: 'warning',
      apply: toggleUploadHeavy,
    },
    {
      id: 'sensitive',
      label: '敏感端口',
      count: insights?.sensitive_port_connections,
      active: search.conn_port_group === 'sensitive',
      tone: 'danger',
      apply: () => change({ conn_port_group: search.conn_port_group === 'sensitive' ? undefined : 'sensitive' }),
    },
    {
      id: 'blocked',
      label: '被拦截',
      count: insights?.blocked_connections,
      active: search.conn_outbound_type === 'block',
      tone: 'danger',
      apply: () => change({ conn_outbound_type: search.conn_outbound_type === 'block' ? undefined : 'block' }),
    },
    {
      id: 'long',
      label: '长连接 ≥10m',
      count: insights?.long_connections,
      active: search.conn_min_duration === 600,
      apply: () => change({ conn_min_duration: search.conn_min_duration === 600 ? undefined : 600 }),
    },
    {
      id: 'ipv6',
      label: '仅 IPv6',
      count: insights?.ipv6_connections,
      active: search.conn_ip_version === 'ipv6',
      apply: () => change({ conn_ip_version: search.conn_ip_version === 'ipv6' ? undefined : 'ipv6' }),
    },
    {
      id: 'udp',
      label: '仅 UDP',
      count: insights?.udp_connections,
      active: search.conn_network === 'udp',
      apply: () => change({ conn_network: search.conn_network === 'udp' ? undefined : 'udp' }),
    },
    {
      id: 'exclude_direct',
      label: '隐藏端口转发',
      count: search.conn_exclude_direct ? undefined : insights?.direct_connections,
      active: Boolean(search.conn_exclude_direct),
      apply: () => change({ conn_exclude_direct: search.conn_exclude_direct ? undefined : true }),
    },
    {
      id: 'exclude_relay',
      label: '隐藏节点中转',
      count: search.conn_exclude_relay ? undefined : insights?.relay_connections,
      active: Boolean(search.conn_exclude_relay),
      apply: () => change({ conn_exclude_relay: search.conn_exclude_relay ? undefined : true }),
    },
  ]

  const excludeSourceIp = (ip: string) => {
    const clean = ip.trim()
    if (!clean) return
    const current = (search.conn_exclude_source_ips ?? '').split(',').map(s => s.trim()).filter(Boolean)
    if (current.includes(clean)) return
    const next = [...current, clean].slice(-50)
    change({
      conn_exclude_source_ips: next.join(','),
      ...(search.conn_source_ip === clean ? { conn_source_ip: undefined } : {}),
    })
    toast.success(`已排除来源 IP ${clean}`)
  }

  const relayNameByIp = useMemo(() => {
    const map = new Map<string, string>()
    for (const row of report?.summary.source_ips ?? []) {
      if (row.name && row.relay_node_name) map.set(row.name, row.relay_node_name)
    }
    for (const item of items) {
      if (item.source_ip && item.relay_node_name && !map.has(item.source_ip)) {
        map.set(item.source_ip, item.relay_node_name)
      }
    }
    return map
  }, [report?.summary.source_ips, items])

  const exportDetailCsv = async () => {
    if (!report || exportingCsv) return
    setExportingCsv(true)
    try {
      const { truncated, limit } = await api.downloadTrafficConnectionsCsv(filterParams)
      if (truncated) {
        toast.warning(`连接记录超过上限，已导出前 ${(limit ?? 10_000).toLocaleString()} 条，请缩小时间或筛选范围以获取全量`)
      } else {
        toast.success('连接明细 CSV 已开始下载')
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '导出 CSV 失败')
    } finally {
      setExportingCsv(false)
    }
  }

  return (
    <section id="connection-analysis" className="min-w-0 space-y-3.5 scroll-mt-20" aria-label="连接明细">
      {/* Compact Workbench Header + Unified Filter Bar */}
      <div className="panel min-w-0 space-y-3 p-3.5 sm:p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-sm font-semibold text-foreground">连接记录与分析</h2>
            {report?.history_gap && (
              <Popover
                open={gapPopoverOpen}
                onOpenChange={setGapPopoverOpen}
                trigger="click"
                placement="bottomLeft"
                content={
                  <div className="w-80 space-y-2.5 text-xs sm:w-96">
                    <div className="flex items-center justify-between gap-2">
                      <div className="font-semibold text-foreground">当前时段连接采集缺口</div>
                      <AntButton
                        size="small"
                        type="link"
                        className="!h-auto !px-1 text-xs"
                        icon={<CheckCheck size={12} />}
                        loading={ackGapMutation.isPending && ackPendingNode === '__all__'}
                        disabled={ackGapMutation.isPending}
                        onClick={() => ackGapMutation.mutate({
                          nodes: gapDetails.length > 0 ? gapDetails.map(d => d.node_id) : undefined,
                          before: report.to,
                        })}
                      >
                        全部忽略
                      </AntButton>
                    </div>
                    <p className="text-[11px] leading-relaxed text-muted-foreground">
                      以下节点在当前查询时段内存在未确认的连接记录缺口，仅影响明细与排行审计，不影响流量总账与用户配额。
                    </p>
                    {gapDetails.length > 0 && (
                      <div className="max-h-60 divide-y divide-border/60 overflow-y-auto rounded-lg border border-border/60 bg-muted/20">
                        {gapDetails.map(item => {
                          const label = nodeNames.get(item.node_id) ?? item.node_id
                          const isPending = ackGapMutation.isPending && ackPendingNode === item.node_id
                          return (
                            <div key={item.node_id} className="flex items-start justify-between gap-2 px-2.5 py-2">
                              <div className="min-w-0 space-y-0.5">
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <button
                                    type="button"
                                    className="max-w-[140px] truncate font-medium text-foreground hover:text-primary"
                                    title={`按节点「${label}」筛选`}
                                    onClick={() => {
                                      change({ node: search.node === item.node_id ? undefined : item.node_id })
                                      setGapPopoverOpen(false)
                                    }}
                                  >
                                    {label}
                                  </button>
                                  <Tag color="warning" className="!m-0 text-[10px] leading-4">
                                    {formatGapReason(item.reason)}
                                  </Tag>
                                </div>
                                <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-muted-foreground tabular-nums">
                                  {item.last_at && <span>最近：{formatTime(item.last_at)}</span>}
                                  {item.count > 1 && <span>共 {item.count} 次</span>}
                                  {item.missing_estimate > 0 && <span>约缺 {item.missing_estimate.toLocaleString()} 条</span>}
                                </div>
                              </div>
                              <AntButton
                                size="small"
                                type="text"
                                className="shrink-0 !px-1.5 text-[11px] text-muted-foreground hover:!text-foreground"
                                loading={isPending}
                                disabled={ackGapMutation.isPending}
                                onClick={() => ackGapMutation.mutate({
                                  nodes: [item.node_id],
                                  before: item.last_at || report.to,
                                  label,
                                })}
                              >
                                忽略
                              </AntButton>
                            </div>
                          )
                        })}
                      </div>
                    )}
                    <p className="text-[11px] text-muted-foreground">
                      忽略后历史提示不再反复出现；若短期内再次触发，请检查该节点短连接并发或与主控的网络连通性。
                    </p>
                  </div>
                }
              >
                <button
                  type="button"
                  className="inline-flex items-center gap-1 rounded-full border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-600 transition-colors hover:bg-amber-500/15 dark:text-amber-300"
                >
                  <AlertTriangle size={11} />
                  <span>{gapDetails.length > 0 ? `采集缺口 (${gapDetails.length})` : '采集缺口'}</span>
                </button>
              </Popover>
            )}
            {outsideRetention && (
              <Tag color="warning" className="!m-0 text-[11px]">所选范围超出留存期</Tag>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <AntButton
              size="small"
              icon={<ShieldBan size={13} className="text-primary" />}
              onClick={() => setAuditPolicyOpen(true)}
            >
              <span>拦截规则</span>
              {(auditPolicyQuery.data?.managed_rules_count ?? 0) > 0 && (
                <span className="ml-1 rounded-full bg-primary/15 px-1.5 text-[10px] font-semibold text-primary tabular-nums">
                  {auditPolicyQuery.data?.managed_rules_count}
                </span>
              )}
            </AntButton>
            <AntButton
              size="small"
              icon={analysisCollapsed ? <ChevronDown size={13} /> : <ChevronUp size={13} />}
              onClick={() => setAnalysisCollapsed(v => !v)}
            >
              {analysisCollapsed ? '展开图表' : '收起图表'}
            </AntButton>
          </div>
        </div>

        <ConnectionFilterBar
          defaultDimension={dimension}
          search={search}
          activeFilters={activeFilters}
          users={users}
          nodes={nodes}
          sourceIpOptions={sourceIpOptions}
          dimensionCandidates={dimensionCandidates}
          auditPresets={auditPresets}
          onChange={change}
        />
      </div>

      {days > 90 ? (
        <div className="panel p-6 text-center text-sm text-muted-foreground">连接明细最多查询 90 天，请缩短日期范围。</div>
      ) : report ? (
        <>
          <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />

          {/* 4 High-Signal Hero KPIs */}
          <div className="grid grid-cols-2 gap-2.5 sm:gap-3 lg:grid-cols-4" aria-label="已结束连接汇总">
            <div className="kpi-tile px-3 py-2.5 sm:px-4 sm:py-3" data-accent="primary" title={TRAFFIC_DIRECTION_HINT}>
              <div className="flex items-center justify-between gap-1 text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1 truncate">
                  <span className="truncate">总流量</span>
                  <Info size={11} className="shrink-0 opacity-65" aria-hidden />
                </span>
                <span className="hidden shrink-0 tabular-nums text-[11px] sm:inline">↓ {downloadPct}% / ↑ {uploadPct}%</span>
              </div>
              <div className="mt-1 text-xl font-bold tracking-tight tabular-nums text-foreground" title={exactBytes(totalBig.toString())}>
                {formatBytes(totalBig.toString())}
              </div>
              <div className="mt-2 flex h-1.5 w-full overflow-hidden rounded-full bg-[var(--track-bg)]" aria-hidden>
                <span style={{ width: `${downloadPct}%`, background: 'var(--chart-1)' }} />
                <span style={{ width: `${uploadPct}%`, background: 'var(--chart-2)' }} />
              </div>
              <div className="mt-1 flex items-center justify-between text-[11px] text-muted-foreground tabular-nums">
                <span title={exactBytes(report.download_bytes ?? '0')}>↓ {formatBytes(report.download_bytes ?? '0')}</span>
                <span title={exactBytes(report.upload_bytes ?? '0')}>↑ {formatBytes(report.upload_bytes ?? '0')}</span>
              </div>
            </div>

            <div className="kpi-tile px-3 py-2.5 sm:px-4 sm:py-3" data-accent="cyan">
              <div className="text-xs text-muted-foreground">连接总数与均值</div>
              <div className="mt-1 text-xl font-bold tracking-tight tabular-nums text-foreground">
                {report.total.toLocaleString()}
                <span className="ml-1.5 text-xs font-normal text-muted-foreground">条</span>
              </div>
              <div className="mt-2 text-[11px] text-muted-foreground tabular-nums">
                {`均值 ${report.total > 0 ? formatBytes(averageBytes(totalBig, report.total)) : '—'} / 条`}
              </div>
              {insights && (
                <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
                  {`${insights.unique_domains.toLocaleString()} 域名 · ${insights.unique_destination_ips.toLocaleString()} 目标 IP`}
                </div>
              )}
            </div>

            <div className="kpi-tile px-3 py-2.5 sm:px-4 sm:py-3" data-accent="emerald">
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span>来源 IP</span>
                {(report.source_ip_regions?.length ?? 0) > 0 ? (
                  <button
                    type="button"
                    onClick={() => {
                      setAnalysisCollapsed(false)
                      setInsightTab('regions')
                    }}
                    className="inline-flex items-center gap-0.5 text-[11px] font-medium text-primary hover:underline tabular-nums"
                  >
                    <MapPin size={10} />
                    <span>{report.source_ip_regions!.length} 个地区</span>
                  </button>
                ) : (
                  <span className="tabular-nums text-[11px]">IPv6 {ipv6Pct}%</span>
                )}
              </div>
              <div className="mt-1 flex items-baseline justify-between gap-2">
                <div className="text-xl font-bold tracking-tight tabular-nums text-foreground">
                  {(insights?.unique_source_ips ?? sourceIpOptions.length).toLocaleString()}
                  <span className="ml-1.5 text-xs font-normal text-muted-foreground">个独立 IP</span>
                </div>
                {(report.summary.source_ips?.length ?? 0) > 0 && (
                  <button
                    type="button"
                    onClick={() => {
                      if (dimension !== 'source_ips') change({ conn_dimension: 'source_ips' })
                      setFullSourceIpOpen(true)
                    }}
                    className="shrink-0 text-[11px] font-medium text-primary hover:underline"
                  >
                    全量排行 →
                  </button>
                )}
              </div>
              <div className="mt-2 flex h-1.5 w-full overflow-hidden rounded-full bg-[var(--track-bg)]" aria-hidden>
                <span style={{ width: `${100 - ipv6Pct}%`, background: 'var(--primary)' }} />
                <span style={{ width: `${ipv6Pct}%`, background: 'var(--chart-2)' }} />
              </div>
              <div className="mt-1 flex items-center justify-between text-[11px] text-muted-foreground tabular-nums">
                <span>TCP {(insights?.tcp_connections ?? 0).toLocaleString()}</span>
                <span>UDP {(insights?.udp_connections ?? 0).toLocaleString()}</span>
              </div>
            </div>

            <div className="kpi-tile px-3 py-2.5 sm:px-4 sm:py-3" data-accent={anomalyTotal > 0 ? 'amber' : 'slate'}>
              <div className="flex items-center justify-between gap-1 text-xs text-muted-foreground">
                <span className="inline-flex min-w-0 items-center gap-1 truncate">
                  <ShieldAlert size={12} className={`shrink-0 ${anomalyTotal > 0 ? 'text-amber-500' : 'text-muted-foreground'}`} />
                  <span className="truncate">异常与拦截</span>
                </span>
                <span className="shrink-0 whitespace-nowrap text-[11px] tabular-nums">保留 {report.retention_days} 天</span>
              </div>
              <div className="mt-1 text-xl font-bold tracking-tight tabular-nums text-foreground">
                {anomalyTotal.toLocaleString()}
                <span className="ml-1.5 text-xs font-normal text-muted-foreground">
                  {anomalyTotal > 0 ? '条需关注' : '无异常命中'}
                </span>
              </div>
              <div className="mt-2 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px] tabular-nums">
                <button
                  type="button"
                  onClick={() => change({ conn_outbound_type: search.conn_outbound_type === 'block' ? undefined : 'block' })}
                  className="text-muted-foreground hover:text-destructive hover:underline"
                >
                  拦截 {(insights?.blocked_connections ?? 0).toLocaleString()}
                </button>
                <button
                  type="button"
                  onClick={() => change({ conn_port_group: search.conn_port_group === 'sensitive' ? undefined : 'sensitive' })}
                  className="text-muted-foreground hover:text-destructive hover:underline"
                >
                  敏感端口 {(insights?.sensitive_port_connections ?? 0).toLocaleString()}
                </button>
                <button
                  type="button"
                  onClick={toggleUploadHeavy}
                  className="text-muted-foreground hover:text-amber-500 hover:underline"
                >
                  高上传 {(insights?.upload_heavy_connections ?? 0).toLocaleString()}
                </button>
              </div>
            </div>
          </div>

          {/* Unified Collapsible Visual Analysis Panel (3 Modes: Trend+Rank / Sankey Flow / Multi-Dim Matrix) */}
          {!analysisCollapsed && (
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
                              <span className="rounded-full bg-primary/15 px-1.5 text-[10px] font-semibold text-primary tabular-nums">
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
                        { value: 'hour', label: '按小时' },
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
                            <span className="rounded-full bg-[var(--surface-well)] px-2 py-0.5 text-[11px] font-medium text-muted-foreground tabular-nums">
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
                              const isCountryDim = dimension === 'source_countries' || dimension === 'destination_countries'
                              const displayName = dimension === 'nodes'
                                ? (nodeNames.get(row.name) ?? row.name)
                                : isCountryDim && row.label
                                  ? `${row.label} (${row.name})`
                                  : row.name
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
                                    aria-label={`筛选${dimensions[dimension].label} ${row.name}`}
                                  >
                                    <div className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2">
                                      <span className={`min-w-5 text-[11px] tabular-nums ${rank <= 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                                        {String(rank).padStart(2, '0')}
                                      </span>
                                      <span className="min-w-0">
                                        <span title={displayName} className={`flex items-center gap-1.5 ${isIpDim ? 'font-mono text-xs' : 'font-medium text-foreground group-hover:text-primary'}`}>
                                          <span className="truncate">{displayName}</span>
                                          {dimension === 'source_ips' && row.relay_node_name && (
                                            <Tag color="geekblue" className="!m-0 shrink-0 text-[10px] leading-4">中转 · {row.relay_node_name}</Tag>
                                          )}
                                          {appMatch && (
                                            <span className={`shrink-0 rounded border px-1.5 py-0 text-[10px] font-medium ${serviceToneClass(appMatch.tone)}`}>
                                              {appMatch.name}
                                            </span>
                                          )}
                                          {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 shrink-0 text-[10px] leading-4">{svc.name}</Tag>}
                                        </span>
                                        {row.geo ? (
                                          <span className="mt-0.5 block truncate"><GeoHint label={dimension === 'source_ips' ? '来源 IP' : '目标 IP'} geo={row.geo} compact /></span>
                                        ) : isIpDim ? (
                                          <span className="mt-0.5 block"><IPGeoBadge ip={row.name} /></span>
                                        ) : null}
                                      </span>
                                      <span className="text-right tabular-nums">
                                        <span className="font-semibold text-foreground">{metric === 'connections' ? `${row.connections.toLocaleString()} 条` : formatBytes(String(rowVal))}</span>
                                        <span className="ml-1.5 inline-block w-10 text-right text-[11px] text-muted-foreground">{pct.toFixed(1)}%</span>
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
                            <div className="mt-2 flex flex-wrap items-center justify-between gap-2 border-t border-border/50 pt-2 text-[11px]">
                              <span className="text-muted-foreground tabular-nums">
                                已显示 {visibleRankings.length.toLocaleString()} / {filteredRankings.length.toLocaleString()} 条
                                {rankingTotalCount > rankings.length ? `（总计 ${rankingTotalCount.toLocaleString()}）` : ''}
                              </span>
                              <div className="flex items-center gap-2.5">
                                {filteredRankings.length > visibleRankings.length && (
                                  <>
                                    <button
                                      type="button"
                                      onClick={() => setRankVisibleCount(c => c + 100)}
                                      className="font-medium text-primary hover:underline"
                                    >
                                      加载更多 (+100)
                                    </button>
                                    <button
                                      type="button"
                                      onClick={() => setRankVisibleCount(filteredRankings.length)}
                                      className="text-muted-foreground hover:text-foreground hover:underline"
                                    >
                                      全部展开
                                    </button>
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
                        <p className="mt-2 border-t border-border/50 pt-1.5 text-[11px] text-muted-foreground tabular-nums">
                          {`另有 ${sourceCoverage.connections.toLocaleString()} 条未记录来源 IP 连接（↑ ${formatBytes(sourceCoverage.upload_bytes)} · ↓ ${formatBytes(sourceCoverage.download_bytes)}）`}
                        </p>
                      )}
                    </div>
                  </div>
                )}

                {insightTab === 'regions' && (
                  <TrafficSourceRegionsPanel
                    regions={report.source_ip_regions}
                    rangeFrom={report.from}
                    rangeTo={report.to}
                    activeSourceCountry={search.conn_source_country}
                    onFilter={change}
                    onInspectSourceIp={ip => setInspectedSourceIp(ip)}
                  />
                )}

                {insightTab === 'treemap' && (
                  <TrafficAppTreemap
                    domains={report.summary.domains}
                    destinationIps={report.summary.destination_ips}
                    onFilter={change}
                  />
                )}

                {insightTab === 'flow' && (
                  heavyInsightsQuery.isPending && !(effectiveFlowLinks?.length) ? (
                    <DataState loading error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : heavyInsightsQuery.error && !(effectiveFlowLinks?.length) ? (
                    <DataState loading={false} error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : (
                    <TrafficFlowSankey
                      links={effectiveFlowLinks ?? []}
                      nodeNames={nodeNames}
                      sourceGeoMap={sourceGeoMap}
                      onFilter={change}
                    />
                  )
                )}

                {insightTab === 'heatmap' && (
                  heavyInsightsQuery.isPending && !(effectiveHeatmap?.length) ? (
                    <DataState loading error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : heavyInsightsQuery.error && !(effectiveHeatmap?.length) ? (
                    <DataState loading={false} error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : (
                    <TrafficActivityHeatmap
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
                    />
                  )
                )}

                {insightTab === 'nodes' && (
                  heavyInsightsQuery.isPending && !(effectiveNodeHourly?.length) ? (
                    <DataState loading error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : heavyInsightsQuery.error && !(effectiveNodeHourly?.length) ? (
                    <DataState loading={false} error={heavyInsightsQuery.error} retry={() => { void heavyInsightsQuery.refetch() }} />
                  ) : (
                    <TrafficNodeHealthMatrix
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
                    />
                  )
                )}

                {insightTab === 'matrix' && (
                  <MultiDimAuditMatrix report={report} onFilter={change} />
                )}
              </div>
            </div>
          )}

          {/* Connection Details Panel: use overflow-x-clip instead of .panel (overflow:hidden) so sticky mirror scrollbar works */}
          <div className="min-w-0 space-y-3 overflow-x-clip rounded-2xl border border-border/75 bg-card p-3.5 shadow-xs sm:p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2.5">
                <h3 className="text-sm font-semibold text-foreground">连接明细</h3>
                <Segmented
                  size="small"
                  aria-label="连接明细展示模式"
                  value={viewMode}
                  onChange={v => setViewMode(v as ConnectionViewMode)}
                  options={[
                    { value: 'table', label: '平铺明细' },
                    { value: 'by_source', label: '按来源 IP 分组' },
                    { value: 'by_target', label: '按应用/目标分组' },
                  ]}
                />
                <span className="hidden text-xs text-muted-foreground md:inline">
                  点击行可弹出卡片式完整详情
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {viewMode === 'table' && <ConnectionColumnSettings prefs={columnPrefs} onChange={setColumnPrefs} />}
                <Button type="button" size="sm" variant="outline" disabled={!report.items.length || exportingCsv} onClick={() => { void exportDetailCsv() }}>
                  <Download size={13} />{exportingCsv ? '正在导出…' : '导出 CSV'}
                </Button>
              </div>
            </div>

            {viewMode === 'table' ? (
              <>
                {scrollMeta.hasOverflow && (
                  <div className="sticky top-14 z-20 flex items-center gap-2 rounded-xl border border-border/80 bg-card/92 px-2.5 py-1.5 shadow-sm backdrop-blur-md sm:top-16" aria-label="表格顶部横向滑动控制">
                    <div
                      ref={topScrollRef}
                      onScroll={syncFromTop}
                      className="min-w-0 flex-1 overflow-x-auto"
                      aria-label="表格顶部同步横向滚动条"
                    >
                      <div style={{ width: scrollMeta.scrollWidth, height: 6 }} />
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      <AntButton
                        size="small"
                        aria-label="向左平移表格"
                        disabled={!scrollMeta.canLeft}
                        icon={<ChevronLeft size={13} />}
                        onClick={() => nudgeTableScroll(-340)}
                      />
                      <AntButton
                        size="small"
                        aria-label="向右平移表格"
                        disabled={!scrollMeta.canRight}
                        icon={<ChevronRight size={13} />}
                        onClick={() => nudgeTableScroll(340)}
                      />
                    </div>
                  </div>
                )}

                <div className="relative min-w-0 overflow-hidden rounded-xl border border-border/75">
                  {scrollMeta.canLeft && (
                    <div className="pointer-events-none absolute inset-y-0 left-0 z-10 w-6 bg-gradient-to-r from-card/90 to-transparent" aria-hidden="true" />
                  )}
                  {scrollMeta.canRight && (
                    <div className="pointer-events-none absolute inset-y-0 right-0 z-10 w-7 bg-gradient-to-l from-card/90 to-transparent" aria-hidden="true" />
                  )}
                  <div
                    ref={tableScrollRef}
                    onScroll={syncFromTable}
                    className="min-w-0 overflow-x-auto"
                  >
                    <table className="w-full text-left text-xs sm:text-[13px]">
                      <thead className="sticky top-0 z-[1] bg-muted/65 backdrop-blur-sm">
                        <tr className="border-b text-muted-foreground">
                          {visibleColumns.map(col => col.sortKey ? (
                            <SortableTh
                              key={col.id}
                              column={col.sortKey}
                              label={col.label}
                              align={col.align}
                              sort={{ key: sortKey, dir: sortOrder }}
                              onSort={key => change({ conn_sort: key, conn_order: sortKey === key ? (sortOrder === 'asc' ? 'desc' : 'asc') : 'desc' })}
                              className="whitespace-nowrap px-3 py-2.5 text-xs"
                            />
                          ) : (
                            <th
                              key={col.id}
                              className={`whitespace-nowrap px-3 py-2.5 text-xs font-medium ${col.align === 'right' ? 'text-right' : ''}`}
                              scope="col"
                            >
                              {col.label}
                            </th>
                          ))}
                          <th className="w-10 px-2 py-2.5 text-right text-xs font-medium" scope="col">
                            <span className="sr-only">详情</span>
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {items.map(row => {
                          const rowKey = `${row.node_id}/${row.connection_id}`
                          return (
                            <ConnectionRow
                              key={rowKey}
                              row={row}
                              nodeNames={nodeNames}
                              auditPolicy={auditPolicyQuery.data?.policy}
                              columns={visibleColumns}
                              visibleSet={visibleSet}
                              selected={selectedRowKey === rowKey}
                              onFilter={change}
                              onSelect={picked => {
                                setExternalDetailRow(null)
                                setSelectedRowKey(`${picked.node_id}/${picked.connection_id}`)
                              }}
                            />
                          )
                        })}
                      </tbody>
                    </table>
                  </div>
                </div>
                {!report.items.length && <p className="py-4 text-center text-sm text-muted-foreground">当前条件下没有已同步连接。</p>}
              </>
            ) : (
              <ConnectionGroupedView
                mode={viewMode}
                items={items}
                nodeNames={nodeNames}
                onFilter={change}
                onSelectRow={picked => {
                  setExternalDetailRow(null)
                  setSelectedRowKey(`${picked.node_id}/${picked.connection_id}`)
                }}
                onInspectSourceIp={ip => setInspectedSourceIp(ip)}
              />
            )}

            <div className="flex flex-wrap items-center justify-between gap-2 pt-1 text-xs text-muted-foreground">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                {report.ip_geolocation && (
                  <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground/85">
                    <Info size={11} className="shrink-0" aria-hidden />
                    <span>
                      {`离线归属库：全球 ${geoLoadLabel[report.ip_geolocation.world]}${report.ip_geolocation.asn ? ` · ASN ${geoLoadLabel[report.ip_geolocation.asn]}` : ''} · 国内 IPv4 ${geoLoadLabel[report.ip_geolocation.china_ipv4]} · 国内 IPv6 ${geoLoadLabel[report.ip_geolocation.china_ipv6]}`}
                    </span>
                  </span>
                )}
              </div>
              {report.total > 0 && (
                <AntPagination
                  size="small"
                  simple={isMobile}
                  current={page}
                  pageSize={pageSize}
                  total={report.total}
                  pageSizeOptions={[20, 50, 100]}
                  showSizeChanger={!isMobile}
                  showQuickJumper={!isMobile && report.total > pageSize * 5}
                  showTotal={total => `共 ${total.toLocaleString()} 条`}
                  onChange={(nextPage, nextSize) => {
                    if (nextSize && nextSize !== pageSize) {
                      setPageSize(nextSize)
                      update({ conn_page: undefined })
                    } else {
                      update({ conn_page: nextPage <= 1 ? undefined : nextPage })
                    }
                  }}
                />
              )}
            </div>
          </div>
        </>
      ) : (
        <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />
      )}

      <ConnectionDetailDrawer
        row={selectedRow}
        nodeNames={nodeNames}
        auditPolicy={auditPolicyQuery.data?.policy}
        index={selectedIndex >= 0 ? selectedIndex : 0}
        total={selectedIndex >= 0 ? items.length : (externalDetailRow ? 1 : 0)}
        onNavigate={nextIdx => {
          const target = items[nextIdx]
          if (target) {
            setExternalDetailRow(null)
            setSelectedRowKey(`${target.node_id}/${target.connection_id}`)
          }
        }}
        onClose={() => {
          setSelectedRowKey(null)
          setExternalDetailRow(null)
        }}
        onFilter={change}
        onInspectSourceIp={ip => setInspectedSourceIp(ip)}
      />
      <ClientIPProfileDrawer
        ip={inspectedSourceIp}
        node={search.node}
        userId={search.user_id}
        users={users}
        from={search.from}
        to={search.to}
        fromTs={hasTimeSlice ? search.conn_from_ts : undefined}
        toTs={hasTimeSlice ? search.conn_to_ts : undefined}
        nodeNames={nodeNames}
        relayNodeName={inspectedSourceIp ? relayNameByIp.get(inspectedSourceIp) : undefined}
        onClose={() => setInspectedSourceIp(null)}
        onFilter={change}
        onExclude={excludeSourceIp}
        onInspectConnection={row => {
          setInspectedSourceIp(null)
          const key = `${row.node_id}/${row.connection_id}`
          if (items.some(i => `${i.node_id}/${i.connection_id}` === key)) {
            setExternalDetailRow(null)
            setSelectedRowKey(key)
          } else {
            setSelectedRowKey(null)
            setExternalDetailRow(row)
          }
        }}
      />
      <SourceIpRankingDrawer
        open={fullSourceIpOpen}
        report={report}
        metric={metric}
        totalCount={report?.summary_totals?.source_ips ?? insights?.unique_source_ips ?? report?.summary.source_ips?.length ?? 0}
        loadingMore={query.isFetching && (dimension !== 'source_ips' || (report?.summary.source_ips?.length ?? 0) < (report?.summary_totals?.source_ips ?? 0))}
        canLoadMore={dimension === 'source_ips' && !maxSourceIpLimit && (report?.summary_totals?.source_ips ?? 0) > (report?.summary.source_ips?.length ?? 0)}
        onLoadMax={() => setMaxSourceIpLimit(true)}
        onChangeMetric={m => change({ conn_metric: m })}
        onSelectIp={ip => change({ conn_source_ip: ip })}
        onInspectIp={ip => setInspectedSourceIp(ip)}
        onExcludeIp={excludeSourceIp}
        onClose={() => setFullSourceIpOpen(false)}
      />
      <TrafficAuditPolicyModal open={auditPolicyOpen} onClose={() => setAuditPolicyOpen(false)} />
    </section>
  )
}
