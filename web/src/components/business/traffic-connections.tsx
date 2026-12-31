import { lazy, Suspense, useState, type FormEvent } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Tag } from 'antd'
import { ArrowUpRight, Download, Filter, Globe, Search, ShieldAlert, ShieldBan } from 'lucide-react'
import { api, isDemo } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { csvSafeCell, exactBytes, formatBytes, formatTime, totalBytes, usageChartScale } from '@/lib/format'
import { parseDateTimeLocalInput } from '@/lib/timezone'
import { calendarDate, connectionRankingCsv, downloadTrafficCsv, type TrafficFilters } from '@/lib/traffic'
import {
  averageBytes, bucketTime, dimensions, filterDimensions, formatDuration, metrics, metricValue,
  quickDimensions, sharePercent, type Dimension, type Metric, type FilterDimension, type PortGroup,
} from '@/lib/connection-analysis'
import { DataState, FilterSelect, StaleErrorBanner } from './common'
import { IPGeoBadge } from './ip-geo-badge'
import { formatGeoLocation, formatGeoNetwork, formatGeoSource, geoLoadLabel, normalizeIpLiteral, portServiceInfo } from '@/lib/ip-geo'
import { SortableTh } from './sortable-header'
import { QuickBlockTrigger, TrafficAuditPolicyModal } from './traffic-audit-policy-modal'
import { ConnectionColumnSettings } from './connection-table-columns'
import {
  loadConnColumnPrefs,
  orderedVisibleColumns,
  type ConnColumnDef,
  type ConnColumnPrefs,
} from '@/lib/connection-columns'
import type { ConnectionBarPoint } from './analysis-chart'

const ConnectionBarChart = lazy(() => import('./analysis-chart').then(m => ({ default: m.ConnectionBarChart })))
const pageSize = 20
const sortOptions = [{ value: 'started_at', label: '建立时间' }, { value: 'bytes', label: '总流量' }, { value: 'upload', label: '上传' }, { value: 'download', label: '下载' }]
const domainSources: Record<string, string> = { requested: '请求域名', routed: '路由域名', metadata: '连接元数据' }
const portGroupLabels: Record<PortGroup, string> = {
  web: 'Web (80/443)',
  dns: 'DNS (53/853)',
  ssh_rdp: '远程管理 (22/3389)',
  mail: '邮件 (25/465/587)',
  sensitive: '敏感/高危端口',
  high_ports: '高位端口 (≥10000)',
}

type NodeRef = { id: string; name: string }
type Props = { search: TrafficFilters; update: (next: TrafficFilters) => void; nodes?: NodeRef[] }

function ConnectionTrend({ report, metric, interval }: { report: Schema['TrafficConnectionReport']; metric: Metric; interval: 'hour' | 'day' }) {
  if (!report.trend) return <p className="text-sm text-muted-foreground">未取得分时连接记录。</p>
  const rows = new Map(report.trend.map(p => [Date.parse(p.timestamp), p]))
  const scale = usageChartScale(report.trend)
  const start = bucketTime(Date.parse(report.from), interval), end = Date.parse(report.to)
  const duration = interval === 'hour' ? 3_600_000 : 86_400_000
  const stacked = metric === 'bytes'
  const points: ConnectionBarPoint[] = []
  for (let t = start; t < end; t += duration) {
    const item = rows.get(t)
    if (!item) {
      points.push({ stamp: new Date(t).toISOString(), upload: null, download: null, value: null, detail: '无已同步记录' })
      continue
    }
    const val = metricValue(item, metric)
    const total = BigInt(item.upload_bytes) + BigInt(item.download_bytes)
    points.push({
      stamp: new Date(t).toISOString(),
      upload: stacked ? scale.value(item.upload_bytes) : null,
      download: stacked ? scale.value(item.download_bytes) : null,
      value: stacked ? null : metric === 'connections' ? Number(val) : scale.value(String(val)),
      detail: metric === 'connections' ? `${val.toLocaleString()} 条连接` : formatBytes(String(val)),
      uploadText: formatBytes(item.upload_bytes),
      downloadText: formatBytes(item.download_bytes),
      totalText: formatBytes(total.toString()),
      connections: item.connections,
    })
  }
  return <Suspense fallback={<div className="h-48 sm:h-56" />}>
    <ConnectionBarChart
      title="已结束连接随建立时间分布"
      points={points}
      stacked={stacked}
      seriesLabel={metrics[metric]}
      format={n => metric === 'connections' ? String(Math.round(n)) : `${Number(n.toFixed(1))} ${scale.unit}`}
    />
  </Suspense>
}

function GeoHint({ label, geo, compact = false }: { label: string; geo: Schema['IPGeolocation']; compact?: boolean }) {
  const location = formatGeoLocation(geo)
  const network = formatGeoNetwork(geo, compact)
  if (compact) {
    return <span className="text-[11px] text-muted-foreground">{[location, network].filter(Boolean).join(' · ')}</span>
  }
  const source = formatGeoSource(geo)
  return <span className="text-xs text-muted-foreground"><span className="text-foreground">{label}归属</span> {location}
    {network && <span className="ml-1 inline-block text-[11px] text-foreground/80">[{network}]</span>}
    {source && <span className="ml-1 inline-block text-[11px]">（{source}）</span>}
  </span>
}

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

