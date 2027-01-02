import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Popconfirm } from 'antd'
import { Activity, CheckCircle2, ChevronDown, ChevronRight, LoaderCircle, Plus, RefreshCw, Search, Shield, ShieldAlert, UserMinus, UserPlus, Users } from '@/shared/ui/icons'
import type { Node, Schema } from '@/api/types'
import { api } from '@/api/client'
import { Input } from '@/shared/ui/input'
import { Button } from '@/shared/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/shared/ui/dialog'
import { DataTable, type DisplayColumn } from '@/shared/ui/data-table'
import { FilterSelect, Pagination } from '@/shared/ui/common'
import { addressFamilyLabel, collectFirewallRules, formatHostPort } from '@/shared/lib/firewall-hint'
import { formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { useNodeCommand } from '@/shared/lib/node-jobs'
import { compareProtocolInbounds, compareProtocolNames } from '@/shared/lib/protocol-sort'
import { compareSortValues, type SortDir, type SortState, type SortableValue } from '@/shared/lib/table-sort'
import { toast } from '@/shared/lib/toast'
import { FirewallHintBox } from '@/shared/ui/firewall-hint-box'
import { InboundUsersModal } from './inbound-users-modal'
import { ProtocolEditor } from './protocol-editor'
import { EndpointLatencyBadge } from '@/shared/ui/latency-badge'

type Item = Schema['ProtocolItem']
const itemKey = (i: Item) => i.inbound_id ?? i.tag

export function NodeProtocols({ node }: { node: Node }) {
  const client = useQueryClient()
  const [q, setQ] = useState(''), [protocol, setProtocol] = useState('all'), [selectedPage, setPage] = useState(1), [key, setKey] = useState(() => generateIdempotencyKey())
  const [colSort, setColSort] = useState<SortState | null>(null)
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [editor, setEditor] = useState<{ config: Schema['NodeConfiguration']; action: Schema['ProtocolChange']['action']; item?: Item } | null>(null)
  const [usersModalItem, setUsersModalItem] = useState<Item | null>(null)
  const [firewallOpen, setFirewallOpen] = useState(false)
  const config = useQuery({ queryKey: ['node-config', node.id], queryFn: ({ signal }) => api.nodeConfig(node.id, signal) }), { submit, job, busy, unreadId } = useNodeCommand(node.id)
  const probeMutation = useMutation({
    mutationFn: () => api.probeNodeEndpoints(node.id, generateIdempotencyKey()),
    onSuccess: async res => {
      const reachable = res.entries.filter(e => e.status === 'ok' && e.reachable).length
      const probedTotal = res.entries.filter(e => e.status !== 'udp_skipped').length
      if (probedTotal > 0 && reachable === probedTotal) toast.success(`入口延迟巡检完成：${reachable}/${probedTotal} 个入口可达`)
      else if (probedTotal > 0) toast.warning(`入口延迟巡检完成：${reachable}/${probedTotal} 个入口可达，请展开异常入口查看实际拨号地址与防火墙放行命令`)
      else if (res.entries.length > 0) toast.info(`当前仅有 ${res.entries.length} 个混淆 UDP 入口（已跳过测速）`)
      else toast.warning('未发现可测速的代理入口，请先点击「读取协议配置」并核对节点公网地址')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node', node.id] }),
        client.invalidateQueries({ queryKey: ['node-probe-history', node.id] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['node-config', node.id] }),
      ])
    },
    onError: error => {
      toast.error(error.message)
    },
  })
  const quickRemoveUser = useMutation({
    mutationFn: ({ inboundId, userId, tag }: { inboundId: string; userId: string; tag: string }) =>
      api.updateInboundUsers(node.id, inboundId, { remove_user_ids: [userId], reason: `从协议 ${tag} 移除授权用户` }, generateIdempotencyKey()),
    onSuccess: async (_, vars) => {
      toast.success(`已从协议「${vars.tag}」移除该用户`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-config', node.id] }),
        client.invalidateQueries({ queryKey: ['node', node.id] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['user'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
    },
    onError: error => {
      toast.error(error.message)
    },
  })
  const catalog = config.data?.protocol_catalog
  const items: Item[] = catalog?.items ?? node.inbounds.filter(i => i.active).map(i => ({ tag: i.tag, protocol: i.protocol, port: i.port, listen: '', enabled: true, managed: false, user_count: 0, tls: false, method: '', target_host: '', target_port: 0 }))
  const current = items.filter(i => i.enabled), protocols = [...new Set(items.map(i => i.protocol))].sort(compareProtocolNames)
  const status = (i: Item) => i.retirement ? '正在下线清理' : i.enabled ? '已启用' : '已停用'
  const unavailable = (i: Item) => {
    if (!catalog) return '等待协议清单同步'
    if (!i.enabled || i.retirement) return status(i)
    if (i.protocol === 'direct') return '转发入口不支持用户授权'
    if (node.config_external_drift) return '节点配置尚未同步'
    if (i.managed && i.inbound_id) return ''
    if (['anytls', 'tuic', 'hysteria2'].includes(i.protocol) && !i.tls) return '协议需要启用 TLS'
    if (!['anytls', 'tuic', 'trojan', 'hysteria2', 'vless', 'vmess', 'shadowsocks'].includes(i.protocol)) return '该协议不支持用户授权'
    if (!config.data?.draft.public_host && !config.data?.draft.public_ipv4 && !config.data?.draft.public_ipv6) return '缺少节点公网地址'
    if (i.protocol === 'shadowsocks') return '单密码 Shadowsocks 需改为多用户配置（users 数组）或 2022 协议'
    return '点击「刷新协议配置」后即可授权用户'
  }
  const canManageUsers = (i: Item) => !unavailable(i)
  const toSortable = (i: Item) => ({
    tag: i.tag,
    protocol: i.protocol,
    port: i.port,
    enabled: i.enabled,
    retiring: Boolean(i.retirement),
    manageable: catalog ? canManageUsers(i) : undefined,
  })
  const sortGetters: Record<string, (i: Item) => SortableValue> = {
    tag: i => i.tag,
    protocol: i => i.protocol,
    port: i => i.port,
    users: i => i.managed_users?.length ?? 0,
    status: i => status(i),
  }
  const handleColumnSort = (column: string, defaultDir: SortDir) => {
    setColSort(prev => {
      if (!prev || prev.key !== column) return { key: column, dir: defaultDir }
      if (prev.dir === defaultDir) return { key: column, dir: defaultDir === 'asc' ? 'desc' : 'asc' }
      return null
    })
    setPage(1)
  }
  const defaultRows = items
    .filter(i => (protocol === 'all' || i.protocol === protocol) && `${i.tag} ${i.protocol} ${i.port}`.toLowerCase().includes(q.trim().toLowerCase()))
    .sort((a, b) => compareProtocolInbounds(toSortable(a), toSortable(b)))
  const rows = colSort && sortGetters[colSort.key]
    ? [...defaultRows].sort((a, b) => {
      const getter = sortGetters[colSort.key]
      const diff = compareSortValues(getter(a), getter(b))
      if (diff !== 0) return diff * (colSort.dir === 'asc' ? 1 : -1)
      return compareProtocolInbounds(toSortable(a), toSortable(b))
    })
    : defaultRows
  const page = Math.min(selectedPage, Math.max(1, Math.ceil(rows.length / 10))), visible = rows.slice((page - 1) * 10, page * 10)
  const known = !!node.quality.sampled_at || !!catalog
  const selected = rows.find(i => itemKey(i) === selectedId) ?? null
  const toggleSelected = (i: Item) => setSelectedId(prev => prev === itemKey(i) ? null : itemKey(i))
  const begin = (action: Schema['ProtocolChange']['action'], item?: Item) => {
    if (!config.error && config.data?.protocol_catalog) setEditor({ config: config.data, action, item })
  }
  const localCountOf = (i: Item) => i.local_users?.length ?? 0
  const stale = !!editor && !!config.error
  const loadProtocols = () => submit.mutate(
    { key, input: { kind: 'protocols', draft: config.data!.draft, expected_version: config.data!.version, inspection_id: '' } },
    { onSuccess: () => setKey(generateIdempotencyKey()) },
  )
  const probeEntries = node.endpoint_probe?.entries ?? []
  const matchProbe = (i: Item) => probeEntries.find(e => (i.inbound_id && e.inbound_id === i.inbound_id) || e.tag === i.tag)
  const userSummary = (i: Item) => {
    const managedCount = i.managed_users?.length ?? 0
    if (!catalog) return <span className="text-xs text-muted-foreground">—</span>
    if (i.enabled && !i.retirement && !canManageUsers(i)) {
      return <span className="text-xs text-muted-foreground">{unavailable(i)}</span>
    }
    return <span className="text-xs numeric">{managedCount > 0 ? `${managedCount} 位` : '0 位'}</span>
  }
  const actions = (i: Item) => <div className="flex flex-wrap gap-2" onClick={e => e.stopPropagation()}>
    {canManageUsers(i) && (
      <Button variant="secondary" size="sm" disabled={!!config.error || busy || node.enabled === false} onClick={() => setUsersModalItem(i)}>
        <UserPlus size={14} />管理用户{(i.managed_users?.length ?? 0) > 0 ? ` (${i.managed_users!.length})` : ''}
      </Button>
    )}
    <Button variant="ghost" size="sm" onClick={() => toggleSelected(i)}>{selectedId === itemKey(i) ? '收起' : '详情'}</Button>
    <Button variant="outline" size="sm" title={!catalog ? '请先点击「读取协议配置」同步后即可编辑' : undefined} disabled={!catalog || !!config.error || busy || !!i.retirement} onClick={() => begin('edit', i)}>编辑</Button>
    <Button variant="outline" size="sm" title={!catalog ? '请先点击「读取协议配置」同步后即可操作' : i.referenced ? '路由规则正在引用此入口' : undefined} disabled={!catalog || !!config.error || busy || !!i.retirement || i.referenced} onClick={() => begin(i.enabled ? 'disable' : 'enable', i)}>{i.enabled ? '停用' : '启用'}</Button>
    <Button variant="ghost" size="sm" className="text-destructive" title={!catalog ? '请先点击「读取协议配置」同步后即可删除' : i.referenced ? '路由规则正在引用此入口' : undefined} disabled={!catalog || !!config.error || busy || !!i.retirement || i.referenced} onClick={() => begin('delete', i)}>删除</Button>
  </div>
  const columns: DisplayColumn<Item>[] = [
    { id: 'tag', label: '入口标签', defaultSortDir: 'asc', sortValue: sortGetters.tag, render: i => <span className="inline-flex items-center gap-1.5">{selectedId === itemKey(i) ? <ChevronDown size={14} className="text-muted-foreground shrink-0" /> : <ChevronRight size={14} className="text-muted-foreground shrink-0" />}<code className="break-all">{i.tag}</code></span> },
    { id: 'protocol', label: '协议', defaultSortDir: 'asc', sortValue: sortGetters.protocol, render: i => <span className="protocol-tag">{i.protocol.toUpperCase()}</span> },
    { id: 'port', label: '监听', defaultSortDir: 'asc', sortValue: sortGetters.port, render: i => <span className="numeric break-all">{i.listen && `${i.listen} : `}{i.port || '—'}</span> },
    { id: 'users', label: '授权用户', sortValue: sortGetters.users, render: userSummary },
    { id: 'status', label: '状态 / 延迟', defaultSortDir: 'asc', sortValue: sortGetters.status, render: i => <div className="space-y-1"><div className="flex flex-wrap items-center gap-1.5"><span className="protocol-tag">{status(i)}</span><EndpointLatencyBadge entry={matchProbe(i)} checkedAt={node.endpoint_probe?.checked_at} /></div>{i.retirement && <p className="text-xs text-muted-foreground">{formatTime(i.retirement.created_at)} · {i.retirement.message}</p>}</div> },
    { id: 'actions', label: '管理操作', render: actions },
  ]
  const protocolJob = !unreadId && job.data && ['protocols', 'protocol_change'].includes(job.data.kind) ? job.data : null
  const selectedHasLocal = selected ? localCountOf(selected) > 0 : false
  const selectedProbe = selected ? matchProbe(selected) : undefined
  const selectedProbeFailed = !!selectedProbe && (selectedProbe.status === 'error' || (selectedProbe.status !== 'udp_skipped' && !selectedProbe.reachable))
  const allEnabledFirewallRules = useMemo(
    () => collectFirewallRules(current.map(i => ({ protocol: i.protocol, port: i.port, listen: i.listen, tag: i.tag }))),
    [current],
  )

  return <section className="panel overflow-hidden" aria-labelledby="node-protocols-heading">
    <div className="p-4 sm:p-6 space-y-4 sm:space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 id="node-protocols-heading">协议入口</h2>
          <p className="text-sm text-muted-foreground mt-1.5">{known ? `当前启用 ${current.length} 个入口（${protocols.length} 种协议）` : '尚未收到节点协议列表。'}{catalog && items.length > current.length ? `，已停用 ${items.length - current.length} 个。` : known ? '。' : ''}</p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant={catalog ? 'outline' : 'default'} disabled={!config.data || busy} onClick={loadProtocols}><RefreshCw size={14} className={busy ? 'animate-spin' : ''} />{unreadId ? '状态待确认' : busy ? '正在同步…' : catalog ? '刷新协议配置' : '读取协议配置'}</Button>
          <Button size="sm" variant="outline" disabled={probeMutation.isPending || (!current.length && !node.inbounds.length)} onClick={() => probeMutation.mutate()}><Activity size={14} className={probeMutation.isPending ? 'animate-pulse' : ''} />{probeMutation.isPending ? '巡检中…' : '延迟巡检'}</Button>
          <Button size="sm" variant="outline" disabled={!allEnabledFirewallRules.length} onClick={() => setFirewallOpen(true)}><Shield size={14} />放行命令</Button>
          <Button size="sm" variant={catalog ? 'default' : 'outline'} disabled={!catalog || !!config.error || busy} onClick={() => begin('create')}><Plus size={14} />新增协议入口</Button>
        </div>
      </div>
      {!catalog && <div className="notice flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm">当前仅展示基础运行入口；读取完整协议清单后即可编辑、停用、删除原版配置入口或分配用户。</p>
        <Button size="sm" disabled={!config.data || busy} onClick={loadProtocols}><RefreshCw size={14} className={busy ? 'animate-spin' : ''} />立即读取协议配置</Button>
      </div>}
      {catalog && <p className="text-xs text-muted-foreground tabular-nums">同步于 {formatTime(catalog.checked_at, true)}{node.endpoint_probe?.checked_at ? ` · 巡检于 ${formatTime(node.endpoint_probe.checked_at, true)}` : ''} · 代理入口默认进入可用订阅列表，点「管理用户」即可分配。</p>}
      {(submit.error || config.error) && <p role="alert" className="field-error">{submit.error?.message ?? config.error?.message}</p>}
      {protocolJob && <div role={protocolJob.state === 'failed' ? 'alert' : 'status'} className={`notice flex flex-wrap items-center justify-between gap-2 text-sm ${protocolJob.state === 'failed' ? 'notice-warning text-destructive' : ''}`}>
        <div className="flex items-center gap-2">
          {['queued', 'running'].includes(protocolJob.state) ? <LoaderCircle size={15} className="animate-spin shrink-0" /> : protocolJob.state === 'completed' ? <CheckCircle2 size={15} className="text-success shrink-0" /> : null}
          <span>{protocolJob.state === 'completed'
            ? (protocolJob.kind === 'protocols' ? '协议配置已同步，现在可以新增、编辑或直接分配用户。' : '协议变更已生效，请确认 VPS 防火墙（IPv4/IPv6）与云安全组已放行对应端口。')
            : protocolJob.state === 'failed'
              ? (protocolJob.message || '执行失败，请检查节点连接或前往「管理任务」查看原因。')
              : (protocolJob.message || '正在向节点下发并验证配置，请稍候…')}</span>
        </div>
        {protocolJob.state === 'completed' && protocolJob.kind === 'protocol_change' && (
          <div className="flex flex-wrap gap-1.5">
            {allEnabledFirewallRules.length > 0 && (
              <Button size="sm" variant="outline" className="h-7 text-xs" onClick={() => setFirewallOpen(true)}><Shield size={12} />查看放行命令</Button>
            )}
            <Button size="sm" variant="outline" className="h-7 text-xs" disabled={probeMutation.isPending} onClick={() => probeMutation.mutate()}><Activity size={12} />立即巡检</Button>
          </div>
        )}
      </div>}
      <div className="flex flex-wrap items-center gap-3"><div className="relative grow basis-48"><Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" size={16} /><Input className="pl-9 h-10" aria-label="搜索协议入口" placeholder="搜索入口标签、协议或端口" value={q} onChange={e => { setQ(e.target.value); setPage(1) }} /></div><div className="grow sm:grow-0 basis-40"><FilterSelect label="入口协议类型" value={protocol} onChange={v => { setProtocol(v); setPage(1) }} options={[{ value: 'all', label: '全部协议' }, ...protocols.map(p => ({ value: p, label: p.toUpperCase() }))]} /></div>{colSort && <Button variant="ghost" className="h-10" onClick={() => { setColSort(null); setPage(1) }}>恢复默认排序</Button>}{(q || protocol !== 'all') && <Button variant="ghost" className="h-10" onClick={() => { setQ(''); setProtocol('all'); setPage(1) }}>清除筛选</Button>}</div>
    </div>
    {rows.length ? <>
      <div className="desktop-table"><DataTable data={visible} columns={columns} rowId={itemKey} selectedRowId={selectedId} onRowClick={toggleSelected} sort={colSort} onSort={handleColumnSort} /></div>
      <div className="mobile-cards">{visible.map(i => <article className={`mobile-record ${selectedId === itemKey(i) ? 'ring-1 ring-primary' : ''}`} key={itemKey(i)}><div className="flex flex-wrap justify-between gap-2"><code className="break-all font-medium">{i.tag}</code><div className="flex items-center gap-1.5"><EndpointLatencyBadge entry={matchProbe(i)} checkedAt={node.endpoint_probe?.checked_at} /><span className="protocol-tag">{status(i)}</span></div></div><div className="record-metrics"><span className="protocol-tag">{i.protocol.toUpperCase()}</span><span>监听端口 <strong>{i.port || '—'}</strong></span><span>授权用户 {userSummary(i)}</span></div>{actions(i)}</article>)}</div>
      {selected && <div className="border-t bg-muted/25 p-4 sm:p-5 space-y-4" aria-label="选中协议入口详情">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">入口详情：<code>{selected.tag}</code></h3>
              <span className="protocol-tag">{selected.protocol.toUpperCase()}</span>
              {selected.tls && <span className="protocol-tag">TLS</span>}
              {selected.method && <span className="protocol-tag">{selected.method}</span>}
              <EndpointLatencyBadge entry={matchProbe(selected)} checkedAt={node.endpoint_probe?.checked_at} />
            </div>
            <p className="text-xs text-muted-foreground">
              监听 <code>{selected.listen || '—'}:{selected.port || '—'}</code>
              {selected.inbound_id ? <> · 入口 ID <code>{selected.inbound_id}</code></> : null}
              {selected.target_host ? <> · 转发目标 <code>{selected.target_host}:{selected.target_port}</code></> : null}
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            {canManageUsers(selected) && <Button size="sm" disabled={!!config.error || busy || node.enabled === false} onClick={() => setUsersModalItem(selected)}><UserPlus size={14} />添加 / 管理用户</Button>}
            <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!selected.retirement} onClick={() => begin('edit', selected)}>编辑此入口</Button>
            <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!selected.retirement || selected.referenced} onClick={() => begin(selected.enabled ? 'disable' : 'enable', selected)}>{selected.enabled ? '停用' : '启用'}</Button>
            <Button variant="ghost" size="sm" onClick={() => setSelectedId(null)}>关闭详情</Button>
          </div>
        </div>
        {selectedProbeFailed && selectedProbe && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/30 bg-destructive/[0.05] px-3 py-2 text-xs">
            <div className="flex items-start gap-2 text-destructive">
              <ShieldAlert size={14} className="mt-0.5 shrink-0" />
              <span>
                最近巡检实际拨号 <code className="font-mono text-foreground">{formatHostPort(selectedProbe.server, selectedProbe.port)}</code>
                {' '}（{addressFamilyLabel(selectedProbe.server) || '地址'} {selectedProbe.transport.toUpperCase()}）不可达
                {selectedProbe.error ? `：${selectedProbe.error}` : ''}。请检查 VPS 对应协议栈防火墙放行，或在下方「节点管理 → 编辑信息」核对公网主地址。
              </span>
            </div>
            {allEnabledFirewallRules.length > 0 && (
              <Button size="sm" variant="outline" className="h-7 text-xs shrink-0" onClick={() => setFirewallOpen(true)}>
                <Shield size={12} />查看放行命令
              </Button>
            )}
          </div>
        )}
        <div className={`grid gap-4 ${selectedHasLocal ? 'md:grid-cols-2' : ''}`}>
          <div className="rounded-lg border bg-background p-4 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-sm font-medium"><Users size={15} />已授权用户 ({selected.managed_users?.length ?? 0})</div>
              {canManageUsers(selected) ? (
                <Button size="sm" variant="outline" disabled={!!config.error || busy || node.enabled === false} onClick={() => setUsersModalItem(selected)}>
                  <UserPlus size={13} />管理用户
                </Button>
              ) : (
                <Link to="/users" search={{}} className="text-xs text-primary underline underline-offset-4">管理用户</Link>
              )}
            </div>
            {selected.managed_users && selected.managed_users.length > 0 ? <ul className="space-y-1.5 text-xs">
              {selected.managed_users.map(u => <li key={u.id} className="flex items-center justify-between gap-2 rounded border px-2.5 py-1.5">
                <Link to="/users/$userId" params={{ userId: u.id }} search={{}} className="font-medium break-all text-foreground hover:text-primary hover:underline">
                  {u.display_name} <code className="text-muted-foreground font-normal">{u.id}</code>
                </Link>
                <div className="flex items-center gap-1.5 shrink-0">
                  <span className="protocol-tag">{u.status === 'active' ? '正常' : u.status === 'disabled' ? '已禁用' : u.status}</span>
                  {canManageUsers(selected) && (
                    <Popconfirm
                      title={`确认从「${selected.tag}」移除「${u.display_name}」？`}
                      description="仅撤销此协议入口的访问密码，不影响该用户的其他节点和协议。"
                      okText="确认移除"
                      cancelText="取消"
                      onConfirm={() => quickRemoveUser.mutate({ inboundId: selected.inbound_id!, userId: u.id, tag: selected.tag })}
                    >
                      <Button variant="ghost" size="sm" className="h-7 px-2 text-xs text-destructive" disabled={quickRemoveUser.isPending || node.enabled === false} aria-label={`移除用户 ${u.display_name}`}>
                        <UserMinus size={13} />移除
                      </Button>
                    </Popconfirm>
                  )}
                </div>
              </li>)}
            </ul> : <p className="text-xs text-muted-foreground">{unavailable(selected) || '当前 0 位授权用户，点右上角「管理用户」可直接勾选或新建用户。'}</p>}
          </div>
          {selectedHasLocal && (
            <div className="rounded-lg border bg-background p-4 space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-1.5 text-sm font-medium"><Users size={15} />配置文件静态账号 ({localCountOf(selected)})</div>
                <span className="text-[11px] text-muted-foreground">保留原配置 · 只读展示</span>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {(selected.local_users ?? []).map(name => <code key={name} className="rounded border bg-muted/40 px-2 py-1 text-xs">{name}</code>)}
              </div>
            </div>
          )}
        </div>
      </div>}
      <Pagination data={{ page, page_size: 10, total: rows.length }} onChange={next => setPage(next.page ?? 1)} />
    </> : <p role="status" className="px-5 pb-6 text-sm text-muted-foreground">{items.length ? '没有匹配筛选条件的协议入口。' : '当前节点暂无协议入口，点击「新增协议入口」即可创建。'}</p>}
    {editor && <ProtocolEditor key={`${editor.action}:${editor.item?.tag ?? 'new'}`} config={config.data?.protocol_catalog ? config.data : editor.config} action={editor.action} item={editor.item} stale={stale} onClose={() => setEditor(null)} />}
    <Dialog open={firewallOpen} onOpenChange={setFirewallOpen}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>节点端口防火墙放行命令</DialogTitle>
          <DialogDescription>汇总「{node.name}」当前全部 {current.length} 个已启用入口的监听端口与协议（已自动合并去重），复制后在 VPS 终端执行。</DialogDescription>
        </DialogHeader>
        <FirewallHintBox rules={allEnabledFirewallRules} mode="panel" title={`共 ${allEnabledFirewallRules.length} 个端口`} />
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => setFirewallOpen(false)}>关闭</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
    <InboundUsersModal
      key={usersModalItem ? `${node.id}:${itemKey(usersModalItem)}:${usersModalItem.managed_users?.length ?? 0}` : 'closed'}
      node={node}
      item={usersModalItem}
      open={!!usersModalItem}
      onClose={() => setUsersModalItem(null)}
    />
  </section>
}
