import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useRouterState, useSearch } from '@tanstack/react-router'
import { Alert, Button as AntButton, Collapse, Progress, Segmented, Tag } from 'antd'
import { Activity, AlertTriangle, ArrowLeft, ArrowUpRight, Layers, Plus, Radio, RefreshCw, Server, ShieldAlert, Trash2, Users, type LucideIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NodeBatch, NodeSelectBox } from '@/components/business/node-batch'
import { NodeBatchConfigModal } from '@/components/business/node-batch-config-modal'
import { useCompactContainer } from '@/hooks/use-mobile'
import { NodeLatencySummaryBadge } from '@/components/business/latency-badge'
import { NodeFleetMatrix } from '@/components/business/node-fleet-matrix'
import { NodeManagementPanel } from '@/components/business/node-management'
import { NodeInterfaceTraffic } from '@/components/business/node-interface'
import { NodeProbeChart } from '@/components/business/node-probe-chart'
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
import { fetchAllNodes } from '@/lib/grants'
import { nodeListSearch } from '@/lib/node-view'
import { toast } from '@/lib/toast'
import type { Filters, Node, Schema } from '@/api/types'

function NodeLink({ node, search }: { node: Node; search: Filters }) {
  return <Link to="/nodes/$nodeId" params={{ nodeId: node.id }} search={search} className="entity-link">
    <div className="entity-icon"><Server size={17} aria-hidden /></div>
    <div className="min-w-0">
      <strong className="wrap-anywhere">{node.name}</strong>
      <small><code>{node.id}</code> <span>· {node.location}</span></small>
    </div>
  </Link>
}

function ProtocolSummary({ node }: { node: Node }) {
  const current = node.inbounds.filter(i => i.active)
  return node.quality.sampled_at ? <div className="space-y-1">
    <div className="flex flex-wrap gap-1">{[...new Set(current.map(i => i.protocol))].map(p => <Tag key={p} className="!m-0">{p.toUpperCase()}</Tag>)}</div>
    <p className="text-xs text-muted-foreground">{current.length} 个入口 · {node.outbounds.filter(o => o.active).length} 个出站</p>
  </div> : <span className="text-xs text-muted-foreground">等待容器快照同步</span>
}

function LiveRateSummary({ node }: { node: Node }) {
  if (!node.live_fresh) return <span className="text-xs text-muted-foreground">暂无实时采样</span>
  return <div className="space-y-0.5 tabular-nums text-xs">
    {node.live_rate_valid === false ? <div>等待下一次速率采样</div> : <div className="flex flex-wrap gap-x-2">
      <span className="whitespace-nowrap">↓ <strong>{formatRate(node.download_bps)}</strong></span>
      <span className="whitespace-nowrap">↑ {formatRate(node.upload_bps)}</span>
    </div>}
    <div className="text-muted-foreground">{node.active_connections} 活跃连接</div>
  </div>
}

function NodeStatusSummary({ node }: { node: Node }) {
  return <div className="space-y-1.5">
    <div className="flex flex-wrap items-center gap-1.5">
      <NodeStatusBadge node={node} />
      <NodeLatencySummaryBadge probe={node.endpoint_probe} />
    </div>
    <p className="text-xs text-muted-foreground">{controlState(node)}</p>
    <DataFreshness quality={node.quality} compact />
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
  return <div className="min-w-36">
    <div className="flex items-center justify-between gap-2 text-xs tabular-nums">
      <span>{partial && '至少 '}{formatBytes(b.used_bytes)} / {formatBytes(b.quota_bytes)}</span>
      <strong className={b.state === 'exceeded' ? 'text-destructive' : b.state === 'warning' ? 'text-warning' : ''}>{partial && '≥ '}{b.used_percent.toFixed(1)}%</strong>
    </div>
    <Progress percent={barWidth} size={['100%', 5]} showInfo={false} strokeColor={tone} railColor="var(--muted)" aria-label="账期流量使用比例" />
    <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
      <span>{partial && '记录不完整 · '}每月 {b.reset_day} 日重置 · {accountingModeNames[b.accounting_mode]}{tzNote}</span>
      {b.source === 'host_interface' && <span className="protocol-tag">网卡口径</span>}
      {b.auto_drained && <span className="protocol-tag text-destructive border-destructive/30">已自动熔断</span>}
    </div>
    {(BigInt(b.boundary_upload_bytes ?? '0') > 0n || BigInt(b.boundary_download_bytes ?? '0') > 0n) && <p className="text-xs text-muted-foreground">跨账期归属待定，上传最多 {formatBytes(b.boundary_upload_bytes ?? '0')}，下载最多 {formatBytes(b.boundary_download_bytes ?? '0')}。配额提醒按已确认用量计算。</p>}
  </div>
}

