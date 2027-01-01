import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useRouterState, useSearch } from '@tanstack/react-router'
import { Alert, Button as AntButton, Collapse, Progress, Segmented, Tag } from 'antd'
import { IconNodes } from '@/components/ui/icons'
import { Activity, ArrowLeft, ArrowUpRight, Globe, Layers, LayoutGrid, List, Plus, Radio, RotateCcw, Route, Sparkles, Users } from 'lucide-react'
import { formatRegionName, isUnknownRegionCode } from '@/components/atlas/regions'
import { Button } from '@/components/ui/button'
import { NodeBatch, NodeSelectAllBox, NodeSelectBox } from '@/components/business/node-batch'
import { NodeBatchConfigModal } from '@/components/business/node-batch-config-modal'
import { useCompactContainer } from '@/hooks/use-mobile'
import { NodeLatencySummaryBadge } from '@/components/business/latency-badge'
import { IPGeoBadge } from '@/components/business/ip-geo-badge'
import { NodeFleetMatrix } from '@/components/business/node-fleet-matrix'
import { RoutingTemplatesView } from '@/components/business/routing-templates-view'
import { ExternalOutboundsView } from '@/components/business/external-outbounds-view'
import { GroupManagerButton } from '@/components/business/node-group-manager'
import { LedgerRecovery } from '@/components/business/node-ledger-recovery'
import { NodeManagementPanel } from '@/components/business/node-management'
import { NodeInterfaceTraffic } from '@/components/business/node-interface'
import { NodeDiagnosticsPanel } from '@/components/business/node-diagnostics-panel'
import { NodeProbeChart } from '@/components/business/node-probe-chart'
import { NodeTlsPanel } from '@/components/business/node-tls-panel'
import { NodeTasks } from '@/components/business/node-tasks'
import { NodeProtocols } from '@/components/business/node-protocols'
import { NodeConfigSections } from '@/components/business/node-config'
import { NodeQuickDrawerButton } from '@/components/business/node-quick-drawer'
import { api } from '@/api/client'
import { DataState, FilterBar, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { DataFreshness, StatusBadge } from '@/components/business/status'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { accountingModeNames, formatBytes, formatRate, formatTime, generateIdempotencyKey } from '@/lib/format'
import { addressFamilyLabel, isIPLiteral, isIPv6Literal, suggestTlsDomainFromNode } from '@/lib/firewall-hint'
import { useI18n } from '@/lib/i18n'
import { nodeListSearch } from '@/lib/node-view'
import { toast } from '@/lib/toast'
import type { Filters, Node, Schema } from '@/api/types'

function NodeLink({ node, search }: { node: Node; search: Filters }) {
  return <Link to="/nodes/$nodeId" params={{ nodeId: node.id }} search={search} className="entity-link">
    <div className="entity-icon"><IconNodes size={16} /></div>
    <div className="min-w-0">
      <strong className="wrap-anywhere" data-no-i18n="">{node.name}</strong>
      <small><code>{node.id}</code> <span>· {node.location}</span></small>
    </div>
  </Link>
}

function ProtocolSummary({ node }: { node: Node }) {
  const current = node.inbounds.filter(i => i.active)
  const outCount = node.outbounds.filter(o => o.active).length
  const protos = [...new Set(current.map(i => i.protocol))]
  const shown = protos.slice(0, 2)
  const extra = protos.length - shown.length
  return node.quality.sampled_at ? <div className="space-y-1">
    <div className="flex flex-wrap items-center gap-1">
      {shown.map(p => <span key={p} className="protocol-tag">{p.toUpperCase()}</span>)}
      {extra > 0 && <span className="protocol-tag">+{extra}</span>}
    </div>
    <p className="m-0 text-xs leading-4 text-muted-foreground whitespace-nowrap">{`${current.length} 入口 · ${outCount} 出站`}</p>
  </div> : <span className="inline-block leading-5 text-xs text-muted-foreground">待同步</span>
}

function LiveRateSummary({ node }: { node: Node }) {
  if (!node.live_fresh) return <span className="inline-block leading-5 text-xs text-muted-foreground">无采样</span>
  return <div className="space-y-0.5 tabular-nums text-xs leading-4">
    {node.live_rate_valid === false ? <div className="text-muted-foreground">等待采样</div> : <>
      <div className="whitespace-nowrap"><span className="text-[var(--chart-1)]">↓</span> <strong className="font-semibold text-foreground">{formatRate(node.download_bps)}</strong></div>
      <div className="whitespace-nowrap text-muted-foreground"><span className="text-[var(--chart-2)]">↑</span> {formatRate(node.upload_bps)}</div>
    </>}
    <div className="text-xs text-muted-foreground whitespace-nowrap">{`${node.active_connections} 连接`}</div>
  </div>
}

function NodeStatusSummary({ node }: { node: Node }) {
  return <div className="flex flex-wrap items-center gap-1.5">
    <NodeStatusBadge node={node} />
    {node.failover_isolated && <Tag color="warning">已隔离</Tag>}
    <NodeLatencySummaryBadge probe={node.endpoint_probe} />
  </div>
}

function controlState(node: Node) {
  return node.agent_state === 'online' ? '已连接' : node.agent_state === 'offline' ? '已断开' : '未接入'
}

function NodeStatusBadge({ node }: { node: Node }) {
  if (!node.enabled) return <StatusBadge status="paused" />
  return <StatusBadge status={node.status === 'offline' && node.agent_state === 'unregistered' ? 'unregistered' : node.status} />
}

function BillingBar({ node, fullWidth = false }: { node: Node; fullWidth?: boolean }) {
  const b = node.billing
  if (b.state === 'unconfigured' || b.quota_bytes === '0') {
    return <span className="text-xs text-muted-foreground">未设月配额</span>
  }
  if (b.completeness === 'unavailable') return <div className="space-y-1"><span className="text-xs text-muted-foreground">用量未知 · 本周期暂无记录</span>{b.auto_drained && <span className="protocol-tag ml-1 bg-[var(--destructive-bg)] text-destructive">已自动熔断</span>}</div>
  const partial = b.completeness === 'partial'
  const barWidth = Math.min(100, Math.max(0, b.used_percent))
  const tone = b.state === 'exceeded' ? 'var(--destructive)' : b.state === 'warning' ? 'var(--warning)' : 'var(--chart-1)'
  const tzNote = b.cycle_timezone && b.cycle_timezone !== 'Asia/Singapore' ? ` · ${b.cycle_timezone}` : ''
  return <div className={fullWidth ? 'w-full' : 'w-48'}>
    <div className="flex items-center justify-between gap-2 text-xs leading-4 tabular-nums whitespace-nowrap">
      <span>{partial && '≥'}{formatBytes(b.used_bytes)} / {formatBytes(b.quota_bytes)}</span>
      <strong className={b.state === 'exceeded' ? 'text-destructive' : b.state === 'warning' ? 'text-warning' : ''}>{b.used_percent.toFixed(0)}%</strong>
    </div>
    <div className="my-1.5 leading-none">
      <Progress percent={barWidth} size={['100%', 5]} showInfo={false} strokeColor={tone} railColor="var(--track-bg)" aria-label="账期流量使用比例" />
    </div>
    <div className="flex flex-wrap items-center gap-1 text-xs leading-4 text-muted-foreground">
      <span>{`${b.reset_day}日重置 · ${accountingModeNames[b.accounting_mode]}${tzNote}`}</span>
      {b.source === 'host_interface' && <span className="protocol-tag">网卡</span>}
      {b.auto_drained && <span className="protocol-tag bg-[var(--destructive-bg)] text-destructive">已自动暂停</span>}
    </div>
    {(BigInt(b.boundary_upload_bytes ?? '0') > 0n || BigInt(b.boundary_download_bytes ?? '0') > 0n) && <p className="text-xs text-muted-foreground">跨账期归属待定，上传最多 {formatBytes(b.boundary_upload_bytes ?? '0')}，下载最多 {formatBytes(b.boundary_download_bytes ?? '0')}。配额提醒按已确认用量计算。</p>}
  </div>
}

export function NodesPage() {
  const { locale, m } = useI18n()
  const client = useQueryClient()
  const search = useSearch({ strict: false })
  const navigate = useNavigate()
  const listSearch = useMemo(() => nodeListSearch(search), [search])
  const { filters, update } = useFilters()
  const compact = useCompactContainer()
  const [batchConfigOpen, setBatchConfigOpen] = useState(false)
  const viewMode: 'directory' | 'matrix' | 'routing' | 'outbounds' =
    search.nodes_view === 'matrix'
      ? 'matrix'
      : search.nodes_view === 'routing'
        ? 'routing'
        : search.nodes_view === 'outbounds'
          ? 'outbounds'
          : 'directory'
  const setViewMode = (next: 'directory' | 'matrix' | 'routing' | 'outbounds') => {
    void navigate({
      to: '/nodes',
      search: { ...listSearch, nodes_view: next === 'directory' ? undefined : next },
      resetScroll: false,
    })
  }
  const query = useQuery({ queryKey: ['nodes', filters], queryFn: ({ signal }) => api.nodes(filters, signal), placeholderData: keepPreviousData, refetchInterval: viewMode === 'directory' ? 15_000 : false })
  const overviewQuery = useQuery({ queryKey: ['overview'], queryFn: ({ signal }) => api.overview(signal), staleTime: 30_000, retry: false })
  const nodes = useMemo(() => query.data?.items ?? [], [query.data?.items])
  const regionOptions = useMemo(() => {
    const map = new Map<string, { value: string; label: string }>()
    for (const r of overviewQuery.data?.regions ?? []) {
      const code = r.id.toLowerCase()
      if (code) map.set(code, { value: code, label: formatRegionName(r.id, locale, r.name) })
    }
    for (const n of nodes) {
      const code = n.region.toLowerCase()
      if (code && !map.has(code)) map.set(code, { value: code, label: formatRegionName(n.region, locale, n.location) })
    }
    return [...map.values()]
  }, [overviewQuery.data?.regions, nodes, locale])
  const unknownRegionCount = useMemo(() => {
    const fromOverview = (overviewQuery.data?.regions ?? [])
      .filter(r => isUnknownRegionCode(r.id))
      .reduce((sum, r) => sum + r.node_count, 0)
    if (fromOverview > 0) return fromOverview
    return nodes.filter(n => isUnknownRegionCode(n.region)).length
  }, [overviewQuery.data?.regions, nodes])
  const detectRegions = useMutation({
    mutationFn: () => api.autoDetectNodeRegions(generateIdempotencyKey()),
    onSuccess: async res => {
      if (res.updated_count > 0) {
        toast.success(`已自动识别 ${res.updated_count} 台节点的地区${res.remaining_count > 0 ? `（仍有 ${res.remaining_count} 台需手动指定）` : ''}`)
      } else if (res.remaining_count > 0) {
        toast.info(`暂未能自动识别剩余 ${res.remaining_count} 台节点，可在「系统 → 离线 IP 归属地库」更新后重试或进入节点详情手动修改`)
      } else {
        toast.info('所有节点均已识别地区')
      }
      await Promise.all([
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
        client.invalidateQueries({ queryKey: ['overview-node-regions'] }),
      ])
    },
    onError: error => toast.error(error.message),
  })
  const columns = useMemo<DisplayColumn<Node>[]>(() => [
    { id: 'select', label: m.nodes.colSelect, header: <div className="flex items-center"><NodeSelectAllBox /></div>, render: n => <div className="flex items-center"><NodeSelectBox node={n} /></div> },
    { id: 'name', label: m.nodes.colNode, defaultSortDir: 'asc', sortValue: n => n.name, render: n => <NodeLink node={n} search={listSearch} /> },
    { id: 'status', label: m.nodes.colStatus, defaultSortDir: 'asc', sortValue: n => n.enabled ? n.status : 'paused', render: n => <NodeStatusSummary node={n} /> },
    { id: 'live', label: m.nodes.colRate, sortValue: n => n.live_fresh && n.live_rate_valid !== false ? n.download_bps + n.upload_bps : -1, render: n => <LiveRateSummary node={n} /> },
    { id: 'billing', label: m.nodes.colQuota, sortValue: n => n.billing.quota_bytes === '0' ? -1 : n.billing.used_percent, render: n => <BillingBar node={n} /> },
    { id: 'protocol', label: m.nodes.colProtocol, sortValue: n => n.inbounds.filter(i => i.active).length, render: n => <ProtocolSummary node={n} /> },
    { id: 'users', label: m.nodes.colUsers, sortValue: n => n.users_count, render: n => <span className="inline-block leading-5 tabular-nums text-xs">{n.users_count}</span> },
    { id: 'preview', label: m.nodes.colActions, render: n => <NodeQuickDrawerButton node={n} listSearch={listSearch} /> },
  ], [listSearch, m.nodes])
  return <div className="node-workspace">
    <PageHeader title={m.nodes.title} description={m.nodes.description} action={<div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
      <div className="mobile-scroll-x w-full sm:w-auto">
        <Segmented
          size="middle"
          aria-label="切换视图"
          value={viewMode}
          onChange={v => setViewMode(v as 'directory' | 'matrix' | 'routing' | 'outbounds')}
          options={[
            { label: <span className="inline-flex items-center gap-1.5"><List size={14} />{m.nodes.viewDirectory}</span>, value: 'directory' },
            { label: <span className="inline-flex items-center gap-1.5"><LayoutGrid size={14} />{m.nodes.viewMatrix}</span>, value: 'matrix' },
            { label: <span className="inline-flex items-center gap-1.5"><Route size={14} />{m.nodes.viewRouting}</span>, value: 'routing' },
            { label: <span className="inline-flex items-center gap-1.5"><Globe size={14} />{m.nodes.viewOutbounds}</span>, value: 'outbounds' },
          ]}
        />
      </div>
      {(nodes.length > 0 || (overviewQuery.data?.node_count ?? 0) > 0) && <Button variant="outline" onClick={() => setBatchConfigOpen(true)}><Layers size={15} />{m.nodes.batchConfig}</Button>}
      <GroupManagerButton nodes={nodes} />
      <Link className="workspace-link bg-primary text-primary-foreground hover:bg-primary/90" to="/nodes/new" search={listSearch}><Plus size={16} />{m.nodes.addNode}</Link>
    </div>} />
    {batchConfigOpen && (
      <NodeBatchConfigModal
        nodes={nodes}
        open={batchConfigOpen}
        onClose={() => setBatchConfigOpen(false)}
      />
    )}
    {viewMode === 'matrix' ? (
      <NodeFleetMatrix listSearch={listSearch} />
    ) : viewMode === 'routing' ? (
      <RoutingTemplatesView />
    ) : viewMode === 'outbounds' ? (
      <ExternalOutboundsView nodes={nodes} />
    ) : <>
    {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    {unknownRegionCount > 0 && (
      <div className="mb-6">
        <Alert
          type="info"
          showIcon
          title={`有 ${unknownRegionCount} 台节点尚未识别地区（暂未在 3D 地球标注）`}
          description="点击右侧按钮可按服务器公网 IP 归属地与节点名称一键自动补全地区。"
          action={
            <AntButton size="small" type="primary" icon={<Sparkles size={13} />} loading={detectRegions.isPending} onClick={() => detectRegions.mutate()}>
              自动识别地区
            </AntButton>
          }
        />
      </div>
    )}
    <section className="panel node-directory overflow-hidden" aria-label={m.nodes.viewDirectory}>
      <FilterBar placeholder={m.nodes.searchPlaceholder} filters={filters} onChange={update} statuses={[['online', m.status.online], ['degraded', m.status.degraded], ['offline', m.overview.offline], ['paused', m.status.paused]]} regions={regionOptions.length ? regionOptions : true} sort={true} />
      <NodeBatch nodes={nodes} scope={JSON.stringify(filters)} returnSearch={listSearch}>
        {query.isPending || (!query.data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
          {!compact ? (
            <div className="desktop-table"><DataTable data={nodes} columns={columns} rowId={n => n.id} /></div>
          ) : (
            <div className="mobile-cards">
              {nodes.length > 0 && (
                <div className="flex items-center gap-2 px-1 pb-0.5 text-xs text-muted-foreground">
                  <NodeSelectAllBox />
                  <span>{m.nodes.selectAllPage}</span>
                </div>
              )}
              {nodes.map(n => <article className="mobile-record space-y-2.5" key={n.id}>
                <div className="flex items-start gap-2.5">
                  <div className="pt-1"><NodeSelectBox node={n} /></div>
                  <div className="min-w-0 flex-1"><NodeLink node={n} search={listSearch} /></div>
                  <div className="flex shrink-0 flex-col items-end gap-1.5">
                    <NodeStatusBadge node={n} />
                    <NodeQuickDrawerButton node={n} listSearch={listSearch} />
                  </div>
                </div>
                {(n.failover_isolated || n.endpoint_probe) && (
                  <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                    {n.failover_isolated && <Tag color="warning">已隔离</Tag>}
                    <NodeLatencySummaryBadge probe={n.endpoint_probe} />
                  </div>
                )}
                <dl className="surface-well grid grid-cols-2 gap-3 rounded-lg px-3 py-2.5">
                  <div><dt className="mb-1 text-xs text-muted-foreground">实时速率</dt><dd><LiveRateSummary node={n} /></dd></div>
                  <div><dt className="mb-1 text-xs text-muted-foreground">授权用户</dt><dd className="text-sm font-semibold tabular-nums text-foreground">{n.users_count} 位</dd></div>
                </dl>
                <div className="space-y-2 pt-0.5">
                  <div className="text-xs font-medium text-muted-foreground">月度配额</div>
                  <BillingBar node={n} fullWidth />
                  <ProtocolSummary node={n} />
                </div>
              </article>)}
              {!nodes.length && <DataState />}
            </div>
          )}
          <Pagination data={query.data!} onChange={update} showPageSize />
        </>}
      </NodeBatch>
    </section>
    </>}
  </div>
}

const nodeViews = [
  { value: 'status', label: '运行状态' },
  { value: 'config', label: '配置与协议' },
  { value: 'tasks', label: '管理任务' },
] as const
type NodeView = (typeof nodeViews)[number]['value']

export function NodeDetail() {
  const { nodeId = '' } = useParams({ strict: false })
  return <NodeDetailContent key={nodeId} nodeId={nodeId} />
}

function NodeDetailContent({ nodeId }: { nodeId: string }) {
  const search = useSearch({ strict: false }), navigate = useNavigate()
  const listSearch = nodeListSearch(search)
  const view: NodeView = search.node_view ?? 'status'
  const select = (next: NodeView) => navigate({
    to: '/nodes/$nodeId', params: { nodeId },
    search: { ...listSearch, node_view: next === 'status' ? undefined : next }, resetScroll: false,
  })
  // Keep an open editor or an in-flight receipt observer alive across view changes.
  // Routes to different nodes still remount this workspace, never sharing drafts.
  const [visited, setVisited] = useState<ReadonlySet<NodeView>>(() => new Set([view]))
  if (!visited.has(view)) setVisited(new Set([...visited, view]))

  const client = useQueryClient()
  const nodeQuery = useQuery({ queryKey: ['node', nodeId], queryFn: ({ signal }) => api.node(nodeId, signal), refetchInterval: 15_000 })
  const ledgerQuery = useQuery({ queryKey: ['node-ledger', nodeId], queryFn: ({ signal }) => api.nodeLedger(nodeId, signal), enabled: !!nodeQuery.data, refetchInterval: view === 'status' ? 30_000 : false })
  const clearFailover = useMutation({
    mutationFn: () => api.clearNodeFailover(nodeId, generateIdempotencyKey()),
    onSuccess: async res => {
      toast.success(`已将节点放回订阅（刷新 ${res.refreshed_users} 位用户）`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['node-failover-policy'] }),
      ])
    },
    onError: error => toast.error(error.message),
  })
  const probe = useMutation({
    mutationFn: () => api.probeNodeEndpoints(nodeId, generateIdempotencyKey()),
    onSuccess: async res => {
      const reachable = res.entries.filter(e => e.status === 'ok' && e.reachable).length
      const tcpTotal = res.entries.filter(e => e.status !== 'udp_skipped').length
      if (tcpTotal > 0) toast.success(`延迟测试完成：${reachable}/${tcpTotal} 个入口可达`)
      else if (res.entries.length > 0) toast.info(`当前仅有 ${res.entries.length} 个 UDP 入口（跳过 TCP 测速）`)
      else toast.warning('未发现可测速的协议入口，请先同步配置并检查公网地址')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
        client.invalidateQueries({ queryKey: ['node-probe-history', nodeId] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
      ])
    },
    onError: error => toast.error(error.message),
  })
  const n = nodeQuery.data
  const hash = useRouterState({ select: state => state.location.hash })
  const loadedNodeId = n?.id
  useEffect(() => {
    // The hash can precede the node data; repeat only for opt-in anchors.
    if (loadedNodeId && view === 'status' && (hash === 'node-sync' || hash === 'node-certificates')) {
      document.getElementById(hash)?.scrollIntoView({ block: 'start' })
    }
  }, [hash, loadedNodeId, view])
  const back = <Link to="/nodes" search={listSearch} className="back-link"><ArrowLeft size={16} />返回节点列表</Link>
  if (!n) return <>{back}<DataState loading={nodeQuery.isPending} error={nodeQuery.error} retry={() => nodeQuery.refetch()} /></>

  const activeInbounds = n.inbounds.filter(i => i.active)
  const activeProtos = [...new Set(activeInbounds.map(i => i.protocol))]
  const b = n.billing
  const hasQuota = b.state !== 'unconfigured' && b.quota_bytes !== '0'
  const quotaTone = b.state === 'exceeded' ? 'var(--destructive)' : b.state === 'warning' ? 'var(--warning)' : 'var(--primary)'

  return <div className="node-workspace">
    {back}
    <div className="workspace-identity">
      <PageHeader title={n.name} description={`${n.id} · ${n.location}`} action={<div className="flex flex-wrap items-center gap-2">
        <NodeStatusBadge node={n} />
        {n.failover_isolated && <Tag color="warning">已摘除订阅</Tag>}
        <AntButton size="small" loading={probe.isPending} onClick={() => probe.mutate()}>测延迟</AntButton>
        <Link to="/usage" search={{ node: nodeId, traffic_view: 'ledger' }} className="workspace-link">查看节点流量 <ArrowUpRight size={15} /></Link>
      </div>} />
    </div>
    {n.failover_isolated && (
      <Alert
        type="warning"
        role="status"
        showIcon
        className="mb-4"
        title="该节点已临时下线，当前已从用户订阅移除（原密码保留）"
        description={n.failover_reason || '节点连续检测不可达或连接断开；恢复后会自动重新上线，也可手动立即恢复。'}
        action={
          <AntButton size="small" icon={<RotateCcw size={13} />} loading={clearFailover.isPending} onClick={() => clearFailover.mutate()}>
            立即放回订阅
          </AntButton>
        }
      />
    )}
    {nodeQuery.error && <StaleErrorBanner error={nodeQuery.error} onRetry={() => { void nodeQuery.refetch() }} />}

    {/* 跨页签 4 格紧凑 KPI 摘要条 */}
    <section aria-label="节点核心摘要" className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
      <div className="kpi-tile p-3 flex flex-col justify-between gap-1.5" data-accent={n.agent_state === 'online' ? 'emerald' : 'amber'}>
        <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className="inline-flex items-center gap-1.5"><Radio size={13} className="text-[var(--link)]" aria-hidden />连接状态</span>
          <NodeLatencySummaryBadge probe={n.endpoint_probe} />
        </div>
        <div className="text-sm font-bold text-foreground">{controlState(n)}</div>
        <div className="text-xs text-muted-foreground tabular-nums">
          最近通信：{n.agent_last_seen ? formatTime(n.agent_last_seen, true) : '暂无'}
        </div>
      </div>

      <div className="kpi-tile p-3 flex flex-col justify-between gap-1.5" data-accent="primary">
        <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className="inline-flex items-center gap-1.5"><Activity size={13} className="text-[var(--link)]" aria-hidden />实时速率</span>
          <DataFreshness quality={n.quality} compact />
        </div>
        {n.live_fresh && n.live_rate_valid !== false ? (
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 tabular-nums">
            <span className="text-base font-bold text-foreground"><span className="text-[var(--chart-1)]">↓</span> {formatRate(n.download_bps)}</span>
            <span className="text-xs text-muted-foreground"><span className="text-[var(--chart-2)]">↑</span> {formatRate(n.upload_bps)}</span>
          </div>
        ) : (
          <div className="text-sm font-medium text-muted-foreground">{n.live_fresh ? '统计中' : '暂无数据'}</div>
        )}
        <div className="text-xs text-muted-foreground tabular-nums">
          {n.live_fresh ? `${n.active_connections} 个活跃连接` : '等待数据上报'}
        </div>
      </div>

      <div className="kpi-tile p-3 flex flex-col justify-between gap-1.5" data-accent={b.state === 'exceeded' ? 'danger' : b.state === 'warning' ? 'amber' : 'cyan'}>
        <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
          <span>{b.source === 'host_interface' ? '网卡月配额' : '月流量配额'}</span>
          {hasQuota && b.completeness !== 'unavailable' ? (
            <strong className={`tabular-nums ${b.state === 'exceeded' ? 'text-destructive' : b.state === 'warning' ? 'text-warning' : 'text-foreground'}`}>
              {b.used_percent.toFixed(0)}%
            </strong>
          ) : (
            <button type="button" onClick={() => { void select('config') }} className="text-xs text-[var(--link)] hover:underline">设置</button>
          )}
        </div>
        {hasQuota ? (
          <>
            <div className="text-sm font-bold tabular-nums text-foreground">
              {b.completeness === 'unavailable' ? '暂无数据' : `${b.completeness === 'partial' ? '≥' : ''}${formatBytes(b.used_bytes)}`}
              <span className="text-xs font-normal text-muted-foreground"> / {formatBytes(b.quota_bytes)}</span>
            </div>
            <div className="space-y-1">
              {b.completeness !== 'unavailable' && (
                <div className="leading-none">
                  <Progress percent={Math.min(100, Math.max(0, b.used_percent))} size={['100%', 4]} showInfo={false} strokeColor={quotaTone} railColor="var(--track-bg)" aria-label="月度配额进度" />
                </div>
              )}
              <div className="text-xs text-muted-foreground tabular-nums">{`${b.reset_day}日重置 · ${accountingModeNames[b.accounting_mode]}`}</div>
            </div>
          </>
        ) : (
          <>
            <div className="text-sm font-bold text-foreground">不限流量</div>
            <div className="text-xs text-muted-foreground">可在「配置与协议」设置配额</div>
          </>
        )}
      </div>

      <button
        type="button"
        onClick={() => { void select('config') }}
        className="kpi-tile group p-3 text-left flex flex-col justify-between gap-1.5"
        data-accent="slate"
      >
        <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className="inline-flex items-center gap-1.5"><Users size={13} className="text-[var(--link)]" aria-hidden />用户与协议</span>
          <span className="inline-flex items-center gap-0.5 text-xs text-[var(--link)] opacity-80 group-hover:opacity-100">
            管理 <ArrowUpRight size={11} />
          </span>
        </div>
        <div className="flex flex-wrap items-baseline gap-x-2 tabular-nums">
          <span className="text-base font-semibold text-foreground">{n.users_count} 位用户</span>
          <span className="text-xs text-muted-foreground">· {activeInbounds.length} 个入口</span>
        </div>
        <div className="flex flex-wrap items-center gap-1">
          {activeProtos.length > 0 ? activeProtos.slice(0, 3).map(p => (
            <span key={p} className="protocol-tag">{p.toUpperCase()}</span>
          )) : <span className="text-xs text-muted-foreground">待同步协议</span>}
          {activeProtos.length > 3 && <span className="protocol-tag">+{activeProtos.length - 3}</span>}
        </div>
      </button>
    </section>

    <div className="mb-4"><WorkspaceTabs label="节点工作区" options={nodeViews} value={view} onChange={select} /></div>
    <LedgerRecovery node={n} ledger={ledgerQuery.data} readError={ledgerQuery.error} showDetails={view === 'status'} onViewStatus={() => { void select('status') }} />
    {visited.has('status') && <div hidden={view !== 'status'}>
      <NodeRuntime node={n} ledger={ledgerQuery.data} ledgerError={ledgerQuery.error} retryLedger={() => { void ledgerQuery.refetch() }} active={view === 'status'} onConfigure={() => { void select('config') }} />
    </div>}
    {visited.has('config') && <div hidden={view !== 'config'}>
      <div className="grid min-w-0 gap-4">
        <NodeProtocols key={`proto-${nodeId}`} node={n} />
        <NodeManagementPanel key={`mgmt-${nodeId}`} nodeId={nodeId} node={n} />
        <NodeConfigSections key={`cfg-${nodeId}`} nodeId={nodeId} />
      </div>
    </div>}
    {view === 'tasks' && <NodeTasks nodeId={nodeId} />}
  </div>
}

