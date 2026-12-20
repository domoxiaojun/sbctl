import { lazy, Suspense, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { exactBytes, formatBytes, formatTime, totalBytes, usageChartScale } from '@/lib/format'
import { calendarDate, connectionRankingCsv, downloadTrafficCsv, type TrafficFilters } from '@/lib/traffic'
import { bucketTime, dimensions, filterDimensions, metrics, metricValue, type Dimension, type Metric, type FilterDimension } from '@/lib/connection-analysis'
import { DataState, FilterSelect, StaleErrorBanner } from './common'
const AnalysisChart = lazy(() => import('./analysis-chart'))
const pageSize = 20
const sortOptions = [{ value: 'started_at', label: '建立时间' }, { value: 'bytes', label: '总流量' }, { value: 'upload', label: '上传' }, { value: 'download', label: '下载' }]
const domainSources: Record<string, string> = { requested: '请求域名', routed: '路由域名', metadata: '连接元数据' }
type Props = { search: TrafficFilters; update: (next: TrafficFilters) => void }

function ConnectionTrend({ report, metric, interval }: { report: Schema['TrafficConnectionReport']; metric: Metric; interval: 'hour' | 'day' }) {
  if (!report.trend) return <p className="text-sm text-muted-foreground">未取得分时连接记录。</p>
  const rows = new Map(report.trend.map(p => [Date.parse(p.timestamp), p]))
  const scale = usageChartScale(report.trend)
  const start = bucketTime(Date.parse(report.from), interval), end = Date.parse(report.to)
  const duration = interval === 'hour' ? 3_600_000 : 86_400_000
  const points = []
  for (let t = start; t < end; t += duration) {
    const item = rows.get(t), value = item ? metricValue(item, metric) : null
    points.push({ stamp: new Date(t).toISOString(), first: value === null ? null : metric === 'connections' ? Number(value) : scale.value(String(value)), detail: value === null ? '无已同步记录' : metric === 'connections' ? `${value} 条连接` : formatBytes(String(value)) })
  }
  return <Suspense><AnalysisChart title="已记录连接随时间变化" points={points} first={metrics[metric]} format={n => metric === 'connections' ? String(n) : `${Number(n.toFixed(1))} ${scale.unit}`} /></Suspense>
}

const geoSourceLabel = { ipip: 'IPIP', maxmind: 'MaxMind' } as const
const geoLoadLabel = {
  ready: '正常', not_configured: '未配置', unavailable: '无法读取', unsupported: '版本或地址族不符',
} as const
function GeoHint({ label, geo }: { label: string; geo: Schema['IPGeolocation'] }) {
  const location = [...new Set([geo.country, geo.subdivision, geo.city].filter(Boolean))].join(' · ')
  const source = [geoSourceLabel[geo.source], geo.database_date, geo.accuracy_radius_km && `参考半径 ${geo.accuracy_radius_km} km`].filter(Boolean).join(' · ')
  return <span className="text-xs text-muted-foreground"><span className="text-foreground">{label}归属</span> {location}
    <span className="ml-1 inline-block text-[11px]">（{source}）</span>
  </span>
}

function ConnectionRow({ row }: { row: Schema['TrafficConnection'] }) {
  return <tr className="border-b align-top last:border-0">
    <td className="hidden whitespace-nowrap px-3 py-2.5 lg:table-cell">{formatTime(row.started_at, true)}
      <small className="block text-muted-foreground">{row.closed_at ? `已结束 ${formatTime(row.closed_at, true)}` : '结束时间未知'}</small>
    </td>
    <td className="hidden break-words px-3 py-2.5 lg:table-cell"><strong>{row.inbound || '未知'}</strong>
      <small className="block text-muted-foreground">{row.node_id} · {row.inbound_type || '未知协议'} · {row.network || '未知传输'}</small>
    </td>
    <td className="min-w-0 break-words px-2 py-2.5 sm:px-3">
      <strong>{row.domain || '域名未知'}</strong>
      <small className="block break-all text-muted-foreground">{row.domain_source && `${domainSources[row.domain_source] ?? row.domain_source} · `}目标 IP {row.destination_ip || '未知'} · 端口 {row.destination_port || '未知'}</small>
      {row.destination_geo && <p className="text-xs"><GeoHint label="目标 IP" geo={row.destination_geo} /></p>}
      <small className="block text-muted-foreground lg:hidden">{row.node_id} · {row.inbound || '未知入站'} · {formatTime(row.started_at, true)}</small>
      <details className="mt-0.5"><summary className="min-h-8 cursor-pointer py-1.5 text-xs text-primary">连接地址</summary>
        <p className="break-all text-xs">原始请求 {row.requested_destination || '未知'}<br />路由目标 {row.destination || '未知'}<br />来源 IP {row.source_ip || '未知'}<br />原始来源地址 {row.source || '未知'}</p>
        {row.source_geo && <p className="mt-1 text-xs"><GeoHint label="来源 IP" geo={row.source_geo} /></p>}
        <p className="mt-1 break-all text-xs text-muted-foreground lg:hidden">
          {row.inbound_type || '未知协议'} · {row.network || '未知传输'}<br />
          出站 {row.outbound || '未知'} · {row.outbound_type || '未知协议'} · {row.rule || '规则未知'}<br />
          {row.chain.length > 1 && <>{row.chain.join(' → ')}<br /></>}
          {row.closed_at ? `已结束 ${formatTime(row.closed_at, true)}` : '结束时间未知'}
        </p>
      </details>
    </td>
    <td className="hidden break-words px-3 py-2.5 lg:table-cell"><strong>{row.outbound || '未知出站'}</strong>
      <small className="block text-muted-foreground">{row.outbound_type || '未知协议'} · {row.rule || '规则未知'}</small>
      {row.chain.length > 1 && <small>{row.chain.join(' → ')}</small>}
    </td>
    <td className="whitespace-nowrap px-2 py-2.5 tabular-nums sm:px-3"><span aria-label="上传">↑</span> {formatBytes(row.upload_bytes)}<br /><span aria-label="下载">↓</span> {formatBytes(row.download_bytes)}</td>
  </tr>
}

export function TrafficConnections({ search, update }: Props) {
  const [addDimension, setAddDimension] = useState<FilterDimension>(search.conn_dimension === 'source_ips' ? 'source_ips' : 'domains')
  const [input, setInput] = useState('')
  const [inputError, setInputError] = useState('')
  const dimension = search.conn_dimension ?? 'domains', metric = search.conn_metric ?? 'bytes', page = search.conn_page ?? 1
  const days = search.from && search.to ? (Date.parse(search.to) - Date.parse(search.from)) / 86_400_000 + 1 : 1
  const interval = search.conn_trend ?? (days <= 3 ? 'hour' : 'day')
  const activeFilters = Object.values(filterDimensions).filter(d => search[d.key])
  const params = { ...Object.fromEntries(activeFilters.map(d => [d.field, search[d.key]])), from: search.from, to: search.to, page, page_size: pageSize, match: 'exact', summary_by: dimension, rank_by: metric, trend_by: interval, sort: search.conn_sort ?? 'started_at', order: search.conn_order ?? 'desc' }
  const query = useQuery({ queryKey: ['traffic-connections', params], queryFn: ({ signal }) => api.trafficConnections(params, signal), enabled: days <= 90, staleTime: 25_000, refetchInterval: !search.to || search.to >= calendarDate() ? 60_000 : false })
  const report = query.data
  const rankings = report?.summary[dimension]
  const sourceCoverage = report?.source_ip_unattributed
  const cutoff = report ? Date.parse(report.as_of) - report.retention_days * 86_400_000 : undefined
  const outsideRetention = cutoff !== undefined && search.from && Date.parse(search.from + 'T00:00:00+08:00') < cutoff
  const change = (next: TrafficFilters) => update({ conn_page: undefined, ...next })
  const add = (event: FormEvent) => {
    event.preventDefault()
    const value = input.trim()
    if (!value) return
    if (addDimension === 'destination_ports' && (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65535)) { setInputError('请输入 1 至 65535 的端口。'); return }
    change({ [filterDimensions[addDimension].key]: value }); setInput(''); setInputError('')
  }
  return <section id="connection-analysis" className="min-w-0 overflow-hidden rounded-lg border bg-card scroll-mt-20" aria-label="连接明细">
    <header className="border-b px-3 py-3 sm:px-4"><h2>历史连接分析</h2><p className="mt-1 text-xs text-muted-foreground">用量按连接建立时间归属；排行、趋势和明细共用条件。</p></header>
    <div className="min-w-0 space-y-3 p-3 sm:p-4">
      <form onSubmit={add} className="flex flex-wrap items-center gap-2"><FilterSelect label="连接筛选维度" value={addDimension} onChange={v => { setAddDimension(v as FilterDimension); setInputError('') }} options={Object.entries(filterDimensions).map(([value, d]) => ({ value, label: d.label }))} /><Input className="min-h-10 min-w-0 basis-36 grow sm:max-w-72" aria-label="精确筛选值" placeholder="输入精确值" value={input} maxLength={512} onChange={e => setInput(e.target.value)} /><Button type="submit" className="min-h-10" variant="outline" disabled={!input.trim()}>添加条件</Button></form>
      {inputError && <p role="alert" className="text-sm text-destructive">{inputError}</p>}
      {activeFilters.length > 0 && <div className="flex flex-wrap items-center gap-2" aria-label="当前连接条件">{activeFilters.map(d => <Button variant="outline" className="max-w-full" size="sm" key={d.key} onClick={() => change({ [d.key]: undefined })} aria-label={`移除${d.label}条件`}><span className="truncate">{d.label} · {search[d.key]}</span> ×</Button>)}<Button size="sm" variant="ghost" onClick={() => change(Object.fromEntries(activeFilters.map(d => [d.key, undefined])))}>清除连接条件</Button></div>}
      {days > 90 ? <p className="text-sm text-muted-foreground">连接明细最多查询 90 天，请缩短日期范围。</p> : <>
        <div className="flex flex-wrap gap-2"><FilterSelect label="历史排行维度" value={dimension} onChange={v => change({ conn_dimension: v as Dimension })} options={Object.entries(dimensions).map(([value, d]) => ({ value, label: d.label }))} /><FilterSelect label="历史排行指标" value={metric} onChange={v => change({ conn_metric: v as Metric })} options={Object.entries(metrics).map(([value, label]) => ({ value, label }))} /><FilterSelect label="连接趋势粒度" value={interval} onChange={v => change({ conn_trend: v as 'hour' | 'day' })} options={[{ value: 'hour', label: '每小时' }, { value: 'day', label: '每日' }]} /></div>
        {report ? <>
          <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />
          <div className="rounded-md border bg-muted/35 px-3 py-2.5">
            <p className="text-sm tabular-nums">已记录 <strong>{report.total.toLocaleString()} 条</strong> · 上传 {report.upload_bytes == null ? '未知' : formatBytes(report.upload_bytes)} · 下载 {report.download_bytes == null ? '未知' : formatBytes(report.download_bytes)}</p>
            <p className="mt-1 text-xs text-muted-foreground">明细保留 {report.retention_days} 天。{outsideRetention && '所选时段包含已超过保留期的日期，结果仅覆盖留存部分。'}</p>
          </div>
          {report.history_gap && <p className="notice notice-warning">这些节点曾有连接历史缺口，排行仅覆盖已同步记录。</p>}
          <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.25fr)]"><div className="min-w-0"><div className="mb-2 flex flex-wrap items-center justify-between gap-2"><h3 className="text-sm font-medium">热门{dimensions[dimension].label}</h3><Button size="sm" variant="ghost" disabled={!rankings?.length} onClick={() => downloadTrafficCsv(connectionRankingCsv(report, dimension, metric), `sbctl-history-rank-${dimension}-${metric}.csv`)}>导出排行前 {rankings?.length ?? 0} 项</Button></div>
            {rankings?.length ? <ol className="max-h-64 overflow-y-auto divide-y">{rankings.map((row, index) => <li key={row.name}><button type="button" className="group grid w-full min-h-11 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 py-2 text-left text-sm hover:text-primary focus-visible:outline-ring" onClick={() => change({ [dimensions[dimension].key]: row.name })} aria-label={`筛选${dimensions[dimension].label} ${row.name}`}>
              <span className="tabular-nums text-xs text-muted-foreground">{String(index + 1).padStart(2, '0')}</span>
              <span title={row.name} className={dimension === 'source_ips' ? 'min-w-0 break-all font-mono text-xs' : 'min-w-0 truncate'}>{row.name}</span>
              <span className="text-right tabular-nums font-medium">{metric === 'connections' ? `${row.connections} 条` : formatBytes(String(metricValue(row, metric)))}</span>
              {dimension === 'source_ips' && <span className="col-start-2 col-span-2 mt-1 flex flex-wrap items-center gap-x-3 text-[11px] text-muted-foreground tabular-nums"><span title={exactBytes(row.upload_bytes)}>↑ {formatBytes(row.upload_bytes)}</span><span title={exactBytes(row.download_bytes)}>↓ {formatBytes(row.download_bytes)}</span><span>合计 {formatBytes(totalBytes(row))}</span><span>{row.connections.toLocaleString()} 条连接</span></span>}
            </button></li>)}</ol> : <p className="text-sm text-muted-foreground">{rankings ? '此维度暂无已归属记录。' : '主控未返回此维度。'}</p>}
            {dimension === 'source_ips' && <div className="mt-2 space-y-1 text-xs text-muted-foreground">
              <p>同一来源 IP 的临时端口合并；共享出口、代理和 NAT 下，IP 不代表个人。连接用量不与入口账本相加。</p>
              {sourceCoverage && sourceCoverage.connections > 0 && <p>未记录有效来源：{sourceCoverage.connections.toLocaleString()} 条 · ↑ {formatBytes(sourceCoverage.upload_bytes)} · ↓ {formatBytes(sourceCoverage.download_bytes)}，未计入排行。</p>}
            </div>}
          </div><div className="min-w-0"><h3 className="text-sm font-medium">已记录连接趋势</h3><ConnectionTrend report={report} metric={metric} interval={interval} /><p className="text-xs text-muted-foreground">空白时段没有匹配的已同步连接。</p></div></div>
          {report.ip_geolocation && <p className="text-xs text-muted-foreground">归属为离线库估计，不代表实际位置。全球双栈 {geoLoadLabel[report.ip_geolocation.world]} · 国内 IPv4 {geoLoadLabel[report.ip_geolocation.china_ipv4]} · 国内 IPv6 {geoLoadLabel[report.ip_geolocation.china_ipv6]}</p>}
          <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3"><h3 className="text-sm font-medium">连接明细</h3><div className="flex flex-wrap gap-2"><FilterSelect label="连接明细排序" value={params.sort} onChange={v => change({ conn_sort: v as TrafficFilters['conn_sort'] })} options={sortOptions} /><Button size="sm" variant="outline" onClick={() => change({ conn_order: params.order === 'asc' ? 'desc' : 'asc' })}>{params.order === 'asc' ? '升序' : '降序'}</Button></div></div>
          <div className="min-w-0 overflow-x-auto"><table className="w-full text-left text-xs sm:text-sm">
            <thead className="bg-muted/60"><tr className="border-b text-muted-foreground">
              <th className="hidden px-3 py-2 lg:table-cell" scope="col">时间</th>
              <th className="hidden px-3 py-2 lg:table-cell" scope="col">节点 / 入站</th>
              <th className="px-2 py-2 sm:px-3" scope="col">目标</th>
              <th className="hidden px-3 py-2 lg:table-cell" scope="col">出站 / 规则</th>
              <th className="px-2 py-2 sm:px-3" scope="col">流量</th>
            </tr></thead>
            <tbody>{report.items.map(row => <ConnectionRow key={`${row.node_id}/${row.connection_id}`} row={row} />)}</tbody>
          </table></div>
          {!report.items.length && <p className="text-center text-sm text-muted-foreground">当前页没有已同步连接。</p>}
          {(report.total > pageSize || page > 1) && <div className="flex flex-wrap items-center justify-between gap-2 text-sm"><span>第 {page} 页 · 共 {report.total} 条</span><div className="flex gap-2"><Button variant="outline" disabled={page <= 1} onClick={() => update({ conn_page: page === 2 ? undefined : page - 1 })}>上一页</Button><Button variant="outline" disabled={page * pageSize >= report.total} onClick={() => update({ conn_page: page + 1 })}>下一页</Button></div></div>}
        </> : <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />}
      </>}
    </div>
  </section>
}
