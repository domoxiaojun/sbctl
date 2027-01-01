import { useMemo, useRef, useState, type MouseEvent } from 'react'
import { Button } from 'antd'
import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Maximize2 } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState, StaleErrorBanner } from '@/components/business/common'
import { AtlasView } from '@/components/atlas/atlas-view'
import { buildLiveGlobeArcs } from '@/components/atlas/globe-arcs'
import { RegionOverview } from '@/components/atlas/region-overview'
import { NocWallboard } from '@/components/business/noc-wallboard'
import { OverviewDailyTraffic } from '@/components/business/overview-daily-traffic'
import { OverviewTasks } from '@/components/business/overview-tasks'
import { StatusBadge } from '@/components/business/status'
import type { DailyTrafficWindow } from '@/lib/daily-traffic'
import { fetchAllNodes } from '@/lib/grants'
import {
  IconAlerts, IconArrowDown, IconArrowRight, IconArrowUp, IconArrowUpRight,
  IconClock, IconCoins, IconGlobe, IconRefresh,
} from '@/components/ui/icons'
import '@/styles/atlas.css'
import { formatRate, formatTime, operationNames } from '@/lib/format'
import { restorePoint } from '@/lib/operations-attention'
import { useI18n } from '@/lib/i18n'
import { useTimezone } from '@/lib/timezone'

const partialSearch = { status: 'partial' } as const
const partialPage = { ...partialSearch, page: 1, page_size: 8 }
const attentionLink = 'atlas-attention-link'
const sectionLink = 'atlas-small-link'
const GLOBE_COLLAPSED_KEY = 'sbctl-overview-globe-collapsed'

function readGlobeCollapsed(): boolean {
  try {
    return typeof localStorage !== 'undefined' && localStorage.getItem(GLOBE_COLLAPSED_KEY) === '1'
  } catch {
    return false
  }
}

function ThroughputSparkline({ samples }: { samples: number[] }) {
  const w = 148
  const h = 42
  if (samples.length < 2) {
    return <div className="atlas-spark-slot" aria-hidden="true" />
  }
  const padX = 5
  const max = Math.max(...samples, 1)
  const min = Math.min(...samples, 0)
  const span = Math.max(max - min, max * 0.25, 1)
  const pts = samples.map((v, i) => {
    const x = padX + (i / (samples.length - 1)) * (w - padX * 2)
    const y = h - 6 - ((v - min) / span) * (h - 14)
    return [x, y] as const
  })
  // Smooth quadratic Bezier spline through segment midpoints.
  let line = `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)}`
  if (pts.length === 2) {
    line += ` L${pts[1][0].toFixed(1)},${pts[1][1].toFixed(1)}`
  } else {
    for (let i = 1; i < pts.length - 1; i++) {
      const mx = ((pts[i][0] + pts[i + 1][0]) / 2).toFixed(1)
      const my = ((pts[i][1] + pts[i + 1][1]) / 2).toFixed(1)
      line += ` Q${pts[i][0].toFixed(1)},${pts[i][1].toFixed(1)} ${mx},${my}`
    }
    const pen = pts[pts.length - 2]
    const lastPt = pts[pts.length - 1]
    line += ` Q${pen[0].toFixed(1)},${pen[1].toFixed(1)} ${lastPt[0].toFixed(1)},${lastPt[1].toFixed(1)}`
  }
  const last = pts[pts.length - 1]
  const area = `${line} L${last[0].toFixed(1)},${h} L${pts[0][0].toFixed(1)},${h} Z`
  return (
    <div className="atlas-spark-slot" aria-hidden="true">
      <svg width={w} height={h} viewBox={`0 0 ${w} ${h}`} className="atlas-sparkline">
        <defs>
          <linearGradient id="atlas-spark-fill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--atlas-up)" stopOpacity="0.22" />
            <stop offset="65%" stopColor="var(--atlas-blue)" stopOpacity="0.06" />
            <stop offset="100%" stopColor="var(--atlas-blue)" stopOpacity="0" />
          </linearGradient>
          <linearGradient id="atlas-spark-stroke" x1="0" y1="0" x2="1" y2="0">
            <stop offset="0%" stopColor="var(--atlas-blue)" />
            <stop offset="100%" stopColor="var(--atlas-up)" />
          </linearGradient>
        </defs>
        <path d={area} fill="url(#atlas-spark-fill)" />
        <path d={line} fill="none" stroke="url(#atlas-spark-stroke)" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
        <circle cx={last[0]} cy={last[1]} r="2.8" fill="var(--atlas-up)" />
        <circle cx={last[0]} cy={last[1]} r="1.2" fill="var(--card)" />
      </svg>
    </div>
  )
}

