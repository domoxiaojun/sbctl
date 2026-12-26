import { lazy, Suspense, useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button, Collapse } from 'antd'
import { Download, RefreshCw, Search, SlidersHorizontal, X } from 'lucide-react'
import { api } from '@/api/client'
import { Input } from '@/components/ui/input'
import { DataState, FilterSelect, StaleErrorBanner } from './common'
import { TrafficLedgerTable } from './protocol-traffic'
import { TrafficDatePicker } from './traffic-date-picker'
import { TrafficNodeSelector } from './traffic-context'
import { TrafficRankings } from './traffic-rankings'
import { exactBytes, formatBytes, formatTime, totalBytes } from '@/lib/format'
import { calendarDate, dateError, hourlyAllowed, knownTrafficNodes, downloadTrafficCsv, trafficCsv, trafficProtocolLabel, trafficTotals, type TrafficFilters } from '@/lib/traffic'

const TrafficTrend = lazy(() => import('./traffic-trend'))
const ledgerScopes = [['inbounds', '协议入口'], ['outbounds', '出站分流'], ['local', '节点本地用户']] as const
const scopeHints = {
  inbounds: '客户端至节点记上传，反向记下载。包含匿名、共享密码连接和运维探针；不与其他维度相加。',
  outbounds: '按出站标签独立归档。用于核对直连与链式路由，不与协议入口用量相加。',
  local: '同一节点的同名用户合并；匿名和共享密码连接只归属入口，不计入这里。',
}

function LedgerSearch({ q, scope, update }: { q?: string; scope: NonNullable<TrafficFilters['scope']>; update: (next: TrafficFilters) => void }) {
  const [external, setExternal] = useState(q ?? '')
  const [draft, setDraft] = useState(q ?? '')
  const [composing, setComposing] = useState(false)
  if (external !== (q ?? '')) {
    setExternal(q ?? '')
    setDraft(q ?? '')
  }
  useEffect(() => {
    if (composing || draft === (q ?? '')) return
    const timer = window.setTimeout(() => update({ q: draft || undefined }), 250)
    return () => window.clearTimeout(timer)
  }, [composing, draft, q, update])
  return <div className="relative min-w-0 grow basis-56">
    <Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" size={15} aria-hidden />
    <Input className="h-10 pl-9" aria-label="搜索流量记录" maxLength={100}
      placeholder={scope === 'inbounds' ? '入口、协议或端口' : scope === 'outbounds' ? '出站标签，如 direct / warp' : '用户名称'}
      value={draft} onChange={event => setDraft(event.target.value)}
      onCompositionStart={() => setComposing(true)} onCompositionEnd={() => setComposing(false)} />
  </div>
}