function ConnectionRow({
  row,
  nodeNames,
  columns,
  onFilter,
}: {
  row: Schema['TrafficConnection']
  nodeNames: Map<string, string>
  columns: ConnColumnDef[]
  onFilter: (patch: TrafficFilters) => void
}) {
  const duration = formatDuration(row.started_at, row.closed_at)
  const nodeName = nodeNames.get(row.node_id) ?? row.node_id
  const srcIp = row.source_ip || normalizeIpLiteral(row.source)
  const dstIp = row.destination_ip || normalizeIpLiteral(row.destination)
  const svc = portServiceInfo(row.destination_port)
  const targetMeta = [
    row.domain_source ? (domainSources[row.domain_source] ?? row.domain_source) : '',
    row.destination_ip ? `IP ${row.destination_ip}` : '',
    row.destination_port ? `:${row.destination_port}` : '',
  ].filter(Boolean).join(' · ')
  const blocked = row.outbound_type === 'block' || row.outbound_type === 'reject' || row.outbound === 'block' || row.outbound === 'reject'
  const isL4Forward = (row.inbound_type || '').toLowerCase() === 'direct'
  const rowTotalBytes = String(BigInt(row.upload_bytes || '0') + BigInt(row.download_bytes || '0'))

  const renderCell = (col: ConnColumnDef) => {
    switch (col.id) {
      case 'started_at':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 tabular-nums">
            {formatTime(row.started_at, true)}
          </td>
        )
      case 'duration':
        return (
          <td
            key={col.id}
            className="whitespace-nowrap px-2 py-2.5 text-muted-foreground tabular-nums"
            title={row.closed_at ? `结束于 ${formatTime(row.closed_at, true)}` : '结束时间未记录'}
          >
            {duration || '—'}
          </td>
        )
      case 'closed_at':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 text-muted-foreground tabular-nums">
            {row.closed_at ? formatTime(row.closed_at, true) : '—'}
          </td>
        )
      case 'target':
        return (
          <td key={col.id} className="min-w-40 max-w-64 break-words px-2 py-2.5">
            <div className="flex flex-wrap items-center gap-1.5 font-medium">
              {row.domain ? (
                <DrillButton label="域名" value={row.domain} onClick={() => onFilter({ conn_domain: row.domain })} />
              ) : row.destination_ip ? (
                <DrillButton label="目标 IP" value={row.destination_ip} mono onClick={() => onFilter({ conn_ip: row.destination_ip })} />
              ) : (
                <span className="text-muted-foreground">未记录目标</span>
              )}
              {isL4Forward && (
                <Tag
                  color="orange"
                  title="L4 端口转发（direct 入站）无法解密隧道内部载荷，此处仅可见下一跳 / 落地服务器地址"
                  className="!m-0 text-[10px] leading-4"
                >
                  L4 转发
                </Tag>
              )}
              {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4">{svc.name}</Tag>}
              {!blocked && <QuickBlockTrigger domain={row.domain} destinationIp={dstIp} destinationPort={row.destination_port} nodeId={row.node_id} />}
            </div>
            {targetMeta && <small className="block break-all text-muted-foreground">{targetMeta}</small>}
            <details className="mt-0.5">
              <summary className="cursor-pointer py-0.5 text-[11px] text-primary">连接详情</summary>
              <p className="mt-0.5 space-y-0.5 break-all text-xs text-muted-foreground">
                原始请求 {row.requested_destination || '未记录'}<br />
                路由目标 {row.destination || '未记录'}<br />
                目标 IP {row.destination_ip || '未记录'}{row.destination_geo ? `（${formatGeoLocation(row.destination_geo)}${formatGeoSource(row.destination_geo) ? ` · ${formatGeoSource(row.destination_geo)}` : ''}）` : ''}<br />
                来源 IP {row.source_ip || '未记录'}{row.source_geo ? `（${formatGeoLocation(row.source_geo)}${formatGeoSource(row.source_geo) ? ` · ${formatGeoSource(row.source_geo)}` : ''}）` : ''}<br />
                原始来源 {row.source || '未记录'}<br />
                路由规则 {row.rule || '未记录'}
                {row.chain.length > 1 && <><br />代理链 {row.chain.join(' → ')}</>}
                {isL4Forward && <><br /><span className="text-warning">L4 转发说明：direct 端口转发仅可见下一跳/落地服务器。</span></>}
              </p>
            </details>
          </td>
        )
      case 'destination_ip':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5">
            {row.destination_ip ? (
              <DrillButton label="目标 IP" value={row.destination_ip} mono onClick={() => onFilter({ conn_ip: row.destination_ip })} />
            ) : dstIp ? (
              <span className="font-mono text-xs text-muted-foreground">{dstIp}</span>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'destination_port':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 tabular-nums">
            {row.destination_port ? (
              <div className="inline-flex items-center gap-1.5">
                <DrillButton label="目标端口" value={String(row.destination_port)} mono onClick={() => onFilter({ conn_port: String(row.destination_port) })} />
                {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4">{svc.name}</Tag>}
              </div>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'destination_geo':
        return (
          <td key={col.id} className="min-w-28 max-w-44 px-2 py-2.5">
            {row.destination_geo ? (
              <GeoHint label="目标 IP" geo={row.destination_geo} compact />
            ) : dstIp ? (
              <IPGeoBadge ip={dstIp} />
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'requested_destination':
        return (
          <td key={col.id} className="max-w-48 truncate px-2 py-2.5 font-mono text-xs text-muted-foreground" title={row.requested_destination || undefined}>
            {row.requested_destination || '—'}
          </td>
        )
      case 'source_ip':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            {row.source_ip ? (
              <DrillButton label="来源 IP" value={row.source_ip} mono onClick={() => onFilter({ conn_source_ip: row.source_ip })} />
            ) : srcIp ? (
              <span className="font-mono text-xs text-muted-foreground">{srcIp}</span>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'source_geo':
        return (
          <td key={col.id} className="min-w-28 max-w-44 px-2 py-2.5">
            {row.source_geo ? (
              <GeoHint label="来源 IP" geo={row.source_geo} compact />
            ) : srcIp ? (
              <IPGeoBadge ip={srcIp} />
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'source':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 font-mono text-xs text-muted-foreground">
            {row.source || '—'}
          </td>
        )
      case 'node':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            <DrillButton label="节点" value={nodeName} onClick={() => onFilter({ node: row.node_id })} />
          </td>
        )
      case 'inbound':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 font-medium">
            {row.inbound ? (
              <DrillButton label="入站标签" value={row.inbound} onClick={() => onFilter({ conn_inbound: row.inbound })} />
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'protocol':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            {row.inbound_type ? (
              <button
                type="button"
                onClick={() => onFilter({ protocol: row.inbound_type })}
                className="rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] uppercase hover:border-primary/40 hover:text-primary"
              >
                {row.inbound_type}
              </button>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'network':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            {row.network ? (
              <button
                type="button"
                onClick={() => onFilter({ conn_network: row.network === 'udp' ? 'udp' : 'tcp' })}
                className="rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] uppercase hover:border-primary/40 hover:text-primary"
              >
                {row.network}
              </button>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'outbound':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            <div className="inline-flex items-center gap-1.5">
              {row.outbound ? (
                <strong><DrillButton label="出站标签" value={row.outbound} onClick={() => onFilter({ outbound: row.outbound })} /></strong>
              ) : (
                <span className="text-muted-foreground">—</span>
              )}
              {blocked && <Tag color="error" className="!m-0 text-[10px]">已拦截</Tag>}
            </div>
            {row.outbound_type && row.outbound_type !== row.outbound && (
              <small className="block text-[11px] text-muted-foreground">{row.outbound_type}</small>
            )}
          </td>
        )
      case 'chain':
        return (
          <td key={col.id} className="max-w-44 truncate px-2 py-2.5 text-xs text-muted-foreground" title={row.chain.join(' → ') || undefined}>
            {row.chain.length > 0 ? row.chain.join(' → ') : (row.outbound || '—')}
          </td>
        )
      case 'rule':
        return (
          <td key={col.id} className="max-w-36 truncate px-2 py-2.5 text-xs text-muted-foreground" title={row.rule || undefined}>
            {row.rule ? (
              <DrillButton label="命中规则" value={row.rule} onClick={() => onFilter({ conn_rule: row.rule })} />
            ) : (
              <span>—</span>
            )}
          </td>
        )
      case 'upload':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 text-right tabular-nums" title={exactBytes(row.upload_bytes)}>
            {formatBytes(row.upload_bytes)}
          </td>
        )
      case 'download':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 text-right tabular-nums" title={exactBytes(row.download_bytes)}>
            {formatBytes(row.download_bytes)}
          </td>
        )
      case 'total':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 text-right font-semibold tabular-nums" title={exactBytes(rowTotalBytes)}>
            {formatBytes(rowTotalBytes)}
          </td>
        )
      case 'connection_id':
        return (
          <td key={col.id} className="max-w-28 truncate px-2 py-2.5 font-mono text-[11px] text-muted-foreground" title={row.connection_id}>
            {row.connection_id}
          </td>
        )
    }
  }

  return <tr className="border-b align-top hover:bg-muted/25 last:border-0">{columns.map(renderCell)}</tr>
}

function ConnectionFilterBar({
  defaultDimension,
  search,
  activeFilters,
  onChange,
}: {
  defaultDimension: FilterDimension
  search: TrafficFilters
  activeFilters: (typeof filterDimensions)[FilterDimension][]
  onChange: (next: TrafficFilters) => void
}) {
  const [addDimension, setAddDimension] = useState<FilterDimension>(defaultDimension)
  const [input, setInput] = useState('')
  const [fuzzyDraft, setFuzzyDraft] = useState(search.conn_q ?? '')
  const [externalFuzzy, setExternalFuzzy] = useState(search.conn_q ?? '')
  const [inputError, setInputError] = useState('')

  if (externalFuzzy !== (search.conn_q ?? '')) {
    setExternalFuzzy(search.conn_q ?? '')
    setFuzzyDraft(search.conn_q ?? '')
  }

  const add = (event: FormEvent) => {
    event.preventDefault()
    const value = input.trim()
    if (!value) return
    if (addDimension === 'destination_ports' && (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65535)) {
      setInputError('请输入 1 至 65535 的端口。')
      return
    }
    const normalized = (addDimension === 'source_countries' || addDimension === 'destination_countries')
      ? value.toUpperCase()
      : value
    onChange({ [filterDimensions[addDimension].key]: normalized })
    setInput('')
    setInputError('')
  }

  const submitFuzzy = (event: FormEvent) => {
    event.preventDefault()
    onChange({ conn_q: fuzzyDraft.trim() || undefined })
  }

  const hasAuditChips = Boolean(
    search.conn_q || search.conn_min_bytes || search.conn_min_duration || search.conn_direction || search.conn_port_group || search.conn_exclude_direct,
  )
  const hasAnyChip = activeFilters.length > 0 || hasAuditChips

  const clearAll = () => {
    onChange({
      ...Object.fromEntries(activeFilters.map(d => [d.key, undefined])),
      conn_q: undefined,
      conn_min_bytes: undefined,
      conn_min_duration: undefined,
      conn_direction: undefined,
      conn_port_group: undefined,
      conn_exclude_direct: undefined,
    })
  }

  return (
    <div className="space-y-2.5 rounded-md border bg-muted/20 p-2.5 sm:p-3">
      <div className="grid gap-2 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.35fr)]">
        <form onSubmit={submitFuzzy} className="flex items-center gap-2">
          <div className="relative min-w-0 flex-1">
            <Search size={14} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden />
            <Input
              className="h-10 pl-9"
              aria-label="连接关键词模糊搜索"
              placeholder="模糊搜索域名、IP、规则、入站或出站…"
              value={fuzzyDraft}
              maxLength={256}
              onChange={e => setFuzzyDraft(e.target.value)}
            />
          </div>
          <Button type="submit" variant="outline">搜索</Button>
        </form>
        <form onSubmit={add} className="flex flex-wrap items-center gap-2">
          <Filter size={14} className="hidden text-muted-foreground sm:block" aria-hidden />
          <FilterSelect
            label="连接筛选维度"
            value={addDimension}
            onChange={v => { setAddDimension(v as FilterDimension); setInputError('') }}
            options={Object.entries(filterDimensions).map(([value, d]) => ({ value, label: d.label }))}
          />
          <Input
            className="h-10 min-w-0 basis-36 grow sm:max-w-72"
            aria-label="精确筛选值"
            placeholder={`输入${filterDimensions[addDimension].label}精确值`}
            value={input}
            maxLength={512}
            onChange={e => setInput(e.target.value)}
          />
          <Button type="submit" variant="outline" disabled={!input.trim()}>添加条件</Button>
        </form>
      </div>
      {inputError && <p role="alert" className="text-sm text-destructive">{inputError}</p>}
      {hasAnyChip && <div className="flex flex-wrap items-center gap-1.5 pt-1" aria-label="当前连接条件">
        {search.conn_q && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_q: undefined })} aria-label="移除关键词条件">
            <span className="truncate">关键词：{search.conn_q}</span> ×
          </Button>
        )}
        {search.conn_min_bytes && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_min_bytes: undefined })} aria-label="移除最小流量条件">
            <span>单连接 ≥ {formatBytes(String(search.conn_min_bytes))}</span> ×
          </Button>
        )}
        {search.conn_min_duration && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_min_duration: undefined })} aria-label="移除最小时长条件">
            <span>时长 ≥ {Math.round(search.conn_min_duration / 60)} 分钟</span> ×
          </Button>
        )}
        {search.conn_direction && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_direction: undefined })} aria-label="移除流量方向条件">
            <span>{search.conn_direction === 'upload_heavy' ? '上传 > 下载' : '下载 ≥ 上传'}</span> ×
          </Button>
        )}
        {search.conn_port_group && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_port_group: undefined })} aria-label="移除端口分组条件">
            <span>端口分组：{portGroupLabels[search.conn_port_group]}</span> ×
          </Button>
        )}
        {search.conn_exclude_direct && (
          <Button variant="secondary" className="h-8 max-w-full text-xs" size="sm" onClick={() => onChange({ conn_exclude_direct: undefined })} aria-label="移除隐藏 L4 转发条件">
            <span>已隐藏 L4 转发</span> ×
          </Button>
        )}
        {activeFilters.map(d => (
          <Button
            variant="secondary"
            className="h-8 max-w-full text-xs"
            size="sm"
            key={d.key}
            onClick={() => onChange({ [d.key]: undefined })}
            aria-label={`移除${d.label}条件`}
          >
            <span className="truncate">{d.label}：{search[d.key]}</span> ×
          </Button>
        ))}
        <Button size="sm" variant="ghost" className="h-8 text-xs" onClick={clearAll}>
          清除连接条件
        </Button>
      </div>}
    </div>
  )
}

