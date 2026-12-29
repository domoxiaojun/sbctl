import { useId } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { Descriptions, Progress, Tag } from 'antd'
import { ArrowLeft, ArrowRight } from 'lucide-react'
import { api } from '@/api/client'
import type { Filters, User } from '@/api/types'
import { DataState, FilterBar, KeyValue, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { WorkspaceTabs } from '@/components/business/workspace-tabs'
import { CreateUserButton, DisableUserButton, EnableUserButton } from '@/components/business/user-actions'
import { BatchCreateUsersButton } from '@/components/business/user-batch'
import { UserGrantsButton } from '@/components/business/user-grants'
import { UserSubscriptionAccess } from '@/components/business/user-subscription-access'
import { SubscriptionDelivery } from '@/components/business/subscription-delivery'
import { StatusBadge } from '@/components/business/status'
import { ArchiveUsersButton, DeleteUsersButton, EditUserButton, ResetUserQuotaButton, RotateCredentialsButton, UserAudit, UserGroupNames } from '@/components/business/user-management'
import { formatBytes, formatTime } from '@/lib/format'
import { UserRecords, AccessLink, UserStatus } from '@/components/business/user-records'
import { UserEndpointsPanel } from '@/components/business/user-endpoints'
import { canArchive } from '@/lib/user-archive'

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
        <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} variant="table" />
      ) : <>
        <UserRecords filterKey={filterKey} items={query.data.items} search={filters} stale={!!query.error} />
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
          <KeyValue label="使用分析"><Link className="text-primary hover:underline" to="/usage" search={{ traffic_view: 'managed-users', managed_user: user.id }}>查看各节点用量与每日趋势</Link></KeyValue>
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
          <p className="text-sm text-muted-foreground">禁用会停止订阅下载，并下发凭据撤销。请在操作记录中确认所有节点的回执。</p>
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
