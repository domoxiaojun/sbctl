import { lazy, Suspense, useState, type FormEvent } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ArrowUpRight, Filter } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { exactBytes, formatBytes, formatTime, totalBytes, usageChartScale } from '@/lib/format'
import { calendarDate, connectionRankingCsv, downloadTrafficCsv, type TrafficFilters } from '@/lib/traffic'
import {
  averageBytes, bucketTime, dimensions, filterDimensions, formatDuration, metrics, metricValue,
  quickDimensions, sharePercent, type Dimension, type Metric, type FilterDimension,
} from '@/lib/connection-analysis'
import { DataState, FilterSelect, StaleErrorBanner } from './common'
import { SortableTh, SortButton } from './sortable-header'
import type { ConnectionBarPoint } from './analysis-chart'

const ConnectionBarChart = lazy(() => import('./analysis-chart').then(m => ({ default: m.ConnectionBarChart })))
const pageSize = 20
const sortOptions = [{ value: 'started_at', label: '建立时间' }, { value: 'bytes', label: '总流量' }, { value: 'upload', label: '上传' }, { value: 'download', label: '下载' }]
const domainSources: Record<string, string> = { requested: '请求域名', routed: '路由域名', metadata: '连接元数据' }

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

const geoSourceLabel = { ipip: 'IPIP', maxmind: 'MaxMind' } as const
const geoLoadLabel = {
  ready: '正常', not_configured: '未配置', unavailable: '无法读取', unsupported: '版本或地址族不符',
} as const
function GeoHint({ label, geo, compact = false }: { label: string; geo: Schema['IPGeolocation']; compact?: boolean }) {
  const location = [...new Set([geo.country, geo.subdivision, geo.city].filter(Boolean))].join(' · ')
  if (compact) return <span className="text-[11px] text-muted-foreground">{location}</span>
  const source = [geoSourceLabel[geo.source], geo.database_date, geo.accuracy_radius_km && `参考半径 ${geo.accuracy_radius_km} km`].filter(Boolean).join(' · ')
  return <span className="text-xs text-muted-foreground"><span className="text-foreground">{label}归属</span> {location}
    <span className="ml-1 inline-block text-[11px]">（{source}）</span>
  </span>
}

function DrillButton({ label, value, mono = false, onClick }: { label: string; value: string; mono?: boolean; onClick: () => void }) {
  return <button
    type="button"
    onClick={onClick}
    title={`点击按${label}「${value}」筛选`}
    className={`max-w-full text-left hover:text-primary hover:underline focus-visible:outline-ring ${mono ? 'break-all font-mono text-xs' : 'break-words'}`}
  >
    {value}
  </button>
}

