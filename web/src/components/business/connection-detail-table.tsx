import { GeoHint, IPHint } from './ip-location'
import { Button } from '@/components/ui/button'
import type { Schema } from '@/api/types'
import { exactBytes, formatBytes, formatTime } from '@/lib/format'
import { type TrafficFilters } from '@/lib/traffic'
import { formatDuration } from '@/lib/connection-analysis'
import { FilterSelect } from './common'
import { SortableTh, SortButton } from './sortable-header'

const sortOptions = [{ value: 'started_at', label: '建立时间' }, { value: 'bytes', label: '总流量' }, { value: 'upload', label: '上传' }, { value: 'download', label: '下载' }]
const domainSources: Record<string, string> = { requested: '请求域名', routed: '路由域名', metadata: '连接元数据' }

const geoLoadLabel = {
  ready: '正常', not_configured: '未配置', unavailable: '无法读取', unsupported: '版本或地址族不符',
} as const

function DrillButton({ label, value, mono = false, onClick }: { label: string; value: string; mono?: boolean; onClick: () => void }) {
  return <button
    type="button"
    onClick={onClick}
    title={`点击按${label}「${value}」筛选`}
    className={`max-w-full text-left hover:text-primary hover:underline focus-visible:outline-ring ${mono ? 'break-all font-mono text-xs' : 'break-words'}`}
  >
    {value}
  </button>
}

