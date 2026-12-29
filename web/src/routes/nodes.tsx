import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useRouterState, useSearch } from '@tanstack/react-router'
import { Segmented } from 'antd'
import { ArrowLeft, ArrowUpRight, Layers, Plus, Server } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { NodeBatch, NodeSelectBox } from '@/components/business/node-batch'
import { useCompactContainer } from '@/hooks/use-mobile'
import { NodeLatencySummaryBadge } from '@/components/business/latency-badge'
import { NodeQuickDrawer, NodeQuickDrawerButton } from '@/components/business/node-quick-drawer'
import { api } from '@/api/client'
import { DataState, FilterBar, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { DataFreshness } from '@/components/business/status'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { controlState, nodeListSearch } from '@/lib/node-view'
import type { Node } from '@/api/types'
import { NodeLink, ProtocolSummary, LiveRateSummary, NodeStatusSummary, NodeStatusBadge, BillingBar } from '@/components/business/node-summary'
import { GroupManagerButton } from '@/components/business/group-manager'
import { NodeRuntime, LedgerRecovery } from '@/components/business/node-runtime'

const NodeBatchConfigModal = lazy(() => import('@/components/business/node-batch-config-modal').then(m => ({ default: m.NodeBatchConfigModal })))
const NodeFleetMatrix = lazy(() => import('@/components/business/node-fleet-matrix').then(m => ({ default: m.NodeFleetMatrix })))
const NodeManagementPanel = lazy(() => import('@/components/business/node-management').then(m => ({ default: m.NodeManagementPanel })))
const NodeTasks = lazy(() => import('@/components/business/node-tasks').then(m => ({ default: m.NodeTasks })))
const NodeProtocols = lazy(() => import('@/components/business/node-protocols').then(m => ({ default: m.NodeProtocols })))
const NodeConfigSections = lazy(() => import('@/components/business/node-config').then(m => ({ default: m.NodeConfigSections })))

export function NodesPage() {
  const search = useSearch({ strict: false })
  const navigate = useNavigate()
  const listSearch = useMemo(() => nodeListSearch(search), [search])
  const { filters, update } = useFilters()
  const compact = useCompactContainer()
  const [batchConfigOpen, setBatchConfigOpen] = useState(false)
  const [previewNodeId, setPreviewNodeId] = useState<string | null>(null)
  const viewMode: 'directory' | 'matrix' = search.node_list_mode === 'matrix' ? 'matrix' : 'directory'
  const setViewMode = (next: 'directory' | 'matrix') => {
    void navigate({
      to: '/nodes',
      search: old => ({ ...old, node_list_mode: next === 'matrix' ? 'matrix' : undefined }),
      resetScroll: false,
    })
  }
  const query = useQuery({
    queryKey: ['nodes', filters],
    queryFn: ({ signal }) => api.nodes(filters, signal),
    placeholderData: keepPreviousData,
    enabled: viewMode === 'directory',
    refetchInterval: viewMode === 'directory' ? 5_000 : false,
  })
  const nodes = useMemo(() => query.data?.items ?? [], [query.data?.items])
  const previewNode = useMemo(() => previewNodeId ? nodes.find(n => n.id === previewNodeId) ?? null : null, [nodes, previewNodeId])
  const regionOptions = useMemo(
    () => Array.from(new Map(nodes.map(n => [n.region, { value: n.region, label: n.location || n.region }])).values()),
    [nodes],
  )
  const columns = useMemo<DisplayColumn<Node>[]>(() => [
    { id: 'select', label: '选择', render: n => <NodeSelectBox node={n} /> },
    { id: 'name', label: '节点', defaultSortDir: 'asc', sortValue: n => n.name, render: n => <NodeLink node={n} search={listSearch} /> },
    { id: 'status', label: '运行状态', defaultSortDir: 'asc', sortValue: n => n.enabled ? n.status : 'paused', render: n => <NodeStatusSummary node={n} /> },
    { id: 'live', label: '实时速率', sortValue: n => n.live_fresh && n.live_rate_valid !== false ? n.download_bps + n.upload_bps : -1, render: n => <LiveRateSummary node={n} /> },
    { id: 'billing', label: '月度配额', sortValue: n => n.billing.quota_bytes === '0' ? -1 : n.billing.used_percent, render: n => <BillingBar node={n} /> },
    { id: 'protocol', label: '协议入口', sortValue: n => n.inbounds.filter(i => i.active).length, render: n => <ProtocolSummary node={n} /> },
    { id: 'users', label: '授权用户', sortValue: n => n.users_count, render: n => <span className="tabular-nums">{n.users_count} 位</span> },
    { id: 'preview', label: '快捷', render: n => <NodeQuickDrawerButton node={n} listSearch={listSearch} onOpen={target => setPreviewNodeId(target.id)} /> },
  ], [listSearch])
  return <div className="node-workspace">
    <PageHeader title="节点与协议" description="查看连接状态与配额，进入单个节点管理协议和任务。" action={<div className="flex flex-wrap items-center gap-2">
      <Segmented
        aria-label="节点视图模式"
        value={viewMode}
        onChange={v => setViewMode(v as 'directory' | 'matrix')}
        options={[
          { label: '节点目录', value: 'directory' },
          { label: '舰队健康矩阵', value: 'matrix' },
        ]}
      />
      {nodes.length > 0 && <Button variant="outline" onClick={() => setBatchConfigOpen(true)}><Layers size={15} />批量配置下发</Button>}
      <GroupManagerButton nodes={nodes} />
      <Link className="workspace-link bg-primary text-primary-foreground hover:bg-primary/90" to="/nodes/new" search={listSearch}><Plus size={16} />添加节点</Link>
    </div>} />
    {batchConfigOpen && (
      <Suspense fallback={null}>
        <NodeBatchConfigModal
          nodes={nodes}
          open={batchConfigOpen}
          onClose={() => setBatchConfigOpen(false)}
        />
      </Suspense>
    )}
    {viewMode === 'matrix' ? (
      <Suspense fallback={<DataState loading />}><NodeFleetMatrix listSearch={listSearch} /></Suspense>
    ) : <>
    {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <section className="panel node-directory overflow-hidden" aria-label="节点目录">
      <header className="directory-head">
        <h2><Server size={17} />节点目录</h2>
        {query.data && !query.error && <span className="directory-count">匹配 <strong>{query.data.total}</strong> 台</span>}
      </header>
      <FilterBar placeholder="搜索节点名称或编号…" filters={filters} onChange={update} statuses={[['online', '在线'], ['degraded', '需关注'], ['offline', '失联或待登记']]} regions={regionOptions.length ? regionOptions : true} sort={true} />
      <NodeBatch nodes={nodes} scope={JSON.stringify(filters)} returnSearch={listSearch}>
        {query.isPending || (!query.data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} variant="table" /> : <>
          {!compact ? (
            <div className="desktop-table"><DataTable data={nodes} columns={columns} rowId={n => n.id} selectedRowId={previewNodeId} onRowClick={n => setPreviewNodeId(n.id)} /></div>
          ) : (
            <div className="mobile-cards">
              {nodes.map(n => <article className="mobile-record space-y-3 !p-4" key={n.id}>
                <div className="flex items-center gap-3">
                  <NodeSelectBox node={n} /><div className="min-w-0 flex-1"><NodeLink node={n} search={listSearch} /></div>
                  <NodeQuickDrawerButton node={n} listSearch={listSearch} onOpen={target => setPreviewNodeId(target.id)} />
                  <NodeStatusBadge node={n} />
                </div>
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground"><span>{controlState(n)}</span><NodeLatencySummaryBadge probe={n.endpoint_probe} /><DataFreshness quality={n.quality} compact /></div>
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
    <NodeQuickDrawer node={previewNode} listSearch={listSearch} open={!!previewNode} onClose={() => setPreviewNodeId(null)} />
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

  const nodeQuery = useQuery({ queryKey: ['node', nodeId], queryFn: ({ signal }) => api.node(nodeId, signal), refetchInterval: 5_000 })
  const ledgerQuery = useQuery({ queryKey: ['node-ledger', nodeId], queryFn: ({ signal }) => api.nodeLedger(nodeId, signal), refetchInterval: view === 'status' ? 10_000 : false })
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
      <Link to="/usage" search={{ node: nodeId, traffic_view: 'ledger' }} className="workspace-link">查看节点流量 <ArrowUpRight size={15} /></Link>
      </div>} />
    </div>
    {nodeQuery.error && <StaleErrorBanner error={nodeQuery.error} onRetry={() => { void nodeQuery.refetch() }} />}
    <div className="mb-4"><WorkspaceTabs label="节点工作区" options={nodeViews} value={view} onChange={select} /></div>
    <LedgerRecovery node={n} ledger={ledgerQuery.data} readError={ledgerQuery.error} showDetails={view === 'status'} onViewStatus={() => { void select('status') }} />
    {visited.has('status') && <div hidden={view !== 'status'}>
      <Suspense fallback={<DataState loading />}>
        <NodeRuntime node={n} ledger={ledgerQuery.data} ledgerError={ledgerQuery.error} retryLedger={() => { void ledgerQuery.refetch() }} active={view === 'status'} onConfigure={() => { void select('config') }} />
      </Suspense>
    </div>}
    {visited.has('config') && <div hidden={view !== 'config'}>
      <Suspense fallback={<DataState loading />}>
        <div className="grid min-w-0 gap-4">
          <NodeManagementPanel nodeId={nodeId} node={n} />
          <NodeProtocols node={n} />
          <NodeConfigSections nodeId={nodeId} />
        </div>
      </Suspense>
    </div>}
    {view === 'tasks' && <Suspense fallback={<DataState loading />}><NodeTasks nodeId={nodeId} /></Suspense>}
  </div>
}
