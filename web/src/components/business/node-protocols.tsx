import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ChevronDown, ChevronRight, Plus, RefreshCw, Search, Users } from 'lucide-react'
import type { Node, Schema } from '@/api/types'
import { api } from '@/api/client'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { DataTable, type DisplayColumn } from './data-table'
import { FilterSelect, Pagination } from './common'
import { formatTime } from '@/lib/format'
import { useNodeCommand } from '@/lib/node-jobs'
import { ProtocolEditor } from './protocol-editor'

type Item = Schema['ProtocolItem']
const itemKey = (i: Item) => i.inbound_id ?? i.tag

export function NodeProtocols({ node }: { node: Node }) {
  const [q, setQ] = useState(''), [protocol, setProtocol] = useState('all'), [selectedPage, setPage] = useState(1), [key, setKey] = useState(() => crypto.randomUUID())
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [editor, setEditor] = useState<{ config: Schema['NodeConfiguration']; action: Schema['ProtocolChange']['action']; item?: Item } | null>(null)
  const config = useQuery({ queryKey: ['node-config', node.id], queryFn: ({ signal }) => api.nodeConfig(node.id, signal) }), { submit, job, busy, unreadId } = useNodeCommand(node.id)
  const catalog = config.data?.protocol_catalog
  const items: Item[] = catalog?.items ?? node.inbounds.filter(i => i.active).map(i => ({ tag: i.tag, protocol: i.protocol, port: i.port, listen: '', enabled: true, managed: false, user_count: 0, tls: false, method: '', target_host: '', target_port: 0 }))
  const current = items.filter(i => i.enabled), protocols = [...new Set(items.map(i => i.protocol))].sort()
  const rows = items.filter(i => (protocol === 'all' || i.protocol === protocol) && `${i.tag} ${i.protocol} ${i.port}`.toLowerCase().includes(q.trim().toLowerCase())).sort((a, b) => a.protocol.localeCompare(b.protocol) || a.port - b.port || a.tag.localeCompare(b.tag))
  const page = Math.min(selectedPage, Math.max(1, Math.ceil(rows.length / 10))), visible = rows.slice((page - 1) * 10, page * 10)
  const known = !!node.quality.sampled_at || !!catalog
  const selected = rows.find(i => itemKey(i) === selectedId) ?? null
  const toggleSelected = (i: Item) => setSelectedId(prev => prev === itemKey(i) ? null : itemKey(i))
  const status = (i: Item) => i.retirement ? (i.retirement.state === 'verified' ? '撤销已验证，待退役' : i.retirement.state === 'applied' ? '撤销已应用，待验证' : '正在撤销入口授权') : i.enabled ? '已启用' : '已停用'
  const begin = (action: Schema['ProtocolChange']['action'], item?: Item) => {
    if (!config.error && config.data?.protocol_catalog) setEditor({ config: config.data, action, item })
  }
  const stale = !!editor && (!!config.error || editor.config.version !== config.data?.version ||
    editor.config.protocol_catalog?.hash !== catalog?.hash)
  const userSummary = (i: Item) => {
    const managedCount = i.managed_users?.length ?? 0
    const localCount = i.local_users?.length ?? 0
    if (!catalog) return <span className="text-xs text-muted-foreground">—</span>
    if (managedCount === 0 && localCount === 0 && i.user_count === 0) return <span className="text-xs text-muted-foreground">0</span>
    return <span className="text-xs numeric">{managedCount > 0 ? `受管 ${managedCount}` : ''}{managedCount > 0 && localCount > 0 ? ' · ' : ''}{localCount > 0 ? `本地 ${localCount}` : ''}{managedCount === 0 && localCount === 0 ? `${i.user_count} 位` : ''}</span>
  }
  const actions = (i: Item) => <div className="flex flex-wrap gap-2">
    <Button variant="ghost" size="sm" onClick={() => toggleSelected(i)}>{selectedId === itemKey(i) ? '收起' : '用户/详情'}</Button>
    <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!i.retirement} onClick={() => begin('edit', i)}>编辑</Button>
    <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!i.retirement || i.referenced} onClick={() => begin(i.enabled ? 'disable' : 'enable', i)}>{i.enabled ? '停用' : '启用'}</Button>
    <Button variant="ghost" size="sm" className="text-destructive" disabled={!catalog || !!config.error || busy || !!i.retirement || i.referenced} onClick={() => begin('delete', i)}>删除</Button>
  </div>
  const columns: DisplayColumn<Item>[] = [
    { id: 'tag', label: '入口标签', render: i => <span className="inline-flex items-center gap-1.5">{selectedId === itemKey(i) ? <ChevronDown size={14} className="text-muted-foreground shrink-0" /> : <ChevronRight size={14} className="text-muted-foreground shrink-0" />}<code className="break-all">{i.tag}</code></span> },
    { id: 'protocol', label: '协议', render: i => <span className="protocol-tag">{i.protocol.toUpperCase()}</span> },
    { id: 'port', label: '监听', render: i => <span className="numeric break-all">{i.listen && `${i.listen} : `}{i.port || '—'}</span> },
    { id: 'users', label: '关联用户', render: userSummary },
    { id: 'status', label: '状态', render: i => <div><span className="protocol-tag">{status(i)}</span>{i.retirement && <p className="text-xs text-muted-foreground">{formatTime(i.retirement.created_at)} · {i.retirement.message}</p>}{i.managed && !i.retirement && <p className="text-xs text-muted-foreground">{i.probe_state === 'passed' ? '当前配置按需拨测已通过' : '当前配置未执行按需拨测'}</p>}</div> },
    { id: 'actions', label: '管理操作', render: actions },
  ]
  return <section className="panel overflow-hidden" aria-labelledby="node-protocols-heading">
    <div className="p-5 space-y-4"><div className="flex flex-wrap items-start justify-between gap-3"><div><h2 id="node-protocols-heading">协议入口</h2><p className="text-sm text-muted-foreground mt-2">{known ? `最近${catalog ? '配置' : '快照'}包含 ${current.length} 个当前入口、${protocols.length} 种协议。` : '尚未收到入口快照，协议清单待同步。'}{catalog && `已停用 ${items.length - current.length} 个。`}</p></div><div className="flex flex-wrap gap-2"><Button variant="outline" disabled={!config.data || busy} onClick={() => submit.mutate({ key, input: { kind: 'protocols', draft: config.data!.draft, expected_version: config.data!.version, inspection_id: '' } }, { onSuccess: () => setKey(crypto.randomUUID()) })}><RefreshCw size={16} />{unreadId ? '回执待核对' : busy ? '任务执行中…' : '读取协议配置'}</Button><Button variant="outline" disabled={!config.data || busy || !current.some(i => i.managed)} onClick={() => submit.mutate({ key, input: { kind: 'verify_inbounds', draft: config.data!.draft, expected_version: config.data!.version, inspection_id: '' } }, { onSuccess: () => setKey(crypto.randomUUID()) })}>节点侧拨测</Button><Button disabled={!catalog || !!config.error || busy} onClick={() => begin('create')}><Plus size={16} />新增协议入口</Button></div></div>
      <p className="text-xs text-muted-foreground">{catalog ? `配置读取 ${formatTime(catalog.checked_at, true)} · 点击任意入口行可查看关联用户与详细参数。` : `最近同步 ${formatTime(node.quality.synced_at, true)} · 先读取协议配置，即可新增、编辑或启停入口。`}{!catalog && node.quality.freshness !== 'current' && ' 快照已过期或新鲜度未知。'}</p>
      {(submit.error || config.error) && <p role="alert" className="field-error">{submit.error?.message ?? config.error?.message}</p>}{!unreadId && job.data && ['protocols', 'protocol_change', 'verify_inbounds'].includes(job.data.kind) && <p role="status" className={`text-sm ${job.data.state === 'failed' ? 'text-destructive' : 'text-muted-foreground'}`}>{job.data.state === 'completed' && job.data.kind !== 'verify_inbounds' ? '协议任务已完成，配置清单已更新。' : job.data.message || '任务已保存，正在执行；可在「管理任务」查看进度。'}</p>}
      <div className="flex flex-wrap gap-2"><div className="relative grow basis-48"><Search className="absolute left-3 top-3.5 text-muted-foreground" size={16} /><Input className="pl-9 min-h-11" aria-label="搜索协议入口" placeholder="搜索入口标签、协议或端口" value={q} onChange={e => { setQ(e.target.value); setPage(1) }} /></div><div className="grow sm:grow-0 basis-40"><FilterSelect label="入口协议类型" value={protocol} onChange={v => { setProtocol(v); setPage(1) }} options={[{ value: 'all', label: '全部协议' }, ...protocols.map(p => ({ value: p, label: p.toUpperCase() }))]} /></div>{(q || protocol !== 'all') && <Button variant="ghost" className="min-h-11" onClick={() => { setQ(''); setProtocol('all'); setPage(1) }}>清除筛选</Button>}</div>
    </div>
    {rows.length ? <>
      <div className="desktop-table"><DataTable data={visible} columns={columns} rowId={itemKey} selectedRowId={selectedId} onRowClick={toggleSelected} /></div>
      <div className="mobile-cards">{visible.map(i => <article className={`mobile-record ${selectedId === itemKey(i) ? 'ring-1 ring-primary' : ''}`} key={itemKey(i)}><div className="flex flex-wrap justify-between gap-2"><code className="break-all font-medium">{i.tag}</code><span className="protocol-tag">{status(i)}</span></div><div className="record-metrics"><span className="protocol-tag">{i.protocol.toUpperCase()}</span><span>监听端口 <strong>{i.port || '—'}</strong></span><span>用户 {userSummary(i)}</span></div>{actions(i)}</article>)}</div>
      {selected && <div className="border-t bg-muted/25 p-5 space-y-4" aria-label="选中协议入口详情">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">入口详情：<code>{selected.tag}</code></h3>
              <span className="protocol-tag">{selected.protocol.toUpperCase()}</span>
              <span className="protocol-tag">{selected.managed ? 'sbctl 受管入口' : '普通入口'}</span>
              {selected.tls && <span className="protocol-tag">TLS</span>}
              {selected.method && <span className="protocol-tag">{selected.method}</span>}
            </div>
            <p className="text-xs text-muted-foreground">
              监听 <code>{selected.listen || '—'}:{selected.port || '—'}</code>
              {selected.inbound_id ? <> · 稳定 ID <code>{selected.inbound_id}</code></> : null}
              {selected.target_host ? <> · 转发目标 <code>{selected.target_host}:{selected.target_port}</code></> : null}
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!selected.retirement} onClick={() => begin('edit', selected)}>编辑此入口</Button>
            <Button variant="outline" size="sm" disabled={!catalog || !!config.error || busy || !!selected.retirement || selected.referenced} onClick={() => begin(selected.enabled ? 'disable' : 'enable', selected)}>{selected.enabled ? '停用' : '启用'}</Button>
            <Button variant="ghost" size="sm" onClick={() => setSelectedId(null)}>关闭详情</Button>
          </div>
        </div>
        <div className="grid gap-4 md:grid-cols-2">
          <div className="rounded-lg border bg-background p-4 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-sm font-medium"><Users size={15} />sbctl 授权用户 ({selected.managed_users?.length ?? 0})</div>
              <Link to="/users" search={{}} className="text-xs text-primary underline underline-offset-4">前往用户与授权</Link>
            </div>
            {selected.managed_users && selected.managed_users.length > 0 ? <ul className="space-y-1.5 text-xs">
              {selected.managed_users.map(u => <li key={u.id} className="flex items-center justify-between gap-2 rounded border px-2.5 py-1.5">
                <span className="font-medium break-all">{u.display_name} <code className="text-muted-foreground font-normal">{u.id}</code></span>
                <span className="protocol-tag shrink-0">{u.status === 'active' ? '正常' : u.status === 'disabled' ? '已禁用' : u.status}</span>
              </li>)}
            </ul> : <p className="text-xs text-muted-foreground">{selected.managed ? '当前没有受管用户被授权到此入口；可在「用户与授权」创建用户并绑定所属节点组。' : '此入口尚未接入 sbctl 授权（点击「编辑此入口」并填写订阅地址即可纳入受管）。'}</p>}
          </div>
          <div className="rounded-lg border bg-background p-4 space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-sm font-medium"><Users size={15} />节点本地用户 ({selected.local_users?.length ?? 0})</div>
              <span className="text-[11px] text-muted-foreground">来自 config.json（凭据不回显）</span>
            </div>
            {selected.local_users && selected.local_users.length > 0 ? <div className="flex flex-wrap gap-1.5">
              {selected.local_users.map(name => <code key={name} className="rounded border bg-muted/40 px-2 py-1 text-xs">{name}</code>)}
            </div> : <p className="text-xs text-muted-foreground">{selected.protocol === 'direct' ? '转发入口无用户列表。' : '当前配置快照中未检测到本地用户。'}</p>}
          </div>
        </div>
      </div>}
      <Pagination data={{ page, page_size: 10, total: rows.length }} onChange={next => setPage(next.page ?? 1)} />
    </> : <p role="status" className="p-5 text-sm text-muted-foreground">{!known ? '等待节点同步后显示入口。' : !items.length ? '最近配置没有协议入口。' : '没有匹配的协议入口，请调整筛选条件。'}</p>}
    <div className="border-t p-5 text-xs text-muted-foreground space-y-2"><p>支持按现有模板新增 AnyTLS、TUIC、VLESS、VMess、Trojan、Hysteria2、Shadowsocks 和转发入口。停用保留配置，删除保留历史流量。入口的稳定 ID 与标签分离，删除后重新创建会生成新身份。</p><p>「节点侧拨测」为独立按需诊断操作，不阻塞授权或订阅，也不在配置中创建常驻系统探针账号。sbctl 用户授权支持：{node.protocols.join('、') || '尚未配置'}；独立用户授权和订阅在<Link to="/users" search={{}} className="underline underline-offset-4">用户与授权</Link>管理。</p></div>
    {editor && <ProtocolEditor {...editor} stale={stale} onClose={() => setEditor(null)} />}
  </section>
}
