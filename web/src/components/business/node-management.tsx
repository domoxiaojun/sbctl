import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { Collapse } from 'antd'
import { ArrowLeftRight, LoaderCircle, PauseCircle, Pencil, PlayCircle, Plus, RefreshCw, Trash2, Users } from 'lucide-react'
import { toast } from '@/lib/toast'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DataState, FilterSelect } from './common'
import { RestartNodeButton } from './node-tasks'
import { NodeUpgradeButton } from './node-upgrade-modal'
import { formatTime, generateIdempotencyKey } from '@/lib/format'
import { nodeCheck } from '@/lib/node-check'
import { nodeListSearch } from '@/lib/node-view'
import {
  BillingEditor,
  Field,
  InstallCommand,
  JobState,
} from './node-billing-editor'
import {
  asRecord,
  defaultBilling,
  subscriptionAddressModeOptions,
  text,
  useNodeJob,
  type Billing,
  type Draft,
} from '@/lib/node-draft'

export { NodeSetupPage } from './node-setup'

type NodeIntent = { kind: 'edit' | 'lifecycle' | 'delete'; enabled: boolean; version: number; name: string }

export function NodeManagementPanel({ nodeId, node: propNode }: { nodeId: string; node?: Schema['Node'] }) {
  const search = useSearch({ strict: false })
  const listSearch = nodeListSearch(search)
  const client = useQueryClient(), navigate = useNavigate(), config = useQuery({ queryKey: ['node-config', nodeId], queryFn: ({ signal }) => api.nodeConfig(nodeId, signal) })
  const nodeQuery = useQuery({ queryKey: ['node', nodeId], queryFn: ({ signal }) => api.node(nodeId, signal), enabled: !propNode })
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal) })
  const nodeGroups = (groupsQuery.data ?? []).filter(g => g.node_ids.includes(nodeId))
  const multiGroup = nodeGroups.length > 1
  const currentNode = propNode ?? nodeQuery.data
  const enabled = currentNode?.enabled ?? true
  const [intent, setIntent] = useState<NodeIntent | null>(null)
  const [jobId, setJobId] = useState(''), [draft, setDraft] = useState<Draft | null>(null), [billing, setBilling] = useState<Billing>(defaultBilling)
  const [metadataKey, setMetadataKey] = useState(() => generateIdempotencyKey()), [agentRegistration, setAgentRegistration] = useState<Schema['AgentRegistration'] | null>(null)
  const [reconcileOpen, setReconcileOpen] = useState(false), [reconcileReason, setReconcileReason] = useState(''), [reconcileKey, setReconcileKey] = useState(() => generateIdempotencyKey()), [reconcileNotice, setReconcileNotice] = useState<Schema['GrantReconcileResult'] | null>(null)
  const [routesOpen, setRoutesOpen] = useState(false), [routeDrafts, setRouteDrafts] = useState<Schema['NodeRouteItem'][] | null>(null), [routesKey, setRoutesKey] = useState(() => generateIdempotencyKey())
  // Saving replaces every override. Only a successful read for this opening may
  // seed a draft; neither an old cached response nor a failed read means [].
  const routesQuery = useQuery({
    queryKey: ['node-routes', nodeId],
    enabled: false,
    queryFn: async ({ signal }) => {
      const snapshot = await api.nodeRoutes(nodeId, signal)
      if (snapshot?.node_id !== nodeId || !Array.isArray(snapshot.routes)) throw new Error('路由回执与当前节点不符，请重新读取。')
      return snapshot
    },
  })
  const editRoutes = (next: Schema['NodeRouteItem'][]) => {
    setRouteDrafts(next)
    setRoutesKey(generateIdempotencyKey())
  }
  const loadRoutes = async () => {
    setRouteDrafts(null)
    const snapshot = await routesQuery.refetch()
    if (snapshot.isSuccess && !snapshot.isFetching) editRoutes(snapshot.data.routes)
  }
  const [lifecycleReason, setLifecycleReason] = useState(''), [reconcileOnEnable, setReconcileOnEnable] = useState(true), [lifecycleKey, setLifecycleKey] = useState(() => generateIdempotencyKey())
  const [deleteReason, setDeleteReason] = useState(''), [deleteConfirm, setDeleteConfirm] = useState(''), [forceOffline, setForceOffline] = useState(false), [deleteKey, setDeleteKey] = useState(() => generateIdempotencyKey())
  const job = useNodeJob(jobId)
  const check = useMutation({ mutationFn: () => api.submitNodeJob({ kind: 'check', draft: config.data!.draft, inspection_id: '', expected_version: config.data!.version }, generateIdempotencyKey()), onSuccess: r => { setJobId(r.job_id); void client.invalidateQueries({ queryKey: ['node-jobs', nodeId] }) } })
  const save = useMutation({
    mutationFn: ({ version }: NodeIntent) => api.updateNodeMetadata(nodeId, { draft: draft!, version, billing }, metadataKey),
    onSuccess: async () => {
      setIntent(null)
      toast.success('节点信息与配额设置已保存')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-config', nodeId] }),
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
      ])
    },
  })
  const reconcile = useMutation({
    mutationFn: () => api.reconcileNodeGrants(nodeId, { reason: reconcileReason.trim() || undefined }, reconcileKey),
    onSuccess: async res => {
      setReconcileOpen(false)
      setReconcileNotice(res)
      await Promise.all(['node', 'nodes', 'users', 'operations', 'overview'].map(k => client.invalidateQueries({ queryKey: [k] })))
    },
  })
  const saveRoutes = useMutation({
    mutationFn: (routes: Schema['NodeRouteItem'][]) => api.saveNodeRoutes(nodeId, { routes }, routesKey),
    onSuccess: async () => {
      setRoutesOpen(false)
      toast.success('节点订阅线路已保存')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-routes', nodeId] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
      ])
    },
  })
  const toggleLifecycle = useMutation({
    mutationFn: ({ enabled, version }: NodeIntent) => enabled
      ? api.disableNode(nodeId, { version, reason: lifecycleReason.trim() || '管理员暂停节点维护' }, lifecycleKey)
      : api.enableNode(nodeId, { version, reason: lifecycleReason.trim() || '节点恢复上线启用', reconcile_grants: reconcileOnEnable }, lifecycleKey),
    onSuccess: async (_, vars) => {
      setIntent(null)
      toast.success(vars.enabled ? '节点已暂停维护' : '节点已恢复启用')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-config', nodeId] }),
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
        ...['nodes', 'users', 'operations', 'overview', 'alerts'].map(k => client.invalidateQueries({ queryKey: [k] })),
      ])
    },
  })
  const removeNode = useMutation({
    mutationFn: ({ version }: NodeIntent) => api.deleteNode(nodeId, { version, reason: deleteReason.trim() || '下线并移除节点', force_offline: forceOffline }, deleteKey),
    onSuccess: async () => {
      setIntent(null)
      toast.success('节点已移除')
      client.removeQueries({ queryKey: ['node', nodeId], exact: true })
      client.removeQueries({ queryKey: ['node-config', nodeId], exact: true })
      await Promise.all(['nodes', 'groups', 'operations', 'overview', 'alerts'].map(k => client.invalidateQueries({ queryKey: [k] })))
      await navigate({ to: '/nodes', search: listSearch })
    },
  })
  const registerAgent = useMutation({ mutationFn: () => api.agentRegistration(nodeId, generateIdempotencyKey()), onSuccess: result => setAgentRegistration(result) })
  useEffect(() => { if (job.data && ['completed', 'failed'].includes(job.data.state)) void client.invalidateQueries({ queryKey: ['node-config', nodeId] }) }, [job.data, client, nodeId])
  if (config.isPending || config.error) return <DataState loading={config.isPending} error={config.error} retry={() => config.refetch()} />
  const binding = asRecord(config.data.binding), last = asRecord(config.data.last_check), busy = check.isPending || ['queued', 'running'].includes(job.data?.state ?? '')

  // A refresh can arrive while an operator is confirming an action. Never
  // switch disable to enable, or stamp an old edit with the refreshed version.
  const begin = (kind: NodeIntent['kind']) => setIntent({ kind, enabled, version: config.data.version, name: config.data.draft.name })
  const stale = !!intent && (intent.enabled !== enabled || intent.version !== config.data.version)
  const staleNotice = stale && <p role="alert" className="field-error">节点状态或版本已变化，请取消后重新打开核对。</p>
  const cancel = () => {
    setIntent(null)
    if (stale) void client.invalidateQueries({ queryKey: ['node-config', nodeId] })
  }
  const pausing = intent?.enabled
  return <section className="panel p-5 space-y-4" aria-label="sing-box 管理">
    <header className="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h2>节点设置与运维</h2>
        <p className="mt-0.5 text-xs text-muted-foreground">修改基础信息、月流量配额、中转与别名或执行节点维护。</p>
      </div>
      <div className="flex flex-wrap gap-2" role="group" aria-label="节点与订阅设置">
        <Button size="sm" variant="outline" onClick={() => { setDraft(config.data.draft); setBilling(config.data.billing); setMetadataKey(generateIdempotencyKey()); save.reset(); begin('edit') }}><Pencil size={14} />编辑信息</Button>
        <Button size="sm" variant="outline" onClick={() => { saveRoutes.reset(); setRoutesOpen(true); void loadRoutes() }}><ArrowLeftRight size={14} />中转与别名</Button>
        <Button size="sm" onClick={() => navigate({ to: '/nodes/$nodeId/setup', params: { nodeId }, search: { ...listSearch, node_view: search.node_view } })}>更新绑定</Button>
      </div>
    </header>
    {!enabled && <div className="notice notice-warning" role="status"><p>该节点已暂停，不再分配给用户。如节点当前离线，旧密码将在重新上线后自动清理。</p></div>}
    <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3 text-xs">
      <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0">
        <div className="text-[11px] text-muted-foreground">容器名称 / 目录</div>
        <div className="mt-0.5 font-medium text-foreground truncate" title={`${text(binding.container) || '单容器'} · ${config.data.draft.config_dir}`}>
          {text(binding.container) || '单容器（待绑定）'} · <code className="font-normal text-muted-foreground">{config.data.draft.config_dir}</code>
        </div>
      </div>
      <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0">
        <div className="text-[11px] text-muted-foreground">节点组</div>
        <div className="mt-0.5 font-medium text-foreground truncate" data-no-i18n="">
          {nodeGroups.length ? nodeGroups.map(g => g.name || g.id).join('、') : (config.data.draft.group_name || config.data.draft.group_id || '—')}
        </div>
      </div>
      <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0">
        <div className="text-[11px] text-muted-foreground">最近检查</div>
        <div className="mt-0.5 font-medium text-foreground tabular-nums">
          {formatTime(config.data.checked_at) || '尚无记录'}
          {config.data.last_check && nodeCheck(config.data.last_check).attention && <span className="ml-2 text-warning">需处理</span>}
        </div>
      </div>
      <div className="rounded-lg bg-muted/25 px-3 py-2 min-w-0 sm:col-span-2 lg:col-span-3">
        <div className="text-[11px] text-muted-foreground">容器镜像</div>
        <code className="mt-0.5 block break-all text-foreground">{text(binding.image) || '等待确认镜像'}</code>
      </div>
    </div>
    <section className="space-y-3 border-t pt-3.5" aria-labelledby="node-maintenance-actions">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <span id="node-maintenance-actions" className="text-xs font-medium text-muted-foreground mr-1">运维操作</span>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => check.mutate()}>{busy ? <LoaderCircle className="animate-spin" size={14} /> : <RefreshCw size={14} />}检查节点</Button>
          <Button size="sm" variant="outline" disabled={!enabled || busy} onClick={() => { setReconcileReason(''); setReconcileKey(generateIdempotencyKey()); reconcile.reset(); setReconcileOpen(true) }}><Users size={14} />同步用户权限</Button>
          <Button size="sm" variant="outline" disabled={registerAgent.isPending} onClick={() => registerAgent.mutate()}>{registerAgent.isPending ? '生成中…' : '重新生成注册码'}</Button>
          {currentNode && <NodeUpgradeButton node={currentNode} image={text(binding.image) || undefined} configDir={config.data.draft.config_dir} />}
          <RestartNodeButton config={config.data} />
        </div>
        <div className="flex flex-wrap items-center gap-2" aria-label="节点停用与移除">
          <Link to="/nodes/$nodeId" params={{ nodeId }} search={{ ...listSearch, node_view: 'tasks' }} className="text-xs text-primary hover:underline mr-1">管理任务</Link>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => { setLifecycleReason(''); setReconcileOnEnable(true); setLifecycleKey(generateIdempotencyKey()); toggleLifecycle.reset(); begin('lifecycle') }}>{enabled ? <PauseCircle size={14} /> : <PlayCircle size={14} />}{enabled ? '暂停节点' : '恢复启用'}</Button>
          {!enabled && <Button size="sm" variant="outline" className="text-destructive" disabled={busy} onClick={() => { setDeleteReason(''); setDeleteConfirm(''); setForceOffline(false); setDeleteKey(generateIdempotencyKey()); removeNode.reset(); begin('delete') }}><Trash2 size={14} />移除节点</Button>}
        </div>
      </div>
      {reconcileNotice && <div className="notice" role="status"><p>{reconcileNotice.reconciled_users > 0 ? <>已为 <strong>{reconcileNotice.reconciled_users}</strong> 位同分组活跃用户创建节点授权任务。<Link to="/operations" search={{}} className="underline ml-2">查看操作记录</Link></> : '本次未创建授权任务，请核对分组成员和可授权入口。'}</p></div>}
      {registerAgent.error && <p role="alert" className="field-error">{registerAgent.error.message}</p>}
      {agentRegistration && <div className="notice space-y-2"><p>单容器注册码有效期至 {formatTime(agentRegistration.expires_at, true)}</p>{agentRegistration.install_command ? <InstallCommand command={agentRegistration.install_command} /> : <code className="block break-all text-xs">{agentRegistration.registration_code}</code>}</div>}
      <JobState job={job.data} error={job.error ?? check.error} />
      {Array.isArray(last.checks) && (
        <Collapse
          size="small"
          key={job.data?.state === 'completed' ? jobId : 'saved'}
          defaultActiveKey={job.data?.state === 'completed' ? ['checks'] : []}
          items={[{
            key: 'checks',
            label: `查看检查结果（${last.checks.length} 项）`,
            children: (
              <div className="space-y-2">
                <p className="text-xs text-muted-foreground">{formatTime(text(last.checked_at))}{text(last.template_hash) && ` · 配置 ${text(last.template_hash).slice(0, 12)}`}</p>
                {last.checks.map((v, i) => {
                  const c = asRecord(v)
                  return <div key={i} className="rounded-lg bg-muted p-3 text-sm"><strong>{c.status === 'not_applicable' ? '不适用' : c.status === 'not_run' ? '未执行' : c.ok ? '通过' : '需处理'} · {text(c.name)}</strong><p className="text-muted-foreground mt-1">{text(c.message)}</p></div>
                })}
              </div>
            ),
          }]}
        />
      )}
    </section>
    <Dialog open={intent?.kind === 'edit'} onOpenChange={v => { if (!v && !save.isPending) cancel() }}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader><DialogTitle>编辑节点信息与月度配额</DialogTitle><DialogDescription>修改节点名称、所属分组与月流量配额。</DialogDescription></DialogHeader>
        {draft && <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (intent?.kind === 'edit' && !stale && !save.isPending) save.mutate(intent) }}>
          <div className="grid gap-4 sm:grid-cols-2">
            {([['name', '节点名称'], ['region', '地区代码'], ['location', '位置'], ['group_id', '节点组 ID'], ['group_name', '节点组名称']] as const).map(([key, label]) => {
              const readOnly = multiGroup && (key === 'group_id' || key === 'group_name')
              return <Field key={key} name={`edit-${key}`} label={label} value={draft[key]} readOnly={readOnly} hint={readOnly && key === 'group_id' ? '该节点已归属多个节点组，请在节点列表页「节点组管理」中调整成员关系' : undefined} onChange={value => { setDraft(d => d ? { ...d, [key]: value } : d); setMetadataKey(generateIdempotencyKey()) }} required />
            })}
            <Field name="edit-management-address" label="节点管理 IP" value={draft.connection.address} hint="可选；VPS 更换出口公网 IP 时可同步更新（若开启了 Agent 来源白名单需同步放行）。" onChange={value => { setDraft(d => d ? { ...d, connection: { ...d.connection, address: value } } : d); setMetadataKey(generateIdempotencyKey()) }} />
          </div>
          <div className="space-y-3 rounded-xl border p-4">
            <div>
              <h3 className="text-sm font-medium">公网地址与订阅双栈策略</h3>
              <p className="text-xs text-muted-foreground mt-1">支持同时维护主域名、IPv4 与 IPv6 地址；切换为 IPv4/IPv6 拆条或单栈接入时自动保留 TLS SNI，且复用同一用户凭据与流量统计。</p>
            </div>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field name="edit-public-host" label="公网主域名 / 地址" value={draft.public_host} placeholder="hk.example.com" hint="双栈模式默认使用的连接地址，也可作为 TLS 域名参考。" onChange={value => { setDraft(d => d ? { ...d, public_host: value } : d); setMetadataKey(generateIdempotencyKey()) }} />
              <div className="field">
                <Label>订阅地址模式</Label>
                <FilterSelect
                  label="选择订阅地址模式"
                  value={draft.subscription_address_mode || 'dual_stack'}
                  onChange={value => { setDraft(d => d ? { ...d, subscription_address_mode: value as Draft['subscription_address_mode'] } : d); setMetadataKey(generateIdempotencyKey()) }}
                  options={[...subscriptionAddressModeOptions]}
                />
                <p className="text-xs text-muted-foreground leading-5">中转覆盖（中转与别名）仍优先生效。</p>
              </div>
              <Field name="edit-public-ipv4" label="节点 IPv4 地址 / v4 域名" value={draft.public_ipv4 ?? ''} placeholder="203.0.113.10 或 v4.hk.example.com" onChange={value => { setDraft(d => d ? { ...d, public_ipv4: value } : d); setMetadataKey(generateIdempotencyKey()) }} />
              <Field name="edit-public-ipv6" label="节点 IPv6 地址 / v6 域名" value={draft.public_ipv6 ?? ''} placeholder="2001:db8::1 或 v6.hk.example.com" onChange={value => { setDraft(d => d ? { ...d, public_ipv6: value } : d); setMetadataKey(generateIdempotencyKey()) }} />
            </div>
          </div>
          <BillingEditor key={nodeId + String(intent?.version)} billing={billing} onChange={b => { setBilling(b); setMetadataKey(generateIdempotencyKey()) }} />
          {staleNotice}
          {save.error && <p role="alert" className="field-error">{save.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={save.isPending} onClick={cancel}>取消</Button><Button type="submit" disabled={stale || save.isPending}>保存信息</Button></DialogFooter>
        </form>}
      </DialogContent>
    </Dialog>
    <Dialog open={reconcileOpen} onOpenChange={v => { if (!reconcile.isPending) setReconcileOpen(v) }}>
      <DialogContent>
        <DialogHeader><DialogTitle>同步分组用户授权？</DialogTitle><DialogDescription>为分组「{config.data.draft.group_name || config.data.draft.group_id}」中尚未获取此节点权限的活跃用户自动补发密码并更新订阅，不影响已有连接。</DialogDescription></DialogHeader>
        <form className="space-y-4" onSubmit={e => { e.preventDefault(); reconcile.mutate() }}>
          <Field name="reconcile-reason" label="备注（可选）" placeholder="默认：同步分组用户节点授权" value={reconcileReason} onChange={v => { setReconcileReason(v); setReconcileKey(generateIdempotencyKey()) }} />
          {reconcile.error && <p role="alert" className="field-error">{reconcile.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={reconcile.isPending} onClick={() => setReconcileOpen(false)}>取消</Button><Button type="submit" disabled={reconcile.isPending}>{reconcile.isPending && <LoaderCircle className="animate-spin" />}确认同步</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
    <Dialog open={intent?.kind === 'lifecycle'} onOpenChange={v => { if (!v && !toggleLifecycle.isPending) cancel() }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{pausing ? `暂停节点「${intent?.name}」？` : `恢复启用「${intent?.name}」？`}</DialogTitle>
          <DialogDescription>{pausing ? '暂停后将从所有用户订阅中移除此节点，并清理该节点上的用户权限（离线节点在恢复后自动清理，历史流量保留）。' : '恢复后节点重新可用，可自动为同分组活跃用户补发权限。'}</DialogDescription>
        </DialogHeader>
        <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (intent?.kind === 'lifecycle' && !stale && !toggleLifecycle.isPending) toggleLifecycle.mutate(intent) }}>
          <Field name="lifecycle-reason" label={pausing ? '暂停原因' : '恢复原因'} placeholder={pausing ? '可选，默认：管理员暂停节点维护' : '可选，默认：节点恢复上线启用'} value={lifecycleReason} onChange={v => { setLifecycleReason(v); setLifecycleKey(generateIdempotencyKey()) }} />
          {!pausing && <label htmlFor="reconcile-on-enable" className="flex items-start gap-3 text-sm leading-6 cursor-pointer"><Checkbox id="reconcile-on-enable" checked={reconcileOnEnable} onCheckedChange={v => { setReconcileOnEnable(v === true); setLifecycleKey(generateIdempotencyKey()) }} className="mt-1" /><span>恢复后立即为同分组活跃用户同步授权</span></label>}
          {staleNotice}
          {toggleLifecycle.error && <p role="alert" className="field-error">{toggleLifecycle.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={toggleLifecycle.isPending} onClick={cancel}>取消</Button><Button type="submit" variant={pausing ? 'destructive' : 'default'} disabled={stale || toggleLifecycle.isPending}>{toggleLifecycle.isPending && <LoaderCircle className="animate-spin" />}{pausing ? '确认暂停节点' : '确认恢复启用'}</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
    <Dialog open={intent?.kind === 'delete'} onOpenChange={v => { if (!v && !removeNode.isPending) cancel() }}>
      <DialogContent>
        <DialogHeader><DialogTitle>移除已暂停节点「{intent?.name}」？</DialogTitle><DialogDescription>移除后无法恢复，将清理节点绑定与任务记录，历史流量与月账单保留。</DialogDescription></DialogHeader>
        <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (intent?.kind === 'delete' && !stale && !removeNode.isPending && deleteConfirm === '删除') removeNode.mutate(intent) }}>
          <Field name="delete-reason" label="移除原因（可选）" placeholder="默认：下线并移除节点" value={deleteReason} onChange={v => { setDeleteReason(v); setDeleteKey(generateIdempotencyKey()) }} />
          <Field name="delete-confirm" label="输入“删除”确认" required value={deleteConfirm} onChange={setDeleteConfirm} placeholder="删除" />
          <label htmlFor="force-offline-delete" className="flex items-start gap-3 text-sm leading-6 cursor-pointer"><Checkbox id="force-offline-delete" checked={forceOffline} onCheckedChange={v => { setForceOffline(v === true); setDeleteKey(generateIdempotencyKey()) }} className="mt-1" /><span>VPS 已永久销毁，强制移除离线节点</span></label>
          {staleNotice}
          {removeNode.error && <p role="alert" className="field-error">{removeNode.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={removeNode.isPending} onClick={cancel}>取消</Button><Button type="submit" variant="destructive" disabled={stale || removeNode.isPending || deleteConfirm !== '删除'}>{removeNode.isPending && <LoaderCircle className="animate-spin" />}确认移除</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
    <Dialog open={routesOpen} onOpenChange={v => { if (!saveRoutes.isPending) setRoutesOpen(v) }}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader><DialogTitle>订阅中转路由与标签覆盖</DialogTitle><DialogDescription>仅调整用户公开订阅里下发的显示名称、中转接入域名/IP 和端口，不修改 VPS 上的 sing-box 真实监听配置。</DialogDescription></DialogHeader>
        {routeDrafts === null || routesQuery.error ? <DataState loading={!routesQuery.error} error={routesQuery.error} retry={loadRoutes} /> : <form className="space-y-4" onSubmit={e => { e.preventDefault(); saveRoutes.mutate(routeDrafts) }}>
          <div className="space-y-3 max-h-80 overflow-y-auto pr-1">
            {routeDrafts.map((item, idx) => <div key={idx} className="rounded-lg border p-3 space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="w-52">
                  <FilterSelect
                    label="适用入口"
                    value={item.inbound_id}
                    onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, inbound_id: val } : r))}
                    options={[
                      { value: '*', label: '全部入口 (*)' },
                      ...(currentNode?.inbounds ?? []).filter(ib => ib.inbound_id).map(ib => ({ value: ib.inbound_id!, label: `${ib.tag} (${ib.protocol})` })),
                      ...(item.inbound_id !== '*' && !(currentNode?.inbounds ?? []).some(ib => ib.inbound_id === item.inbound_id) ? [{ value: item.inbound_id, label: item.inbound_id }] : []),
                    ]}
                  />
                </div>
                <Button type="button" variant="ghost" className="text-destructive" onClick={() => editRoutes(routeDrafts.filter((_, i) => i !== idx))}><Trash2 size={14} />删除</Button>
              </div>
              <div className="grid gap-3 sm:grid-cols-3">
                <Field name={`route-label-${idx}`} label="自定义节点名" value={item.route_label} placeholder="如 香港IEPL-01" hint="最多 60 字，不能包含 , ; [ ] =" onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, route_label: val } : r))} />
                <Field name={`route-server-${idx}`} label="中转覆盖地址" value={item.server_override} placeholder="cdn.example.com" onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, server_override: val } : r))} />
                <Field name={`route-port-${idx}`} label="覆盖端口 (0 不改)" type="number" value={String(item.port_override)} onChange={val => { const p = Math.min(65535, Math.max(0, Math.trunc(Number(val) || 0))); editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, port_override: p } : r)) }} />
              </div>
            </div>)}
            {!routeDrafts.length && <p className="text-sm text-muted-foreground">当前未配置路由覆盖，公开订阅默认使用节点直连地址和 &lt;节点ID&gt;-&lt;协议&gt; 命名。</p>}
          </div>
          <Button type="button" variant="outline" onClick={() => editRoutes([...routeDrafts, { inbound_id: '*', route_label: '', server_override: '', port_override: 0 }])}><Plus size={14} />新增覆盖规则</Button>
          {saveRoutes.error && <p role="alert" className="field-error">{saveRoutes.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={saveRoutes.isPending} onClick={() => setRoutesOpen(false)}>取消</Button><Button type="submit" disabled={saveRoutes.isPending}>{saveRoutes.isPending ? '保存并更新订阅…' : '保存路由并刷新订阅'}</Button></DialogFooter>
        </form>}
      </DialogContent>
    </Dialog>
  </section>
}
