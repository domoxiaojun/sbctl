import { Collapse } from 'antd'
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from 'recharts'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { ChartContainer, ChartTooltip, type ChartConfig } from '@/components/ui/chart'
import { exactBytes, formatBytes, usageChartScale } from '@/lib/format'
import { monthRange } from '@/lib/traffic'
const config = { upload: { label: '上传', color: 'var(--chart-2)' }, download: { label: '下载', color: 'var(--chart-1)' } } satisfies ChartConfig
const statuses = { complete: '完整', partial: '记录不完整', unavailable: '无日期明细' }
type Granularity = 'hour' | 'day' | 'month'
export default function TrafficTrend({ report, onSelect, onGranularity, hourlyDisabled = false }: { report: Schema['TrafficReport']; onSelect: (from: string, to: string) => void; onGranularity: (value: Granularity) => void; hourlyDisabled?: boolean }) {
 const points = report.trend, granularity: Granularity = report.granularity ?? 'day', hourly = granularity === 'hour', monthly = granularity === 'month'
 // 小时标签为 YYYY-MM-DDTHH:00，点击定位到所在日期；月份标签为 YYYY-MM，点击定位到整月。
 const unit = hourly ? '小时' : monthly ? '个月' : '天', title = hourly ? '每小时流量' : monthly ? '每月流量' : '每日流量', shown = (date: string) => date.replace('T', ' ')
 const select = (date: string) => { if (monthly) { const range = monthRange(date); onSelect(range.from, range.to) } else onSelect(date.slice(0, 10), date.slice(0, 10)) }
 const target = monthly ? '当月' : '当天'
 const status = (point: Schema['TrafficDay']) => point.status === 'unavailable' && hourly ? '无小时明细' : point.status === 'unavailable' && monthly ? '无明细' : statuses[point.status]
 const scale = usageChartScale(points.map(p => ({ upload_bytes: p.upload_bytes ?? '0', download_bytes: p.download_bytes ?? '0' })))
 const data = points.map(p => ({ ...p, upload: p.upload_bytes === null ? null : scale.value(p.upload_bytes), download: p.download_bytes === null ? null : scale.value(p.download_bytes) }))
 const missing = points.filter(p => p.status === 'unavailable').length, partial = points.filter(p => p.status === 'partial').length
 return <section className="panel overflow-hidden" aria-label={hourly ? '小时流量趋势' : monthly ? '月流量趋势' : '日流量趋势'}>
  <div className="p-5 flex flex-wrap justify-between gap-3"><div><h2>{title}</h2><p className="text-xs text-muted-foreground mt-1">{report.trend_from} 至 {report.trend_to} · UTC+8{!report.from && (hourly ? ' · 累计视图下展示最近两天' : monthly ? ' · 累计视图下展示最近 12 个月' : ' · 累计视图下展示最近 7 天')}</p></div><div className="flex flex-wrap items-center gap-4 text-xs"><div role="group" aria-label="趋势粒度" className="flex gap-1">{([['hour', '按小时'], ['day', '按日'], ['month', '按月']] as const).map(([value, label]) => <Button key={value} size="sm" className="min-h-9" variant={granularity === value ? 'secondary' : 'ghost'} aria-pressed={granularity === value} disabled={value === 'hour' && hourlyDisabled} title={value === 'hour' && hourlyDisabled ? '按小时查看最多选择 7 天' : undefined} onClick={() => onGranularity(value)}>{label}</Button>)}</div><span className="flex items-center gap-2"><i className="legend-dot upload" />上传</span><span className="flex items-center gap-2"><i className="legend-dot download" />下载</span></div></div>
  {missing === points.length ? <div className="h-52 flex flex-col justify-center items-center px-5 text-sm text-muted-foreground"><p>{hourly ? '这段时间还没有小时明细' : monthly ? '这段时间还没有明细' : '这段时间还没有日期明细'}</p><p className="text-xs mt-2">{hourly ? '小时明细从升级后开始记录并保留约两个月，缺失时段不按零流量绘制。' : '累计用量仍保留，缺失日期不按零流量绘制。'}</p></div> : <div className="px-2 sm:px-4" role="img" aria-label={`${title}趋势，${points.length} ${unit}，${partial} ${unit}记录不完整，${missing} ${unit}无明细`}>
   <ChartContainer config={config} className="h-60 sm:h-72 w-full aspect-auto"><BarChart accessibilityLayer data={data} margin={{ left: 0, right: 12, top: 10, bottom: 4 }}>
    <CartesianGrid vertical={false} strokeDasharray="3 4" /><XAxis dataKey="date" tickFormatter={date => monthly ? date.replace('-', '/') : !hourly || date.slice(11, 13) === '00' ? date.slice(5, 10).replace('-', '/') : date.slice(11, 16)} axisLine={false} tickLine={false} minTickGap={24} /><YAxis width={58} axisLine={false} tickLine={false} tickFormatter={n => `${Number(n.toFixed(1))} ${scale.unit}`} />
    <ChartTooltip content={({ active, payload }) => { if (!active || !payload?.length) return null; const point = payload[0].payload as Schema['TrafficDay']; return <div className="chart-tooltip"><strong>{shown(point.date)}</strong><p>上传 {point.upload_bytes === null ? '未知' : formatBytes(point.upload_bytes)}</p><p>下载 {point.download_bytes === null ? '未知' : formatBytes(point.download_bytes)}</p><small>{status(point)} · 点击查看{target}明细</small></div> }} />
    <Bar cursor="pointer" onClick={(_, index) => { const point = points[index]; if (point && point.status !== 'unavailable') select(point.date) }} dataKey="upload" stackId="daily" fill="var(--color-upload)" maxBarSize={36} isAnimationActive={false} /><Bar cursor="pointer" onClick={(_, index) => { const point = points[index]; if (point && point.status !== 'unavailable') select(point.date) }} dataKey="download" stackId="daily" fill="var(--color-download)" radius={[4, 4, 0, 0]} maxBarSize={36} isAnimationActive={false} />
   </BarChart></ChartContainer>
  </div>}
  <div className="px-5 pb-4 text-xs text-muted-foreground">{partial > 0 && `${partial} ${unit}记录不完整。`}{missing > 0 && `${missing} ${unit}无明细，图表留空。`}点击柱形或下方{hourly ? '时间' : monthly ? '月份' : '日期'}可查看{target}用量。</div>
  <div className="border-t">
   <Collapse
    ghost
    size="small"
    items={[{
     key: 'trend-table',
     label: hourly ? '查看每小时数据' : monthly ? '查看每月数据' : '查看每日数据',
     children: <div className="max-h-72 overflow-auto px-1 pb-2"><table className="w-full text-left text-sm"><thead><tr><th className="py-2">{hourly ? '时间' : monthly ? '月份' : '日期'}</th><th>上传</th><th>下载</th><th>记录</th></tr></thead><tbody>{points.map(p => <tr className="border-t" key={p.date}><td><button className="min-h-11 text-primary hover:underline" onClick={() => select(p.date)} aria-label={`查看 ${shown(p.date)} 流量`}>{shown(p.date)}</button></td><td title={p.upload_bytes === null ? undefined : exactBytes(p.upload_bytes)}>{p.upload_bytes === null ? '—' : formatBytes(p.upload_bytes)}</td><td title={p.download_bytes === null ? undefined : exactBytes(p.download_bytes)}>{p.download_bytes === null ? '—' : formatBytes(p.download_bytes)}</td><td className="text-xs text-muted-foreground">{status(p)}</td></tr>)}</tbody></table></div>,
    }]}
   />
  </div>
 </section>
}