function GroupManagerButton({ nodes }: { nodes: Node[] }) {
  const client = useQueryClient()
  const [open, setOpen] = useState(false)
  const [groupId, setGroupId] = useState('')
  const [groupName, setGroupName] = useState('')
  const [selectedNodes, setSelectedNodes] = useState<string[]>([])
  const [nodeSearch, setNodeSearch] = useState('')
  const [isNew, setIsNew] = useState(true)
  const [saveKey, setSaveKey] = useState(() => crypto.randomUUID())
  const [notice, setNotice] = useState('')
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open })
  const allNodesQuery = useQuery({
    queryKey: ['nodes', 'all-for-groups'],
    queryFn: ({ signal }) => fetchAllNodes(signal),
    enabled: open,
    staleTime: 15_000,
  })
  const nodePool = allNodesQuery.data?.length ? allNodesQuery.data : nodes
  const filteredPool = nodeSearch.trim()
    ? nodePool.filter(n => `${n.name} ${n.id} ${n.location}`.toLowerCase().includes(nodeSearch.trim().toLowerCase()))
    : nodePool

  const invalidate = async () => {
    await Promise.all(['groups', 'nodes', 'users', 'operations', 'overview'].map(k => client.invalidateQueries({ queryKey: [k] })))
  }
  const saveGroup = useMutation({
    mutationFn: () => api.saveGroup({ id: groupId.trim(), name: groupName.trim(), node_ids: selectedNodes }, saveKey),
    onSuccess: async res => {
      setIsNew(false)
      const msg = `分组「${res.name}」已保存，自动同步 ${res.reconciled_users} 位关联用户授权。`
      setNotice(msg)
      toast.success(msg)
      await invalidate()
    },
  })
  const removeGroup = useMutation({
    mutationFn: (id: string) => api.deleteGroup(id),
    onSuccess: async () => {
      setNotice('空闲分组已删除。')
      toast.success('空闲分组已删除')
      setIsNew(true)
      setGroupId('')
      setGroupName('')
      setSelectedNodes([])
      await invalidate()
    },
  })

  return <>
    <Button variant="outline" onClick={() => { setOpen(true); setNotice(''); saveGroup.reset(); removeGroup.reset(); setSaveKey(crypto.randomUUID()) }}><Layers size={15} />分组编排</Button>
    <Dialog open={open} onOpenChange={v => { if (!saveGroup.isPending && !removeGroup.isPending) setOpen(v) }}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader><DialogTitle>多节点组编排与自动同步</DialogTitle><DialogDescription>调整各节点组的节点成员。分组节点增减后将自动为授权用户补发或撤销凭据，并刷新公开订阅。</DialogDescription></DialogHeader>
        {groupsQuery.isPending || groupsQuery.error ? <DataState loading={groupsQuery.isPending} error={groupsQuery.error} retry={() => groupsQuery.refetch()} /> : <div className="grid gap-5 md:grid-cols-5">
          <div className="md:col-span-2 space-y-2 border-r pr-4">
            <div className="flex items-center justify-between mb-2">
              <strong className="text-sm">现有分组</strong>
              <Button type="button" size="sm" variant="outline" onClick={() => { setIsNew(true); setGroupId(''); setGroupName(''); setSelectedNodes([]); setNotice(''); saveGroup.reset(); removeGroup.reset(); setSaveKey(crypto.randomUUID()) }}><Plus size={13} />新建</Button>
            </div>
            <div className="space-y-1.5 max-h-72 overflow-y-auto">
              {groupsQuery.data.map(g => <button key={g.id} type="button" className={`w-full text-left rounded-lg border px-3 py-2 text-sm transition-colors ${!isNew && groupId === g.id ? 'border-primary bg-primary/5' : 'hover:bg-muted/50'}`} onClick={() => { setIsNew(false); setGroupId(g.id); setGroupName(g.name); setSelectedNodes(g.node_ids); setNotice(''); saveGroup.reset(); removeGroup.reset(); setSaveKey(crypto.randomUUID()) }}>
                <div className="font-medium">{g.name}</div>
                <div className="text-xs text-muted-foreground">{g.id} · {g.node_ids.length} 个节点</div>
              </button>)}
            </div>
          </div>
          <form className="md:col-span-3 space-y-4" onSubmit={e => { e.preventDefault(); saveGroup.mutate() }}>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="field"><Label htmlFor="grp-id">分组 ID</Label><Input id="grp-id" readOnly={!isNew} value={groupId} placeholder="例如：grp_vip" onChange={e => { setGroupId(e.target.value); setSaveKey(crypto.randomUUID()) }} required /></div>
              <div className="field"><Label htmlFor="grp-name">分组名称</Label><Input id="grp-name" value={groupName} placeholder="例如：VIP 专线" onChange={e => { setGroupName(e.target.value); setSaveKey(crypto.randomUUID()) }} required /></div>
            </div>
            <div>
              <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
                <Label>包含节点（已选 {selectedNodes.length} 个）</Label>
                <div className="flex items-center gap-1.5">
                  <Button type="button" size="sm" variant="ghost" disabled={!filteredPool.length} onClick={() => { setSelectedNodes(prev => [...new Set([...prev, ...filteredPool.map(n => n.id)])]); setSaveKey(crypto.randomUUID()) }}>全选匹配</Button>
                  <Button type="button" size="sm" variant="ghost" disabled={!selectedNodes.length} onClick={() => { setSelectedNodes([]); setSaveKey(crypto.randomUUID()) }}>清空</Button>
                </div>
              </div>
              <Input className="mb-2 h-8 text-xs" placeholder="搜索节点名称、ID 或地区…" value={nodeSearch} onChange={e => setNodeSearch(e.target.value)} />
              <div className="grid gap-2 sm:grid-cols-2 max-h-48 overflow-y-auto rounded-lg border p-3">
                {filteredPool.map(n => <label key={n.id} className="flex items-center gap-2 text-sm cursor-pointer">
                  <Checkbox checked={selectedNodes.includes(n.id)} onCheckedChange={checked => { setSelectedNodes(prev => checked === true ? [...prev, n.id] : prev.filter(x => x !== n.id)); setSaveKey(crypto.randomUUID()) }} />
                  <span className="truncate">{n.name} <small className="text-muted-foreground">({n.id})</small></span>
                </label>)}
                {!filteredPool.length && <p className="text-xs text-muted-foreground col-span-2">无匹配节点。</p>}
              </div>
            </div>
            {notice && <p role="status" className="text-xs text-primary">{notice}</p>}
            {(saveGroup.error || removeGroup.error) && <p role="alert" className="field-error">{(saveGroup.error ?? removeGroup.error)?.message}</p>}
            <DialogFooter className="gap-2">
              {!isNew && groupId && <Button type="button" variant="outline" className="text-destructive mr-auto" disabled={removeGroup.isPending || saveGroup.isPending} onClick={() => removeGroup.mutate(groupId)}><Trash2 size={14} />删除分组</Button>}
              <Button type="button" variant="outline" onClick={() => setOpen(false)}>关闭</Button>
              <Button type="submit" disabled={saveGroup.isPending || !groupId.trim() || !groupName.trim()}>{saveGroup.isPending ? '保存并同步…' : '保存分组并同步'}</Button>
            </DialogFooter>
          </form>
        </div>}
      </DialogContent>
    </Dialog>
  </>
}

