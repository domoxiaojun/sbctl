import { Button, Progress } from 'antd'
import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Activity, ArrowDown, ArrowRight, ArrowUp, ArrowUpRight, Bell, CircleAlert, Globe2, ListChecks, RefreshCw } from 'lucide-react'
import { api } from '@/api/client'
import { DataState, PageHeader, StaleErrorBanner } from '@/components/business/common'
import { OperationProgress } from '@/components/business/operation-progress'
import { formatRate, formatTime, operationNames } from '@/lib/format'
import { useTimezone } from '@/lib/timezone'

const partialSearch = { status: 'partial' } as const
const partialPage = { ...partialSearch, page: 1, page_size: 8 }
function HealthDial({ online, degraded, offline, total }: { online: number; degraded: number; offline: number; total: number }) {
  const parts = [
    { percent: total > 0 ? online * 100 / total : 0, tone: '#bceeb2' },
    { percent: total > 0 ? degraded * 100 / total : 0, tone: '#f1ba76' },
    { percent: total > 0 ? offline * 100 / total : 0, tone: '#939b94' },
  ]
  const firstOffset = [0, parts[0].percent, parts[0].percent + parts[1].percent]
  return <div className="signal-dial">
    <svg aria-hidden="true" viewBox="0 0 200 200" fill="none" focusable="false">
      <circle cx="100" cy="100" r="98" stroke="#38473e" strokeDasharray="1 5" />
      <circle cx="100" cy="100" r="86" stroke="#3a463f" strokeWidth="7" />
      {parts.map(({ percent, tone }, i) => percent > 0 && <circle key={tone} cx="100" cy="100" r="86" pathLength="100"
        transform="rotate(-90 100 100)" stroke={tone} strokeWidth="7"
        strokeDasharray={percent === 100 ? '100 0' : `${Math.max(.2, percent - Math.min(1, percent * .25))} 100`}
        strokeDashoffset={-firstOffset[i]} />)}
      <circle cx="100" cy="100" r="72" stroke="#334039" />
    </svg>
    <div className="signal-dial-label"><span className="signal-dial-number">{online}<span>/{total}</span></span><span>节点运行正常</span></div>
  </div>
}

