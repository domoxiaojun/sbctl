import { useMemo } from 'react'
import { Bar, BarChart, CartesianGrid, Line, LineChart, XAxis, YAxis } from 'recharts'
import { ChartContainer, ChartTooltip, type ChartConfig } from '@/components/ui/chart'
import { formatTime } from '@/lib/format'
import { useTimezone } from '@/lib/timezone'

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
}
type Props = { points: AnalysisPoint[]; title: string; first: string; second?: string; format: (value: number) => string }

export default function AnalysisChart({ points, title, first, second, format }: Props) {
  const { label: tzLabel } = useTimezone()
  const config = useMemo<ChartConfig>(
    () => ({ first: { label: first, color: 'var(--chart-1)' }, second: { label: second, color: 'var(--chart-2)' } }),
    [first, second],
  )
  const renderFirstDot = useMemo(() => (props: { cx?: number; cy?: number; index?: number; stroke?: string }) => {
    const idx = props.index ?? -1
    const pt = points[idx]
    if (!pt || pt.first == null || typeof props.cx !== 'number' || typeof props.cy !== 'number') {
      return <g key={`first-empty-${idx}`} />
    }
    const isolated = points[idx - 1]?.first == null && points[idx + 1]?.first == null
    if (points.length >= 100 && !isolated) return <g key={`first-skip-${idx}`} />
    return <circle key={`first-dot-${idx}`} cx={props.cx} cy={props.cy} r={2.5} fill={props.stroke ?? 'currentColor'} />
  }, [points])
  const renderSecondDot = useMemo(() => (props: { cx?: number; cy?: number; index?: number; stroke?: string }) => {
    const idx = props.index ?? -1
    const pt = points[idx]
    if (!pt || pt.second == null || typeof props.cx !== 'number' || typeof props.cy !== 'number') {
      return <g key={`second-empty-${idx}`} />
    }
    const isolated = points[idx - 1]?.second == null && points[idx + 1]?.second == null
    if (points.length >= 100 && !isolated) return <g key={`second-skip-${idx}`} />
    return <circle key={`second-dot-${idx}`} cx={props.cx} cy={props.cy} r={2.5} fill={props.stroke ?? 'currentColor'} />
  }, [points])
  if (!points.some(p => p.first != null || p.second != null)) return <p className="p-6 text-center text-sm text-muted-foreground">当前区间暂无可绘制的观测记录。</p>
  return <div className="min-w-0" role="img" aria-label={title}>
    <ChartContainer config={config} className="h-44 w-full aspect-auto sm:h-52"><LineChart accessibilityLayer data={points} margin={{ left: 0, right: 12, top: 10, bottom: 0 }}>
      <CartesianGrid vertical={false} strokeDasharray="3 4" /><XAxis dataKey="stamp" tickFormatter={v => formatTime(v, true).slice(5, -3)} minTickGap={35} axisLine={false} tickLine={false} /><YAxis width={65} tickFormatter={format} axisLine={false} tickLine={false} />
      <ChartTooltip filterNull={false} content={({ active, payload }) => { const point = payload?.[0]?.payload as AnalysisPoint | undefined; return active && point ? <div className="chart-tooltip"><strong>{formatTime(point.stamp, true)}</strong><p>{point.detail}</p></div> : null }} />
      <Line dataKey="first" name={first} type="linear" stroke="var(--color-first)" strokeWidth={2} dot={renderFirstDot} connectNulls={false} isAnimationActive={false} />
      {second && <Line dataKey="second" name={second} type="linear" stroke="var(--color-second)" strokeDasharray="5 3" strokeWidth={2} dot={renderSecondDot} connectNulls={false} isAnimationActive={false} />}
    </LineChart></ChartContainer>
    <p className="text-xs text-muted-foreground">{first}{second && `（实线） · ${second}（虚线）`} · {tzLabel}</p>
  </div>
}

export function ConnectionBarChart({
  points,
  title,
  stacked,
  seriesLabel,
  format,
}: {
  points: ConnectionBarPoint[]
  title: string
  stacked: boolean
  seriesLabel: string
  format: (value: number) => string
}) {
  const config = useMemo<ChartConfig>((): ChartConfig => stacked
    ? { upload: { label: '上传', color: 'var(--chart-2)' }, download: { label: '下载', color: 'var(--chart-1)' } }
    : { value: { label: seriesLabel, color: 'var(--chart-1)' } }, [stacked, seriesLabel])
  if (!points.some(p => (stacked ? p.upload != null || p.download != null : p.value != null))) {
    return <p className="p-6 text-center text-sm text-muted-foreground">当前区间暂无已同步的已结束连接。</p>
  }
  return <div className="min-w-0" role="img" aria-label={title}>
    <ChartContainer config={config} className="h-48 w-full aspect-auto sm:h-56">
      <BarChart accessibilityLayer data={points} margin={{ left: 0, right: 12, top: 10, bottom: 0 }}>
        <CartesianGrid vertical={false} strokeDasharray="3 4" />
        <XAxis dataKey="stamp" tickFormatter={v => formatTime(v, true).slice(5, -3)} minTickGap={35} axisLine={false} tickLine={false} />
        <YAxis width={65} tickFormatter={format} axisLine={false} tickLine={false} />
        <ChartTooltip content={({ active, payload }) => {
          const point = payload?.[0]?.payload as ConnectionBarPoint | undefined
          if (!active || !point) return null
          return <div className="chart-tooltip">
            <strong>{formatTime(point.stamp, true)}</strong>
            {point.uploadText != null && point.downloadText != null ? <>
              <p>上传 {point.uploadText} · 下载 {point.downloadText}</p>
              <p>合计 {point.totalText}{point.connections != null ? ` · ${point.connections.toLocaleString()} 条连接` : ''}</p>
            </> : <p>{point.detail}</p>}
          </div>
        }} />
        {stacked ? <>
          <Bar dataKey="upload" stackId="conn" fill="var(--color-upload)" maxBarSize={28} isAnimationActive={false} />
          <Bar dataKey="download" stackId="conn" fill="var(--color-download)" radius={[3, 3, 0, 0]} maxBarSize={28} isAnimationActive={false} />
        </> : <Bar dataKey="value" fill="var(--color-value)" radius={[3, 3, 0, 0]} maxBarSize={28} isAnimationActive={false} />}
      </BarChart>
    </ChartContainer>
    <div className="mt-1 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
      {stacked ? <>
        <span className="inline-flex items-center gap-1.5"><i className="legend-dot upload" />上传</span>
        <span className="inline-flex items-center gap-1.5"><i className="legend-dot download" />下载</span>
      </> : <span>{seriesLabel}</span>}
      <span>按建立时间分桶（UTC+8）· 无记录时段留白</span>
    </div>
  </div>
}
