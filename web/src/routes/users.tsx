import { useCallback, useId, useMemo, useState } from 'react'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { Button as AntButton, Descriptions, Empty, Popconfirm, Popover, Progress, Space, Tag } from 'antd'
import { ArrowLeft, ArrowRight, ArrowUpRight, Check, ChevronRight, Copy, QrCode, Server, X } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { api } from '@/api/client'
import type { Filters, Schema, User } from '@/api/types'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { DataState, FilterBar, KeyValue, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { CreateUserButton, DisableUserButton, EnableUserButton } from '@/components/business/user-actions'
import { BatchCreateUsersButton, BatchEditUsersButton } from '@/components/business/user-batch'
import { UserGrantsButton } from '@/components/business/user-grants'
import { grantableNodeEndpoints, unmanagedProxyInboundsCount, useAllNodesForGrants } from '@/lib/grants'
import { UserSubscriptionAccess } from '@/components/business/user-subscription-access'
import { QuickSubscriptionButton, SubscriptionDelivery } from '@/components/business/subscription-delivery'
import { StatusBadge } from '@/components/business/status'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { ArchiveUsersButton, DeleteUsersButton, EditUserButton, ResetUserQuotaButton, RotateCredentialsButton, UserAudit, UserGroupNames } from '@/components/business/user-management'
import { UserQuickDrawerButton } from '@/components/business/user-quick-drawer'
import { useCompactContainer } from '@/hooks/use-mobile'
import { useCopyFeedback } from '@/hooks/use-copy-feedback'
import { formatBytes, formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

const userViews = [
  { value: 'overview', label: '用户概况' },
  { value: 'access', label: '访问与交付' },
  { value: 'audit', label: '审计记录' },
] as const
type UserView = (typeof userViews)[number]['value']
const userStates: [string, string][] = [['active', '已启用'], ['provisioning', '配置中'], ['disabled', '已禁用']]

function listSearch({ q, status, sort, page, page_size, archived }: Filters): Filters {
  return { q, status, sort, page, page_size, archived }
}

function canArchive(user: User) {
  return user.status === 'disabled' && user.subscription_state === 'revoked'
}

function UserIdentity({ user, search }: { user: User; search: Filters }) {
  return <Link to="/users/$userId" params={{ userId: user.id }} search={search} className="entity-link min-w-0 max-w-64"
    aria-label={'管理详情：' + user.display_name}>
    <span className="avatar" aria-hidden="true">{[...user.display_name][0]}</span>
    <span className="min-w-0 break-words"><strong>{user.display_name}</strong>{user.note && <small>{user.note}</small>}</span>
  </Link>
}

function UserStatus({ user }: { user: User }) {
  return <div className="flex flex-wrap items-center gap-1.5">
    <StatusBadge status={user.status} />
    {user.archived && <span className="protocol-tag">已归档</span>}
  </div>
}

function UserLimit({ user, evaluatedAt }: { user: User; evaluatedAt: number }) {
  const hasQuota = user.quota_limit_bytes !== '0'
  const expires = user.expires_at
  const expired = expires && Date.parse(expires) <= evaluatedAt
  return <div className="space-y-1 text-xs">
    <div className="tabular-nums">{user.quota_state === 'unknown'
      ? <span className="text-warning">用量未知{hasQuota && ' / ' + formatBytes(user.quota_limit_bytes)}</span>
      : hasQuota ? formatBytes(user.quota_used_bytes) + ' / ' + formatBytes(user.quota_limit_bytes)
      : user.quota_used_bytes !== '0' ? formatBytes(user.quota_used_bytes) + ' · 不限' : '不限流量'}</div>
    {user.quota_state === 'exceeded' && <div className="text-destructive">配额已用完</div>}
    {user.quota_state === 'warning' && <div className="text-warning">接近配额上限</div>}
    {(user.quota_reset_day ?? 0) > 0 && <div className="text-muted-foreground">每月 {user.quota_reset_day} 日重置</div>}
    <div className={expired ? 'text-destructive' : 'text-muted-foreground'}>
      {expires ? (expired ? '已到期 ' : '到期 ') + formatTime(expires) : '永久有效'}
    </div>
  </div>
}

function AccessLink({ user, search }: { user: User; search: Filters }) {
  return <Link to="/users/$userId" params={{ userId: user.id }} search={{ ...search, user_view: 'access' }}
    className="inline-flex h-8 items-center gap-1 rounded-md px-1.5 text-xs font-medium text-primary hover:bg-primary/5 hover:underline whitespace-nowrap"
    aria-label={'访问与交付：' + user.display_name}>访问与交付 <ChevronRight size={14} aria-hidden="true" /></Link>
}

function UserRecords({ items, search, stale, filterKey }: { items: User[]; search: Filters; stale: boolean; filterKey: string }) {
  const [selectionState, setSelectionState] = useState<{ scope: string; ids: string[] }>({ scope: filterKey, ids: [] })
  const selected = useMemo(() => selectionState.scope === filterKey ? selectionState.ids : [], [selectionState, filterKey])
  const setSelected = useCallback((next: string[] | ((prev: string[]) => string[])) => {
    setSelectionState(prev => {
      const base = prev.scope === filterKey ? prev.ids : []
      return { scope: filterKey, ids: typeof next === 'function' ? next(base) : next }
    })
  }, [filterKey])
  const [evaluatedAt] = useState(Date.now)
  const compact = useCompactContainer()
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), staleTime: 60_000 })
  const groupMap = useMemo(() => new Map((groupsQuery.data ?? []).map(g => [g.id, g.name])), [groupsQuery.data])
  const selectedUsers = items.filter(user => selected.includes(user.id))
  const toArchive = items.filter(user => canArchive(user) && user.archived === (search.archived === 'true'))
  const allSelected = items.length > 0 && selectedUsers.length === items.length
  const restore = selectedUsers.length > 0 && selectedUsers.every(user => canArchive(user) && user.archived)
  const archive = selectedUsers.length > 0 && selectedUsers.every(user => canArchive(user) && !user.archived)
  const canDeleteSelected = selectedUsers.length > 0 && selectedUsers.every(canArchive)
  const selection = useCallback((user: User) => <Checkbox
    aria-label={'选择 ' + user.display_name + ' ' + user.id}
    checked={selected.includes(user.id)}
    disabled={stale}
    onCheckedChange={value => setSelected(checked => value
      ? checked.includes(user.id) ? checked : [...checked, user.id]
      : checked.filter(id => id !== user.id))}
  />, [selected, setSelected, stale])
  const columns = useMemo<DisplayColumn<User>[]>(() => [
    { id: 'select', label: '选择', render: selection },
    { id: 'identity', label: '用户', defaultSortDir: 'asc', sortValue: user => user.display_name, render: user => <UserIdentity user={user} search={search} /> },
    { id: 'state', label: '状态', defaultSortDir: 'asc', sortValue: user => user.status, render: user => <UserStatus user={user} /> },
    { id: 'grants', label: '可用节点', sortValue: user => user.node_count, render: user => <div className="text-sm"><strong className="font-medium tabular-nums">{user.node_count} 个节点</strong><div className="max-w-36 text-xs text-muted-foreground break-words"><UserGroupNames user={user} groupMap={groupMap} /></div></div> },
    { id: 'limit', label: '用量 / 有效期', sortValue: user => BigInt(user.quota_used_bytes || '0'), render: user => <UserLimit user={user} evaluatedAt={evaluatedAt} /> },
    { id: 'subscription', label: '订阅', defaultSortDir: 'asc', sortValue: user => user.subscription_state, render: user => <StatusBadge status={user.subscription_state} /> },
    { id: 'actions', label: '操作', render: user => <div className="flex flex-wrap items-center gap-2"><UserQuickDrawerButton user={user} search={search} stale={stale} /><QuickSubscriptionButton user={user} search={search} />{!stale && !user.archived && <EditUserButton user={user} compact />}<AccessLink user={user} search={search} /></div> },
  ], [selection, search, groupMap, evaluatedAt, stale])
  const clear = () => setSelected([])
  if (!items.length) return <DataState />
  return <>
    <div className="flex flex-wrap items-center gap-2 px-4 py-2.5 sm:px-5" role="group" aria-label="批量选择">
      <span className="mr-1 text-xs text-muted-foreground" aria-live="polite">{selectedUsers.length ? '已选 ' + selectedUsers.length + ' 位' : '本页 ' + items.length + ' 位'}</span>
      <Button size="sm" variant="ghost" disabled={stale} onClick={() => setSelected(allSelected ? [] : items.map(user => user.id))}>
        {allSelected ? '取消全选本页' : '全选本页用户'}
      </Button>
      {!!toArchive.length && <Button size="sm" variant="ghost" disabled={stale} onClick={() => setSelected(toArchive.map(user => user.id))}>
        {search.archived === 'true' ? '选择本页已归档用户' : '选择本页可归档用户'}
      </Button>}
      {!!selectedUsers.length && <Button size="sm" variant="ghost" onClick={clear}>清空选择</Button>}
      {!stale && !!selectedUsers.length && <BatchEditUsersButton users={selectedUsers} onDone={clear} />}
      {!stale && (restore || archive) && <ArchiveUsersButton users={selectedUsers} restore={restore} onDone={clear} />}
      {!stale && canDeleteSelected && <DeleteUsersButton users={selectedUsers} onDone={clear} />}
    </div>
    {!compact ? (
      <div className="desktop-table"><DataTable data={items} columns={columns} rowId={user => user.id} /></div>
    ) : (
      <div className="mobile-cards" aria-label="用户列表">{items.map(user => <article className="mobile-record" key={user.id}>
        <div className="flex min-w-0 items-start justify-between gap-3">
          <UserIdentity user={user} search={search} />
          {selection(user)}
        </div>
        <div className="mt-2 flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
          <div className="flex flex-wrap items-center gap-1.5"><UserStatus user={user} /><StatusBadge status={user.subscription_state} /></div>
          <div className="flex flex-wrap items-center gap-2"><UserQuickDrawerButton user={user} search={search} stale={stale} /><QuickSubscriptionButton user={user} search={search} />{!stale && !user.archived && <EditUserButton user={user} compact />}<AccessLink user={user} search={search} /></div>
        </div>
        <div className="mt-2 flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 text-xs text-muted-foreground"><strong className="text-foreground tabular-nums">{user.node_count} 个节点</strong><div className="break-words"><UserGroupNames user={user} groupMap={groupMap} /></div></div>
          <UserLimit user={user} evaluatedAt={evaluatedAt} />
        </div>
      </article>)}</div>
    )}
  </>
}

