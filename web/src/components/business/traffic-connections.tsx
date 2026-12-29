import { GeoHint, IPHint } from './ip-location'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ArrowUpRight } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { api } from '@/api/client'
import { exactBytes, formatBytes, totalBytes } from '@/lib/format'
import { calendarDate, connectionRankingCsv, downloadTrafficCsv, type TrafficFilters } from '@/lib/traffic'
import {
averageBytes, dimensions, filterDimensions, metrics, metricValue,
quickDimensions, sharePercent, type Dimension, type Metric
} from '@/lib/connection-analysis'
import { DataState, FilterSelect, StaleErrorBanner } from './common'
import { ConnectionDetailTable } from './connection-detail-table'
import { ConnectionFilterBar } from './connection-filters'
import { ConnectionTrend } from './connection-trend'

const pageSize = 20
type NodeRef = { id: string; name: string }
type Props = { search: TrafficFilters; update: (next: TrafficFilters) => void; nodes?: NodeRef[] }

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
                            {!row.geo && (dimension === 'source_ips' || dimension === 'destination_ips') && <IPHint value={row.name} />}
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

          <ConnectionDetailTable report={report} nodeNames={nodeNames} change={change} update={update} params={params} />
        </> : <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />}
      </>}
    </div>
  </section>
}