function ConnectionRow({ row, nodeNames, onFilter }: { row: Schema['TrafficConnection']; nodeNames: Map<string, string>; onFilter: (patch: TrafficFilters) => void }) {
  const duration = formatDuration(row.started_at, row.closed_at)
  const nodeName = nodeNames.get(row.node_id) ?? row.node_id
  const targetMeta = [
    row.domain_source ? (domainSources[row.domain_source] ?? row.domain_source) : '',
    row.destination_ip ? `IP ${row.destination_ip}` : '',
    row.destination_port ? `:${row.destination_port}` : '',
  ].filter(Boolean).join(' · ')
  const outboundMeta = [row.outbound_type, row.rule].filter(Boolean).join(' · ')

  return <tr className="border-b align-top hover:bg-muted/25 last:border-0">
    <td className="hidden whitespace-nowrap px-3 py-2.5 lg:table-cell">
      <div className="tabular-nums">{formatTime(row.started_at, true)}</div>
      <small className="block text-muted-foreground tabular-nums">
        {duration ? `持续 ${duration}` : row.closed_at ? `结束 ${formatTime(row.closed_at, true)}` : '未记录结束时间'}
      </small>
    </td>
    <td className="hidden min-w-0 max-w-44 px-3 py-2.5 md:table-cell">
      {row.source_ip ? (
        <DrillButton label="来源 IP" value={row.source_ip} mono onClick={() => onFilter({ conn_source_ip: row.source_ip })} />
      ) : (
        <span className="text-xs text-muted-foreground">未记录</span>
      )}
      {row.source_geo && <div className="mt-0.5"><GeoHint label="来源 IP" geo={row.source_geo} compact /></div>}
    </td>
    <td className="hidden break-words px-3 py-2.5 lg:table-cell">
      {row.inbound ? (
        <strong><DrillButton label="入站标签" value={row.inbound} onClick={() => onFilter({ conn_inbound: row.inbound })} /></strong>
      ) : <strong className="text-muted-foreground">未记录</strong>}
      <small className="block text-muted-foreground">
        <DrillButton label="节点" value={nodeName} onClick={() => onFilter({ node: row.node_id })} />
        {row.inbound_type && ` · ${row.inbound_type}`}
        {row.network && ` · ${row.network}`}
      </small>
    </td>
    <td className="min-w-0 break-words px-2 py-2.5 sm:px-3">
      <div className="font-medium">
        {row.domain ? (
          <DrillButton label="域名" value={row.domain} onClick={() => onFilter({ conn_domain: row.domain })} />
        ) : row.destination_ip ? (
          <DrillButton label="目标 IP" value={row.destination_ip} mono onClick={() => onFilter({ conn_ip: row.destination_ip })} />
        ) : (
          <span className="text-muted-foreground">未记录目标</span>
        )}
      </div>
      {targetMeta && <small className="block break-all text-muted-foreground">{targetMeta}</small>}
      {row.destination_geo && <p className="text-xs"><GeoHint label="目标 IP" geo={row.destination_geo} /></p>}
      <small className="mt-0.5 block text-muted-foreground lg:hidden">
        {nodeName}{row.inbound ? ` · ${row.inbound}` : ''}{duration ? ` · ${duration}` : ''} · {formatTime(row.started_at, true)}
      </small>
      {row.source_ip && <small className="block font-mono text-[11px] text-muted-foreground md:hidden">
        来源 {row.source_ip}{row.source_geo && <> · <GeoHint label="来源 IP" geo={row.source_geo} compact /></>}
      </small>}
      <details className="mt-0.5"><summary className="min-h-8 cursor-pointer py-1 text-xs text-primary">连接地址</summary>
        <p className="break-all text-xs">
          原始请求 {row.requested_destination || '未记录'}<br />
          路由目标 {row.destination || '未记录'}<br />
          目标 IP {row.destination_ip || '未记录'}<br />
          来源 IP {row.source_ip || '未记录'}<br />
          原始来源地址 {row.source || '未记录'}<br />
          路由规则 {row.rule || '未记录'}
        </p>
        {row.source_geo && <p className="mt-1 text-xs"><GeoHint label="来源 IP" geo={row.source_geo} /></p>}
        <p className="mt-1 break-all text-xs text-muted-foreground lg:hidden">
          {row.inbound_type || '未记录协议'}{row.network ? ` · ${row.network}` : ''}<br />
          出站 {row.outbound || '未记录'}{outboundMeta ? ` · ${outboundMeta}` : ''}<br />
          {row.chain.length > 1 && <>{row.chain.join(' → ')}<br /></>}
          {row.closed_at ? `已结束 ${formatTime(row.closed_at, true)}` : '结束时间未记录'}
        </p>
      </details>
    </td>
    <td className="hidden break-words px-3 py-2.5 lg:table-cell">
      {row.outbound ? (
        <strong><DrillButton label="出站标签" value={row.outbound} onClick={() => onFilter({ outbound: row.outbound })} /></strong>
      ) : <strong className="text-muted-foreground">未记录</strong>}
      {outboundMeta && <small className="block text-muted-foreground">{outboundMeta}</small>}
      {row.chain.length > 1 && <small className="block text-muted-foreground">{row.chain.join(' → ')}</small>}
    </td>
    <td className="whitespace-nowrap px-2 py-2.5 text-right tabular-nums sm:px-3">
      <div title={exactBytes(row.upload_bytes)}><span aria-label="上传" className="text-muted-foreground">↑</span> {formatBytes(row.upload_bytes)}</div>
      <div title={exactBytes(row.download_bytes)}><span aria-label="下载" className="text-muted-foreground">↓</span> {formatBytes(row.download_bytes)}</div>
    </td>
  </tr>
}