function MultiDimAuditMatrix({
  report,
  onFilter,
}: {
  report: Schema['TrafficConnectionReport']
  onFilter: (patch: TrafficFilters) => void
}) {
  const [geoSide, setGeoSide] = useState<'source_countries' | 'destination_countries' | 'destination_asns'>('destination_countries')
  const insights = report.audit_insights
  const tcpBytes = BigInt(insights?.tcp_bytes ?? '0')
  const udpBytes = BigInt(insights?.udp_bytes ?? '0')
  const netTotal = tcpBytes + udpBytes
  const tcpPct = sharePercent(tcpBytes, netTotal)
  const udpPct = netTotal > 0n ? Math.max(0, Number((100 - tcpPct).toFixed(1))) : 0

  const v4Bytes = BigInt(insights?.ipv4_bytes ?? '0')
  const v6Bytes = BigInt(insights?.ipv6_bytes ?? '0')
  const ipTotal = v4Bytes + v6Bytes
  const v4Pct = sharePercent(v4Bytes, ipTotal)
  const v6Pct = ipTotal > 0n ? Math.max(0, Number((100 - v4Pct).toFixed(1))) : 0

  const outTypes = report.summary.outbound_types ?? []
  const outTypeTotal = outTypes.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)
  const ports = report.summary.destination_ports ?? []
  const portTotal = ports.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)
  const countries = report.summary[geoSide] ?? []
  const countryTotal = countries.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)

  if (!insights && !outTypes.length && !ports.length && !countries.length) return null

  return (
    <section className="grid gap-3 md:grid-cols-2 xl:grid-cols-4" aria-label="多维结构透视">
      <div className="rounded-md border bg-muted/15 p-3 space-y-2.5 text-xs">
        <div className="font-medium text-foreground">传输层 &amp; 双栈占比</div>
        <div className="space-y-1">
          <div className="flex items-center justify-between text-[11px] tabular-nums">
            <button type="button" className="hover:text-primary hover:underline" onClick={() => onFilter({ conn_network: 'tcp' })}>
              TCP {tcpPct}% ({(insights?.tcp_connections ?? 0).toLocaleString()})
            </button>
            <button type="button" className="hover:text-primary hover:underline" onClick={() => onFilter({ conn_network: 'udp' })}>
              UDP {udpPct}% ({(insights?.udp_connections ?? 0).toLocaleString()})
            </button>
          </div>
          <div className="flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
            <span style={{ width: `${tcpPct}%`, background: 'var(--chart-1)' }} />
            <span style={{ width: `${udpPct}%`, background: 'var(--chart-2)' }} />
          </div>
        </div>
        <div className="space-y-1 pt-1 border-t">
          <div className="flex items-center justify-between text-[11px] tabular-nums">
            <button type="button" className="hover:text-primary hover:underline" onClick={() => onFilter({ conn_ip_version: 'ipv4' })}>
              IPv4 {v4Pct}% ({(insights?.ipv4_connections ?? 0).toLocaleString()})
            </button>
            <button type="button" className="hover:text-primary hover:underline" onClick={() => onFilter({ conn_ip_version: 'ipv6' })}>
              IPv6 {v6Pct}% ({(insights?.ipv6_connections ?? 0).toLocaleString()})
            </button>
          </div>
          <div className="flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
            <span style={{ width: `${v4Pct}%`, background: 'var(--primary)' }} />
            <span style={{ width: `${v6Pct}%`, background: 'var(--chart-3, var(--chart-2))' }} />
          </div>
        </div>
      </div>

      <div className="rounded-md border bg-muted/15 p-3 space-y-2 text-xs">
        <div className="font-medium text-foreground">出站类型分布</div>
        {outTypes.length ? (
          <ul className="space-y-1.5">
            {outTypes.slice(0, 4).map(row => {
              const tot = BigInt(totalBytes(row))
              const pct = sharePercent(tot, outTypeTotal)
              const isBlock = row.name === 'block' || row.name === 'reject'
              return (
                <li key={row.name}>
                  <button type="button" className="w-full text-left hover:text-primary" onClick={() => onFilter({ conn_outbound_type: row.name })}>
                    <div className="flex items-center justify-between gap-2 tabular-nums">
                      <span className={isBlock ? 'text-destructive font-medium' : 'font-medium'}>{row.name}</span>
                      <span className="text-muted-foreground">{formatBytes(tot.toString())} ({pct}%)</span>
                    </div>
                    <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full" style={{ width: `${pct}%`, background: isBlock ? 'var(--destructive)' : 'var(--primary)' }} />
                    </div>
                  </button>
                </li>
              )
            })}
          </ul>
        ) : <p className="text-muted-foreground">暂无出站类型记录。</p>}
      </div>

      <div className="rounded-md border bg-muted/15 p-3 space-y-2 text-xs">
        <div className="font-medium text-foreground">高发端口与服务</div>
        {ports.length ? (
          <ul className="space-y-1.5">
            {ports.slice(0, 4).map(row => {
              const tot = BigInt(totalBytes(row))
              const pct = sharePercent(tot, portTotal)
              const svc = portServiceInfo(row.name)
              return (
                <li key={row.name}>
                  <button type="button" className="w-full text-left hover:text-primary" onClick={() => onFilter({ conn_port: row.name })}>
                    <div className="flex items-center justify-between gap-2 tabular-nums">
                      <span className="inline-flex items-center gap-1.5 font-mono">
                        :{row.name}
                        {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4">{svc.name}</Tag>}
                      </span>
                      <span className="text-muted-foreground">{formatBytes(tot.toString())} ({pct}%)</span>
                    </div>
                    <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full" style={{ width: `${pct}%`, background: svc?.sensitive ? 'var(--destructive)' : 'var(--primary)' }} />
                    </div>
                  </button>
                </li>
              )
            })}
          </ul>
        ) : <p className="text-muted-foreground">暂无目标端口记录。</p>}
      </div>

      <div className="rounded-md border bg-muted/15 p-3 space-y-2 text-xs">
        <div className="flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1 font-medium text-foreground"><Globe size={13} className="text-primary" />地理分布 & ASN</span>
          <div className="inline-flex rounded border bg-background p-0.5 text-[11px]">
            <button
              type="button"
              onClick={() => setGeoSide('destination_countries')}
              className={`rounded px-1.5 py-0.5 ${geoSide === 'destination_countries' ? 'bg-primary/15 text-primary font-medium' : 'text-muted-foreground'}`}
            >
              目标国
            </button>
            <button
              type="button"
              onClick={() => setGeoSide('source_countries')}
              className={`rounded px-1.5 py-0.5 ${geoSide === 'source_countries' ? 'bg-primary/15 text-primary font-medium' : 'text-muted-foreground'}`}
            >
              来源国
            </button>
            <button
              type="button"
              onClick={() => setGeoSide('destination_asns')}
              className={`rounded px-1.5 py-0.5 ${geoSide === 'destination_asns' ? 'bg-primary/15 text-primary font-medium' : 'text-muted-foreground'}`}
            >
              目标 ASN
            </button>
          </div>
        </div>
        {countries.length ? (
          <ul className="space-y-1.5">
            {countries.slice(0, 4).map(row => {
              const tot = BigInt(totalBytes(row))
              const pct = sharePercent(tot, countryTotal)
              const filterKey = geoSide === 'source_countries'
                ? 'conn_source_country'
                : geoSide === 'destination_asns'
                  ? 'conn_destination_asn'
                  : 'conn_destination_country'
              return (
                <li key={row.name}>
                  <button type="button" className="w-full text-left hover:text-primary" onClick={() => onFilter({ [filterKey]: row.name })}>
                    <div className="flex items-center justify-between gap-2 tabular-nums">
                      <span className="truncate font-medium">{row.label || row.name} {geoSide !== 'destination_asns' && <code className="text-[10px] text-muted-foreground">{row.name}</code>}</span>
                      <span className="text-muted-foreground shrink-0">{formatBytes(tot.toString())} ({pct}%)</span>
                    </div>
                    <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full bg-primary/75" style={{ width: `${pct}%` }} />
                    </div>
                  </button>
                </li>
              )
            })}
          </ul>
        ) : <p className="text-muted-foreground">{geoSide === 'destination_asns' ? '未命中 ASN 分布（可在「系统与安全 → 运行状态」更新离线 ASN 库）。' : '未命中离线 IP 库地理分布（可在「系统与安全 → 运行状态」核对离线 IP 库）。'}</p>}
      </div>
    </section>
  )
}

