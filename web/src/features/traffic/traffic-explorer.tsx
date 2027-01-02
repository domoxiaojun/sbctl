import { lazy, Suspense, useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button, Segmented, Tag, Tooltip } from 'antd'
import { AlertTriangle, ArrowUpRight, Download, Info, RefreshCw, RotateCcw, Search } from '@/shared/ui/icons'
import { api } from '@/api/client'
import { Input } from '@/shared/ui/input'
import { DataState, FilterSelect, StaleErrorBanner } from '@/shared/ui/common'
import { TrafficLedgerTable } from './protocol-traffic'
import { RankingList, TrafficRegionDistribution } from './traffic-rankings'
import { exactBytes, formatBytes, formatRate, formatTime, totalBytes } from '@/shared/lib/format'
import { sharePercent } from '@/shared/lib/connection-analysis'
import {
  calendarDate,
  dateError,
  downloadTrafficCsv,
  hourlyAllowed,
  knownTrafficNodes,
  trafficCsv,
  trafficProtocolLabel,
  trafficRankings,
  trafficTotals,
  trafficViewDateError,
  type TrafficFilters,
  type TrafficRank,
} from '@/shared/lib/traffic'

const TrafficTrend = lazy(() => import('./traffic-trend'))

const ledgerScopes = [
  { value: 'inbounds', label: '协议入口' },
  { value: 'outbounds', label: '出站分流' },
  { value: 'local', label: '本地用户' },
] as const

const scopeHints = {
  inbounds: '客户端至节点记上传，反向记下载；包含匿名、共享密码连接和运维探针。',
  outbounds: '按出站标签独立归档，用于核对直连与链式路由，不与协议入口相加。',
  local: '同一节点的同名用户合并；匿名和共享密码连接仅归属入口。',
}

function LedgerSearch({ q, scope, update }: {
  q?: string
  scope: NonNullable<TrafficFilters['scope']>
  update: (next: TrafficFilters) => void
}) {
  const externalQ = q ?? ''
  const [draftState, setDraftState] = useState<{ base: string; value: string } | null>(null)
  const [composing, setComposing] = useState(false)
  const draft = draftState && draftState.base === externalQ ? draftState.value : externalQ
  const setDraft = (value: string) => setDraftState({ base: externalQ, value })
  useEffect(() => {
    if (composing || draft === (q ?? '')) return
    const timer = window.setTimeout(() => update({ q: draft || undefined }), 250)
    return () => window.clearTimeout(timer)
  }, [composing, draft, q, update])
  return (
    <div className="relative min-w-0 flex-1 sm:max-w-56">
      <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" size={14} aria-hidden />
      <Input
        className="h-8 pl-8 text-xs"
        aria-label="搜索流量记录"
        maxLength={100}
        placeholder={scope === 'inbounds' ? '搜索入口、协议或端口' : scope === 'outbounds' ? '搜索出站标签' : '搜索本地用户名'}
        value={draft}
        onChange={event => setDraft(event.target.value)}
        onCompositionStart={() => setComposing(true)}
        onCompositionEnd={() => setComposing(false)}
      />
    </div>
  )
}