function ConnectionFilterBar({
  defaultDimension,
  search,
  activeFilters,
  onChange,
}: {
  defaultDimension: FilterDimension
  search: TrafficFilters
  activeFilters: (typeof filterDimensions)[FilterDimension][]
  onChange: (next: TrafficFilters) => void
}) {
  const [addDimension, setAddDimension] = useState<FilterDimension>(defaultDimension)
  const [input, setInput] = useState('')
  const [inputError, setInputError] = useState('')

  const add = (event: FormEvent) => {
    event.preventDefault()
    const value = input.trim()
    if (!value) return
    if (addDimension === 'destination_ports' && (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65535)) {
      setInputError('请输入 1 至 65535 的端口。')
      return
    }
    onChange({ [filterDimensions[addDimension].key]: value })
    setInput('')
    setInputError('')
  }

  return (
    <div className="space-y-2 rounded-md border bg-muted/20 p-2.5 sm:p-3">
      <form onSubmit={add} className="flex flex-wrap items-center gap-2">
        <Filter size={14} className="hidden text-muted-foreground sm:block" aria-hidden />
        <FilterSelect
          label="连接筛选维度"
          value={addDimension}
          onChange={v => { setAddDimension(v as FilterDimension); setInputError('') }}
          options={Object.entries(filterDimensions).map(([value, d]) => ({ value, label: d.label }))}
        />
        <Input
          className="h-10 min-w-0 basis-36 grow sm:max-w-72"
          aria-label="精确筛选值"
          placeholder={`输入${filterDimensions[addDimension].label}精确值`}
          value={input}
          maxLength={512}
          onChange={e => setInput(e.target.value)}
        />
        <Button type="submit" variant="outline" disabled={!input.trim()}>添加条件</Button>
      </form>
      {inputError && <p role="alert" className="text-sm text-destructive">{inputError}</p>}
      {activeFilters.length > 0 && <div className="flex flex-wrap items-center gap-1.5 pt-1" aria-label="当前连接条件">
        {activeFilters.map(d => (
          <Button
            variant="secondary"
            className="h-8 max-w-full text-xs"
            size="sm"
            key={d.key}
            onClick={() => onChange({ [d.key]: undefined })}
            aria-label={`移除${d.label}条件`}
          >
            <span className="truncate">{d.label}：{search[d.key]}</span> ×
          </Button>
        ))}
        <Button size="sm" variant="ghost" className="h-8 text-xs" onClick={() => onChange(Object.fromEntries(activeFilters.map(d => [d.key, undefined])))}>
          清除连接条件
        </Button>
      </div>}
    </div>
  )
}