function ConnectionRow({ row, nodeNames, onFilter }: { row: Schema['TrafficConnection']; nodeNames: Map<string, string>; onFilter: (patch: TrafficFilters) => void }) {
  const duration = formatDuration(row.started_at, row.closed_at)
  const nodeName = nodeNames.get(row.node_id) ?? row.node_id
  const targetMeta = [
    row.domain_source ? (domainSources[row.domain_source] ?? row.domain_source) : '',
    row.destination_ip ? `IP ${row.destination_ip}` : '',
    row.destination_port ? `:${row.destination_port}` : '',
  ].filter(Boolean).join(' · ')
  const outboundMeta = [row.outbound_type, row.rule].filter(Boolean).join(' · ')

  return <tr className="border-b align-top hover:bg-muted/25 last:border-0">
    <td className="hidden whitespace-nowrap px-3 py-2.5 lg:table-cell">
      <div className="tabular-nums">{formatTime(row.started_at, true)}</div>
      <small className="block text-muted-foreground tabular-nums">
        {duration ? `持续 ${duration}` : row.closed_at ? `结束 ${formatTime(row.closed_at, true)}` : '未记录结束时间'}
      </small>
    </td>
    <td className="hidden min-w-0 max-w-44 px-3 py-2.5 md:table-cell">
      {row.source_ip ? (
        <DrillButton label="来源 IP" value={row.source_ip} mono onClick={() => onFilter({ conn_source_ip: row.source_ip })} />
      ) : (
        <span className="text-xs text-muted-foreground">未记录</span>
      )}
      {!row.source_geo && <IPHint value={row.source_ip || row.source} />}
      {row.source_geo && <div className="mt-0.5"><GeoHint label="来源 IP" geo={row.source_geo} compact /></div>}
    </td>
    <td className="hidden break-words px-3 py-2.5 lg:table-cell">
      {row.inbound ? (
        <strong><DrillButton label="入站标签" value={row.inbound} onClick={() => onFilter({ conn_inbound: row.inbound })} /></strong>
      ) : <strong className="text-muted-foreground">未记录</strong>}
      <small className="block text-muted-foreground">
        <DrillButton label="节点" value={nodeName} onClick={() => onFilter({ node: row.node_id })} />
        {row.inbound_type && ` · ${row.inbound_type}`}
        {row.network && ` · ${row.network}`}
      </small>
    </td>
    <td className="min-w-0 break-words px-2 py-2.5 sm:px-3">
      <div className="font-medium">
        {row.domain ? (
          <DrillButton label="域名" value={row.domain} onClick={() => onFilter({ conn_domain: row.domain })} />
        ) : row.destination_ip ? (
          <DrillButton label="目标 IP" value={row.destination_ip} mono onClick={() => onFilter({ conn_ip: row.destination_ip })} />
        ) : (
          <span className="text-muted-foreground">未记录目标</span>
        )}
      </div>
      {targetMeta && <small className="block break-all text-muted-foreground">{targetMeta}</small>}
      {!row.destination_geo && <IPHint value={row.destination_ip || row.destination} />}
      {row.destination_geo && <p className="text-xs"><GeoHint label="目标 IP" geo={row.destination_geo} /></p>}
      <small className="mt-0.5 block text-muted-foreground lg:hidden">
        {nodeName}{row.inbound ? ` · ${row.inbound}` : ''}{duration ? ` · ${duration}` : ''} · {formatTime(row.started_at, true)}
      </small>
      {row.source_ip && <small className="block font-mono text-[11px] text-muted-foreground md:hidden">
        来源 {row.source_ip}{row.source_geo ? <> · <GeoHint label="来源 IP" geo={row.source_geo} compact /></> : <IPHint value={row.source_ip} />}
      </small>}
      <details className="mt-0.5"><summary className="min-h-8 cursor-pointer py-1 text-xs text-primary">连接地址</summary>
        <p className="break-all text-xs">
          原始请求 {row.requested_destination || '未记录'}<IPHint value={row.requested_destination} /><br />
          路由目标 {row.destination || '未记录'}<br />
          目标 IP {row.destination_ip || '未记录'}<br />
          来源 IP {row.source_ip || '未记录'}<br />
          原始来源地址 {row.source || '未记录'}<br />
          路由规则 {row.rule || '未记录'}
        </p>
        {!row.source_geo && <IPHint value={row.source || row.source_ip} />}
        {row.source_geo && <p className="mt-1 text-xs"><GeoHint label="来源 IP" geo={row.source_geo} /></p>}
        <p className="mt-1 break-all text-xs text-muted-foreground lg:hidden">
          {row.inbound_type || '未记录协议'}{row.network ? ` · ${row.network}` : ''}<br />
          出站 {row.outbound || '未记录'}{outboundMeta ? ` · ${outboundMeta}` : ''}<br />
          {row.chain.length > 1 && <>{row.chain.join(' → ')}<br /></>}
          {row.closed_at ? `已结束 ${formatTime(row.closed_at, true)}` : '结束时间未记录'}
        </p>
      </details>
    </td>
    <td className="hidden break-words px-3 py-2.5 lg:table-cell">
      {row.outbound ? (
        <strong><DrillButton label="出站标签" value={row.outbound} onClick={() => onFilter({ outbound: row.outbound })} /></strong>
      ) : <strong className="text-muted-foreground">未记录</strong>}
      {outboundMeta && <small className="block text-muted-foreground">{outboundMeta}</small>}
      {row.chain.length > 1 && <small className="block text-muted-foreground">{row.chain.join(' → ')}</small>}
    </td>
    <td className="whitespace-nowrap px-2 py-2.5 text-right tabular-nums sm:px-3">
      <div title={exactBytes(row.upload_bytes)}><span aria-label="上传" className="text-muted-foreground">↑</span> {formatBytes(row.upload_bytes)}</div>
      <div title={exactBytes(row.download_bytes)}><span aria-label="下载" className="text-muted-foreground">↓</span> {formatBytes(row.download_bytes)}</div>
    </td>
  </tr>
}

