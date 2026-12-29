import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useRouterState, useSearch } from '@tanstack/react-router'
import { Alert, Button as AntButton, Collapse, Progress, Segmented, Tag } from 'antd'
import { IconNodes } from '@/components/ui/icons'
import { Activity, ArrowLeft, ArrowUpRight, Layers, LayoutGrid, List, Plus, Radio, RotateCcw, Route, Users, type LucideIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { NodeBatch, NodeSelectAllBox, NodeSelectBox } from '@/components/business/node-batch'
import { NodeBatchConfigModal } from '@/components/business/node-batch-config-modal'
import { useCompactContainer } from '@/hooks/use-mobile'
import { NodeLatencySummaryBadge } from '@/components/business/latency-badge'
import { IPGeoBadge } from '@/components/business/ip-geo-badge'
import { NodeFleetMatrix } from '@/components/business/node-fleet-matrix'
import { RoutingTemplatesView } from '@/components/business/routing-templates-view'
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
import { DataState, FilterBar, KeyValue, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { DataFreshness, StatusBadge } from '@/components/business/status'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { accountingModeNames, formatBytes, formatRate, formatTime } from '@/lib/format'
import { useI18n } from '@/lib/i18n'
import { nodeListSearch } from '@/lib/node-view'
import { toast } from '@/lib/toast'
import type { Filters, Node, Schema } from '@/api/types'

function NodeLink({ node, search }: { node: Node; search: Filters }) {
  return <Link to="/nodes/$nodeId" params={{ nodeId: node.id }} search={search} className="entity-link">
    <div className="entity-icon"><IconNodes size={16} /></div>
    <div className="min-w-0">
      <strong className="wrap-anywhere">{node.name}</strong>
      <small><code>{node.id}</code> <span>· {node.location}</span></small>
    </div>
  </Link>
}

function ProtocolSummary({ node }: { node: Node }) {
  const current = node.inbounds.filter(i => i.active)
  const protos = [...new Set(current.map(i => i.protocol))]
  const shown = protos.slice(0, 2)
  const extra = protos.length - shown.length
  return node.quality.sampled_at ? <div className="space-y-1.5">
    <div className="flex flex-wrap items-center gap-1.5">
      {shown.map(p => <span key={p} className="protocol-tag">{p.toUpperCase()}</span>)}
      {extra > 0 && <span className="protocol-tag">+{extra}</span>}
    </div>
    <p className="m-0 text-[11.5px] leading-4 text-muted-foreground whitespace-nowrap">{current.length} 入口 · {node.outbounds.filter(o => o.active).length} 出站</p>
  </div> : <span className="inline-block leading-5 text-xs text-muted-foreground">待同步</span>
}

function LiveRateSummary({ node }: { node: Node }) {
  if (!node.live_fresh) return <span className="inline-block leading-5 text-xs text-muted-foreground">无采样</span>
  return <div className="space-y-0.5 tabular-nums text-xs leading-4">
    {node.live_rate_valid === false ? <div className="text-muted-foreground">等待采样</div> : <>
      <div className="whitespace-nowrap"><span className="text-primary">↓</span> <strong className="font-semibold text-foreground">{formatRate(node.download_bps)}</strong></div>
      <div className="whitespace-nowrap text-muted-foreground"><span className="text-chart-2">↑</span> {formatRate(node.upload_bps)}</div>
    </>}
    <div className="text-[11px] text-muted-foreground whitespace-nowrap">{node.active_connections} 连接</div>
  </div>
}

function NodeStatusSummary({ node }: { node: Node }) {
  return <div className="flex flex-wrap items-center gap-1.5">
    <NodeStatusBadge node={node} />
    {node.failover_isolated && <Tag color="warning" className="!m-0">已隔离</Tag>}
    <NodeLatencySummaryBadge probe={node.endpoint_probe} />
  </div>
}

function controlState(node: Node) {
  return node.agent_state === 'online' ? '管理通道在线' : node.agent_state === 'offline' ? '管理通道失联' : '管理通道未登记'
}

function NodeStatusBadge({ node }: { node: Node }) {
  if (!node.enabled) return <StatusBadge status="paused" />
  return <StatusBadge status={node.status === 'offline' && node.agent_state === 'unregistered' ? 'unregistered' : node.status} />
}

function BillingBar({ node }: { node: Node }) {
  const b = node.billing
  if (b.state === 'unconfigured' || b.quota_bytes === '0') {
    return <span className="text-xs text-muted-foreground">未设月配额</span>
  }
  if (b.completeness === 'unavailable') return <div className="space-y-1"><span className="text-xs text-muted-foreground">用量未知 · 本周期暂无记录</span>{b.auto_drained && <span className="protocol-tag text-destructive border-destructive/30 ml-1">已自动熔断</span>}</div>
  const partial = b.completeness === 'partial'
  const barWidth = Math.min(100, Math.max(0, b.used_percent))
  const tone = b.state === 'exceeded' ? 'var(--destructive)' : b.state === 'warning' ? 'var(--warning)' : 'var(--primary)'
  const tzNote = b.cycle_timezone && b.cycle_timezone !== 'Asia/Singapore' ? ` · ${b.cycle_timezone}` : ''
  return <div className="w-40">
    <div className="flex items-center justify-between gap-1 text-[11.5px] leading-4 tabular-nums whitespace-nowrap">
      <span>{partial && '≥'}{formatBytes(b.used_bytes)} / {formatBytes(b.quota_bytes)}</span>
      <strong className={b.state === 'exceeded' ? 'text-destructive' : b.state === 'warning' ? 'text-warning' : ''}>{b.used_percent.toFixed(0)}%</strong>
    </div>
    <Progress className="!my-1.5 !leading-none" percent={barWidth} size={['100%', 5]} showInfo={false} strokeColor={tone} railColor="var(--track-bg)" aria-label="账期流量使用比例" />
    <div className="flex flex-wrap items-center gap-1 text-[11px] leading-4 text-muted-foreground">
      <span>{b.reset_day}日重置 · {accountingModeNames[b.accounting_mode]}{tzNote}</span>
      {b.source === 'host_interface' && <span className="protocol-tag">网卡</span>}
      {b.auto_drained && <span className="protocol-tag text-destructive border-destructive/30">已熔断</span>}
    </div>
    {(BigInt(b.boundary_upload_bytes ?? '0') > 0n || BigInt(b.boundary_download_bytes ?? '0') > 0n) && <p className="text-xs text-muted-foreground">跨账期归属待定，上传最多 {formatBytes(b.boundary_upload_bytes ?? '0')}，下载最多 {formatBytes(b.boundary_download_bytes ?? '0')}。配额提醒按已确认用量计算。</p>}
  </div>
}

export function NodesPage() {
  const { m } = useI18n()
  const search = useSearch({ strict: false })
  const navigate = useNavigate()
  const listSearch = useMemo(() => nodeListSearch(search), [search])
  const { filters, update } = useFilters()
  const compact = useCompactContainer()
  const [batchConfigOpen, setBatchConfigOpen] = useState(false)
  const viewMode: 'directory' | 'matrix' | 'routing' =
    search.nodes_view === 'matrix' ? 'matrix' : search.nodes_view === 'routing' ? 'routing' : 'directory'
  const setViewMode = (next: 'directory' | 'matrix' | 'routing') => {
    void navigate({
      to: '/nodes',
      search: { ...listSearch, nodes_view: next === 'directory' ? undefined : next },
      resetScroll: false,
    })
  }
  const query = useQuery({ queryKey: ['nodes', filters], queryFn: ({ signal }) => api.nodes(filters, signal), placeholderData: keepPreviousData, refetchInterval: 5_000 })
  const nodes = query.data?.items ?? []
  const regionOptions = Array.from(new Map(nodes.map(n => [n.region, { value: n.region, label: n.location || n.region }])).values())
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
    <PageHeader title={m.nodes.title} description={m.nodes.description} action={<div className="flex flex-wrap items-center gap-2">
      <Segmented
        size="middle"
        aria-label="切换视图"
        value={viewMode}
        onChange={v => setViewMode(v as 'directory' | 'matrix' | 'routing')}
        options={[
          { label: <span className="inline-flex items-center gap-1.5"><List size={14} />{m.nodes.viewDirectory}</span>, value: 'directory' },
          { label: <span className="inline-flex items-center gap-1.5"><LayoutGrid size={14} />{m.nodes.viewMatrix}</span>, value: 'matrix' },
          { label: <span className="inline-flex items-center gap-1.5"><Route size={14} />{m.nodes.viewRouting}</span>, value: 'routing' },
        ]}
      />
      {nodes.length > 0 && <Button variant="outline" onClick={() => setBatchConfigOpen(true)}><Layers size={15} />{m.nodes.batchConfig}</Button>}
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
    ) : <>
    {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <section className="panel node-directory overflow-hidden" aria-label={m.nodes.viewDirectory}>
      <FilterBar placeholder={m.nodes.searchPlaceholder} filters={filters} onChange={update} statuses={[['online', m.status.online], ['degraded', m.status.degraded], ['offline', m.overview.offline]]} regions={regionOptions.length ? regionOptions : true} sort={true} />
      <NodeBatch nodes={nodes} scope={JSON.stringify(filters)} returnSearch={listSearch}>
        {query.isPending || (!query.data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
          {!compact ? (
            <div className="desktop-table"><DataTable data={nodes} columns={columns} rowId={n => n.id} /></div>
          ) : (
            <div className="mobile-cards">
              {nodes.length > 0 && (
                <div className="flex items-center gap-2 border-b border-[var(--soft-border)] px-4 py-2.5 text-xs text-muted-foreground">
                  <NodeSelectAllBox />
                  <span>{m.nodes.selectAllPage}</span>
                </div>
              )}
              {nodes.map(n => <article className="mobile-record space-y-3 !p-4" key={n.id}>
                <div className="flex items-center gap-3">
                  <NodeSelectBox node={n} /><div className="min-w-0 flex-1"><NodeLink node={n} search={listSearch} /></div>
                  <NodeQuickDrawerButton node={n} listSearch={listSearch} />
                  <NodeStatusBadge node={n} />
                </div>
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">{n.failover_isolated && <Tag color="warning" className="!m-0">已隔离</Tag>}<NodeLatencySummaryBadge probe={n.endpoint_probe} /></div>
                <dl className="grid grid-cols-2 gap-3 border-t pt-3">
                  <div><dt className="mb-1 text-xs text-muted-foreground">实时速率</dt><dd><LiveRateSummary node={n} /></dd></div>
                  <div><dt className="mb-1 text-xs text-muted-foreground">授权用户</dt><dd className="text-sm tabular-nums">{n.users_count} 位</dd></div>
                </dl>
                <div className="space-y-2">
                  <div className="text-xs text-muted-foreground">月度配额</div><BillingBar node={n} />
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
  const nodeQuery = useQuery({ queryKey: ['node', nodeId], queryFn: ({ signal }) => api.node(nodeId, signal), refetchInterval: 5_000 })
  const ledgerQuery = useQuery({ queryKey: ['node-ledger', nodeId], queryFn: ({ signal }) => api.nodeLedger(nodeId, signal), enabled: !!nodeQuery.data, refetchInterval: view === 'status' ? 10_000 : false })
  const clearFailover = useMutation({
    mutationFn: () => api.clearNodeFailover(nodeId, crypto.randomUUID()),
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

  return <div className="node-workspace">
    {back}
    <div className="workspace-identity">
      <PageHeader title={n.name} description={`${n.id} · ${n.location}`} action={<div className="flex flex-wrap items-center gap-2">
      <NodeStatusBadge node={n} />
      {n.failover_isolated && <Tag color="warning" className="!m-0">已摘除订阅</Tag>}
      <Link to="/usage" search={{ node: nodeId, traffic_view: 'ledger' }} className="workspace-link">查看节点流量 <ArrowUpRight size={15} /></Link>
      </div>} />
    </div>
    {n.failover_isolated && (
      <Alert
        type="warning"
        role="status"
        showIcon
        className="mb-4"
        title="该节点已被故障隔离，当前已从用户订阅暂摘（原凭据保留）"
        description={n.failover_reason || '节点连续巡检不可达或管理通道超时失联；恢复后将自动放回订阅，也可手动立即恢复。'}
        action={
          <AntButton size="small" icon={<RotateCcw size={13} />} loading={clearFailover.isPending} onClick={() => clearFailover.mutate()}>
            立即放回订阅
          </AntButton>
        }
      />
    )}
    {nodeQuery.error && <StaleErrorBanner error={nodeQuery.error} onRetry={() => { void nodeQuery.refetch() }} />}
    <div className="mb-4"><WorkspaceTabs label="节点工作区" options={nodeViews} value={view} onChange={select} /></div>
    <LedgerRecovery node={n} ledger={ledgerQuery.data} readError={ledgerQuery.error} showDetails={view === 'status'} onViewStatus={() => { void select('status') }} />
    {visited.has('status') && <div hidden={view !== 'status'}>
      <NodeRuntime node={n} ledger={ledgerQuery.data} ledgerError={ledgerQuery.error} retryLedger={() => { void ledgerQuery.refetch() }} active={view === 'status'} onConfigure={() => { void select('config') }} />
    </div>}
    {visited.has('config') && <div hidden={view !== 'config'}>
      <div className="grid min-w-0 gap-4">
        <NodeManagementPanel nodeId={nodeId} node={n} />
        <NodeProtocols node={n} />
        <NodeConfigSections nodeId={nodeId} />
      </div>
    </div>}
    {view === 'tasks' && <NodeTasks nodeId={nodeId} />}
  </div>
}

type LedgerStatus = Schema['NodeLedgerStatus']

function HealthCard({ title, icon: Icon, children }: { title: string; icon: LucideIcon; children: ReactNode }) {
  return <section className="panel min-w-0 p-5 flex flex-col justify-between gap-2.5">
    <h2 className="flex items-center gap-2 text-sm font-medium text-muted-foreground"><Icon size={16} className="shrink-0 text-primary" aria-hidden />{title}</h2>
    <div className="space-y-2">{children}</div>
  </section>
}

const syncStates: Record<Node['config_sync_state'], string> = {
  synced: '已同步', pending_restart: '有外部修改，待生效', pending_sync: '正在同步外部修改', unknown: '等待首次同步', conflict: '同步冲突',
}
const subAddressModes: Record<NonNullable<Node['subscription_address_mode']>, string> = {
  dual_stack: '双栈主域名', split_v4_v6: 'IPv4 / IPv6 拆条', ipv4_only: '仅 IPv4', ipv6_only: '仅 IPv6',
}

function NodeRuntime({ node: n, ledger, ledgerError, retryLedger, active, onConfigure }: {
  node: Node; ledger?: LedgerStatus; ledgerError: Error | null; retryLedger: () => void; active: boolean; onConfigure: () => void
}) {
  const client = useQueryClient()
  const probe = useMutation({
    mutationFn: () => api.probeNodeEndpoints(n.id, crypto.randomUUID()),
    onSuccess: async res => {
      const reachable = res.entries.filter(e => e.status === 'ok' && e.reachable).length
      const tcpTotal = res.entries.filter(e => e.status !== 'udp_skipped').length
      if (tcpTotal > 0) toast.success(`入口延迟巡检完成：${reachable}/${tcpTotal} 个 TCP 入口可达`)
      else if (res.entries.length > 0) toast.info(`当前仅有 ${res.entries.length} 个 UDP 入口（跳过 TCP 测速）`)
      else toast.warning('未发现可测速的代理入口，请先同步协议配置并核对节点公网地址')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node', n.id] }),
        client.invalidateQueries({ queryKey: ['node-probe-history', n.id] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
      ])
    },
    onError: error => {
      toast.error(error.message)
    },
  })
  const b = n.billing
  return <div className="grid min-w-0 gap-5">
    <div className="grid items-stretch gap-4 sm:grid-cols-3">
      <HealthCard title="节点连接" icon={Radio}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5">
            <strong className="text-sm">{controlState(n)}</strong>
            <NodeLatencySummaryBadge probe={n.endpoint_probe} />
          </div>
          <AntButton size="small" loading={probe.isPending} onClick={() => probe.mutate()}>
            测延迟
          </AntButton>
        </div>
        <p className="mt-1 text-xs text-muted-foreground">最近心跳：{n.agent_last_seen ? formatTime(n.agent_last_seen, true) : '尚无回执'}</p>
      </HealthCard>
      <HealthCard title="实时吞吐" icon={Activity}>
        <LiveRateSummary node={n} />
        <div className="mt-1"><DataFreshness quality={n.quality} compact /></div>
      </HealthCard>
      <HealthCard title="入口与授权" icon={Users}>
        <p className="mb-1 text-sm tabular-nums"><strong>{n.users_count}</strong> 位授权用户</p>
        <ProtocolSummary node={n} />
      </HealthCard>
    </div>
    <NodeProbeChart nodeId={n.id} active={active} />
    <div className="grid min-w-0 items-stretch gap-5 min-[1180px]:grid-cols-2">
      <section id="node-sync" className="panel min-w-0 p-5 sm:p-6 space-y-3 scroll-mt-20" aria-label="节点资料">
        <h2>节点资料</h2>
        <dl>
          <KeyValue label="节点 ID"><code className="wrap-anywhere">{n.id}</code></KeyValue>
          <KeyValue label="管理 IP"><span className="inline-flex flex-wrap items-center gap-1.5"><code className="wrap-anywhere">{n.management_address}</code><IPGeoBadge ip={n.management_address} geo={n.management_geo} label="管理 IP" /></span></KeyValue>
          <KeyValue label="公网主域名"><code className="wrap-anywhere">{n.public_host || '—'}</code></KeyValue>
          {n.public_ipv4 && <KeyValue label="IPv4 接入地址"><span className="inline-flex flex-wrap items-center gap-1.5"><code className="wrap-anywhere">{n.public_ipv4}</code><IPGeoBadge ip={n.public_ipv4} geo={n.public_ipv4_geo} label="IPv4" /></span></KeyValue>}
          {n.public_ipv6 && <KeyValue label="IPv6 接入地址"><span className="inline-flex flex-wrap items-center gap-1.5"><code className="wrap-anywhere">{n.public_ipv6}</code><IPGeoBadge ip={n.public_ipv6} geo={n.public_ipv6_geo} label="IPv6" /></span></KeyValue>}
          <KeyValue label="订阅地址模式">{subAddressModes[n.subscription_address_mode ?? 'dual_stack']}</KeyValue>
          <KeyValue label="内核版本">sing-box {n.version}</KeyValue>
          {n.agent_version && <KeyValue label="Agent 版本">{n.agent_version}</KeyValue>}
          <KeyValue label="目标版本">v{n.revision}</KeyValue>
          <KeyValue label="配置同步">{syncStates[n.config_sync_state] ?? '等待首次同步'}</KeyValue>
          {n.config_sync_error && <KeyValue label="同步错误"><code className="wrap-anywhere">{n.config_sync_error}</code></KeyValue>}
          <KeyValue label="最近统计采样">{formatTime(n.quality.sampled_at, true) || '—'}</KeyValue>
          {n.live_sampled_at && <KeyValue label="实时采样时间">{formatTime(n.live_sampled_at, true)}</KeyValue>}
          {n.live_received_at && <KeyValue label="主控接收时间">{formatTime(n.live_received_at, true)}</KeyValue>}
        </dl>
      </section>
      <NodeBilling node={n} active={active} onConfigure={onConfigure} />
    </div>
    <NodeDiagnosticsPanel nodeId={n.id} active={active} />
    <NodeInterfaceTraffic nodeId={n.id} cycleTimezone={b.cycle_timezone} active={active} />
    <NodeTlsPanel node={n} ledger={ledger} ledgerError={ledgerError} retryLedger={retryLedger} onConfigure={onConfigure} />
  </div>
}

function NodeBilling({ node, active, onConfigure }: { node: Node; active: boolean; onConfigure: () => void }) {
  const b = node.billing
  const [historyOpen, setHistoryOpen] = useState(false)
  const history = useQuery({
    queryKey: ['node-billing-history', node.id], queryFn: ({ signal }) => api.nodeBillingHistory(node.id, 6, signal), enabled: active && historyOpen,
  })
  return <section className="panel min-w-0 p-5 sm:p-6 space-y-3" aria-label="节点流量账单">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2>{b.source === 'host_interface' ? '宿主机网卡月用量' : '代理入口月用量'}</h2>
      <AntButton type="link" className="!px-0" onClick={onConfigure}>调整配额</AntButton>
    </div>
    {b.state === 'unconfigured' || b.quota_bytes === '0' ? (
      <p className="text-sm text-muted-foreground">尚未设置月流量配额。可在配置页的「编辑信息」设置上限、数据源与自动熔断策略。</p>
    ) : (
      <div className="space-y-2">
        <BillingBar node={node} />
        <p className="text-xs text-muted-foreground tabular-nums">本周期：{b.cycle_from} 至 {b.cycle_to}（{b.cycle_timezone}）</p>
        {b.completeness !== 'unavailable' && <p className="text-xs text-muted-foreground tabular-nums">
          {b.completeness === 'partial' && '已观测 · '}{b.source === 'host_interface' ? '接收 RX' : '上传'} {formatBytes(b.upload_bytes)} / {b.source === 'host_interface' ? '发送 TX' : '下载'} {formatBytes(b.download_bytes)}
        </p>}
        {b.auto_drain_percent >= 50 && <p className="text-xs text-muted-foreground">自动熔断阈值 {b.auto_drain_percent}%</p>}
      </div>
    )}
    {((b.monthly_cost ?? 0) > 0 || b.renew_at) && (
      <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/20 px-3 py-2 text-xs">
        {(b.monthly_cost ?? 0) > 0 && (
          <Tag color="blue" className="!m-0 tabular-nums">
            费用 {(b.monthly_cost ?? 0).toFixed(2)} {b.currency || 'USD'} / {b.billing_cycle === 'annual' ? '年' : b.billing_cycle === 'semiannual' ? '半年' : b.billing_cycle === 'quarterly' ? '季' : '月'}
            {(b.monthly_equivalent_cost ?? 0) > 0 && b.billing_cycle && b.billing_cycle !== 'monthly' ? `（折合 ${(b.monthly_equivalent_cost ?? 0).toFixed(2)}/月）` : ''}
          </Tag>
        )}
        {b.renew_at && (
          <Tag color={typeof b.days_until_renew === 'number' && b.days_until_renew <= 7 && !b.auto_renew ? 'error' : 'default'} className="!m-0 tabular-nums">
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
