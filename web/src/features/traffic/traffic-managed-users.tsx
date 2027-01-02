import { Fragment, useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Progress, Tag } from 'antd'
import { ArrowLeft, ChevronDown, ChevronRight, Download, Search } from '@/shared/ui/icons'
import { api } from '@/api/client'
import { Button } from '@/shared/ui/button'
import { Input } from '@/shared/ui/input'
import { csvSafeCell, exactBytes, formatBytes, totalBytes } from '@/shared/lib/format'
import { sharePercent } from '@/shared/lib/connection-analysis'
import { downloadTrafficCsv } from '@/shared/lib/traffic'
import { DataState, FilterSelect, StaleErrorBanner } from '@/shared/ui/common'
import { SortableTh } from '@/shared/ui/sortable-header'
import { sortRows, toggleSort, type SortDir, type SortState } from '@/shared/lib/table-sort'

type Props = { node?: string; from?: string; to?: string; onSelectUser?: (userId: string) => void; onBackToLedger?: () => void }
type UserSortKey = 'name' | 'upload' | 'download' | 'total'

function Bytes({ value }: { value: string }) {
  return <span className="whitespace-nowrap tabular-nums" title={exactBytes(value)}>{formatBytes(value)}</span>
}

export function ManagedUserTraffic({ node, from, to, onSelectUser, onBackToLedger }: Props) {
  const [sort, setSort] = useState<SortState<UserSortKey>>({ key: 'total', dir: 'desc' })
  const [q, setQ] = useState('')
  const [debouncedQ, setDebouncedQ] = useState('')
  const [statusFilter, setStatusFilter] = useState('all')
  const [quotaFilter, setQuotaFilter] = useState('all')
  const [expandedUserId, setExpandedUserId] = useState<string | null>(null)
  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedQ(q.trim()), 300)
    return () => window.clearTimeout(timer)
  }, [q])
  const handleSort = (column: UserSortKey, defaultDir: SortDir) => setSort(prev => toggleSort(prev, column, defaultDir))
  const params = { node, from, to, q: debouncedQ || undefined }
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
  const filteredRows = (report?.rows ?? []).filter(row => {
    if (statusFilter !== 'all' && row.status !== statusFilter) return false
    if (quotaFilter === 'warning' && row.quota_state !== 'warning' && row.quota_state !== 'exceeded') return false
    return true
  })
  const sortedRows = report ? sortRows(filteredRows, sort, {
    name: row => row.name || row.user_id,
    upload: row => BigInt(row.upload_bytes),
    download: row => BigInt(row.download_bytes),
    total: row => BigInt(totalBytes(row)),
  }, row => row.name || row.user_id) : []
  const truncated = !!report && report.total_users > report.rows.length

  const exportCsv = () => {
    if (!report) return
    const range = report.scope === 'period' ? `${report.from} 至 ${report.to}` : '全部累计'
    const header = ['排名', '用户 ID', '授权账号', '状态', '上传字节', '下载字节', '合计字节', '已用配额占比(%)', '节点分布', '统计范围']
    const body = sortedRows.map((row, idx) => [
      idx + 1,
      row.user_id,
      row.name || '',
      row.status || '',
      row.upload_bytes,
      row.download_bytes,
      totalBytes(row),
      row.quota_state && row.quota_state !== 'unconfigured' ? (row.quota_used_percent ?? 0).toFixed(1) : '',
      (row.node_breakdown ?? []).map(nb => `${nb.node_name}:${formatBytes(totalBytes(nb))}`).join(' / '),
      range,
    ])
    const csv = '\uFEFF' + [header, ...body].map(r => r.map(csvSafeCell).join(',')).join('\r\n') + '\r\n'
    downloadTrafficCsv(csv, `sbctl-managed-users-${report.scope === 'period' ? `${report.from}_${report.to}` : 'all'}.csv`)
  }

  return <section className="min-w-0 overflow-hidden rounded-xl border bg-card" aria-label="授权用户流量排行">
    <header className="flex flex-wrap items-start justify-between gap-2 border-b px-3 py-3 sm:px-4">
      <div>
        <div className="flex flex-wrap items-center gap-2">
          {onBackToLedger && (
            <Button type="button" size="sm" variant="ghost" className="h-7 px-2 text-xs" onClick={onBackToLedger}>
              <ArrowLeft size={13} />返回用量账本
            </Button>
          )}
          <h2>授权用户流量排行</h2>
        </div>
        <p className="mt-1 text-xs text-muted-foreground">按授权账号归集节点计数；点击任意用户行可展开各节点流量拆解。</p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative">
          <Search size={13} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden />
          <Input
            className="h-8 w-44 pl-8 text-xs"
            aria-label="搜索授权用户流量"
            placeholder="搜索用户名或 ID…"
            value={q}
            onChange={e => setQ(e.target.value)}
          />
        </div>
        <FilterSelect
          label="按用户状态筛选"
          triggerClassName="!h-8 !min-h-8 text-xs"
          value={statusFilter}
          onChange={setStatusFilter}
          options={[
            { value: 'all', label: '全部状态' },
            { value: 'active', label: '已启用' },
            { value: 'disabled', label: '已禁用' },
          ]}
        />
        <FilterSelect
          label="按配额状态筛选"
          triggerClassName="!h-8 !min-h-8 text-xs"
          value={quotaFilter}
          onChange={setQuotaFilter}
          options={[
            { value: 'all', label: '全部配额' },
            { value: 'warning', label: '预警 / 已超额' },
          ]}
        />
        {sortedRows.length > 0 && (
          <Button type="button" size="sm" variant="outline" className="h-8 text-xs" onClick={exportCsv}>
            <Download size={13} />导出用户 CSV
          </Button>
        )}
        {report && <span className="rounded-full border bg-muted/45 px-2.5 py-1 text-xs text-muted-foreground">
          {report.scope === 'period' ? `${report.from} 至 ${report.to} · UTC+8` : '全部累计'}
        </span>}
      </div>
    </header>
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
      {sortedRows.length ? <div className="min-w-0 overflow-x-auto">
        <table className="w-full text-left text-xs sm:text-sm">
          <thead className="border-b bg-muted/60 text-muted-foreground"><tr>
            <th scope="col" className="w-10 px-2 py-2 text-right sm:px-3">#</th>
            <SortableTh column="name" label="授权账号" sort={sort} onSort={handleSort} defaultDir="asc" className="px-2 py-2 sm:px-3" />
            <th scope="col" className="hidden px-3 py-2 lg:table-cell">配额进度</th>
            <SortableTh column="upload" label="上传" sort={sort} onSort={handleSort} align="right" className="hidden px-3 py-2 text-right md:table-cell" />
            <SortableTh column="download" label="下载" sort={sort} onSort={handleSort} align="right" className="hidden px-3 py-2 text-right md:table-cell" />
            <SortableTh column="total" label="合计" sort={sort} onSort={handleSort} align="right" className="px-2 py-2 text-right sm:px-3" />
          </tr></thead>
          <tbody className="divide-y">{sortedRows.map((row, index) => {
            const rowTotal = BigInt(totalBytes(row))
            const barWidth = sharePercent(rowTotal, maxRow)
            const totalShare = sharePercent(rowTotal, sumTotal)
            const hasBreakdown = (row.node_breakdown?.length ?? 0) > 0
            const expanded = expandedUserId === row.user_id
            const hasQuota = row.quota_state && row.quota_state !== 'unconfigured' && row.quota_limit_bytes && row.quota_limit_bytes !== '0'
            const quotaPct = Math.min(100, Math.max(0, row.quota_used_percent ?? 0))
            return <Fragment key={row.user_id}>
              <tr className="align-top hover:bg-muted/30">
                <td className="px-2 py-2.5 text-right text-muted-foreground tabular-nums sm:px-3">{index + 1}</td>
                <td className="min-w-0 break-all px-2 py-2.5 sm:px-3">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {hasBreakdown && (
                      <button
                        type="button"
                        aria-expanded={expanded}
                        aria-label={`展开 ${row.name || row.user_id} 各节点流量拆解`}
                        onClick={() => setExpandedUserId(expanded ? null : row.user_id)}
                        className="inline-flex h-5 w-5 items-center justify-center rounded hover:bg-muted text-muted-foreground"
                      >
                        {expanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                      </button>
                    )}
                    <Link to="/users/$userId" params={{ userId: row.user_id }} search={{}} className="font-semibold text-foreground hover:text-primary hover:underline">
                      {row.name || '名称未知'}
                    </Link>
                    {onSelectUser && (
                      <button
                        type="button"
                        onClick={() => onSelectUser(row.user_id)}
                        className="text-[11px] font-medium text-primary hover:underline"
                      >
                        单用户分析 ↗
                      </button>
                    )}
                    {row.status === 'disabled' && <Tag className="!m-0 text-[10px]">已禁用</Tag>}
                    {hasBreakdown && <span className="text-[11px] text-muted-foreground">· {row.node_breakdown!.length} 节点</span>}
                  </div>
                  <small className="mt-0.5 block text-muted-foreground">{row.user_id} · 占比 {totalShare}%</small>
                  <div className="mt-1.5 h-1.5 max-w-xs overflow-hidden rounded-full bg-muted" aria-hidden>
                    <div className="h-full rounded-full bg-primary/65" style={{ width: `${barWidth}%` }} />
                  </div>
                </td>
                <td className="hidden px-3 py-2.5 lg:table-cell min-w-36">
                  {hasQuota ? (
                    <div className="space-y-1 text-xs tabular-nums">
                      <div className="flex items-center justify-between gap-2">
                        <span>{formatBytes(row.quota_used_bytes ?? '0')} / {formatBytes(row.quota_limit_bytes ?? '0')}</span>
                        <strong className={row.quota_state === 'exceeded' ? 'text-destructive' : row.quota_state === 'warning' ? 'text-warning' : ''}>{quotaPct.toFixed(1)}%</strong>
                      </div>
                      <Progress percent={quotaPct} size={['100%', 4]} showInfo={false} strokeColor={row.quota_state === 'exceeded' ? 'var(--destructive)' : row.quota_state === 'warning' ? 'var(--warning)' : 'var(--primary)'} />
                    </div>
                  ) : <span className="text-xs text-muted-foreground">不限配额</span>}
                </td>
                <td className="hidden px-3 py-2.5 text-right md:table-cell"><Bytes value={row.upload_bytes} /></td>
                <td className="hidden px-3 py-2.5 text-right md:table-cell"><Bytes value={row.download_bytes} /></td>
                <td className="px-2 py-2.5 text-right sm:px-3"><strong><Bytes value={totalBytes(row)} /></strong>
                  <small className="mt-1 block text-muted-foreground md:hidden"><span aria-label="上传">↑</span> <Bytes value={row.upload_bytes} /><br /><span aria-label="下载">↓</span> <Bytes value={row.download_bytes} /></small>
                </td>
              </tr>
              {expanded && hasBreakdown && (
                <tr className="bg-muted/20">
                  <td colSpan={6} className="px-4 py-3">
                    <div className="space-y-2 text-xs">
                      <div className="font-medium text-muted-foreground">「{row.name || row.user_id}」各节点流量拆解（{row.node_breakdown!.length} 台节点）</div>
                      <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                        {row.node_breakdown!.map(nb => {
                          const nbTotal = BigInt(totalBytes(nb))
                          const nbShare = sharePercent(nbTotal, rowTotal)
                          return (
                            <div key={nb.node_id} className="rounded-md border bg-background px-3 py-2 space-y-1">
                              <div className="flex items-center justify-between gap-2">
                                <Link to="/usage" search={{ traffic_view: 'connections', node: nb.node_id, user_id: row.user_id, from, to }} className="font-medium text-primary hover:underline truncate">
                                  {nb.node_name}
                                </Link>
                                <strong className="tabular-nums shrink-0">{formatBytes(nbTotal.toString())} ({nbShare}%)</strong>
                              </div>
                              <div className="h-1 overflow-hidden rounded-full bg-muted" aria-hidden>
                                <div className="h-full rounded-full bg-primary/65" style={{ width: `${nbShare}%` }} />
                              </div>
                              <div className="text-[11px] text-muted-foreground tabular-nums">
                                ↑ {formatBytes(nb.upload_bytes)} · ↓ {formatBytes(nb.download_bytes)}
                              </div>
                            </div>
                          )
                        })}
                      </div>
                    </div>
                  </td>
                </tr>
              )}
            </Fragment>
          })}</tbody>
        </table>
        {truncated && <p className="mt-2 text-xs text-muted-foreground">仅显示按合计流量排序的前 {report.rows.length} 名。</p>}
      </div> : <p className="py-5 text-center text-sm text-muted-foreground">当前范围暂无可归属的授权用户流量记录。</p>}
      <p className="text-xs text-muted-foreground">不含本地用户、共享凭据、匿名连接或未归属的探针流量；不与入口或 IP 统计相加。</p>
    </div> : <DataState loading={query.isPending} error={query.error} retry={retry} />}
  </section>
}
