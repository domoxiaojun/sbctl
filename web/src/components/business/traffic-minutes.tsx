import { lazy, Suspense, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { formatRate, formatTime } from '@/lib/format'
import type { AnalysisSearch } from '@/lib/connection-analysis'
import { DataState, FilterSelect } from './common'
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
    <details onToggle={e => setShowTable(e.currentTarget.open)}><summary className="cursor-pointer py-1 text-sm">查看每分钟采样覆盖</summary>{showTable && <div className="max-h-64 overflow-auto"><table className="w-full text-left text-xs"><thead><tr><th>分钟（UTC+8）</th><th>连接采样节点</th><th>有效速率节点</th><th>速率 / 全部样本</th><th>平均上传 / 下载</th></tr></thead><tbody>{tableRows.map(p => <tr className="border-t" key={p.timestamp}><td className="py-2">{formatTime(p.timestamp, true)}</td><td>{p.sampled_nodes}/{report.expected_node_count}</td><td>{p.rate_nodes ?? p.sampled_nodes}/{report.expected_node_count}</td><td>{p.rate_sample_count ?? p.sample_count} / {p.sample_count}</td><td>{p.avg_upload_bps == null ? '未知' : formatRate(p.avg_upload_bps)} / {p.avg_download_bps == null ? '未知' : formatRate(p.avg_download_bps)}</td></tr>)}</tbody></table>{report.points.length > 60 && <div className="flex flex-wrap items-center gap-2 py-2"><Button type="button" size="sm" variant="outline" disabled={!tablePage} onClick={() => setTablePage(tablePage - 1)}>较新 60 分钟</Button><Button type="button" size="sm" variant="outline" disabled={pageEnd <= 60} onClick={() => setTablePage(tablePage + 1)}>较早 60 分钟</Button></div>}</div>}</details>
  </div>
}

export function TrafficMinutes({ node, search, update }: Props) {
  const range = search.minute_range ?? 60, open = !!search.minute_range
  const [draft, setDraft] = useState('')
  const [openedAt] = useState(Date.now)
  const query = useQuery({ queryKey: ['traffic-live-minutes', node, range, search.minute_to], queryFn: ({ signal }) => api.trafficMinutes({ node, minutes: range, to: search.minute_to }, signal), enabled: open, staleTime: 50_000, refetchInterval: open && !search.minute_to ? 60_000 : false })
  const now = Date.parse(query.data?.as_of ?? '') || openedAt, end = search.minute_to ? Date.parse(search.minute_to) : now
  const earliest = now - 7 * 86_400_000, span = range * 60_000
  const apply = (e: FormEvent) => { e.preventDefault(); const stamp = Date.parse(`${draft}+08:00`); if (Number.isFinite(stamp)) update({ minute_to: new Date(stamp).toISOString() }) }
  return <section className="panel p-4 sm:p-5 space-y-3" aria-label="分钟回看"><div className="flex flex-wrap justify-between items-center gap-2"><div><h2 className="text-sm font-semibold">分钟回看</h2><p className="text-xs text-muted-foreground">主控保存最近 7 天的速率与活跃连接采样。</p></div><Button size="sm" variant="outline" aria-expanded={open} onClick={() => update(open ? { minute_range: undefined, minute_to: undefined } : { minute_range: 60 })}>{open ? '收起回看' : '查看分钟趋势'}</Button></div>
    {open && <><div className="flex flex-wrap items-center gap-2"><div role="group" aria-label="回看范围" className="flex gap-1">{ranges.map(r => <Button size="sm" variant={r === range ? 'secondary' : 'ghost'} aria-pressed={range === r} key={r} onClick={() => update({ minute_range: r })}>{r / 60} 小时</Button>)}</div><Button size="sm" variant="outline" disabled={end - span <= earliest} onClick={() => update({ minute_to: new Date(end - span).toISOString() })}>更早</Button><Button size="sm" variant="outline" disabled={!search.minute_to} onClick={() => update({ minute_to: end + span >= now ? undefined : new Date(end + span).toISOString() })}>更晚</Button>{search.minute_to && <Button size="sm" variant="ghost" onClick={() => update({ minute_to: undefined })}>回到最近</Button>}</div>
    <form className="flex flex-wrap items-end gap-2" onSubmit={apply}><label className="text-xs text-muted-foreground">回看截至（UTC+8）<Input aria-label="回看截至时间" type="datetime-local" min={localInput(earliest + 60_000)} max={localInput(now)} value={draft} required onChange={e => setDraft(e.target.value)} /></label><Button size="sm" type="submit" variant="outline" disabled={!draft}>定位时间</Button></form>
    {query.isPending || query.error ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <MinuteGraph key={`${node ?? 'all'}/${range}/${search.minute_to ?? 'now'}`} report={query.data} />}</>}
  </section>
}