export function ConnectionDetailTable({ report, nodeNames, change, update, params }: {
  report: Schema['TrafficConnectionReport']
  nodeNames: Map<string, string>
  change: (next: TrafficFilters) => void
  update: (next: TrafficFilters) => void
  params: { sort: NonNullable<TrafficFilters['conn_sort']>; order: 'asc' | 'desc'; page: number; page_size: number }
}) {
  const { page, page_size: pageSize } = params
  return <>
    {report.ip_geolocation && <p className="text-xs text-muted-foreground">归属为离线库估计，不代表实际位置。全球双栈 {geoLoadLabel[report.ip_geolocation.world]} · 国内 IPv4 {geoLoadLabel[report.ip_geolocation.china_ipv4]} · 国内 IPv6 {geoLoadLabel[report.ip_geolocation.china_ipv6]}</p>}

    <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
      <h3 className="text-sm font-medium">连接明细</h3>
      <div className="flex flex-wrap items-center gap-2">
        <FilterSelect label="连接明细排序" value={params.sort} onChange={v => change({ conn_sort: v as TrafficFilters['conn_sort'] })} options={sortOptions} />
        <Button variant="outline" onClick={() => change({ conn_order: params.order === 'asc' ? 'desc' : 'asc' })}>{params.order === 'asc' ? '升序' : '降序'}</Button>
      </div>
    </div>

    <div className="min-w-0 overflow-x-auto">
      <table className="w-full text-left text-xs sm:text-sm">
        <thead className="bg-muted/60">
          <tr className="border-b text-muted-foreground">
            <SortableTh
              column="started_at"
              label="时间 / 时长"
              sort={{ key: params.sort, dir: params.order }}
              onSort={col => change({ conn_sort: col, conn_order: params.sort === col ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
              className="hidden px-3 py-2 lg:table-cell"
            />
            <th className="hidden px-3 py-2 md:table-cell" scope="col">来源 IP</th>
            <th className="hidden px-3 py-2 lg:table-cell" scope="col">节点 / 入站</th>
            <th className="px-2 py-2 sm:px-3" scope="col">目标</th>
            <th className="hidden px-3 py-2 lg:table-cell" scope="col">出站 / 规则</th>
            <th
              className="px-2 py-2 text-right sm:px-3"
              scope="col"
              aria-sort={['bytes', 'upload', 'download'].includes(params.sort) ? (params.order === 'asc' ? 'ascending' : 'descending') : 'none'}
            >
              <div className="inline-flex items-center justify-end gap-2">
                <SortButton
                  label="流量"
                  active={params.sort === 'bytes'}
                  dir={params.order}
                  align="right"
                  onClick={() => change({ conn_sort: 'bytes', conn_order: params.sort === 'bytes' ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                />
                <span className="hidden items-center gap-1 border-l pl-2 text-[11px] font-normal xl:inline-flex">
                  <button
                    type="button"
                    onClick={() => change({ conn_sort: 'upload', conn_order: params.sort === 'upload' ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                    className={`rounded px-1.5 py-0.5 transition-colors hover:text-foreground ${params.sort === 'upload' ? 'bg-primary/10 font-medium text-primary' : 'text-muted-foreground'}`}
                  >
                    上传{params.sort === 'upload' ? (params.order === 'asc' ? ' ↑' : ' ↓') : ''}
                  </button>
                  <button
                    type="button"
                    onClick={() => change({ conn_sort: 'download', conn_order: params.sort === 'download' ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                    className={`rounded px-1.5 py-0.5 transition-colors hover:text-foreground ${params.sort === 'download' ? 'bg-primary/10 font-medium text-primary' : 'text-muted-foreground'}`}
                  >
                    下载{params.sort === 'download' ? (params.order === 'asc' ? ' ↑' : ' ↓') : ''}
                  </button>
                </span>
              </div>
            </th>
          </tr>
        </thead>
        <tbody>{report.items.map(row => <ConnectionRow key={`${row.node_id}/${row.connection_id}`} row={row} nodeNames={nodeNames} onFilter={change} />)}</tbody>
      </table>
    </div>
    {!report.items.length && <p className="py-4 text-center text-sm text-muted-foreground">当前页没有已同步连接。</p>}
    {(report.total > pageSize || page > 1) && <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
      <span className="tabular-nums text-muted-foreground">第 {page} 页 · 共 {report.total.toLocaleString()} 条</span>
      <div className="flex gap-2">
        <Button variant="outline" disabled={page <= 1} onClick={() => update({ conn_page: page === 2 ? undefined : page - 1 })}>上一页</Button>
        <Button variant="outline" disabled={page * pageSize >= report.total} onClick={() => update({ conn_page: page + 1 })}>下一页</Button>
      </div>
    </div>}
  </>
}
