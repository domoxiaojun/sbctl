import type { ReactNode } from 'react'
import { Button, Progress } from 'antd'
import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Activity, ArrowDown, ArrowDownUp, ArrowRight, ArrowUp, Bell, CircleAlert, ListChecks, RefreshCw, Server, Users } from 'lucide-react'
import { api } from '@/api/client'
import { DataState, PageHeader, StaleErrorBanner } from '@/components/business/common'
import { OperationProgress } from '@/components/business/operation-progress'
import { formatRate, formatTime, operationNames } from '@/lib/format'
import { useTimezone } from '@/lib/timezone'

const partialSearch = { status: 'partial' } as const
const partialPage = { ...partialSearch, page: 1, page_size: 8 }
const shortcuts = [
  { to: '/nodes', label: '节点与协议', icon: Server },
  { to: '/users', label: '用户与授权', icon: Users },
  { to: '/usage', label: '流量统计', icon: ArrowDownUp },
] as const

function Metric({ label, icon, value, children }: { label: string; icon: ReactNode; value: ReactNode; children: ReactNode }) {
  return <div className="metric-card min-w-0 rounded-none bg-card p-4 sm:p-5">
    <div className="flex items-center gap-2 text-xs font-medium text-muted-foreground">{icon}{label}</div>
    <div className="my-2 min-h-7 break-words text-lg font-semibold leading-tight tabular-nums sm:text-2xl">{value}</div>
    <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted-foreground">{children}</div>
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

  return <>
    <PageHeader title="全局总览" description="先处理待办，再查看节点状态和流量采样。" />
    {data && query.error && <StaleErrorBanner error={query.error} onRetry={refresh} />}
    {!data ? <DataState loading={query.isPending} error={query.error} retry={refresh} /> : <>
      <section className="panel mb-5" aria-labelledby="overview-attention">
        <header className="flex min-w-0 items-center justify-between gap-3 border-b px-4 py-3 sm:px-5">
          <div className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-3 gap-y-0.5">
            <h2 id="overview-attention">待办与告警</h2>
            <span className="text-xs text-muted-foreground">快照 {formatTime(data.as_of, true)} · {tzLabel}</span>
          </div>
          <Button aria-label="刷新总览" size="small" icon={<RefreshCw size={14} />} loading={query.isFetching || (hasPending && partial.isFetching)} onClick={refresh}><span className="hide-small">刷新</span></Button>
        </header>
        <div className="grid min-w-0 divide-y md:grid-cols-2 md:divide-x md:divide-y-0">
          <div className="min-w-0 p-4 sm:px-5">
            <div className="flex items-center justify-between gap-2">
              <h3 className="flex items-center gap-2"><Bell size={16} className="text-muted-foreground" />待处理告警</h3>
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
          <div className="min-w-0 p-4 sm:px-5">
            <div className="flex items-center justify-between gap-2">
              <h3 className="flex items-center gap-2"><ListChecks size={16} className="text-muted-foreground" />执行进度</h3>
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

      <section className="panel mb-5" aria-label="运行摘要">
        <div className="grid grid-cols-2 gap-px bg-border md:grid-cols-4">
          <Metric label="已登记节点" icon={<Server size={15} />} value={data.node_count}>
            <span>{data.regions.length} 个地区</span>
          </Metric>
          <Metric label="运行正常" icon={<Activity size={15} />} value={data.online_count}>
            <span>{data.degraded_count} 需关注</span><span>{data.offline_count} 失联或待登记</span>
          </Metric>
          <Metric label="实时总吞吐" icon={<ArrowDownUp size={15} />} value={hasRate ?
            <span className="inline-flex items-center gap-1"><ArrowDown size={16} aria-label="下载" />{formatRate(data.download_bps)}</span> :
            <span className="text-sm font-medium">{data.fresh_node_count === 0 ? '暂无实时采样' : rateNodes === undefined ? '速率覆盖未知' : '等待下一次速率采样'}</span>}>
            {hasRate && <span className="inline-flex items-center gap-1 tabular-nums"><ArrowUp size={13} aria-label="上传" />{formatRate(data.upload_bps)}</span>}
            {data.fresh_node_count > 0 && <span>{data.active_connections} 活跃连接</span>}
            <span>采样覆盖 {data.fresh_node_count}/{data.node_count} 台</span>
            {rateNodes !== undefined && rateNodes !== data.fresh_node_count && <span>速率覆盖 {rateNodes}/{data.node_count} 台</span>}
          </Metric>
          <Metric label="已启用用户" icon={<Users size={15} />} value={data.user_count}>
            <Link to="/users" search={{}} className="font-medium text-primary hover:underline">管理授权</Link>
          </Metric>
        </div>
        <section className="flex flex-wrap gap-x-5 gap-y-1 border-t px-4 py-1 sm:px-5" aria-label="板块入口">
            {shortcuts.map(({ to, label, icon: Icon }) => <Link key={to} to={to} search={{}} className={sectionLink}><Icon size={14} />{label}<ArrowRight size={13} /></Link>)}
        </section>
      </section>

      <div className="grid gap-5 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.25fr)]">
        <section className="panel" aria-labelledby="overview-regions">
          <header className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2 sm:px-5">
            <h2 id="overview-regions">地区分布</h2>
            <Link to="/nodes" search={{}} className={sectionLink}>全部节点<ArrowRight size={14} /></Link>
          </header>
          {data.regions.length ? <ul className="divide-y px-4 sm:px-5">
            {data.regions.map(region => <li key={region.id}>
              <Link to="/nodes" search={{ region: region.id }} className="group flex min-h-11 items-center gap-3 py-2 text-sm hover:text-primary">
                <span className="min-w-[2.2rem] shrink-0 rounded border bg-muted px-1.5 py-0.5 text-center text-[11px] tracking-wide text-muted-foreground">{region.id.toUpperCase()}</span>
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
          <header className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2 sm:px-5">
            <h2 id="overview-recent">最近操作</h2>
            <Link to="/operations" search={{}} className={sectionLink}>全部记录<ArrowRight size={14} /></Link>
          </header>
          {data.operations.length > 0 ? data.operations.map(operation => <OperationProgress operation={operation} key={operation.id} />) : <p className="px-5 py-4 text-sm text-muted-foreground">暂无操作记录。</p>}
        </section>
      </div>
    </>}
  </>
}
