import { useCallback, useEffect, useRef } from 'react'
import { useLocation, useNavigate, useSearch } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { fetchAllNodes } from '@/lib/grants'
import { PageHeader } from '@/components/business/common'
import { TrafficConnections } from '@/components/business/traffic-connections'
import { TrafficNodeSelector } from '@/components/business/traffic-context'
import { TrafficDatePicker } from '@/components/business/traffic-date-picker'
import { TrafficLedger } from '@/components/business/traffic-explorer'
import { ManagedUserTraffic } from '@/components/business/traffic-managed-users'
import { TrafficLivePanel } from '@/components/business/traffic-live'
import { TrafficMinutes } from '@/components/business/traffic-minutes'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { Button } from '@/components/ui/button'
import { useI18n } from '@/lib/i18n'
import { trafficViewDateError, resolveTrafficView, trafficViews, updateTrafficSearch, type TrafficFilters, type TrafficView } from '@/lib/traffic'

async function trafficNodes(signal: AbortSignal) {
  const nodes = await fetchAllNodes(signal, { sort: 'name' })
  return nodes.map(({ id, name }) => ({ id, name }))
}

export default function UsagePage() {
  const { m } = useI18n()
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
  const drill = (target: 'domains' | 'destination_ips' | 'source_ips', name: string) => {
    followDrill.current = true
    update({
      traffic_view: 'connections',
      conn_domain: target === 'domains' ? name : undefined,
      conn_ip: target === 'destination_ips' ? name : undefined,
      conn_source_ip: target === 'source_ips' ? name : undefined,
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
  const topTabs = [
    { value: 'realtime' as const, label: m.usage.tabRealtime },
    { value: 'stats' as const, label: m.usage.tabStats },
  ]
  const subViews: readonly { value: TrafficView; label: string }[] = isRealtime
    ? [{ value: 'live', label: m.usage.live }, { value: 'minutes', label: m.usage.minutes }]
    : [{ value: 'ledger', label: m.usage.ledger }, { value: 'managed-users', label: m.usage.managedUsers }, { value: 'connections', label: m.usage.connections }]
  return <div className="min-w-0">
    <PageHeader title={m.usage.title} description={m.usage.description} />
    <div className="mb-5 flex flex-wrap items-center justify-between gap-3 border-b border-[var(--soft-border)]">
      <WorkspaceTabs
        label="流量视图"
        className="!mb-0 !border-b-0"
        value={topTab}
        options={topTabs}
        onChange={next => {
          if (next === 'realtime' && !isRealtime) update({ traffic_view: 'live' })
          if (next === 'stats' && isRealtime) update({ traffic_view: 'ledger' })
        }}
      />
      <nav aria-label={isRealtime ? '实时模式' : '统计维度'} className="mb-2 flex flex-wrap items-center gap-1 rounded-2xl border border-[var(--glass-border)] bg-[var(--glass-bg)] p-1 backdrop-blur-xl">
        {subViews.map(option => (
          <Button
            key={option.value}
            type="button"
            size="sm"
            variant={view === option.value ? 'secondary' : 'ghost'}
            aria-current={view === option.value ? 'page' : undefined}
            className="h-8 rounded-xl px-3 text-xs sm:text-sm"
            onClick={() => { if (view !== option.value) update({ traffic_view: option.value }) }}
          >
            {option.label}
          </Button>
        ))}
      </nav>
    </div>
    <section ref={viewContainer} className="min-w-0 space-y-5 rounded-md focus-visible:outline-2 focus-visible:outline-ring scroll-mt-20" tabIndex={-1} aria-label={trafficViews.find(option => option.value === view)?.label}>
      {view !== 'ledger' && <section aria-label="分析范围" className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-2xl border border-[var(--glass-border)] bg-[var(--glass-bg)] px-4 py-2.5 backdrop-blur-xl">
        <TrafficNodeSelector nodes={inventory.data ?? []} node={search.node} onChange={node => {
          if (node !== search.node) update({ node, local_user: undefined })
        }} />
        {dated
          ? <TrafficDatePicker mode={view} from={search.from} to={search.to} onChange={update} />
          : <p className="text-xs text-muted-foreground">{view === 'live' ? '最近 5 分钟 · 实时采样' : '最近 7 天 · 每分钟留存'}</p>}
        {inventory.isError && <p className="w-full text-xs text-muted-foreground">节点列表暂不可用。当前选择仍然有效。<button type="button" className="ml-1 text-primary hover:underline" onClick={() => { void inventory.refetch() }}>重试</button></p>}
      </section>}
      {error && <p className="notice notice-warning" role="alert">{error}</p>}
      {view === 'live' && <TrafficLivePanel key={search.node ?? ''} node={search.node} search={search} update={update} onDrill={drill} />}
      {view === 'minutes' && <TrafficMinutes node={search.node} search={search} update={update} />}
      {view === 'connections' && !error && <TrafficConnections search={search} update={update} nodes={inventory.data ?? []} />}
      {view === 'managed-users' && !error && <ManagedUserTraffic node={search.node} from={search.from} to={search.to} />}
      {view === 'ledger' && <TrafficLedger search={search} update={update} />}
    </section>
  </div>
}
