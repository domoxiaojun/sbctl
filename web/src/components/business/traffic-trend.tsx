import { useState } from 'react'
import { Button as AntButton, Segmented, Tag } from 'antd'
import { Table2 } from 'lucide-react'
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from 'recharts'
import type { Schema } from '@/api/types'
import { ChartContainer, ChartTooltip, type ChartConfig } from '@/components/ui/chart'
import { exactBytes, formatBytes, usageChartScale } from '@/lib/format'
import { monthRange } from '@/lib/traffic'

const config = {
  upload: { label: '上传', color: 'var(--chart-2)' },
  download: { label: '下载', color: 'var(--chart-1)' },
} satisfies ChartConfig

const statuses = {
  complete: '完整',
  partial: '记录不完整',
  unavailable: '无日期明细',
}

type Granularity = 'hour' | 'day' | 'month'

export default function TrafficTrend({ report, onSelect, onGranularity, hourlyDisabled = false }: {
  report: Schema['TrafficReport']
  onSelect: (from: string, to: string) => void
  onGranularity: (value: Granularity) => void
  hourlyDisabled?: boolean
}) {
  const [showTable, setShowTable] = useState(false)
  const points = report.trend
  const granularity: Granularity = report.granularity ?? 'day'
  const hourly = granularity === 'hour'
  const monthly = granularity === 'month'
  const unit = hourly ? '小时' : monthly ? '个月' : '天'
  const title = hourly ? '每小时流量' : monthly ? '每月流量' : '每日流量'
  const shown = (date: string) => date.replace('T', ' ')
  const select = (date: string) => {
    if (monthly) {
      const range = monthRange(date)
      onSelect(range.from, range.to)
    } else {
      onSelect(date.slice(0, 10), date.slice(0, 10))
    }
  }
  const target = monthly ? '当月' : '当天'
  const status = (point: Schema['TrafficDay']) =>
    point.status === 'unavailable' && hourly
      ? '无小时明细'
      : point.status === 'unavailable' && monthly
        ? '无明细'
        : statuses[point.status]
  const scale = usageChartScale(points.map(p => ({ upload_bytes: p.upload_bytes ?? '0', download_bytes: p.download_bytes ?? '0' })))
  const data = points.map(p => ({
    ...p,
    upload: p.upload_bytes === null ? null : scale.value(p.upload_bytes),
    download: p.download_bytes === null ? null : scale.value(p.download_bytes),
  }))
  const missing = points.filter(p => p.status === 'unavailable').length
  const partial = points.filter(p => p.status === 'partial').length
  const cumulativeWindowHint = !report.from
    ? (hourly ? '累计视图下仅展示最近 2 天' : monthly ? '累计视图下展示最近 12 个月' : '累计视图下仅展示最近 7 天')
    : ''

  return (
    <section
      className="min-w-0 overflow-hidden rounded-xl border bg-card"
      aria-label={hourly ? '小时流量趋势' : monthly ? '月流量趋势' : '日流量趋势'}
    >
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b px-4 py-3">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="text-sm font-semibold">{title}</h2>
          <span className="text-xs text-muted-foreground tabular-nums">
            {report.trend_from} ~ {report.trend_to}
          </span>
          {cumulativeWindowHint && (
            <Tag color="blue" className="!m-0 !text-[11px]">{cumulativeWindowHint}</Tag>
          )}
          {partial > 0 && (
            <Tag color="warning" className="!m-0 !text-[11px]">{`${partial} ${unit}记录不完整`}</Tag>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2.5 text-xs">
          <div className="hidden items-center gap-3 text-muted-foreground sm:flex">
            <span className="inline-flex items-center gap-1.5"><i className="legend-dot upload" />上传</span>
            <span className="inline-flex items-center gap-1.5"><i className="legend-dot download" />下载</span>
          </div>
          <Segmented
            size="small"
            aria-label="趋势粒度"
            value={granularity}
            onChange={v => onGranularity(v as Granularity)}
            options={[
              { label: '按小时', value: 'hour', disabled: hourlyDisabled, title: hourlyDisabled ? '按小时查看最多选择 7 天' : undefined },
              { label: '按日', value: 'day' },
              { label: '按月', value: 'month' },
            ]}
          />
          <AntButton
            size="small"
            type={showTable ? 'primary' : 'default'}
            ghost={showTable}
            icon={<Table2 size={13} />}
            onClick={() => setShowTable(prev => !prev)}
          >
            {hourly ? '每小时数据' : monthly ? '每月数据' : '每日数据'}
          </AntButton>
        </div>
      </div>

      {missing === points.length ? (
        <div className="flex h-48 flex-col items-center justify-center px-5 text-center text-sm text-muted-foreground">
          <p>{hourly ? '这段时间还没有小时明细' : monthly ? '这段时间还没有月度明细' : '这段时间还没有日期明细'}</p>
          <p className="mt-1.5 text-xs">
            {hourly ? '小时明细保留约两个月，缺失时段不按零流量绘制。' : '缺失日期不按零流量绘制，可切换其他时间范围查看。'}
          </p>
        </div>
      ) : (
        <div
          className="px-2 pt-3 pb-2 sm:px-4"
          role="img"
          aria-label={`${title}趋势，${points.length} ${unit}，${partial} ${unit}记录不完整，${missing} ${unit}无明细`}
        >
          <ChartContainer config={config} className="h-56 w-full aspect-auto sm:h-64">
            <BarChart accessibilityLayer data={data} margin={{ left: 0, right: 12, top: 8, bottom: 2 }}>
              <CartesianGrid vertical={false} strokeDasharray="3 4" />
              <XAxis
                dataKey="date"
                tickFormatter={date =>
                  monthly
                    ? date.replace('-', '/')
                    : !hourly || date.slice(11, 13) === '00'
                      ? date.slice(5, 10).replace('-', '/')
                      : date.slice(11, 16)
                }
                axisLine={false}
                tickLine={false}
                minTickGap={24}
              />
              <YAxis
                width={56}
                axisLine={false}
                tickLine={false}
                tickFormatter={n => `${Number(n.toFixed(1))} ${scale.unit}`}
              />
              <ChartTooltip
                content={({ active, payload }) => {
                  if (!active || !payload?.length) return null
                  const point = payload[0].payload as Schema['TrafficDay']
                  return (
                    <div className="chart-tooltip">
                      <strong>{shown(point.date)}</strong>
                      <p>上传 {point.upload_bytes === null ? '未知' : formatBytes(point.upload_bytes)}</p>
                      <p>下载 {point.download_bytes === null ? '未知' : formatBytes(point.download_bytes)}</p>
                      <small>{status(point)} · 点击定位{target}</small>
                    </div>
                  )
                }}
              />
              <Bar
                cursor="pointer"
                onClick={(_, index) => {
                  const point = points[index]
                  if (point && point.status !== 'unavailable') select(point.date)
                }}
                dataKey="upload"
                stackId="daily"
                fill="var(--color-upload)"
                maxBarSize={32}
                isAnimationActive={false}
              />
              <Bar
                cursor="pointer"
                onClick={(_, index) => {
                  const point = points[index]
                  if (point && point.status !== 'unavailable') select(point.date)
                }}
                dataKey="download"
                stackId="daily"
                fill="var(--color-download)"
                radius={[4, 4, 0, 0]}
                maxBarSize={32}
                isAnimationActive={false}
              />
            </BarChart>
          </ChartContainer>
          <div className="mt-1 flex flex-wrap items-center justify-between gap-2 px-2 pb-1 text-[11px] text-muted-foreground">
            <span>{`点击柱形可下钻查看${target}用量`}</span>
            {missing > 0 && <span>{missing} {unit}无明细（已留空）</span>}
          </div>
        </div>
      )}

      {showTable && (
        <div className="max-h-64 overflow-auto border-t bg-muted/15 px-4 py-2">
          <table className="w-full text-left text-xs sm:text-sm">
            <thead>
              <tr className="text-muted-foreground">
                <th className="py-1.5 font-medium">{hourly ? '时间' : monthly ? '月份' : '日期'}</th>
                <th className="py-1.5 font-medium">上传</th>
                <th className="py-1.5 font-medium">下载</th>
                <th className="py-1.5 font-medium">状态</th>
              </tr>
            </thead>
            <tbody>
              {points.map(p => (
                <tr className="border-t" key={p.date}>
                  <td className="py-1.5">
                    <button
                      type="button"
                      className="text-primary hover:underline tabular-nums"
                      onClick={() => select(p.date)}
                      aria-label={`查看 ${shown(p.date)} 流量`}
                    >
                      {shown(p.date)}
                    </button>
                  </td>
                  <td className="tabular-nums" title={p.upload_bytes === null ? undefined : exactBytes(p.upload_bytes)}>
                    {p.upload_bytes === null ? '—' : formatBytes(p.upload_bytes)}
                  </td>
                  <td className="tabular-nums" title={p.download_bytes === null ? undefined : exactBytes(p.download_bytes)}>
                    {p.download_bytes === null ? '—' : formatBytes(p.download_bytes)}
                  </td>
                  <td className="text-xs text-muted-foreground">{status(p)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