function demoConnectionsDetailCsv(report: Schema['TrafficConnectionReport'], nodeNames: Map<string, string>) {
  const header = ['建立时间', '结束时间', '节点', '入站标签', '入站协议', '传输层', '来源 IP', '来源归属地', '目标域名', '目标 IP', '目标归属地', '目标端口', '端口服务', '出站标签', '出站类型', '路由规则', '上传字节', '下载字节', '合计字节']
  const rows = report.items.map(r => [
    r.started_at, r.closed_at ?? '', nodeNames.get(r.node_id) ?? r.node_id, r.inbound ?? '', r.inbound_type ?? '', r.network ?? '',
    r.source_ip ?? '', formatGeoLocation(r.source_geo), r.domain ?? '', r.destination_ip ?? '', formatGeoLocation(r.destination_geo),
    r.destination_port ?? '', portServiceInfo(r.destination_port)?.name ?? '', r.outbound ?? '', r.outbound_type ?? '', r.rule ?? '',
    r.upload_bytes, r.download_bytes, totalBytes(r),
  ])
  return '\uFEFF' + [header, ...rows].map(r => r.map(csvSafeCell).join(',')).join('\r\n') + '\r\n'
}

export function TrafficConnections({ search, update, nodes = [] }: Props) {
  const [auditPolicyOpen, setAuditPolicyOpen] = useState(false)
  const [columnPrefs, setColumnPrefs] = useState<ConnColumnPrefs>(() => loadConnColumnPrefs())
  const visibleColumns = orderedVisibleColumns(columnPrefs)
  const auditPolicyQuery = useQuery({
    queryKey: ['audit-policy'],
    queryFn: ({ signal }) => api.auditPolicy(signal),
    staleTime: 60_000,
  })
  const dimension: Dimension = search.conn_dimension ?? 'source_ips'
  const metric = search.conn_metric ?? 'bytes', page = search.conn_page ?? 1
  const days = search.from && search.to ? (Date.parse(search.to) - Date.parse(search.from)) / 86_400_000 + 1 : 1
  const interval = search.conn_trend ?? (days <= 3 ? 'hour' : 'day')
  const activeFilters = Object.values(filterDimensions).filter(d => search[d.key])
  const sortKey = search.conn_sort ?? 'started_at'
  const sortOrder = search.conn_order ?? 'desc'
  const filterParams: Record<string, string | number | undefined> = {
    ...Object.fromEntries(activeFilters.map(d => [d.field, search[d.key]])),
    user_id: search.user_id,
    q: search.conn_q,
    min_bytes: search.conn_min_bytes,
    min_duration_sec: search.conn_min_duration,
    direction: search.conn_direction,
    port_group: search.conn_port_group,
    exclude_direct: search.conn_exclude_direct ? '1' : undefined,
    from: search.from, to: search.to, match: 'exact',
    sort: sortKey, order: sortOrder,
  }
  const params = {
    ...filterParams,
    sort: sortKey, order: sortOrder,
    page, page_size: pageSize,
    summary_by: dimension, rank_by: metric, trend_by: interval,
  }
  const query = useQuery({
    queryKey: ['traffic-connections', params],
    queryFn: ({ signal }) => api.trafficConnections(params, signal),
    placeholderData: keepPreviousData,
    enabled: days <= 90,
    staleTime: 25_000,
    refetchInterval: !search.to || search.to >= calendarDate() ? 60_000 : false,
  })
  const report = query.data
  const rankings = report?.summary[dimension]
  const sourceCoverage = report?.source_ip_unattributed
  const cutoff = report ? Date.parse(report.as_of) - report.retention_days * 86_400_000 : undefined
  const fromStartMs = (() => {
    if (!search.from) return undefined
    try {
      const iso = parseDateTimeLocalInput(`${search.from}T00:00`)
      return iso ? Date.parse(iso) : undefined
    } catch {
      return Date.parse(`${search.from}T00:00:00Z`)
    }
  })()
  const outsideRetention = cutoff !== undefined && fromStartMs !== undefined && Number.isFinite(fromStartMs) && fromStartMs < cutoff
  const nodeNames = new Map(nodes.map(n => [n.id, n.name]))

  const change = (next: TrafficFilters) => update({ conn_page: undefined, ...next })

  const uploadBig = BigInt(report?.upload_bytes ?? '0')
  const downloadBig = BigInt(report?.download_bytes ?? '0')
  const totalBig = uploadBig + downloadBig
  const uploadPct = sharePercent(uploadBig, totalBig)
  const downloadPct = totalBig > 0n ? Math.max(0, Number((100 - uploadPct).toFixed(1))) : 0
  const metricDenominator = metric === 'connections'
    ? BigInt(report?.total ?? 0)
    : metric === 'upload' ? uploadBig : metric === 'download' ? downloadBig : totalBig

  const gapLabels = (report?.history_gap_nodes ?? []).map(id => nodeNames.get(id) ?? id)
  const singleDomainHint = dimension === 'domains' && !search.conn_domain && (rankings?.length ?? 0) === 1 && (report?.total ?? 0) > 1
  const insights = report?.audit_insights

  const auditPresets: Array<{ id: string; label: string; count?: number; active: boolean; apply: () => void }> = [
    {
      id: 'large',
      label: '大流量 ≥50MiB',
      count: insights?.large_connections,
      active: search.conn_min_bytes === 52_428_800,
      apply: () => change(search.conn_min_bytes === 52_428_800 ? { conn_min_bytes: undefined } : { conn_min_bytes: 52_428_800, conn_sort: 'bytes', conn_order: 'desc' }),
    },
    {
      id: 'upload_heavy',
      label: '高上传异常',
      count: insights?.upload_heavy_connections,
      active: search.conn_direction === 'upload_heavy',
      apply: () => change(search.conn_direction === 'upload_heavy' ? { conn_direction: undefined, conn_min_bytes: undefined } : { conn_direction: 'upload_heavy', conn_min_bytes: 1_048_576, conn_sort: 'upload', conn_order: 'desc' }),
    },
    {
      id: 'sensitive',
      label: '敏感/高危端口',
      count: insights?.sensitive_port_connections,
      active: search.conn_port_group === 'sensitive',
      apply: () => change({ conn_port_group: search.conn_port_group === 'sensitive' ? undefined : 'sensitive' }),
    },
    {
      id: 'blocked',
      label: '被拦截/拒绝',
      count: insights?.blocked_connections,
      active: search.conn_outbound_type === 'block',
      apply: () => change({ conn_outbound_type: search.conn_outbound_type === 'block' ? undefined : 'block' }),
    },
    {
      id: 'long',
      label: '长连接 ≥10m',
      count: insights?.long_connections,
      active: search.conn_min_duration === 600,
      apply: () => change({ conn_min_duration: search.conn_min_duration === 600 ? undefined : 600 }),
    },
    {
      id: 'ipv6',
      label: '仅 IPv6',
      count: insights?.ipv6_connections,
      active: search.conn_ip_version === 'ipv6',
      apply: () => change({ conn_ip_version: search.conn_ip_version === 'ipv6' ? undefined : 'ipv6' }),
    },
    {
      id: 'udp',
      label: '仅 UDP',
      count: insights?.udp_connections,
      active: search.conn_network === 'udp',
      apply: () => change({ conn_network: search.conn_network === 'udp' ? undefined : 'udp' }),
    },
    {
      id: 'exclude_direct',
      label: '隐藏 L4 转发',
      count: search.conn_exclude_direct ? undefined : insights?.direct_connections,
      active: Boolean(search.conn_exclude_direct),
      apply: () => change({ conn_exclude_direct: search.conn_exclude_direct ? undefined : true }),
    },
  ]

  const exportDetailCsv = () => {
    if (!report) return
    if (isDemo) {
      downloadTrafficCsv(demoConnectionsDetailCsv(report, nodeNames), `sbctl-connections-${calendarDate()}.csv`)
      return
    }
    const link = document.createElement('a')
    link.href = api.trafficConnectionsCsvUrl(filterParams)
    link.download = `sbctl-connections-${calendarDate()}.csv`
    link.click()
  }

  return <section id="connection-analysis" className="min-w-0 overflow-hidden rounded-lg border bg-card scroll-mt-20" aria-label="连接明细">
    <header className="flex flex-wrap items-start justify-between gap-2 border-b px-3 py-3 sm:px-4">
      <div>
        <div className="flex flex-wrap items-center gap-2">
          <h2>历史连接与流量审查</h2>
          <span className="rounded-full border bg-muted/50 px-2.5 py-0.5 text-[11px] font-medium text-muted-foreground">已结束连接记录与异常排查</span>
        </div>
        <p className="mt-1 text-xs text-muted-foreground">跨时段长连接会在结束后计入其建立时段；排行、多维透视、趋势与明细共用筛选条件。</p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="text-xs text-primary"
          onClick={() => update({ traffic_view: 'ledger' })}
        >
          查看分时真实吞吐（用量账本）<ArrowUpRight size={13} />
        </Button>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-8 gap-1.5 text-xs"
          onClick={() => setAuditPolicyOpen(true)}
        >
          <ShieldBan size={13} className="text-primary" />
          <span>审查封禁规则</span>
          {(auditPolicyQuery.data?.managed_rules_count ?? 0) > 0 && (
            <Tag color="blue" className="!m-0 !px-1.5 text-[10px] leading-4">{auditPolicyQuery.data?.managed_rules_count}</Tag>
          )}
        </Button>
      </div>
    </header>

    <div className="min-w-0 space-y-4 p-3 sm:p-4">
      <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="流量审查快捷场景">
        <span className="mr-1 inline-flex items-center gap-1 text-xs font-medium text-muted-foreground">
          <ShieldAlert size={13} className="text-primary" aria-hidden />审查快捷场景
        </span>
        {auditPresets.map(preset => (
          <Button
            key={preset.id}
            type="button"
            size="sm"
            variant={preset.active ? 'default' : 'outline'}
            aria-pressed={preset.active}
            className="h-7 px-2.5 text-xs"
            onClick={preset.apply}
          >
            <span>{preset.label}</span>
            {preset.count !== undefined && preset.count > 0 && (
              <span className={`ml-1 rounded-full px-1.5 text-[10px] tabular-nums ${preset.active ? 'bg-primary-foreground/20' : 'bg-muted text-foreground'}`}>
                {preset.count.toLocaleString()}
              </span>
            )}
          </Button>
        ))}
      </div>

      <ConnectionFilterBar
        defaultDimension={dimension}
        search={search}
        activeFilters={activeFilters}
        onChange={change}
      />

      {days > 90 ? <p className="text-sm text-muted-foreground">连接明细最多查询 90 天，请缩短日期范围。</p> : <>
        {report ? <>
          <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />

          <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4" aria-label="已结束连接汇总">
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">总流量（已结束连接）</div>
              <div className="mt-1 text-lg font-semibold tabular-nums" title={exactBytes(totalBig.toString())}>{formatBytes(totalBig.toString())}</div>
              <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-muted" aria-hidden>
                <div className="flex h-full w-full">
                  <span style={{ width: `${uploadPct}%`, background: 'var(--chart-2)' }} />
                  <span style={{ width: `${downloadPct}%`, background: 'var(--chart-1)' }} />
                </div>
              </div>
            </div>
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">上传 / 下载</div>
              <div className="mt-1 space-y-0.5 text-sm tabular-nums">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">↑ 上传</span>
                  <strong title={exactBytes(report.upload_bytes ?? '0')}>{report.upload_bytes == null ? '未记录' : formatBytes(report.upload_bytes)} <span className="text-xs font-normal text-muted-foreground">({uploadPct}%)</span></strong>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">↓ 下载</span>
                  <strong title={exactBytes(report.download_bytes ?? '0')}>{report.download_bytes == null ? '未记录' : formatBytes(report.download_bytes)} <span className="text-xs font-normal text-muted-foreground">({downloadPct}%)</span></strong>
                </div>
              </div>
            </div>
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">连接总数</div>
              <div className="mt-1 text-lg font-semibold tabular-nums">{report.total.toLocaleString()} <span className="text-xs font-normal text-muted-foreground">条 · 均值 {report.total > 0 ? formatBytes(averageBytes(totalBig, report.total)) : '—'}</span></div>
              {insights ? (
                <div className="mt-1 text-[11px] text-muted-foreground tabular-nums">
                  {insights.unique_source_ips} 来源 IP · {insights.unique_domains} 域名 · {insights.unique_destination_ips} 目标 IP
                </div>
              ) : (
                <div className="mt-1 text-xs text-muted-foreground tabular-nums">均值 {report.total > 0 ? `${formatBytes(averageBytes(totalBig, report.total))} / 条` : '—'}</div>
              )}
            </div>
            <div className="rounded-md border bg-muted/25 px-3 py-2.5">
              <div className="text-xs text-muted-foreground">保留周期</div>
              <div className="mt-1 text-lg font-semibold tabular-nums">{report.retention_days} <span className="text-xs font-normal text-muted-foreground">天</span></div>
              <div className="mt-1 text-xs text-muted-foreground">
                {outsideRetention ? '所选范围超出留存期，仅含留存部分' : '点击 IP / 域名 / 国家可筛选明细'}
              </div>
            </div>
          </div>

          <MultiDimAuditMatrix report={report} onFilter={change} />

          {report.history_gap && <p className="notice notice-warning text-xs sm:text-sm">
            {gapLabels.length > 0
              ? `节点 ${gapLabels.join('、')} 曾出现连接采集缺口，排行与明细仅覆盖已同步记录（不代表当前所选时段必然缺失）。`
              : '部分节点曾出现连接采集缺口，排行与明细仅覆盖已同步记录（不代表当前所选时段必然缺失）。'}
          </p>}

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border px-3 py-2.5">
            <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="快捷分析维度">
              <span className="mr-1 text-xs text-muted-foreground">常用维度</span>
              {quickDimensions.map(dim => (
                <Button
                  key={dim}
                  type="button"
                  size="sm"
                  variant={dimension === dim ? 'secondary' : 'ghost'}
                  aria-pressed={dimension === dim}
                  className="h-8 text-xs"
                  onClick={() => change({ conn_dimension: dim })}
                >
                  {dimensions[dim].label}
                </Button>
              ))}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <div className="flex items-center gap-1.5">
                <span className="text-xs text-muted-foreground">维度</span>
                <FilterSelect
                  label="历史排行维度"
                  value={dimension}
                  onChange={v => change({ conn_dimension: v as Dimension })}
                  options={Object.entries(dimensions).map(([value, d]) => ({ value, label: d.label }))}
                  triggerClassName="!h-8 !min-h-8 text-xs"
                />
              </div>
              <div className="flex items-center gap-1.5">
                <span className="text-xs text-muted-foreground">指标</span>
                <FilterSelect
                  label="历史排行指标"
                  value={metric}
                  onChange={v => change({ conn_metric: v as Metric })}
                  options={Object.entries(metrics).map(([value, label]) => ({ value, label }))}
                  triggerClassName="!h-8 !min-h-8 text-xs"
                />
              </div>
              <div className="flex items-center gap-1.5">
                <span className="text-xs text-muted-foreground">粒度</span>
                <FilterSelect
                  label="连接趋势粒度"
                  value={interval}
                  onChange={v => change({ conn_trend: v as 'hour' | 'day' })}
                  options={[{ value: 'hour', label: '每小时' }, { value: 'day', label: '每日' }]}
                  triggerClassName="!h-8 !min-h-8 text-xs"
                />
              </div>
            </div>
          </div>

          {singleDomainHint && <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/35 px-3 py-2 text-xs text-muted-foreground">
            <span>当前仅归属到 1 个域名（常见于 L4 端口转发或单一上游目标），可隐藏 L4 转发或切换按来源 IP / 入站标签查看分布。</span>
            <div className="flex flex-wrap gap-1.5">
              {!search.conn_exclude_direct && <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={() => change({ conn_exclude_direct: true })}>隐藏 L4 转发</Button>}
              <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={() => change({ conn_dimension: 'source_ips' })}>按来源 IP</Button>
              <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={() => change({ conn_dimension: 'inbounds' })}>按入站标签</Button>
            </div>
          </div>}

          <div className="grid gap-4 xl:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]">
            <div className="min-w-0 rounded-md border p-3">
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-medium">已结束连接流量分布</h3>
                <span className="text-xs text-muted-foreground">{interval === 'hour' ? '按小时' : '按日'} · {metrics[metric]}</span>
              </div>
              <ConnectionTrend report={report} metric={metric} interval={interval} />
            </div>

            <div className="min-w-0 rounded-md border p-3">
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-medium">热门{dimensions[dimension].label}</h3>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-8 text-xs"
                  disabled={!rankings?.length}
                  onClick={() => downloadTrafficCsv(connectionRankingCsv(report, dimension, metric), `sbctl-history-rank-${dimension}-${metric}.csv`)}
                >
                  导出排行前 {rankings?.length ?? 0} 项
                </Button>
              </div>
              {rankings?.length ? (
                <ol className={`divide-y ${rankings.length > 4 ? 'max-h-72 overflow-y-auto pr-1' : ''}`}>
                  {rankings.map((row, index) => {
                    const rowVal = metricValue(row, metric)
                    const pct = sharePercent(rowVal, metricDenominator)
                    const isIpDim = dimension === 'source_ips' || dimension === 'destination_ips'
                    const isCountryDim = dimension === 'source_countries' || dimension === 'destination_countries'
                    const displayName = dimension === 'nodes'
                      ? (nodeNames.get(row.name) ?? row.name)
                      : isCountryDim && row.label
                        ? `${row.label} (${row.name})`
                        : row.name
                    const svc = dimension === 'destination_ports' ? portServiceInfo(row.name) : null
                    return <li key={row.name}>
                      <button
                        type="button"
                        className="group w-full min-h-11 py-2 text-left text-sm hover:text-primary focus-visible:outline-ring"
                        onClick={() => change({ [dimensions[dimension].key]: row.name })}
                        aria-label={`筛选${dimensions[dimension].label} ${row.name}`}
                      >
                        <div className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2.5">
                          <span className="w-5 text-xs text-muted-foreground tabular-nums">{String(index + 1).padStart(2, '0')}</span>
                          <span className="min-w-0">
                            <span title={displayName} className={isIpDim ? 'block break-all font-mono text-xs' : 'inline-flex max-w-full items-center gap-1.5 font-medium'}>
                              <span className="truncate">{displayName}</span>
                              {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4 shrink-0">{svc.name}</Tag>}
                            </span>
                            {row.geo ? (
                              <span className="block truncate"><GeoHint label={dimension === 'source_ips' ? '来源 IP' : '目标 IP'} geo={row.geo} compact /></span>
                            ) : isIpDim ? (
                              <span className="mt-0.5 block"><IPGeoBadge ip={row.name} /></span>
                            ) : null}
                          </span>
                          <span className="text-right tabular-nums">
                            <span className="font-medium">{metric === 'connections' ? `${row.connections.toLocaleString()} 条` : formatBytes(String(rowVal))}</span>
                            <span className="ml-1.5 text-xs text-muted-foreground">{pct}%</span>
                          </span>
                        </div>
                        <div className="ml-7 mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
                          <div className="h-full rounded-full bg-primary/70 transition-all" style={{ width: `${pct}%` }} />
                        </div>
                        <div className="ml-7 mt-1 flex flex-wrap items-center gap-x-3 text-[11px] text-muted-foreground tabular-nums">
                          <span title={exactBytes(row.upload_bytes)}>↑ {formatBytes(row.upload_bytes)}</span>
                          <span title={exactBytes(row.download_bytes)}>↓ {formatBytes(row.download_bytes)}</span>
                          <span>合计 {formatBytes(totalBytes(row))}</span>
                          <span>{row.connections.toLocaleString()} 条连接</span>
                        </div>
                      </button>
                    </li>
                  })}
                </ol>
              ) : <p className="py-6 text-center text-sm text-muted-foreground">{rankings ? '此维度暂无已归属记录。' : '主控未返回此维度。'}</p>}

              {dimension === 'source_ips' && <div className="mt-2 space-y-1 border-t pt-2 text-xs text-muted-foreground">
                <p>同一来源 IP 的临时端口合并；NAT / 共享出口下 IP 不代表个人身份。占比以当前筛选全量指标为分母。</p>
                {sourceCoverage && sourceCoverage.connections > 0 && <p>未记录有效来源：{sourceCoverage.connections.toLocaleString()} 条 · ↑ {formatBytes(sourceCoverage.upload_bytes)} · ↓ {formatBytes(sourceCoverage.download_bytes)}，未计入排行。</p>}
              </div>}
            </div>
          </div>

          {report.ip_geolocation && <p className="text-xs text-muted-foreground">归属为离线库估计，不代表实际位置。全球城市 {geoLoadLabel[report.ip_geolocation.world]}{report.ip_geolocation.asn ? ` · ASN ${geoLoadLabel[report.ip_geolocation.asn]}` : ''} · 国内 IPv4 {geoLoadLabel[report.ip_geolocation.china_ipv4]} · 国内 IPv6 {geoLoadLabel[report.ip_geolocation.china_ipv6]}</p>}

          <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
            <h3 className="text-sm font-medium">连接明细</h3>
            <div className="flex flex-wrap items-center gap-2">
              <ConnectionColumnSettings prefs={columnPrefs} onChange={setColumnPrefs} />
              <Button type="button" size="sm" variant="outline" disabled={!report.items.length} onClick={exportDetailCsv}>
                <Download size={13} />导出明细 CSV
              </Button>
              <FilterSelect label="连接明细排序" value={params.sort} onChange={v => change({ conn_sort: v as TrafficFilters['conn_sort'] })} options={sortOptions} />
              <Button variant="outline" onClick={() => change({ conn_order: params.order === 'asc' ? 'desc' : 'asc' })}>{params.order === 'asc' ? '升序' : '降序'}</Button>
            </div>
          </div>

          <div className="min-w-0 overflow-x-auto">
            <table className="w-full text-left text-xs sm:text-sm">
              <thead className="bg-muted/60">
                <tr className="border-b text-muted-foreground">
                  {visibleColumns.map(col => col.sortKey ? (
                    <SortableTh
                      key={col.id}
                      column={col.sortKey}
                      label={col.label}
                      align={col.align}
                      sort={{ key: params.sort, dir: params.order }}
                      onSort={key => change({ conn_sort: key, conn_order: params.sort === key ? (params.order === 'asc' ? 'desc' : 'asc') : 'desc' })}
                      className="whitespace-nowrap px-2 py-2"
                    />
                  ) : (
                    <th
                      key={col.id}
                      className={`whitespace-nowrap px-2 py-2 ${col.align === 'right' ? 'text-right' : ''}`}
                      scope="col"
                    >
                      {col.label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>{report.items.map(row => <ConnectionRow key={`${row.node_id}/${row.connection_id}`} row={row} nodeNames={nodeNames} columns={visibleColumns} onFilter={change} />)}</tbody>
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
        </> : <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />}
      </>}
    </div>
    <TrafficAuditPolicyModal open={auditPolicyOpen} onClose={() => setAuditPolicyOpen(false)} />
  </section>
}
