import { lazy, Suspense, useCallback, useEffect, useRef } from 'react'
import { useLocation, useNavigate, useSearch } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { fetchAllNodes } from '@/lib/grants'
import { DataState, PageHeader } from '@/components/business/common'
import { TrafficNodeSelector } from '@/components/business/traffic-context'
import { TrafficDatePicker } from '@/components/business/traffic-date-picker'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { Button } from '@/components/ui/button'
import { trafficViewDateError, resolveTrafficView, trafficViews, updateTrafficSearch, type TrafficFilters, type TrafficView } from '@/lib/traffic'

const TrafficLivePanel = lazy(() => import('@/components/business/traffic-live').then(m => ({ default: m.TrafficLivePanel })))
const TrafficMinutes = lazy(() => import('@/components/business/traffic-minutes').then(m => ({ default: m.TrafficMinutes })))
const TrafficConnections = lazy(() => import('@/components/business/traffic-connections').then(m => ({ default: m.TrafficConnections })))
const ManagedUserTraffic = lazy(() => import('@/components/business/traffic-managed-users').then(m => ({ default: m.ManagedUserTraffic })))
const TrafficLedger = lazy(() => import('@/components/business/traffic-explorer').then(m => ({ default: m.TrafficLedger })))

const topTrafficTabs = [
  { value: 'realtime', label: '实时' },
  { value: 'stats', label: '统计' },
] as const
const realtimeSubViews: readonly { value: TrafficView; label: string }[] = [
  { value: 'live', label: '实时速率' },
  { value: 'minutes', label: '分钟回看' },
]
const statsSubViews: readonly { value: TrafficView; label: string }[] = [
  { value: 'ledger', label: '用量账本' },
  { value: 'managed-users', label: '授权用户' },
  { value: 'connections', label: '历史连接' },
]

async function trafficNodes(signal: AbortSignal) {
  const nodes = await fetchAllNodes(signal, { sort: 'name' })
  return nodes.map(({ id, name }) => ({ id, name }))
}

export default function UsagePage() {
  const search = useSearch({ strict: false })
  const hash = useLocation({ select: location => location.hash })
  const navigate = useNavigate()
  const view = resolveTrafficView(search, hash)
  const isRealtime = view === 'live' || view === 'minutes'
  const topTab = isRealtime ? 'realtime' : 'stats'
  const viewContainer = useRef<HTMLElement>(null)
  const followDrill = useRef(false)
  const update = useCallback((next: TrafficFilters) => {
    void navigate({
      to: '/usage',
      hash: '',
      search: old => updateTrafficSearch(old, next, view),
      resetScroll: false,
    })
  }, [navigate, view])
  const drill = (target: 'domains' | 'destination_ips', name: string) => {
    followDrill.current = true
    update({
      traffic_view: 'connections',
      conn_domain: target === 'domains' ? name : undefined,
      conn_ip: target === 'destination_ips' ? name : undefined,
      conn_dimension: target,
      conn_page: undefined,
    })
  }
  useEffect(() => {
    if (view === 'connections' && followDrill.current) {
      followDrill.current = false
      viewContainer.current?.focus()
    }
  }, [view])
  // Only the ledger needs its dimensional catalog. Other views fetch
  // node choices without prefetching ledger trends or history.
  const inventory = useQuery({
    queryKey: ['traffic-node-options'],
    queryFn: ({ signal }) => trafficNodes(signal),
    enabled: view !== 'ledger',
    staleTime: 60_000,
  })
  const dated = view === 'connections' || view === 'managed-users'
  const error = dated ? trafficViewDateError(search.from, search.to, view) : ''
  const subViews = isRealtime ? realtimeSubViews : statsSubViews
  return <div className="min-w-0">
    <PageHeader title="流量统计" description="查看实时速率与活跃连接，或按节点、授权用户与历史连接统计用量。" />
    <div className="mb-5 flex flex-wrap items-center justify-between gap-3 border-b border-border">
      <WorkspaceTabs
        label="流量视图"
        className="!mb-0 !border-b-0"
        value={topTab}
        options={topTrafficTabs}
        onChange={next => {
          if (next === 'realtime' && !isRealtime) update({ traffic_view: 'live' })
          if (next === 'stats' && isRealtime) update({ traffic_view: 'ledger' })
        }}
      />
      <nav aria-label={isRealtime ? '实时模式' : '统计维度'} className="mb-1.5 flex flex-wrap items-center gap-1 rounded-lg border bg-card p-1">
        {subViews.map(option => (
          <Button
            key={option.value}
            type="button"
            size="sm"
            variant={view === option.value ? 'secondary' : 'ghost'}
            aria-current={view === option.value ? 'page' : undefined}
            className="h-8 px-3 text-xs sm:text-sm"
            onClick={() => { if (view !== option.value) update({ traffic_view: option.value }) }}
          >
            {option.label}
          </Button>
        ))}
      </nav>
    </div>
    <section ref={viewContainer} className="min-w-0 space-y-5 rounded-md focus-visible:outline-2 focus-visible:outline-ring scroll-mt-20" tabIndex={-1} aria-label={trafficViews.find(option => option.value === view)?.label}>
      {view !== 'ledger' && <section aria-label="分析范围" className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-lg border bg-card px-3 py-2 sm:px-4">
        <TrafficNodeSelector nodes={inventory.data ?? []} node={search.node} onChange={node => {
          if (node !== search.node) update({ node, local_user: undefined })
        }} />
        {dated
          ? <TrafficDatePicker mode={view} from={search.from} to={search.to} onChange={update} />
          : <p className="text-xs text-muted-foreground">{view === 'live' ? '最近 5 分钟 · 实时采样' : '最近 7 天 · 每分钟留存'}</p>}
        {inventory.isError && <p className="w-full text-xs text-muted-foreground">节点列表暂不可用。当前选择仍然有效。<button type="button" className="ml-1 text-primary hover:underline" onClick={() => { void inventory.refetch() }}>重试</button></p>}
      </section>}
      {error && <p className="notice notice-warning" role="alert">{error}</p>}
      <Suspense fallback={<DataState loading />}>
        {view === 'live' && <TrafficLivePanel key={search.node ?? ''} node={search.node} search={search} update={update} onDrill={drill} />}
        {view === 'minutes' && <TrafficMinutes node={search.node} search={search} update={update} />}
        {view === 'connections' && !error && <TrafficConnections search={search} update={update} nodes={inventory.data ?? []} />}
        {view === 'managed-users' && !error && <ManagedUserTraffic user={search.managed_user} update={update} nodes={inventory.data ?? []} node={search.node} from={search.from} to={search.to} />}
        {view === 'ledger' && <TrafficLedger search={search} update={update} />}
      </Suspense>
    </section>
  </div>
}
