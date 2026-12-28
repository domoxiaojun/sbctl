import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Alert, Button as AntButton, Popconfirm } from 'antd'
import { Activity, CheckCircle2, ChevronDown, ChevronRight, Layers, LoaderCircle, Plus, RefreshCw, Search, Sparkles, UserMinus, UserPlus, Users } from 'lucide-react'
import type { Node, Schema } from '@/api/types'
import { api } from '@/api/client'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { DataTable, type DisplayColumn } from './data-table'
import { FilterSelect, Pagination } from './common'
import { formatBytes, formatTime } from '@/lib/format'
import { useNodeCommand } from '@/lib/node-jobs'
import { toast } from '@/lib/toast'
import { InboundUsersModal } from './inbound-users-modal'
import { InboundUpgradeModal } from './inbound-upgrade-modal'
import { ProtocolEditor } from './protocol-editor'
import { BatchJoinProtocolsModal } from './batch-join-protocols-modal'
import { EndpointLatencyBadge } from './latency-badge'

type Item = Schema['ProtocolItem']
const itemKey = (i: Item) => i.inbound_id ?? i.tag

export function NodeProtocols({ node }: { node: Node }) {
  const client = useQueryClient()
  const [q, setQ] = useState(''), [protocol, setProtocol] = useState('all'), [selectedPage, setPage] = useState(1), [key, setKey] = useState(() => crypto.randomUUID())
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [editor, setEditor] = useState<{ config: Schema['NodeConfiguration']; action: Schema['ProtocolChange']['action']; item?: Item; initialJoinSubscription?: boolean } | null>(null)
  const [usersModalItem, setUsersModalItem] = useState<Item | null>(null)
  const [upgradeModalKey, setUpgradeModalKey] = useState<string | null>(null)
  const [batchJoinOpen, setBatchJoinOpen] = useState(false)
  const config = useQuery({ queryKey: ['node-config', node.id], queryFn: ({ signal }) => api.nodeConfig(node.id, signal) }), { submit, job, busy, unreadId } = useNodeCommand(node.id)
  const probeMutation = useMutation({
    mutationFn: () => api.probeNodeEndpoints(node.id, crypto.randomUUID()),
    onSuccess: async res => {
      const reachable = res.entries.filter(e => e.status === 'ok' && e.reachable).length
      const tcpTotal = res.entries.filter(e => e.status !== 'udp_skipped').length
      if (tcpTotal > 0) toast.success(`入口延迟巡检完成：${reachable}/${tcpTotal} 个 TCP 入口可达`)
      else if (res.entries.length > 0) toast.info(`当前仅有 ${res.entries.length} 个 UDP 入口（跳过 TCP 测速）`)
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
      api.updateInboundUsers(node.id, inboundId, { remove_user_ids: [userId], reason: `从协议 ${tag} 移除授权用户` }, crypto.randomUUID()),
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
  const current = items.filter(i => i.enabled), protocols = [...new Set(items.map(i => i.protocol))].sort()
  const rows = items.filter(i => (protocol === 'all' || i.protocol === protocol) && `${i.tag} ${i.protocol} ${i.port}`.toLowerCase().includes(q.trim().toLowerCase())).sort((a, b) => a.protocol.localeCompare(b.protocol) || a.port - b.port || a.tag.localeCompare(b.tag))
  const page = Math.min(selectedPage, Math.max(1, Math.ceil(rows.length / 10))), visible = rows.slice((page - 1) * 10, page * 10)
  const known = !!node.quality.sampled_at || !!catalog
  const selected = rows.find(i => itemKey(i) === selectedId) ?? null
  const toggleSelected = (i: Item) => setSelectedId(prev => prev === itemKey(i) ? null : itemKey(i))
  const status = (i: Item) => i.retirement ? '正在下线清理' : i.enabled ? '已启用' : '已停用'
  const begin = (action: Schema['ProtocolChange']['action'], item?: Item, initialJoinSubscription = false) => {
    if (!config.error && config.data?.protocol_catalog) setEditor({ config: config.data, action, item, initialJoinSubscription })
  }
  const canJoinSubscription = (i: Item) => i.enabled && !i.managed && !i.retirement &&
    (['anytls', 'tuic', 'trojan', 'hysteria2', 'vless'].includes(i.protocol) ? i.tls : ['vmess', 'shadowsocks'].includes(i.protocol))
  const canManageUsers = (i: Item) => !!catalog && i.enabled && i.managed && !!i.inbound_id && !i.retirement
  const canUpgradeLocal = (i: Item) => !!catalog && i.enabled && !i.retirement && (
    (i.upgrade_capability && i.upgrade_capability !== 'none') ||
    (i.local_entries?.length ?? i.local_users?.length ?? 0) > 0
  )
  const localUpgradeCount = (i: Item) => i.local_entries?.length ?? i.local_users?.length ?? 0
  const upgradeModalItem = upgradeModalKey ? items.find(i => itemKey(i) === upgradeModalKey) ?? null : null
  const joinableItems = catalog ? items.filter(canJoinSubscription) : []
  const joinableCount = joinableItems.length
  const localUpgradeItems = catalog ? items.filter(i => canUpgradeLocal(i) && localUpgradeCount(i) > 0) : []
  const stale = !!editor && (!!config.error || editor.config.version !== config.data?.version ||
    editor.config.protocol_catalog?.hash !== catalog?.hash)
  const loadProtocols = () => submit.mutate(
    { key, input: { kind: 'protocols', draft: config.data!.draft, expected_version: config.data!.version, inspection_id: '' } },
    { onSuccess: () => setKey(crypto.randomUUID()) },
  )
  const probeEntries = node.endpoint_probe?.entries ?? []
  const matchProbe = (i: Item) => probeEntries.find(e => (i.inbound_id && e.inbound_id === i.inbound_id) || e.tag === i.tag)
  const userSummary = (i: Item) => {
    const managedCount = i.managed_users?.length ?? 0
    const localCount = i.local_users?.length ?? 0
    if (!catalog) return <span className="text-xs text-muted-foreground">—</span>
    if (managedCount === 0 && localCount === 0 && i.user_count === 0) return <span className="text-xs text-muted-foreground">0</span>
    return <span className="text-xs numeric">{managedCount > 0 ? `订阅 ${managedCount}` : ''}{managedCount > 0 && localCount > 0 ? ' · ' : ''}{localCount > 0 ? `本地 ${localCount}` : ''}{managedCount === 0 && localCount === 0 ? `${i.user_count} 位` : ''}</span>
  }
  const actions = (i: Item) => <div className="flex flex-wrap gap-2" onClick={e => e.stopPropagation()}>
    {canManageUsers(i) && <Button variant="secondary" size="sm" disabled={!!config.error || busy || node.enabled === false} onClick={() => setUsersModalItem(i)}><UserPlus size={14} />管理用户{(i.managed_users?.length ?? 0) > 0 ? ` (${i.managed_users!.length})` : ''}</Button>}
    {canUpgradeLocal(i) && localUpgradeCount(i) > 0 && <Button variant="secondary" size="sm" disabled={!!config.error || busy || node.enabled === false} onClick={() => setUpgradeModalKey(itemKey(i))}><Sparkles size={14} />升级为用户级 ({localUpgradeCount(i)})</Button>}
    {catalog && canJoinSubscription(i) && <Button variant="secondary" size="sm" disabled={!!config.error || busy} onClick={() => begin('edit', i, true)}>加入订阅</Button>}
    <Button variant="ghost" size="sm" onClick={() => toggleSelected(i)}>{selectedId === itemKey(i) ? '收起' : '详情'}</Button>
    <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!i.retirement} onClick={() => begin('edit', i)}>编辑</Button>
    <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!i.retirement || i.referenced} onClick={() => begin(i.enabled ? 'disable' : 'enable', i)}>{i.enabled ? '停用' : '启用'}</Button>
    <Button variant="ghost" size="sm" className="text-destructive" disabled={!catalog || !!config.error || busy || !!i.retirement || i.referenced} onClick={() => begin('delete', i)}>删除</Button>
  </div>
  const columns: DisplayColumn<Item>[] = [
    { id: 'tag', label: '入口标签', defaultSortDir: 'asc', sortValue: i => i.tag, render: i => <span className="inline-flex items-center gap-1.5">{selectedId === itemKey(i) ? <ChevronDown size={14} className="text-muted-foreground shrink-0" /> : <ChevronRight size={14} className="text-muted-foreground shrink-0" />}<code className="break-all">{i.tag}</code>{i.managed && <span className="protocol-tag">已加入订阅</span>}</span> },
    { id: 'protocol', label: '协议', defaultSortDir: 'asc', sortValue: i => i.protocol, render: i => <span className="protocol-tag">{i.protocol.toUpperCase()}</span> },
    { id: 'port', label: '监听', defaultSortDir: 'asc', sortValue: i => i.port, render: i => <span className="numeric break-all">{i.listen && `${i.listen} : `}{i.port || '—'}</span> },
    { id: 'users', label: '关联用户', sortValue: i => (i.managed_users?.length ?? 0) + (i.local_users?.length ?? 0) || i.user_count, render: userSummary },
    { id: 'status', label: '状态 / 延迟', defaultSortDir: 'asc', sortValue: i => status(i), render: i => <div className="space-y-1"><div className="flex flex-wrap items-center gap-1.5"><span className="protocol-tag">{status(i)}</span><EndpointLatencyBadge entry={matchProbe(i)} checkedAt={node.endpoint_probe?.checked_at} /></div>{i.retirement && <p className="text-xs text-muted-foreground">{formatTime(i.retirement.created_at)} · {i.retirement.message}</p>}{i.managed && !i.retirement && <p className="text-xs text-muted-foreground">{i.probe_state === 'passed' ? '连通性检测通过' : '未检测连通性'}</p>}</div> },
    { id: 'actions', label: '管理操作', render: actions },
  ]
  const protocolJob = !unreadId && job.data && ['protocols', 'protocol_change', 'verify_inbounds'].includes(job.data.kind) ? job.data : null
  return <section className="panel overflow-hidden" aria-labelledby="node-protocols-heading">
    <div className="p-5 sm:p-6 space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 id="node-protocols-heading">协议入口</h2>
          <p className="text-sm text-muted-foreground mt-1.5">{known ? `当前启用 ${current.length} 个入口（${protocols.length} 种协议）` : '尚未收到节点协议列表。'}{catalog && items.length > current.length ? `，已停用 ${items.length - current.length} 个。` : known ? '。' : ''}</p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant={catalog ? 'outline' : 'default'} disabled={!config.data || busy} onClick={loadProtocols}><RefreshCw size={16} className={busy ? 'animate-spin' : ''} />{unreadId ? '回执待核对' : busy ? '正在同步…' : catalog ? '刷新协议配置' : '读取协议配置'}</Button>
          <Button variant="outline" disabled={probeMutation.isPending || (!current.length && !node.inbounds.length)} onClick={() => probeMutation.mutate()}><Activity size={15} className={probeMutation.isPending ? 'animate-pulse' : ''} />{probeMutation.isPending ? '巡检中…' : '延迟巡检'}</Button>
          <Button variant="outline" disabled={!config.data || busy || !current.some(i => i.managed)} onClick={() => submit.mutate({ key, input: { kind: 'verify_inbounds', draft: config.data!.draft, expected_version: config.data!.version, inspection_id: '' } }, { onSuccess: () => setKey(crypto.randomUUID()) })}>连通性检测</Button>
          {catalog && joinableCount > 0 && (
            <Button variant="secondary" disabled={!!config.error || busy} onClick={() => setBatchJoinOpen(true)}>
              <Layers size={15} />批量加入订阅 ({joinableCount})
            </Button>
          )}
          <Button variant={catalog ? 'default' : 'outline'} disabled={!catalog || !!config.error || busy} onClick={() => begin('create')}><Plus size={16} />新增协议入口</Button>
        </div>
      </div>
      {!catalog && <div className="notice flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm">在线节点会自动同步协议清单；如当前尚未同步，可点击「读取协议配置」立即拉取。</p>
      </div>}
      {catalog && localUpgradeItems.length > 0 && (
        <div className="notice flex flex-wrap items-center justify-between gap-3">
          <div className="space-y-0.5 text-sm">
            <p className="font-medium text-foreground">检测到 {localUpgradeItems.length} 个入口包含节点本地密码，可一键升级为用户级托管</p>
            <p className="text-xs text-muted-foreground">升级后每条本地密码将转为独立面板用户（或绑定已有用户），获得分用户实时流量统计、配额/有效期控制与自助订阅门户，且不中断原有连接。</p>
          </div>
          <AntButton size="small" type="primary" disabled={!!config.error || busy || node.enabled === false} onClick={() => setUpgradeModalKey(itemKey(localUpgradeItems[0]))}>
            立即升级首个入口
          </AntButton>
        </div>
      )}
      {catalog && joinableCount > 0 && (
        <Alert
          type="info"
          showIcon
          title={`检测到 ${joinableCount} 个本地代理协议尚未加入订阅托管`}
          description="点击对应行的「加入订阅」或右侧「批量加入订阅」开启托管后，即可直接在此为该协议添加或移除用户并生成独立订阅密码。"
          action={
            <AntButton size="small" type="primary" disabled={!!config.error || busy} onClick={() => setBatchJoinOpen(true)}>
              批量加入订阅 ({joinableCount})
            </AntButton>
          }
        />
      )}
      {catalog && <p className="text-xs text-muted-foreground">配置同步于 {formatTime(catalog.checked_at, true)}{node.endpoint_probe?.checked_at ? ` · 最近延迟巡检 ${formatTime(node.endpoint_probe.checked_at, true)}` : ''} · 已托管入口可直接点「管理用户」增删授权用户，点击任意行展开详情。</p>}
      {(submit.error || config.error) && <p role="alert" className="field-error">{submit.error?.message ?? config.error?.message}</p>}
      {protocolJob && <div role={protocolJob.state === 'failed' ? 'alert' : 'status'} className={`notice flex items-center gap-2 text-sm ${protocolJob.state === 'failed' ? 'notice-warning text-destructive' : ''}`}>
        {['queued', 'running'].includes(protocolJob.state) ? <LoaderCircle size={15} className="animate-spin shrink-0" /> : protocolJob.state === 'completed' ? <CheckCircle2 size={15} className="text-success shrink-0" /> : null}
        <span>{protocolJob.state === 'completed'
          ? (protocolJob.kind === 'verify_inbounds' ? (protocolJob.message || '连通性检测已完成。') : protocolJob.kind === 'protocols' ? '协议配置已同步，现在可以新增或编辑入口。' : '协议变更已生效，配置清单已更新。')
          : protocolJob.state === 'failed'
            ? (protocolJob.message || '执行失败，请检查节点连接或前往「管理任务」查看原因。')
            : (protocolJob.message || '正在向节点下发并验证配置，请稍候…')}</span>
      </div>}
      <div className="flex flex-wrap items-center gap-3"><div className="relative grow basis-48"><Search className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" size={16} /><Input className="pl-9 h-10" aria-label="搜索协议入口" placeholder="搜索入口标签、协议或端口" value={q} onChange={e => { setQ(e.target.value); setPage(1) }} /></div><div className="grow sm:grow-0 basis-40"><FilterSelect label="入口协议类型" value={protocol} onChange={v => { setProtocol(v); setPage(1) }} options={[{ value: 'all', label: '全部协议' }, ...protocols.map(p => ({ value: p, label: p.toUpperCase() }))]} /></div>{(q || protocol !== 'all') && <Button variant="ghost" className="h-10" onClick={() => { setQ(''); setProtocol('all'); setPage(1) }}>清除筛选</Button>}</div>
    </div>
    {rows.length ? <>
      <div className="desktop-table"><DataTable data={visible} columns={columns} rowId={itemKey} selectedRowId={selectedId} onRowClick={toggleSelected} /></div>
      <div className="mobile-cards">{visible.map(i => <article className={`mobile-record ${selectedId === itemKey(i) ? 'ring-1 ring-primary' : ''}`} key={itemKey(i)}><div className="flex flex-wrap justify-between gap-2"><code className="break-all font-medium">{i.tag}</code><div className="flex items-center gap-1.5"><EndpointLatencyBadge entry={matchProbe(i)} checkedAt={node.endpoint_probe?.checked_at} /><span className="protocol-tag">{status(i)}</span></div></div><div className="record-metrics"><span className="protocol-tag">{i.protocol.toUpperCase()}</span><span>监听端口 <strong>{i.port || '—'}</strong></span><span>用户 {userSummary(i)}</span></div>{actions(i)}</article>)}</div>
      {selected && <div className="border-t bg-muted/25 p-5 space-y-4" aria-label="选中协议入口详情">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">入口详情：<code>{selected.tag}</code></h3>
              <span className="protocol-tag">{selected.protocol.toUpperCase()}</span>
              <span className="protocol-tag">{selected.managed ? '已加入订阅' : '仅本地配置'}</span>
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
            {catalog && canJoinSubscription(selected) && <Button variant="secondary" size="sm" disabled={!!config.error || busy} onClick={() => begin('edit', selected, true)}>加入用户订阅</Button>}
            <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!selected.retirement} onClick={() => begin('edit', selected)}>编辑此入口</Button>
            <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!selected.retirement || selected.referenced} onClick={() => begin(selected.enabled ? 'disable' : 'enable', selected)}>{selected.enabled ? '停用' : '启用'}</Button>
            <Button variant="ghost" size="sm" onClick={() => setSelectedId(null)}>关闭详情</Button>
          </div>
        </div>
        <div className="grid gap-4 md:grid-cols-2">
          <div className="rounded-lg border bg-background p-4 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-sm font-medium"><Users size={15} />订阅授权用户 ({selected.managed_users?.length ?? 0})</div>
              {canManageUsers(selected) ? (
                <Button size="sm" variant="outline" disabled={!!config.error || busy || node.enabled === false} onClick={() => setUsersModalItem(selected)}>
                  <UserPlus size={13} />管理用户
                </Button>
              ) : catalog && canJoinSubscription(selected) ? (
                <Button size="sm" variant="secondary" disabled={!!config.error || busy} onClick={() => begin('edit', selected, true)}>
                  开启托管并分配用户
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
            </ul> : <p className="text-xs text-muted-foreground">{selected.managed ? '暂无用户授权到此入口，点击右上角「管理用户」可直接勾选分配用户。' : '尚未加入用户订阅；点击「开启托管并分配用户」后即可直接向用户分发独立密码。'}</p>}
          </div>
          <div className="rounded-lg border bg-background p-4 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-sm font-medium"><Users size={15} />节点本地用户 ({localUpgradeCount(selected)})</div>
              {canUpgradeLocal(selected) && localUpgradeCount(selected) > 0 ? (
                <Button size="sm" variant="secondary" disabled={!!config.error || busy || node.enabled === false} onClick={() => setUpgradeModalKey(itemKey(selected))}>
                  <Sparkles size={13} />升级为用户级
                </Button>
              ) : (
                <span className="text-[11px] text-muted-foreground">来自节点 config.json</span>
              )}
            </div>
            {selected.local_entries && selected.local_entries.length > 0 ? <ul className="space-y-1.5 text-xs">
              {selected.local_entries.map(entry => <li key={`${entry.name}-${entry.index}`} className="flex flex-wrap items-center justify-between gap-2 rounded border bg-muted/20 px-2.5 py-1.5">
                <code className="font-medium text-foreground">{entry.name}</code>
                {entry.activity_state === 'active' ? (
                  <span className="text-[11px] text-primary tabular-nums">近 24h {formatBytes(entry.bytes_24h ?? '0')} · 7d {formatBytes(entry.bytes_7d ?? '0')}（活跃）</span>
                ) : entry.activity_state === 'idle' ? (
                  <span className="text-[11px] text-success">近 7 天无流量 · 可安全清理</span>
                ) : (
                  <span className="text-[11px] text-muted-foreground">暂无流量记录</span>
                )}
              </li>)}
            </ul> : selected.local_users && selected.local_users.length > 0 ? <div className="flex flex-wrap gap-1.5">
              {selected.local_users.map(name => <code key={name} className="rounded border bg-muted/40 px-2 py-1 text-xs">{name}</code>)}
            </div> : <p className="text-xs text-muted-foreground">{selected.protocol === 'direct' ? '转发入口不含用户列表。' : '节点配置文件中未检测到本地用户。'}</p>}
          </div>
        </div>
      </div>}
      <Pagination data={{ page, page_size: 10, total: rows.length }} onChange={next => setPage(next.page ?? 1)} />
    </> : <p role="status" className="p-5 text-sm text-muted-foreground">{!known ? '等待节点同步后显示入口。' : !items.length ? '节点当前没有协议入口。' : '没有匹配的协议入口，请调整筛选条件。'}</p>}
    <div className="border-t px-5 py-3.5 text-xs text-muted-foreground">
      支持基于现有模板新增或从零生成 AnyTLS、TUIC、VLESS、VMess、Trojan、Hysteria2、Shadowsocks 与转发入口；停用保留配置，删除保留历史流量。已加入订阅的协议：{node.protocols.join('、') || '暂无'}。
    </div>
    {editor && <ProtocolEditor {...editor} stale={stale} onClose={() => setEditor(null)} />}
    {batchJoinOpen && config.data && (
      <BatchJoinProtocolsModal
        node={node}
        config={config.data}
        items={joinableItems}
        open={batchJoinOpen}
        onClose={() => setBatchJoinOpen(false)}
      />
    )}
    {usersModalItem && (
      <InboundUsersModal
        key={`${node.id}:${usersModalItem.inbound_id ?? usersModalItem.tag}`}
        node={node}
        item={usersModalItem}
        open={!!usersModalItem}
        onClose={() => setUsersModalItem(null)}
      />
    )}
    {upgradeModalItem && config.data && (
      <InboundUpgradeModal
        key={`upgrade:${node.id}:${itemKey(upgradeModalItem)}:${upgradeModalItem.managed ? 'm' : 'u'}`}
        node={node}
        config={config.data}
        item={upgradeModalItem}
        open={!!upgradeModalItem}
        onClose={() => setUpgradeModalKey(null)}
      />
    )}
  </section>
}