const rateTrackBuffer: { asOf: string; samples: number[] } = { asOf: '', samples: [] }

function recordOverviewRate(res: Schema['Overview']): Schema['Overview'] {
  const rate = (res.rate_node_count ?? 0) > 0 ? res.download_bps + res.upload_bps : null
  if (rate !== null && res.as_of && res.as_of !== rateTrackBuffer.asOf) {
    rateTrackBuffer.asOf = res.as_of
    rateTrackBuffer.samples = [...rateTrackBuffer.samples.slice(-15), rate]
  }
  return res
}

export default function Overview() {
  const { m, t } = useI18n()
  const { label: tzLabel } = useTimezone()
  const [wallboardOpen, setWallboardOpen] = useState(false)
  const [showCostDetails, setShowCostDetails] = useState(false)
  const [dailyDays, setDailyDays] = useState<DailyTrafficWindow>(7)
  const [globeCollapsed, setGlobeCollapsed] = useState<boolean>(readGlobeCollapsed)
  const toggleGlobe = () => {
    setGlobeCollapsed(prev => {
      const next = !prev
      try {
        localStorage.setItem(GLOBE_COLLAPSED_KEY, next ? '1' : '0')
      } catch { /* ignore storage restrictions */ }
      return next
    })
  }
  const query = useQuery({
    queryKey: ['overview'],
    queryFn: ({ signal }) => api.overview(signal).then(recordOverviewRate),
    refetchInterval: wallboardOpen ? false : 15_000,
  })
  const liveFeed = useQuery({
    queryKey: ['overview-live-arcs'],
    queryFn: ({ signal }) => api.trafficLive(undefined, signal),
    refetchInterval: wallboardOpen ? false : 15_000,
    staleTime: 10_000,
  })
  const nodesInventory = useQuery({
    queryKey: ['overview-node-regions'],
    queryFn: ({ signal }) => fetchAllNodes(signal, { sort: 'name' }),
    staleTime: 60_000,
  })
  const nodeRegions = useMemo(() => {
    const map = new Map<string, string>()
    for (const n of nodesInventory.data ?? []) if (n.region) map.set(n.id, n.region)
    return map
  }, [nodesInventory.data])
  const nodeNames = useMemo(() => new Map((nodesInventory.data ?? []).map(n => [n.id, n.name])), [nodesInventory.data])
  const liveArcs = useMemo(() => buildLiveGlobeArcs(liveFeed.data, nodeRegions, 14), [liveFeed.data, nodeRegions])
  const data = query.data
  const surfaceRef = useRef<HTMLDivElement>(null)
  const rateHistory = useMemo(() => (data?.as_of ? rateTrackBuffer.samples : []), [data?.as_of])
  const handleSpotlight = (e: MouseEvent<HTMLDivElement>) => {
    const el = surfaceRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    el.style.setProperty('--mx', `${(e.clientX - rect.left).toFixed(1)}px`)
    el.style.setProperty('--my', `${(e.clientY - rect.top).toFixed(1)}px`)
  }
  const hasPending = (data?.pending_count ?? 0) > 0
  const partial = useQuery({
    queryKey: ['operations', partialPage],
    queryFn: ({ signal }) => api.operations(partialPage, signal),
    enabled: hasPending,
    refetchInterval: hasPending ? 15_000 : false,
  })
  const hasDegraded = (data?.degraded_count ?? 0) > 0
  const attentionFilters = { status: 'degraded', page: 1, page_size: 10 } as const
  const attentionNodes = useQuery({
    queryKey: ['nodes', attentionFilters], queryFn: ({ signal }) => api.nodes(attentionFilters, signal),
    enabled: hasDegraded, refetchInterval: hasDegraded ? 30_000 : false,
  })
  const health = useQuery({
    queryKey: ['system-health'], queryFn: ({ signal }) => api.systemHealth(signal),
    refetchInterval: 60_000, staleTime: 30_000,
  })
  const costs = useQuery({
    queryKey: ['overview-costs'], queryFn: ({ signal }) => api.overviewCosts(signal),
    refetchInterval: 60_000, staleTime: 30_000,
  })
  const dailyTraffic = useQuery({
    queryKey: ['overview-daily-traffic', dailyDays],
    queryFn: ({ signal }) => api.overviewDailyTraffic(dailyDays, signal),
    refetchInterval: wallboardOpen ? false : 60_000,
    staleTime: 30_000,
    placeholderData: prev => prev,
  })
  const alerts = data?.alerts.filter(alert => alert.state === 'open') ?? []
  const recentAlerts = alerts.slice(0, 3)
  const partialData = hasPending ? partial.data : undefined
  const rateNodes = data?.rate_node_count
  const hasRate = rateNodes !== undefined && rateNodes > 0
  const [totalRate, rateUnit] = data && hasRate ? formatRate(data.download_bps + data.upload_bps).split(' ') : []
  const totalBps = data && hasRate ? data.download_bps + data.upload_bps : 0
  const downPct = totalBps > 0 && data ? Math.max(4, Math.min(96, Math.round((data.download_bps / totalBps) * 100))) : 50

  const refresh = () => {
    void query.refetch()
    void liveFeed.refetch()
    void nodesInventory.refetch()
    if (hasPending) void partial.refetch()
    if (hasDegraded) void attentionNodes.refetch()
    if (data) {
      void health.refetch()
      void costs.refetch()
      void dailyTraffic.refetch()
    }
  }
  const restoreStatus = health.data?.operational ? restorePoint(health.data.operational, health.dataUpdatedAt) : null
  const hasBackupAttention = Boolean(
    health.data?.operational && (
      (restoreStatus && restoreStatus.state !== 'verified')
      || health.data.operational.disk_available_bytes?.backup === 0
    ),
  )

  return <div className="atlas-overview">
    <div className="atlas-masthead">
      <div className="atlas-title">
        <h1>{m.overview.title}</h1>
        <span className="atlas-live-pill" aria-label="实时更新"><i aria-hidden="true" />实时同步</span>
        {(hasPending || alerts.length > 0 || hasDegraded || hasBackupAttention) && <a href="#overview-attention"><IconAlerts size={13} />{m.overview.attention}</a>}
      </div>
      {data && <div className="atlas-snapshot">
        <span className="min-w-0 truncate">{query.error ? m.overview.lastSnapshot : m.overview.snapshot} <time dateTime={data.as_of}>{formatTime(data.as_of, true)}</time><span className="hidden sm:inline"> · {tzLabel}</span></span>
        <div className="flex shrink-0 items-center gap-1.5">
          <Button size="small" icon={<IconGlobe size={13} />} aria-pressed={!globeCollapsed} onClick={toggleGlobe}>
            {globeCollapsed ? '展开地球' : '收起地球'}
          </Button>
          <Button size="small" icon={<Maximize2 size={12} />} onClick={() => setWallboardOpen(true)}>监控大屏</Button>
          <Button className="atlas-refresh-btn" aria-label={m.common.refresh} type="text" icon={<IconRefresh size={15} />} loading={query.isFetching || (hasPending && partial.isFetching)} onClick={refresh} />
        </div>
      </div>}
    </div>
    {data && query.error && <StaleErrorBanner error={query.error} onRetry={refresh} />}
    {!data ? <DataState loading={query.isPending} error={query.error} retry={refresh} /> : <>
      <div ref={surfaceRef} className="atlas-surface" data-globe-collapsed={globeCollapsed ? 'true' : undefined} onMouseMove={handleSpotlight}>
        <div className="atlas-instruments">
          <section className="atlas-telemetry" aria-label="板块入口">
            <div className="metric-card atlas-throughput">
              <h2>{m.overview.throughput}</h2>
              {hasRate ? <>
                <div className="atlas-rate-head">
                  <div className="atlas-rate-total"><strong>{totalRate}</strong> <span>{rateUnit}</span></div>
                  <ThroughputSparkline samples={rateHistory} />
                </div>
                <div className="atlas-rates">
                  <span><IconArrowDown size={14} />{m.overview.download} <b>{formatRate(data.download_bps)}</b></span>
                  <span><IconArrowUp size={14} />{m.overview.upload} <b>{formatRate(data.upload_bps)}</b></span>
                </div>
                <div className="atlas-rate-ratio" aria-hidden="true">
                  <i className="down" style={{ width: `${downPct}%` }} />
                  <i className="up" style={{ width: `${100 - downPct}%` }} />
                </div>
              </> : <p>{data.fresh_node_count === 0 ? m.overview.noLiveSample : rateNodes === undefined ? m.overview.rateUnknown : m.overview.waitingRate}</p>}
              <div className="atlas-kpi-strip">
                <Link to="/usage" search={{}} className="atlas-kpi-tile">
                  <span>{m.overview.activeConnections} <IconArrowUpRight size={11} /></span>
                  <strong>{data.fresh_node_count > 0 ? data.active_connections : '—'}</strong>
                </Link>
                <Link to="/nodes" search={{}} className="atlas-kpi-tile">
                  <span>{m.overview.sampleCoverage} <IconArrowUpRight size={11} /></span>
                  <strong>{data.fresh_node_count}/{data.node_count}</strong>
                </Link>
                <Link to="/users" search={{}} className="atlas-kpi-tile">
                  <span>{m.overview.enabledUsers} <IconArrowUpRight size={11} /></span>
                  <strong>{data.user_count}</strong>
                </Link>
              </div>
            </div>
          </section>

          <OverviewDailyTraffic
            data={dailyTraffic.data}
            days={dailyDays}
            onDaysChange={setDailyDays}
            loading={dailyTraffic.isPending}
            error={dailyTraffic.error}
            onRetry={() => { void dailyTraffic.refetch() }}
          />

          <section className="atlas-status" aria-labelledby="atlas-health">
            <h2 id="atlas-health">{m.overview.networkHealth}</h2>
            {data.node_count > 0 ? <div className="atlas-health-summary">
              <span className="atlas-health-figure"><strong>{data.online_count}</strong><small>/{data.node_count}</small></span> {m.overview.normalSuffix}
            </div> : <p>{m.overview.noNodes}</p>}
            {data.node_count > 0 && <div className="atlas-health-line" aria-hidden="true">
              {[data.online_count, data.degraded_count, data.offline_count].map((count, status) =>
                count > 0 && <i key={status} data-status={status} style={{ flexGrow: count }} />)}
            </div>}
            <div className="atlas-health-links">
              <Link to="/nodes" search={{ status: 'online' }}><i aria-hidden="true" />{m.overview.online} {data.online_count}<IconArrowUpRight size={12} /></Link>
              <Link to="/nodes" search={{ status: 'degraded' }}><i aria-hidden="true" />{m.overview.degraded} {data.degraded_count}<IconArrowUpRight size={12} /></Link>
              <Link to="/nodes" search={{ status: 'offline' }}><i aria-hidden="true" />{m.overview.offline} {data.offline_count}<IconArrowUpRight size={12} /></Link>
            </div>
          </section>
        </div>
        {!globeCollapsed && <AtlasView regions={data.regions} arcs={liveArcs} paused={wallboardOpen} />}
      </div>

      <div className="atlas-followup">
        <RegionOverview regions={data.regions} />
        <section className="atlas-attention" aria-labelledby="overview-attention">
          <header><h2 id="overview-attention" tabIndex={-1}>{m.overview.attention}</h2><IconAlerts size={15} /></header>
          <OverviewTasks data={data} operations={[...data.operations, ...(partialData?.items ?? [])]}
            nodes={hasDegraded ? attentionNodes.data : undefined} health={health.data}
            readError={!!(query.error || health.error || (hasDegraded && attentionNodes.error) || (hasPending && partial.error))} />
          <div className="atlas-queue">
            <div className="atlas-queue-block">
              <div className="flex items-center justify-between gap-2">
                <h3 className="atlas-queue-label">{m.overview.openAlerts}</h3>
                <Link to="/alerts" search={{ status: 'open' }} className={sectionLink}>{m.overview.goAlerts}<IconArrowRight size={13} /></Link>
              </div>
              {recentAlerts.length ? <ul className="space-y-0.5">
                {recentAlerts.map(alert => {
                  const content = <>
                    <span className="min-w-0">
                      <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <span className={`inline-flex items-center rounded px-1.5 py-0.5 text-xs font-medium leading-none ${alert.severity === 'high' ? 'bg-[var(--destructive-bg)] atlas-severity-high' : alert.severity === 'medium' ? 'bg-[var(--warning-bg)] atlas-severity-medium' : 'bg-muted atlas-dim'}`}>{alert.severity === 'high' ? m.overview.severityHigh : alert.severity === 'medium' ? m.overview.severityMedium : m.overview.severityLow}</span>
                        <span className="min-w-0 break-words font-medium" data-no-i18n="">{alert.title}</span>
                      </span>
                      <span className="mt-0.5 line-clamp-1 text-xs atlas-dim" data-no-i18n="">{alert.description}</span>
                    </span>
                    <IconArrowRight size={13} className="shrink-0 atlas-dim group-hover:text-primary" />
                  </>
                  return <li key={alert.id}>
                    {alert.user_id ? (
                      <Link to="/users/$userId" params={{ userId: alert.user_id }} search={alert.category === 'subscription' || alert.category === 'subscription_leak' ? { user_view: 'access' } : {}} className={attentionLink}>{content}</Link>
                    ) : alert.node_id ? (
                      <Link
                        to="/nodes/$nodeId"
                        params={{ nodeId: alert.node_id }}
                        search={alert.category === 'node_operation' ? { node_view: 'tasks' } : alert.category === 'config_sync' ? { node_view: 'config' } : {}}
                        hash={alert.category === 'certificate' ? 'node-certificates' : alert.category === 'config_sync' ? 'node-sync' : undefined}
                        className={attentionLink}
                      >
                        {content}
                      </Link>
                    ) : (
                      <Link to="/alerts" search={{ status: 'open', q: alert.id }} className={attentionLink}>{content}</Link>
                    )}
                  </li>
                })}
              </ul> : <p className="py-3 text-sm atlas-dim">{m.overview.noAlerts}</p>}
            </div>
            <div className="atlas-queue-block">
              <div className="flex items-center justify-between gap-2">
                <h3 className="atlas-queue-label">{m.overview.progress}</h3>
                <Link to="/operations" search={{}} className={sectionLink}>{m.overview.viewOps}<IconArrowRight size={13} /></Link>
              </div>
              <p className="mt-1 text-sm atlas-dim">{hasPending ? t(m.overview.pendingOps, { count: data.pending_count }) : m.overview.noPendingOps}</p>
              {hasPending && partial.error && <div className="mt-2 flex flex-wrap items-center gap-2 text-xs" role="alert">
                <span className="atlas-severity-medium">{partialData ? '部分完成列表未能刷新，以下为上次快照。' : '未能读取部分完成的操作。'}</span>
                <Button size="small" onClick={() => { void partial.refetch() }}>{m.common.retry}</Button>
              </div>}
              {hasPending && partial.isPending && <p className="mt-2 text-xs atlas-dim" role="status">正在加载…</p>}
              {partialData && partialData.total > 0 && <>
                <div className="mt-2 flex flex-wrap items-center justify-between gap-x-2">
                  <span className="inline-flex items-center gap-1.5 text-xs font-medium atlas-severity-medium"><IconAlerts size={13} />{t(m.overview.partialOps, { count: partialData.total })}</span>
                  <Link to="/operations" search={partialSearch} className={sectionLink}>{m.overview.filterPartial}<IconArrowRight size={13} /></Link>
                </div>
                <ul className="space-y-0.5">
                  {partialData.items.filter(operation => operation.state === 'partial').slice(0, 2).map(operation => <li key={operation.id}>
                    <Link to="/operations/$operationId" params={{ operationId: operation.id }} search={partialSearch} className={attentionLink}>
                      <span className="min-w-0 break-words font-medium"><span>{operationNames[operation.kind]}</span> · <span data-no-i18n="">{operation.subject}</span>
                        <span className="mt-0.5 block text-xs font-normal atlas-dim">{operation.targets.length ? `${operation.targets.filter(target => target.state === 'verified').length}/${operation.targets.length} 台已生效` : '查看订阅状态'}</span>
                      </span>
                      <IconArrowRight size={13} className="shrink-0 atlas-dim group-hover:text-primary" />
                    </Link>
                  </li>)}
                </ul>
              </>}
            </div>
          </div>
        </section>
      </div>

      {costs.data?.has_configured && (() => {
        const hasRenewals = costs.data.upcoming_renewals.length > 0
        const compactCosts = !hasRenewals && !showCostDetails
        return (
        <section className={`atlas-costs${compactCosts ? ' atlas-costs-compact' : ''}`} aria-label="节点费用与续费">
          <header>
            <h2>
              <IconCoins size={16} />
              <span>节点费用与续费</span>
            </h2>
            <div className="flex flex-wrap items-center gap-3 text-xs tabular-nums text-muted-foreground">
              {costs.data.totals_by_currency.map(t => (
                <span key={t.currency} className="inline-flex items-center gap-1.5">
                  <span>{`月均 ${t.monthly_total.toFixed(2)} ${t.currency}（${t.node_count} 台）`}</span>
                </span>
              ))}
              {costs.data.nodes.length > 0 && (
                <Button size="small" type="link" style={{ paddingInline: 0 }} onClick={() => setShowCostDetails(v => !v)}>
                  {showCostDetails ? '收起费用明细' : `查看各节点费用 (${costs.data.nodes.length})`}
                </Button>
              )}
            </div>
          </header>
          {(hasRenewals || showCostDetails) && (
          <div className="space-y-4">
            {hasRenewals && (
              <div className="flex flex-wrap items-center gap-2 rounded-lg bg-[var(--segmented-track-bg)] px-3 py-2.5 text-xs">
                <span className="font-medium text-foreground">30 天内待续费：</span>
                {costs.data.upcoming_renewals.map(item => {
                  const urgent = typeof item.days_until_renew === 'number' && item.days_until_renew <= 7 && !item.auto_renew
                  const remainLabel = typeof item.days_until_renew === 'number' && item.days_until_renew < 0
                    ? `已超期 ${-item.days_until_renew} 天`
                    : `剩 ${item.days_until_renew} 天`
                  return (
                    <Link key={item.node_id} to="/nodes/$nodeId" params={{ nodeId: item.node_id }} search={{}} className={`inline-flex max-w-full items-center gap-1.5 rounded-md bg-card px-2.5 py-1 tabular-nums hover:underline ${urgent ? 'text-destructive' : 'text-warning'}`}>
                      <span className="status-dot" data-tone={urgent ? 'error' : 'warn'} />
                      <span className="max-w-52 truncate" data-no-i18n="">{item.name}</span>
                      <span className="shrink-0">{`· ${item.renew_at}`}</span>
                      <span className="shrink-0">{`(${remainLabel})`}</span>
                    </Link>
                  )
                })}
              </div>
            )}
            {showCostDetails && (
              <div className="atlas-cost-grid">
                {costs.data.nodes.map(item => (
                  <Link key={item.node_id} to="/nodes/$nodeId" params={{ nodeId: item.node_id }} search={{}} className="atlas-cost-tile">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5 font-medium text-foreground">
                        <span className="truncate" data-no-i18n="">{item.name}</span>
                        {!item.enabled && <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">已暂停</span>}
                      </div>
                      <div className="mt-1 text-xs text-muted-foreground tabular-nums">
                        {item.completeness === 'unavailable'
                          ? '用量未知（本周期暂无采样）'
                          : `已用 ${item.used_gib.toFixed(2)} GiB${item.cost_per_gib > 0 ? ` · ${item.cost_per_gib.toFixed(3)} ${item.currency}/GiB` : ''}`}
                      </div>
                    </div>
                    <div className="shrink-0 text-right tabular-nums">
                      {item.monthly_equivalent_cost > 0 && <div className="font-mono font-semibold text-foreground">{`${item.monthly_equivalent_cost.toFixed(2)} ${item.currency}/月`}</div>}
                      {item.renew_at && <div className="mt-0.5 font-mono text-xs text-muted-foreground">{item.renew_at}</div>}
                    </div>
                  </Link>
                ))}
              </div>
            )}
          </div>
          )}
        </section>
        )
      })()}

      <section className="atlas-history" aria-labelledby="atlas-history">
        <header><h2 id="atlas-history"><IconClock size={15} />{m.overview.recentOps}</h2><Link to="/operations" search={{}}>{m.overview.allOps} <IconArrowUpRight size={13} /></Link></header>
        {data.operations.length ? <ol>{data.operations.map(operation => <li key={operation.id}>
          <Link to="/operations/$operationId" params={{ operationId: operation.id }} search={{}}>
            <time dateTime={operation.created_at}>{formatTime(operation.created_at)}</time>
            <span className="atlas-event-what"><strong>{operationNames[operation.kind] ?? '操作'}</strong> · <span data-no-i18n="">{operation.subject}</span></span>
            <span>{operation.targets.length ? `${operation.targets.filter(target => target.state === 'verified').length}/${operation.targets.length} 台已生效` : '暂无结果'}</span>
            <StatusBadge status={operation.state} />
            <IconArrowUpRight size={13} />
          </Link>
        </li>)}</ol> : <p>暂无操作记录。</p>}
      </section>
      <NocWallboard
        open={wallboardOpen}
        onClose={() => setWallboardOpen(false)}
        regions={data.regions}
        nodeRegions={nodeRegions}
        nodeNames={nodeNames}
        initialLive={liveFeed.data}
      />
    </>}
  </div>
}
