import { lazy, Suspense, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Collapse } from 'antd'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { DateTimeField } from '@/components/business/user-quota-controls'
import { formatRate, formatTime } from '@/lib/format'
import { minuteNavigation } from '@/lib/traffic'
import type { AnalysisSearch } from '@/lib/connection-analysis'
import { DataState, FilterSelect, StaleErrorBanner } from './common'
const AnalysisChart = lazy(() => import('./analysis-chart'))
const ranges = [60, 360, 1440] as const
const localInput = (stamp: number) => new Date(stamp + 8 * 3_600_000).toISOString().slice(0, 16)
type Props = { node?: string; search: AnalysisSearch; update: (next: AnalysisSearch) => void }

function MinuteGraph({ report }: { report: Schema['LiveMinuteReport'] }) {
  const [view, setView] = useState('avg')
  const [showTable, setShowTable] = useState(false)
  const [tablePage, setTablePage] = useState(0)
  const pageEnd = Math.max(0, report.points.length - 60 * tablePage)
  const tableRows = report.points.slice(Math.max(0, pageEnd - 60), pageEnd).reverse()
  const format = view === 'connections' ? (n: number) => String(Number(n.toFixed(1))) : formatRate
  const coverage = (p: Schema['LiveMinutePoint']) => view === 'connections'
    ? { nodes: p.sampled_nodes, samples: p.sample_count }
    : { nodes: p.rate_nodes ?? p.sampled_nodes, samples: p.rate_sample_count ?? p.sample_count }
  const points = report.points.map(p => {
    const first = view === 'connections' ? p.avg_active_connections : view === 'peak' ? p.peak_node_upload_bps : p.avg_upload_bps
    const second = view === 'connections' ? undefined : view === 'peak' ? p.peak_node_download_bps : p.avg_download_bps
    const values = [first, second].filter(v => v !== undefined).map(v => v == null ? '未知' : format(v)).join(' / ')
    const measured = coverage(p)
    return { stamp: p.timestamp, first, second, detail: `${values} · ${measured.nodes}/${report.expected_node_count} 台 · ${measured.samples} 个样本` }
  })
  return <div className="space-y-3"><div className="flex flex-wrap items-center justify-between gap-2"><p className="text-xs text-muted-foreground">{formatTime(report.from, true)} 至 {formatTime(report.to, true)} · {report.points.filter(p => coverage(p).samples > 0).length}/{report.points.length} 分钟有采样</p><FilterSelect label="分钟趋势指标" value={view} onChange={setView} options={[{ value: 'avg', label: '各节点平均速率之和' }, { value: 'peak', label: '单节点采样峰值' }, { value: 'connections', label: '平均活跃连接数' }]} /></div>
    <Suspense><AnalysisChart title="持久化分钟趋势" points={points} first={view === 'connections' ? '活跃连接' : '上传'} second={view === 'connections' ? undefined : '下载'} format={format} /></Suspense>
    <Collapse
      size="small"
      activeKey={showTable ? ['coverage'] : []}
      onChange={keys => setShowTable(Array.isArray(keys) ? keys.includes('coverage') : keys === 'coverage')}
      items={[{
        key: 'coverage',
        label: '查看每分钟采样覆盖',
        children: <div className="max-h-64 overflow-auto">
          <table className="w-full text-left text-xs">
            <thead><tr><th>分钟（UTC+8）</th><th>连接采样节点</th><th>有效速率节点</th><th>速率 / 全部样本</th><th>平均上传 / 下载</th></tr></thead>
            <tbody>{tableRows.map(p => <tr className="border-t" key={p.timestamp}><td className="py-2">{formatTime(p.timestamp, true)}</td><td>{p.sampled_nodes}/{report.expected_node_count}</td><td>{p.rate_nodes ?? p.sampled_nodes}/{report.expected_node_count}</td><td>{p.rate_sample_count ?? p.sample_count} / {p.sample_count}</td><td>{p.avg_upload_bps == null ? '未知' : formatRate(p.avg_upload_bps)} / {p.avg_download_bps == null ? '未知' : formatRate(p.avg_download_bps)}</td></tr>)}</tbody>
          </table>
          {report.points.length > 60 && <div className="flex flex-wrap items-center gap-2 py-2"><AntButton size="small" disabled={!tablePage} onClick={() => setTablePage(tablePage - 1)}>较新 60 分钟</AntButton><AntButton size="small" disabled={pageEnd <= 60} onClick={() => setTablePage(tablePage + 1)}>较早 60 分钟</AntButton></div>}
        </div>,
      }]}
    />
  </div>
}

