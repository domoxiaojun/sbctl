import { useCallback, useEffect, useId, useMemo, useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { Button as AntButton, Popover, Progress, Tag } from 'antd'
import { ArrowLeft, ArrowRight, BarChart3, ChevronRight, MoreHorizontal } from 'lucide-react'
import { api } from '@/api/client'
import type { Filters, User, UserAttentionFilter, UserSubStateFilter } from '@/api/types'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { DataState, FilterBar, FilterSelect, KeyValue, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { GroupManagerButton } from '@/components/business/node-group-manager'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { CreateUserButton, DisableUserButton, EnableUserButton } from '@/components/business/user-actions'
import { BatchCreateUsersButton, BatchEditUsersButton } from '@/components/business/user-batch'
import { BatchGrantsUsersButton } from '@/components/business/user-batch-grants'
import { BatchResetUsersQuotaButton, BatchToggleUsersButton } from '@/components/business/user-bulk-ops'
import { UserQuickExtendBar } from '@/components/business/user-quick-extend'
import { UserEndpointsPanel } from '@/components/business/user-endpoints-panel'
import { UserGrantsButton } from '@/components/business/user-grants'
import { UserSubscriptionAccess } from '@/components/business/user-subscription-access'
import { QuickSubscriptionButton, SubscriptionDelivery } from '@/components/business/subscription-delivery'
import { StatusBadge } from '@/components/business/status'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { ArchiveUsersButton, DeleteUsersButton, EditUserButton, ResetUserQuotaButton, RotateCredentialsButton, UserAudit, UserGroupNames } from '@/components/business/user-management'
import { UserQuickDrawerButton } from '@/components/business/user-quick-drawer'
import { EmbeddedUserTraffic } from '@/components/business/traffic-user-scope'
import { useCompactContainer } from '@/hooks/use-mobile'
import { formatBytes, formatTime } from '@/lib/format'
import { useI18n } from '@/lib/i18n'

const userViews = [
  { value: 'overview', label: '用户概况' },
  { value: 'traffic', label: '流量分析' },
  { value: 'access', label: '访问与交付' },
  { value: 'audit', label: '审计记录' },
] as const
type UserView = (typeof userViews)[number]['value']
const userStates: [string, string][] = [['active', '已启用'], ['provisioning', '配置中'], ['disabled', '已禁用']]

function listSearch({ q, status, sort, page, page_size, archived, group_id, subscription_state, attention }: Filters): Filters {
  return { q, status, sort, page, page_size, archived, group_id, subscription_state, attention }
}

function canArchive(user: User) {
  return user.status === 'disabled' && user.subscription_state === 'revoked'
}

function UserIdentity({ user, search }: { user: User; search: Filters }) {
  return <Link to="/users/$userId" params={{ userId: user.id }} search={search} className="entity-link min-w-0 sm:max-w-64"
    aria-label={'管理详情：' + user.display_name}>
    <span className="avatar" aria-hidden="true" data-no-i18n="">{[...user.display_name][0]}</span>
    <span className="min-w-0 break-words" data-no-i18n=""><strong>{user.display_name}</strong>{user.note && <small>{user.note}</small>}</span>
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
    {((user.max_online_ips ?? 0) > 0 || (user.online_ip_count ?? 0) > 0) && (
      <div className={(user.max_online_ips ?? 0) > 0 && (user.online_ip_count ?? 0) > (user.max_online_ips ?? 0) ? 'text-destructive tabular-nums' : 'text-muted-foreground tabular-nums'}>
        在线 IP {user.online_ip_count ?? 0}{(user.max_online_ips ?? 0) > 0 ? ` / ${user.max_online_ips}` : ''}
      </div>
    )}
    <div className={expired ? 'text-destructive' : 'text-muted-foreground'}>
      {expires ? (expired ? '已到期 ' : '到期 ') + formatTime(expires) : '永久有效'}
    </div>
  </div>
}

function UserRowMoreActions({ user, stale }: { user: User; stale: boolean }) {
  const [open, setOpen] = useState(false)
  return (
    <Popover
      open={open}
      onOpenChange={setOpen}
      trigger="click"
      placement="bottomRight"
      arrow={false}
      styles={{ container: { padding: 6 } }}
      content={
        <div className="flex min-w-28 flex-col gap-1">
          <Link
            to="/usage"
            search={{ traffic_view: 'ledger', user_id: user.id }}
            onClick={() => setOpen(false)}
            className="inline-flex h-8 items-center gap-2 rounded-md px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-muted whitespace-nowrap"
          >
            <BarChart3 size={13} className="text-muted-foreground" />
            <span>查看流量</span>
          </Link>
          {!stale && !user.archived && (
            <div className="[&_button]:w-full [&_button]:justify-start [&_button]:border-0 [&_button]:bg-transparent [&_button]:px-2.5 [&_button]:shadow-none [&_button]:hover:bg-muted">
              <EditUserButton user={user} compact />
            </div>
          )}
        </div>
      }
    >
      <AntButton
        size="small"
        aria-label={`更多操作：${user.display_name}`}
        icon={<MoreHorizontal size={14} />}
      />
    </Popover>
  )
}

function AccessLink({ user, search }: { user: User; search: Filters }) {
  return <Link to="/users/$userId" params={{ userId: user.id }} search={{ ...search, user_view: 'access' }}
    className="inline-flex h-8 items-center gap-1 rounded-md px-1.5 text-xs font-medium text-primary hover:bg-primary/5 hover:underline whitespace-nowrap"
    aria-label={'访问与交付：' + user.display_name}>访问与交付 <ChevronRight size={14} aria-hidden="true" /></Link>
}

function UserRecords({ items, search, stale, filterKey, evaluatedAt }: { items: User[]; search: Filters; stale: boolean; filterKey: string; evaluatedAt: number }) {
  const [selectionState, setSelectionState] = useState<{ scope: string; ids: string[] }>({ scope: filterKey, ids: [] })
  const selected = useMemo(() => selectionState.scope === filterKey ? selectionState.ids : [], [selectionState, filterKey])
  const setSelected = useCallback((next: string[] | ((prev: string[]) => string[])) => {
    setSelectionState(prev => {
      const base = prev.scope === filterKey ? prev.ids : []
      return { scope: filterKey, ids: typeof next === 'function' ? next(base) : next }
    })
  }, [filterKey])
  const compact = useCompactContainer()
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), staleTime: 60_000 })
  const groupMap = useMemo(() => new Map((groupsQuery.data ?? []).map(g => [g.id, g.name])), [groupsQuery.data])
  const selectedUsers = items.filter(user => selected.includes(user.id))
  const toArchive = items.filter(user => canArchive(user) && user.archived === (search.archived === 'true'))
  const allSelected = items.length > 0 && selectedUsers.length === items.length
  const someSelected = selectedUsers.length > 0 && !allSelected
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
  const selectAllHeader = useMemo(() => (
    <div className="flex items-center">
      <Checkbox
        aria-label={allSelected ? '取消全选本页用户' : '全选本页用户'}
        checked={allSelected}
        indeterminate={someSelected}
        disabled={stale || !items.length}
        onCheckedChange={v => setSelected(v ? items.map(user => user.id) : [])}
      />
    </div>
  ), [allSelected, someSelected, stale, items, setSelected])
  const columns = useMemo<DisplayColumn<User>[]>(() => [
    { id: 'select', label: '选择', header: selectAllHeader, render: user => <div className="flex items-center">{selection(user)}</div> },
    { id: 'identity', label: '用户', defaultSortDir: 'asc', sortValue: user => user.display_name, render: user => <UserIdentity user={user} search={search} /> },
    { id: 'state', label: '状态', defaultSortDir: 'asc', sortValue: user => user.status, render: user => <UserStatus user={user} /> },
    { id: 'grants', label: '可用节点', sortValue: user => user.node_count, render: user => <div className="text-sm"><strong className="font-medium tabular-nums">{`${user.node_count} 个节点`}</strong><div className="max-w-36 text-xs text-muted-foreground break-words" data-no-i18n=""><UserGroupNames user={user} groupMap={groupMap} /></div></div> },
    { id: 'limit', label: '用量 / 有效期', sortValue: user => BigInt(user.quota_used_bytes || '0'), render: user => <UserLimit user={user} evaluatedAt={evaluatedAt} /> },
    { id: 'subscription', label: '订阅', defaultSortDir: 'asc', sortValue: user => user.subscription_state, render: user => <StatusBadge status={user.subscription_state} /> },
    { id: 'actions', label: '操作', render: user => <div className="user-row-actions flex items-center justify-end gap-1.5"><UserQuickDrawerButton user={user} search={search} stale={stale} /><QuickSubscriptionButton user={user} search={search} /><UserRowMoreActions user={user} stale={stale} /></div> },
  ], [selectAllHeader, selection, search, groupMap, evaluatedAt, stale])
  const clear = () => setSelected([])
  if (!items.length) return <DataState />
  return <>
    {selectedUsers.length > 0 && (
      <div className="flex flex-wrap items-center gap-2 border-b border-[var(--soft-border)] bg-[var(--surface-well)] px-4 py-2.5 sm:px-6" role="group" aria-label="批量选择">
        <span className="mr-1 text-xs font-medium text-foreground" aria-live="polite">已选 <strong className="tabular-nums">{selectedUsers.length}</strong> 位</span>
        {!!toArchive.length && !allSelected && <Button size="sm" variant="ghost" disabled={stale} onClick={() => setSelected(toArchive.map(user => user.id))}>
          {search.archived === 'true' ? '选择本页已归档用户' : '选择本页可归档用户'}
        </Button>}
        {selectedUsers.length > 0 && <>
          {!stale && <BatchGrantsUsersButton users={selectedUsers} onDone={clear} />}
          {!stale && <BatchEditUsersButton users={selectedUsers} onDone={clear} />}
          {!stale && <BatchResetUsersQuotaButton users={selectedUsers} onDone={clear} />}
          {!stale && <BatchToggleUsersButton users={selectedUsers} mode="enable" onDone={clear} />}
          {!stale && <BatchToggleUsersButton users={selectedUsers} mode="disable" onDone={clear} />}
          {!stale && (restore || archive) && <ArchiveUsersButton users={selectedUsers} restore={restore} onDone={clear} />}
          {!stale && canDeleteSelected && <DeleteUsersButton users={selectedUsers} onDone={clear} />}
          <Button size="sm" variant="ghost" onClick={clear}>清空选择</Button>
        </>}
      </div>
    )}
    {!compact ? (
      <div className="desktop-table"><DataTable data={items} columns={columns} rowId={user => user.id} /></div>
    ) : (
      <div className="mobile-cards" aria-label="用户列表">
        <div className="flex items-center justify-between px-1 pb-0.5 text-xs text-muted-foreground">
          <div className="flex items-center gap-2">{selectAllHeader}<span>全选本页</span></div>
          {selectedUsers.length > 0 && <span className="tabular-nums font-medium text-foreground">已选 {selectedUsers.length} 位</span>}
        </div>
        {items.map(user => <article className="mobile-record space-y-2.5" key={user.id}>
        <div className="flex min-w-0 items-start justify-between gap-3">
          <UserIdentity user={user} search={search} />
          <div className="pt-1">{selection(user)}</div>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <UserStatus user={user} />
          <StatusBadge status={user.subscription_state} />
        </div>
        <div className="surface-well flex flex-wrap items-start justify-between gap-3 rounded-lg px-3 py-2.5">
          <div className="min-w-0 text-xs text-muted-foreground"><strong className="text-foreground tabular-nums">{user.node_count} 个节点</strong><div className="break-words"><UserGroupNames user={user} groupMap={groupMap} /></div></div>
          <UserLimit user={user} evaluatedAt={evaluatedAt} />
        </div>
        <div className="user-row-actions flex flex-wrap items-center gap-1.5 pt-0.5">
          <UserQuickDrawerButton user={user} search={search} stale={stale} />
          <QuickSubscriptionButton user={user} search={search} />
          <UserRowMoreActions user={user} stale={stale} />
        </div>
      </article>)}</div>
    )}
  </>
}

