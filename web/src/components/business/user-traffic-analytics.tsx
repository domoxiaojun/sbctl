import { useMemo, useState } from 'react'
import { keepPreviousData, useMutation, useQuery } from '@tanstack/react-query'
import { Alert, Button as AntButton, Empty, Input, Popconfirm, Segmented, Select, Switch, Tag } from 'antd'
import { Area, AreaChart, CartesianGrid, XAxis, YAxis } from 'recharts'
import { Activity, ArrowDown, ArrowUp, Download, Globe, Layers, RefreshCw, Route, Search, Server, ShieldAlert, ShieldBan, X } from 'lucide-react'
import { api, isDemo } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState, Pagination, StaleErrorBanner } from '@/components/business/common'
import { ChartContainer, ChartTooltip, type ChartConfig } from '@/components/ui/chart'
import { formatBytes, formatTime } from '@/lib/format'
import { downloadTrafficCsv } from '@/lib/traffic'
import { toast } from '@/lib/toast'

type Bucket = Schema['UserTrafficBucket']
type AuditSort = 'started_at' | 'bytes' | 'download' | 'upload'

const chartConfig: ChartConfig = {
  download: { label: '下载', color: 'var(--chart-1)' },
  upload: { label: '上传', color: 'var(--chart-2)' },
}