const attentionLink = 'group flex min-h-11 min-w-0 items-center justify-between gap-3 py-2.5 text-sm hover:text-primary'
const sectionLink = 'inline-flex min-h-9 shrink-0 items-center gap-1.5 text-xs font-medium text-primary hover:underline'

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
  const alerts = data?.alerts.filter(alert => alert.state === 'open') ?? []
  const recentAlerts = alerts.slice(0, 3)
  const partialData = hasPending ? partial.data : undefined
  const rateNodes = data?.rate_node_count
  const hasRate = rateNodes !== undefined && rateNodes > 0

  const refresh = () => {
    void query.refetch()
    if (hasPending) void partial.refetch()
  }

  return <div className="signal-overview">
    <div className="signal-title">
      <div>
        <p className="signal-kicker"><span aria-hidden="true" />NETWORK OPERATIONS</p>
        <PageHeader title="全局总览" description="看网络现在是否正常，找到需要处理的节点与操作。" />
      </div>
      {data && <div className="signal-snapshot">
        <span>快照 {formatTime(data.as_of, true)} · {tzLabel}</span>
        <Button aria-label="刷新总览" icon={<RefreshCw size={15} />} loading={query.isFetching || (hasPending && partial.isFetching)} onClick={refresh} />
      </div>}
    </div>
    {data && query.error && <StaleErrorBanner error={query.error} onRetry={refresh} />}
    {!data ? <DataState loading={query.isPending} error={query.error} retry={refresh} /> : <>
      <div className="signal-grid">
        <section className="signal-monitor" aria-labelledby="signal-monitor">
          <div className="signal-monitor-top">
            <h2 id="signal-monitor"><Activity size={16} />网络状态</h2>
            <Link to="/nodes" search={{}} className="signal-monitor-link">节点目录<ArrowUpRight size={16} /></Link>
          </div>
          <div className="signal-readout">
            <div className="signal-health">
              <HealthDial online={data.online_count} total={data.node_count} degraded={data.degraded_count} offline={data.offline_count} />
              <div className="signal-key">
                <Link to="/nodes" search={{ status: 'online' }}><i aria-hidden="true" />正常 {data.online_count}</Link>
                <Link to="/nodes" search={{ status: 'degraded' }}><i aria-hidden="true" />需关注 {data.degraded_count}</Link>
                <Link to="/nodes" search={{ status: 'offline' }}><i aria-hidden="true" />失联或待登记 {data.offline_count}</Link>
              </div>
            </div>
            <div className="metric-card signal-rate">
              <h3>实时总吞吐</h3>
              {hasRate ? <div className="signal-rate-values">
                <span><ArrowDown size={15} aria-label="下载" /><b>{formatRate(data.download_bps)}</b></span>
                <span><ArrowUp size={15} aria-label="上传" /><b>{formatRate(data.upload_bps)}</b></span>
              </div> : <p className="signal-no-rate">{data.fresh_node_count === 0 ? '暂无实时采样' : rateNodes === undefined ? '速率覆盖未知' : '等待下一次速率采样'}</p>}
              <p>采样覆盖 {data.fresh_node_count}/{data.node_count} 台{data.fresh_node_count > 0 && ` · ${data.active_connections} 活跃连接`}</p>
              {rateNodes !== undefined && rateNodes !== data.fresh_node_count && <p>速率覆盖 {rateNodes}/{data.node_count} 台</p>}
            </div>
          </div>
          <section className="signal-monitor-footer" aria-label="板块入口">
            <Link to="/usage" search={{}} className="signal-monitor-link">查看流量<ArrowUpRight size={16} /></Link>
            <Link to="/users" search={{}} className="signal-monitor-link">已启用用户 <strong>{data.user_count}</strong><ArrowUpRight size={16} /></Link>
          </section>
        </section>
        <section className="signal-queue panel" aria-labelledby="overview-attention">
          <header className="signal-section-head">
            <h2 id="overview-attention">待办与告警</h2>
            <span className="signal-section-index" aria-hidden="true">ACTIONS</span>
          </header>
          <div className="signal-queue-body">
            <div className="signal-queue-block">
              <div className="flex items-center justify-between gap-2">
                <h3 className="signal-queue-label"><Bell size={15} className="text-muted-foreground" />待处理告警</h3>
                <Link to="/alerts" search={{ status: 'open' }} className={sectionLink}>前往告警中心<ArrowRight size={14} /></Link>
              </div>
              {recentAlerts.length ? <ul className="divide-y">
                {recentAlerts.map(alert => <li key={alert.id}>
                  <Link to="/alerts" search={{ status: 'open', q: alert.id }} className={attentionLink}>
                    <span className="min-w-0">
                      <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <span className={`text-[11px] font-semibold ${alert.severity === 'high' ? 'text-destructive' : alert.severity === 'medium' ? 'text-warning' : 'text-muted-foreground'}`}>{alert.severity === 'high' ? '高危' : alert.severity === 'medium' ? '关注' : '提示'}</span>
                        <span className="min-w-0 break-words font-medium">{alert.title}</span>
                      </span>
                      <span className="mt-0.5 line-clamp-1 text-xs text-muted-foreground">{alert.description}</span>
                    </span>
                    <ArrowRight size={14} className="shrink-0 text-muted-foreground group-hover:text-primary" />
                  </Link>
                </li>)}
              </ul> : <p className="py-3 text-sm text-muted-foreground">没有待处理告警。</p>}
              {recentAlerts.length > 0 && <p className="mt-1.5 text-xs text-muted-foreground">这里只显示最新 {recentAlerts.length} 条。</p>}
            </div>
            <div className="signal-queue-block">
              <div className="flex items-center justify-between gap-2">
                <h3 className="signal-queue-label"><ListChecks size={15} className="text-muted-foreground" />执行进度</h3>
                <Link to="/operations" search={{}} className={sectionLink}>查看操作记录<ArrowRight size={14} /></Link>
              </div>
              <p className="mt-1 text-sm text-muted-foreground">{hasPending ? `${data.pending_count} 项操作尚未结束` : '没有进行中的操作。'}</p>
              {hasPending && partial.error && <div className="mt-2 flex flex-wrap items-center gap-2 text-xs" role="alert">
                <span className="text-warning">{partialData ? '部分完成列表未能刷新，以下为上次快照。' : '未能读取部分完成的操作。'}</span>
                <Button size="small" onClick={() => { void partial.refetch() }}>重试</Button>
              </div>}
              {hasPending && partial.isPending && <p className="mt-2 text-xs text-muted-foreground" role="status">正在读取部分完成的操作…</p>}
              {partialData && partialData.total > 0 && <>
                <div className="mt-2 flex flex-wrap items-center justify-between gap-x-2">
                  <span className="inline-flex items-center gap-1.5 text-xs font-medium text-warning"><CircleAlert size={13} />部分完成 {partialData.total} 项</span>
                  <Link to="/operations" search={partialSearch} className={sectionLink}>筛选部分完成<ArrowRight size={14} /></Link>
                </div>
                <ul className="divide-y">
                  {partialData.items.filter(operation => operation.state === 'partial').slice(0, 2).map(operation => <li key={operation.id}>
                    <Link to="/operations/$operationId" params={{ operationId: operation.id }} search={partialSearch} className={attentionLink}>
                      <span className="min-w-0 break-words font-medium">{operationNames[operation.kind]} · {operation.subject}
                        <span className="mt-0.5 block text-xs font-normal text-muted-foreground">{operation.targets.length ? `${operation.targets.filter(target => target.state === 'verified').length}/${operation.targets.length} 个节点已验证` : '查看订阅状态和回执'}</span>
                      </span>
                      <ArrowRight size={14} className="shrink-0 text-muted-foreground group-hover:text-primary" />
                    </Link>
                  </li>)}
                </ul>
              </>}
            </div>
          </div>
        </section>
      </div>

      <div className="signal-lower">
        <section className="panel" aria-labelledby="overview-regions">
          <header className="signal-section-head">
            <h2 id="overview-regions"><Globe2 size={17} />地区分布</h2>
            <Link to="/nodes" search={{}} className={sectionLink}>全部节点<ArrowRight size={14} /></Link>
          </header>
          {data.regions.length ? <ul className="divide-y px-4 sm:px-5">
            {data.regions.map(region => <li key={region.id}>
              <Link to="/nodes" search={{ region: region.id }} className="group flex min-h-11 items-center gap-3 py-2 text-sm hover:text-primary">
                <span className="signal-region-id">{region.id.toUpperCase()}</span>
                <span className="min-w-0 grow break-words font-medium">{region.name}</span>
                <span className="hidden w-16 shrink-0 sm:inline-block">
                  {region.node_count > 0 && <Progress aria-label={`${region.name} 运行正常比例`} size={['100%', 4]} status="normal" percent={100 * region.online_count / region.node_count} showInfo={false} />}
                </span>
                <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{region.online_count} / {region.node_count} 正常</span>
                <ArrowRight size={14} className="shrink-0 text-muted-foreground group-hover:text-primary" />
              </Link>
            </li>)}
          </ul> : <p className="px-5 py-4 text-sm text-muted-foreground">还没有已登记的节点。</p>}
        </section>
        <section className="panel" aria-labelledby="overview-recent">
          <header className="signal-section-head">
            <h2 id="overview-recent"><ListChecks size={17} />最近操作</h2>
            <Link to="/operations" search={{}} className={sectionLink}>全部记录<ArrowRight size={14} /></Link>
          </header>
          {data.operations.length > 0 ? data.operations.map(operation => <OperationProgress operation={operation} key={operation.id} />) : <p className="px-5 py-4 text-sm text-muted-foreground">暂无操作记录。</p>}
        </section>
      </div>
    </>}
  </div>
}