export function UsersPage() {
  const { filters: raw, update } = useFilters()
  const filters = listSearch(raw)
  const filterKey = JSON.stringify(filters)
  const query = useQuery({
    queryKey: ['users', filters],
    queryFn: ({ signal }) => api.users(filters, signal),
    placeholderData: keepPreviousData,
    refetchInterval: q => q.state.data?.items.some(user => user.status === 'provisioning' || user.subscription_state === 'pending' || user.subscription_state === 'revoke_pending') ? 2000 : false,
  })
  return <>
    <PageHeader title="用户与授权" description="添加用户、分配节点组，并快速复制或管理订阅链接。"
      action={<div className="flex flex-wrap items-center gap-2"><BatchCreateUsersButton /><CreateUserButton /></div>} />
    {query.data && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <section className="panel [&_.pagination]:flex-wrap" aria-label="用户管理列表">
      <FilterBar placeholder="搜索用户名称…" filters={filters} onChange={update} statuses={userStates} archive />
      {filters.archived === 'true' && <p className="px-4 pt-3 text-xs text-muted-foreground sm:px-5">恢复归档不会自动重新启用。</p>}
      {!query.data ? (
        <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
      ) : <>
        <UserRecords filterKey={filterKey} items={query.data.items} search={filters} stale={!!query.error} />
        <Pagination data={query.data} onChange={update} showPageSize />
      </>}
    </section>
  </>
}

function NodeSharePopover({ user, nodeId, nodeName, protocols }: {
  user: User
  nodeId: string
  nodeName: string
  protocols: string[]
}) {
  const [open, setOpen] = useState(false)
  const { copiedKey: copiedUri, copy } = useCopyFeedback()
  const [activeUri, setActiveUri] = useState<string | null>(null)
  const fetchLinks = useMutation({
    gcTime: 0,
    mutationFn: () => api.subscriptionLink(user.id, crypto.randomUUID()),
  })

  if (user.archived || user.status !== 'active' || user.subscription_state !== 'published') return null

  const allNodes: Schema['SubscriptionNodeURI'][] = fetchLinks.data?.nodes ?? []
  const matched = allNodes.filter(item => {
    const lower = item.name.toLowerCase()
    const protoMatch = protocols.length === 0 || protocols.includes(item.protocol.toLowerCase())
    return (lower.includes(nodeId.toLowerCase()) || item.name.includes(nodeName)) && protoMatch
  })
  const visibleNodes = matched.length > 0 ? matched : allNodes.filter(item =>
    item.name.toLowerCase().includes(nodeId.toLowerCase()) || item.name.includes(nodeName),
  )

  const handleOpenChange = (next: boolean) => {
    setOpen(next)
    if (next && !fetchLinks.data && !fetchLinks.isPending) {
      fetchLinks.mutate()
    }
    if (!next) {
      setActiveUri(null)
    }
  }

  const content = (
    <div className="w-72 space-y-2.5">
      {fetchLinks.isPending && <p className="py-2 text-xs text-muted-foreground">正在获取单节点分享链接…</p>}
      {fetchLinks.error && <p className="text-xs text-destructive">{fetchLinks.error.message}</p>}
      {fetchLinks.data && visibleNodes.length === 0 && (
        <p className="text-xs text-muted-foreground">当前发布的订阅中暂未匹配到该节点的单条 URI，请等待授权同步完成后重试。</p>
      )}
      {visibleNodes.length > 0 && (
        <ul className="divide-y">
          {visibleNodes.map((item, idx) => {
            const selected = activeUri === item.uri || (activeUri === null && idx === 0)
            return (
              <li key={`${item.name}-${idx}`} className="py-2 first:pt-0 last:pb-0 space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate text-xs font-medium">{item.name}</span>
                      <Tag className="!m-0 text-[10px]">{item.protocol.toUpperCase()}</Tag>
                    </div>
                  </div>
                  <Space size={4}>
                    <AntButton
                      size="small"
                      type={selected ? 'primary' : 'default'}
                      ghost={selected}
                      onClick={() => setActiveUri(item.uri)}
                    >
                      码
                    </AntButton>
                    <AntButton
                      size="small"
                      icon={copiedUri === item.uri ? <Check size={12} /> : <Copy size={12} />}
                      onClick={() => copy(item.uri, `已复制节点分享链接：${item.name}`, item.uri)}
                    >
                      {copiedUri === item.uri ? '已复制' : '复制'}
                    </AntButton>
                  </Space>
                </div>
                {selected && (
                  <div className="flex flex-col items-center gap-1.5 rounded-md border bg-muted/20 p-2">
                    <div className="rounded bg-white p-1.5">
                      <QRCodeSVG value={item.uri} size={136} title={`${item.name} 二维码`} />
                    </div>
                    <code className="w-full truncate text-[10px] text-muted-foreground" title={item.uri}>{item.uri}</code>
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )

  return (
    <Popover
      open={open}
      onOpenChange={handleOpenChange}
      trigger="click"
      placement="bottomRight"
      title={`单节点分享：${nodeName}`}
      content={content}
    >
      <AntButton size="small" icon={<QrCode size={12} />} aria-label={`分享节点 ${nodeName}`}>
        分享 / 扫码
      </AntButton>
    </Popover>
  )
}

function UserEndpointsPanel({ user, stale }: { user: User; stale: boolean }) {
  const titleId = useId()
  const client = useQueryClient()
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), staleTime: 60_000 })
  const nodesQuery = useAllNodesForGrants(!user.archived)
  const activeEndpoints = user.active_endpoints ?? []

  const quickRemoveEndpoint = useMutation({
    mutationFn: ({ nodeId, inboundId, tag }: { nodeId: string; inboundId: string; tag: string }) =>
      api.updateInboundUsers(nodeId, inboundId, { remove_user_ids: [user.id], reason: `从用户详情移除协议 ${tag}` }, crypto.randomUUID()),
    onSuccess: async (_, vars) => {
      toast.success(`已撤销此用户对协议「${vars.tag}」的访问权限`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['user', user.id] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['node', vars.nodeId] }),
        client.invalidateQueries({ queryKey: ['node-config', vars.nodeId] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
    },
    onError: error => {
      toast.error(error.message)
    },
  })

  const groupedActive = new Map<string, { node_id: string; node_name: string; items: typeof activeEndpoints }>()
  for (const ep of activeEndpoints) {
    const bucket = groupedActive.get(ep.node_id) ?? { node_id: ep.node_id, node_name: ep.node_name, items: [] }
    bucket.items.push(ep)
    groupedActive.set(ep.node_id, bucket)
  }

  // Surface nodes that belong to the user's granted groups yet currently have 0 managed protocols.
  const groupNodeIds = new Set(
    (groupsQuery.data ?? [])
      .filter(g => user.group_ids.includes(g.id))
      .flatMap(g => g.node_ids),
  )
  const emptyGroupNodes = (nodesQuery.data ?? []).filter(n =>
    groupNodeIds.has(n.id) &&
    n.enabled !== false &&
    !groupedActive.has(n.id) &&
    grantableNodeEndpoints(n).length === 0,
  )

  const canQuickEdit = !stale && !user.archived && user.status !== 'disabled'

  return (
    <section className="panel p-5 sm:p-6 space-y-5" aria-labelledby={titleId}>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 id={titleId}>已授权节点与协议</h2>
          <p className="mt-1 text-xs text-muted-foreground">
            当前生效 {groupedActive.size} 台节点 · {activeEndpoints.length} 个协议入口（支持单节点分享扫码、一键移除单个协议，或右上角精细勾选增删）。
          </p>
        </div>
        {!stale && !user.archived && (
          user.status === 'disabled'
            ? <EnableUserButton user={user} />
            : <UserGrantsButton user={user} label="编辑节点与协议" variant="default" size="sm" />
        )}
      </div>

      {groupedActive.size > 0 || emptyGroupNodes.length > 0 ? (
        <div className="grid gap-4 md:grid-cols-2">
          {[...groupedActive.values()].map(group => {
            const nodeObj = nodesQuery.data?.find(n => n.id === group.node_id)
            const unmanaged = nodeObj ? unmanagedProxyInboundsCount(nodeObj) : 0
            return (
              <div key={group.node_id} className="rounded-xl border bg-muted/15 p-4 space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Link
                    to="/nodes/$nodeId"
                    params={{ nodeId: group.node_id }}
                    search={{ node_view: 'config' }}
                    className="inline-flex items-center gap-1.5 text-sm font-semibold text-foreground hover:text-primary hover:underline"
                  >
                    <Server size={14} className="text-primary" />
                    <span>{group.node_name}</span>
                    <code className="text-xs font-normal text-muted-foreground">{group.node_id}</code>
                  </Link>
                  <div className="flex items-center gap-1.5">
                    <NodeSharePopover
                      user={user}
                      nodeId={group.node_id}
                      nodeName={group.node_name}
                      protocols={group.items.map(ep => ep.protocol.toLowerCase())}
                    />
                    <Tag className="!m-0">{group.items.length} 个入口</Tag>
                  </div>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {group.items.map(ep => (
                    <span
                      key={ep.inbound_id}
                      className="inline-flex items-center gap-1 rounded-md border bg-background px-2 py-1 text-xs"
                    >
                      <Tag color={ep.verified ? 'blue' : 'processing'} className="!m-0 !border-0 !bg-transparent !px-0">
                        {ep.protocol.toUpperCase()} · {ep.tag}{ep.port > 0 ? `:${ep.port}` : ''}
                        {!ep.verified && ' (同步中)'}
                      </Tag>
                      {canQuickEdit && (
                        <Popconfirm
                          title={`移除「${ep.tag}」访问权限？`}
                          description={`仅撤销「${user.display_name}」在此协议入口的凭据，不影响其他协议。`}
                          okText="确认移除"
                          cancelText="取消"
                          onConfirm={() => quickRemoveEndpoint.mutate({ nodeId: ep.node_id, inboundId: ep.inbound_id, tag: ep.tag })}
                        >
                          <button
                            type="button"
                            disabled={quickRemoveEndpoint.isPending}
                            aria-label={`移除协议 ${ep.tag}`}
                            title={`移除协议 ${ep.tag}`}
                            className="ml-0.5 inline-flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:bg-destructive/15 hover:text-destructive disabled:opacity-40"
                          >
                            <X size={11} />
                          </button>
                        </Popconfirm>
                      )}
                    </span>
                  ))}
                </div>
                {unmanaged > 0 && (
                  <div className="text-[11px] text-muted-foreground">
                    该节点另有 {unmanaged} 个本地协议未加入订阅 ·{' '}
                    <Link to="/nodes/$nodeId" params={{ nodeId: group.node_id }} search={{ node_view: 'config' }} className="text-primary hover:underline">
                      去节点开启 <ArrowUpRight size={11} className="inline" />
                    </Link>
                  </div>
                )}
              </div>
            )
          })}
          {emptyGroupNodes.map(node => {
            const unmanaged = unmanagedProxyInboundsCount(node)
            return (
              <div key={node.id} className="rounded-lg border border-dashed border-warning/60 bg-warning/5 p-3.5 space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-sm font-medium">
                    <Server size={14} className="text-warning" />
                    <span>{node.name}</span>
                    <code className="text-xs text-muted-foreground">{node.id}</code>
                  </span>
                  <Tag color="warning" className="!m-0">暂无已托管协议</Tag>
                </div>
                <p className="text-xs text-muted-foreground">
                  该节点已在授权组内，但当前没有已加入订阅的协议{unmanaged > 0 ? `（检测到 ${unmanaged} 个本地协议尚未开启托管）` : ''}。
                </p>
                <Link
                  to="/nodes/$nodeId"
                  params={{ nodeId: node.id }}
                  search={{ node_view: 'config' }}
                  className="inline-flex items-center gap-1 text-xs font-medium text-primary hover:underline"
                >
                  前往节点开启协议托管 <ArrowUpRight size={12} />
                </Link>
              </div>
            )
          })}
        </div>
      ) : (
        <Empty
          image={Empty.PRESENTED_IMAGE_SIMPLE}
          description={user.status === 'disabled' ? '用户当前已禁用，重新启用后将恢复授权节点与协议。' : '暂未分配可用协议入口，请点击右上角「编辑节点与协议」进行分配。'}
          className="!my-4"
        />
      )}
    </section>
  )
}

function UserOverview({ user, stale, search }: { user: User; stale: boolean; search: Filters }) {
  const infoTitle = useId(), usageTitle = useId()
  const hasQuota = user.quota_limit_bytes !== '0'
  const quota = user.quota_used_percent
  const usageKnown = user.quota_state !== 'unknown'
  return <div className="space-y-5">
    <div className="grid items-stretch gap-5 lg:grid-cols-2">
      <section className="panel flex flex-col p-5 sm:p-6" aria-labelledby={infoTitle}>
        <div className="flex min-h-8 flex-wrap items-center justify-between gap-2">
          <h2 id={infoTitle}>用户信息</h2>
          {!stale && <EditUserButton user={user} size="sm" />}
        </div>
        <Descriptions className="mt-5" layout="vertical" size="small" column={{ xs: 1, sm: 2 }}
          items={[
            { key: 'id', label: '用户 ID', children: <code className="break-all">{user.id}</code> },
            { key: 'created', label: '创建时间', children: formatTime(user.created_at) },
            { key: 'groups', label: '授权来源', children: <span className="break-words"><UserGroupNames user={user} /></span> },
            { key: 'revision', label: '配置版本', children: 'v' + user.revision },
            { key: 'nodes', label: '可用节点', children: user.node_count + ' 个' },
            { key: 'subscription', label: '订阅状态', children: <StatusBadge status={user.subscription_state} /> },
          ]} />
        <div className="mt-auto border-t pt-3.5"><AccessLink user={user} search={search} /></div>
      </section>
      <section className="panel flex flex-col p-5 sm:p-6" aria-labelledby={usageTitle}>
        <div className="flex min-h-8 flex-wrap items-center justify-between gap-2">
          <h2 id={usageTitle}>有效期与配额</h2>
          {usageKnown && !stale && !user.archived && <ResetUserQuotaButton user={user} />}
        </div>
        <dl className="mt-2">
          <KeyValue label="有效期至">{user.expires_at ? formatTime(user.expires_at, true) : '永久有效'}</KeyValue>
          <KeyValue label="流量配额">{hasQuota ? formatBytes(user.quota_limit_bytes) : '不限制'}</KeyValue>
          <KeyValue label="自动重置">{(user.quota_reset_day ?? 0) > 0
            ? <Tag color="blue" className="!m-0">每月 {user.quota_reset_day} 日（UTC+8）</Tag>
            : <span className="text-muted-foreground">未开启</span>}</KeyValue>
          <KeyValue label="已用流量">{usageKnown ? <>
            <span className="tabular-nums">{formatBytes(user.quota_used_bytes)}</span>
            <span className="block text-xs text-muted-foreground">上传 {formatBytes(user.quota_upload_bytes)} · 下载 {formatBytes(user.quota_download_bytes)}</span>
          </> : <span className="text-warning" role="status">流量库暂不可用，用量未知，暂不能重置。</span>}</KeyValue>
        </dl>
        {usageKnown && hasQuota && <div className="mt-3">
          <p className="text-sm tabular-nums">已用 {quota.toFixed(1)}%
            {user.quota_state === 'exceeded' ? <span className="ml-2 text-destructive">配额已用完</span>
              : user.quota_state === 'warning' ? <span className="ml-2 text-warning">接近配额上限</span> : null}</p>
          <Progress percent={Math.max(0, Math.min(quota, 100))} showInfo={false} status={user.quota_state === 'exceeded' ? 'exception' : 'normal'} aria-label="配额用量" />
        </div>}
      </section>
    </div>
    <UserEndpointsPanel user={user} stale={stale} />
  </div>
}

function UserAccessArea({ user, stale, onDelete }: {
  user: User
  stale: boolean
  onDelete: () => Promise<unknown>
}) {
  const title = useId()
  return <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
    <SubscriptionDelivery key={user.id + ':' + user.revision + ':' + user.subscription_generation} user={user} userStale={stale} />
    <div className="space-y-4">
      <section className="panel p-4 sm:p-5" aria-labelledby={title}>
        <h2 id={title}>节点授权</h2>
        <dl className="mt-2">
          <KeyValue label="授权组"><UserGroupNames user={user} /></KeyValue>
          <KeyValue label="授权节点">{user.node_count} 个</KeyValue>
        </dl>
        {user.archived ? (
          <p className="mt-3 text-sm leading-relaxed text-muted-foreground">该用户已归档。恢复到列表后仍保持禁用，需要访问时再重新启用。</p>
        ) : (
          <p className="mt-3 text-sm leading-relaxed text-muted-foreground">
            节点授权下发与订阅发布分别确认。
            <Link to="/operations" search={{}} className="ml-1 text-primary hover:underline">查看操作记录 <ArrowRight size={13} className="inline" aria-hidden="true" /></Link>
          </p>
        )}
        {!stale && !user.archived && <div className="mt-4">
          {user.status === 'disabled' ? <EnableUserButton user={user} /> : <UserGrantsButton user={user} />}
        </div>}
      </section>
      {!stale && <section className="panel p-4 sm:p-5 space-y-3" key={user.id} aria-label="账号管理操作">
        <h2 className="text-sm font-semibold">
          {user.archived ? '归档与删除' : user.status === 'disabled' ? '归档与删除' : '密码与停用'}
        </h2>
        {user.archived ? <>
          <p className="text-sm text-muted-foreground">可随时恢复到默认列表，或永久删除此账号。</p>
          <div className="flex flex-wrap gap-2"><ArchiveUsersButton users={[user]} restore /><DeleteUsersButton users={[user]} onDone={onDelete} /></div>
        </> : user.status === 'disabled' ? (
          canArchive(user)
            ? <>
              <p className="text-sm text-muted-foreground">可归档收起（保留记录），或直接永久删除此用户。</p>
              <div className="flex flex-wrap gap-2"><ArchiveUsersButton users={[user]} /><DeleteUsersButton users={[user]} onDone={onDelete} /></div>
            </>
            : <p className="text-sm text-muted-foreground">正在撤销节点权限与订阅，完成后可归档或删除。</p>
        ) : <>
          <p className="text-sm text-muted-foreground">轮换密码会使旧密码失效；禁用将立即撤销节点权限与订阅。</p>
          <div className="flex flex-wrap gap-2"><RotateCredentialsButton user={user} /><DisableUserButton user={user} /></div>
        </>}
      </section>}
    </div>
  </div>
}

export function UserDetail() {
  const { userId } = useParams({ from: '/users/$userId' })
  const search = useSearch({ from: '/users/$userId' })
  const navigate = useNavigate()
  const back = listSearch(search)
  const view = search.user_view ?? 'overview'
  const query = useQuery({
    queryKey: ['user', userId],
    queryFn: ({ signal }) => api.user(userId, signal),
    refetchInterval: q => q.state.data?.subscription_state === 'pending' || q.state.data?.subscription_state === 'revoke_pending' ? 2000 : false,
  })
  const user = query.data
  const switchView = (next: UserView) => navigate({
    to: '/users/$userId', params: { userId }, search: { ...back, user_view: next === 'overview' ? undefined : next },
  })
  return <>
    <Link to="/users" search={back} className="back-link"><ArrowLeft size={15} aria-hidden="true" />返回用户列表</Link>
    {!user ? (
      <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
    ) : <>
      <div className="page-heading">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <h1 className="min-w-0 break-words">{user.display_name}</h1>
            <UserStatus user={user} />
          </div>
          <p className="break-words">{user.note || '用户身份、授权与订阅'}</p>
        </div>
      </div>
      <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />
      <WorkspaceTabs value={view} options={userViews} label="用户详情导航" onChange={next => { void switchView(next) }} />
      <div className="mt-4 min-w-0">
        {view === 'overview' && <UserOverview key={user.id} user={user} stale={!!query.error} search={back} />}
        {view === 'access' && <UserAccessArea key={user.id} user={user} stale={!!query.error} onDelete={() =>
          navigate({ to: '/users', search: { ...back, archived: back.archived ?? 'true' } })} />}
        {view === 'audit' && <div className="grid items-stretch gap-4 lg:grid-cols-2"><UserAudit user={user} /><UserSubscriptionAccess userId={user.id} /></div>}
      </div>
    </>}
  </>
}
