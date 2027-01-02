import { useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Empty, Tag } from 'antd'
import { Activity, RefreshCw } from '@/shared/ui/icons'
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { api } from '@/api/client'
import { DataState } from '@/shared/ui/common'
import { formatTime } from '@/shared/lib/format'

type ChartDatum = {
  timeLabel: string
  checkedAt: string
  latencyMs: number | null
  reachable: number
  tcpTotal: number
  status: string
}

export function NodeProbeChart({ nodeId, active }: { nodeId: string; active: boolean }) {
  const query = useQuery({
    queryKey: ['node-probe-history', nodeId],
    queryFn: ({ signal }) => api.nodeProbeHistory(nodeId, signal),
    enabled: active,
    staleTime: 30_000,
  })

  const { chartData, summary } = useMemo(() => {
    const items = query.data?.items ?? []
    const dedupByMinute = new Map<string, ChartDatum>()
    for (const item of items) {
      const d = new Date(item.checked_at)
      const hh = String(d.getHours()).padStart(2, '0')
      const mm = String(d.getMinutes()).padStart(2, '0')
      const minuteKey = `${d.getFullYear()}-${d.getMonth()}-${d.getDate()} ${hh}:${mm}`
      dedupByMinute.set(minuteKey, {
        timeLabel: `${hh}:${mm}`,
        checkedAt: item.checked_at,
        latencyMs: item.min_latency_ms ?? null,
        reachable: item.reachable_count,
        tcpTotal: item.total_tcp_count,
        status: item.status,
      })
    }
    const mapped = [...dedupByMinute.values()]
    const valid = mapped.filter(m => typeof m.latencyMs === 'number')
    const avgMs = valid.length ? Math.round(valid.reduce((s, m) => s + (m.latencyMs ?? 0), 0) / valid.length) : null
    const minMs = valid.length ? Math.min(...valid.map(m => m.latencyMs ?? 0)) : null
    const okSamples = mapped.filter(m => m.status === 'ok').length
    const availability = mapped.length ? Math.round((okSamples / mapped.length) * 1000) / 10 : null
    return { chartData: mapped, summary: { count: mapped.length, avgMs, minMs, availability } }
  }, [query.data])

  return (
    <section className="panel min-w-0 p-5 sm:p-6 space-y-4" aria-label="24 小时延迟与可达趋势">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="flex items-center gap-1.5">
              <Activity size={16} className="text-primary" aria-hidden />
              24 小时延迟
            </h2>
            {summary.avgMs !== null && (
              <Tag color={summary.avgMs > 350 ? 'warning' : 'success'} className="!m-0 tabular-nums">
                均值 {summary.avgMs} ms
              </Tag>
            )}
            {summary.minMs !== null && (
              <Tag className="!m-0 tabular-nums">最低 {summary.minMs} ms</Tag>
            )}
            {summary.availability !== null && (
              <Tag color={summary.availability < 95 ? 'error' : 'blue'} className="!m-0 tabular-nums">
                可用率 {summary.availability}%
              </Tag>
            )}
          </div>
          <p className="mt-1 text-xs text-muted-foreground">
            每 15 分钟自动测速，连续 2 次超时将触发告警。
          </p>
        </div>
        <AntButton
          size="small"
          icon={<RefreshCw size={12} />}
          loading={query.isFetching}
          onClick={() => { void query.refetch() }}
        >
          刷新
        </AntButton>
      </div>

      {query.isPending || query.error ? (
        <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
      ) : chartData.length === 0 ? (
        <Empty
          image={Empty.PRESENTED_IMAGE_SIMPLE}
          description="近 24 小时尚无巡检采样，可点击上方「测延迟」立即记录首条数据。"
        />
      ) : (
        <div className="h-48 w-full" aria-label="节点 24 小时延迟折线图">
          <ResponsiveContainer width="100%" height="100%">
            <AreaChart data={chartData} margin={{ top: 8, right: 12, left: -12, bottom: 0 }}>
              <defs>
                <linearGradient id={`probe-lat-${nodeId}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="5%" stopColor="var(--primary)" stopOpacity={0.28} />
                  <stop offset="95%" stopColor="var(--primary)" stopOpacity={0.02} />
                </linearGradient>
              </defs>
              <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" vertical={false} />
              <XAxis
                dataKey="checkedAt"
                minTickGap={42}
                tickFormatter={val => {
                  const d = new Date(String(val))
                  if (Number.isNaN(d.getTime())) return String(val)
                  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
                }}
                tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                tickLine={false}
                axisLine={false}
              />
              <YAxis unit="ms" tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }} tickLine={false} axisLine={false} width={52} />
              <Tooltip
                content={({ active: isActive, payload }) => {
                  if (!isActive || !payload?.length) return null
                  const d = payload[0].payload as ChartDatum
                  return (
                    <div className="rounded-md border bg-card px-2.5 py-2 text-xs shadow-sm space-y-1">
                      <div className="font-medium text-foreground">{formatTime(d.checkedAt, true)}</div>
                      <div className="tabular-nums text-muted-foreground">
                        最低延迟：<strong className="text-foreground">{d.latencyMs !== null ? `${d.latencyMs} ms` : '不可达'}</strong>
                      </div>
                      <div className="tabular-nums text-muted-foreground">
                        TCP 可达：{d.reachable} / {d.tcpTotal}（{d.status}）
                      </div>
                    </div>
                  )
                }}
              />
              <Area
                type="monotone"
                dataKey="latencyMs"
                stroke="var(--primary)"
                strokeWidth={2}
                fill={`url(#probe-lat-${nodeId})`}
                connectNulls={false}
                isAnimationActive={false}
              />
            </AreaChart>
          </ResponsiveContainer>
        </div>
      )}
    </section>
  )
}
