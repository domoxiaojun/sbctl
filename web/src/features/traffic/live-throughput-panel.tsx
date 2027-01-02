import { useId, useMemo, useState } from 'react'
import { Segmented } from 'antd'
import { Area, AreaChart, CartesianGrid, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import type { Schema } from '@/api/types'
import { ArrowDownLeft, ArrowUpRight } from '@/shared/ui/icons'
import { TRAFFIC_DIRECTION_HINT } from '@/shared/lib/connection-analysis'
import { formatRate } from '@/shared/lib/format'
import { buildLiveChartSeries, formatCompactAxisRate, type LiveChartPoint, type LiveWindowSeconds } from '@/shared/lib/live-chart'
import { useTimezone } from '@/shared/lib/timezone'

type TooltipPayloadItem = {
  payload?: LiveChartPoint
}

function LiveRateTooltip({
  active,
  payload,
  expected,
}: {
  active?: boolean
  payload?: TooltipPayloadItem[]
  expected: number
}) {
  const pt = active && payload && payload.length > 0 ? payload[0]?.payload : undefined
  if (!pt || (pt.downloadBps === null && pt.uploadBps === null)) return null
  const down = pt.downloadBps ?? 0
  const up = pt.uploadBps ?? 0
  return (
    <div className="min-w-44 rounded-xl border border-border/80 bg-card/92 px-3 py-2.5 text-xs shadow-lg backdrop-blur-xl">
      <div className="mb-1.5 flex items-center justify-between gap-3 border-b border-border/60 pb-1.5">
        <span className="font-mono font-semibold text-foreground tabular-nums">{pt.timeLabel}</span>
        <span className="text-[11px] text-muted-foreground tabular-nums">
          {expected > 0 ? `${pt.rateNodes}/${expected} 台` : `${pt.rateNodes} 台`}
        </span>
      </div>
      <div className="space-y-1 tabular-nums">
        <div className="flex items-center justify-between gap-4">
          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
            <span className="h-2 w-2 rounded-full bg-[var(--chart-1)]" />下载
          </span>
          <strong className="font-semibold text-foreground">{formatRate(down)}</strong>
        </div>
        <div className="flex items-center justify-between gap-4">
          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
            <span className="h-2 w-2 rounded-full bg-[var(--chart-2)]" />上传
          </span>
          <strong className="font-semibold text-foreground">{formatRate(up)}</strong>
        </div>
        <div className="mt-1 flex items-center justify-between gap-4 border-t border-border/50 pt-1 text-[11px] text-muted-foreground">
          <span>总吞吐 {formatRate(down + up)}</span>
          <span>{pt.activeConnections} 连接</span>
        </div>
      </div>
    </div>
  )
}

export function LiveThroughputPanel({
  live,
  rateNodes,
  hasSamples,
}: {
  live: Schema['LiveTraffic']
  rateNodes: number
  hasSamples: boolean
}) {
  const gradId = useId().replace(/:/g, '')
  const { timeZone } = useTimezone()
  const [windowSec, setWindowSec] = useState<LiveWindowSeconds>(300)
  const [visibleSeries, setVisibleSeries] = useState<{ down: boolean; up: boolean }>({ down: true, up: true })

  const series = useMemo(
    () =>
      buildLiveChartSeries(
        live.history,
        live.as_of,
        windowSec,
        rateNodes > 0
          ? {
              timestamp: live.sampled_at || live.as_of,
              downloadBps: live.download_bps,
              uploadBps: live.upload_bps,
              activeConnections: live.active_connections,
              sampledNodes: live.fresh_node_count,
              rateNodes,
            }
          : undefined,
        timeZone,
      ),
    [live.history, live.as_of, live.sampled_at, live.download_bps, live.upload_bps, live.active_connections, live.fresh_node_count, rateNodes, windowSec, timeZone],
  )

  const toggleSeries = (key: 'down' | 'up') => {
    setVisibleSeries(prev => {
      const next = { ...prev, [key]: !prev[key] }
      if (!next.down && !next.up) return prev
      return next
    })
  }

  const totalLive = Math.max(0, live.download_bps) + Math.max(0, live.upload_bps)
  const downShare = totalLive > 0 ? Math.max(4, Math.min(96, Math.round((live.download_bps / totalLive) * 100))) : 50

  return (
    <div className="min-w-0 space-y-3.5 px-4 py-4 sm:p-5">
      {rateNodes > 0 ? (
        <div className="space-y-2">
          <div className="grid grid-cols-2 gap-2.5">
            <div className="kpi-tile px-3.5 py-2.5" data-accent="primary" title={TRAFFIC_DIRECTION_HINT}>
              <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <ArrowDownLeft size={13} className="text-[var(--chart-1)]" aria-hidden />
                  下载
                </span>
                {series.hasData && (
                  <span className="hidden text-[11px] text-muted-foreground tabular-nums sm:inline">
                    峰值 {formatRate(series.peakDown)}
                  </span>
                )}
              </div>
              <div className="numeric mt-1 break-words text-xl font-bold tracking-tight text-foreground sm:text-2xl">
                {formatRate(live.download_bps)}
              </div>
              {series.hasData && (
                <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
                  均值 {formatRate(series.avgDown)}
                </div>
              )}
            </div>

            <div className="kpi-tile px-3.5 py-2.5" data-accent="cyan" title={TRAFFIC_DIRECTION_HINT}>
              <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <ArrowUpRight size={13} className="text-[var(--chart-2)]" aria-hidden />
                  上传
                </span>
                {series.hasData && (
                  <span className="hidden text-[11px] text-muted-foreground tabular-nums sm:inline">
                    峰值 {formatRate(series.peakUp)}
                  </span>
                )}
              </div>
              <div className="numeric mt-1 break-words text-xl font-bold tracking-tight text-foreground sm:text-2xl">
                {formatRate(live.upload_bps)}
              </div>
              {series.hasData && (
                <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">
                  均值 {formatRate(series.avgUp)}
                </div>
              )}
            </div>
          </div>

          <div className="flex h-1 w-full overflow-hidden rounded-full bg-muted/60" aria-hidden="true">
            <div
              className="h-full rounded-l-full transition-[width] duration-300"
              style={{ width: `${downShare}%`, background: 'linear-gradient(90deg, var(--chart-1), color-mix(in srgb, var(--chart-1) 72%, var(--chart-2)))' }}
            />
            <div
              className="h-full rounded-r-full transition-[width] duration-300"
              style={{ width: `${100 - downShare}%`, background: 'var(--chart-2)' }}
            />
          </div>
        </div>
      ) : (
        <p className="pb-1 text-sm text-muted-foreground">{hasSamples ? '等待下一次速率采样' : '暂无实时采样'}</p>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="切换显示通道">
          <button
            type="button"
            aria-pressed={visibleSeries.down}
            onClick={() => toggleSeries('down')}
            className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11.5px] font-medium transition-all ${
              visibleSeries.down
                ? 'border-[var(--chart-1)]/45 bg-[var(--chart-1)]/12 text-foreground'
                : 'border-border/60 bg-transparent text-muted-foreground opacity-60 hover:opacity-100'
            }`}
          >
            <span className="h-2 w-2 rounded-full bg-[var(--chart-1)]" />
            下载
          </button>
          <button
            type="button"
            aria-pressed={visibleSeries.up}
            onClick={() => toggleSeries('up')}
            className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11.5px] font-medium transition-all ${
              visibleSeries.up
                ? 'border-[var(--chart-2)]/45 bg-[var(--chart-2)]/12 text-foreground'
                : 'border-border/60 bg-transparent text-muted-foreground opacity-60 hover:opacity-100'
            }`}
          >
            <span className="h-2 w-2 rounded-full bg-[var(--chart-2)]" />
            上传
          </button>
        </div>
        <Segmented
          size="small"
          aria-label="实时速率时间窗口"
          value={windowSec}
          onChange={v => setWindowSec(v as LiveWindowSeconds)}
          options={[
            { label: '1 分钟', value: 60 },
            { label: '3 分钟', value: 180 },
            { label: '5 分钟', value: 300 },
          ]}
        />
      </div>

      {!series.hasData ? (
        <div className="grid h-52 place-items-center rounded-xl border border-dashed border-border/70 bg-muted/20 text-xs text-muted-foreground">
          当前时间窗口暂无有效速率采样
        </div>
      ) : (
        <div className="h-52 w-full select-none" role="img" aria-label="实时上下行速率趋势图">
          <ResponsiveContainer width="100%" height="100%">
            <AreaChart data={series.points} margin={{ top: 10, right: 10, left: -4, bottom: 0 }}>
              <defs>
                <linearGradient id={`live-down-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--chart-1)" stopOpacity={0.34} />
                  <stop offset="68%" stopColor="var(--chart-1)" stopOpacity={0.08} />
                  <stop offset="100%" stopColor="var(--chart-1)" stopOpacity={0} />
                </linearGradient>
                <linearGradient id={`live-up-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--chart-2)" stopOpacity={0.28} />
                  <stop offset="68%" stopColor="var(--chart-2)" stopOpacity={0.06} />
                  <stop offset="100%" stopColor="var(--chart-2)" stopOpacity={0} />
                </linearGradient>
              </defs>
              <CartesianGrid strokeDasharray="3 4" stroke="var(--border)" strokeOpacity={0.55} vertical={false} />
              <XAxis
                dataKey="timeLabel"
                minTickGap={42}
                tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                tickLine={false}
                axisLine={false}
              />
              <YAxis
                domain={[0, series.maxRate]}
                tickFormatter={val => formatCompactAxisRate(Number(val))}
                tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                tickLine={false}
                axisLine={false}
                width={58}
                tickCount={4}
              />
              <Tooltip
                cursor={{ stroke: 'var(--primary)', strokeOpacity: 0.45, strokeWidth: 1, strokeDasharray: '3 3' }}
                content={<LiveRateTooltip expected={live.expected_node_count} />}
              />
              {visibleSeries.down && series.avgDown > 0 && (
                <ReferenceLine y={series.avgDown} stroke="var(--chart-1)" strokeOpacity={0.32} strokeDasharray="4 4" />
              )}
              {visibleSeries.down && (
                <Area
                  type="monotone"
                  dataKey="downloadBps"
                  name="下载"
                  stroke="var(--chart-1)"
                  strokeWidth={2.2}
                  fill={`url(#live-down-${gradId})`}
                  dot={series.validCount <= 2 ? { r: 3, fill: 'var(--chart-1)', strokeWidth: 0 } : false}
                  activeDot={{ r: 4.5, fill: 'var(--chart-1)', stroke: 'var(--card)', strokeWidth: 2 }}
                  connectNulls={false}
                  isAnimationActive={false}
                />
              )}
              {visibleSeries.up && (
                <Area
                  type="monotone"
                  dataKey="uploadBps"
                  name="上传"
                  stroke="var(--chart-2)"
                  strokeWidth={1.9}
                  fill={`url(#live-up-${gradId})`}
                  dot={series.validCount <= 2 ? { r: 2.5, fill: 'var(--chart-2)', strokeWidth: 0 } : false}
                  activeDot={{ r: 4, fill: 'var(--chart-2)', stroke: 'var(--card)', strokeWidth: 2 }}
                  connectNulls={false}
                  isAnimationActive={false}
                />
              )}
            </AreaChart>
          </ResponsiveContainer>
        </div>
      )}
    </div>
  )
}