export function TrafficConnections({ search, update, nodes = [] }: Props) {
  const dimension: Dimension = search.conn_dimension ?? 'source_ips'
  const metric = search.conn_metric ?? 'bytes', page = search.conn_page ?? 1
  const days = search.from && search.to ? (Date.parse(search.to) - Date.parse(search.from)) / 86_400_000 + 1 : 1
  const interval = search.conn_trend ?? (days <= 3 ? 'hour' : 'day')
  const activeFilters = Object.values(filterDimensions).filter(d => search[d.key])
  const params = {
    ...Object.fromEntries(activeFilters.map(d => [d.field, search[d.key]])),
    from: search.from, to: search.to, page, page_size: pageSize, match: 'exact',
    summary_by: dimension, rank_by: metric, trend_by: interval,
    sort: search.conn_sort ?? 'started_at', order: search.conn_order ?? 'desc',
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
  const outsideRetention = cutoff !== undefined && search.from && Date.parse(search.from + 'T00:00:00+08:00') < cutoff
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

  return <section id="connection-analysis" className="min-w-0 overflow-hidden rounded-lg border bg-card scroll-mt-20" aria-label="连接明细">
    <header className="flex flex-wrap items-start justify-between gap-2 border-b px-3 py-3 sm:px-4">
      <div>
        <div className="flex flex-wrap items-center gap-2">
          <h2>历史连接分析</h2>
          <span className="rounded-full border bg-muted/50 px-2.5 py-0.5 text-[11px] font-medium text-muted-foreground">已结束连接 · 按建立时间归属</span>
        </div>
        <p className="mt-1 text-xs text-muted-foreground">跨时段长连接会在结束后计入其建立时段；排行、趋势与明细共用筛选条件。</p>
      </div>
      <Button
        type="button"
        size="sm"
        variant="ghost"
        className="text-xs text-primary"
        onClick={() => update({ traffic_view: 'ledger' })}
      >
        查看分时真实吞吐（用量账本）<ArrowUpRight size={13} />
      </Button>
    </header>

    <div className="min-w-0 space-y-4 p-3 sm:p-4">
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
              <div className="text-xs text-muted-foreground">已记录连接</div>
              <div className="mt-1 text-lg font-semibold tabular-nums">{report.total.toLocaleString()} <span className="text-xs font-normal text-muted-foreground">条</span></div>
              <div className="mt-1 text-xs text-muted-foreground tabular-nums">
                均值 {report.total > 0 ? `${formatBytes(averageBytes(totalBig, report.total))} / 条` : '—'}
              </div>
            </div>
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">留存窗口</div>
              <div className="mt-1 text-lg font-semibold tabular-nums">{report.retention_days} <span className="text-xs font-normal text-muted-foreground">天</span></div>
              <div className="mt-1 text-xs text-muted-foreground">
                {outsideRetention ? '所选范围超出留存期，仅含留存部分' : '点击明细任意字段可一键下钻筛选'}
              </div>
            </div>
          </div>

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
            <span>当前仅归属到 1 个域名（常见于端口转发或单一上游目标），可切换按来源 IP 或入站标签查看分布。</span>
            <div className="flex gap-1.5">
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
                    const displayName = dimension === 'nodes' ? (nodeNames.get(row.name) ?? row.name) : row.name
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
                            <span title={displayName} className={dimension === 'source_ips' || dimension === 'destination_ips' ? 'block break-all font-mono text-xs' : 'block truncate font-medium'}>
                              {displayName}
                            </span>
                            {row.geo && <span className="block truncate"><GeoHint label={dimension === 'source_ips' ? '来源 IP' : '目标 IP'} geo={row.geo} compact /></span>}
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

          {report.ip_geolocation && <p className="text-xs text-muted-foreground">归属为离线库估计，不代表实际位置。全球双栈 {geoLoadLabel[report.ip_geolocation.world]} · 国内 IPv4 {geoLoadLabel[report.ip_geolocation.china_ipv4]} · 国内 IPv6 {geoLoadLabel[report.ip_geolocation.china_ipv6]}</p>}

          <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
            <h3 className="text-sm font-medium">连接明细</h3>
            <div className="flex flex-wrap items-center gap-2">
              <FilterSelect label="连接明细排序" value={params.sort} onChange={v => change({ conn_sort: v as TrafficFilters['conn_sort'] })} options={sortOptions} />
              <Button variant="outline" onClick={() => change({ conn_order: params.order === 'asc' ? 'desc' : 'asc' })}>{params.order === 'asc' ? '升序' : '降序'}</Button>
            </div>
          </div>

          <div className="min-w-0 overflow-x-auto">
            <table className="w-full text-left text-xs sm:text-sm">
              <thead className="bg-muted/60">
                <tr className="border-b text-muted-foreground">
                  <SortableTh
                    column="started_at"
                    label="时间 / 时长"
                    sort={{ key: params.sort, dir: params.order }}
                    onSort={col => change({ conn_sort: col, conn_order: params.sort === col ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                    className="hidden px-3 py-2 lg:table-cell"
                  />
                  <th className="hidden px-3 py-2 md:table-cell" scope="col">来源 IP</th>
                  <th className="hidden px-3 py-2 lg:table-cell" scope="col">节点 / 入站</th>
                  <th className="px-2 py-2 sm:px-3" scope="col">目标</th>
                  <th className="hidden px-3 py-2 lg:table-cell" scope="col">出站 / 规则</th>
                  <th
                    className="px-2 py-2 text-right sm:px-3"
                    scope="col"
                    aria-sort={['bytes', 'upload', 'download'].includes(params.sort) ? (params.order === 'asc' ? 'ascending' : 'descending') : 'none'}
                  >
                    <div className="inline-flex items-center justify-end gap-2">
                      <SortButton
                        label="流量"
                        active={params.sort === 'bytes'}
                        dir={params.order}
                        align="right"
                        onClick={() => change({ conn_sort: 'bytes', conn_order: params.sort === 'bytes' ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                      />
                      <span className="hidden items-center gap-1 border-l pl-2 text-[11px] font-normal xl:inline-flex">
                        <button
                          type="button"
                          onClick={() => change({ conn_sort: 'upload', conn_order: params.sort === 'upload' ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                          className={`rounded px-1.5 py-0.5 transition-colors hover:text-foreground ${params.sort === 'upload' ? 'bg-primary/10 font-medium text-primary' : 'text-muted-foreground'}`}
                        >
                          上传{params.sort === 'upload' ? (params.order === 'asc' ? ' ↑' : ' ↓') : ''}
                        </button>
                        <button
                          type="button"
                          onClick={() => change({ conn_sort: 'download', conn_order: params.sort === 'download' ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                          className={`rounded px-1.5 py-0.5 transition-colors hover:text-foreground ${params.sort === 'download' ? 'bg-primary/10 font-medium text-primary' : 'text-muted-foreground'}`}
                        >
                          下载{params.sort === 'download' ? (params.order === 'asc' ? ' ↑' : ' ↓') : ''}
                        </button>
                      </span>
                    </div>
                  </th>
                </tr>
              </thead>
              <tbody>{report.items.map(row => <ConnectionRow key={`${row.node_id}/${row.connection_id}`} row={row} nodeNames={nodeNames} onFilter={change} />)}</tbody>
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
  </section>
}