function csvCell(value: string | number) {
  const text = /^(?:[\t\r\n]|\s*[=+\-@])/.test(String(value)) ? `'${value}` : String(value)
  return /[",\r\n]/.test(text) ? `"${text.replaceAll('"', '""')}"` : text
}

function RankingList({
  items,
  emptyText,
  tone = 'var(--primary)',
  mono = false,
  tagStyle = false,
  onDrill,
}: {
  items: Bucket[]
  emptyText: string
  tone?: string
  mono?: boolean
  tagStyle?: boolean
  onDrill?: (item: Bucket) => void
}) {
  if (!items.length) {
    return <div className="py-8"><Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={emptyText} /></div>
  }
  const maxShare = Math.max(...items.map(i => i.share_percent), 1)
  return (
    <div className="divide-y divide-[var(--soft-border)]">
      {items.map((item, idx) => {
        const barWidth = Math.max(4, Math.min(100, Math.round((item.share_percent / maxShare) * 100)))
        return (
          <div
            key={item.key}
            className={`py-3 first:pt-1 last:pb-1 space-y-1.5 ${onDrill ? 'cursor-pointer rounded-lg px-2 -mx-2 hover:bg-[var(--muted)]/25 transition-colors' : ''}`}
            onClick={onDrill ? () => onDrill(item) : undefined}
            title={onDrill ? '点击进入该项的全量连接审计' : undefined}
          >
            <div className="flex items-center justify-between gap-3 text-xs">
              <div className="flex items-center gap-2 min-w-0">
                <span className="inline-flex size-5 shrink-0 items-center justify-center rounded-md bg-[var(--muted)]/60 text-[11px] font-medium tabular-nums text-muted-foreground">
                  {idx + 1}
                </span>
                {tagStyle ? (
                  <span className="protocol-tag">{item.label}</span>
                ) : (
                  <span className={`truncate font-medium text-foreground ${mono ? 'font-mono text-[12px]' : ''}`} title={item.label}>
                    {item.label}
                  </span>
                )}
                {item.connections > 0 && (
                  <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                    {item.connections.toLocaleString()} 连接
                  </span>
                )}
              </div>
              <div className="flex items-center gap-2.5 shrink-0 tabular-nums">
                <span className="font-semibold text-foreground">{formatBytes(item.total_bytes)}</span>
                <span className="w-11 text-right text-[11px] text-muted-foreground">{item.share_percent.toFixed(1)}%</span>
              </div>
            </div>
            <div className="h-1.5 w-full overflow-hidden rounded-full" style={{ background: 'var(--track-bg)' }}>
              <div className="h-full rounded-full transition-all" style={{ width: `${barWidth}%`, background: tone }} />
            </div>
            <div className="flex items-center justify-between text-[11px] tabular-nums text-muted-foreground">
              <span className="flex items-center gap-3">
                <span>↓ {formatBytes(item.download_bytes)}</span>
                <span>↑ {formatBytes(item.upload_bytes)}</span>
              </span>
              {onDrill && <span className="text-[10.5px] text-primary/80">查看全量审计 →</span>}
            </div>
          </div>
        )
      })}
    </div>
  )
}

export function UserTrafficAnalytics({ userId }: { userId: string }) {
  const [subMode, setSubMode] = useState<'overview' | 'audit'>('overview')
  const [granularity, setGranularity] = useState<'day' | 'hour'>('day')
  const [days, setDays] = useState<number>(14)
  const [nodeFilter, setNodeFilter] = useState<string>('')
  const [domainQuery, setDomainQuery] = useState('')

  // Full connection audit filter state
  const [auditQ, setAuditQ] = useState('')
  const [auditProtocol, setAuditProtocol] = useState('')
  const [auditNetwork, setAuditNetwork] = useState('')
  const [auditDomain, setAuditDomain] = useState('')
  const [auditSourceIp, setAuditSourceIp] = useState('')
  const [auditDestIp, setAuditDestIp] = useState('')
  const [auditRule, setAuditRule] = useState('')
  const [auditBlockedOnly, setAuditBlockedOnly] = useState(false)
  const [excludeDirect, setExcludeDirect] = useState(false)
  const [auditSort, setAuditSort] = useState<AuditSort>('started_at')
  const [auditPage, setAuditPage] = useState(1)
  const [auditPageSize, setAuditPageSize] = useState(20)
  const [exporting, setExporting] = useState(false)

  const nodesQuery = useQuery({
    queryKey: ['nodes', 'traffic-filter-options'],
    queryFn: ({ signal }) => api.nodes({ page_size: 100 }, signal),
    staleTime: 60_000,
  })

  const query = useQuery({
    queryKey: ['user-traffic-detail', userId, granularity, days, nodeFilter, excludeDirect],
    queryFn: ({ signal }) =>
      api.userTraffic(userId, { granularity, days, ...(nodeFilter ? { node: nodeFilter } : {}), ...(excludeDirect ? { exclude_direct: true } : {}) }, signal),
  })

  const auditParams = useMemo(() => ({
    days: granularity === 'hour' ? Math.max(days, 1) : days,
    ...(auditQ.trim() ? { q: auditQ.trim() } : {}),
    ...(nodeFilter ? { node: nodeFilter } : {}),
    ...(auditProtocol ? { protocol: auditProtocol } : {}),
    ...(auditNetwork ? { network: auditNetwork } : {}),
    ...(auditDomain ? { domain: auditDomain } : {}),
    ...(auditSourceIp ? { source_ip: auditSourceIp } : {}),
    ...(auditDestIp ? { destination_ip: auditDestIp } : {}),
    ...(auditRule ? { rule: auditRule } : {}),
    ...(auditBlockedOnly ? { blocked: true } : {}),
    ...(excludeDirect ? { exclude_direct: true } : {}),
    sort: auditSort,
    page: auditPage,
    page_size: auditPageSize,
  }), [granularity, days, auditQ, nodeFilter, auditProtocol, auditNetwork, auditDomain, auditSourceIp, auditDestIp, auditRule, auditBlockedOnly, excludeDirect, auditSort, auditPage, auditPageSize])

  const auditQuery = useQuery({
    queryKey: ['user-connections-audit', userId, auditParams],
    queryFn: ({ signal }) => api.userConnections(userId, auditParams, signal),
    enabled: subMode === 'audit',
    placeholderData: keepPreviousData,
  })

  const blockMutation = useMutation({
    mutationFn: (vars: { kind: 'domain' | 'ip_cidr'; value: string }) =>
      api.quickBlockTraffic({ kind: vars.kind, value: vars.value, scope: 'all' }, crypto.randomUUID()),
    onSuccess: (_res, vars) => {
      toast.success(`已将 ${vars.value} 加入全局审计封禁并下发`)
    },
    onError: err => toast.error(err.message),
  })

  const handleGranularityChange = (next: 'day' | 'hour') => {
    setGranularity(next)
    setDays(next === 'hour' ? 2 : 14)
    setAuditPage(1)
  }

  const drillToAudit = (patch: { protocol?: string; domain?: string; node?: string; rule?: string; sourceIp?: string; destIp?: string }) => {
    if (patch.protocol !== undefined) setAuditProtocol(patch.protocol)
    if (patch.domain !== undefined) setAuditDomain(patch.domain)
    if (patch.node !== undefined) setNodeFilter(patch.node)
    if (patch.rule !== undefined) setAuditRule(patch.rule)
    if (patch.sourceIp !== undefined) setAuditSourceIp(patch.sourceIp)
    if (patch.destIp !== undefined) setAuditDestIp(patch.destIp)
    setAuditPage(1)
    setSubMode('audit')
  }

  const resetAuditFilters = () => {
    setAuditQ('')
    setAuditProtocol('')
    setAuditNetwork('')
    setAuditDomain('')
    setAuditSourceIp('')
    setAuditDestIp('')
    setAuditRule('')
    setAuditBlockedOnly(false)
    setExcludeDirect(false)
    setAuditSort('started_at')
    setAuditPage(1)
  }

  const handleExportCsv = async () => {
    if (exporting) return
    if (!isDemo) {
      window.location.assign(api.userConnectionsExportUrl(userId, auditParams))
      return
    }
    setExporting(true)
    try {
      const full = await api.userConnections(userId, { ...auditParams, page: 1, page_size: 200 })
      const header = ['建立时间', '结束时间', '节点', '协议', '传输层', '来源 IP', '来源归属地', '目标域名', '目标 IP', '目标归属地', '目标端口', '出站', '路由规则', '状态', '上传字节', '下载字节', '合计字节']
      const rows = full.items.map(r => [
        r.started_at, r.closed_at ?? '', r.node_name, r.inbound_type, r.network,
        r.source_ip, r.source_geo ?? '', r.domain, r.destination_ip, r.destination_geo ?? '', r.destination_port,
        r.outbound, r.rule, r.blocked ? '拦截' : '放行', r.upload_bytes, r.download_bytes, r.total_bytes,
      ])
      const csv = '\uFEFF' + [header, ...rows].map(line => line.map(csvCell).join(',')).join('\r\n') + '\r\n'
      downloadTrafficCsv(csv, `sbctl-user-${userId}-audit.csv`)
      toast.success(`已导出 ${full.items.length} 条审计连接记录`)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '导出失败')
    } finally {
      setExporting(false)
    }
  }

  const data = query.data
  const chartData = useMemo(
    () =>
      (data?.series ?? []).map(p => ({
        bucket: p.bucket,
        stamp: p.stamp,
        download: Number(p.download_bytes) || 0,
        upload: Number(p.upload_bytes) || 0,
        total: Number(p.total_bytes) || 0,
        downloadText: formatBytes(p.download_bytes),
        uploadText: formatBytes(p.upload_bytes),
        totalText: formatBytes(p.total_bytes),
      })),
    [data?.series],
  )

  const filteredDomains = useMemo(() => {
    const list = data?.domains ?? []
    const q = domainQuery.trim().toLowerCase()
    if (!q) return list
    return list.filter(d => d.label.toLowerCase().includes(q))
  }, [data?.domains, domainQuery])

  const formatTick = (bucket: string) => {
    if (granularity === 'hour') {
      return bucket.length >= 13 ? `${bucket.slice(5, 10).replace('-', '/')} ${bucket.slice(11, 13)}:00` : bucket
    }
    return bucket.length >= 10 ? bucket.slice(5, 10).replace('-', '/') : bucket
  }

  const hasAuditChips = !!(auditQ || auditProtocol || auditNetwork || auditDomain || auditSourceIp || auditDestIp || auditRule || auditBlockedOnly || excludeDirect)

  if (!data) {
    return <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />
  }

  return (
    <div className="space-y-5">
      {query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}

      {/* 顶部模式与时间控制条 */}
      <section className="panel px-6 py-4 flex flex-wrap items-center justify-between gap-3" aria-label="流量与审计控制">
        <div className="flex flex-wrap items-center gap-3">
          <Segmented
            value={subMode}
            onChange={v => setSubMode(v as 'overview' | 'audit')}
            options={[
              { label: '趋势与分布', value: 'overview' },
              {
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <ShieldAlert size={13} />
                    全量连接审计
                  </span>
                ),
                value: 'audit',
              },
            ]}
          />
          {subMode === 'overview' && (
            <Segmented
              value={granularity}
              onChange={v => handleGranularityChange(v as 'day' | 'hour')}
              options={[
                { label: '按日曲线', value: 'day' },
                { label: '按小时曲线', value: 'hour' },
              ]}
            />
          )}
          <Segmented
            value={days}
            onChange={v => { setDays(Number(v)); setAuditPage(1) }}
            options={
              subMode === 'overview' && granularity === 'hour'
                ? [
                    { label: '24 小时', value: 1 },
                    { label: '48 小时', value: 2 },
                    { label: '7 天', value: 7 },
                  ]
                : [
                    { label: '7 天', value: 7 },
                    { label: '14 天', value: 14 },
                    { label: '30 天', value: 30 },
                    { label: '90 天', value: 90 },
                  ]
            }
          />
        </div>
        <div className="flex flex-wrap items-center gap-2.5">
          <label className="inline-flex items-center gap-2 rounded-lg border border-[var(--soft-border)] px-3 h-8 text-xs cursor-pointer select-none" title="排除 inbound_type=direct 的 L4 端口转发连接">
            <Switch
              size="small"
              checked={excludeDirect}
              onChange={v => { setExcludeDirect(v); setAuditPage(1) }}
            />
            <span>隐藏 L4 转发</span>
          </label>
          <Select
            className="w-44"
            value={nodeFilter}
            onChange={v => { setNodeFilter(v); setAuditPage(1) }}
            options={[
              { value: '', label: '全部节点' },
              ...(nodesQuery.data?.items ?? []).map(n => ({ value: n.id, label: `${n.name} (${n.id})` })),
            ]}
          />
          <AntButton
            icon={<RefreshCw size={13} />}
            loading={subMode === 'audit' ? auditQuery.isFetching : query.isFetching}
            onClick={() => {
              if (subMode === 'audit') void auditQuery.refetch()
              else void query.refetch()
            }}
          >
            刷新
          </AntButton>
        </div>
      </section>

      {subMode === 'overview' ? (
        <>
          {/* 4 格汇总卡片 */}
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <div className="panel p-5 space-y-1">
              <div className="text-xs text-muted-foreground">区间总流量</div>
              <div className="text-2xl font-semibold tabular-nums tracking-tight text-foreground">
                {formatBytes(data.summary.total_bytes)}
              </div>
              <div className="text-[11.5px] text-muted-foreground">
                {granularity === 'hour' ? `最近 ${days * 24} 小时` : `最近 ${days} 天`} · {data.timezone}
              </div>
            </div>
            <div className="panel p-5 space-y-1">
              <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                <ArrowDown size={13} className="text-primary" /> 下载流量
              </div>
              <div className="text-2xl font-semibold tabular-nums tracking-tight text-foreground">
                {formatBytes(data.summary.download_bytes)}
              </div>
              <div className="text-[11.5px] text-muted-foreground">下行总字节</div>
            </div>
            <div className="panel p-5 space-y-1">
              <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                <ArrowUp size={13} className="text-[var(--chart-2)]" /> 上传流量
              </div>
              <div className="text-2xl font-semibold tabular-nums tracking-tight text-foreground">
                {formatBytes(data.summary.upload_bytes)}
              </div>
              <div className="text-[11.5px] text-muted-foreground">上行总字节</div>
            </div>
            <div
              className="panel p-5 space-y-1 cursor-pointer hover:border-primary/40 transition-colors"
              onClick={() => setSubMode('audit')}
              title="点击进入全量连接审计"
            >
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span className="flex items-center gap-1.5"><Activity size={13} className="text-primary" /> 活跃节点 / 连接</span>
                <span className="text-[11px] text-primary">全量审计 →</span>
              </div>
              <div className="text-2xl font-semibold tabular-nums tracking-tight text-foreground">
                {data.summary.active_nodes} <span className="text-sm font-normal text-muted-foreground">台</span>
              </div>
              <div className="text-[11.5px] text-muted-foreground tabular-nums">
                {data.summary.attribution_available ? `${data.summary.connection_count.toLocaleString()} 条归因连接` : '按节点累计统计'}
              </div>
            </div>
          </div>

          {/* 每日 / 每小时流量趋势曲线图 */}
          <section className="panel p-6 space-y-4" aria-label="用户流量趋势曲线">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h2 className="text-base font-semibold">
                  {granularity === 'hour' ? '每小时流量曲线' : '每日流量曲线'}
                </h2>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  展示该用户在所选时间窗口内的下载与上传流量变化。
                </p>
              </div>
              <div className="flex items-center gap-4 text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1.5"><span className="legend-dot download" />下载</span>
                <span className="inline-flex items-center gap-1.5"><span className="legend-dot upload" />上传</span>
              </div>
            </div>

            <ChartContainer config={chartConfig} className="h-64 w-full aspect-auto">
              <AreaChart data={chartData} margin={{ left: 4, right: 12, top: 8, bottom: 0 }}>
                <defs>
                  <linearGradient id="userDownloadGrad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="5%" stopColor="var(--chart-1)" stopOpacity={0.34} />
                    <stop offset="95%" stopColor="var(--chart-1)" stopOpacity={0.02} />
                  </linearGradient>
                  <linearGradient id="userUploadGrad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="5%" stopColor="var(--chart-2)" stopOpacity={0.28} />
                    <stop offset="95%" stopColor="var(--chart-2)" stopOpacity={0.02} />
                  </linearGradient>
                </defs>
                <CartesianGrid vertical={false} strokeDasharray="3 4" />
                <XAxis dataKey="bucket" tickFormatter={formatTick} minTickGap={32} axisLine={false} tickLine={false} />
                <YAxis width={72} tickFormatter={v => formatBytes(String(Math.round(v)))} axisLine={false} tickLine={false} />
                <ChartTooltip
                  content={({ active, payload }) => {
                    const pt = payload?.[0]?.payload as (typeof chartData)[number] | undefined
                    if (!active || !pt) return null
                    return (
                      <div className="chart-tooltip">
                        <strong>{formatTick(pt.bucket)}</strong>
                        <p><span className="legend-dot download" />下载 <span>{pt.downloadText}</span></p>
                        <p><span className="legend-dot upload" />上传 <span>{pt.uploadText}</span></p>
                        <p>合计 <span><strong>{pt.totalText}</strong></span></p>
                      </div>
                    )
                  }}
                />
                <Area type="monotone" dataKey="download" stroke="var(--chart-1)" strokeWidth={2} fill="url(#userDownloadGrad)" isAnimationActive={false} />
                <Area type="monotone" dataKey="upload" stroke="var(--chart-2)" strokeWidth={2} fill="url(#userUploadGrad)" isAnimationActive={false} />
              </AreaChart>
            </ChartContainer>
          </section>

          {!data.summary.attribution_available && (
            <Alert
              type="info"
              showIcon
              title="单用户协议、域名与全量连接审计需节点侧上报连接归属字段（user）"
              description="当前区间内的每日/每小时曲线与节点分布已完整展示；待节点升级至支持上报连接 user 字段的 sing-box Agent 镜像后，下方协议排行、Top 域名与全量连接审计将自动点亮。"
            />
          )}

          {/* 协议排行 + 域名 Top（点击任意一行可一键下钻到全量审计） */}
          <div className="grid gap-5 lg:grid-cols-2">
            <section className="panel p-6 space-y-3" aria-label="协议流量排行">
              <div className="flex items-center justify-between gap-2">
                <h2 className="flex items-center gap-2 text-base font-semibold">
                  <Layers size={16} className="text-primary" /> 协议流量排行
                </h2>
                <Tag className="!m-0">{data.protocols.length} 种协议</Tag>
              </div>
              <RankingList
                items={data.protocols}
                emptyText="暂无单用户协议细分记录"
                tone="var(--primary)"
                tagStyle
                onDrill={item => drillToAudit({ protocol: item.key })}
              />
            </section>

            <section className="panel p-6 space-y-3" aria-label="域名流量排行">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="flex items-center gap-2 text-base font-semibold">
                  <Globe size={16} className="text-primary" /> 域名流量 Top {data.domains.length}
                </h2>
                <Input
                  size="small"
                  className="!w-44"
                  prefix={<Search size={12} className="text-muted-foreground" />}
                  placeholder="筛选域名…"
                  value={domainQuery}
                  onChange={e => setDomainQuery(e.target.value)}
                  allowClear
                />
              </div>
              <RankingList
                items={filteredDomains}
                emptyText={domainQuery ? '没有匹配的域名' : '暂无单用户域名细分记录'}
                tone="var(--chart-2)"
                mono
                onDrill={item => drillToAudit({ domain: item.key })}
              />
            </section>
          </div>

          {/* 节点分布 + 路由规则分布 */}
          <div className="grid gap-5 lg:grid-cols-2">
            <section className="panel p-6 space-y-3" aria-label="节点流量分布">
              <div className="flex items-center justify-between gap-2">
                <h2 className="flex items-center gap-2 text-base font-semibold">
                  <Server size={16} className="text-primary" /> 节点流量分布
                </h2>
                <Tag className="!m-0">{data.nodes.length} 台节点</Tag>
              </div>
              <RankingList
                items={data.nodes}
                emptyText="该时间段暂无节点流量记录"
                tone="var(--primary)"
                onDrill={item => drillToAudit({ node: item.key })}
              />
            </section>

            <section className="panel p-6 space-y-3" aria-label="分流规则与出站分布">
              <div className="flex items-center justify-between gap-2">
                <h2 className="flex items-center gap-2 text-base font-semibold">
                  <Route size={16} className="text-primary" /> 分流规则 / 出站分布
                </h2>
                <Tag className="!m-0">{data.rules.length} 项</Tag>
              </div>
              <RankingList
                items={data.rules}
                emptyText="暂无分流规则归因记录"
                tone="var(--chart-3)"
                mono
              />
            </section>
          </div>
        </>
      ) : (
        /* 全量连接审计工作台 */
        <section className="panel overflow-hidden" aria-label="全量连接审计">
          <div className="border-b border-[var(--soft-border)] px-6 py-4 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <h2 className="flex items-center gap-2 text-base font-semibold">
                  <ShieldAlert size={16} className="text-primary" /> 全量连接审计明细
                </h2>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  检索该用户最近 {days} 天的每一条历史连接，支持按来源 IP、域名、协议、规则与拦截状态组合过滤并导出全量 CSV。
                </p>
              </div>
              <AntButton
                type="primary"
                icon={<Download size={13} />}
                loading={exporting}
                onClick={() => { void handleExportCsv() }}
              >
                导出全量 CSV
              </AntButton>
            </div>

            {/* 多维审计筛选条 */}
            <div className="flex flex-wrap items-center gap-2.5">
              <Input
                className="!w-72"
                prefix={<Search size={13} className="text-muted-foreground" />}
                placeholder="搜索域名 / 目标 IP / 来源 IP / 规则 / 出站…"
                value={auditQ}
                onChange={e => { setAuditQ(e.target.value); setAuditPage(1) }}
                allowClear
              />
              <Select
                className="w-36"
                value={auditProtocol}
                onChange={v => { setAuditProtocol(v); setAuditPage(1) }}
                options={[
                  { value: '', label: '全部协议' },
                  { value: 'anytls', label: 'ANYTLS' },
                  { value: 'tuic', label: 'TUIC' },
                  { value: 'vless', label: 'VLESS' },
                  { value: 'hysteria2', label: 'HYSTERIA2' },
                  { value: 'trojan', label: 'TROJAN' },
                  { value: 'vmess', label: 'VMESS' },
                  { value: 'shadowsocks', label: 'SHADOWSOCKS' },
                ]}
              />
              <Select
                className="w-28"
                value={auditNetwork}
                onChange={v => { setAuditNetwork(v); setAuditPage(1) }}
                options={[
                  { value: '', label: '全部网络' },
                  { value: 'tcp', label: 'TCP' },
                  { value: 'udp', label: 'UDP' },
                ]}
              />
              <Select
                className="w-36"
                value={auditSort}
                onChange={v => { setAuditSort(v as AuditSort); setAuditPage(1) }}
                options={[
                  { value: 'started_at', label: '按最新时间' },
                  { value: 'bytes', label: '按总流量降序' },
                  { value: 'download', label: '按下载降序' },
                  { value: 'upload', label: '按上传降序' },
                ]}
              />
              <label className="inline-flex items-center gap-2 rounded-lg border border-[var(--soft-border)] px-3 h-9 text-xs cursor-pointer select-none">
                <Switch
                  size="small"
                  checked={auditBlockedOnly}
                  onChange={v => { setAuditBlockedOnly(v); setAuditPage(1) }}
                />
                <span>仅看已拦截</span>
              </label>
              {hasAuditChips && (
                <AntButton type="text" size="small" icon={<X size={13} />} onClick={resetAuditFilters}>
                  重置筛选
                </AntButton>
              )}
            </div>

            {/* 精确下钻过滤标签 */}
            {(auditDomain || auditSourceIp || auditDestIp || auditRule) && (
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span className="text-muted-foreground">精确条件：</span>
                {auditDomain && (
                  <Tag closable onClose={() => { setAuditDomain(''); setAuditPage(1) }} className="!m-0">
                    域名: {auditDomain}
                  </Tag>
                )}
                {auditSourceIp && (
                  <Tag closable onClose={() => { setAuditSourceIp(''); setAuditPage(1) }} className="!m-0">
                    来源 IP: {auditSourceIp}
                  </Tag>
                )}
                {auditDestIp && (
                  <Tag closable onClose={() => { setAuditDestIp(''); setAuditPage(1) }} className="!m-0">
                    目标 IP: {auditDestIp}
                  </Tag>
                )}
                {auditRule && (
                  <Tag closable onClose={() => { setAuditRule(''); setAuditPage(1) }} className="!m-0">
                    规则: {auditRule}
                  </Tag>
                )}
              </div>
            )}

            {/* 命中统计条 */}
            {auditQuery.data && (
              <div className="flex flex-wrap items-center gap-x-5 gap-y-1 text-xs text-muted-foreground tabular-nums">
                <span>
                  命中 <strong className="text-foreground">{auditQuery.data.total.toLocaleString()}</strong> 条连接
                </span>
                <span>
                  合计流量 <strong className="text-foreground">{formatBytes(auditQuery.data.total_bytes)}</strong>
                </span>
                <span>↓ 下载 {formatBytes(auditQuery.data.total_download_bytes)}</span>
                <span>↑ 上传 {formatBytes(auditQuery.data.total_upload_bytes)}</span>
              </div>
            )}
          </div>

          {!auditQuery.data ? (
            <DataState loading={auditQuery.isPending} error={auditQuery.error} retry={() => { void auditQuery.refetch() }} />
          ) : auditQuery.data.items.length === 0 ? (
            <div className="py-12">
              <Empty description={hasAuditChips ? '当前筛选条件下没有匹配的连接记录' : '暂无该用户的全量连接审计记录'} />
            </div>
          ) : (
            <>
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead className="border-b border-[var(--soft-border)] bg-[var(--muted)]/20 text-muted-foreground">
                    <tr>
                      <th className="py-3 pl-6 pr-3 font-medium whitespace-nowrap">建立时间</th>
                      <th className="px-3 py-3 font-medium whitespace-nowrap">节点 / 协议</th>
                      <th className="px-3 py-3 font-medium whitespace-nowrap">来源 IP / 归属地</th>
                      <th className="px-3 py-3 font-medium whitespace-nowrap">目标域名 / 地址</th>
                      <th className="px-3 py-3 font-medium whitespace-nowrap">出站与命中规则</th>
                      <th className="px-3 py-3 text-right font-medium whitespace-nowrap">下载 / 上传</th>
                      <th className="py-3 pl-3 pr-6 text-right font-medium whitespace-nowrap">审计处置</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--soft-border)]">
                    {auditQuery.data.items.map(conn => {
                      const blockTarget = conn.domain || conn.destination_ip
                      const blockKind: 'domain' | 'ip_cidr' = conn.domain ? 'domain' : 'ip_cidr'
                      const isL4Forward = (conn.inbound_type || '').toLowerCase() === 'direct'
                      return (
                        <tr key={`${conn.node_id}:${conn.connection_id}`} className="hover:bg-[var(--muted)]/20">
                          <td className="py-3.5 pl-6 pr-3 whitespace-nowrap tabular-nums text-muted-foreground align-middle">
                            <div>{formatTime(conn.started_at, true)}</div>
                            <div className="text-[10.5px] opacity-70">{conn.network.toUpperCase()}</div>
                          </td>
                          <td className="px-3 py-3.5 whitespace-nowrap align-middle">
                            <div className="font-medium text-foreground">{conn.node_name}</div>
                            <div className="mt-1 flex items-center gap-1.5">
                              <button
                                type="button"
                                className="protocol-tag cursor-pointer hover:border-primary/50"
                                onClick={() => { setAuditProtocol(conn.inbound_type.toLowerCase()); setAuditPage(1) }}
                                title="按此协议筛选"
                              >
                                {(conn.inbound_type || 'unknown').toUpperCase()}
                              </button>
                            </div>
                          </td>
                          <td className="px-3 py-3.5 whitespace-nowrap align-middle">
                            {conn.source_ip ? (
                              <button
                                type="button"
                                className="font-mono text-[11.5px] text-foreground hover:text-primary hover:underline cursor-pointer"
                                onClick={() => { setAuditSourceIp(conn.source_ip); setAuditPage(1) }}
                                title="按此来源 IP 筛选"
                              >
                                {conn.source_ip}
                              </button>
                            ) : <span className="text-muted-foreground">—</span>}
                            {conn.source_geo && (
                              <div className="mt-0.5 text-[11px] text-muted-foreground">{conn.source_geo}</div>
                            )}
                          </td>
                          <td className="px-3 py-3.5 max-w-64 align-middle">
                            <div className="flex items-center gap-1.5 min-w-0">
                              {conn.domain ? (
                                <button
                                  type="button"
                                  className="truncate font-mono text-[11.5px] font-medium text-foreground hover:text-primary hover:underline cursor-pointer"
                                  onClick={() => { setAuditDomain(conn.domain); setAuditPage(1) }}
                                  title={`按域名 ${conn.domain} 筛选`}
                                >
                                  {conn.domain}
                                </button>
                              ) : (
                                <span className="truncate font-mono text-[11.5px] text-foreground">{conn.destination || '—'}</span>
                              )}
                              {conn.destination_port > 0 && (
                                <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground">:{conn.destination_port}</span>
                              )}
                              {isL4Forward && (
                                <Tag
                                  color="orange"
                                  title="L4 端口转发（direct 入站）无法解密隧道内部载荷，此处仅可见下一跳 / 落地服务器地址"
                                  className="!m-0 shrink-0 text-[10px] leading-4"
                                >
                                  L4 转发
                                </Tag>
                              )}
                            </div>
                            <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-muted-foreground truncate">
                              {conn.destination_ip && (
                                <button
                                  type="button"
                                  className="font-mono hover:text-primary hover:underline cursor-pointer"
                                  onClick={() => { setAuditDestIp(conn.destination_ip); setAuditPage(1) }}
                                >
                                  {conn.destination_ip}
                                </button>
                              )}
                              {conn.destination_geo && <span>· {conn.destination_geo}</span>}
                            </div>
                          </td>
                          <td className="px-3 py-3.5 align-middle">
                            <div className="flex items-center gap-1.5">
                              {conn.blocked ? (
                                <Tag color="error" className="!m-0">已拦截</Tag>
                              ) : (
                                <Tag color={conn.outbound === 'direct' ? 'default' : 'blue'} className="!m-0">
                                  {conn.outbound || 'direct'}
                                </Tag>
                              )}
                            </div>
                            <div className="mt-1 max-w-52 truncate text-[11px] text-muted-foreground" title={conn.rule}>
                              {conn.rule || '默认出站'}
                            </div>
                          </td>
                          <td className="px-3 py-3.5 text-right whitespace-nowrap tabular-nums align-middle">
                            <div className="font-medium text-foreground">↓ {formatBytes(conn.download_bytes)}</div>
                            <div className="mt-0.5 text-[11px] text-muted-foreground">↑ {formatBytes(conn.upload_bytes)}</div>
                          </td>
                          <td className="py-3.5 pl-3 pr-6 text-right whitespace-nowrap align-middle">
                            {blockTarget && !conn.blocked ? (
                              <Popconfirm
                                title={`全局封禁 ${blockTarget}？`}
                                description="将立即写入全局流量审计策略并下发至所有在线节点。"
                                okText="确认封禁"
                                cancelText="取消"
                                onConfirm={() => blockMutation.mutate({ kind: blockKind, value: blockTarget })}
                              >
                                <AntButton size="small" danger type="text" icon={<ShieldBan size={13} />}>
                                  封禁
                                </AntButton>
                              </Popconfirm>
                            ) : (
                              <span className="text-[11px] text-muted-foreground">—</span>
                            )}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              <Pagination
                data={{ page: auditQuery.data.page, page_size: auditQuery.data.page_size, total: auditQuery.data.total }}
                showPageSize
                onChange={next => {
                  if (next.page !== undefined) setAuditPage(next.page)
                  if (next.page_size !== undefined) {
                    setAuditPageSize(next.page_size)
                    setAuditPage(1)
                  }
                }}
              />
            </>
          )}
        </section>
      )}
    </div>
  )
}
