import { useState, type ReactNode } from 'react'
import { ArrowUpRight, ChevronDown, ChevronUp } from 'lucide-react'
import type { Schema } from '@/api/types'
import { exactBytes, formatBytes, totalBytes } from '@/lib/format'
import { sharePercent } from '@/lib/connection-analysis'
import { knownTrafficNodes, trafficRankings, trafficTotals, type TrafficFilters, type TrafficRank } from '@/lib/traffic'

export function RankingList({
  title,
  rows,
  onSelect,
  headerExtra,
  emptyText = '当前筛选没有可排行的记录。',
  badgeFor,
}: {
  title: string
  rows: TrafficRank[]
  onSelect: (filter: TrafficFilters) => void
  headerExtra?: ReactNode
  emptyText?: string
  badgeFor?: (row: TrafficRank) => ReactNode
}) {
  const [expanded, setExpanded] = useState(false)
  const maximum = rows.length ? BigInt(totalBytes(rows[0])) : 0n
  const whole = rows.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)
  const visible = expanded ? rows : rows.slice(0, 5)

  return (
    <section className="min-w-0 rounded-xl border bg-card p-4" aria-label={title}>
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-semibold">{title}</h2>
          <span className="text-xs text-muted-foreground">{`${rows.length} 项`}</span>
        </div>
        {headerExtra ?? <span className="text-[11px] text-muted-foreground">点击筛选</span>}
      </div>
      {rows.length ? (
        <>
          <ol className="divide-y">
            {visible.map((row, index) => {
              const rowTotal = BigInt(totalBytes(row))
              const pct = sharePercent(rowTotal, whole)
              const widthPct = maximum ? Number(rowTotal * 10000n / maximum) / 100 : 0
              const upRatio = rowTotal > 0n ? Number(BigInt(row.upload_bytes) * 10000n / rowTotal) / 100 : 0
              return (
                <li key={row.id}>
                  <button
                    type="button"
                    className="w-full rounded-md px-1.5 py-2 text-left transition-colors hover:bg-muted/60 focus-visible:outline-2 focus-visible:outline-ring"
                    aria-label={`按${row.name}筛选`}
                    onClick={() => onSelect(row.filter)}
                  >
                    <span className="flex items-center gap-2.5">
                      <span className={`w-4 shrink-0 text-center text-xs tabular-nums ${index < 3 ? 'font-semibold text-primary' : 'text-muted-foreground'}`}>
                        {index + 1}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-sm font-medium" data-no-i18n="">{row.name}</span>
                      {badgeFor?.(row)}
                      <strong className="numeric shrink-0 text-sm" title={exactBytes(totalBytes(row))}>
                        {formatBytes(totalBytes(row))}
                      </strong>
                      <span className="w-10 shrink-0 text-right text-xs text-muted-foreground tabular-nums">{pct}%</span>
                      <ArrowUpRight size={13} className="shrink-0 text-muted-foreground" />
                    </span>
                    <span className="mt-1.5 ml-6 block h-1.5 overflow-hidden rounded-full bg-muted/70">
                      <span className="flex h-full overflow-hidden rounded-full" style={{ width: `${widthPct}%` }}>
                        <span style={{ width: `${upRatio}%`, background: 'var(--chart-2)' }} />
                        <span style={{ width: `${Math.max(0, 100 - upRatio)}%`, background: 'var(--chart-1)' }} />
                      </span>
                    </span>
                    <span className="mt-1 ml-6 flex flex-wrap gap-x-3 text-[11px] text-muted-foreground tabular-nums">
                      <span>↑ {formatBytes(row.upload_bytes)}</span>
                      <span>↓ {formatBytes(row.download_bytes)}</span>
                    </span>
                  </button>
                </li>
              )
            })}
          </ol>
          {rows.length > 5 && (
            <button
              type="button"
              onClick={() => setExpanded(prev => !prev)}
              className="mt-2 inline-flex items-center gap-1 text-xs font-medium text-primary hover:underline"
            >
              {expanded ? <><ChevronUp size={13} />收起排行</> : <><ChevronDown size={13} />{`展开全部 ${rows.length} 项`}</>}
            </button>
          )}
        </>
      ) : (
        <p className="py-6 text-sm text-muted-foreground">{emptyText}</p>
      )}
    </section>
  )
}

