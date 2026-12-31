import { lazy, Suspense, useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Tag } from 'antd'
import { ArrowUpRight, Download, ShieldAlert, ShieldBan } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { exactBytes, formatBytes, totalBytes, usageChartScale } from '@/lib/format'
import { parseDateTimeLocalInput } from '@/lib/timezone'
import { calendarDate, connectionRankingCsv, downloadTrafficCsv, type TrafficFilters } from '@/lib/traffic'
import {
  averageBytes, bucketTime, dimensions, filterDimensions, metrics, metricValue,
  quickDimensions, sharePercent, type Dimension, type Metric,
} from '@/lib/connection-analysis'
import { DataState, FilterSelect, StaleErrorBanner } from './common'
import { IPGeoBadge } from './ip-geo-badge'
import { geoLoadLabel, portServiceInfo } from '@/lib/ip-geo'
import { SortableTh } from './sortable-header'
import { TrafficAuditPolicyModal } from './traffic-audit-policy-modal'
import { ConnectionColumnSettings } from './connection-table-columns'
import { ConnectionRow, GeoHint } from './traffic-connection-row'
import { ConnectionFilterBar } from './traffic-connection-filters'
import { MultiDimAuditMatrix } from './traffic-audit-matrix'
import {
  loadConnColumnPrefs,
  orderedVisibleColumns,
  type ConnColumnPrefs,
} from '@/lib/connection-columns'
import type { ConnectionBarPoint } from './analysis-chart'

const ConnectionBarChart = lazy(() => import('./analysis-chart').then(m => ({ default: m.ConnectionBarChart })))
const pageSize = 20
const sortOptions = [{ value: 'started_at', label: '建立时间' }, { value: 'bytes', label: '总流量' }, { value: 'upload', label: '上传' }, { value: 'download', label: '下载' }]

type NodeRef = { id: string; name: string }
type Props = { search: TrafficFilters; update: (next: TrafficFilters) => void; nodes?: NodeRef[] }

function ConnectionTrend({ report, metric, interval }: { report: Schema['TrafficConnectionReport']; metric: Metric; interval: 'hour' | 'day' }) {
  if (!report.trend) return <p className="text-sm text-muted-foreground">未取得分时连接记录。</p>
  const rows = new Map(report.trend.map(p => [Date.parse(p.timestamp), p]))
  const scale = usageChartScale(report.trend)
  const start = bucketTime(Date.parse(report.from), interval), end = Date.parse(report.to)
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
  return <Suspense fallback={<div className="h-48 sm:h-56" />}>
    <ConnectionBarChart
      title="已结束连接随建立时间分布"
      points={points}
      stacked={stacked}
      seriesLabel={metrics[metric]}
      format={n => metric === 'connections' ? String(Math.round(n)) : `${Number(n.toFixed(1))} ${scale.unit}`}
    />
  </Suspense>
}