export function UsersPage() {
  const { m } = useI18n()
  const navigate = useNavigate()
  const routeSearch = useSearch({ from: '/users' })
  const { filters: raw, update } = useFilters()
  const filters = listSearch(raw)
  const filterKey = JSON.stringify(filters)
  const [mountNow] = useState(Date.now)
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), staleTime: 60_000 })
  const query = useQuery({
    queryKey: ['users', filters],
    queryFn: ({ signal }) => api.users(filters, signal),
    placeholderData: keepPreviousData,
    refetchInterval: q => q.state.data?.items.some(user => user.status === 'provisioning' || user.subscription_state === 'pending' || user.subscription_state === 'revoke_pending') ? 2000 : false,
  })
  const evaluatedAt = Math.max(mountNow, query.dataUpdatedAt)
  useEffect(() => {
    if (routeSearch.action !== 'create') return
    window.dispatchEvent(new CustomEvent('sbctl:open-create-user'))
    void navigate({
      to: '/users',
      search: prev => ({ ...prev, action: undefined }),
      replace: true,
    })
  }, [routeSearch.action, navigate])
  const hasExtraFilters = !!filters.group_id || !!filters.subscription_state || !!filters.attention
  const resetExtra = () => {
    void update({ group_id: undefined, subscription_state: undefined, attention: undefined, page: 1 })
  }
  const groupOptions = [
    { value: 'all', label: '全部节点组' },
    ...(groupsQuery.data ?? []).map(g => ({ value: g.id, label: g.name })),
  ]
  const counts = query.data?.attention_counts
  const attentionChips: Array<{ value: UserAttentionFilter; label: string; count: number; tone: 'warning' | 'danger' }> = [
    { value: 'expiring_7d', label: '7 天内到期', count: counts?.expiring_7d ?? 0, tone: 'warning' },
    { value: 'expired', label: '已过期', count: counts?.expired ?? 0, tone: 'danger' },
    { value: 'quota_exceeded', label: '配额已用完', count: counts?.quota_exceeded ?? 0, tone: 'danger' },
    { value: 'quota_warning', label: '接近上限', count: counts?.quota_warning ?? 0, tone: 'warning' },
    { value: 'ip_exceeded', label: 'IP 超限', count: counts?.ip_exceeded ?? 0, tone: 'danger' },
  ]
  return <>
    <PageHeader title={m.users.title} description={m.users.description}
      action={<div className="flex flex-wrap items-center gap-2"><GroupManagerButton /><BatchCreateUsersButton /><CreateUserButton /></div>} />
    {query.data && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <section className="panel [&_.pagination]:flex-wrap" aria-label={m.users.title}>
      <FilterBar
        placeholder={m.users.searchPlaceholder}
        filters={filters}
        onChange={update}
        statuses={userStates}
        archive
        hasExtraFilters={hasExtraFilters}
        onResetExtra={resetExtra}
        extra={<>
          <FilterSelect
            label="按节点组筛选"
            value={filters.group_id ?? 'all'}
            onChange={v => { void update({ group_id: v === 'all' ? undefined : v, page: 1 }) }}
            options={groupOptions}
          />
          <FilterSelect
            label="按订阅状态筛选"
            value={filters.subscription_state ?? 'all'}
            onChange={v => { void update({ subscription_state: v === 'all' ? undefined : (v as UserSubStateFilter), page: 1 }) }}
            options={[
              { value: 'all', label: '全部订阅' },
              { value: 'published', label: '已发布' },
              { value: 'pending', label: '待发布' },
              { value: 'revoked', label: '已失效' },
              { value: 'revoke_pending', label: '作废中' },
            ]}
          />
        </>}
      />
      <div className="mobile-scroll-x flex flex-nowrap items-center gap-1.5 border-b border-[var(--soft-border)] px-3.5 py-2.5 text-xs sm:flex-wrap sm:px-4" role="group" aria-label="运营关注快捷筛选">
        <span className="shrink-0 text-muted-foreground mr-0.5">快捷关注：</span>
        <button
          type="button"
          onClick={() => { void update({ attention: undefined, page: 1 }) }}
          className={`shrink-0 rounded-md px-2.5 py-1 transition-colors whitespace-nowrap ${
            !filters.attention
              ? 'bg-[var(--accent)] font-medium text-[var(--accent-foreground)]'
              : 'bg-[var(--surface-well)] text-muted-foreground hover:text-foreground'
          }`}
        >
          全部
        </button>
        {attentionChips.map(chip => {
          const active = filters.attention === chip.value
          const highlight = chip.count > 0
          return (
            <button
              key={chip.value}
              type="button"
              onClick={() => { void update({ attention: active ? undefined : chip.value, page: 1 }) }}
              className={`inline-flex shrink-0 items-center gap-1.5 rounded-md px-2.5 py-1 transition-colors whitespace-nowrap ${
                active
                  ? 'bg-[var(--accent)] font-medium text-[var(--accent-foreground)]'
                  : highlight && chip.tone === 'danger'
                    ? 'bg-[var(--destructive-bg)] text-destructive hover:opacity-90'
                    : highlight && chip.tone === 'warning'
                      ? 'bg-[var(--warning-bg)] text-warning hover:opacity-90'
                      : 'bg-[var(--surface-well)] text-muted-foreground hover:text-foreground'
              }`}
            >
              <span>{chip.label}</span>
              <span className="tabular-nums font-semibold">{chip.count}</span>
            </button>
          )
        })}
        {(filters.attention === 'limited' || filters.attention === 'unlimited') && (
          <button
            type="button"
            onClick={() => { void update({ attention: undefined, page: 1 }) }}
            className="inline-flex shrink-0 items-center gap-1 rounded-md bg-[var(--accent)] px-2.5 py-1 font-medium text-[var(--accent-foreground)] whitespace-nowrap"
          >
            {filters.attention === 'limited' ? '有限配额 ×' : '不限流量 ×'}
          </button>
        )}
      </div>
      {filters.archived === 'true' && <p className="px-4 pt-3 text-xs text-muted-foreground sm:px-5">恢复归档不会自动重新启用。</p>}
      {!query.data ? (
        <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
      ) : <>
        <UserRecords filterKey={filterKey} items={query.data.items} search={filters} stale={!!query.error} evaluatedAt={evaluatedAt} />
        <Pagination data={query.data} onChange={update} showPageSize />
      </>}
    </section>
  </>
}

