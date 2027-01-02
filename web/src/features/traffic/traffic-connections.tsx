import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Button as AntButton, Pagination as AntPagination, Segmented, Tag } from 'antd'
import {
  ChevronDown, ChevronLeft, ChevronRight, ChevronUp,
  Download, Info, ShieldBan,
} from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/shared/ui/button'
import { DataState, StaleErrorBanner } from '@/shared/ui/common'
import { SortableTh } from '@/shared/ui/sortable-header'
import { useIsMobile } from '@/shared/hooks/use-mobile'
import {
  bucketTime, filterDimensions,
  sharePercent, type Dimension,
} from '@/shared/lib/connection-analysis'
import {
  loadConnColumnPrefs,
  orderedVisibleColumns,
  type ConnColumnPrefs,
} from '@/shared/lib/connection-columns'
import { formatBytes, operationNames, totalBytes } from '@/shared/lib/format'
import { geoLoadLabel } from '@/shared/lib/ip-geo'
import { parseDateTimeLocalInput } from '@/shared/lib/timezone'
import { toast } from '@/shared/lib/toast'
import { calendarDate, type TrafficFilters } from '@/shared/lib/traffic'
import type { ConnectionBarPoint, TimelineAnnotation } from './analysis-chart'
import { ConnectionGapPopover } from './connection-gap-popover'
import {
  buildConnectionUserNames,
  buildSourceIpOptions,
  buildSourceUserMap,
  mergeAuditInsights,
} from './connection-attribution'
import { ConnectionGroupedView, type ConnectionViewMode } from './connection-grouped-view'
import { ConnectionInsightsPanel, type InsightTab } from './connection-insights-panel'
import { ConnectionKpiStrip } from './connection-kpi-strip'
import { ConnectionColumnSettings } from './connection-table-columns'
import { ConnectionFilterBar, type AuditPresetItem, type DimensionCandidate } from './traffic-connection-filters'
import { ConnectionRow } from './traffic-connection-row'
import type { UserRef } from './traffic-context'

const LazyConnectionDetailDrawer = lazy(() => import('./connection-detail-drawer').then(m => ({ default: m.ConnectionDetailDrawer })))
const LazyClientIPProfileDrawer = lazy(() => import('./client-ip-profile-drawer').then(m => ({ default: m.ClientIPProfileDrawer })))
const LazySourceIpRankingDrawer = lazy(() => import('./source-ip-ranking-drawer').then(m => ({ default: m.SourceIpRankingDrawer })))
const LazyTrafficAuditPolicyModal = lazy(() => import('./traffic-audit-policy-modal').then(m => ({ default: m.TrafficAuditPolicyModal })))

const DEFAULT_PAGE_SIZE = 20
type NodeRef = { id: string; name: string }
type Props = { search: TrafficFilters; update: (next: TrafficFilters) => void; nodes?: NodeRef[]; users?: UserRef[] }

