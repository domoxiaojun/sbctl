import { useCallback, useMemo, useState, type FormEvent } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from '@tanstack/react-router'
import { ArrowUpRight, EyeOff, Link2, LoaderCircle, SlidersHorizontal, Users as UsersIcon } from 'lucide-react'
import { api, isDemo } from '@/api/client'
import type { Schema, User } from '@/api/types'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { BackLink, DataState, FilterBar, FilterSelect, KeyValue, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { CreateUserButton, DisableUserButton, EnableUserButton } from '@/components/business/user-actions'
import { UserGrantsButton } from '@/components/business/user-grants'
import { SubscriptionLinkCard } from '@/components/business/subscription-link-card'
import { SubscriptionPublications } from '@/components/business/subscription-publications'
import { StatusBadge } from '@/components/business/status'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { EditUserButton, DeleteUsersButton, ArchiveUsersButton, ResetSubscriptionButton, ResetUserQuotaButton, RotateCredentialsButton, UserGroupNames, UserAudit } from '@/components/business/user-management'
import { formatBytes, formatTime } from '@/lib/format'
import { submitUserRequest, usePendingRequest } from '@/lib/pending-request'
import { parseDateTimeLocalInput } from '@/lib/timezone'

const GIB = 1073741824n
function batchGibToBytes(raw: string): string {
  const n = Number(raw.trim())
  if (!Number.isFinite(n) || n <= 0) return '0'
  return (BigInt(Math.round(n * 100)) * GIB / 100n).toString()
}
function parseBatchUserLines(text: string): { display_name: string; note: string }[] {
  return text
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(Boolean)
    .map(line => {
      const sep = line.indexOf('|')
      if (sep < 0) return { display_name: line, note: '' }
      return { display_name: line.slice(0, sep).trim(), note: line.slice(sep + 1).trim() }
    })
}
function BatchCreateUsersButton() {
  const [open, setOpen] = useState(false)
  const [lines, setLines] = useState('')
  const [groupIDs, setGroupIDs] = useState<string[]>([])
  const [expiresLocal, setExpiresLocal] = useState('')
  const [quotaGib, setQuotaGib] = useState('0')
  const [formError, setFormError] = useState('')
  const client = useQueryClient(), navigate = useNavigate()
  const pending = usePendingRequest()
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open })
  const parsed = useMemo(() => parseBatchUserLines(lines), [lines])
  const mutation = useMutation({
    mutationFn: () => {
      const expires_at = parseDateTimeLocalInput(expiresLocal) ?? undefined
      const quota_limit_bytes = batchGibToBytes(quotaGib)
      return submitUserRequest('batch_create_users', key => api.batchCreateUsers({
        users: parsed,
        group_ids: groupIDs,
        ...(expires_at ? { expires_at } : {}),
        ...(quota_limit_bytes !== '0' ? { quota_limit_bytes } : {}),
      }, key))
    },
    onSuccess: async result => {
      setOpen(false)
      setLines('')
      setGroupIDs([])
      setExpiresLocal('')
      setQuotaGib('0')
      setFormError('')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
      await navigate({ to: '/operations/$operationId', params: { operationId: result.operation_id } })
    },
  })
  const handleSubmit = (e: FormEvent) => {
    e.preventDefault()
    setFormError('')
    if (parsed.length < 1 || parsed.length > 50) { setFormError('请输入 1 至 50 位有效用户（每行一位）。'); return }
    if (parsed.some(u => !u.display_name || [...u.display_name].length > 40)) { setFormError('每位用户名称须为 1 至 40 个字符。'); return }
    if (!groupIDs.length) { setFormError('请至少选择一个授权节点组。'); return }
    mutation.mutate()
  }
  return <>
    <Button variant="outline" onClick={() => { mutation.reset(); setFormError(''); setOpen(true) }}><UsersIcon size={16} />批量添加</Button>
    <Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}>
      <DialogContent className="sm:max-w-lg" showCloseButton={!mutation.isPending}>
        <DialogHeader>
          <DialogTitle>批量添加用户（单次最多 50 位）</DialogTitle>
          <DialogDescription>所有用户聚合生成单个节点下发任务，只触发一次容器配置变更。{isDemo ? '当前操作仅作用于演示数据。' : ''}</DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="field">
            <Label htmlFor="batch-users-lines">用户列表（每行一位，可用 <code>名称 | 备注</code>）</Label>
            <Textarea id="batch-users-lines" rows={6} placeholder={'陈同学 | 手机+电脑\n小林 | 测试设备\nAlex'} value={lines} onChange={e => setLines(e.target.value)} />
            <p className="text-xs text-muted-foreground">已解析 {parsed.length} 位用户（1 ~ 50）</p>
          </div>
          <fieldset>
            <legend className="mb-2 text-sm font-medium">统一授权节点组</legend>
            {groups.isPending || groups.error ? <DataState loading={groups.isPending} error={groups.error} retry={() => groups.refetch()} /> : (
              <div className="group-options">
                {groups.data?.map(group => (
                  <label key={group.id} htmlFor={`batch-grant-${group.id}`}>
                    <Checkbox id={`batch-grant-${group.id}`} checked={groupIDs.includes(group.id)} onCheckedChange={checked => setGroupIDs(prev => checked === true ? [...prev, group.id] : prev.filter(x => x !== group.id))} />
                    <span>{group.name}<small>{group.node_ids.length} 个节点</small></span>
                  </label>
                ))}
              </div>
            )}
          </fieldset>
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="field"><Label htmlFor="batch-expires">统一到期时间 <span className="text-muted-foreground font-normal">可选</span></Label><Input id="batch-expires" type="datetime-local" value={expiresLocal} onChange={e => setExpiresLocal(e.target.value)} /></div>
            <div className="field"><Label htmlFor="batch-quota-gib">统一流量配额 (GiB) <span className="text-muted-foreground font-normal">0 不限</span></Label><Input id="batch-quota-gib" type="number" min="0" step="0.5" value={quotaGib} onChange={e => setQuotaGib(e.target.value)} /></div>
          </div>
          {(formError || mutation.error) && <p role="alert" className="field-error">{formError || mutation.error?.message}</p>}
          {pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后使用页面上的“找回操作”。</p>}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button>
            <Button type="submit" disabled={mutation.isPending || !!pending || !groups.data?.length}>{mutation.isPending ? <LoaderCircle size={15} className="animate-spin" /> : <UsersIcon size={15} />}批量创建并下发</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  </>
}
function BatchEditUsersButton({ users, onDone }: { users: User[]; onDone?: () => void }) {
  const [open, setOpen] = useState(false)
  const [setExpires, setSetExpires] = useState(false)
  const [permanent, setPermanent] = useState(false)
  const [expiresLocal, setExpiresLocal] = useState('')
  const [setQuota, setSetQuota] = useState(false)
  const [quotaGib, setQuotaGib] = useState('0')
  const [reason, setReason] = useState('管理员批量调整有效期与流量配额')
  const [key, setKey] = useState(() => crypto.randomUUID())
  const client = useQueryClient()
  const mutation = useMutation({
    mutationFn: () => api.batchEditUsers({
      user_ids: users.map(u => u.id),
      set_expires_at: setExpires,
      ...(setExpires ? { expires_at: permanent ? null : parseDateTimeLocalInput(expiresLocal) } : {}),
      set_quota_limit: setQuota,
      ...(setQuota ? { quota_limit_bytes: batchGibToBytes(quotaGib) } : {}),
      reason: reason.trim(),
    }, key),
    onSuccess: async () => {
      setOpen(false)
      onDone?.()
      await Promise.all(['users', 'user', 'user-audit', 'subscription', 'alerts', 'overview'].map(k => client.invalidateQueries({ queryKey: [k] })))
    },
  })
  return <>
    <Button variant="outline" disabled={!users.length || users.length > 100} onClick={() => {
      setSetExpires(false)
      setPermanent(false)
      setExpiresLocal('')
      setSetQuota(false)
      setQuotaGib('0')
      setReason('管理员批量调整有效期与流量配额')
      setKey(crypto.randomUUID())
      mutation.reset()
      setOpen(true)
    }}>
      <SlidersHorizontal size={14} />批量调整到期/配额 ({users.length})
    </Button>
    <Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>批量调整 {users.length} 位用户的到期时间 / 流量配额</DialogTitle>
          <DialogDescription>仅修改勾选启用的字段，未勾选字段保留各用户当前设置。</DialogDescription>
        </DialogHeader>
        <form className="space-y-4" onSubmit={e => { e.preventDefault(); mutation.mutate() }}>
          <div className="rounded-lg border p-3.5 space-y-2">
            <label className="flex items-center gap-2 text-sm font-medium cursor-pointer">
              <Checkbox checked={setExpires} onCheckedChange={v => { setSetExpires(v === true); setPermanent(false); setKey(crypto.randomUUID()) }} />
              <span>统一调整到期时间</span>
            </label>
            {setExpires && (
              <div className="field pt-1">
                <Label htmlFor="batch-edit-exp">到期时间</Label>
                <Input id="batch-edit-exp" type="datetime-local" required={!permanent} disabled={permanent} value={expiresLocal} onChange={e => { setExpiresLocal(e.target.value); setKey(crypto.randomUUID()) }} />
                <label className="flex items-center gap-2 text-sm cursor-pointer">
                  <Checkbox checked={permanent} onCheckedChange={v => { setPermanent(v === true); setKey(crypto.randomUUID()) }} />
                  清除所选用户的到期时间，设为永久有效
                </label>
              </div>
            )}
          </div>
          <div className="rounded-lg border p-3.5 space-y-2">
            <label className="flex items-center gap-2 text-sm font-medium cursor-pointer">
              <Checkbox checked={setQuota} onCheckedChange={v => { setSetQuota(v === true); setKey(crypto.randomUUID()) }} />
              <span>统一调整流量配额 (GiB)</span>
            </label>
            {setQuota && (
              <div className="field pt-1">
                <Label htmlFor="batch-edit-quota">配额上限（0 表示不限流量）</Label>
                <Input id="batch-edit-quota" required type="number" min="0" step="0.5" value={quotaGib} onChange={e => { setQuotaGib(e.target.value); setKey(crypto.randomUUID()) }} />
              </div>
            )}
          </div>
          <div className="field">
            <Label htmlFor="batch-edit-reason">调整原因</Label>
            <Input id="batch-edit-reason" maxLength={256} value={reason} onChange={e => { setReason(e.target.value); setKey(crypto.randomUUID()) }} />
          </div>
          {mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button>
            <Button type="submit" disabled={mutation.isPending || (!setExpires && !setQuota) || (setExpires && !permanent && !expiresLocal)}>
              {mutation.isPending && <LoaderCircle size={14} className="animate-spin" />}确认批量更新
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  </>
}
function UserQuotaSummary({ user }: { user: User }) {
  const [renderTime] = useState(() => Date.now())
  const hasQuota = Boolean(user.quota_limit_bytes && user.quota_limit_bytes !== '0')
  const hasUsage = Boolean(user.quota_used_bytes && user.quota_used_bytes !== '0')
  const expired = user.expires_at ? Date.parse(user.expires_at) <= renderTime : false
  if (!hasQuota && !hasUsage && !user.expires_at) return null
  const quotaClass = user.quota_state === 'exceeded'
    ? 'text-destructive border-destructive/30'
    : user.quota_state === 'warning'
      ? 'border-amber-500/40 text-amber-700 dark:text-amber-400'
      : ''
  return <div className="flex flex-wrap gap-1.5 mt-1">
    {hasQuota
      ? <span className={`protocol-tag ${quotaClass}`}>已用 {formatBytes(user.quota_used_bytes)} / {formatBytes(user.quota_limit_bytes)} ({user.quota_used_percent.toFixed(1)}%){user.quota_state === 'exceeded' ? ' · 超额' : ''}</span>
      : hasUsage && <span className="protocol-tag">已用 {formatBytes(user.quota_used_bytes)}</span>}
    {user.expires_at && <span className={`protocol-tag ${expired ? 'text-destructive border-destructive/30' : ''}`}>{expired ? '已到期' : `到期 ${formatTime(user.expires_at)}`}</span>}
  </div>
}
const userLink = (u: User) => <Link to="/users/$userId" params={{ userId: u.id }} search={{}} className="entity-link"><div className="avatar user-avatar">{u.display_name.slice(0, 1)}</div><div><strong>{u.display_name}</strong><small>{u.note || '未添加备注'}</small><UserQuotaSummary user={u} /></div></Link>
const baseColumns: DisplayColumn<User>[] = [{ id: 'name', label: '用户', render: userLink }, { id: 'status', label: '授权状态', render: u => <div className="flex flex-wrap gap-2"><StatusBadge status={u.status} />{u.archived && <span className="protocol-tag">已归档</span>}</div> }, { id: 'nodes', label: '授权节点', render: u => <span>{u.node_count} 个</span> }, { id: 'subscription', label: '订阅', render: u => <StatusBadge status={u.subscription_state} /> }, { id: 'groups', label: '授权组', render: u => <UserGroupNames user={u} /> }, { id: 'actions', label: '管理操作', render: u => <UserRowActions user={u} /> }]
export function UsersPage() {
  const { filters, update } = useFilters(), [selected, setSelected] = useState<string[]>([])
  const query = useQuery({ queryKey: ['users', filters], queryFn: ({ signal }) => api.users(filters, signal), refetchInterval: q => q.state.data?.items.some(u => u.status === 'provisioning' || u.subscription_state === 'pending' || u.subscription_state === 'revoke_pending') ? 2000 : false })
  const items = query.data?.items ?? []
  const eligible = items.filter(u => u.status === 'disabled' && (filters.archived === 'true' ? u.archived : !u.archived && u.subscription_state === 'revoked'))
  const selectedUsers = items.filter(u => selected.includes(u.id))
  const chosenArchive = eligible.filter(u => selected.includes(u.id))
  const toggle = useCallback((id: string, checked: boolean) => setSelected(old => checked ? [...old, id] : old.filter(v => v !== id)), [])
  const columns = useMemo<DisplayColumn<User>[]>(() => [{ id: 'select', label: '选择', render: u => <Checkbox aria-label={`选择 ${u.display_name} ${u.id}`} checked={selected.includes(u.id)} onCheckedChange={v => toggle(u.id, v === true)} /> }, ...baseColumns], [selected, toggle])
  return <><PageHeader eyebrow="ACCESS MANAGEMENT" title="用户与授权" description="为每位用户分配独立访问权限，保留完整的变更记录。" action={<div className="flex flex-wrap items-center gap-2"><CreateUserButton /><BatchCreateUsersButton /></div>} />{query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}<section className="panel"><FilterBar placeholder="搜索用户名称…" filters={filters} onChange={update} statuses={[[ 'active', '已启用' ], ['provisioning', '配置中'], ['disabled', '已禁用']]} sort={true} /><div className="border-t px-5 py-3 flex flex-wrap items-center gap-3"><div className="w-40"><FilterSelect label="用户归档范围" value={filters.archived ?? 'false'} onChange={v => { setSelected([]); void update({ archived: v as 'false' | 'true' | 'all' }) }} options={[{ value: 'false', label: '未归档用户' }, { value: 'true', label: '已归档用户' }, { value: 'all', label: '全部用户' }]} /></div><Button variant="ghost" disabled={!items.length} onClick={() => setSelected(selectedUsers.length === items.length ? [] : items.map(u => u.id))}>{selectedUsers.length === items.length && items.length ? '取消全选本页' : '全选本页用户'}</Button><Button variant="ghost" disabled={!eligible.length} onClick={() => setSelected(chosenArchive.length === eligible.length && selectedUsers.length === eligible.length ? [] : eligible.map(u => u.id))}>{chosenArchive.length === eligible.length && eligible.length ? '取消本页选择' : '选择本页可归档用户'}</Button>{selectedUsers.length > 0 && <BatchEditUsersButton users={selectedUsers} onDone={() => setSelected([])} />}{chosenArchive.length > 0 && chosenArchive.length === selectedUsers.length && <><ArchiveUsersButton users={chosenArchive} restore={filters.archived === 'true'} onDone={() => setSelected([])} />{chosenArchive.every(u => u.archived) && <DeleteUsersButton users={chosenArchive} onDone={() => setSelected([])} />}</>}<span className="text-xs text-muted-foreground">归档仅收起列表记录；待撤销用户须先完成节点处理。</span></div>{query.isPending || (!query.data && query.error) ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <><div className="desktop-table"><DataTable data={items} columns={columns} rowId={u => u.id} /></div><div className="mobile-cards">{items.map(u => <article className="mobile-record" key={u.id}><div className="flex justify-between gap-2 items-center">{userLink(u)}<StatusBadge status={u.status} /></div><div className="record-metrics"><span>节点 <strong>{u.node_count} 个</strong></span></div><div className="flex flex-wrap items-center gap-2 mb-3"><StatusBadge status={u.subscription_state} /><UserGroupNames user={u} />{u.archived && <span className="protocol-tag">已归档</span>}</div><div className="flex items-center gap-3"><Checkbox aria-label={`选择 ${u.display_name} ${u.id}`} checked={selected.includes(u.id)} onCheckedChange={v => toggle(u.id, v === true)} /><UserRowActions user={u} /></div></article>)}{!items.length && <DataState />}</div><Pagination data={query.data!} onChange={update} showPageSize /></>}</section></>
}
function UserRowActions({ user }: { user: User }) {
  const [subscriptionOpen, setSubscriptionOpen] = useState(false)
  return <div className="flex flex-wrap gap-2 max-w-lg"><EditUserButton user={user} />{user.archived ? <><ArchiveUsersButton users={[user]} restore /><DeleteUsersButton users={[user]} /></> : user.status === 'disabled' ? <><EnableUserButton user={user} />{user.subscription_state === 'revoked' && <ArchiveUsersButton users={[user]} />}</> : <><UserGrantsButton user={user} /><DisableUserButton user={user} /><Button variant="outline" onClick={() => setSubscriptionOpen(true)}><Link2 size={14} />订阅管理</Button></>}<Link to="/users/$userId" params={{ userId: user.id }} search={{}} className="workspace-link">管理详情<ArrowUpRight size={14} /></Link><Dialog open={subscriptionOpen} onOpenChange={setSubscriptionOpen}><DialogContent className="sm:max-w-lg"><DialogHeader><DialogTitle>{user.display_name} · 订阅管理</DialogTitle></DialogHeader>{subscriptionOpen && <SubscriptionPanel key={`${user.id}:${user.revision}:${user.subscription_generation}`} user={user} />}</DialogContent></Dialog></div>
}
function SubscriptionPanel({ user }: { user: User }) {
  const [links, setLinks] = useState<Schema['SubscriptionLink'] | null>(null)
  const subscription = useQuery({ queryKey: ['subscription', user.id, user.revision], queryFn: ({ signal }) => api.subscription(user.id, signal), refetchInterval: q => q.state.data && ['pending', 'revoke_pending'].includes(q.state.data.state) ? 2000 : false })
  const reveal = useMutation({ gcTime: 0, mutationFn: () => api.subscriptionLink(user.id, crypto.randomUUID()), onSuccess: result => {
    setLinks(result)
    reveal.reset()
  } })
  const canReveal = user.status === 'active' && subscription.data?.state === 'published'
  return <section className="panel min-w-0 p-6"><div className="flex justify-between items-center"><h2>订阅交付</h2><Link2 size={18} className="text-muted-foreground" /></div>{subscription.isPending || subscription.error ? <DataState loading={subscription.isPending} error={subscription.error} retry={() => subscription.refetch()} /> : <>
    <div className="flex items-center gap-3 mt-6"><StatusBadge status={subscription.data.state} /><span className="text-sm text-muted-foreground">{subscription.data.published_nodes_known === false ? '已发布节点数待核对' : `已发布 ${subscription.data.published_nodes} 个节点`} · 授权涉及 {subscription.data.total_nodes} 个节点</span></div>
    <p className="text-sm text-muted-foreground leading-relaxed my-5">订阅链接和二维码包含访问凭证，请仅交付给对应用户；各格式均仅输出纯节点列表（不含分流规则或策略组）。</p>
    {isDemo && <p className="text-xs text-muted-foreground mb-4">演示链接使用无效域名，不能用于代理连接。</p>}
    <div className="flex flex-wrap gap-2">
      {canReveal && links
        ? <Button variant="outline" onClick={() => setLinks(null)}><EyeOff size={15} />隐藏订阅链接</Button>
        : <Button variant="outline" disabled={!canReveal || reveal.isPending} onClick={() => reveal.mutate()}><Link2 size={15} />{reveal.isPending ? '正在获取…' : '获取订阅链接'}</Button>}
      <ResetSubscriptionButton user={user} />
    </div>
    {canReveal && links && <div className="space-y-3">
      {links.adaptive_url && <SubscriptionLinkCard format="自适应节点列表（自动识别客户端）" url={links.adaptive_url} />}
      <SubscriptionLinkCard format="Surge Proxy List" url={links.url} />
      {links.mihomo_url && <SubscriptionLinkCard format="Mihomo proxy-provider" url={links.mihomo_url} />}
      {(links.proxies_url || links.singbox_url || links.v2ray_url) && <details className="rounded-lg border px-3 py-2">
        <summary className="cursor-pointer text-xs text-muted-foreground">更多客户端专属节点列表格式（Proxies / sing-box / V2Ray）</summary>
        <div className="space-y-2 pt-2">
          {links.proxies_url && <SubscriptionLinkCard format="Sub-Store Proxies" url={links.proxies_url} />}
          {links.singbox_url && <SubscriptionLinkCard format="sing-box Outbounds JSON" url={links.singbox_url} />}
          {links.v2ray_url && <SubscriptionLinkCard format="V2Ray URI List (Base64)" url={links.v2ray_url} />}
        </div>
      </details>}
    </div>}
    {reveal.error && <p className="field-error mt-3" role="alert">{reveal.error.message}</p>}
    <SubscriptionPublications userId={user.id} />
  </>}</section>
}
function UserSubscriptionAccess({ user }: { user: User }) {
  const access = useQuery({ queryKey: ['user-sub-access', user.id], queryFn: ({ signal }) => api.userSubscriptionAccess(user.id, signal) })
  return <section className="panel p-5 mt-5">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2>订阅拉取与防泄露审计</h2>
      {access.data && <div className="flex flex-wrap gap-2 text-xs">
        <span className="protocol-tag">24h 独立 IP：{access.data.unique_ips_24h}</span>
        {access.data.blocked_count > 0 && <span className="protocol-tag">已拦截爬虫 {access.data.blocked_count} 次</span>}
        {access.data.leak_warning && <span className="protocol-tag text-destructive border-destructive/30">疑似多端泄露</span>}
      </div>}
    </div>
    {access.data?.leak_warning && <div className="notice notice-warning mt-3"><p>最近 24 小时内检测到来自 {access.data.unique_ips_24h} 个不同 IP 的订阅拉取请求，若非本人多网络切换，建议重置订阅链接。</p></div>}
    {access.isPending || access.error ? <div className="mt-3"><DataState loading={access.isPending} error={access.error} retry={() => access.refetch()} /></div> : access.data.items.length ? <ul className="divide-y mt-3">{access.data.items.slice(0, 10).map((item, i) => <li className="py-2.5 text-sm" key={i}><div className="flex flex-wrap justify-between gap-2"><div><code className="text-xs mr-2">{item.ip || '未知 IP'}</code><span className="protocol-tag">{item.format}</span>{item.status === 'blocked_bot' && <span className="protocol-tag ml-1 text-destructive">爬虫拦截</span>}</div><time className="text-xs text-muted-foreground">{formatTime(item.at, true)}</time></div><p className="text-xs text-muted-foreground mt-1 break-all">{item.user_agent || '无 User-Agent'}</p></li>)}</ul> : <p className="text-sm text-muted-foreground mt-3">暂无公开订阅拉取记录。</p>}
  </section>
}
export function UserDetail() {
  const navigate = useNavigate()
  const { userId = '' } = useParams({ strict: false }), query = useQuery({ queryKey: ['user', userId], queryFn: ({ signal }) => api.user(userId, signal), refetchInterval: q => q.state.data?.subscription_state === 'pending' || q.state.data?.subscription_state === 'revoke_pending' ? 2000 : false })
  if (query.isPending || (!query.data && query.error)) return <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
  const user = query.data!
  return <><BackLink to="/users" label="返回用户列表" /><PageHeader title={user.display_name} description={user.note || '独立身份与节点授权'} action={<><StatusBadge status={user.status} /><EditUserButton user={user} />{!user.archived && <ResetUserQuotaButton user={user} />}{user.archived ? <><ArchiveUsersButton users={[user]} restore /><DeleteUsersButton users={[user]} onDone={() => navigate({ to: "/users", search: { archived: "true" } })} /></> : user.status === 'disabled' ? <><EnableUserButton user={user} />{user.subscription_state === 'revoked' && <ArchiveUsersButton users={[user]} />}</> : <><UserGrantsButton user={user} /><RotateCredentialsButton user={user} /><DisableUserButton user={user} /></>}</>} />{query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}<div className="detail-grid"><section className="panel p-6"><h2>用户信息</h2><dl className="mt-5"><KeyValue label="永久身份"><code className="break-all">{user.id}</code></KeyValue><KeyValue label="创建时间">{formatTime(user.created_at)}</KeyValue><KeyValue label="有效期至">{user.expires_at ? formatTime(user.expires_at, true) : '永久有效'}</KeyValue><KeyValue label="流量配额">{user.quota_limit_bytes && user.quota_limit_bytes !== '0' ? formatBytes(user.quota_limit_bytes) : '不限制'}</KeyValue><KeyValue label="已用流量">{user.quota_limit_bytes && user.quota_limit_bytes !== '0' ? `${formatBytes(user.quota_used_bytes)} / ${formatBytes(user.quota_limit_bytes)} (${user.quota_used_percent.toFixed(2)}%)` : formatBytes(user.quota_used_bytes)}<span className="block text-xs text-muted-foreground mt-0.5">上行 {formatBytes(user.quota_upload_bytes)} · 下行 {formatBytes(user.quota_download_bytes)}{user.quota_state === 'exceeded' ? ' · 已超额' : user.quota_state === 'warning' ? ' · 接近配额上限' : ''}</span></KeyValue><KeyValue label="授权节点">{user.node_count} 个</KeyValue><KeyValue label="授权组"><UserGroupNames user={user} /></KeyValue><KeyValue label="列表状态">{user.archived ? '已归档' : '未归档'}</KeyValue><KeyValue label="授权版本">revision {user.revision}</KeyValue></dl></section><SubscriptionPanel key={`${user.id}:${user.revision}:${user.subscription_generation}`} user={user} /></div><UserSubscriptionAccess user={user} /><UserAudit user={user} /><p className="page-note">禁用会保留历史流量。重新启用必须使用新凭证，已撤销凭证不会恢复。</p></>
}