function UserOverview({ user, stale, search }: { user: User; stale: boolean; search: Filters }) {
  const infoTitle = useId(), usageTitle = useId()
  const hasQuota = user.quota_limit_bytes !== '0'
  const quota = user.quota_used_percent
  const usageKnown = user.quota_state !== 'unknown'
  return <div className="space-y-6">
    <div className="grid items-start gap-6 lg:grid-cols-2">
      <section className="panel flex flex-col p-4" aria-labelledby={infoTitle}>
        <div className="flex min-h-8 flex-wrap items-center justify-between gap-2 pb-3 border-b border-[var(--soft-border)]">
          <h2 id={infoTitle}>用户信息</h2>
          {!stale && <EditUserButton user={user} size="sm" />}
        </div>
        <dl className="mt-1">
          <KeyValue label="用户 ID"><code className="break-all">{user.id}</code></KeyValue>
          <KeyValue label="创建时间">{formatTime(user.created_at)}</KeyValue>
          <KeyValue label="节点组"><span className="break-words"><UserGroupNames user={user} /></span></KeyValue>
          <KeyValue label="配置版本">v{user.revision}</KeyValue>
          <KeyValue label="可用节点">{user.node_count} 个</KeyValue>
          <KeyValue label="订阅状态"><StatusBadge status={user.subscription_state} /></KeyValue>
        </dl>
        <div className="mt-3 border-t border-[var(--soft-border)] pt-3"><AccessLink user={user} search={search} /></div>
      </section>
      <section className="panel flex flex-col p-4" aria-labelledby={usageTitle}>
        <div className="flex min-h-8 flex-wrap items-center justify-between gap-2 pb-3 border-b border-[var(--soft-border)]">
          <h2 id={usageTitle}>有效期与配额</h2>
          {usageKnown && !stale && !user.archived && <ResetUserQuotaButton user={user} />}
        </div>
        <dl className="mt-1">
          <KeyValue label="有效期至">{user.expires_at ? formatTime(user.expires_at, true) : '永久有效'}</KeyValue>
          <KeyValue label="流量配额">{hasQuota ? formatBytes(user.quota_limit_bytes) : '不限制'}</KeyValue>
          <KeyValue label="自动重置">{(user.quota_reset_day ?? 0) > 0
            ? <Tag color="blue">每月 {user.quota_reset_day} 日（UTC+8）</Tag>
            : <span className="text-muted-foreground">未开启</span>}</KeyValue>
          <KeyValue label="并发在线 IP">
            <span className="tabular-nums">
              当前 {user.online_ip_count ?? 0} 个
              {(user.max_online_ips ?? 0) > 0
                ? ` / 上限 ${user.max_online_ips}（超限${user.ip_limit_action === 'disable' ? '自动停用' : '触发告警'}）`
                : ' · 不限制'}
            </span>
            {user.online_ips && user.online_ips.length > 0 && (
              <span className="block text-xs font-mono text-muted-foreground">{user.online_ips.slice(0, 6).join(', ')}{user.online_ips.length > 6 ? ` 等 ${user.online_ips.length} 个` : ''}</span>
            )}
          </KeyValue>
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
        {!stale && !user.archived && <UserQuickExtendBar user={user} />}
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
  return <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
    <SubscriptionDelivery key={user.id + ':' + user.revision + ':' + user.subscription_generation} user={user} userStale={stale} />
    <div className="space-y-6">
      <section className="panel p-4" aria-labelledby={title}>
        <h2 id={title}>节点授权</h2>
        <dl className="mt-2">
          <KeyValue label="节点组"><UserGroupNames user={user} /></KeyValue>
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
      {!stale && <section className="panel p-4 space-y-3" key={user.id} aria-label="账号管理操作">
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
        {view === 'traffic' && <EmbeddedUserTraffic key={user.id} userId={user.id} />}
        {view === 'access' && <UserAccessArea key={user.id} user={user} stale={!!query.error} onDelete={() =>
          navigate({ to: '/users', search: back })} />}
        {view === 'audit' && <div className="grid items-stretch gap-4 lg:grid-cols-2"><UserAudit user={user} /><UserSubscriptionAccess userId={user.id} /></div>}
      </div>
    </>}
  </>
}
