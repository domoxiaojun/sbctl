import { useCallback, useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import { api } from '@/api/client'
import type { Filters, User } from '@/api/types'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { DataState } from '@/components/business/common'
import { BatchEditUsersButton } from '@/components/business/user-batch'
import { QuickSubscriptionButton } from '@/components/business/subscription-delivery'
import { StatusBadge } from '@/components/business/status'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { ArchiveUsersButton, DeleteUsersButton, EditUserButton, UserGroupNames } from '@/components/business/user-management'
import { UserQuickDrawer, UserQuickDrawerButton } from '@/components/business/user-quick-drawer'
import { useCompactContainer } from '@/hooks/use-mobile'
import { formatBytes, formatTime } from '@/lib/format'
import { canArchive } from '@/lib/user-archive'

function UserIdentity({ user, search }: { user: User; search: Filters }) {
  return <Link to="/users/$userId" params={{ userId: user.id }} search={search} className="entity-link min-w-0 max-w-64"
    aria-label={'管理详情：' + user.display_name}>
    <span className="avatar" aria-hidden="true">{[...user.display_name][0]}</span>
    <span className="min-w-0 break-words"><strong>{user.display_name}</strong>{user.note && <small>{user.note}</small>}</span>
  </Link>
}

export function UserStatus({ user }: { user: User }) {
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

export function AccessLink({ user, search }: { user: User; search: Filters }) {
  return <Link to="/users/$userId" params={{ userId: user.id }} search={{ ...search, user_view: 'access' }}
    className="inline-flex h-8 items-center gap-1 rounded-md px-1.5 text-xs font-medium text-primary hover:bg-primary/5 hover:underline whitespace-nowrap"
    aria-label={'访问与交付：' + user.display_name}>访问与交付 <ChevronRight size={14} aria-hidden="true" /></Link>
}

export function UserRecords({ items, search, stale, filterKey }: { items: User[]; search: Filters; stale: boolean; filterKey: string }) {
  const [selectionState, setSelectionState] = useState<{ scope: string; ids: string[] }>({ scope: filterKey, ids: [] })
  const selected = useMemo(() => selectionState.scope === filterKey ? selectionState.ids : [], [selectionState, filterKey])
  const setSelected = useCallback((next: string[] | ((prev: string[]) => string[])) => {
    setSelectionState(prev => {
      const base = prev.scope === filterKey ? prev.ids : []
      return { scope: filterKey, ids: typeof next === 'function' ? next(base) : next }
    })
  }, [filterKey])
  const [evaluatedAt] = useState(Date.now)
  const [previewUserId, setPreviewUserId] = useState<string | null>(null)
  const previewUser = useMemo(() => previewUserId ? items.find(u => u.id === previewUserId) ?? null : null, [items, previewUserId])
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
  const headerSelect = useMemo(() => <Checkbox
    aria-label={allSelected ? '取消全选本页' : '全选本页'}
    checked={allSelected}
    indeterminate={selectedUsers.length > 0 && !allSelected}
    disabled={stale || !items.length}
    onCheckedChange={checked => setSelected(checked ? items.map(user => user.id) : [])}
  />, [allSelected, selectedUsers.length, stale, items, setSelected])
  const columns = useMemo<DisplayColumn<User>[]>(() => [
    { id: 'select', label: '选择', headerRender: headerSelect, render: selection },
    { id: 'identity', label: '用户', defaultSortDir: 'asc', sortValue: user => user.display_name, render: user => <UserIdentity user={user} search={search} /> },
    { id: 'state', label: '状态', defaultSortDir: 'asc', sortValue: user => user.status, render: user => <UserStatus user={user} /> },
    { id: 'grants', label: '可用节点', sortValue: user => user.node_count, render: user => <div className="text-sm"><strong className="font-medium tabular-nums">{user.node_count} 个节点</strong><div className="max-w-36 text-xs text-muted-foreground break-words"><UserGroupNames user={user} groupMap={groupMap} /></div></div> },
    { id: 'limit', label: '用量 / 有效期', sortValue: user => BigInt(user.quota_used_bytes || '0'), render: user => <UserLimit user={user} evaluatedAt={evaluatedAt} /> },
    { id: 'subscription', label: '订阅', defaultSortDir: 'asc', sortValue: user => user.subscription_state, render: user => <StatusBadge status={user.subscription_state} /> },
    { id: 'actions', label: '操作', render: user => <div className="flex flex-wrap items-center gap-2"><UserQuickDrawerButton user={user} search={search} stale={stale} onOpen={target => setPreviewUserId(target.id)} /><QuickSubscriptionButton user={user} search={search} />{!stale && !user.archived && <EditUserButton user={user} compact />}<AccessLink user={user} search={search} /></div> },
  ], [headerSelect, selection, search, groupMap, evaluatedAt, stale])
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
      <div className="desktop-table"><DataTable data={items} columns={columns} rowId={user => user.id} selectedRowId={previewUserId} onRowClick={user => setPreviewUserId(user.id)} /></div>
    ) : (
      <div className="mobile-cards" aria-label="用户列表">{items.map(user => <article className="mobile-record" key={user.id}>
        <div className="flex min-w-0 items-start justify-between gap-3">
          <UserIdentity user={user} search={search} />
          {selection(user)}
        </div>
        <div className="mt-2 flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
          <div className="flex flex-wrap items-center gap-1.5"><UserStatus user={user} /><StatusBadge status={user.subscription_state} /></div>
          <div className="flex flex-wrap items-center gap-2"><UserQuickDrawerButton user={user} search={search} stale={stale} onOpen={target => setPreviewUserId(target.id)} /><QuickSubscriptionButton user={user} search={search} />{!stale && !user.archived && <EditUserButton user={user} compact />}<AccessLink user={user} search={search} /></div>
        </div>
        <div className="mt-2 flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 text-xs text-muted-foreground"><strong className="text-foreground tabular-nums">{user.node_count} 个节点</strong><div className="break-words"><UserGroupNames user={user} groupMap={groupMap} /></div></div>
          <UserLimit user={user} evaluatedAt={evaluatedAt} />
        </div>
      </article>)}</div>
    )}
    <UserQuickDrawer user={previewUser} search={search} stale={stale} open={!!previewUser} onClose={() => setPreviewUserId(null)} />
  </>
}