export function NodesPage() {
  const search = useSearch({ strict: false })
  const listSearch = useMemo(() => nodeListSearch(search), [search])
  const { filters, update } = useFilters()
  const compact = useCompactContainer()
  const [batchConfigOpen, setBatchConfigOpen] = useState(false)
  const [viewMode, setViewMode] = useState<'directory' | 'matrix'>('directory')
  const query = useQuery({ queryKey: ['nodes', filters], queryFn: ({ signal }) => api.nodes(filters, signal), placeholderData: keepPreviousData, refetchInterval: 5_000 })
  const nodes = query.data?.items ?? []
  const regionOptions = Array.from(new Map(nodes.map(n => [n.region, { value: n.region, label: n.location || n.region }])).values())
  const columns = useMemo<DisplayColumn<Node>[]>(() => [
    { id: 'select', label: '选择', render: n => <NodeSelectBox node={n} /> },
    { id: 'name', label: '节点', defaultSortDir: 'asc', sortValue: n => n.name, render: n => <NodeLink node={n} search={listSearch} /> },
    { id: 'status', label: '运行状态', defaultSortDir: 'asc', sortValue: n => n.enabled ? n.status : 'paused', render: n => <NodeStatusSummary node={n} /> },
    { id: 'live', label: '实时速率', sortValue: n => n.live_fresh && n.live_rate_valid !== false ? n.download_bps + n.upload_bps : -1, render: n => <LiveRateSummary node={n} /> },
    { id: 'billing', label: '月度配额', sortValue: n => n.billing.quota_bytes === '0' ? -1 : n.billing.used_percent, render: n => <BillingBar node={n} /> },
    { id: 'protocol', label: '协议入口', sortValue: n => n.inbounds.filter(i => i.active).length, render: n => <ProtocolSummary node={n} /> },
    { id: 'users', label: '授权用户', sortValue: n => n.users_count, render: n => <span className="tabular-nums">{n.users_count} 位</span> },
    { id: 'preview', label: '快捷', render: n => <NodeQuickDrawerButton node={n} listSearch={listSearch} /> },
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
      <NodeBatchConfigModal
        nodes={nodes}
        open={batchConfigOpen}
        onClose={() => setBatchConfigOpen(false)}
      />
    )}
    {viewMode === 'matrix' ? (
      <NodeFleetMatrix listSearch={listSearch} />
    ) : <>
    {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <section className="panel node-directory overflow-hidden" aria-label="节点目录">
      <header className="directory-head">
        <h2><Server size={17} />节点目录</h2>
        {query.data && !query.error && <span className="directory-count">匹配 <strong>{query.data.total}</strong> 台</span>}
      </header>
      <FilterBar placeholder="搜索节点名称或编号…" filters={filters} onChange={update} statuses={[['online', '在线'], ['degraded', '需关注'], ['offline', '失联或待登记']]} regions={regionOptions.length ? regionOptions : true} sort={true} />
      <NodeBatch nodes={nodes} scope={JSON.stringify(filters)} returnSearch={listSearch}>
        {query.isPending || (!query.data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
          {!compact ? (
            <div className="desktop-table"><DataTable data={nodes} columns={columns} rowId={n => n.id} /></div>
          ) : (
            <div className="mobile-cards">
              {nodes.map(n => <article className="mobile-record space-y-3 !p-4" key={n.id}>
                <div className="flex items-center gap-3">
                  <NodeSelectBox node={n} /><div className="min-w-0 flex-1"><NodeLink node={n} search={listSearch} /></div>
                  <NodeQuickDrawerButton node={n} listSearch={listSearch} />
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
  const ledgerQuery = useQuery({ queryKey: ['node-ledger', nodeId], queryFn: ({ signal }) => api.nodeLedger(nodeId, signal), enabled: !!nodeQuery.data, refetchInterval: view === 'status' ? 10_000 : false })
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
type PendingLedger = Schema['PendingLedgerReplacement']

function LedgerRecovery({ node, ledger, readError, showDetails, onViewStatus }: {
  node: Node; ledger?: LedgerStatus; readError: Error | null; showDetails: boolean; onViewStatus: () => void
}) {
  const client = useQueryClient(), pending = ledger?.pending_replacement
  const [intent, setIntent] = useState<{ snapshot: PendingLedger; key: string } | null>(null)
  const replace = useMutation({
    mutationFn: ({ snapshot, key }: NonNullable<typeof intent>) => api.replaceNodeLedger(node.id, {
      previous_ledger_id: snapshot.previous_ledger_id, ledger_id: snapshot.new_ledger_id,
    }, key),
    onSuccess: async () => {
      setIntent(null)
      await Promise.all([['node', node.id], ['node-ledger', node.id], ['alerts'], ['overview']].map(
        queryKey => client.invalidateQueries({ queryKey }),
      ))
    },
  })
  const stale = !!intent && (!!readError || pending?.new_ledger_id !== intent.snapshot.new_ledger_id || pending?.previous_ledger_id !== intent.snapshot.previous_ledger_id)
  if (!intent && !replace.data && !pending && ledger?.observation_error !== 'LEDGER_CHANGED') return null
  return <div className="mb-4 space-y-3">
    {(pending || ledger?.observation_error === 'LEDGER_CHANGED') && <section aria-label="节点流量记录重置待确认">
      <Alert type="warning" showIcon icon={<AlertTriangle size={18} />} title="节点流量记录已重置，需要确认" description={<div className="min-w-0 space-y-3">
        <p>检测到节点统计从零重新开始（例如重装容器或清理了节点数据）。确认后会继续累计新流量，同时保留此前历史统计。</p>
        {showDetails && pending && <>
          <dl className="grid gap-2 text-xs sm:grid-cols-3">
            <div><dt className="text-muted-foreground">原记录 ID</dt><dd><code className="wrap-anywhere">{pending.previous_ledger_id}</code></dd></div>
            <div><dt className="text-muted-foreground">新记录 ID</dt><dd><code className="wrap-anywhere">{pending.new_ledger_id}</code></dd></div>
            <div><dt className="text-muted-foreground">发现时间</dt><dd>{formatTime(pending.detected_at, true)}</dd></div>
          </dl>
          <AntButton disabled={!!readError || replace.isPending} onClick={() => {
            replace.reset()
            setIntent({ snapshot: pending, key: crypto.randomUUID() })
          }}>核对并确认续记</AntButton>
        </>}
        {!showDetails && <AntButton onClick={onViewStatus}>前往运行状态确认</AntButton>}
      </div>} />
    </section>}
    {replace.data && <Alert type="success" role="status" showIcon title="已确认新流量记录" description="原有历史流量已保留，后续将继续累加新统计数据。" />}
    <Dialog open={!!intent} onOpenChange={open => { if (!open && !replace.isPending) setIntent(null) }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>确认续记「{node.name}」的流量统计？</DialogTitle>
          <DialogDescription>原有历史流量会完整保留，确认后主控将采纳新的节点计数继续累加。</DialogDescription>
        </DialogHeader>
        {intent && <dl className="text-xs">
          <KeyValue label="原记录 ID"><code className="wrap-anywhere">{intent.snapshot.previous_ledger_id}</code></KeyValue>
          <KeyValue label="新记录 ID"><code className="wrap-anywhere">{intent.snapshot.new_ledger_id}</code></KeyValue>
        </dl>}
        {stale && <p role="alert" className="field-error">统计记录状态已变化，请关闭后重新核对。</p>}
        {replace.error && <p role="alert" className="field-error">{replace.error.message}</p>}
        <DialogFooter>
          <Button variant="outline" disabled={replace.isPending} onClick={() => setIntent(null)}>取消</Button>
          <Button disabled={!intent || stale || replace.isPending} onClick={() => { if (intent && !stale && !replace.isPending) replace.mutate(intent) }}>
            {replace.isPending ? '正在确认…' : '确认续记历史流量'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </div>
}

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
          <KeyValue label="管理 IP"><code className="wrap-anywhere">{n.management_address}</code></KeyValue>
          <KeyValue label="公网主域名"><code className="wrap-anywhere">{n.public_host || '—'}</code></KeyValue>
          {n.public_ipv4 && <KeyValue label="IPv4 接入地址"><code className="wrap-anywhere">{n.public_ipv4}</code></KeyValue>}
          {n.public_ipv6 && <KeyValue label="IPv6 接入地址"><code className="wrap-anywhere">{n.public_ipv6}</code></KeyValue>}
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
    <NodeInterfaceTraffic nodeId={n.id} cycleTimezone={b.cycle_timezone} active={active} />
    <NodeCertificates nodeId={n.id} ledger={ledger} ledgerError={ledgerError} retryLedger={retryLedger} />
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

type CertificateEntry = Schema['NodeTLSCheckEntry']
const certColumns: DisplayColumn<CertificateEntry>[] = [
  { id: 'tag', label: '入口', render: e => <code>{e.tag}</code> },
  { id: 'protocol', label: '协议', render: e => <span className="uppercase">{e.protocol}</span> },
  { id: 'address', label: 'SNI / 地址', render: e => <code>{e.sni || e.server}:{e.port}</code> },
  { id: 'status', label: '状态', render: e => <StatusBadge status={e.status} /> },
  { id: 'days', label: '剩余天数', render: e => e.days_remaining !== undefined ? `${e.days_remaining} 天` : '—' },
  { id: 'issuer', label: '签发者 / 说明', render: e => e.error ? <span className="inline-flex items-center gap-1 text-destructive"><ShieldAlert size={13} />{e.error}</span> : <span>{e.issuer || '—'}{e.not_after && ` · 到期 ${formatTime(e.not_after, true)}`}</span> },
]

function NodeCertificates({ nodeId, ledger, ledgerError, retryLedger }: { nodeId: string; ledger?: LedgerStatus; ledgerError: Error | null; retryLedger: () => void }) {
  const client = useQueryClient()
  const check = useMutation({
    mutationFn: () => api.checkNodeTls(nodeId, crypto.randomUUID()),
    onSuccess: async () => {
      await Promise.all([['node-ledger', nodeId], ['alerts'], ['overview']].map(queryKey => client.invalidateQueries({ queryKey })))
    },
  })
  const latest = ledger?.tls_check
  const result = check.data && (!latest || Date.parse(check.data.checked_at) > Date.parse(latest.checked_at)) ? check.data : latest
  return <section id="node-certificates" className="panel min-w-0 overflow-hidden scroll-mt-20" aria-label="TLS 证书到期检测">
    <div className="p-4 sm:p-5 space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <div className="flex flex-wrap items-center gap-2"><h2>TLS 证书到期检测</h2>{result && <StatusBadge status={result.status} />}</div>
          <p className="text-sm text-muted-foreground mt-1">检查启用了 TLS 的 TCP 入口。QUIC/UDP 不参与；距到期不足 14 天会触发告警。</p>
        </div>
        <AntButton loading={check.isPending} icon={<RefreshCw size={15} />} onClick={() => check.mutate()}>立即检测证书</AntButton>
      </div>
      {ledgerError && (result ? <StaleErrorBanner error={ledgerError} onRetry={retryLedger} /> : <Alert type="warning" showIcon title="暂时无法读取检测记录"
        description={ledgerError.message} action={<AntButton onClick={retryLedger}>重试</AntButton>} />)}
      {check.error && <p role="alert" className="field-error">{check.error.message}</p>}
      {result
        ? <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
          <span>最近检测：{formatTime(result.checked_at, true)}</span>
          {ledger?.current_ledger_id && <span>当前账本：<code className="wrap-anywhere">{ledger.current_ledger_id}</code></span>}
          {!result.entries.length && <p className="basis-full">暂无需要单独检测证书的入口，例如仅启用了 Reality 的配置。</p>}
        </div>
        : !ledgerError && <p className="text-sm text-muted-foreground">{ledger ? '尚未执行 TLS 证书检测。' : '正在读取证书检测记录…'}</p>}
    </div>
    {!!result?.entries.length && <>
      <div className="desktop-table"><DataTable data={result.entries} columns={certColumns} rowId={e => e.inbound_id || `${e.tag}:${e.port}`} /></div>
      <div className="mobile-cards">
        {result.entries.map(e => <article key={e.inbound_id || `${e.tag}:${e.port}`} className="mobile-record space-y-1 border-t">
          <div className="flex items-center justify-between gap-2"><strong className="wrap-anywhere">{e.tag}</strong><StatusBadge status={e.status} /></div>
          <p className="text-xs text-muted-foreground wrap-anywhere">{e.protocol.toUpperCase()} · {e.sni || e.server}:{e.port}</p>
          {e.error ? <p className="text-xs text-destructive">{e.error}</p> : <p className="text-xs text-muted-foreground">{e.days_remaining !== undefined && `剩余 ${e.days_remaining} 天`}{e.not_after && ` · ${formatTime(e.not_after, true)} 到期`}{e.issuer && ` · ${e.issuer}`}</p>}
        </article>)}
      </div>
    </>}
  </section>
}
