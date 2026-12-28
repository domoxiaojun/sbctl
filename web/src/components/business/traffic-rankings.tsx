import { ArrowUpRight } from 'lucide-react'
import type { Schema } from '@/api/types'
import { exactBytes, formatBytes, totalBytes } from '@/lib/format'
import { sharePercent } from '@/lib/connection-analysis'
import { knownTrafficNodes, trafficRankings, trafficTotals, type TrafficFilters, type TrafficRank } from '@/lib/traffic'

function Ranking({ title, rows, onSelect }: { title: string; rows: TrafficRank[]; onSelect: (filter: TrafficFilters) => void }) {
 const maximum = rows.length ? BigInt(totalBytes(rows[0])) : 0n
 const whole = rows.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)
 return <section className="min-w-0 p-3 sm:p-4" aria-label={title}>
  <div className="mb-2 flex flex-wrap items-center justify-between gap-2"><h2>{title}</h2><span className="text-xs text-muted-foreground">前 5 名 · 点击筛选</span></div>
  {rows.length ? <ol className="divide-y">{rows.slice(0, 5).map((row, index) => {
   const rowTotal = BigInt(totalBytes(row))
   const pct = sharePercent(rowTotal, whole)
   return <li key={row.id}>
   <button className="w-full min-h-11 rounded-sm px-1 py-2 text-left hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring" aria-label={`按${row.name}筛选`} onClick={() => onSelect(row.filter)}>
    <span className="flex items-center gap-3"><span className="text-xs text-muted-foreground tabular-nums w-3">{index + 1}</span><span className="flex-1 min-w-0 truncate text-sm font-medium">{row.name}</span><strong className="numeric text-sm shrink-0" title={exactBytes(totalBytes(row))}>{formatBytes(totalBytes(row))}</strong><span className="text-xs text-muted-foreground tabular-nums shrink-0">{pct}%</span><ArrowUpRight size={14} className="shrink-0 text-muted-foreground" /></span>
    <span className="block ml-6 mt-1.5 h-1 rounded-full bg-muted overflow-hidden"><span className="block h-full rounded-full bg-primary/65" style={{ width: `${maximum ? Number(rowTotal * 10000n / maximum) / 100 : 0}%` }} /></span>
    <span className="mt-1 ml-6 flex flex-wrap gap-x-3 text-[11px] text-muted-foreground tabular-nums"><span>↑ {formatBytes(row.upload_bytes)}</span><span>↓ {formatBytes(row.download_bytes)}</span></span>
   </button>
  </li>
  })}</ol> : <p className="py-8 text-sm text-muted-foreground">当前筛选没有可排行的记录。</p>}
 </section>
}
export function TrafficRankings({ report, scope, onSelect }: { report: Schema['TrafficReport']; scope: TrafficFilters['scope']; onSelect: (filter: TrafficFilters) => void }) {
 const rows = trafficRankings(report, scope)
 const secondaryTitle = scope === 'local' ? '本地用户用量排行' : scope === 'outbounds' ? '出站分流用量排行' : '协议用量排行'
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

 return <div className="space-y-4">
  <div className="grid min-w-0 divide-y overflow-hidden rounded-lg border bg-card lg:grid-cols-2 lg:divide-x lg:divide-y-0"><Ranking title="节点用量排行" rows={rows.nodes} onSelect={onSelect} /><Ranking title={secondaryTitle} rows={rows.identities} onSelect={onSelect} /></div>
  {regionRows.length > 1 && regionTotal > 0n && (
   <section className="min-w-0 overflow-hidden rounded-lg border bg-card p-3 sm:p-4" aria-label="地区用量分布">
    <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
     <h2 className="text-sm font-semibold">地区用量分布</h2>
     <span className="text-xs text-muted-foreground">{regionRows.length} 个地区 · 上下行占比拆解</span>
    </div>
    <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
     {regionRows.slice(0, 8).map(reg => {
      const regTotal = BigInt(totalBytes(reg))
      const pct = sharePercent(regTotal, regionTotal)
      const upPct = sharePercent(BigInt(reg.upload_bytes), regTotal)
      return <div key={reg.id} className="rounded-md border bg-muted/20 px-3 py-2 space-y-1.5 text-xs">
       <div className="flex items-center justify-between gap-2">
        <span className="font-medium truncate">{reg.name} <span className="text-muted-foreground font-normal">({reg.nodeCount})</span></span>
        <strong className="tabular-nums shrink-0">{pct}%</strong>
       </div>
       <div className="h-1.5 overflow-hidden rounded-full bg-muted flex" aria-hidden>
        <span style={{ width: `${upPct}%`, background: 'var(--chart-2)' }} />
        <span style={{ width: `${Math.max(0, 100 - upPct)}%`, background: 'var(--chart-1)' }} />
       </div>
       <div className="flex items-center justify-between gap-1 text-[11px] text-muted-foreground tabular-nums">
        <span>{formatBytes(regTotal.toString())}</span>
        <span>↑{formatBytes(reg.upload_bytes)} / ↓{formatBytes(reg.download_bytes)}</span>
       </div>
      </div>
     })}
    </div>
   </section>
  )}
 </div>
}