export function TrafficMinutes({ node, search, update }: Props) {
  const range = search.minute_range ?? 60
  const [openedAt] = useState(Date.now)
  const query = useQuery({
    queryKey: ['traffic-live-minutes', node, range, search.minute_to],
    queryFn: ({ signal }) => api.trafficMinutes({ node, minutes: range, to: search.minute_to }, signal),
    staleTime: 50_000,
    refetchInterval: search.minute_to ? false : 60_000,
  })
  const now = Date.parse(query.data?.as_of ?? '') || openedAt
  const paging = query.data ? minuteNavigation(query.data, range) : undefined
  const earliest = paging?.oldest ?? now - 7 * 86_400_000
  return <section className="min-w-0 overflow-hidden rounded-lg border bg-card" aria-label="分钟回看">
    <header className="flex flex-wrap items-start justify-between gap-2 border-b px-3 py-3 sm:px-4">
      <div><h2>分钟回看</h2><p className="mt-1 text-xs text-muted-foreground">速率、活跃连接与采样覆盖。未测到的时段留空。</p></div>
      <div role="group" aria-label="回看范围" className="flex gap-1 rounded-md border p-0.5">
        {ranges.map(r => <Button className="min-h-10" size="sm" variant={r === range ? 'secondary' : 'ghost'} aria-pressed={range === r} key={r}
          onClick={() => update({ minute_range: r })}>{r / 60} 小时</Button>)}
      </div>
    </header>
    <div className="flex flex-wrap items-end justify-between gap-2 border-b px-3 py-3 sm:px-4">
      <div className="flex flex-wrap gap-1.5">
        <Button className="min-h-10" size="sm" variant="outline" disabled={!paging?.earlier} onClick={() => update({ minute_to: paging?.earlier })}>更早</Button>
        <Button className="min-h-10" size="sm" variant="outline" disabled={!search.minute_to || !paging} onClick={() => update({ minute_to: paging?.later })}>更晚</Button>
        {search.minute_to && <Button className="min-h-10" size="sm" variant="ghost" onClick={() => update({ minute_to: undefined })}>回到最近</Button>}
      </div>
      <MinuteEndInput key={search.minute_to ?? 'current'} stamp={search.minute_to} earliest={earliest} now={now} onSelect={minute_to => update({ minute_to })} />
    </div>
    <div className="min-w-0 p-3 sm:p-4">{query.data ? <>
      <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />
      <MinuteGraph key={`${node ?? 'all'}/${range}/${search.minute_to ?? 'now'}`} report={query.data} />
    </> : <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />}</div>
  </section>
}

function MinuteEndInput({ stamp, earliest, now, onSelect }: { stamp?: string; earliest: number; now: number; onSelect: (value: string) => void }) {
  const [draft, setDraft] = useState(() => stamp ? localInput(Date.parse(stamp)) : '')
  const apply = (e: FormEvent) => {
    e.preventDefault()
    const value = Date.parse(`${draft}+08:00`)
    if (Number.isFinite(value) && value > earliest && value <= now) onSelect(new Date(value).toISOString())
  }
  return <form className="flex max-w-full flex-wrap items-end gap-2" onSubmit={apply}>
    <div className="min-w-48 text-xs text-muted-foreground">
      <div className="mb-1">回看截至（UTC+8）</div>
      <DateTimeField ariaLabel="回看截至时间" value={draft} minMs={earliest + 60_000} maxMs={now} placeholder="选择回看截至时间" onChange={setDraft} />
    </div>
    <AntButton htmlType="submit" disabled={!draft}>定位时间</AntButton>
  </form>
}