type LedgerStatus = Schema['NodeLedgerStatus']

const syncStates: Record<Node['config_sync_state'], string> = {
  synced: '已同步', pending_restart: '有外部修改，待生效', pending_sync: '正在同步外部修改', unknown: '等待首次同步', conflict: '同步冲突',
}
const subAddressModes: Record<NonNullable<Node['subscription_address_mode']>, string> = {
  dual_stack: '默认域名', split_v4_v6: 'IPv4 / IPv6 分开', ipv4_only: '仅 IPv4', ipv6_only: '仅 IPv6',
}

function NodeMetaCell({ label, children, span2 = false }: { label: string; children: ReactNode; span2?: boolean }) {
  return (
    <div className={`min-w-0 py-2.5 ${span2 ? 'sm:col-span-2' : ''}`}>
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className="mt-0.5 text-xs font-medium text-foreground break-words">{children}</div>
    </div>
  )
}

function NodeRuntime({ node: n, ledger, ledgerError, retryLedger, active, onConfigure }: {
  node: Node; ledger?: LedgerStatus; ledgerError: Error | null; retryLedger: () => void; active: boolean; onConfigure: () => void
}) {
  const b = n.billing
  const publicHostFam = addressFamilyLabel(n.public_host)
  const publicHostIsIP = isIPLiteral(n.public_host)
  const publicHostIsIPv6 = isIPv6Literal(n.public_host ?? '')
  const suggestedDomain = suggestTlsDomainFromNode(n, ledger?.tls_check?.entries)
  const showAddressHint = publicHostIsIPv6 || (publicHostIsIP && !!suggestedDomain)
  return <div className="grid min-w-0 gap-6">
    <NodeProbeChart nodeId={n.id} active={active} />
    <div className="grid min-w-0 items-start gap-6 min-[1180px]:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
      <section id="node-sync" className="panel min-w-0 p-4 space-y-2 scroll-mt-20" aria-label="节点资料">
        <div className="flex flex-wrap items-center justify-between gap-2 pb-2 border-b border-[var(--soft-border)]">
          <h2>基本信息</h2>
          <span className="text-xs text-muted-foreground tabular-nums">
            配置 v{n.revision} · {syncStates[n.config_sync_state] ?? '待同步'}
          </span>
        </div>
        <div className="grid gap-x-6 divide-y divide-[var(--soft-border)] sm:grid-cols-2">
          <NodeMetaCell label="节点 ID"><code className="wrap-anywhere">{n.id}</code></NodeMetaCell>
          <NodeMetaCell label="连接方式">{subAddressModes[n.subscription_address_mode ?? 'dual_stack']}</NodeMetaCell>
          <NodeMetaCell label="服务器 IP" span2={!n.public_host}>
            <span className="inline-flex flex-wrap items-center gap-1.5">
              <code className="wrap-anywhere">{n.management_address}</code>
              <IPGeoBadge ip={n.management_address} geo={n.management_geo} label="服务器 IP" />
            </span>
          </NodeMetaCell>
          {n.public_host && (
            <NodeMetaCell label={publicHostIsIP ? '公网主地址' : '公网域名'}>
              <span className="inline-flex flex-wrap items-center gap-1.5">
                <code className="wrap-anywhere">{n.public_host}</code>
                {publicHostIsIP && publicHostFam && <Tag color={publicHostIsIPv6 ? 'purple' : 'default'}>{publicHostFam}</Tag>}
              </span>
            </NodeMetaCell>
          )}
          {n.public_ipv4 && (
            <NodeMetaCell label="IPv4 地址">
              <span className="inline-flex flex-wrap items-center gap-1.5">
                <code className="wrap-anywhere">{n.public_ipv4}</code>
                <IPGeoBadge ip={n.public_ipv4} geo={n.public_ipv4_geo} label="IPv4" />
              </span>
            </NodeMetaCell>
          )}
          {n.public_ipv6 && (
            <NodeMetaCell label="IPv6 地址">
              <span className="inline-flex flex-wrap items-center gap-1.5">
                <code className="wrap-anywhere">{n.public_ipv6}</code>
                <IPGeoBadge ip={n.public_ipv6} geo={n.public_ipv6_geo} label="IPv6" />
              </span>
            </NodeMetaCell>
          )}
          <NodeMetaCell label="程序版本">
            <span className="tabular-nums">sing-box {n.version}{n.agent_version ? ` · Agent ${n.agent_version}` : ''}</span>
          </NodeMetaCell>
          <NodeMetaCell label="最近更新">
            <span className="tabular-nums">{formatTime(n.live_sampled_at || n.quality.sampled_at, true) || '—'}</span>
          </NodeMetaCell>
        </div>
        {showAddressHint && (
          <Alert
            type="warning"
            showIcon
            title={suggestedDomain
              ? `公网主地址当前为纯 ${publicHostFam}，建议改为证书域名 ${suggestedDomain}`
              : '公网主地址当前为纯 IPv6 地址'}
            description={suggestedDomain
              ? `主控探测与用户订阅目前实际拨号的是 ${n.public_host}，而非 ${suggestedDomain}；如果该节点主要通过域名或 IPv4 接入，请前往「配置与协议 → 编辑信息」修正公网主地址。`
              : '主控探测与用户订阅会直接拨号此 IPv6 地址；若 VPS 未开放 IPv6 入口端口或客户端主要使用 IPv4/域名，请前往「配置与协议 → 编辑信息」修改。'}
            action={<AntButton size="small" type="primary" onClick={onConfigure}>去编辑信息</AntButton>}
          />
        )}
        {n.config_sync_error && (
          <p role="alert" className="field-error text-xs">同步错误：<code>{n.config_sync_error}</code></p>
        )}
      </section>
      <NodeBilling node={n} active={active} onConfigure={onConfigure} />
    </div>
    <NodeDiagnosticsPanel nodeId={n.id} active={active} />
    <div className="grid min-w-0 items-stretch gap-6 min-[1180px]:grid-cols-2">
      <NodeInterfaceTraffic nodeId={n.id} cycleTimezone={b.cycle_timezone} active={active} />
      <NodeTlsPanel node={n} ledger={ledger} ledgerError={ledgerError} retryLedger={retryLedger} onConfigure={onConfigure} />
    </div>
  </div>
}