export function TrafficConnections({ search, update, nodes = [], users = [] }: Props) {
  const isMobile = useIsMobile()
  const [auditPolicyOpen, setAuditPolicyOpen] = useState(false)
  const [columnPrefs, setColumnPrefs] = useState<ConnColumnPrefs>(() => loadConnColumnPrefs())
  const [selectedRowKey, setSelectedRowKey] = useState<string | null>(null)
  const [externalDetailRow, setExternalDetailRow] = useState<Schema['TrafficConnection'] | null>(null)
  const [inspectedSourceIp, setInspectedSourceIp] = useState<string | null>(null)
  const [fullSourceIpOpen, setFullSourceIpOpen] = useState(false)
  const [maxSourceIpLimit, setMaxSourceIpLimit] = useState(false)
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE)
  const [exportingCsv, setExportingCsv] = useState(false)
  const [insightTab, setInsightTab] = useState<InsightTab>('trend')
  const [analysisCollapsed, setAnalysisCollapsed] = useState(false)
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

  const userNames = useMemo(
    () => buildConnectionUserNames(users, report, items),
    [users, report, items],
  )

  const sourceIpOptions = useMemo(
    () => buildSourceIpOptions(sourcePool.key === sourcePoolKey ? sourcePool.items : [], liveSourceIps, items, userNames),
    [sourcePool, sourcePoolKey, liveSourceIps, items, userNames],
  )

  const sourceGeoMap = useMemo(() => {
    const map = new Map<string, Schema['IPGeolocation']>()
    for (const row of sourceIpOptions) {
      if (row.name && row.geo) map.set(row.name, row.geo)
    }
    return map
  }, [sourceIpOptions])

  const sourceUserMap = useMemo(
    () => buildSourceUserMap(sourceIpOptions, userNames),
    [sourceIpOptions, userNames],
  )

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
      users: (report?.summary.users ?? []).filter(r => r.name).map(r => ({
        value: r.name,
        label: r.label || userNames.get(r.name) || r.name,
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
  }, [report?.summary, items, sourceIpOptions, userNames])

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

  const insights = useMemo(
    () => mergeAuditInsights(report?.audit_insights, heavyInsightsQuery.data?.audit_insights),
    [report?.audit_insights, heavyInsightsQuery.data?.audit_insights],
  )
  const uniqueUsersCount = insights?.unique_users ?? report?.summary_totals?.users ?? report?.summary.users?.length ?? 0
  const singleAttributedUser = uniqueUsersCount === 1 ? report?.summary.users?.[0] : undefined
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
              <ConnectionGapPopover
                report={report}
                nodeNames={nodeNames}
                activeNode={search.node}
                onToggleNode={nid => change({ node: search.node === nid ? undefined : nid })}
              />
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
          userNames={userNames}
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

          <ConnectionKpiStrip
            report={report}
            insights={insights}
            search={search}
            dimension={dimension}
            totalBig={totalBig}
            downloadPct={downloadPct}
            uploadPct={uploadPct}
            ipv6Pct={ipv6Pct}
            anomalyTotal={anomalyTotal}
            fallbackUniqueSourceIps={sourceIpOptions.length}
            userNames={userNames}
            uniqueUsersCount={uniqueUsersCount}
            singleAttributedUser={singleAttributedUser}
            onOpenUsersRank={() => {
              setAnalysisCollapsed(false)
              setInsightTab('trend')
              change({ conn_dimension: 'users' })
            }}
            onOpenRegions={() => {
              setAnalysisCollapsed(false)
              setInsightTab('regions')
            }}
            onOpenFullSourceIps={() => setFullSourceIpOpen(true)}
            onToggleUploadHeavy={toggleUploadHeavy}
            onChange={change}
          />

          {!analysisCollapsed && (
            <ConnectionInsightsPanel
              report={report}
              search={search}
              nodes={nodes}
              nodeNames={nodeNames}
              userNames={userNames}
              sourceUserMap={sourceUserMap}
              insightTab={insightTab}
              setInsightTab={setInsightTab}
              metric={metric}
              interval={interval}
              dimension={dimension}
              metricDenominator={metricDenominator}
              hasTimeSlice={hasTimeSlice}
              effectiveTrend={effectiveTrend}
              timelineAnnotations={timelineAnnotations}
              handleSelectTrendBar={handleSelectTrendBar}
              handleBrushTrendRange={handleBrushTrendRange}
              maxSourceIpLimit={maxSourceIpLimit}
              setMaxSourceIpLimit={setMaxSourceIpLimit}
              setFullSourceIpOpen={setFullSourceIpOpen}
              setInspectedSourceIp={setInspectedSourceIp}
              excludeSourceIp={excludeSourceIp}
              sourceGeoMap={sourceGeoMap}
              heavyInsightsQuery={heavyInsightsQuery}
              effectiveFlowLinks={effectiveFlowLinks}
              effectiveHeatmap={effectiveHeatmap}
              effectiveNodeHourly={effectiveNodeHourly}
              effectiveMatrixTo={effectiveMatrixTo}
              change={change}
            />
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
                    { value: 'by_user', label: '按用户分组' },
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
                              userNames={userNames}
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
                userNames={userNames}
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

      {selectedRow && (
        <Suspense fallback={null}>
          <LazyConnectionDetailDrawer
        row={selectedRow}
        nodeNames={nodeNames}
        userNames={userNames}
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
        </Suspense>
      )}
      {inspectedSourceIp && (
        <Suspense fallback={null}>
          <LazyClientIPProfileDrawer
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
        </Suspense>
      )}
      {fullSourceIpOpen && (
        <Suspense fallback={null}>
          <LazySourceIpRankingDrawer
        open={fullSourceIpOpen}
        report={report}
        metric={metric}
        totalCount={report?.summary_totals?.source_ips ?? insights?.unique_source_ips ?? report?.summary.source_ips?.length ?? 0}
        userNames={userNames}
        loadingMore={query.isFetching && (dimension !== 'source_ips' || (report?.summary.source_ips?.length ?? 0) < (report?.summary_totals?.source_ips ?? 0))}
        canLoadMore={dimension === 'source_ips' && !maxSourceIpLimit && (report?.summary_totals?.source_ips ?? 0) > (report?.summary.source_ips?.length ?? 0)}
        onLoadMax={() => setMaxSourceIpLimit(true)}
        onChangeMetric={m => change({ conn_metric: m })}
        onSelectIp={ip => change({ conn_source_ip: ip })}
        onSelectUser={uid => change({ user_id: uid })}
        onInspectIp={ip => setInspectedSourceIp(ip)}
        onExcludeIp={excludeSourceIp}
        onClose={() => setFullSourceIpOpen(false)}
          />
        </Suspense>
      )}
      {auditPolicyOpen && (
        <Suspense fallback={null}>
          <LazyTrafficAuditPolicyModal open={auditPolicyOpen} onClose={() => setAuditPolicyOpen(false)} />
        </Suspense>
      )}
    </section>
  )
}

