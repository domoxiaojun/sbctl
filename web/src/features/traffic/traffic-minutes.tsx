import { lazy, Suspense, useMemo, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button as AntButton, Collapse, Segmented } from 'antd'
import { ChevronLeft, ChevronRight, Clock, RotateCcw } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DateTimeField } from '@/shared/ui/date-time-field'
import { extractDateTimeParts, formatRate, formatTime, operationNames, parseTimeInTimeZone } from '@/shared/lib/format'
import { useTimezone } from '@/shared/lib/timezone'
import { toast } from '@/shared/lib/toast'
import { minuteNavigation } from '@/shared/lib/traffic'
import type { AnalysisSearch } from '@/shared/lib/connection-analysis'
import { DataState, StaleErrorBanner } from '@/shared/ui/common'
import type { TimelineAnnotation } from './analysis-chart'

const AnalysisChart = lazy(() => import('./analysis-chart'))
const localInputInTz = (stamp: number, tz: string) => {
  const p = extractDateTimeParts(stamp, tz)
  return p ? `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}` : ''
}
type Props = { node?: string; search: AnalysisSearch; update: (next: AnalysisSearch) => void }

function MinuteGraph({
  report,
  annotations,
  onBrushRange,
}: {
  report: Schema['LiveMinuteReport']
  annotations: TimelineAnnotation[]
  onBrushRange: (startStamp: string, endStamp: string) => void
}) {
  const { label: tzLabel } = useTimezone()
  const [view, setView] = useState<'avg' | 'peak' | 'connections'>('avg')
  const [showTable, setShowTable] = useState(false)
  const [tablePage, setTablePage] = useState(0)
  const pageEnd = Math.max(0, report.points.length - 60 * tablePage)
  const tableRows = report.points.slice(Math.max(0, pageEnd - 60), pageEnd).reverse()
  const format = view === 'connections' ? (n: number) => String(Number(n.toFixed(1))) : formatRate
  const coverage = (p: Schema['LiveMinutePoint']) => view === 'connections'
    ? { nodes: p.sampled_nodes, samples: p.sample_count }
    : { nodes: p.rate_nodes ?? p.sampled_nodes, samples: p.rate_sample_count ?? p.sample_count }

  const stats = useMemo(() => {
    let peakDown = 0
    let peakUp = 0
    let peakConn = 0
    let downSum = 0
    let downCnt = 0
    for (const p of report.points) {
      const d = p.avg_download_bps ?? 0
      const u = p.avg_upload_bps ?? 0
      if (d > peakDown) peakDown = d
      if (u > peakUp) peakUp = u
      if ((p.avg_active_connections ?? 0) > peakConn) peakConn = p.avg_active_connections ?? 0
      if (p.avg_download_bps != null) {
        downSum += d
        downCnt++
      }
    }
    return { peakDown, peakUp, peakConn, avgDown: downCnt > 0 ? Math.round(downSum / downCnt) : 0 }
  }, [report.points])

  const points = report.points.map(p => {
    const first = view === 'connections' ? p.avg_active_connections : view === 'peak' ? p.peak_node_upload_bps : p.avg_upload_bps
    const second = view === 'connections' ? undefined : view === 'peak' ? p.peak_node_download_bps : p.avg_download_bps
    const values = [first, second].filter(v => v !== undefined).map(v => v == null ? '未知' : format(v)).join(' / ')
    const measured = coverage(p)
    return { stamp: p.timestamp, first, second, detail: `${values} · ${measured.nodes}/${report.expected_node_count} 台 · ${measured.samples} 样本` }
  })

  return (
    <div className="space-y-3.5">
      <div className="grid gap-2.5 sm:grid-cols-3">
        <div className="rounded-xl border border-border/70 bg-muted/20 px-3.5 py-2.5">
          <div className="text-[11px] text-muted-foreground">区间下载峰值 / 均值</div>
          <div className="mt-1 text-base font-semibold tabular-nums text-foreground">
            {formatRate(stats.peakDown)}
            <span className="ml-2 text-xs font-normal text-muted-foreground">均 {formatRate(stats.avgDown)}</span>
          </div>
        </div>
        <div className="rounded-xl border border-border/70 bg-muted/20 px-3.5 py-2.5">
          <div className="text-[11px] text-muted-foreground">区间上传峰值</div>
          <div className="mt-1 text-base font-semibold tabular-nums text-foreground">{formatRate(stats.peakUp)}</div>
        </div>
        <div className="rounded-xl border border-border/70 bg-muted/20 px-3.5 py-2.5">
          <div className="text-[11px] text-muted-foreground">峰值活跃连接 / 采样覆盖</div>
          <div className="mt-1 text-base font-semibold tabular-nums text-foreground">
            {Math.round(stats.peakConn)}
            <span className="ml-2 text-xs font-normal text-muted-foreground">
              {report.points.filter(p => coverage(p).samples > 0).length}/{report.points.length} 分钟有数据
            </span>
          </div>
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs text-muted-foreground tabular-nums">
          {formatTime(report.from, true)} ~ {formatTime(report.to, true)}
        </span>
        <Segmented
          size="small"
          aria-label="分钟趋势指标"
          value={view}
          onChange={v => setView(v as 'avg' | 'peak' | 'connections')}
          options={[
            { value: 'avg', label: '平均速率之和' },
            { value: 'peak', label: '单节点峰值' },
            { value: 'connections', label: '活跃连接数' },
          ]}
        />
      </div>

      <Suspense fallback={<div className="h-52 sm:h-56" />}>
        <AnalysisChart
          title="持久化分钟趋势"
          points={points}
          first={view === 'connections' ? '活跃连接' : '上传'}
          second={view === 'connections' ? undefined : '下载'}
          format={format}
          annotations={annotations}
          onBrushRange={onBrushRange}
        />
      </Suspense>

      <Collapse
        size="small"
        activeKey={showTable ? ['coverage'] : []}
        onChange={keys => setShowTable(Array.isArray(keys) ? keys.includes('coverage') : keys === 'coverage')}
        items={[{
          key: 'coverage',
          label: '查看每分钟采样明细与在线节点覆盖',
          children: (
            <div className="max-h-64 overflow-auto">
              <table className="w-full text-left text-xs">
                <thead>
                  <tr className="text-muted-foreground">
                    <th className="py-1.5 font-medium">{`分钟（${tzLabel}）`}</th>
                    <th className="py-1.5 font-medium">连接节点</th>
                    <th className="py-1.5 font-medium">速率节点</th>
                    <th className="py-1.5 font-medium">速率 / 全部样本</th>
                    <th className="py-1.5 font-medium">平均上传 / 下载</th>
                  </tr>
                </thead>
                <tbody>
                  {tableRows.map(p => (
                    <tr className="border-t border-border/50" key={p.timestamp}>
                      <td className="py-2 font-mono tabular-nums">{formatTime(p.timestamp, true)}</td>
                      <td className="tabular-nums">{p.sampled_nodes}/{report.expected_node_count}</td>
                      <td className="tabular-nums">{p.rate_nodes ?? p.sampled_nodes}/{report.expected_node_count}</td>
                      <td className="tabular-nums">{p.rate_sample_count ?? p.sample_count} / {p.sample_count}</td>
                      <td className="tabular-nums">{p.avg_upload_bps == null ? '未知' : formatRate(p.avg_upload_bps)} / {p.avg_download_bps == null ? '未知' : formatRate(p.avg_download_bps)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {report.points.length > 60 && (
                <div className="flex flex-wrap items-center gap-2 py-2">
                  <AntButton size="small" disabled={!tablePage} onClick={() => setTablePage(tablePage - 1)}>较新 60 分钟</AntButton>
                  <AntButton size="small" disabled={pageEnd <= 60} onClick={() => setTablePage(tablePage + 1)}>较早 60 分钟</AntButton>
                </div>
              )}
            </div>
          ),
        }]}
      />
    </div>
  )
}

export function TrafficMinutes({ node, search, update }: Props) {
  const range = search.minute_range ?? 60
  const [openedAt] = useState(Date.now)
  const query = useQuery({
    queryKey: ['traffic-live-minutes', node, range, search.minute_to],
    queryFn: ({ signal }) => api.trafficMinutes({ node, minutes: range, to: search.minute_to }, signal),
    staleTime: 50_000,
    refetchInterval: search.minute_to ? false : 60_000,
  })
  const opsQuery = useQuery({
    queryKey: ['traffic-timeline-operations'],
    queryFn: ({ signal }) => api.operations({ page: 1, page_size: 40 }, signal),
    staleTime: 60_000,
  })
  const minuteAnnotations = useMemo<TimelineAnnotation[]>(() => {
    const rep = query.data
    const ops = opsQuery.data?.items ?? []
    if (!rep || !ops.length || !rep.points.length) return []
    const pts = rep.points
    const startMs = Date.parse(rep.from)
    const endMs = Date.parse(rep.to)
    if (!Number.isFinite(startMs) || !Number.isFinite(endMs)) return []
    const out: TimelineAnnotation[] = []
    for (const op of ops) {
      const ts = Date.parse(op.created_at)
      if (!Number.isFinite(ts) || ts < startMs || ts >= endMs) continue
      // Snap to nearest minute point in the current report
      let nearest = pts[0].timestamp
      let bestDiff = Infinity
      for (const p of pts) {
        const diff = Math.abs(Date.parse(p.timestamp) - ts)
        if (diff < bestDiff) {
          bestDiff = diff
          nearest = p.timestamp
        }
      }
      out.push({
        id: op.id,
        stamp: op.created_at,
        bucketStamp: nearest,
        label: operationNames[op.kind] ?? op.kind,
        detail: op.subject || '全局变更',
      })
    }
    return out
  }, [query.data, opsQuery.data?.items])

  const handleBrush = (startStamp: string, endStamp: string) => {
    const sMs = Date.parse(startStamp)
    const eMs = Date.parse(endStamp)
    if (!Number.isFinite(sMs) || !Number.isFinite(eMs)) return
    const spanMin = Math.max(1, Math.round(Math.abs(eMs - sMs) / 60_000))
    const nextRange: 60 | 360 | 1440 = spanMin <= 90 ? 60 : spanMin <= 420 ? 360 : 1440
    update({ minute_range: nextRange, minute_to: new Date(Math.max(sMs, eMs) + 60_000).toISOString() })
  }
  const now = Date.parse(query.data?.as_of ?? '') || openedAt
  const paging = query.data ? minuteNavigation(query.data, range) : undefined
  const earliest = paging?.oldest ?? now - 7 * 86_400_000

  return (
    <section className="panel min-w-0 overflow-hidden" aria-label="分钟回看">
      <header className="flex flex-wrap items-center justify-between gap-2.5 border-b px-4 py-3 sm:px-5">
        <div className="flex flex-wrap items-center gap-2.5">
          <Clock size={15} className="text-primary" aria-hidden />
          <h2 className="text-sm font-semibold">分钟级回看</h2>
          <Segmented
            size="small"
            aria-label="回看范围"
            value={range}
            onChange={r => update({ minute_range: r as 60 | 360 | 1440 })}
            options={[
              { value: 60, label: '1 小时' },
              { value: 360, label: '6 小时' },
              { value: 1440, label: '24 小时' },
            ]}
          />
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-1">
            <AntButton size="small" icon={<ChevronLeft size={13} />} disabled={!paging?.earlier} onClick={() => update({ minute_to: paging?.earlier })}>
              更早
            </AntButton>
            <AntButton size="small" disabled={!search.minute_to || !paging} onClick={() => update({ minute_to: paging?.later })}>
              更晚 <ChevronRight size={13} className="inline" />
            </AntButton>
            {search.minute_to && (
              <AntButton size="small" type="text" icon={<RotateCcw size={12} />} onClick={() => update({ minute_to: undefined })}>
                回到最近
              </AntButton>
            )}
          </div>
          <MinuteEndInput key={search.minute_to ?? 'current'} stamp={search.minute_to} earliest={earliest} now={now} onSelect={minute_to => update({ minute_to })} />
        </div>
      </header>

      <div className="min-w-0 p-4 sm:p-5">
        {query.data ? (
          <>
            <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />
            <MinuteGraph
              key={`${node ?? 'all'}/${range}/${search.minute_to ?? 'now'}`}
              report={query.data}
              annotations={minuteAnnotations}
              onBrushRange={handleBrush}
            />
          </>
        ) : (
          <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />
        )}
      </div>
    </section>
  )
}

function MinuteEndInput({ stamp, earliest, now, onSelect }: { stamp?: string; earliest: number; now: number; onSelect: (value: string) => void }) {
  const { timeZone } = useTimezone()
  const [draft, setDraft] = useState(() => stamp ? localInputInTz(Date.parse(stamp), timeZone) : '')
  const apply = (e: FormEvent) => {
    e.preventDefault()
    const value = parseTimeInTimeZone(draft, timeZone, now)
    if (value === null) {
      toast.warning('请输入有效的时间（例如 YYYY-MM-DD HH:mm）')
      return
    }
    if (value <= earliest || value > now) {
      toast.warning(`定位时间需在留存范围内（${formatTime(new Date(earliest).toISOString(), true)} ~ 当前）`)
      return
    }
    onSelect(new Date(value).toISOString())
  }
  return (
    <form className="flex max-w-full items-center gap-1.5" onSubmit={apply}>
      <div className="w-44 text-xs">
        <DateTimeField ariaLabel="回看截至时间" value={draft} minMs={earliest + 60_000} maxMs={now} placeholder="跳转截至时间…" onChange={setDraft} />
      </div>
      <AntButton size="small" htmlType="submit" disabled={!draft}>定位</AntButton>
    </form>
  )
}