export function TrafficLedger({ search, update }: {
  search: TrafficFilters
  update: (next: TrafficFilters) => void
}) {
  const [refreshMessage, setRefreshMessage] = useState('')
  const [showPeriodDetails, setShowPeriodDetails] = useState(false)
  const scope = search.scope ?? 'inbounds'
  const dates = { from: search.from, to: search.to }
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
  const hasDetailFilters = !!(filters.q || filters.protocol || filters.outbound || filters.activity || filters.local_user)
  const hasAnyFilters = !!(hasDetailFilters || filters.node || dates.from || dates.to)
  const isClosedHistory = Boolean(dates.to && dates.to < calendarDate())

  const query = useQuery({
    queryKey: ['traffic', filters],
    queryFn: ({ signal }) => api.traffic(filters, signal),
    enabled: !error,
    refetchInterval: isClosedHistory ? false : 10_000,
  })
  const needsCatalog = !!(filters.q || filters.node || filters.protocol || filters.outbound || filters.activity || filters.local_user || scope !== 'inbounds')
  const catalog = useQuery({
    queryKey: ['traffic-catalog', dates.from, dates.to],
    queryFn: ({ signal }) => api.traffic(dates, signal),
    enabled: !error && needsCatalog,
    staleTime: 60_000,
  })

  // Live throughput pulse tile (Plausible / Remnawave pattern)
  const liveQuery = useQuery({
    queryKey: ['traffic-live-pulse', search.node ?? ''],
    queryFn: ({ signal }) => api.trafficLive(search.node, signal),
    refetchInterval: 10_000,
    staleTime: 5_000,
  })

  // Managed users top card embedded directly in overview
  const managedUsersDateErr = trafficViewDateError(dates.from, dates.to, 'managed-users')
  const managedUsersQuery = useQuery({
    queryKey: ['traffic-managed-users-top', { node: search.node, from: dates.from, to: dates.to }],
    queryFn: ({ signal }) => api.managedUserTraffic({ node: search.node, from: dates.from, to: dates.to }, signal),
    enabled: !managedUsersDateErr,
    staleTime: 30_000,
  })

  const options = (needsCatalog ? catalog.data?.nodes : undefined) ?? query.data?.nodes ?? []
  const filteredNodes = options.filter(node => !filters.node || filters.node.split(',').includes(node.id))
  const protocols = [...new Set([...filteredNodes.flatMap(node => node.inbounds.map(row => row.protocol)), ...(filters.protocol ? [filters.protocol] : [])])].sort()
  const outbounds = [...new Set([...filteredNodes.flatMap(node => node.outbounds.map(row => row.tag)), ...(filters.outbound ? [filters.outbound] : [])])].sort()

  const report = query.data
  const nodes = report ? knownTrafficNodes(report) : []
  const rows = scope === 'inbounds'
    ? nodes.flatMap(node => node.inbounds)
    : scope === 'outbounds'
      ? nodes.flatMap(node => node.outbounds)
      : nodes.flatMap(node => node.local_users)
  const sum = trafficTotals(rows)
  const sumTotal = totalBytes(sum)
  const upPct = nodes.length && BigInt(sumTotal) > 0n ? sharePercent(BigInt(sum.upload_bytes), BigInt(sumTotal)) : 0
  const period = !!(dates.from && dates.to)
  const sampled = nodes.map(node => node.quality.sampled_at).filter((stamp): stamp is string => !!stamp).sort()[0]
  const incompletePeriod = period && !!report?.periods.some(p => p.status !== 'complete')
  const unavailablePeriod = period && !!report?.periods.some(p => p.status === 'unavailable')
  const issuePeriods = period ? (report?.periods.filter(p => p.status !== 'complete') ?? []) : []
  const currentScopeLabel = ledgerScopes.find(item => item.value === scope)?.label ?? '协议入口'

  const live = liveQuery.data
  const liveTotalBps = live ? live.upload_bps + live.download_bps : 0
  const liveHasRate = Boolean(live && (live.rate_node_count ?? live.fresh_node_count) > 0)

  const change = (next: TrafficFilters) => {
    setRefreshMessage('')
    update(next)
  }
  const refresh = async () => {
    const before = JSON.stringify([query.data?.nodes, query.data?.trend])
    const result = await query.refetch()
    void managedUsersQuery.refetch()
    void liveQuery.refetch()
    if (result.error) {
      setRefreshMessage('刷新失败，请重试。')
      return
    }
    setRefreshMessage(before === JSON.stringify([result.data?.nodes, result.data?.trend]) ? '已是最新快照' : '统计已更新')
  }
  const exportCsv = () => {
    if (report) downloadTrafficCsv(trafficCsv(report, scope), `sbctl-traffic-${scope}-${period ? `${dates.from}_${dates.to}` : 'all'}.csv`)
  }

  const rankings = report ? trafficRankings(report, scope) : { nodes: [], identities: [] }
  const secondaryTitle = scope === 'local' ? '本地用户用量排行' : scope === 'outbounds' ? '出站分流用量排行' : '协议用量排行'
  const managedUserRanks: TrafficRank[] = (managedUsersQuery.data?.rows ?? []).map(u => ({
    id: u.user_id,
    name: u.name || u.user_id,
    upload_bytes: u.upload_bytes,
    download_bytes: u.download_bytes,
    filter: { user_id: u.user_id },
  }))
  const managedUserMap = new Map((managedUsersQuery.data?.rows ?? []).map(u => [u.user_id, u]))

  return (
    <div className="traffic-ledger-view min-w-0 space-y-6">
      {error && <p role="alert" className="notice notice-warning">{error}</p>}

      {(filters.protocol || filters.outbound || filters.local_user || filters.activity || filters.q) && (
        <div className="flex flex-wrap items-center gap-1.5 rounded-lg bg-[var(--surface-well)] px-3 py-2 text-xs">
          <span className="text-muted-foreground">当前筛选：</span>
          {filters.q && (
            <Tag closable onClose={() => change({ q: undefined })}>
              关键词：{filters.q}
            </Tag>
          )}
          {filters.protocol && (
            <Tag closable onClose={() => change({ protocol: undefined })} color="blue">
              协议：{trafficProtocolLabel(filters.protocol)}
            </Tag>
          )}
          {filters.outbound && (
            <Tag closable onClose={() => change({ outbound: undefined })} color="blue">
              出站：{filters.outbound}
            </Tag>
          )}
          {filters.local_user && (
            <Tag closable onClose={() => change({ local_user: undefined })} color="blue">
              本地用户：{filters.local_user}
            </Tag>
          )}
          {filters.activity && (
            <Tag closable onClose={() => change({ activity: undefined })}>
              状态：{filters.activity === 'active' ? '仅活跃记录' : '仅已移除'}
            </Tag>
          )}
          <button
            type="button"
            onClick={() => change({ q: undefined, protocol: undefined, outbound: undefined, local_user: undefined, activity: undefined })}
            className="ml-auto text-xs font-medium text-[var(--link)] hover:underline"
          >
            清除筛选
          </button>
        </div>
      )}

      {!error && (report ? (
        <>
          <StaleErrorBanner error={query.error} onRetry={() => { void refresh() }} />

          {/* 4 格核心 KPI：去框化中性表面，外间距 16px > 内边距 12px */}
          <section aria-label="筛选结果汇总" className="space-y-4">
            <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
              <button
                type="button"
                onClick={() => change({ traffic_view: 'live' })}
                className="kpi-tile group p-3 text-left"
                data-accent="emerald"
              >
                <div className="flex items-center justify-between text-xs text-muted-foreground">
                  <span className="inline-flex items-center gap-1.5">
                    <span className="status-dot" data-tone={liveHasRate ? 'ok' : 'idle'} />
                    <span>实时速率</span>
                  </span>
                  <span className="inline-flex items-center gap-0.5 text-xs text-[var(--link)] opacity-85 group-hover:opacity-100">
                    <span>监控</span> <ArrowUpRight size={12} />
                  </span>
                </div>
                <div className="numeric mt-1.5 text-xl font-semibold text-foreground sm:text-2xl">
                  {liveHasRate ? formatRate(liveTotalBps) : '—'}
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-x-2 text-xs text-muted-foreground tabular-nums">
                  {liveHasRate && live ? (
                    <>
                      <span>↑{formatRate(live.upload_bps)}</span>
                      <span>↓{formatRate(live.download_bps)}</span>
                      <span>{`· ${live.active_connections} 连接`}</span>
                    </>
                  ) : (
                    <span>等待数据上报</span>
                  )}
                </div>
              </button>

              <div className="kpi-tile p-3" data-accent="primary">
                <div className="flex items-center justify-between gap-1 text-xs text-muted-foreground">
                  <span className="inline-flex items-center gap-1">
                    <span>{period ? '区间合计' : '累计合计'}</span>
                    {!period && (
                      <Tooltip title="当前为全部累计视图；下方柱状图按所选粒度仅展示近期窗口，切换至「近 7 天」或「本月」即可完全同口径对齐。">
                        <Info size={12} className="text-muted-foreground/80" />
                      </Tooltip>
                    )}
                  </span>
                  {period && incompletePeriod && (
                    <button
                      type="button"
                      onClick={() => setShowPeriodDetails(prev => !prev)}
                      className="inline-flex items-center gap-1 text-xs font-medium text-warning hover:underline"
                    >
                      <AlertTriangle size={12} />
                      <span>{unavailablePeriod ? '部分无明细' : '不完整'}</span>
                    </button>
                  )}
                </div>
                <div
                  title={nodes.length ? exactBytes(sumTotal) : undefined}
                  className="numeric mt-1.5 break-words text-xl font-semibold text-foreground sm:text-2xl"
                >
                  {nodes.length ? formatBytes(sumTotal) : '—'}
                </div>
                {nodes.length > 0 && BigInt(sumTotal) > 0n ? (
                  <div className="mt-2 flex h-1 overflow-hidden rounded-full bg-[var(--track-bg)]" aria-hidden>
                    <span style={{ width: `${upPct}%`, background: 'var(--chart-2)' }} />
                    <span style={{ width: `${Math.max(0, 100 - upPct)}%`, background: 'var(--chart-1)' }} />
                  </div>
                ) : (
                  <div className="mt-1 text-xs text-muted-foreground">{`${rows.length} 条记录`}</div>
                )}
              </div>

              <div className="kpi-tile p-3" data-accent="cyan">
                <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                  <i className="legend-dot upload" />
                  <span>{period ? '区间上传' : '累计上传'}</span>
                </div>
                <div
                  title={nodes.length ? exactBytes(sum.upload_bytes) : undefined}
                  className="numeric mt-1.5 break-words text-xl font-semibold text-foreground sm:text-2xl"
                >
                  {nodes.length ? formatBytes(sum.upload_bytes) : '—'}
                </div>
                <div className="mt-1 text-xs text-muted-foreground tabular-nums">
                  {nodes.length > 0 && BigInt(sumTotal) > 0n ? `占比 ${upPct}%` : '—'}
                </div>
              </div>

              <div className="kpi-tile p-3" data-accent="slate">
                <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                  <i className="legend-dot download" />
                  <span>{period ? '区间下载' : '累计下载'}</span>
                </div>
                <div
                  title={nodes.length ? exactBytes(sum.download_bytes) : undefined}
                  className="numeric mt-1.5 break-words text-xl font-semibold text-foreground sm:text-2xl"
                >
                  {nodes.length ? formatBytes(sum.download_bytes) : '—'}
                </div>
                <div className="mt-1 text-xs text-muted-foreground tabular-nums">
                  {nodes.length > 0 && BigInt(sumTotal) > 0n ? `占比 ${(100 - upPct).toFixed(1)}%` : '—'}
                </div>
              </div>
            </div>

            {period && issuePeriods.length > 0 && (
              <div className="rounded-lg bg-[var(--warning-bg)] px-3 py-2.5 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 font-medium text-warning">
                    <AlertTriangle size={13} className="shrink-0" />
                    <span>{`当前区间有 ${issuePeriods.length} 台节点明细不完整或暂无日期记录（缺失节点不按零流量统计）`}</span>
                  </span>
                  <button
                    type="button"
                    onClick={() => setShowPeriodDetails(prev => !prev)}
                    className="font-medium text-[var(--link)] hover:underline whitespace-nowrap"
                  >
                    {showPeriodDetails ? '收起节点明细' : '查看节点明细'}
                  </button>
                </div>
                {showPeriodDetails && (
                  <div className="mt-2 space-y-1 border-t border-[var(--warning-border)] pt-2 text-muted-foreground">
                    {report.periods.map(p => (
                      <p key={p.node_id}>
                        <strong className="font-medium text-foreground">
                          {report.nodes.find(n => n.id === p.node_id)?.name ?? p.node_id}
                        </strong>
                        ：{p.status === 'unavailable' ? '该时段无日期明细，不能按零流量判断。' : p.status === 'partial' ? '当前显示已记录部分。' : '该时段记录完整。'}
                        {' '}明细起点：{formatTime(p.history_started_at, true)}。
                      </p>
                    ))}
                  </div>
                )}
              </div>
            )}
          </section>

          {/* 主趋势柱状图 */}
          <Suspense fallback={<DataState loading />}>
            <TrafficTrend
              report={report}
              onSelect={(from, to) => change({ from, to })}
              onGranularity={value => change({ granularity: value === 'day' ? undefined : value })}
              hourlyDisabled={hourlyDisabled}
            />
          </Suspense>

          {/* 核心多维排行：节点 Top + 授权用户 Top */}
          <div className="grid min-w-0 gap-6 lg:grid-cols-2">
            <RankingList
              title="节点用量排行"
              rows={rankings.nodes}
              onSelect={change}
            />
            <RankingList
              title="授权用户用量 Top"
              rows={managedUserRanks}
              onSelect={filter => change({ user_id: filter.user_id })}
              emptyText={managedUsersDateErr ? '授权用户排行仅支持 90 天以内区间。' : '当前范围内暂无已归属的授权用户流量。'}
              headerExtra={
                <button
                  type="button"
                  onClick={() => change({ traffic_view: 'managed-users' })}
                  className="inline-flex items-center gap-0.5 text-xs font-medium text-[var(--link)] hover:underline"
                >
                  <span>{`全部用户 (${managedUsersQuery.data?.total_users ?? 0})`}</span> <ArrowUpRight size={12} />
                </button>
              }
              badgeFor={row => {
                const u = managedUserMap.get(row.id)
                if (!u?.quota_state || u.quota_state === 'unconfigured' || u.quota_state === 'normal') return null
                return (
                  <Tag color={u.quota_state === 'exceeded' ? 'red' : 'orange'}>
                    {u.quota_state === 'exceeded' ? '已超额' : '预警'}
                  </Tag>
                )
              }}
            />
          </div>

          {/* 协议 / 出站 / 本地用户分布 + 地区分布双栏并排 */}
          <div className="traffic-secondary-grid grid min-w-0 items-start gap-6 lg:grid-cols-2">
            <RankingList
              title={secondaryTitle}
              rows={rankings.identities}
              onSelect={change}
              headerExtra={
                <Segmented
                  size="small"
                  aria-label="排行维度"
                  value={scope}
                  onChange={value => {
                    const nextScope = value as NonNullable<TrafficFilters['scope']>
                    if (scope !== nextScope) change({ scope: nextScope, q: undefined, protocol: undefined, outbound: undefined, local_user: undefined })
                  }}
                  options={[...ledgerScopes]}
                />
              }
            />
            <TrafficRegionDistribution report={report} scope={scope} />
          </div>

          {/* 底部用量明细：承接上方统一维度切换，去除重复 Segmented */}
          <section className="panel min-w-0 overflow-hidden" aria-label="用量明细">
            <div className="panel-header-band space-y-2.5 px-4 py-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div className="flex flex-wrap items-center gap-2">
                    <h2 className="text-sm font-semibold">用量明细</h2>
                    <span className="protocol-tag">{currentScopeLabel}</span>
                    <span className="text-xs text-muted-foreground tabular-nums">{`共 ${rows.length} 条`}</span>
                    <span role="status" className="text-xs text-muted-foreground">
                      · {refreshMessage || (sampled ? `最早采样 ${formatTime(sampled, true)}` : '等待快照')}
                    </span>
                  </div>
                  <p className="mt-0.5 text-xs text-muted-foreground">{scopeHints[scope]}</p>
                </div>
                <div className="flex flex-wrap items-center gap-1">
                  <Button
                    size="small"
                    type="text"
                    icon={<ArrowUpRight size={13} />}
                    onClick={() => change({ traffic_view: 'connections' })}
                  >
                    历史连接
                  </Button>
                  {hasAnyFilters && (
                    <Button
                      size="small"
                      type="text"
                      icon={<RotateCcw size={13} />}
                      onClick={() => change({ q: undefined, node: undefined, protocol: undefined, outbound: undefined, activity: undefined, local_user: undefined, from: undefined, to: undefined, sort: undefined, granularity: undefined })}
                    >
                      重置筛选
                    </Button>
                  )}
                  <Button
                    size="small"
                    type="text"
                    icon={<Download size={14} />}
                    disabled={!rows.length || !!error}
                    onClick={exportCsv}
                  >
                    导出 CSV
                  </Button>
                  <Button
                    size="small"
                    type="text"
                    icon={<RefreshCw size={14} className={query.isFetching ? 'animate-spin motion-reduce:animate-none' : ''} />}
                    disabled={query.isFetching || !!error}
                    onClick={() => { void refresh() }}
                  >
                    刷新统计
                  </Button>
                </div>
              </div>

              <div className="traffic-ledger-filters flex flex-wrap items-center gap-2">
                <div className="flex w-full min-w-0 flex-wrap items-center gap-2 sm:w-auto sm:flex-1">
                  <LedgerSearch key={scope} q={search.q} scope={scope} update={update} />
                  {scope === 'inbounds' && (
                    <div className="min-w-0 flex-1 sm:w-32 sm:flex-none">
                      <FilterSelect
                        label="筛选协议"

                        value={search.protocol ?? 'all'}
                        onChange={value => change({ protocol: value === 'all' ? undefined : value })}
                        options={[
                          { value: 'all', label: '全部协议' },
                          ...protocols.map(p => ({ value: p, label: trafficProtocolLabel(p) })),
                        ]}
                      />
                    </div>
                  )}
                  {scope === 'outbounds' && (
                    <div className="min-w-0 flex-1 sm:w-32 sm:flex-none">
                      <FilterSelect
                        label="筛选出站"

                        value={search.outbound ?? 'all'}
                        onChange={value => change({ outbound: value === 'all' ? undefined : value })}
                        options={[
                          { value: 'all', label: '全部出站' },
                          ...outbounds.map(tag => ({ value: tag, label: tag })),
                        ]}
                      />
                    </div>
                  )}
                  <div className="min-w-0 flex-1 sm:w-32 sm:flex-none">
                    <FilterSelect
                      label="筛选记录状态"

                      value={search.activity ?? 'all'}
                      onChange={value => change({ activity: value === 'all' ? undefined : value })}
                      options={[
                        { value: 'all', label: '当前与历史' },
                        { value: 'active', label: '仅活跃记录' },
                        { value: 'removed', label: '仅已移除' },
                      ]}
                    />
                  </div>
                </div>
              </div>
              {needsCatalog && catalog.isError && (
                <p className="text-xs text-muted-foreground">
                  筛选项暂未更新。
                  <button type="button" className="ml-1 text-[var(--link)] hover:underline" onClick={() => { void catalog.refetch() }}>重试</button>
                </p>
              )}
            </div>
            <TrafficLedgerTable key={scope} nodes={nodes} scope={scope} sort={search.sort} from={dates.from} to={dates.to} />
          </section>
        </>
      ) : (
        <DataState loading={query.isPending} error={query.error} retry={() => { void refresh() }} />
      ))}
    </div>
  )
}
