import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { Button, Progress, Segmented, Tag } from 'antd'
import { ArrowLeft, ArrowUpRight, ChevronDown, ChevronUp, Globe, Layers, Network, RefreshCw, Route, Server, User } from '@/shared/ui/icons'
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from 'recharts'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { ChartContainer, ChartTooltip, type ChartConfig } from '@/shared/ui/chart'
import { exactBytes, formatBytes, formatTime, usageChartScale } from '@/shared/lib/format'
import { fetchAllNodes } from '@/shared/lib/grants'
import { sharePercent } from '@/shared/lib/connection-analysis'
import { calendarDate, formatSelectedNodes, hourlyAllowed, parseSelectedNodes, type TrafficFilters } from '@/shared/lib/traffic'
import { DataState, StaleErrorBanner } from '@/shared/ui/common'
import type { NodeRef } from './traffic-context'
import { TrafficDatePicker } from './traffic-date-picker'

const chartConfig = {
  upload: { label: '上传', color: 'var(--chart-2)' },
  download: { label: '下载', color: 'var(--chart-1)' },
} satisfies ChartConfig

function BucketListCard({
  title,
  icon,
  items,
  emptyText,
  onClickItem,
}: {
  title: string
  icon: React.ReactNode
  items: Schema['UserTrafficBucket'][]
  emptyText: string
  onClickItem?: (item: Schema['UserTrafficBucket']) => void
}) {
  const [expanded, setExpanded] = useState(false)
  const maxBytes = items.length ? BigInt(items[0].total_bytes) : 0n
  const visible = expanded ? items : items.slice(0, 8)
  return (
    <section className="min-w-0 overflow-hidden rounded-xl border bg-card p-4" aria-label={title}>
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-sm font-semibold">
          {icon}
          <span>{title}</span>
        </div>
        <span className="text-xs text-muted-foreground">{items.length} 项</span>
      </div>
      {items.length ? (
        <>
          <ol className="divide-y">
            {visible.map((item, idx) => {
            const tot = BigInt(item.total_bytes)
            const widthPct = maxBytes > 0n ? Number(tot * 10000n / maxBytes) / 100 : 0
            const upPct = tot > 0n ? Number(BigInt(item.upload_bytes) * 10000n / tot) / 100 : 0
            const inner = (
              <>
                <span className="flex items-center gap-2">
                  <span className={`w-4 shrink-0 text-center text-xs tabular-nums ${idx < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                    {idx + 1}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-sm font-medium">{item.label}</span>
                  <strong className="numeric shrink-0 text-sm" title={exactBytes(item.total_bytes)}>
                    {formatBytes(item.total_bytes)}
                  </strong>
                  <span className="w-10 shrink-0 text-right text-xs text-muted-foreground tabular-nums">
                    {item.share_percent.toFixed(1)}%
                  </span>
                  {onClickItem && <ArrowUpRight size={13} className="shrink-0 text-muted-foreground" />}
                </span>
                <span className="mt-1.5 ml-6 block h-1.5 overflow-hidden rounded-full bg-muted/70">
                  <span className="flex h-full overflow-hidden rounded-full" style={{ width: `${widthPct}%` }}>
                    <span style={{ width: `${upPct}%`, background: 'var(--chart-2)' }} />
                    <span style={{ width: `${Math.max(0, 100 - upPct)}%`, background: 'var(--chart-1)' }} />
                  </span>
                </span>
                <span className="mt-1 ml-6 flex flex-wrap gap-x-3 text-[11px] text-muted-foreground tabular-nums">
                  <span>↑ {formatBytes(item.upload_bytes)}</span>
                  <span>↓ {formatBytes(item.download_bytes)}</span>
                  {item.connections > 0 && <span>{item.connections.toLocaleString()} 连接</span>}
                </span>
              </>
            )
            return (
              <li key={item.key}>
                {onClickItem ? (
                  <button
                    type="button"
                    onClick={() => onClickItem(item)}
                    className="w-full rounded-md px-1.5 py-2 text-left transition-colors hover:bg-muted/60"
                  >
                    {inner}
                  </button>
                ) : (
                  <div className="px-1.5 py-2">{inner}</div>
                )}
              </li>
            )
          })}
          </ol>
          {items.length > 8 && (
            <button
              type="button"
              onClick={() => setExpanded(prev => !prev)}
              className="mt-2 inline-flex items-center gap-1 text-xs font-medium text-primary hover:underline"
            >
              {expanded ? <><ChevronUp size={13} />收起</> : <><ChevronDown size={13} />展开全部 {items.length} 项</>}
            </button>
          )}
        </>
      ) : (
        <p className="py-6 text-sm text-muted-foreground">{emptyText}</p>
      )}
    </section>
  )
}

export function TrafficUserScopeView({
  userId,
  search,
  nodes,
  update,
  embedded = false,
  headerExtra,
}: {
  userId: string
  search: TrafficFilters
  nodes: NodeRef[]
  update: (next: TrafficFilters) => void
  embedded?: boolean
  headerExtra?: React.ReactNode
}) {
  const [granularity, setGranularity] = useState<'day' | 'hour'>('day')
  const [mountNow] = useState(() => Date.now())
  const canHourly = hourlyAllowed(search.from, search.to)
  const effectiveGran: 'day' | 'hour' = granularity === 'hour' && canHourly ? 'hour' : 'day'
  const selectedNodes = parseSelectedNodes(search.node)
  const hourlyCutoffDay = calendarDate(mountNow - 14 * 86_400_000)
  const hourlyOlderThanRetention = effectiveGran === 'hour' && Boolean(search.from && search.from < hourlyCutoffDay)

  const userQuery = useQuery({
    queryKey: ['user', userId],
    queryFn: ({ signal }) => api.user(userId, signal),
    staleTime: 30_000,
  })

  const detailParams = {
    granularity: effectiveGran,
    days: search.from && search.to ? undefined : (effectiveGran === 'hour' ? 2 : 30),
    from: search.from || undefined,
    to: search.to || undefined,
    nodes: selectedNodes.length ? selectedNodes.join(',') : undefined,
  }

  const detailQuery = useQuery({
    queryKey: ['traffic-user-detail', userId, detailParams],
    queryFn: ({ signal }) => api.userTraffic(userId, detailParams, signal),
    staleTime: 15_000,
  })

  const user = userQuery.data
  const detail = detailQuery.data
  const authorizedNodeIds: string[] = [...new Set([
    ...(user?.active_endpoints ?? []).map(ep => ep.node_id),
    ...(user?.direct_grants ?? []).map(g => g.node_id),
    ...(detail?.nodes ?? []).map(n => n.key),
  ].filter(Boolean))]
  const nodeNameMap = new Map(nodes.map(n => [n.id, n.name]))

  const isExactAuthorized = authorizedNodeIds.length > 0 &&
    selectedNodes.length === authorizedNodeIds.length &&
    authorizedNodeIds.every(id => selectedNodes.includes(id))

  const toggleNodeChip = (nid: string) => {
    const next = selectedNodes.includes(nid)
      ? selectedNodes.filter(id => id !== nid)
      : [...selectedNodes, nid]
    update({ node: formatSelectedNodes(next) })
  }

  const summary = detail?.summary
  const sumTotal = summary?.total_bytes ?? '0'
  const sumUp = summary?.upload_bytes ?? '0'
  const sumDown = summary?.download_bytes ?? '0'
  const upPct = BigInt(sumTotal) > 0n ? sharePercent(BigInt(sumUp), BigInt(sumTotal)) : 0
  const series = detail?.series ?? []
  const scale = usageChartScale(series)
  const chartData = series.map(p => ({
    ...p,
    upload: scale.value(p.upload_bytes),
    download: scale.value(p.download_bytes),
  }))

  const quotaHasLimit = user && user.quota_state && user.quota_state !== 'unconfigured'

  return (
    <div className="min-w-0 space-y-4">
      {/* 单用户身份与全订阅/多节点快捷切换条 */}
      <section className="rounded-xl border bg-card p-4" aria-label="单用户统计范围">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="inline-flex h-7 w-7 items-center justify-center rounded-full bg-primary/10 text-primary">
                <User size={15} />
              </span>
              <h2 className="text-base font-semibold">
                {user?.display_name || detail?.display_name || userId}
              </h2>
              <span className="font-mono text-xs text-muted-foreground">{userId}</span>
              {user?.status && (
                <Tag color={user.status === 'active' ? 'green' : 'default'} className="!m-0 !text-[11px]">
                  {user.status === 'active' ? '已启用' : '已禁用'}
                </Tag>
              )}
              <Tag color="blue" className="!m-0 !text-[11px]">
                {selectedNodes.length === 0
                  ? '全部节点（含历史）'
                  : selectedNodes.length === 1
                    ? `单节点：${nodeNameMap.get(selectedNodes[0]) ?? selectedNodes[0]}`
                    : `已选 ${selectedNodes.length} 台节点`}
              </Tag>
            </div>
            {quotaHasLimit && (
              <div className="flex flex-wrap items-center gap-3 pt-1 text-xs text-muted-foreground">
                <span>
                  订阅配额：{formatBytes(user.quota_used_bytes ?? '0')} / {formatBytes(user.quota_limit_bytes ?? '0')}
                </span>
                <div className="w-32">
                  <Progress
                    percent={Math.min(100, Number((user.quota_used_percent ?? 0).toFixed(1)))}
                    size="small"
                    status={user.quota_state === 'exceeded' ? 'exception' : undefined}
                    strokeColor={user.quota_state === 'warning' ? '#faad14' : undefined}
                  />
                </div>
              </div>
            )}
          </div>
          <div className="flex min-w-0 max-w-full flex-wrap items-center gap-1.5">
            {headerExtra}
            <Button
              size="small"
              icon={<RefreshCw size={13} className={detailQuery.isFetching ? 'animate-spin' : ''} />}
              onClick={() => { void detailQuery.refetch() }}
            >
              刷新
            </Button>
            <Button
              size="small"
              onClick={() => update({ traffic_view: 'connections' })}
              icon={<ArrowUpRight size={13} />}
            >
              历史连接审计
            </Button>
            {embedded ? (
              <Link to="/usage" search={{ user_id: userId, node: search.node, from: search.from, to: search.to }}>
                <Button size="small" type="primary" ghost icon={<ArrowUpRight size={13} />}>
                  在流量统计中打开
                </Button>
              </Link>
            ) : (
              <>
                <Link to="/users/$userId" params={{ userId }}>
                  <Button size="small">用户详情</Button>
                </Link>
                <Button
                  size="small"
                  type="text"
                  icon={<ArrowLeft size={13} />}
                  onClick={() => update({ user_id: undefined })}
                >
                  返回全局
                </Button>
              </>
            )}
          </div>
        </div>

        {/* 一键节点覆盖切换：全订阅 / 已授权全部 / 单节点点击多选 */}
        <div className="mt-3 flex flex-wrap items-center gap-1.5 border-t pt-3 text-xs">
          <span className="text-muted-foreground">统计覆盖：</span>
          <button
            type="button"
            onClick={() => update({ node: undefined })}
            className={`rounded-md border px-2.5 py-1 transition-colors ${
              selectedNodes.length === 0
                ? 'border-primary bg-primary/10 font-medium text-primary'
                : 'border-border bg-muted/25 text-muted-foreground hover:text-foreground'
            }`}
          >
            全订阅（全部节点）
          </button>
          {authorizedNodeIds.length > 0 && (
            <button
              type="button"
              onClick={() => update({ node: formatSelectedNodes(authorizedNodeIds) })}
              className={`rounded-md border px-2.5 py-1 transition-colors ${
                isExactAuthorized
                  ? 'border-primary bg-primary/10 font-medium text-primary'
                  : 'border-border bg-muted/25 text-muted-foreground hover:text-foreground'
              }`}
            >
              仅已授权节点 ({authorizedNodeIds.length})
            </button>
          )}
          {authorizedNodeIds.map(nid => {
            const active = selectedNodes.includes(nid)
            return (
              <button
                key={nid}
                type="button"
                onClick={() => toggleNodeChip(nid)}
                className={`rounded-md border px-2 py-1 transition-colors ${
                  active
                    ? 'border-primary/60 bg-primary/10 font-medium text-primary'
                    : 'border-border/70 bg-background text-muted-foreground hover:border-primary/40 hover:text-foreground'
                }`}
              >
                {nodeNameMap.get(nid) ?? nid}
              </button>
            )
          })}
        </div>
      </section>

      <StaleErrorBanner error={detailQuery.error} onRetry={() => { void detailQuery.refetch() }} />

      {detail ? (
        <>
          {/* 4 格 KPI */}
          <section aria-label="单用户筛选结果汇总" className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <div className="rounded-xl border bg-card px-4 py-3">
              <div className="text-xs text-muted-foreground">
                {search.from && search.to ? '区间总流量' : `近 ${detail.days} 天总流量`}
              </div>
              <div className="numeric mt-1 text-2xl font-semibold text-primary" title={exactBytes(sumTotal)}>
                {formatBytes(sumTotal)}
              </div>
              {BigInt(sumTotal) > 0n && (
                <div className="mt-2 flex h-1 overflow-hidden rounded-full bg-muted" aria-hidden>
                  <span style={{ width: `${upPct}%`, background: 'var(--chart-2)' }} />
                  <span style={{ width: `${Math.max(0, 100 - upPct)}%`, background: 'var(--chart-1)' }} />
                </div>
              )}
            </div>
            <div className="rounded-xl border bg-card px-4 py-3">
              <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                <i className="legend-dot upload" />
                <span>上传流量</span>
              </div>
              <div className="numeric mt-1 text-2xl font-semibold" title={exactBytes(sumUp)}>
                {formatBytes(sumUp)}
              </div>
              <div className="mt-1 text-[11px] text-muted-foreground tabular-nums">占 {upPct}%</div>
            </div>
            <div className="rounded-xl border bg-card px-4 py-3">
              <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                <i className="legend-dot download" />
                <span>下载流量</span>
              </div>
              <div className="numeric mt-1 text-2xl font-semibold" title={exactBytes(sumDown)}>
                {formatBytes(sumDown)}
              </div>
              <div className="mt-1 text-[11px] text-muted-foreground tabular-nums">占 {(100 - upPct).toFixed(1)}%</div>
            </div>
            <div className="rounded-xl border bg-card px-4 py-3">
              <div className="text-xs text-muted-foreground">活跃节点 / 连接数</div>
              <div className="numeric mt-1 text-2xl font-semibold">
                {summary?.active_nodes ?? 0} <span className="text-sm font-normal text-muted-foreground">台</span>
              </div>
              <div className="mt-1 text-[11px] text-muted-foreground tabular-nums">
                {`${(summary?.connection_count ?? 0).toLocaleString()} 条连接`}
              </div>
            </div>
          </section>

          {/* 单用户分时/分日趋势图 */}
          <section className="min-w-0 overflow-hidden rounded-xl border bg-card" aria-label="单用户流量趋势">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3">
              <div className="flex items-center gap-2">
                <h3 className="text-sm font-semibold">{effectiveGran === 'hour' ? '每小时流量趋势' : '每日流量趋势'}</h3>
                <span className="text-xs text-muted-foreground tabular-nums">
                  {search.from && search.to ? `${search.from} ~ ${search.to}` : `近 ${detail.days} 天`}
                </span>
              </div>
              <div className="flex items-center gap-3 text-xs">
                <span className="hidden items-center gap-1.5 text-muted-foreground sm:inline-flex"><i className="legend-dot upload" />上传</span>
                <span className="hidden items-center gap-1.5 text-muted-foreground sm:inline-flex"><i className="legend-dot download" />下载</span>
                <Segmented
                  size="small"
                  value={effectiveGran}
                  onChange={v => setGranularity(v as 'day' | 'hour')}
                  options={[
                    { label: '按小时', value: 'hour', disabled: !canHourly, title: !canHourly ? '按小时最多查看 7 天' : undefined },
                    { label: '按日', value: 'day' },
                  ]}
                />
              </div>
            </div>
            <div className="px-2 pt-3 pb-2 sm:px-4">
              {hourlyOlderThanRetention && (
                <p className="mb-2 rounded-lg border border-warning/35 bg-warning/10 px-3 py-1.5 text-xs text-warning">
                  按小时明细仅留存最近 14 天（自 {hourlyCutoffDay} 起），更早日期请切换「按日」查看完整趋势。
                </p>
              )}
              <ChartContainer config={chartConfig} className="h-56 w-full aspect-auto sm:h-64">
                <BarChart accessibilityLayer data={chartData} margin={{ left: 0, right: 12, top: 8, bottom: 2 }}>
                  <CartesianGrid vertical={false} strokeDasharray="3 4" />
                  <XAxis
                    dataKey="bucket"
                    tickFormatter={b => effectiveGran === 'hour' ? (b.slice(11, 13) === '00' ? b.slice(5, 10).replace('-', '/') : `${b.slice(11, 13)}:00`) : b.slice(5, 10).replace('-', '/')}
                    axisLine={false}
                    tickLine={false}
                    minTickGap={24}
                  />
                  <YAxis width={56} axisLine={false} tickLine={false} tickFormatter={n => `${Number(n.toFixed(1))} ${scale.unit}`} />
                  <ChartTooltip
                    content={({ active, payload }) => {
                      if (!active || !payload?.length) return null
                      const p = payload[0].payload as Schema['UserTrafficPoint']
                      return (
                        <div className="min-w-44 rounded-xl border border-border/80 bg-card/94 px-3 py-2.5 text-xs shadow-lg backdrop-blur-xl">
                          <div className="mb-1.5 border-b border-border/60 pb-1 font-mono font-semibold text-foreground tabular-nums">
                            {p.bucket.replace('T', ' ')}
                          </div>
                          <div className="space-y-1 tabular-nums">
                            <div className="flex items-center justify-between gap-4">
                              <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                                <span className="h-2 w-2 rounded-full bg-[var(--chart-1)]" />下载
                              </span>
                              <strong className="text-foreground">{formatBytes(p.download_bytes)}</strong>
                            </div>
                            <div className="flex items-center justify-between gap-4">
                              <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                                <span className="h-2 w-2 rounded-full bg-[var(--chart-2)]" />上传
                              </span>
                              <strong className="text-foreground">{formatBytes(p.upload_bytes)}</strong>
                            </div>
                            <div className="mt-1 border-t border-border/50 pt-1 text-[11px] text-muted-foreground">
                              合计 {formatBytes(p.total_bytes)}
                            </div>
                          </div>
                        </div>
                      )
                    }}
                  />
                  <Bar dataKey="upload" stackId="u" fill="var(--color-upload)" maxBarSize={32} isAnimationActive={false} />
                  <Bar dataKey="download" stackId="u" fill="var(--color-download)" radius={[4, 4, 0, 0]} maxBarSize={32} isAnimationActive={false} />
                </BarChart>
              </ChartContainer>
            </div>
          </section>

          {/* 2x2 多维拆解卡片 */}
          <div className="grid gap-4 lg:grid-cols-2">
            <BucketListCard
              title="各节点用量拆解"
              icon={<Server size={15} className="text-primary" />}
              items={detail.nodes}
              emptyText="当前范围内暂无节点用量记录。"
              onClickItem={item => update({ node: item.key })}
            />
            <BucketListCard
              title="协议分布"
              icon={<Layers size={15} className="text-primary" />}
              items={detail.protocols}
              emptyText="当前范围内暂无协议连接归因记录。"
            />
            <BucketListCard
              title="热门访问域名"
              icon={<Globe size={15} className="text-primary" />}
              items={detail.domains}
              emptyText="当前范围内暂无域名连接记录。"
              onClickItem={item => update({ traffic_view: 'connections', conn_domain: item.key, conn_dimension: 'domains' })}
            />
            <BucketListCard
              title="路由规则 / 出站分布"
              icon={<Route size={15} className="text-primary" />}
              items={detail.rules}
              emptyText="当前范围内暂无路由出站归因记录。"
            />
          </div>

          {/* 最近连接明细 */}
          <section className="min-w-0 overflow-hidden rounded-xl border bg-card" aria-label="单用户最近连接">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3">
              <div className="flex items-center gap-1.5 text-sm font-semibold">
                <Network size={15} className="text-primary" />
                <span>最近连接记录</span>
              </div>
              <Button size="small" type="link" onClick={() => update({ traffic_view: 'connections' })}>
                在历史连接中查看全部 ↗
              </Button>
            </div>
            {detail.recent_connections.length ? (
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead className="border-b bg-muted/40 text-muted-foreground">
                    <tr>
                      <th className="px-3 py-2 font-medium">时间</th>
                      <th className="px-3 py-2 font-medium">节点</th>
                      <th className="px-3 py-2 font-medium">目标域名 / 地址</th>
                      <th className="px-3 py-2 font-medium">协议</th>
                      <th className="px-3 py-2 font-medium">出站 / 规则</th>
                      <th className="px-3 py-2 text-right font-medium">上传</th>
                      <th className="px-3 py-2 text-right font-medium">下载</th>
                      <th className="px-3 py-2 text-right font-medium">合计</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y">
                    {detail.recent_connections.map(conn => {
                      const connTotal = String(BigInt(conn.upload_bytes || '0') + BigInt(conn.download_bytes || '0'))
                      return (
                        <tr key={`${conn.node_id}-${conn.connection_id}`} className="hover:bg-muted/25">
                          <td className="whitespace-nowrap px-3 py-2 tabular-nums">{formatTime(conn.started_at, true)}</td>
                          <td className="whitespace-nowrap px-3 py-2">{conn.node_name || conn.node_id}</td>
                          <td className="max-w-64 truncate px-3 py-2 font-mono">
                            {conn.domain || conn.destination || conn.destination_ip || '—'}
                          </td>
                          <td className="whitespace-nowrap px-3 py-2 uppercase">{conn.inbound_type || '—'}</td>
                          <td className="max-w-44 truncate px-3 py-2 text-muted-foreground">
                            {conn.rule || conn.outbound || '—'}
                          </td>
                          <td className="whitespace-nowrap px-3 py-2 text-right tabular-nums" title={exactBytes(conn.upload_bytes)}>
                            {formatBytes(conn.upload_bytes)}
                          </td>
                          <td className="whitespace-nowrap px-3 py-2 text-right tabular-nums" title={exactBytes(conn.download_bytes)}>
                            {formatBytes(conn.download_bytes)}
                          </td>
                          <td className="whitespace-nowrap px-3 py-2 text-right font-medium tabular-nums" title={exactBytes(connTotal)}>
                            {formatBytes(connTotal)}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            ) : (
              <p className="px-4 py-6 text-sm text-muted-foreground">当前节点与时间范围内暂无最近连接明细。</p>
            )}
          </section>
        </>
      ) : (
        <DataState loading={detailQuery.isPending} error={detailQuery.error} retry={() => { void detailQuery.refetch() }} />
      )}
    </div>
  )
}

export function EmbeddedUserTraffic({ userId }: { userId: string }) {
  const navigate = useNavigate()
  const [filters, setFilters] = useState<TrafficFilters>({})
  const nodesQuery = useQuery({
    queryKey: ['nodes-for-user-traffic'],
    queryFn: ({ signal }) => fetchAllNodes(signal, { sort: 'name' }),
    staleTime: 60_000,
  })
  const nodes: NodeRef[] = (nodesQuery.data ?? []).map(n => ({ id: n.id, name: n.name }))
  const handleUpdate = (patch: TrafficFilters) => {
    const merged: TrafficFilters = { ...filters, ...patch }
    if (patch.traffic_view === 'connections' || patch.conn_domain) {
      void navigate({
        to: '/usage',
        search: {
          ...merged,
          user_id: userId,
          traffic_view: 'connections',
        },
      })
      return
    }
    setFilters(merged)
  }
  return (
    <TrafficUserScopeView
      userId={userId}
      search={filters}
      nodes={nodes}
      update={handleUpdate}
      embedded
      headerExtra={(
        <TrafficDatePicker
          mode="user-scope"
          from={filters.from}
          to={filters.to}
          onChange={range => handleUpdate(range)}
        />
      )}
    />
  )
}