function NodeBilling({ node, active, onConfigure }: { node: Node; active: boolean; onConfigure: () => void }) {
  const b = node.billing
  const [historyOpen, setHistoryOpen] = useState(false)
  const history = useQuery({
    queryKey: ['node-billing-history', node.id], queryFn: ({ signal }) => api.nodeBillingHistory(node.id, 6, signal), enabled: active && historyOpen,
  })
  return <section className="panel min-w-0 p-4 space-y-3" aria-label="节点流量账单">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2>{b.source === 'host_interface' ? '本月网卡流量' : '本月流量'}</h2>
      <AntButton type="link" style={{ paddingInline: 0 }} onClick={onConfigure}>修改配额</AntButton>
    </div>
    {b.state === 'unconfigured' || b.quota_bytes === '0' ? (
      <p className="text-sm text-muted-foreground">暂未设置月流量上限，可在「配置与协议 → 编辑信息」中开启。</p>
    ) : (
      <div className="space-y-2">
        <BillingBar node={node} fullWidth />
        <p className="text-xs text-muted-foreground tabular-nums">本周期：{b.cycle_from} ~ {b.cycle_to}（{b.cycle_timezone}）</p>
        {b.completeness !== 'unavailable' && <p className="text-xs text-muted-foreground tabular-nums">
          {b.completeness === 'partial' && '部分统计 · '}{b.source === 'host_interface' ? '入站 RX' : '上传'} {formatBytes(b.upload_bytes)} / {b.source === 'host_interface' ? '出站 TX' : '下载'} {formatBytes(b.download_bytes)}
        </p>}
        {b.auto_drain_percent >= 50 && <p className="text-xs text-muted-foreground">超出 {b.auto_drain_percent}% 自动停用</p>}
      </div>
    )}
    {((b.monthly_cost ?? 0) > 0 || b.renew_at) && (
      <div className="flex flex-wrap items-center gap-2 rounded-lg bg-[var(--surface-well)] px-3 py-2 text-xs">
        {(b.monthly_cost ?? 0) > 0 && (
          <Tag color="blue" className="tabular-nums">
            费用 {(b.monthly_cost ?? 0).toFixed(2)} {b.currency || 'USD'} / {b.billing_cycle === 'annual' ? '年' : b.billing_cycle === 'semiannual' ? '半年' : b.billing_cycle === 'quarterly' ? '季' : '月'}
            {(b.monthly_equivalent_cost ?? 0) > 0 && b.billing_cycle && b.billing_cycle !== 'monthly' ? `（折合 ${(b.monthly_equivalent_cost ?? 0).toFixed(2)}/月）` : ''}
          </Tag>
        )}
        {b.renew_at && (
          <Tag color={typeof b.days_until_renew === 'number' && b.days_until_renew <= 7 && !b.auto_renew ? 'error' : 'default'} className="tabular-nums">
            续费日 {b.renew_at}
            {typeof b.days_until_renew === 'number' ? (b.days_until_renew < 0 ? `（已超期 ${-b.days_until_renew} 天）` : `（剩 ${b.days_until_renew} 天）`) : ''}
            {b.auto_renew ? ' · 自动续费' : ''}
          </Tag>
        )}
      </div>
    )}
    <Collapse
      size="small"
      activeKey={historyOpen ? ['history'] : []}
      onChange={keys => setHistoryOpen(Array.isArray(keys) ? keys.includes('history') : keys === 'history')}
      items={[{
        key: 'history',
        label: '查看近 6 周期历史账单',
        children: <div className="space-y-1.5">
          {history.isPending || history.error ? <DataState loading={history.isPending} error={history.error} retry={() => history.refetch()} /> : history.data.cycles.map((c, i) => (
            <div key={c.cycle_from} className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted/50 px-2.5 py-1.5 text-xs tabular-nums">
              <span>{c.cycle_from} 至 {c.cycle_to}{i === 0 && '（当期）'}</span>
              <span>{c.completeness === 'unavailable' ? '用量未知' : <>{c.completeness === 'partial' && '至少 '}{formatBytes(c.used_bytes)} {c.quota_bytes !== '0' ? `/ ${formatBytes(c.quota_bytes)} (${c.used_percent.toFixed(1)}%)` : ''}</>}</span>
            </div>
          ))}
        </div>,
      }]}
    />
  </section>
}
