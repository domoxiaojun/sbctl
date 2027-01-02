import { useEffect, useId, useMemo, useRef, useState } from 'react'
import {
  Area, AreaChart, Bar, BarChart, CartesianGrid, Cell,
  ReferenceArea, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis,
} from 'recharts'
import { Flag } from '@/shared/ui/icons'
import { ChartContainer, type ChartConfig } from '@/shared/ui/chart'
import { formatAxisTime, formatTime, formatTimeOfDay } from '@/shared/lib/format'
import { useTimezone } from '@/shared/lib/timezone'

export type AnalysisPoint = { stamp: string; first: number | null; second?: number | null; detail: string }
export type ConnectionBarPoint = {
  stamp: string
  upload: number | null
  download: number | null
  value: number | null
  detail: string
  uploadText?: string
  downloadText?: string
  totalText?: string
  connections?: number
  rawTotal?: number
}

export type TimelineAnnotation = {
  id: string
  /** Exact event timestamp (ISO) */
  stamp: string
  /** Snapped chart x-axis bucket stamp (matching point.stamp) */
  bucketStamp: string
  label: string
  detail: string
  tone?: 'info' | 'warning' | 'danger'
}

type Props = {
  points: AnalysisPoint[]
  title: string
  first: string
  second?: string
  format: (value: number) => string
  annotations?: TimelineAnnotation[]
  onBrushRange?: (startStamp: string, endStamp: string) => void
}

type ChartMouseState = { activeLabel?: string | number }

/**
 * Unified glowing dual-layer AreaChart for historical minute-level playback,
 * with drag-to-brush zoom and operation change markers.
 */
