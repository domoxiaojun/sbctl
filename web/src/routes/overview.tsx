import { Button, Tag } from 'antd'
import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { ArrowDown, ArrowRight, ArrowUp, ArrowUpRight, Bell, CircleAlert, Clock3, Coins, RefreshCw } from 'lucide-react'
import { api } from '@/api/client'
import { DataState, StaleErrorBanner } from '@/components/business/common'
import { AtlasView } from '@/components/atlas/atlas-view'
import { RegionOverview } from '@/components/atlas/region-overview'
import { OverviewTasks } from '@/components/business/overview-tasks'
import { StatusBadge } from '@/components/business/status'
import '@/styles/atlas.css'
import { formatRate, formatTime, operationNames } from '@/lib/format'
import { useTimezone } from '@/lib/timezone'

const partialSearch = { status: 'partial' } as const
const partialPage = { ...partialSearch, page: 1, page_size: 8 }
const attentionLink = 'atlas-attention-link'
const sectionLink = 'atlas-small-link'

export default function Overview() {
  const { label: tzLabel } = useTimezone()
  const query = useQuery({ queryKey: ['overview'], queryFn: ({ signal }) => api.overview(signal), refetchInterval: 5_000 })
  const data = query.data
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
  const alerts = data?.alerts.filter(alert => alert.state === 'open') ?? []
  const recentAlerts = alerts.slice(0, 3)
  const partialData = hasPending ? partial.data : undefined
  const rateNodes = data?.rate_node_count
  const hasRate = rateNodes !== undefined && rateNodes > 0
  const [totalRate, rateUnit] = data && hasRate ? formatRate(data.download_bps + data.upload_bps).split(' ') : []

  const refresh = () => {
    void query.refetch()
    if (hasPending) void partial.refetch()
    if (hasDegraded) void attentionNodes.refetch()
    if (data) {
      void health.refetch()
      void costs.refetch()
    }
  }

  return <div className="atlas-overview">
    <div className="atlas-masthead">
      <div className="atlas-title">
        <h1>全局总览</h1>
        {(hasPending || alerts.length > 0 || hasDegraded || health.data?.operational) && <a href="#overview-attention"><Bell size={15} />查看待办与告警</a>}
      </div>
      {data && <div className="atlas-snapshot">
        <span>{query.error ? '上次快照' : '快照'} <time dateTime={data.as_of}>{formatTime(data.as_of, true)}</time> · {tzLabel}</span>
        <Button aria-label="刷新总览" type="text" icon={<RefreshCw size={16} />} loading={query.isFetching || (hasPending && partial.isFetching)} onClick={refresh} />
      </div>}
    </div>
    {data && query.error && <StaleErrorBanner error={query.error} onRetry={refresh} />}
    {!data ? <DataState loading={query.isPending} error={query.error} retry={refresh} /> : <>
      <div className="atlas-surface">
        <div className="atlas-instruments">
          <section className="atlas-telemetry" aria-label="板块入口">
            <div className="metric-card atlas-throughput">
              <h2>实时总吞吐</h2>
              {hasRate ? <>
                <div className="atlas-rate-total"><strong>{totalRate}</strong> <span>{rateUnit}</span></div>
                <div className="atlas-rates">
                  <span><ArrowDown size={16} />下载 <b>{formatRate(data.download_bps)}</b></span>
                  <span><ArrowUp size={16} />上传 <b>{formatRate(data.upload_bps)}</b></span>
                </div>
              </> : <p>{data.fresh_node_count === 0 ? '暂无实时采样' : rateNodes === undefined ? '速率覆盖未知' : '等待下一次速率采样'}</p>}
              <div className="atlas-coverage">采样覆盖 {data.fresh_node_count}/{data.node_count} 台{data.fresh_node_count > 0 && ` · ${data.active_connections} 活跃连接`}
                {rateNodes !== undefined && rateNodes !== data.fresh_node_count && ` · 速率覆盖 ${rateNodes}/${data.node_count} 台`}</div>
            </div>
            <Link to="/usage" search={{}}>查看流量 <ArrowUpRight size={17} /></Link>
            <Link to="/users" search={{}}>已启用用户 <b>{data.user_count}</b> <ArrowUpRight size={17} /></Link>
            <Link to="/nodes" search={{}}>全部节点 <ArrowUpRight size={17} /></Link>
          </section>

          <section className="atlas-status" aria-labelledby="atlas-health">
            <h2 id="atlas-health">网络状态</h2>
            {data.node_count > 0 ? <div className="atlas-health-summary">
              <span className="atlas-health-figure"><strong>{data.online_count}</strong><small>/{data.node_count}</small></span>台正常
            </div> : <p>尚未登记节点</p>}
            {data.node_count > 0 && <div className="atlas-health-line" aria-hidden="true">
              {[data.online_count, data.degraded_count, data.offline_count].map((count, status) =>
                count > 0 && <i key={status} data-status={status} style={{ flexGrow: count }} />)}
            </div>}
            <div className="atlas-health-links">
              <Link to="/nodes" search={{ status: 'online' }}><i aria-hidden="true" />正常 {data.online_count}<ArrowUpRight size={13} /></Link>
              <Link to="/nodes" search={{ status: 'degraded' }}><i aria-hidden="true" />需关注 {data.degraded_count}<ArrowUpRight size={13} /></Link>
              <Link to="/nodes" search={{ status: 'offline' }}><i aria-hidden="true" />失联或待登记 {data.offline_count}<ArrowUpRight size={13} /></Link>
            </div>
          </section>
        </div>
        <AtlasView regions={data.regions} />
      </div>

      <div className="atlas-followup">
        <RegionOverview regions={data.regions} />
        <section className="atlas-attention" aria-labelledby="overview-attention">
          <header><h2 id="overview-attention" tabIndex={-1}>待办与告警</h2><Bell size={16} aria-hidden="true" /></header>
          <OverviewTasks data={data} operations={[...data.operations, ...(partialData?.items ?? [])]}
            nodes={hasDegraded ? attentionNodes.data : undefined} health={health.data}
            readError={!!(query.error || health.error || (hasDegraded && attentionNodes.error) || (hasPending && partial.error))} />
          <div className="atlas-queue">
            <div className="atlas-queue-block">
              <div className="flex items-center justify-between gap-2">
                <h3 className="atlas-queue-label">待处理告警</h3>
                <Link to="/alerts" search={{ status: 'open' }} className={sectionLink}>前往告警中心<ArrowRight size={14} /></Link>
              </div>
              {recentAlerts.length ? <ul className="divide-y">
                {recentAlerts.map(alert => {
                  const content = <>
                    <span className="min-w-0">
                      <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <span className={`text-xs font-semibold ${alert.severity === 'high' ? 'atlas-severity-high' : alert.severity === 'medium' ? 'atlas-severity-medium' : 'atlas-dim'}`}>{alert.severity === 'high' ? '高危' : alert.severity === 'medium' ? '关注' : '提示'}</span>
                        <span className="min-w-0 break-words font-medium">{alert.title}</span>
                      </span>
                      <span className="mt-0.5 line-clamp-1 text-xs atlas-dim">{alert.description}</span>
                    </span>
                    <ArrowRight size={14} className="shrink-0 atlas-dim group-hover:text-primary" />
                  </>
                  return <li key={alert.id}>
                    {alert.user_id ? (
                      <Link to="/users/$userId" params={{ userId: alert.user_id }} search={alert.category === 'subscription' || alert.category === 'subscription_leak' ? { user_view: 'access' } : {}} className={attentionLink}>{content}</Link>
                    ) : alert.node_id && (alert.category === 'certificate' || alert.category === 'config_sync') ? (
                      <Link to="/nodes/$nodeId" params={{ nodeId: alert.node_id }} search={{}} hash={alert.category === 'certificate' ? 'node-certificates' : 'node-sync'} className={attentionLink}>{content}</Link>
                    ) : (
                      <Link to="/alerts" search={{ status: 'open', q: alert.id }} className={attentionLink}>{content}</Link>
                    )}
                  </li>
                })}
              </ul> : <p className="py-3 text-sm atlas-dim">没有待处理告警。</p>}
              {recentAlerts.length > 0 && <p className="mt-1.5 text-xs atlas-dim">这里只显示最新 {recentAlerts.length} 条。</p>}
            </div>
            <div className="atlas-queue-block">
              <div className="flex items-center justify-between gap-2">
                <h3 className="atlas-queue-label">执行进度</h3>
                <Link to="/operations" search={{}} className={sectionLink}>查看操作记录<ArrowRight size={14} /></Link>
              </div>
              <p className="mt-1 text-sm atlas-dim">{hasPending ? `${data.pending_count} 项操作尚未结束` : '没有进行中的操作。'}</p>
              {hasPending && partial.error && <div className="mt-2 flex flex-wrap items-center gap-2 text-xs" role="alert">
                <span className="atlas-severity-medium">{partialData ? '部分完成列表未能刷新，以下为上次快照。' : '未能读取部分完成的操作。'}</span>
                <Button size="small" onClick={() => { void partial.refetch() }}>重试</Button>
              </div>}
              {hasPending && partial.isPending && <p className="mt-2 text-xs atlas-dim" role="status">正在读取部分完成的操作…</p>}
              {partialData && partialData.total > 0 && <>
                <div className="mt-2 flex flex-wrap items-center justify-between gap-x-2">
                  <span className="inline-flex items-center gap-1.5 text-xs font-medium atlas-severity-medium"><CircleAlert size={13} />部分完成 {partialData.total} 项</span>
                  <Link to="/operations" search={partialSearch} className={sectionLink}>筛选部分完成<ArrowRight size={14} /></Link>
                </div>
                <ul className="divide-y">
                  {partialData.items.filter(operation => operation.state === 'partial').slice(0, 2).map(operation => <li key={operation.id}>
                    <Link to="/operations/$operationId" params={{ operationId: operation.id }} search={partialSearch} className={attentionLink}>
                      <span className="min-w-0 break-words font-medium">{operationNames[operation.kind]} · {operation.subject}
                        <span className="mt-0.5 block text-xs font-normal atlas-dim">{operation.targets.length ? `${operation.targets.filter(target => target.state === 'verified').length}/${operation.targets.length} 个节点已验证` : '查看订阅状态和回执'}</span>
                      </span>
                      <ArrowRight size={14} className="shrink-0 atlas-dim group-hover:text-primary" />
                    </Link>
                  </li>)}
                </ul>
              </>}
            </div>
          </div>
        </section>
      </div>

      {costs.data?.has_configured && (
        <section className="panel p-5 space-y-3" aria-label="舰队成本与续费雷达">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="flex items-center gap-2 text-base font-semibold">
              <Coins size={16} className="text-primary" />
              <span>舰队成本与续费雷达</span>
            </h2>
            <div className="flex flex-wrap items-center gap-1.5">
              {costs.data.totals_by_currency.map(t => (
                <Tag key={t.currency} color="blue" className="!m-0 tabular-nums">
                  月均 {t.monthly_total.toFixed(2)} {t.currency}（{t.node_count} 台）
                </Tag>
              ))}
            </div>
          </div>
          {costs.data.upcoming_renewals.length > 0 && (
            <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/20 px-3 py-2 text-xs">
              <span className="font-medium text-foreground">30 天内待续费：</span>
              {costs.data.upcoming_renewals.map(item => (
                <Link key={item.node_id} to="/nodes/$nodeId" params={{ nodeId: item.node_id }} search={{}} className="no-underline">
                  <Tag color={typeof item.days_until_renew === 'number' && item.days_until_renew <= 7 && !item.auto_renew ? 'error' : 'warning'} className="!m-0 tabular-nums">
                    {item.name} · {item.renew_at}（{typeof item.days_until_renew === 'number' && item.days_until_renew < 0 ? `已超期 ${-item.days_until_renew} 天` : `剩 ${item.days_until_renew} 天`}）
                  </Tag>
                </Link>
              ))}
            </div>
          )}
          <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
            {costs.data.nodes.slice(0, 6).map(item => (
              <Link key={item.node_id} to="/nodes/$nodeId" params={{ nodeId: item.node_id }} search={{}} className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs hover:border-primary/50 transition-colors">
                <div className="min-w-0">
                  <div className="truncate font-medium text-foreground">{item.name}</div>
                  <div className="text-[11px] text-muted-foreground tabular-nums">
                    已用 {item.used_gib.toFixed(2)} GiB{item.cost_per_gib > 0 ? ` · ${item.cost_per_gib.toFixed(3)} ${item.currency}/GiB` : ''}
                  </div>
                </div>
                <div className="shrink-0 text-right tabular-nums">
                  {item.monthly_equivalent_cost > 0 && <div className="font-semibold text-foreground">{item.monthly_equivalent_cost.toFixed(2)} {item.currency}/月</div>}
                  {item.renew_at && <div className="text-[11px] text-muted-foreground">{item.renew_at}</div>}
                </div>
              </Link>
            ))}
          </div>
        </section>
      )}

      <section className="atlas-history" aria-labelledby="atlas-history">
        <header><h2 id="atlas-history"><Clock3 size={16} />最近操作</h2><Link to="/operations" search={{}}>全部记录 <ArrowUpRight size={15} /></Link></header>
        {data.operations.length ? <ol>{data.operations.map(operation => <li key={operation.id}>
          <Link to="/operations/$operationId" params={{ operationId: operation.id }} search={{}}>
            <time dateTime={operation.created_at}>{formatTime(operation.created_at)}</time>
            <span className="atlas-event-what"><strong>{operationNames[operation.kind] ?? '操作'}</strong> · {operation.subject}</span>
            <span>{operation.targets.length ? `${operation.targets.filter(target => target.state === 'verified').length}/${operation.targets.length} 个节点已验证` : '暂无节点回执'}</span>
            <StatusBadge status={operation.state} />
            <ArrowUpRight size={15} />
          </Link>
        </li>)}</ol> : <p>暂无操作记录。</p>}
      </section>
    </>}
  </div>
}
