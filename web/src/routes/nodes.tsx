import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams } from '@tanstack/react-router'
import { AlertTriangle, ArrowUpRight, Layers, LoaderCircle, Plus, RefreshCw, Server, ShieldAlert, Trash2 } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NodeBatch, NodeSelectBox } from '@/components/business/node-batch'
import { NodeManagementPanel } from '@/components/business/node-management'
import { NodeInterfaceTraffic } from '@/components/business/node-interface'
import { NodeTasks } from '@/components/business/node-tasks'
import { NodeProtocols } from '@/components/business/node-protocols'
import { NodeConfigSections } from '@/components/business/node-config'
import { api } from '@/api/client'
import { BackLink, DataState, FilterBar, KeyValue, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { DataFreshness, StatusBadge } from '@/components/business/status'
import { accountingModeNames, formatBytes, formatRate, formatTime } from '@/lib/format'
import type { Node } from '@/api/types'

const nodeLink = (n: Node) => <Link to="/nodes/$nodeId" params={{ nodeId: n.id }} search={{}} className="entity-link"><div className="entity-icon"><Server size={18} /></div><div><strong>{n.name}</strong><small>{n.id.toUpperCase()} <span>· {n.location}</span></small></div></Link>

function ProtocolSummary({ node }: { node: Node }) {
  const current = node.inbounds.filter(i => i.active)
  return node.quality.sampled_at ? <div className="space-y-1"><div className="flex gap-1 flex-wrap">{[...new Set(current.map(i => i.protocol))].map(p => <span key={p} className="protocol-tag">{p.toUpperCase()}</span>)}</div><p className="text-xs text-muted-foreground">{current.length} 个入口 · {node.outbounds.filter(o => o.active).length} 个出站</p></div> : <span className="text-xs text-muted-foreground">等待容器快照同步</span>
}

function LiveRateSummary({ node }: { node: Node }) {
  if (!node.live_fresh) return <span className="text-xs text-muted-foreground">暂无实时采样</span>
  return <div className="space-y-0.5 tabular-nums text-xs">
    <div>{node.live_rate_valid === false ? '等待下一次速率采样' : <>↓ <strong>{formatRate(node.download_bps)}</strong> · ↑ {formatRate(node.upload_bps)}</>}</div>
    <div className="text-muted-foreground">{node.active_connections} 活跃连接</div>
  </div>
}

function NodeStatusSummary({ node }: { node: Node }) {
  const management = node.agent_state === 'online' ? '管理通道在线' : node.agent_state === 'offline' ? '管理通道失联' : '管理通道未登记'
  return <div className="space-y-1.5"><NodeStatusBadge node={node} /><p className="text-xs text-muted-foreground">{management}</p><DataFreshness quality={node.quality} compact /></div>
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
  const tone = b.state === 'exceeded' ? 'bg-destructive' : b.state === 'warning' ? 'bg-amber-500' : 'bg-primary'
  const tzNote = b.cycle_timezone && b.cycle_timezone !== 'Asia/Singapore' ? ` · ${b.cycle_timezone}` : ''
  return <div className="space-y-1.5 min-w-36">
    <div className="flex items-center justify-between gap-2 text-xs tabular-nums">
      <span>{partial && '至少 '}{formatBytes(b.used_bytes)} / {formatBytes(b.quota_bytes)}</span>
      <strong className={b.state === 'exceeded' ? 'text-destructive' : b.state === 'warning' ? 'text-amber-600 dark:text-amber-400' : ''}>{partial && '≥ '}{b.used_percent.toFixed(1)}%</strong>
    </div>
    <div className="h-1.5 w-full rounded-full bg-muted overflow-hidden">
      <div className={`h-full rounded-full transition-all ${tone}`} style={{ width: `${barWidth}%` }} />
    </div>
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
    queryFn: async ({ signal }) => {
      const first = await api.nodes({ page: 1, page_size: 50 }, signal)
      const items = [...first.items]
      const totalPages = Math.ceil(first.total / 50)
      for (let p = 2; p <= totalPages; p++) {
        const next = await api.nodes({ page: p, page_size: 50 }, signal)
        items.push(...next.items)
      }
      const seen = new Set<string>()
      return items.filter(n => !seen.has(n.id) && seen.add(n.id))
    },
    enabled: open,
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
      setNotice(`分组「${res.name}」已保存，自动同步 ${res.reconciled_users} 位关联用户授权。`)
      await invalidate()
    },
  })
  const removeGroup = useMutation({
    mutationFn: (id: string) => api.deleteGroup(id),
    onSuccess: async () => {
      setNotice('空闲分组已删除。')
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

const columns: DisplayColumn<Node>[] = [
  { id: 'select', label: '选择', render: n => <NodeSelectBox node={n} /> },
  { id: 'name', label: '节点', render: nodeLink },
  { id: 'status', label: '运行状态', render: n => <NodeStatusSummary node={n} /> },
  { id: 'live', label: '实时速率', render: n => <LiveRateSummary node={n} /> },
  { id: 'billing', label: '代理入口月用量', render: n => <BillingBar node={n} /> },
  { id: 'protocol', label: '协议与分流', render: n => <ProtocolSummary node={n} /> },
  { id: 'users', label: '授权用户', render: n => <span className="tabular-nums">{n.users_count} 位</span> },
  { id: 'detail', label: '', render: n => <Link to="/nodes/$nodeId" params={{ nodeId: n.id }} search={{}} aria-label={`查看${n.name}`} className="icon-link"><ArrowUpRight size={16} /></Link> },
]

export function NodesPage() {
  const { filters, update } = useFilters(), query = useQuery({ queryKey: ['nodes', filters], queryFn: ({ signal }) => api.nodes(filters, signal), refetchInterval: 5_000 })
  const regionOptions = (query.data?.items ?? []).map(n => ({ value: n.region, label: n.location || n.region }))
  return <>
    <PageHeader title="节点与协议" description="零 SSH 单容器管理：统一查看自研 sing-box 热重载配置、实时速率、月流量账单与协议入口。" action={<div className="flex flex-wrap items-center gap-2"><GroupManagerButton nodes={query.data?.items ?? []} /><Link className="workspace-link bg-primary text-primary-foreground hover:bg-primary/90" to="/nodes/new" search={{}}><Plus size={16} />添加节点</Link></div>} />
    {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <section className="panel">
      <FilterBar placeholder="搜索节点名称或编号…" filters={filters} onChange={update} statuses={[['online', '在线'], ['degraded', '需关注'], ['offline', '失联或待登记']]} regions={regionOptions.length ? regionOptions : true} sort={true} />
      <NodeBatch nodes={!query.data && query.error ? [] : query.data?.items ?? []} scope={JSON.stringify(filters)}>
        {query.isPending || (!query.data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
          <div className="desktop-table"><DataTable data={query.data!.items} columns={columns} rowId={n => n.id} /></div>
          <div className="mobile-cards">
            {query.data!.items.map(n => <article className="mobile-record space-y-3" key={n.id}>
              <div className="flex items-center gap-3"><NodeSelectBox node={n} /><div className="min-w-0 flex-1">{nodeLink(n)}</div></div>
              <NodeStatusSummary node={n} />
              <div className="record-metrics"><LiveRateSummary node={n} /><span>授权 <strong>{n.users_count} 位</strong></span></div>
              <BillingBar node={n} />
              <ProtocolSummary node={n} />
            </article>)}
            {!query.data!.items.length && <DataState />}
          </div>
          <Pagination data={query.data!} onChange={update} showPageSize />
        </>}
      </NodeBatch>
    </section>
    <p className="page-note">受管节点仅需运行单个自研 sing-box 容器，经 Tailscale 主动连接主控实现零停机热重载与实时流式上报。</p>
  </>
}

export function NodeDetail() {
  const { nodeId = '' } = useParams({ strict: false })
  return <NodeDetailContent key={nodeId} nodeId={nodeId} />
}

function NodeDetailContent({ nodeId }: { nodeId: string }) {
  const client = useQueryClient()
  const query = useQuery({ queryKey: ['node', nodeId], queryFn: ({ signal }) => api.node(nodeId, signal), refetchInterval: 5_000 })
  const ledgerQuery = useQuery({ queryKey: ['node-ledger', nodeId], queryFn: ({ signal }) => api.nodeLedger(nodeId, signal), refetchInterval: 10_000 })
  const [historyOpen, setHistoryOpen] = useState(false)
  const [ledgerNotice, setLedgerNotice] = useState('')
  const historyQuery = useQuery({ queryKey: ['node-billing-history', nodeId], queryFn: ({ signal }) => api.nodeBillingHistory(nodeId, 6, signal), enabled: historyOpen })
  const replaceLedger = useMutation({
    mutationFn: (pending: { previous_ledger_id: string; new_ledger_id: string }) =>
      api.replaceNodeLedger(nodeId, { previous_ledger_id: pending.previous_ledger_id, ledger_id: pending.new_ledger_id }, crypto.randomUUID()),
    onSuccess: async res => {
      setLedgerNotice(`已完成账本换代登记（${res.previous_ledger_id} → ${res.ledger_id}），后续历史累计已恢复记录。`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
        client.invalidateQueries({ queryKey: ['node-ledger', nodeId] }),
        client.invalidateQueries({ queryKey: ['alerts'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
    },
  })
  const checkTls = useMutation({
    mutationFn: () => api.checkNodeTls(nodeId, crypto.randomUUID()),
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-ledger', nodeId] }),
        client.invalidateQueries({ queryKey: ['alerts'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
    },
  })
  if (query.isPending || (!query.data && query.error)) return <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
  const n = query.data!
  const b = n.billing
  const ledger = ledgerQuery.data
  const pendingLedger = ledger?.pending_replacement
  const tlsCheck = checkTls.data ?? ledger?.tls_check
  return <>
    <BackLink to="/nodes" label="返回节点列表" />
    <PageHeader title={n.name} description="在此通过内嵌控制通道管理 sing-box、配置月流量账单并查看协议入口。" action={<NodeStatusBadge node={n} />} />
    {query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    {(pendingLedger || ledger?.observation_error === 'LEDGER_CHANGED') && (
      <section className="panel p-5 sm:p-6 mb-5 border-amber-500/40 bg-amber-500/5 space-y-3" role="region" aria-label="账本换代待确认">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex items-start gap-3">
            <AlertTriangle size={20} className="text-amber-600 dark:text-amber-400 shrink-0 mt-0.5" />
            <div className="space-y-1">
              <h2 className="text-base font-semibold">账本换代待确认 (LEDGER_CHANGED)</h2>
              <p className="text-sm text-muted-foreground">节点容器或统计账本已重置，新上报的统计账本身份与历史记录不一致。确认更换前暂不覆写历史累计，避免误覆盖已有用量。</p>
            </div>
          </div>
          {pendingLedger && (
            <Button disabled={replaceLedger.isPending} onClick={() => { setLedgerNotice(''); replaceLedger.mutate(pendingLedger) }}>
              {replaceLedger.isPending && <LoaderCircle size={15} className="animate-spin" />}
              确认更换账本并续接历史
            </Button>
          )}
        </div>
        {pendingLedger && (
          <dl className="grid gap-2 sm:grid-cols-3 text-xs pt-1">
            <div><dt className="text-muted-foreground">原账本 ID</dt><dd><code className="break-all">{pendingLedger.previous_ledger_id}</code></dd></div>
            <div><dt className="text-muted-foreground">新账本 ID</dt><dd><code className="break-all">{pendingLedger.new_ledger_id}</code></dd></div>
            <div><dt className="text-muted-foreground">发现时间</dt><dd>{formatTime(pendingLedger.detected_at, true)}</dd></div>
          </dl>
        )}
        {replaceLedger.error && <p role="alert" className="field-error">{replaceLedger.error.message}</p>}
      </section>
    )}
    {ledgerNotice && <div role="status" className="notice mb-5"><p>{ledgerNotice}</p></div>}
    <div className="detail-grid mb-5">
      <NodeManagementPanel nodeId={nodeId} node={n} />
      <section className="panel p-5 sm:p-6 space-y-5">
        <div>
          <h2>节点资料与实时状态</h2>
          <dl className="mt-4">
            <KeyValue label="节点 ID"><code>{n.id}</code></KeyValue>
            <KeyValue label="位置">{n.location}</KeyValue>
            <KeyValue label="控制通道">{n.agent_state === 'online' ? `单容器内嵌 Agent 在线${n.agent_version ? `（${n.agent_version}）` : ''}` : n.agent_state === 'offline' ? '内嵌 Agent 离线（等待容器重连）' : '等待容器首次注册'}</KeyValue>
            {n.agent_last_seen && <KeyValue label="最近心跳">{formatTime(n.agent_last_seen, true)}</KeyValue>}
            <KeyValue label="统计采样"><DataFreshness quality={n.quality} /></KeyValue>
            {n.quality.sampled_at && <KeyValue label="最近统计采样">{formatTime(n.quality.sampled_at, true)}</KeyValue>}
            <KeyValue label="实时吞吐"><LiveRateSummary node={n} /></KeyValue>
            <KeyValue label="Tailscale 地址"><code>{n.management_address}</code></KeyValue>
            <KeyValue label="公网端点"><code>{n.public_host || '—'}</code></KeyValue>
            <KeyValue label="内核版本">sing-box {n.version}</KeyValue>
            <KeyValue label="目标版本">revision {n.revision}</KeyValue>
            <KeyValue label="配置同步">{n.config_sync_state === 'synced' ? '已同步' : n.config_sync_state === 'pending_restart' ? '外部修改待热重载' : n.config_sync_state === 'pending_sync' ? '正在同步外部修改' : n.config_sync_state === 'unknown' ? '等待首次同步' : '需处理'}</KeyValue>
            {n.config_sync_error && <KeyValue label="同步错误"><code>{n.config_sync_error}</code></KeyValue>}
            {n.live_sampled_at && <KeyValue label="实时采样时间">{formatTime(n.live_sampled_at, true)}</KeyValue>}
            {n.live_received_at && <KeyValue label="主控接收时间">{formatTime(n.live_received_at, true)}</KeyValue>}
            <KeyValue label="授权用户">{n.users_count} 位</KeyValue>
          </dl>
        </div>
        <div className="border-t pt-4">
          <div className="flex items-center justify-between gap-2 mb-3">
            <h3 className="text-sm font-medium">{b.source === 'host_interface' ? '宿主机网卡月用量' : '代理入口月用量'}</h3>
            <Link to="/usage" search={{ node: n.id }} className="text-xs text-primary inline-flex items-center gap-1">流量明细 <ArrowUpRight size={13} /></Link>
          </div>
          {b.state === 'unconfigured' || b.quota_bytes === '0' ? (
            <p className="text-xs text-muted-foreground">尚未设置月流量配额，可在左侧点击“编辑信息”设置每月流量上限、数据源与自动熔断策略。</p>
          ) : (
            <div className="space-y-2">
              <BillingBar node={n} />
              <p className="text-xs text-muted-foreground tabular-nums">本周期：{b.cycle_from} 至 {b.cycle_to}（{b.cycle_timezone}）{b.completeness !== 'unavailable' && <> · 上传 {formatBytes(b.upload_bytes)} / 下载 {formatBytes(b.download_bytes)}</>}</p>
              {BigInt(b.interface_used_bytes || '0') > 0n && <p className="text-xs text-muted-foreground tabular-nums">双轨比对 · 物理网卡本周期统计：{formatBytes(b.interface_used_bytes)}{b.auto_drain_percent >= 50 ? ` · 自动熔断阈值 ${b.auto_drain_percent}%` : ''}</p>}
            </div>
          )}
          <details className="mt-3" open={historyOpen} onToggle={e => setHistoryOpen(e.currentTarget.open)}>
            <summary className="cursor-pointer text-xs text-muted-foreground">查看近 6 周期历史账单</summary>
            {historyOpen && <div className="mt-2 space-y-1.5">
              {historyQuery.isPending || historyQuery.error ? <DataState loading={historyQuery.isPending} error={historyQuery.error} retry={() => historyQuery.refetch()} /> : historyQuery.data.cycles.map((c, idx) => (
                <div key={idx} className="flex items-center justify-between gap-2 rounded-md bg-muted/40 px-2.5 py-1.5 text-xs tabular-nums">
                  <span>{c.cycle_from} ~ {c.cycle_to}{idx === 0 && '（当期）'}</span>
                  <span>{formatBytes(c.used_bytes)} {c.quota_bytes !== '0' ? `/ ${formatBytes(c.quota_bytes)} (${c.used_percent.toFixed(1)}%)` : ''}</span>
                </div>
              ))}
            </div>}
          </details>
        </div>
      </section>
    </div>
    <NodeInterfaceTraffic key={`iface-${nodeId}`} nodeId={nodeId} cycleTimezone={b.cycle_timezone} />
    <section className="panel p-5 sm:p-6 my-5 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h2>TLS 证书到期检测</h2>
            {tlsCheck && <StatusBadge status={tlsCheck.status} />}
          </div>
          <p className="text-xs text-muted-foreground mt-1">对启用 TLS 的 TCP 入口发起标准握手与有效期核查；QUIC/UDP 入口跳过握手探测，不足 14 天或已过期自动触发告警。</p>
        </div>
        <Button type="button" variant="outline" disabled={checkTls.isPending} onClick={() => checkTls.mutate()}>
          {checkTls.isPending ? <LoaderCircle size={15} className="animate-spin" /> : <RefreshCw size={15} />}
          立即检测证书
        </Button>
      </div>
      {checkTls.error && <p role="alert" className="field-error">{checkTls.error.message}</p>}
      {!tlsCheck ? (
        <p className="text-sm text-muted-foreground">尚未执行 TLS 证书检测，点击右上角即可在线探测。</p>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-4 text-xs text-muted-foreground">
            <span>最近检测：{formatTime(tlsCheck.checked_at, true)}</span>
            {ledger?.current_ledger_id && <span>当前账本：<code>{ledger.current_ledger_id}</code></span>}
          </div>
          {tlsCheck.entries.length === 0 ? (
            <p className="text-sm text-muted-foreground">当前节点暂无使用独立 TLS 证书的入口（例如仅使用了 Reality 或无加密协议）。</p>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b text-left text-xs text-muted-foreground">
                    <th className="py-2 pr-4 font-medium">入口</th>
                    <th className="py-2 pr-4 font-medium">协议</th>
                    <th className="py-2 pr-4 font-medium">SNI / 地址</th>
                    <th className="py-2 pr-4 font-medium">状态</th>
                    <th className="py-2 pr-4 font-medium">剩余天数</th>
                    <th className="py-2 pr-4 font-medium">签发者 / 说明</th>
                  </tr>
                </thead>
                <tbody className="divide-y">
                  {tlsCheck.entries.map((entry, idx) => (
                    <tr key={`${entry.tag}-${idx}`} className="text-xs">
                      <td className="py-2.5 pr-4 font-mono">{entry.tag}</td>
                      <td className="py-2.5 pr-4 uppercase">{entry.protocol}</td>
                      <td className="py-2.5 pr-4 font-mono">{entry.sni || entry.server}:{entry.port}</td>
                      <td className="py-2.5 pr-4"><StatusBadge status={entry.status} /></td>
                      <td className="py-2.5 pr-4 tabular-nums">{entry.days_remaining !== undefined ? `${entry.days_remaining} 天` : '—'}</td>
                      <td className="py-2.5 pr-4 text-muted-foreground">
                        {entry.error ? <span className="inline-flex items-center gap-1"><ShieldAlert size={12} />{entry.error}</span> : (
                          <span>{entry.issuer || '—'}{entry.not_after ? ` · 到期 ${formatTime(entry.not_after, true)}` : ''}</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </section>
    <NodeProtocols key={nodeId} node={n} />
    <NodeConfigSections key={`config-${nodeId}`} nodeId={nodeId} />
    <NodeTasks nodeId={nodeId} />
  </>
}