export function TrafficRegionDistribution({ report, scope }: {
  report: Schema['TrafficReport']
  scope: TrafficFilters['scope']
}) {
  const nodes = knownTrafficNodes(report)
  const byRegion = new Map<string, { id: string; name: string; upload_bytes: string; download_bytes: string; nodeCount: number }>()
  for (const node of nodes) {
    const key = node.region || 'other'
    const items = scope === 'local' ? node.local_users : scope === 'outbounds' ? node.outbounds : node.inbounds
    const sum = trafficTotals(items)
    const prev = byRegion.get(key)
    byRegion.set(key, {
      id: key,
      name: node.location || node.region || '其他地区',
      ...trafficTotals(prev ? [prev, sum] : [sum]),
      nodeCount: (prev?.nodeCount ?? 0) + 1,
    })
  }
  const regionRows = [...byRegion.values()].sort((a, b) => {
    const diff = BigInt(totalBytes(b)) - BigInt(totalBytes(a))
    return diff === 0n ? a.name.localeCompare(b.name) : diff > 0n ? 1 : -1
  })
  const regionTotal = regionRows.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)
  if (regionRows.length <= 1 || regionTotal <= 0n) return null

  return (
    <section className="min-w-0 overflow-hidden rounded-xl border bg-card p-4" aria-label="地区用量分布">
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold">地区用量分布</h2>
        <span className="text-xs text-muted-foreground">{regionRows.length} 个地区 · 上下行占比</span>
      </div>
      <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
        {regionRows.slice(0, 8).map(reg => {
          const regTotal = BigInt(totalBytes(reg))
          const pct = sharePercent(regTotal, regionTotal)
          const upPct = sharePercent(BigInt(reg.upload_bytes), regTotal)
          return (
            <div key={reg.id} className="space-y-1.5 rounded-lg border bg-muted/20 px-3 py-2 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="truncate font-medium">
                  {reg.name} <span className="font-normal text-muted-foreground">({reg.nodeCount})</span>
                </span>
                <strong className="shrink-0 tabular-nums">{pct}%</strong>
              </div>
              <div className="flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
                <span style={{ width: `${upPct}%`, background: 'var(--chart-2)' }} />
                <span style={{ width: `${Math.max(0, 100 - upPct)}%`, background: 'var(--chart-1)' }} />
              </div>
              <div className="flex items-center justify-between gap-1 text-[11px] text-muted-foreground tabular-nums">
                <span>{formatBytes(regTotal.toString())}</span>
                <span>↑{formatBytes(reg.upload_bytes)} / ↓{formatBytes(reg.download_bytes)}</span>
              </div>
            </div>
          )
        })}
      </div>
    </section>
  )
}

export function TrafficRankings({ report, scope, onSelect }: {
  report: Schema['TrafficReport']
  scope: TrafficFilters['scope']
  onSelect: (filter: TrafficFilters) => void
}) {
  const rows = trafficRankings(report, scope)
  const secondaryTitle = scope === 'local' ? '本地用户用量排行' : scope === 'outbounds' ? '出站分流用量排行' : '协议用量排行'
  return (
    <div className="space-y-4">
      <div className="grid min-w-0 gap-4 lg:grid-cols-2">
        <RankingList title="节点用量排行" rows={rows.nodes} onSelect={onSelect} />
        <RankingList title={secondaryTitle} rows={rows.identities} onSelect={onSelect} />
      </div>
      <TrafficRegionDistribution report={report} scope={scope} />
    </div>
  )
}
