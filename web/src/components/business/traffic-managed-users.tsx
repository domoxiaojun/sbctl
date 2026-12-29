import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import { exactBytes, formatBytes, totalBytes } from '@/lib/format'
import { sharePercent } from '@/lib/connection-analysis'
import { DataState, StaleErrorBanner } from './common'
import { SortableTh } from './sortable-header'
import { sortRows, toggleSort, type SortDir, type SortState } from '@/lib/table-sort'

import { UserNodeFlow, type FlowFilters } from './user-node-flow'

type Props = FlowFilters & { from?: string; to?: string }
type UserSortKey = 'name' | 'upload' | 'download' | 'total'

function Bytes({ value }: { value: string }) {
  return <span className="whitespace-nowrap tabular-nums" title={exactBytes(value)}>{formatBytes(value)}</span>
}

export function ManagedUserTraffic({ node, from, to, nodes, user, update }: Props) {
  const [sort, setSort] = useState<SortState<UserSortKey>>({ key: 'total', dir: 'desc' })
  const handleSort = (column: UserSortKey, defaultDir: SortDir) => setSort(prev => toggleSort(prev, column, defaultDir))
  const params = { node, from, to, user, breakdown: '1' as const }
  const query = useQuery({
    queryKey: ['traffic-managed-users', params],
    queryFn: ({ signal }) => api.managedUserTraffic(params, signal),
    staleTime: 30_000,
  })
  const report = query.data
  const retry = () => { void query.refetch() }
  const sumUpload = (report?.rows ?? []).reduce((acc, r) => acc + BigInt(r.upload_bytes), 0n)
  const sumDownload = (report?.rows ?? []).reduce((acc, r) => acc + BigInt(r.download_bytes), 0n)
  const sumTotal = sumUpload + sumDownload
  const maxRow = report?.rows.length ? report.rows.reduce((max, r) => {
    const val = BigInt(totalBytes(r))
    return val > max ? val : max
  }, 0n) : 0n
  const sortedRows = report ? sortRows(report.rows, sort, {
    name: row => row.name || row.user_id,
    upload: row => BigInt(row.upload_bytes),
    download: row => BigInt(row.download_bytes),
    total: row => BigInt(totalBytes(row)),
  }, row => row.name || row.user_id) : []
  const truncated = !!report && report.total_users > report.rows.length

  return <section className="min-w-0 overflow-hidden rounded-lg border bg-card" aria-label="授权用户流量排行">
    <header className="flex flex-wrap items-start justify-between gap-2 border-b px-3 py-3 sm:px-4">
      <div>
        <h2>授权用户流量排行</h2>
        <p className="mt-1 text-xs text-muted-foreground">按授权账号归集节点计数。点击列头可切换排序。</p>
      </div>
      {report && <span className="rounded-full border bg-muted/45 px-2.5 py-1 text-xs text-muted-foreground">
        {report.scope === 'period' ? `${report.from} 至 ${report.to} · UTC+8` : '全部累计'}
      </span>}
    </header>
    {user && <div className="flex flex-wrap items-center gap-3 border-b bg-muted/40 px-4 py-2 text-sm">
      <span className="break-all">当前账号 · {report?.rows[0]?.name || user}</span>
      <button className="min-h-10 text-primary hover:underline" onClick={() => update({ managed_user: undefined })}>查看所有用户</button>
    </div>}
    {report ? <div className="min-w-0 space-y-3 px-3 py-3 sm:px-4">
      <StaleErrorBanner error={query.error} onRetry={retry} />
      <div className="grid gap-2.5 sm:grid-cols-3">
        <div className="rounded-md border bg-muted/25 px-3 py-2.5">
          <div className="text-xs text-muted-foreground">有可用记录的节点</div>
          <div className="mt-1 text-lg font-semibold tabular-nums">{report.sampled_nodes} / {report.selected_nodes}</div>
        </div>
        <div className="rounded-md border bg-muted/25 px-3 py-2.5">
          <div className="text-xs text-muted-foreground">已统计账号</div>
          <div className="mt-1 text-lg font-semibold tabular-nums">{report.total_users.toLocaleString()}</div>
        </div>
        <div className="rounded-md border bg-muted/25 px-3 py-2.5">
          <div className="text-xs text-muted-foreground">{truncated ? `前 ${report.rows.length} 名合计（不含未归属）` : '已统计账号合计（不含未归属）'}</div>
          <div className="mt-1 text-lg font-semibold tabular-nums" title={exactBytes(sumTotal.toString())}>{formatBytes(sumTotal.toString())}</div>
          <div className="mt-0.5 text-xs text-muted-foreground tabular-nums">↑ {formatBytes(sumUpload.toString())} · ↓ {formatBytes(sumDownload.toString())}</div>
        </div>
      </div>
      {report.attribution_incomplete && <p className="notice notice-warning text-sm">
        所选范围内的用户记录不完整。仅显示可归属的流量；日期账本启用前的流量无法按日期补算。
      </p>}
      <UserNodeFlow report={report} nodes={nodes} node={node} user={user} update={update} />
      {sortedRows.length ? <div className="min-w-0 overflow-x-auto">
        <table className="w-full text-left text-xs sm:text-sm">
          <thead className="border-b bg-muted/60 text-muted-foreground"><tr>
            <th scope="col" className="w-10 px-2 py-2 text-right sm:px-3">#</th>
            <SortableTh column="name" label="授权账号" sort={sort} onSort={handleSort} defaultDir="asc" className="px-2 py-2 sm:px-3" />
            <SortableTh column="upload" label="上传" sort={sort} onSort={handleSort} align="right" className="hidden px-3 py-2 text-right md:table-cell" />
            <SortableTh column="download" label="下载" sort={sort} onSort={handleSort} align="right" className="hidden px-3 py-2 text-right md:table-cell" />
            <SortableTh column="total" label="合计" sort={sort} onSort={handleSort} align="right" className="px-2 py-2 text-right sm:px-3" />
          </tr></thead>
          <tbody className="divide-y">{sortedRows.map((row, index) => {
            const rowTotal = BigInt(totalBytes(row))
            const barWidth = sharePercent(rowTotal, maxRow)
            return <tr key={row.user_id} className="align-top hover:bg-muted/30">
              <td className="px-2 py-2.5 text-right text-muted-foreground tabular-nums sm:px-3">{index + 1}</td>
              <td className="min-w-0 break-all px-2 py-2.5 sm:px-3">
                <button className="font-semibold text-primary hover:underline" onClick={() => update({managed_user: row.user_id})}>{row.name || '名称未知'}</button><small className="mt-0.5 block text-muted-foreground">{row.user_id}</small>
                <div className="mt-1.5 h-1.5 max-w-xs overflow-hidden rounded-full bg-muted" aria-hidden>
                  <div className="h-full rounded-full bg-primary/65" style={{ width: `${barWidth}%` }} />
                </div>
              </td>
              <td className="hidden px-3 py-2.5 text-right md:table-cell"><Bytes value={row.upload_bytes} /></td>
              <td className="hidden px-3 py-2.5 text-right md:table-cell"><Bytes value={row.download_bytes} /></td>
              <td className="px-2 py-2.5 text-right sm:px-3"><strong><Bytes value={totalBytes(row)} /></strong>
                <small className="mt-1 block text-muted-foreground md:hidden"><span aria-label="上传">↑</span> <Bytes value={row.upload_bytes} /><br /><span aria-label="下载">↓</span> <Bytes value={row.download_bytes} /></small>
              </td>
            </tr>
          })}</tbody>
        </table>
        {truncated && <p className="mt-2 text-xs text-muted-foreground">仅显示按合计流量排序的前 {report.rows.length} 名。</p>}
      </div> : <p className="py-5 text-center text-sm text-muted-foreground">当前范围暂无可归属的授权用户流量记录。</p>}
      <p className="text-xs text-muted-foreground">不含本地用户、共享凭据、匿名连接或未归属的探针流量；不与入口或 IP 统计相加。</p>
    </div> : <DataState loading={query.isPending} error={query.error} retry={retry} />}
  </section>
}
