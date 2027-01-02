import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import type { Schema, Quality } from '@/api/types'
import { DataState, Pagination } from '@/shared/ui/common'
import { DataFreshness } from '@/shared/ui/status'
import { SortableTh } from '@/shared/ui/sortable-header'
import { sortRows, toggleSort, type SortDir, type SortState } from '@/shared/lib/table-sort'
import { exactBytes, formatBytes, formatTime, totalBytes } from '@/shared/lib/format'
import { sourceIpDrill, trafficProtocolLabel, type TrafficFilters } from '@/shared/lib/traffic'

type Row = {
  id: string; name: string; source: string; retired: boolean
  node: string; nodeName: string; quality: Quality
  upload_bytes: string; download_bytes: string; started_at: string
}
type LedgerSortKey = 'name' | 'node' | 'upload' | 'download' | 'total' | 'started_at'

const pageSize = 10
const missing: Record<NonNullable<TrafficFilters['scope']>, string> = {
  inbounds: '没有可显示的入口记录',
  outbounds: '没有可显示的出站分流记录',
  local: '没有匹配的本地命名用户',
}

export function TrafficLedgerTable({ nodes, scope, sort, from, to }: {
  nodes: Schema['Node'][]; scope: NonNullable<TrafficFilters['scope']>; sort?: TrafficFilters['sort']; from?: string; to?: string
}) {
  const [selectedPage, setPage] = useState(1)
  const [colSort, setColSort] = useState<SortState<LedgerSortKey>>(() =>
    sort === 'name' ? { key: 'name', dir: 'asc' } : { key: 'total', dir: 'desc' },
  )
  const handleSort = (column: LedgerSortKey, defaultDir: SortDir) => {
    setColSort(prev => toggleSort(prev, column, defaultDir))
    setPage(1)
  }
  const rawRows = nodes.flatMap<Row>(node => {
    const link = { node: node.id, nodeName: node.name, quality: node.quality }
    if (scope === 'local') return node.local_users.map(user => ({
      ...user, ...link, id: JSON.stringify([node.id, user.name]), source: '本地用户', retired: !user.active,
    }))
    if (scope === 'outbounds') return node.outbounds.map(outbound => ({
      ...outbound, ...link, id: JSON.stringify([node.id, outbound.tag]), name: outbound.tag, source: '出站', retired: !outbound.active,
    }))
    return node.inbounds.map(inbound => ({
      ...inbound, ...link, id: JSON.stringify([node.id, inbound.inbound_id || inbound.protocol, inbound.tag]), name: inbound.tag,
      source: `${trafficProtocolLabel(inbound.protocol)}${inbound.port ? ` · :${inbound.port}` : ''}`, retired: !inbound.active,
    }))
  })
  const rows = sortRows(rawRows, colSort, {
    name: row => row.name,
    node: row => row.nodeName,
    upload: row => BigInt(row.upload_bytes),
    download: row => BigInt(row.download_bytes),
    total: row => BigInt(totalBytes(row)),
    started_at: row => Date.parse(row.started_at || row.quality.started_at || '') || 0,
  }, row => row.name)
  if (!rows.length) return <DataState title={missing[scope]} />
  const page = Math.min(selectedPage, Math.max(1, Math.ceil(rows.length / pageSize)))
  const items = rows.slice((page - 1) * pageSize, page * pageSize)
  const bytes = (value: string) => <span className="numeric whitespace-nowrap" title={exactBytes(value)}>{formatBytes(value)}</span>
  return <>
    <div className="min-w-0 overflow-x-auto">
      <table className="w-full text-left text-xs sm:text-sm">
        <thead className="border-b bg-muted/60 text-muted-foreground"><tr>
          <SortableTh column="name" label="名称" sort={colSort} onSort={handleSort} defaultDir="asc" className="px-3 py-2" />
          <SortableTh column="node" label="节点" sort={colSort} onSort={handleSort} defaultDir="asc" className="hidden px-3 py-2 sm:table-cell" />
          <SortableTh column="upload" label="上传" sort={colSort} onSort={handleSort} className="hidden px-3 py-2 lg:table-cell" />
          <SortableTh column="download" label="下载" sort={colSort} onSort={handleSort} className="hidden px-3 py-2 lg:table-cell" />
          <SortableTh column="total" label="合计" sort={colSort} onSort={handleSort} className="px-3 py-2" />
          <SortableTh column="started_at" label="开始统计" sort={colSort} onSort={handleSort} className="hidden px-3 py-2 xl:table-cell" />
        </tr></thead>
        <tbody className="divide-y">{items.map(row => {
          const nodeLink = <Link to="/nodes/$nodeId" params={{ nodeId: row.node }} search={{}} className="break-all text-primary hover:underline">{row.nodeName}</Link>
          return <tr key={row.id} className="align-top hover:bg-muted/35">
            <td className="min-w-0 px-3 py-2.5">
              <strong className="break-all">{row.name}</strong>
              <p className="mt-1 text-xs text-muted-foreground">{row.source}{row.retired ? ' · 已移除，保留历史' : ''}</p>
              {scope === 'inbounds' && <Link to="/usage" search={sourceIpDrill(row.node, row.name, { from, to })}
                className="inline-flex min-h-9 items-center text-xs font-medium text-primary hover:underline" aria-label={`查看 ${row.name} 来源 IP 排行`}>来源 IP 排行 ↗</Link>}
              <span className="mt-1 block text-xs sm:hidden">{nodeLink}</span>
              <details className="mt-1 xl:hidden"><summary className="min-h-8 cursor-pointer py-1 text-xs text-primary">统计信息</summary>
                <p className="pb-1 text-xs text-muted-foreground">开始统计 {formatTime(row.started_at || row.quality.started_at)}</p>
                <DataFreshness quality={row.quality} compact />
              </details>
            </td>
            <td className="hidden min-w-0 px-3 py-2.5 sm:table-cell">{nodeLink}</td>
            <td className="hidden px-3 py-2.5 lg:table-cell">{bytes(row.upload_bytes)}</td>
            <td className="hidden px-3 py-2.5 lg:table-cell">{bytes(row.download_bytes)}</td>
            <td className="px-3 py-2.5">
              <strong>{bytes(totalBytes(row))}</strong>
              <small className="mt-1 block text-muted-foreground lg:hidden">↑ {bytes(row.upload_bytes)}<br />↓ {bytes(row.download_bytes)}</small>
            </td>
            <td className="hidden px-3 py-2.5 text-xs xl:table-cell">
              {formatTime(row.started_at || row.quality.started_at)}<DataFreshness quality={row.quality} compact />
            </td>
          </tr>
        })}</tbody>
      </table>
    </div>
    {rows.length > pageSize && <Pagination data={{ page, page_size: pageSize, total: rows.length }} onChange={next => setPage(next.page ?? 1)} />}
  </>
}