export function TrafficLedger({ search, update }: { search: TrafficFilters; update: (next: TrafficFilters) => void }) {
  const [refreshMessage, setRefreshMessage] = useState('')
  const [advanced, setAdvanced] = useState(false)
  const scope = search.scope ?? 'inbounds'
  const dates = { from: search.from, to: search.to }
  // A wide window temporarily uses daily aggregation. Keep the URL's
  // hourly preference in case the operator narrows the window again.
  const hourlyDisabled = !hourlyAllowed(dates.from, dates.to)
  const granularity = search.granularity === 'hour' && hourlyDisabled ? undefined : search.granularity
  const filters: TrafficFilters = {
    ...dates,
    q: search.q,
    node: search.node,
    scope,
    activity: search.activity,
    granularity,
    ...(scope === 'inbounds' ? { protocol: search.protocol } : {}),
    ...(scope === 'outbounds' ? { outbound: search.outbound } : {}),
    ...(scope === 'local' ? { local_user: search.local_user } : {}),
  }
  const error = dateError(dates.from, dates.to)
  const hasFilters = !!(filters.q || filters.node || filters.protocol || filters.outbound || filters.activity || filters.local_user || dates.from || dates.to)
  const isClosedHistory = Boolean(dates.to && dates.to < calendarDate())
  const query = useQuery({ queryKey: ['traffic', filters], queryFn: ({ signal }) => api.traffic(filters, signal), enabled: !error, refetchInterval: isClosedHistory ? false : 10_000 })
  const needsCatalog = !!(filters.q || filters.node || filters.protocol || filters.outbound || filters.activity || filters.local_user || scope !== 'inbounds')
  const catalog = useQuery({
    queryKey: ['traffic-catalog', dates.from, dates.to],
    queryFn: ({ signal }) => api.traffic(dates, signal),
    enabled: !error && needsCatalog,
    staleTime: 60_000,
  })
  // Catalog is based on the selected interval, which preserves options
  // that exist only in a historical ledger (e.g. retired protocols).
  const options = (needsCatalog ? catalog.data?.nodes : undefined) ?? query.data?.nodes ?? []
  const filteredNodes = options.filter(node => !filters.node || node.id === filters.node)
  const protocols = [...new Set([...filteredNodes.flatMap(node => node.inbounds.map(row => row.protocol)), ...(filters.protocol ? [filters.protocol] : [])])].sort()
  const outbounds = [...new Set([...filteredNodes.flatMap(node => node.outbounds.map(row => row.tag)), ...(filters.outbound ? [filters.outbound] : [])])].sort()
  const report = query.data
  const nodes = report ? knownTrafficNodes(report) : []
  const rows = scope === 'inbounds' ? nodes.flatMap(node => node.inbounds) : scope === 'outbounds' ? nodes.flatMap(node => node.outbounds) : nodes.flatMap(node => node.local_users)
  const sum = trafficTotals(rows)
  const period = !!(dates.from && dates.to)
  const sampled = nodes.map(node => node.quality.sampled_at).filter((stamp): stamp is string => !!stamp).sort()[0]
  const change = (next: TrafficFilters) => { setRefreshMessage(''); update(next) }
  const refresh = async () => {
    const before = JSON.stringify([query.data?.nodes, query.data?.trend])
    const result = await query.refetch()
    if (result.error) { setRefreshMessage('刷新失败，请重试。'); return }
    setRefreshMessage(before === JSON.stringify([result.data?.nodes, result.data?.trend]) ? '已读取最新快照，尚无新的采样或用量变化。' : '统计已更新。')
  }
  const exportCsv = () => {
    if (report) downloadTrafficCsv(trafficCsv(report, scope), `sbctl-traffic-${scope}-${period ? `${dates.from}_${dates.to}` : 'all'}.csv`)
  }
  return <div className="min-w-0 space-y-4">
    <section className="overflow-hidden rounded-lg border bg-card" aria-label="流量筛选">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b px-3 py-2 sm:px-4">
        <div role="group" aria-label="统计范围" className="flex max-w-full flex-wrap gap-1">
          {ledgerScopes.map(([value, label]) => <Button key={value} type={scope === value ? 'primary' : 'text'}
            aria-pressed={scope === value} onClick={() => { if (scope !== value) change({ scope: value, q: undefined }) }}>{label}</Button>)}
        </div>
        <div className="flex flex-wrap gap-1">
          <Button type="text" icon={<Download size={15} />} disabled={!rows.length || !!error} onClick={exportCsv}>导出 CSV</Button>
          <Button type="text" icon={<RefreshCw size={15} className={query.isFetching ? 'animate-spin motion-reduce:animate-none' : ''} />}
            disabled={query.isFetching || !!error} onClick={() => { void refresh() }}>{query.isFetching ? '正在刷新' : '刷新统计'}</Button>
        </div>
      </div>
      <div className="space-y-2.5 px-3 py-3 sm:px-4">
        <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
          <TrafficNodeSelector nodes={options} node={search.node} onChange={node => {
            if (node !== search.node) change({ node, protocol: undefined, outbound: undefined, local_user: undefined })
          }} />
          <TrafficDatePicker from={dates.from} to={dates.to} onChange={change} />
        </div>
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <LedgerSearch key={scope} q={search.q} scope={scope} update={update} />
          {scope === 'inbounds' && <div className="min-w-32 grow sm:grow-0"><FilterSelect label="筛选协议" value={search.protocol ?? 'all'}
            onChange={value => change({ protocol: value === 'all' ? undefined : value })}
            options={[{ value: 'all', label: '全部协议' }, ...protocols.map(p => ({ value: p, label: trafficProtocolLabel(p) }))]} /></div>}
          {scope === 'outbounds' && <div className="min-w-32 grow sm:grow-0"><FilterSelect label="筛选出站" value={search.outbound ?? 'all'}
            onChange={value => change({ outbound: value === 'all' ? undefined : value })}
            options={[{ value: 'all', label: '全部出站' }, ...outbounds.map(tag => ({ value: tag, label: tag }))]} /></div>}
          <Button icon={<SlidersHorizontal size={15} />} aria-expanded={advanced} aria-controls="traffic-advanced" onClick={() => setAdvanced(!advanced)}>高级筛选{search.activity && ' · 1'}</Button>
          {hasFilters && <Button type="text" icon={<X size={14} />} onClick={() => change({ q: undefined, node: undefined, protocol: undefined, outbound: undefined, activity: undefined, local_user: undefined, from: undefined, to: undefined, sort: undefined })}>重置筛选</Button>}
        </div>
        {advanced && <div id="traffic-advanced" className="grid gap-3 border-t pt-3 sm:grid-cols-2">
          <div className="space-y-1 text-xs"><span>记录状态</span><FilterSelect label="筛选记录状态" value={search.activity ?? 'all'}
            onChange={value => change({ activity: value === 'all' ? undefined : value })}
            options={[{ value: 'all', label: '当前与历史' }, { value: 'active', label: '当前记录' }, { value: 'removed', label: '已移除记录' }]} /></div>
          <div className="space-y-1 text-xs"><span>明细排序</span><FilterSelect label="流量排序" value={search.sort === 'name' ? 'name' : 'bytes'}
            onChange={value => change({ sort: value === 'name' ? 'name' : 'bytes' })}
            options={[{ value: 'bytes', label: '用量从高到低' }, { value: 'name', label: '名称排序' }]} /></div>
        </div>}
        {filters.local_user && <Button onClick={() => change({ local_user: undefined })}>已定位用户：{filters.local_user}<X size={14} /></Button>}
        {filters.outbound && <Button onClick={() => change({ outbound: undefined })}>已筛选出站：{filters.outbound}<X size={14} /></Button>}
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        {needsCatalog && catalog.isError && <p className="text-xs text-muted-foreground">筛选项暂未更新。<button type="button" className="ml-1 text-primary hover:underline" onClick={() => { void catalog.refetch() }}>重试</button></p>}
      </div>
    </section>
    {!error && (report ? <>
      <StaleErrorBanner error={query.error} onRetry={() => { void refresh() }} />
      <section aria-label="筛选结果汇总" className="min-w-0 overflow-hidden rounded-lg border bg-card">
        <dl className="grid grid-cols-3 divide-x">{[['合计', totalBytes(sum)], ['上传', sum.upload_bytes], ['下载', sum.download_bytes]].map(([label, value]) =>
          <div key={label} className="min-w-0 px-2.5 py-3 sm:p-4">
            <dt className="text-xs text-muted-foreground">{period ? '区间' : '累计'}{label}</dt>
            <dd title={nodes.length ? exactBytes(value) : undefined} className={`numeric mt-1 break-words text-base font-semibold sm:text-2xl ${label === '合计' ? 'text-primary' : ''}`}>{nodes.length ? formatBytes(value) : '—'}</dd>
          </div>)}</dl>
        <div className="flex flex-wrap justify-between gap-1 border-t px-3 py-2 text-xs text-muted-foreground sm:px-4"><span>当前筛选 · {rows.length} 条记录{!period && nodes.length < report.nodes.length && ` · ${report.nodes.length - nodes.length} 台暂无采样，未计入`}</span><span role="status">{refreshMessage || (sampled ? `节点最早采样 ${formatTime(sampled, true)}` : '等待统计快照')}</span></div>
      </section>
      {period && (
        <Collapse
          size="small"
          className={report.periods.some(p => p.status !== 'complete') ? '!bg-warning/5' : ''}
          defaultActiveKey={report.periods.some(p => p.status === 'unavailable') ? ['period-range'] : []}
          items={[{
            key: 'period-range',
            label: (
              <span className={`text-xs font-medium ${report.periods.some(p => p.status !== 'complete') ? 'text-warning' : 'text-muted-foreground'}`}>
                {report.periods.some(p => p.status !== 'complete') ? '该时段记录不完整 · 查看记录范围' : '该时段记录完整 · 查看记录范围'}
              </span>
            ),
            children: (
              <div className="space-y-2 text-xs text-muted-foreground">
                {report.periods.map(p => <p key={p.node_id}>{report.nodes.find(n => n.id === p.node_id)?.name ?? p.node_id}：{p.status === 'unavailable' ? '该时段无日期明细，不能按零流量判断。' : p.status === 'partial' ? '当前显示已记录部分。' : '该时段记录完整。'} 明细起点：{formatTime(p.history_started_at, true)}。</p>)}
                <p>跨天采样只在所选区间覆盖整段时计入合计。单日仅显示可归属到当天的用量。</p>
              </div>
            ),
          }]}
        />
      )}
      <Suspense fallback={<DataState loading />}><TrafficTrend report={report} onSelect={(from, to) => change({ from, to })}
        onGranularity={value => change({ granularity: value === 'day' ? undefined : value })} hourlyDisabled={hourlyDisabled} /></Suspense>
      <TrafficRankings report={report} scope={scope} onSelect={change} />
      <section className="min-w-0 overflow-hidden rounded-lg border bg-card" aria-label="用量明细">
        <div className="border-b px-3 py-3 sm:px-4"><h2>用量明细</h2><p className="mt-1 text-xs text-muted-foreground">{scopeHints[scope]}</p></div>
        <TrafficLedgerTable key={scope} nodes={nodes} scope={scope} sort={search.sort} from={dates.from} to={dates.to} />
      </section>
    </> : <DataState loading={query.isPending} error={query.error} retry={() => { void refresh() }} />)}
  </div>
}