export default function AnalysisChart({ points, title, first, second, format, annotations = [], onBrushRange }: Props) {
  const gradId = useId().replace(/:/g, '')
  const { timeZone, label: tzLabel } = useTimezone()
  const [visible, setVisible] = useState({ first: true, second: true })
  const [brushStart, setBrushStart] = useState<string | null>(null)
  const [brushEnd, setBrushEnd] = useState<string | null>(null)
  const primaryBtnRef = useRef(false)

  useEffect(() => {
    if (!brushStart) return
    const onWinUp = () => {
      primaryBtnRef.current = false
      setBrushStart(null)
      setBrushEnd(null)
    }
    window.addEventListener('mouseup', onWinUp)
    return () => window.removeEventListener('mouseup', onWinUp)
  }, [brushStart])

  const hasData = points.some(p => p.first != null || p.second != null)
  const avgPrimary = useMemo(() => {
    const vals = points.map(p => (second ? p.second : p.first)).filter((v): v is number => v != null && v > 0)
    if (!vals.length) return 0
    return vals.reduce((a, b) => a + b, 0) / vals.length
  }, [points, second])

  const annotationMap = useMemo(() => {
    const m = new Map<string, TimelineAnnotation[]>()
    for (const ann of annotations) {
      const list = m.get(ann.bucketStamp) ?? []
      list.push(ann)
      m.set(ann.bucketStamp, list)
    }
    return m
  }, [annotations])

  const toggle = (key: 'first' | 'second') => {
    if (!second) return
    setVisible(prev => {
      const next = { ...prev, [key]: !prev[key] }
      return !next.first && !next.second ? prev : next
    })
  }

  const commitBrush = () => {
    if (brushStart && brushEnd && brushStart !== brushEnd && onBrushRange) {
      const t1 = Date.parse(brushStart)
      const t2 = Date.parse(brushEnd)
      if (Number.isFinite(t1) && Number.isFinite(t2)) {
        onBrushRange(t1 < t2 ? brushStart : brushEnd, t1 < t2 ? brushEnd : brushStart)
      }
    }
    setBrushStart(null)
    setBrushEnd(null)
  }

  if (!hasData) {
    return (
      <div className="grid h-52 place-items-center rounded-xl border border-dashed border-border/70 bg-muted/15 text-sm text-muted-foreground">
        当前区间暂无可绘制的观测记录。
      </div>
    )
  }

  const brushLeft = brushStart && brushEnd ? (Date.parse(brushStart) <= Date.parse(brushEnd) ? brushStart : brushEnd) : null
  const brushRight = brushStart && brushEnd ? (Date.parse(brushStart) <= Date.parse(brushEnd) ? brushEnd : brushStart) : null

  return (
    <div className="min-w-0 space-y-2" role="img" aria-label={title}>
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex flex-wrap items-center gap-1.5">
          {second ? (
            <>
              <button
                type="button"
                aria-pressed={visible.second}
                onClick={() => toggle('second')}
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-all ${
                  visible.second ? 'border-[var(--chart-1)]/45 bg-[var(--chart-1)]/12 text-foreground' : 'border-border/60 text-muted-foreground opacity-55 hover:opacity-100'
                }`}
              >
                <span className="h-2 w-2 rounded-full bg-[var(--chart-1)]" />
                {second}
              </button>
              <button
                type="button"
                aria-pressed={visible.first}
                onClick={() => toggle('first')}
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-all ${
                  visible.first ? 'border-[var(--chart-2)]/45 bg-[var(--chart-2)]/12 text-foreground' : 'border-border/60 text-muted-foreground opacity-55 hover:opacity-100'
                }`}
              >
                <span className="h-2 w-2 rounded-full bg-[var(--chart-2)]" />
                {first}
              </button>
            </>
          ) : (
            <span className="inline-flex items-center gap-1.5 rounded-full border border-[var(--chart-1)]/45 bg-[var(--chart-1)]/12 px-2.5 py-0.5 text-[11px] font-medium text-foreground">
              <span className="h-2 w-2 rounded-full bg-[var(--chart-1)]" />
              {first}
            </span>
          )}
          {annotations.length > 0 && (
            <span className="inline-flex items-center gap-1 text-[11px] text-amber-500">
              <Flag size={11} />
              {annotations.length} 条变更标记
            </span>
          )}
        </div>
        <span className="text-[11px] text-muted-foreground">
          {onBrushRange ? `横拉框选可缩放定位 · ${tzLabel}` : tzLabel}
        </span>
      </div>

      <div
        className="h-52 w-full select-none sm:h-56"
        onMouseDown={e => { primaryBtnRef.current = e.button === 0 }}
        onMouseLeave={() => {
          if (brushStart && brushEnd && brushStart !== brushEnd) {
            commitBrush()
          } else if (brushStart) {
            setBrushStart(null)
            setBrushEnd(null)
          }
          primaryBtnRef.current = false
        }}
      >
        <ResponsiveContainer width="100%" height="100%">
          <AreaChart
            data={points}
            margin={{ left: -4, right: 12, top: 10, bottom: 0 }}
            onMouseDown={(state: ChartMouseState) => {
              if (!primaryBtnRef.current || !onBrushRange || !state?.activeLabel) return
              const lbl = String(state.activeLabel)
              setBrushStart(lbl)
              setBrushEnd(lbl)
            }}
            onMouseMove={(state: ChartMouseState) => {
              if (!brushStart || !state?.activeLabel) return
              setBrushEnd(String(state.activeLabel))
            }}
            onMouseUp={() => {
              primaryBtnRef.current = false
              commitBrush()
            }}
          >
            <defs>
              <linearGradient id={`min-a-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--chart-1)" stopOpacity={0.32} />
                <stop offset="70%" stopColor="var(--chart-1)" stopOpacity={0.07} />
                <stop offset="100%" stopColor="var(--chart-1)" stopOpacity={0} />
              </linearGradient>
              <linearGradient id={`min-b-${gradId}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--chart-2)" stopOpacity={0.26} />
                <stop offset="70%" stopColor="var(--chart-2)" stopOpacity={0.05} />
                <stop offset="100%" stopColor="var(--chart-2)" stopOpacity={0} />
              </linearGradient>
            </defs>
            <CartesianGrid vertical={false} strokeDasharray="3 4" stroke="var(--border)" strokeOpacity={0.55} />
            <XAxis
              dataKey="stamp"
              tickFormatter={v => formatAxisTime(String(v), timeZone)}
              minTickGap={38}
              tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
              axisLine={false}
              tickLine={false}
            />
            <YAxis
              width={62}
              tickFormatter={val => format(Number(val))}
              tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
              axisLine={false}
              tickLine={false}
              tickCount={4}
            />
            <Tooltip
              cursor={{ stroke: 'var(--primary)', strokeOpacity: 0.45, strokeWidth: 1, strokeDasharray: '3 3' }}
              content={({ active, payload }) => {
                const point = payload?.[0]?.payload as AnalysisPoint | undefined
                if (!active || !point) return null
                const events = annotationMap.get(point.stamp) ?? []
                return (
                  <div className="min-w-44 rounded-xl border border-border/80 bg-card/94 px-3 py-2 text-xs shadow-lg backdrop-blur-xl">
                    <div className="mb-1 border-b border-border/60 pb-1 font-mono font-semibold text-foreground tabular-nums">
                      {formatTime(point.stamp, true)}
                    </div>
                    <p className="text-muted-foreground tabular-nums">{point.detail}</p>
                    {events.length > 0 && (
                      <div className="mt-1.5 space-y-1 border-t border-border/50 pt-1.5">
                        {events.slice(0, 3).map(ev => (
                          <div key={ev.id} className="flex items-start gap-1.5 text-[11px] text-amber-500">
                            <Flag size={10} className="mt-0.5 shrink-0" />
                            <span className="truncate">{ev.label} · {ev.detail}</span>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                )
              }}
            />
            {avgPrimary > 0 && (
              <ReferenceLine y={avgPrimary} stroke="var(--chart-1)" strokeOpacity={0.32} strokeDasharray="4 4" />
            )}
            {[...annotationMap.keys()].map(bucket => (
              <ReferenceLine
                key={`ann-${bucket}`}
                x={bucket}
                stroke="#f59e0b"
                strokeOpacity={0.65}
                strokeDasharray="2 3"
                strokeWidth={1.3}
              />
            ))}
            {brushLeft && brushRight && brushLeft !== brushRight && (
              <ReferenceArea x1={brushLeft} x2={brushRight} fill="var(--primary)" fillOpacity={0.18} stroke="var(--primary)" strokeOpacity={0.5} />
            )}
            {second && visible.second && (
              <Area
                dataKey="second"
                name={second}
                type="monotone"
                stroke="var(--chart-1)"
                strokeWidth={2.1}
                fill={`url(#min-a-${gradId})`}
                dot={false}
                activeDot={{ r: 4, fill: 'var(--chart-1)', stroke: 'var(--card)', strokeWidth: 2 }}
                connectNulls={false}
                isAnimationActive={false}
              />
            )}
            {(!second || visible.first) && (
              <Area
                dataKey="first"
                name={first}
                type="monotone"
                stroke={second ? 'var(--chart-2)' : 'var(--chart-1)'}
                strokeWidth={second ? 1.8 : 2.1}
                fill={second ? `url(#min-b-${gradId})` : `url(#min-a-${gradId})`}
                dot={false}
                activeDot={{ r: 4, fill: second ? 'var(--chart-2)' : 'var(--chart-1)', stroke: 'var(--card)', strokeWidth: 2 }}
                connectNulls={false}
                isAnimationActive={false}
              />
            )}
          </AreaChart>
        </ResponsiveContainer>
      </div>
    </div>
  )
}

export function ConnectionBarChart({
  points,
  title,
  stacked,
  seriesLabel,
  format,
  activeRange,
  annotations = [],
  onSelectBar,
  onBrushRange,
}: {
  points: ConnectionBarPoint[]
  title: string
  stacked: boolean
  seriesLabel: string
  format: (value: number) => string
  activeRange?: { from: string; to: string }
  annotations?: TimelineAnnotation[]
  onSelectBar?: (point: ConnectionBarPoint) => void
  onBrushRange?: (startStamp: string, endStamp: string) => void
}) {
  const { timeZone, label: tzLabel } = useTimezone()
  const [brushStart, setBrushStart] = useState<string | null>(null)
  const [brushEnd, setBrushEnd] = useState<string | null>(null)
  const primaryBtnRef = useRef(false)

  useEffect(() => {
    if (!brushStart) return
    const onWinUp = () => {
      primaryBtnRef.current = false
      setBrushStart(null)
      setBrushEnd(null)
    }
    window.addEventListener('mouseup', onWinUp)
    return () => window.removeEventListener('mouseup', onWinUp)
  }, [brushStart])

  const config = useMemo<ChartConfig>((): ChartConfig => stacked
    ? { upload: { label: '上传', color: 'var(--chart-2)' }, download: { label: '下载', color: 'var(--chart-1)' } }
    : { value: { label: seriesLabel, color: 'var(--chart-1)' } }, [stacked, seriesLabel])

  const annotationMap = useMemo(() => {
    const m = new Map<string, TimelineAnnotation[]>()
    for (const ann of annotations) {
      const list = m.get(ann.bucketStamp) ?? []
      list.push(ann)
      m.set(ann.bucketStamp, list)
    }
    return m
  }, [annotations])

  const spikeInfo = useMemo(() => {
    const totals = points.map(p => (stacked ? ((p.upload ?? 0) + (p.download ?? 0)) : (p.value ?? 0)))
    const positives = totals.filter(v => v > 0)
    if (positives.length < 3) return { spikes: new Set<string>(), avg: 0 }
    const avg = positives.reduce((a, b) => a + b, 0) / positives.length
    const threshold = avg * 2.6
    const spikes = new Set<string>()
    points.forEach((p, i) => {
      if (totals[i] >= threshold) spikes.add(p.stamp)
    })
    return { spikes, avg }
  }, [points, stacked])

  const activeStartMs = activeRange ? Date.parse(activeRange.from) : NaN
  const activeEndMs = activeRange ? Date.parse(activeRange.to) : NaN
  const isInActiveRange = (stamp: string): boolean => {
    if (!Number.isFinite(activeStartMs) || !Number.isFinite(activeEndMs)) return false
    const t = Date.parse(stamp)
    return Number.isFinite(t) && t >= activeStartMs && t < activeEndMs
  }

  if (!points.some(p => (stacked ? p.upload != null || p.download != null : p.value != null))) {
    return (
      <div className="grid h-48 place-items-center rounded-xl border border-dashed border-border/70 bg-muted/15 text-sm text-muted-foreground">
        当前区间暂无已同步的已结束连接。
      </div>
    )
  }

  const finishBrush = () => {
    if (brushStart && brushEnd) {
      if (brushStart !== brushEnd && onBrushRange) {
        const t1 = Date.parse(brushStart)
        const t2 = Date.parse(brushEnd)
        if (Number.isFinite(t1) && Number.isFinite(t2)) {
          onBrushRange(t1 < t2 ? brushStart : brushEnd, t1 < t2 ? brushEnd : brushStart)
        }
      } else if (brushStart === brushEnd && onSelectBar) {
        const pt = points.find(p => p.stamp === brushStart)
        if (pt && (stacked ? (pt.upload != null || pt.download != null) : pt.value != null)) {
          onSelectBar(pt)
        }
      }
    }
    setBrushStart(null)
    setBrushEnd(null)
  }

  const brushLeft = brushStart && brushEnd ? (Date.parse(brushStart) <= Date.parse(brushEnd) ? brushStart : brushEnd) : null
  const brushRight = brushStart && brushEnd ? (Date.parse(brushStart) <= Date.parse(brushEnd) ? brushEnd : brushStart) : null
  const hasActiveRange = Number.isFinite(activeStartMs) && Number.isFinite(activeEndMs)

  return (
    <div className="min-w-0 select-none" role="img" aria-label={title}>
      <div
        onMouseDown={e => { primaryBtnRef.current = e.button === 0 }}
        onMouseLeave={() => {
          if (brushStart && brushEnd && brushStart !== brushEnd) {
            finishBrush()
          } else if (brushStart) {
            setBrushStart(null)
            setBrushEnd(null)
          }
          primaryBtnRef.current = false
        }}
      >
        <ChartContainer config={config} className="h-52 w-full aspect-auto sm:h-60">
          <BarChart
            accessibilityLayer
            data={points}
            margin={{ left: -4, right: 10, top: 10, bottom: 0 }}
            onMouseDown={(state: ChartMouseState) => {
              if (!primaryBtnRef.current || (!onBrushRange && !onSelectBar) || !state?.activeLabel) return
              const lbl = String(state.activeLabel)
              setBrushStart(lbl)
              setBrushEnd(lbl)
            }}
            onMouseMove={(state: ChartMouseState) => {
              if (!brushStart || !state?.activeLabel) return
              setBrushEnd(String(state.activeLabel))
            }}
            onMouseUp={() => {
              primaryBtnRef.current = false
              finishBrush()
            }}
          >
            <CartesianGrid vertical={false} strokeDasharray="3 4" stroke="var(--border)" strokeOpacity={0.55} />
            <XAxis
              dataKey="stamp"
              tickFormatter={v => formatAxisTime(String(v), timeZone)}
              minTickGap={34}
              tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
              axisLine={false}
              tickLine={false}
            />
            <YAxis
              width={62}
              tickFormatter={format}
              tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
              axisLine={false}
              tickLine={false}
              tickCount={4}
            />
            {spikeInfo.avg > 0 && (
              <ReferenceLine y={spikeInfo.avg} stroke="var(--muted-foreground)" strokeOpacity={0.3} strokeDasharray="4 4" />
            )}
            {[...annotationMap.keys()].map(bucket => (
              <ReferenceLine
                key={`ann-${bucket}`}
                x={bucket}
                stroke="#f59e0b"
                strokeOpacity={0.7}
                strokeDasharray="2 3"
                strokeWidth={1.4}
              />
            ))}
            {brushLeft && brushRight && brushLeft !== brushRight && (
              <ReferenceArea x1={brushLeft} x2={brushRight} fill="var(--primary)" fillOpacity={0.2} stroke="var(--primary)" strokeOpacity={0.55} />
            )}
            <Tooltip
              cursor={{ fill: 'var(--primary)', fillOpacity: 0.08 }}
              content={({ active, payload }) => {
                const point = payload?.[0]?.payload as ConnectionBarPoint | undefined
                if (!active || !point) return null
                const isSpike = spikeInfo.spikes.has(point.stamp)
                const isSelected = isInActiveRange(point.stamp)
                const events = annotationMap.get(point.stamp) ?? []
                return (
                  <div className="min-w-48 rounded-xl border border-border/80 bg-card/94 px-3 py-2.5 text-xs shadow-lg backdrop-blur-xl">
                    <div className="mb-1.5 flex items-center justify-between gap-2 border-b border-border/60 pb-1.5">
                      <strong className="font-mono text-foreground tabular-nums">{formatTime(point.stamp, true)}</strong>
                      {isSpike && (
                        <span className="rounded-full bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-amber-500">
                          流量尖峰
                        </span>
                      )}
                    </div>
                    {point.uploadText != null && point.downloadText != null ? (
                      <div className="space-y-1 tabular-nums">
                        <div className="flex items-center justify-between gap-4">
                          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                            <span className="h-2 w-2 rounded-full bg-[var(--chart-1)]" />下载
                          </span>
                          <strong className="text-foreground">{point.downloadText}</strong>
                        </div>
                        <div className="flex items-center justify-between gap-4">
                          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                            <span className="h-2 w-2 rounded-full bg-[var(--chart-2)]" />上传
                          </span>
                          <strong className="text-foreground">{point.uploadText}</strong>
                        </div>
                        <div className="mt-1 flex items-center justify-between gap-3 border-t border-border/50 pt-1 text-[11px] text-muted-foreground">
                          <span>合计 {point.totalText}</span>
                          {point.connections != null && <span>{point.connections.toLocaleString()} 条</span>}
                        </div>
                      </div>
                    ) : (
                      <p className="text-muted-foreground">{point.detail}</p>
                    )}
                    {events.length > 0 && (
                      <div className="mt-1.5 space-y-1 border-t border-border/50 pt-1.5">
                        {events.slice(0, 3).map(ev => (
                          <div key={ev.id} className="flex items-start gap-1.5 text-[11px] text-amber-500">
                            <Flag size={10} className="mt-0.5 shrink-0" />
                            <span>{ev.label} · {ev.detail}</span>
                          </div>
                        ))}
                      </div>
                    )}
                    {(onSelectBar || onBrushRange) && (
                      <div className="mt-1.5 border-t border-border/50 pt-1 text-[11px] text-primary">
                        {isSelected ? '单击解除切片，或横拉框选新区间' : '单击锁定单柱 · 按住横拉框选连续区间'}
                      </div>
                    )}
                  </div>
                )
              }}
            />
            {stacked ? (
              <>
                <Bar dataKey="upload" stackId="conn" maxBarSize={28} isAnimationActive={false} cursor="crosshair">
                  {points.map(p => {
                    const dimmed = hasActiveRange && !isInActiveRange(p.stamp)
                    return <Cell key={`u-${p.stamp}`} fill="var(--color-upload)" fillOpacity={dimmed ? 0.22 : 0.92} />
                  })}
                </Bar>
                <Bar dataKey="download" stackId="conn" radius={[4, 4, 0, 0]} maxBarSize={28} isAnimationActive={false} cursor="crosshair">
                  {points.map(p => {
                    const dimmed = hasActiveRange && !isInActiveRange(p.stamp)
                    const isSpike = spikeInfo.spikes.has(p.stamp)
                    return (
                      <Cell
                        key={`d-${p.stamp}`}
                        fill={isSpike && !dimmed ? 'var(--primary)' : 'var(--color-download)'}
                        fillOpacity={dimmed ? 0.22 : 0.95}
                      />
                    )
                  })}
                </Bar>
              </>
            ) : (
              <Bar dataKey="value" radius={[4, 4, 0, 0]} maxBarSize={28} isAnimationActive={false} cursor="crosshair">
                {points.map(p => {
                  const dimmed = hasActiveRange && !isInActiveRange(p.stamp)
                  return <Cell key={`v-${p.stamp}`} fill="var(--color-value)" fillOpacity={dimmed ? 0.22 : 0.92} />
                })}
              </Bar>
            )}
          </BarChart>
        </ChartContainer>
      </div>

      <div className="mt-1.5 flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
        <div className="flex flex-wrap items-center gap-x-3.5 gap-y-1">
          {stacked ? (
            <>
              <span className="inline-flex items-center gap-1.5"><i className="legend-dot download" />下载</span>
              <span className="inline-flex items-center gap-1.5"><i className="legend-dot upload" />上传</span>
            </>
          ) : (
            <span>{seriesLabel}</span>
          )}
          {spikeInfo.spikes.size > 0 && (
            <span className="text-amber-500">{`${spikeInfo.spikes.size} 处流量尖峰`}</span>
          )}
          {annotations.length > 0 && (
            <span className="inline-flex items-center gap-1 text-amber-500">
              <Flag size={10} />
              {`${annotations.length} 条运维变更`}
            </span>
          )}
        </div>
        <span>{onBrushRange ? `单击切片 · 横拉框选区间 · ${tzLabel}` : tzLabel}</span>
      </div>

      {annotations.length > 0 && onSelectBar && (
        <div className="mt-2 flex flex-wrap items-center gap-1.5 border-t border-border/50 pt-2">
          <span className="inline-flex items-center gap-1 text-[10.5px] font-medium text-amber-500">
            <Flag size={10} />
            变更事件
          </span>
          {annotations.slice(0, 6).map(ev => (
            <button
              key={ev.id}
              type="button"
              onClick={() => {
                const pt = points.find(p => p.stamp === ev.bucketStamp)
                if (pt) onSelectBar(pt)
              }}
              className="inline-flex items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/8 px-2 py-0.5 text-[10.5px] text-amber-600 transition-colors hover:border-amber-500/60 hover:bg-amber-500/15 dark:text-amber-300"
              title={`${formatTime(ev.stamp, true)} · ${ev.label} · ${ev.detail}`}
            >
              <span className="font-mono tabular-nums">{formatTimeOfDay(ev.stamp, timeZone)}</span>
              <span className="max-w-32 truncate">{ev.label}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