export function TrafficConnections({ search, update, nodes = [] }: Props) {
  const [auditPolicyOpen, setAuditPolicyOpen] = useState(false)
  const [columnPrefs, setColumnPrefs] = useState<ConnColumnPrefs>(() => loadConnColumnPrefs())
  const visibleColumns = orderedVisibleColumns(columnPrefs)
  const auditPolicyQuery = useQuery({
    queryKey: ['audit-policy'],
    queryFn: ({ signal }) => api.auditPolicy(signal),
    staleTime: 60_000,
  })
  const dimension: Dimension = search.conn_dimension ?? 'source_ips'
  const metric = search.conn_metric ?? 'bytes', page = search.conn_page ?? 1
  const days = search.from && search.to ? (Date.parse(search.to) - Date.parse(search.from)) / 86_400_000 + 1 : 1
  const interval = search.conn_trend ?? (days <= 3 ? 'hour' : 'day')
  const activeFilters = Object.values(filterDimensions).filter(d => search[d.key])
  const sortKey = search.conn_sort ?? 'started_at'
  const sortOrder = search.conn_order ?? 'desc'
  const filterParams: Record<string, string | number | undefined> = {
    ...Object.fromEntries(activeFilters.map(d => [d.field, search[d.key]])),
    user_id: search.user_id,
    q: search.conn_q,
    min_bytes: search.conn_min_bytes,
    min_duration_sec: search.conn_min_duration,
    direction: search.conn_direction,
    port_group: search.conn_port_group,
    exclude_direct: search.conn_exclude_direct ? '1' : undefined,
    from: search.from, to: search.to, match: 'exact',
    sort: sortKey, order: sortOrder,
  }
  const params = {
    ...filterParams,
    sort: sortKey, order: sortOrder,
    page, page_size: pageSize,
    summary_by: dimension, rank_by: metric, trend_by: interval,
  }
  const query = useQuery({
    queryKey: ['traffic-connections', params],
    queryFn: ({ signal }) => api.trafficConnections(params, signal),
    placeholderData: keepPreviousData,
    enabled: days <= 90,
    staleTime: 25_000,
    refetchInterval: !search.to || search.to >= calendarDate() ? 60_000 : false,
  })
  const report = query.data
  const rankings = report?.summary[dimension]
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
  const nodeNames = new Map(nodes.map(n => [n.id, n.name]))

  const change = (next: TrafficFilters) => update({ conn_page: undefined, ...next })

  const uploadBig = BigInt(report?.upload_bytes ?? '0')
  const downloadBig = BigInt(report?.download_bytes ?? '0')
  const totalBig = uploadBig + downloadBig
  const uploadPct = sharePercent(uploadBig, totalBig)
  const downloadPct = totalBig > 0n ? Math.max(0, Number((100 - uploadPct).toFixed(1))) : 0
  const metricDenominator = metric === 'connections'
    ? BigInt(report?.total ?? 0)
    : metric === 'upload' ? uploadBig : metric === 'download' ? downloadBig : totalBig

  const gapLabels = (report?.history_gap_nodes ?? []).map(id => nodeNames.get(id) ?? id)
  const singleDomainHint = dimension === 'domains' && !search.conn_domain && (rankings?.length ?? 0) === 1 && (report?.total ?? 0) > 1
  const insights = report?.audit_insights

  const auditPresets: Array<{ id: string; label: string; count?: number; active: boolean; apply: () => void }> = [
    {
      id: 'large',
      label: '大流量 ≥50MiB',
      count: insights?.large_connections,
      active: search.conn_min_bytes === 52_428_800,
      apply: () => change(search.conn_min_bytes === 52_428_800 ? { conn_min_bytes: undefined } : { conn_min_bytes: 52_428_800, conn_sort: 'bytes', conn_order: 'desc' }),
    },
    {
      id: 'upload_heavy',
      label: '高上传异常',
      count: insights?.upload_heavy_connections,
      active: search.conn_direction === 'upload_heavy',
      apply: () => change(search.conn_direction === 'upload_heavy' ? { conn_direction: undefined, conn_min_bytes: undefined } : { conn_direction: 'upload_heavy', conn_min_bytes: 1_048_576, conn_sort: 'upload', conn_order: 'desc' }),
    },
    {
      id: 'sensitive',
      label: '敏感/高危端口',
      count: insights?.sensitive_port_connections,
      active: search.conn_port_group === 'sensitive',
      apply: () => change({ conn_port_group: search.conn_port_group === 'sensitive' ? undefined : 'sensitive' }),
    },
    {
      id: 'blocked',
      label: '被拦截/拒绝',
      count: insights?.blocked_connections,
      active: search.conn_outbound_type === 'block',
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
      label: '隐藏 L4 转发',
      count: search.conn_exclude_direct ? undefined : insights?.direct_connections,
      active: Boolean(search.conn_exclude_direct),
      apply: () => change({ conn_exclude_direct: search.conn_exclude_direct ? undefined : true }),
    },
  ]

  const exportDetailCsv = () => {
    if (!report) return
    const link = document.createElement('a')
    link.href = api.trafficConnectionsCsvUrl(filterParams)
    link.download = `sbctl-connections-${calendarDate()}.csv`
    link.click()
  }

  return <section id="connection-analysis" className="min-w-0 overflow-hidden rounded-lg border bg-card scroll-mt-20" aria-label="连接明细">
    <header className="flex flex-wrap items-start justify-between gap-2 border-b px-3 py-3 sm:px-4">
      <div>
        <div className="flex flex-wrap items-center gap-2">
          <h2>历史连接与流量审查</h2>
          <span className="rounded-full border bg-muted/50 px-2.5 py-0.5 text-[11px] font-medium text-muted-foreground">已结束连接记录与异常排查</span>
        </div>
        <p className="mt-1 text-xs text-muted-foreground">跨时段长连接会在结束后计入其建立时段；排行、多维透视、趋势与明细共用筛选条件。</p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="text-xs text-primary"
          onClick={() => update({ traffic_view: 'ledger' })}
        >
          查看分时真实吞吐（用量账本）<ArrowUpRight size={13} />
        </Button>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-8 gap-1.5 text-xs"
          onClick={() => setAuditPolicyOpen(true)}
        >
          <ShieldBan size={13} className="text-primary" />
          <span>审查封禁规则</span>
          {(auditPolicyQuery.data?.managed_rules_count ?? 0) > 0 && (
            <Tag color="blue" className="!m-0 !px-1.5 text-[10px] leading-4">{auditPolicyQuery.data?.managed_rules_count}</Tag>
          )}
        </Button>
      </div>
    </header>

    <div className="min-w-0 space-y-4 p-3 sm:p-4">
      <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="流量审查快捷场景">
        <span className="mr-1 inline-flex items-center gap-1 text-xs font-medium text-muted-foreground">
          <ShieldAlert size={13} className="text-primary" aria-hidden />审查快捷场景
        </span>
        {auditPresets.map(preset => (
          <Button
            key={preset.id}
            type="button"
            size="sm"
            variant={preset.active ? 'default' : 'outline'}
            aria-pressed={preset.active}
            className="h-7 px-2.5 text-xs"
            onClick={preset.apply}
          >
            <span>{preset.label}</span>
            {preset.count !== undefined && preset.count > 0 && (
              <span className={`ml-1 rounded-full px-1.5 text-[10px] tabular-nums ${preset.active ? 'bg-primary-foreground/20' : 'bg-muted text-foreground'}`}>
                {preset.count.toLocaleString()}
              </span>
            )}
          </Button>
        ))}
      </div>

      <ConnectionFilterBar
        defaultDimension={dimension}
        search={search}
        activeFilters={activeFilters}
        onChange={change}
      />

      {days > 90 ? <p className="text-sm text-muted-foreground">连接明细最多查询 90 天，请缩短日期范围。</p> : <>
        {report ? <>
          <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />

          <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4" aria-label="已结束连接汇总">
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">总流量（已结束连接）</div>
              <div className="mt-1 text-lg font-semibold tabular-nums" title={exactBytes(totalBig.toString())}>{formatBytes(totalBig.toString())}</div>
              <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-muted" aria-hidden>
                <div className="flex h-full w-full">
                  <span style={{ width: `${uploadPct}%`, background: 'var(--chart-2)' }} />
                  <span style={{ width: `${downloadPct}%`, background: 'var(--chart-1)' }} />
                </div>
              </div>
            </div>
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">上传 / 下载</div>
              <div className="mt-1 space-y-0.5 text-sm tabular-nums">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">↑ 上传</span>
                  <strong title={exactBytes(report.upload_bytes ?? '0')}>{report.upload_bytes == null ? '未记录' : formatBytes(report.upload_bytes)} <span className="text-xs font-normal text-muted-foreground">({uploadPct}%)</span></strong>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">↓ 下载</span>
                  <strong title={exactBytes(report.download_bytes ?? '0')}>{report.download_bytes == null ? '未记录' : formatBytes(report.download_bytes)} <span className="text-xs font-normal text-muted-foreground">({downloadPct}%)</span></strong>
                </div>
              </div>
            </div>
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">连接总数</div>
              <div className="mt-1 text-lg font-semibold tabular-nums">{report.total.toLocaleString()} <span className="text-xs font-normal text-muted-foreground">条 · 均值 {report.total > 0 ? formatBytes(averageBytes(totalBig, report.total)) : '—'}</span></div>
              {insights ? (
                <div className="mt-1 text-[11px] text-muted-foreground tabular-nums">
                  {insights.unique_source_ips} 来源 IP · {insights.unique_domains} 域名 · {insights.unique_destination_ips} 目标 IP
                </div>
              ) : (
                <div className="mt-1 text-xs text-muted-foreground tabular-nums">均值 {report.total > 0 ? `${formatBytes(averageBytes(totalBig, report.total))} / 条` : '—'}</div>
              )}
            </div>
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">保留周期</div>
              <div className="mt-1 text-lg font-semibold tabular-nums">{report.retention_days} <span className="text-xs font-normal text-muted-foreground">天</span></div>
              <div className="mt-1 text-xs text-muted-foreground">
                {outsideRetention ? '所选范围超出留存期，仅含留存部分' : '点击 IP / 域名 / 国家可筛选明细'}
              </div>
            </div>
          </div>

          <MultiDimAuditMatrix report={report} onFilter={change} />

          {report.history_gap && <p className="notice notice-warning text-xs sm:text-sm">
            {gapLabels.length > 0
              ? `节点 ${gapLabels.join('、')} 曾出现连接采集缺口，排行与明细仅覆盖已同步记录（不代表当前所选时段必然缺失）。`
              : '部分节点曾出现连接采集缺口，排行与明细仅覆盖已同步记录（不代表当前所选时段必然缺失）。'}
          </p>}

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border px-3 py-2.5">
            <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="快捷分析维度">
              <span className="mr-1 text-xs text-muted-foreground">常用维度</span>
              {quickDimensions.map(dim => (
                <Button
                  key={dim}
                  type="button"
                  size="sm"
                  variant={dimension === dim ? 'secondary' : 'ghost'}
                  aria-pressed={dimension === dim}
                  className="h-8 text-xs"
                  onClick={() => change({ conn_dimension: dim })}
                >
                  {dimensions[dim].label}
                </Button>
              ))}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <div className="flex items-center gap-1.5">
                <span className="text-xs text-muted-foreground">维度</span>
                <FilterSelect
                  label="历史排行维度"
                  value={dimension}
                  onChange={v => change({ conn_dimension: v as Dimension })}
                  options={Object.entries(dimensions).map(([value, d]) => ({ value, label: d.label }))}
                  triggerClassName="!h-8 !min-h-8 text-xs"
                />
              </div>
              <div className="flex items-center gap-1.5">
                <span className="text-xs text-muted-foreground">指标</span>
                <FilterSelect
                  label="历史排行指标"
                  value={metric}
                  onChange={v => change({ conn_metric: v as Metric })}
                  options={Object.entries(metrics).map(([value, label]) => ({ value, label }))}
                  triggerClassName="!h-8 !min-h-8 text-xs"
                />
              </div>
              <div className="flex items-center gap-1.5">
                <span className="text-xs text-muted-foreground">粒度</span>
                <FilterSelect
                  label="连接趋势粒度"
                  value={interval}
                  onChange={v => change({ conn_trend: v as 'hour' | 'day' })}
                  options={[{ value: 'hour', label: '每小时' }, { value: 'day', label: '每日' }]}
                  triggerClassName="!h-8 !min-h-8 text-xs"
                />
              </div>
            </div>
          </div>

          {singleDomainHint && <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/35 px-3 py-2 text-xs text-muted-foreground">
            <span>当前仅归属到 1 个域名（常见于 L4 端口转发或单一上游目标），可隐藏 L4 转发或切换按来源 IP / 入站标签查看分布。</span>
            <div className="flex flex-wrap gap-1.5">
              {!search.conn_exclude_direct && <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={() => change({ conn_exclude_direct: true })}>隐藏 L4 转发</Button>}
              <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={() => change({ conn_dimension: 'source_ips' })}>按来源 IP</Button>
              <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={() => change({ conn_dimension: 'inbounds' })}>按入站标签</Button>
            </div>
          </div>}

          <div className="grid gap-4 xl:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]">
            <div className="min-w-0 rounded-md border p-3">
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-medium">已结束连接流量分布</h3>
                <span className="text-xs text-muted-foreground">{interval === 'hour' ? '按小时' : '按日'} · {metrics[metric]}</span>
              </div>
              <ConnectionTrend report={report} metric={metric} interval={interval} />
            </div>

            <div className="min-w-0 rounded-md border p-3">
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-medium">热门{dimensions[dimension].label}</h3>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-8 text-xs"
                  disabled={!rankings?.length}
                  onClick={() => downloadTrafficCsv(connectionRankingCsv(report, dimension, metric), `sbctl-history-rank-${dimension}-${metric}.csv`)}
                >
                  导出排行前 {rankings?.length ?? 0} 项
                </Button>
              </div>
              {rankings?.length ? (
                <ol className={`divide-y ${rankings.length > 4 ? 'max-h-72 overflow-y-auto pr-1' : ''}`}>
                  {rankings.map((row, index) => {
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
                    return <li key={row.name}>
                      <button
                        type="button"
                        className="group w-full min-h-11 py-2 text-left text-sm hover:text-primary focus-visible:outline-ring"
                        onClick={() => change({ [dimensions[dimension].key]: row.name })}
                        aria-label={`筛选${dimensions[dimension].label} ${row.name}`}
                      >
                        <div className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2.5">
                          <span className="w-5 text-xs text-muted-foreground tabular-nums">{String(index + 1).padStart(2, '0')}</span>
                          <span className="min-w-0">
                            <span title={displayName} className={isIpDim ? 'block break-all font-mono text-xs' : 'inline-flex max-w-full items-center gap-1.5 font-medium'}>
                              <span className="truncate">{displayName}</span>
                              {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4 shrink-0">{svc.name}</Tag>}
                            </span>
                            {row.geo ? (
                              <span className="block truncate"><GeoHint label={dimension === 'source_ips' ? '来源 IP' : '目标 IP'} geo={row.geo} compact /></span>
                            ) : isIpDim ? (
                              <span className="mt-0.5 block"><IPGeoBadge ip={row.name} /></span>
                            ) : null}
                          </span>
                          <span className="text-right tabular-nums">
                            <span className="font-medium">{metric === 'connections' ? `${row.connections.toLocaleString()} 条` : formatBytes(String(rowVal))}</span>
                            <span className="ml-1.5 text-xs text-muted-foreground">{pct}%</span>
                          </span>
                        </div>
                        <div className="ml-7 mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
                          <div className="h-full rounded-full bg-primary/70 transition-all" style={{ width: `${pct}%` }} />
                        </div>
                        <div className="ml-7 mt-1 flex flex-wrap items-center gap-x-3 text-[11px] text-muted-foreground tabular-nums">
                          <span title={exactBytes(row.upload_bytes)}>↑ {formatBytes(row.upload_bytes)}</span>
                          <span title={exactBytes(row.download_bytes)}>↓ {formatBytes(row.download_bytes)}</span>
                          <span>合计 {formatBytes(totalBytes(row))}</span>
                          <span>{row.connections.toLocaleString()} 条连接</span>
                        </div>
                      </button>
                    </li>
                  })}
                </ol>
              ) : <p className="py-6 text-center text-sm text-muted-foreground">{rankings ? '此维度暂无已归属记录。' : '主控未返回此维度。'}</p>}

              {dimension === 'source_ips' && <div className="mt-2 space-y-1 border-t pt-2 text-xs text-muted-foreground">
                <p>同一来源 IP 的临时端口合并；NAT / 共享出口下 IP 不代表个人身份。占比以当前筛选全量指标为分母。</p>
                {sourceCoverage && sourceCoverage.connections > 0 && <p>未记录有效来源：{sourceCoverage.connections.toLocaleString()} 条 · ↑ {formatBytes(sourceCoverage.upload_bytes)} · ↓ {formatBytes(sourceCoverage.download_bytes)}，未计入排行。</p>}
              </div>}
            </div>
          </div>

          {report.ip_geolocation && <p className="text-xs text-muted-foreground">归属为离线库估计，不代表实际位置。全球城市 {geoLoadLabel[report.ip_geolocation.world]}{report.ip_geolocation.asn ? ` · ASN ${geoLoadLabel[report.ip_geolocation.asn]}` : ''} · 国内 IPv4 {geoLoadLabel[report.ip_geolocation.china_ipv4]} · 国内 IPv6 {geoLoadLabel[report.ip_geolocation.china_ipv6]}</p>}

          <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
            <h3 className="text-sm font-medium">连接明细</h3>
            <div className="flex flex-wrap items-center gap-2">
              <ConnectionColumnSettings prefs={columnPrefs} onChange={setColumnPrefs} />
              <Button type="button" size="sm" variant="outline" disabled={!report.items.length} onClick={exportDetailCsv}>
                <Download size={13} />导出明细 CSV
              </Button>
              <FilterSelect label="连接明细排序" value={params.sort} onChange={v => change({ conn_sort: v as TrafficFilters['conn_sort'] })} options={sortOptions} />
              <Button variant="outline" onClick={() => change({ conn_order: params.order === 'asc' ? 'desc' : 'asc' })}>{params.order === 'asc' ? '升序' : '降序'}</Button>
            </div>
          </div>

          <div className="min-w-0 overflow-x-auto">
            <table className="w-full text-left text-xs sm:text-sm">
              <thead className="bg-muted/60">
                <tr className="border-b text-muted-foreground">
                  {visibleColumns.map(col => col.sortKey ? (
                    <SortableTh
                      key={col.id}
                      column={col.sortKey}
                      label={col.label}
                      align={col.align}
                      sort={{ key: params.sort, dir: params.order }}
                      onSort={key => change({ conn_sort: key, conn_order: params.sort === key ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                      className="whitespace-nowrap px-2 py-2"
                    />
                  ) : (
                    <th
                      key={col.id}
                      className={`whitespace-nowrap px-2 py-2 ${col.align === 'right' ? 'text-right' : ''}`}
                      scope="col"
                    >
                      {col.label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>{report.items.map(row => <ConnectionRow key={`${row.node_id}/${row.connection_id}`} row={row} nodeNames={nodeNames} columns={visibleColumns} onFilter={change} />)}</tbody>
            </table>
          </div>
          {!report.items.length && <p className="py-4 text-center text-sm text-muted-foreground">当前页没有已同步连接。</p>}
          {(report.total > pageSize || page > 1) && <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
            <span className="tabular-nums text-muted-foreground">第 {page} 页 · 共 {report.total.toLocaleString()} 条</span>
            <div className="flex gap-2">
              <Button variant="outline" disabled={page <= 1} onClick={() => update({ conn_page: page === 2 ? undefined : page - 1 })}>上一页</Button>
              <Button variant="outline" disabled={page * pageSize >= report.total} onClick={() => update({ conn_page: page + 1 })}>下一页</Button>
            </div>
          </div>}
        </> : <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />}
      </>}
    </div>
    <TrafficAuditPolicyModal open={auditPolicyOpen} onClose={() => setAuditPolicyOpen(false)} />
  </section>
}
