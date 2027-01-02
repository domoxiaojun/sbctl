import { useMemo, useState } from 'react'
import { Button as AntButton, Drawer, Input, Segmented, Table, Tag, Tooltip } from 'antd'
import { Ban, Download, Filter, Maximize2, Radar, Search, User } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { useIsMobile } from '@/shared/hooks/use-mobile'
import { exactBytes, formatBytes } from '@/shared/lib/format'
import { formatGeoLocation, formatGeoNetwork } from '@/shared/lib/ip-geo'
import { formatUserRefsFull, metrics, metricValue, resolveUserDisplay, sharePercent, type Metric } from '@/shared/lib/connection-analysis'
import { connectionRankingCsv, downloadTrafficCsv } from '@/shared/lib/traffic'
import { IPGeoBadge } from '@/shared/ui/ip-geo-badge'

type IpFamilyFilter = 'all' | 'ipv4' | 'ipv6'

type RankedIpRow = Schema['TrafficConnectionSummary'] & {
  rank: number
  totalBytesBig: bigint
  uploadBig: bigint
  downloadBig: bigint
  isIpv6: boolean
  geoLocation: string
  geoNetwork: string
  searchText: string
}

export function SourceIpRankingDrawer({
  open,
  report,
  metric,
  totalCount,
  userNames,
  loadingMore,
  canLoadMore,
  onLoadMax,
  onChangeMetric,
  onSelectIp,
  onSelectUser,
  onInspectIp,
  onExcludeIp,
  onClose,
}: {
  open: boolean
  report?: Schema['TrafficConnectionReport']
  metric: Metric
  totalCount: number
  userNames?: ReadonlyMap<string, string>
  loadingMore?: boolean
  canLoadMore?: boolean
  onLoadMax?: () => void
  onChangeMetric: (m: Metric) => void
  onSelectIp: (ip: string) => void
  onSelectUser?: (userId: string) => void
  onInspectIp: (ip: string) => void
  onExcludeIp?: (ip: string) => void
  onClose: () => void
}) {
  const isMobile = useIsMobile()
  const [query, setQuery] = useState('')
  const [family, setFamily] = useState<IpFamilyFilter>('all')

  const rawRows = useMemo(() => report?.summary.source_ips ?? [], [report?.summary.source_ips])

  const uploadBig = BigInt(report?.upload_bytes ?? '0')
  const downloadBig = BigInt(report?.download_bytes ?? '0')
  const totalBig = uploadBig + downloadBig
  const metricDenominator = metric === 'connections'
    ? BigInt(report?.total ?? 0)
    : metric === 'upload'
      ? uploadBig
      : metric === 'download'
        ? downloadBig
        : totalBig

  const enrichedRows = useMemo<RankedIpRow[]>(() => {
    return rawRows.map((row, idx) => {
      const up = BigInt(row.upload_bytes || '0')
      const down = BigInt(row.download_bytes || '0')
      const loc = row.geo ? formatGeoLocation(row.geo) : ''
      const net = row.geo ? formatGeoNetwork(row.geo, true) : ''
      const userFull = formatUserRefsFull(row.users, row.user_count, userNames)
      const userIdsText = row.users?.map(u => u.id).join(' ') ?? ''
      return {
        ...row,
        rank: idx + 1,
        totalBytesBig: up + down,
        uploadBig: up,
        downloadBig: down,
        isIpv6: row.name.includes(':'),
        geoLocation: loc,
        geoNetwork: net,
        searchText: `${row.name} ${userFull} ${userIdsText} ${loc} ${net} ${row.geo?.asn ? `AS${row.geo.asn}` : ''}`.toLowerCase(),
      }
    })
  }, [rawRows, userNames])

  const familyStats = useMemo(() => {
    let v4 = 0
    let v6 = 0
    for (const r of enrichedRows) {
      if (r.isIpv6) v6++
      else v4++
    }
    return { v4, v6 }
  }, [enrichedRows])

  const filteredRows = useMemo(() => {
    const q = query.trim().toLowerCase()
    return enrichedRows.filter(row => {
      if (family === 'ipv4' && row.isIpv6) return false
      if (family === 'ipv6' && !row.isIpv6) return false
      if (q && !row.searchText.includes(q)) return false
      return true
    })
  }, [enrichedRows, family, query])

  const shownTotal = Math.max(totalCount, rawRows.length)
  const hasDrawerFilter = Boolean(query.trim() || family !== 'all')

  return (
    <Drawer
      open={open}
      onClose={onClose}
      size={isMobile ? '100%' : 980}
      title={
        <div className="flex flex-wrap items-center gap-2 pr-2">
          <Maximize2 size={15} className="text-primary shrink-0" />
          <span className="font-semibold">全量来源 IP 排行</span>
          <Tag color="blue" className="!m-0 tabular-nums">
            {rawRows.length === shownTotal
              ? `全量 ${shownTotal.toLocaleString()} 个`
              : `已载入 ${rawRows.length.toLocaleString()} / ${shownTotal.toLocaleString()} 个`}
          </Tag>
        </div>
      }
      extra={
        <div className="flex items-center gap-2">
          {canLoadMore && onLoadMax && (
            <AntButton size="small" loading={loadingMore} onClick={onLoadMax}>
              拉取上限 10,000
            </AntButton>
          )}
          <AntButton
            size="small"
            icon={<Download size={13} />}
            disabled={!report || !filteredRows.length}
            onClick={() => {
              if (!report) return
              downloadTrafficCsv(
                connectionRankingCsv(report, 'source_ips', metric, hasDrawerFilter ? filteredRows : undefined),
                `sbctl-source-ips-${hasDrawerFilter ? 'filtered' : 'full'}-${metric}.csv`,
              )
            }}
          >
            {hasDrawerFilter ? `导出当前 ${filteredRows.length} 项 CSV` : '导出全量 CSV'}
          </AntButton>
        </div>
      }
    >
      <div className="space-y-4">
        <div
          className="surface-well flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-[var(--soft-border)] p-3"
          data-bwignore="true"
          data-1p-ignore="true"
          data-lpignore="true"
          data-form-type="other"
        >
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
            <Input
              allowClear
              size="middle"
              prefix={<Search size={13} className="text-muted-foreground" />}
              placeholder="搜索来源 IP、用户、省份、城市、运营商或 ASN…"
              aria-label="搜索全量来源 IP"
              value={query}
              onChange={e => setQuery(e.target.value)}
              className="w-full sm:w-72"
            />
            <Segmented
              size="small"
              aria-label="按 IP 版本筛选来源 IP"
              value={family}
              onChange={v => setFamily(v as IpFamilyFilter)}
              options={[
                { value: 'all', label: `全部 (${enrichedRows.length})` },
                { value: 'ipv4', label: `IPv4 (${familyStats.v4})` },
                { value: 'ipv6', label: `IPv6 (${familyStats.v6})` },
              ]}
            />
          </div>

          <div className="flex items-center gap-2">
            <span className="text-xs text-muted-foreground">排序</span>
            <Segmented
              size="small"
              aria-label="全量来源 IP 排序指标"
              value={metric}
              onChange={v => onChangeMetric(v as Metric)}
              options={(Object.entries(metrics) as Array<[Metric, string]>).map(([value, label]) => ({
                value,
                label,
              }))}
            />
          </div>
        </div>

        <Table<RankedIpRow>
          rowKey="name"
          size="small"
          loading={loadingMore}
          dataSource={filteredRows}
          scroll={{ x: isMobile ? 620 : 820 }}
          pagination={{
            defaultPageSize: 50,
            pageSizeOptions: [20, 50, 100, 200],
            showSizeChanger: true,
            showQuickJumper: !isMobile,
            showTotal: (total, range) => `第 ${range[0]}–${range[1]} 项 / 共 ${total.toLocaleString()} 个来源 IP`,
          }}
          columns={[
            {
              title: '#',
              dataIndex: 'rank',
              width: 58,
              align: 'center',
              render: (rank: number) => (
                <span className={`tabular-nums text-xs ${rank <= 3 ? 'font-bold text-primary' : 'text-muted-foreground'}`}>
                  {String(rank).padStart(2, '0')}
                </span>
              ),
            },
            {
              title: '来源 IP 与归属地',
              key: 'ip',
              width: 280,
              render: (_, row) => (
                <div className="min-w-0 space-y-0.5">
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => {
                        onSelectIp(row.name)
                        onClose()
                      }}
                      className="truncate font-mono text-xs font-semibold text-foreground hover:text-primary"
                      title={`筛选来源 IP ${row.name}`}
                    >
                      {row.name}
                    </button>
                    <Tag className="!m-0 !px-1 !text-[10px] !leading-4 shrink-0">
                      {row.isIpv6 ? 'v6' : 'v4'}
                    </Tag>
                    {row.relay_node_name && (
                      <Tag color="geekblue" className="!m-0 !px-1.5 !text-[10px] !leading-4 shrink-0">
                        中转 · {row.relay_node_name}
                      </Tag>
                    )}
                  </div>
                  <div className="truncate text-[11px] text-muted-foreground">
                    {row.geoLocation || row.geoNetwork
                      ? [row.geoLocation, row.geoNetwork].filter(Boolean).join(' · ')
                      : <IPGeoBadge ip={row.name} />}
                  </div>
                </div>
              ),
            },
            {
              title: '对应用户',
              key: 'users',
              width: 156,
              render: (_, row) => {
                const list = row.users ?? []
                if (!list.length) {
                  return <span className="text-[11px] text-muted-foreground">—</span>
                }
                const extra = Math.max(0, (row.user_count ?? list.length) - Math.min(2, list.length))
                const fullText = formatUserRefsFull(list, row.user_count, userNames)
                return (
                  <div className="flex flex-wrap items-center gap-1" title={fullText}>
                    {list.slice(0, 2).map(u => {
                      const label = resolveUserDisplay(u.id, u.name, userNames)
                      return (
                        <button
                          key={u.id}
                          type="button"
                          onClick={() => {
                            onSelectUser?.(u.id)
                            onClose()
                          }}
                          className="inline-flex max-w-32 items-center gap-0.5 truncate rounded bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/20"
                        >
                          <User size={10} className="shrink-0" aria-hidden />
                          <span className="truncate">{label}</span>
                        </button>
                      )
                    })}
                    {extra > 0 && (
                      <span className="text-[10.5px] text-muted-foreground tabular-nums">+{extra}</span>
                    )}
                  </div>
                )
              },
            },
            {
              title: `${metrics[metric]}与占比`,
              key: 'total',
              width: 176,
              render: (_, row) => {
                const rowVal = metricValue(row, metric)
                const pct = sharePercent(rowVal, metricDenominator)
                const primaryLabel = metric === 'connections'
                  ? `${row.connections.toLocaleString()} 条`
                  : formatBytes(rowVal.toString())
                const primaryTitle = metric === 'connections'
                  ? `${row.connections.toLocaleString()} 条连接（总流量 ${formatBytes(row.totalBytesBig.toString())}）`
                  : exactBytes(rowVal.toString())
                return (
                  <div className="space-y-1 tabular-nums">
                    <div className="flex items-baseline justify-between gap-2 text-xs">
                      <span className="font-semibold text-foreground" title={primaryTitle}>
                        {primaryLabel}
                      </span>
                      <span className="text-[11px] text-muted-foreground">{pct.toFixed(1)}%</span>
                    </div>
                    <div className="h-1.5 w-full overflow-hidden rounded-full bg-[var(--track-bg)]">
                      <div className="h-full rounded-full bg-primary/80" style={{ width: `${Math.max(2, Math.min(100, pct))}%` }} />
                    </div>
                    {metric !== 'bytes' && (
                      <div className="text-[10.5px] text-muted-foreground">
                        总流量 {formatBytes(row.totalBytesBig.toString())}
                      </div>
                    )}
                  </div>
                )
              },
            },
            {
              title: '下载',
              key: 'download',
              width: 100,
              align: 'right',
              render: (_, row) => (
                <span className="text-xs tabular-nums text-foreground" title={exactBytes(row.download_bytes)}>
                  ↓ {formatBytes(row.download_bytes)}
                </span>
              ),
            },
            {
              title: '上传',
              key: 'upload',
              width: 100,
              align: 'right',
              render: (_, row) => (
                <span className="text-xs tabular-nums text-muted-foreground" title={exactBytes(row.upload_bytes)}>
                  ↑ {formatBytes(row.upload_bytes)}
                </span>
              ),
            },
            {
              title: '连接数',
              dataIndex: 'connections',
              width: 90,
              align: 'right',
              render: (v: number) => <span className="text-xs tabular-nums font-medium">{v.toLocaleString()}</span>,
            },
            {
              title: '操作',
              key: 'actions',
              width: 132,
              align: 'right',
              render: (_, row) => (
                <div className="inline-flex items-center gap-1">
                  <Tooltip title="筛选该来源 IP 的连接明细">
                    <AntButton
                      size="small"
                      type="text"
                      icon={<Filter size={13} />}
                      aria-label={`筛选 ${row.name} 连接明细`}
                      onClick={() => {
                        onSelectIp(row.name)
                        onClose()
                      }}
                    />
                  </Tooltip>
                  <Tooltip title="查看来源 IP 详情">
                    <AntButton
                      size="small"
                      type="text"
                      icon={<Radar size={13} />}
                      aria-label={`查看 ${row.name} 来源 IP 详情`}
                      onClick={() => onInspectIp(row.name)}
                    />
                  </Tooltip>
                  {onExcludeIp && (
                    <Tooltip title="排除此 IP（不计入排行与明细）">
                      <AntButton
                        size="small"
                        type="text"
                        icon={<Ban size={13} />}
                        aria-label={`排除来源 IP ${row.name}`}
                        onClick={() => onExcludeIp(row.name)}
                      />
                    </Tooltip>
                  )}
                </div>
              ),
            },
          ]}
        />
      </div>
    </Drawer>
  )
}
