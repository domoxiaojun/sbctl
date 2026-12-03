import { CartesianGrid, Line, LineChart, XAxis, YAxis } from 'recharts'
import { ChartContainer, ChartTooltip } from '@/components/ui/chart'
import { formatTime } from '@/lib/format'

export type AnalysisPoint = { stamp: string; first: number | null; second?: number | null; detail: string }
type Props = { points: AnalysisPoint[]; title: string; first: string; second?: string; format: (value: number) => string }

export default function AnalysisChart({ points, title, first, second, format }: Props) {
  if (!points.some(p => p.first != null || p.second != null)) return <p className="p-6 text-center text-sm text-muted-foreground">当前区间暂无可绘制的观测记录。</p>
  const config = { first: { label: first, color: 'var(--chart-1)' }, second: { label: second, color: 'var(--chart-2)' } }
  const dots = (key: 'first' | 'second') => points.length < 100 || points.some((p, i) => p[key] != null && points[i-1]?.[key] == null && points[i+1]?.[key] == null) ? { r: 2 } : false
  return <div className="min-w-0" role="img" aria-label={title}>
    <ChartContainer config={config} className="h-44 w-full aspect-auto sm:h-52"><LineChart accessibilityLayer data={points} margin={{ left: 0, right: 12, top: 10, bottom: 0 }}>
      <CartesianGrid vertical={false} strokeDasharray="3 4" /><XAxis dataKey="stamp" tickFormatter={v => formatTime(v, true).slice(5, -3)} minTickGap={35} axisLine={false} tickLine={false} /><YAxis width={65} tickFormatter={format} axisLine={false} tickLine={false} />
      <ChartTooltip filterNull={false} content={({ active, payload }) => { const point = payload?.[0]?.payload as AnalysisPoint | undefined; return active && point ? <div className="chart-tooltip"><strong>{formatTime(point.stamp, true)}</strong><p>{point.detail}</p></div> : null }} />
      <Line dataKey="first" name={first} type="linear" stroke="var(--color-first)" strokeWidth={2} dot={dots('first')} connectNulls={false} isAnimationActive={false} />
      {second && <Line dataKey="second" name={second} type="linear" stroke="var(--color-second)" strokeDasharray="5 3" strokeWidth={2} dot={points.length < 100 ? { r: 2 } : false} connectNulls={false} isAnimationActive={false} />}
    </LineChart></ChartContainer>
    <p className="text-xs text-muted-foreground">{first}{second && `（实线） · ${second}（虚线）`} · UTC+8</p>
  </div>
}
