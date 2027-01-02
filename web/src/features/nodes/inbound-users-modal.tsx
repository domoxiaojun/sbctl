import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Checkbox as AntCheckbox, Empty, Input as AntInput, InputNumber, Modal, Space, Tag } from 'antd'
import { Plus, Search, UserPlus } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Node, Schema, User } from '@/api/types'
import { toast } from '@/shared/lib/toast'
import { DataState } from '@/shared/ui/common'
import { generateIdempotencyKey } from '@/shared/lib/format'

type ProtocolItem = Schema['ProtocolItem']

async function fetchAllActiveUsers(signal?: AbortSignal): Promise<User[]> {
  const first = await api.users({ view: 'summary', archived: 'false', page: 1, page_size: 200 }, signal)
  const items = [...first.items]
  const pageSize = first.page_size || 200
  const totalPages = Math.min(10, Math.ceil(first.total / pageSize))
  for (let p = 2; p <= totalPages; p++) {
    const next = await api.users({ view: 'summary', archived: 'false', page: p, page_size: 200 }, signal)
    if (!next.items.length) break
    items.push(...next.items)
  }
  const seen = new Set<string>()
  return items.filter(u => !seen.has(u.id) && seen.add(u.id))
}

export function InboundUsersModal({
  node,
  item,
  open,
  onClose,
}: {
  node: Node
  item: ProtocolItem | null
  open: boolean
  onClose: () => void
}) {
  const client = useQueryClient()
  const [searchText, setSearchText] = useState('')
  const [reason, setReason] = useState('')
  const [idemKey, setIdemKey] = useState(() => generateIdempotencyKey())
  const [quickOpen, setQuickOpen] = useState(false)
  const [quickName, setQuickName] = useState('')
  const [quickQuotaGb, setQuickQuotaGb] = useState<number | null>(null)
  const [quickNote, setQuickNote] = useState('')
  const [createdBanner, setCreatedBanner] = useState<{ name: string; opId: string } | null>(null)

  const quickCreateMutation = useMutation({
    mutationFn: () => {
      const quotaBytes = quickQuotaGb && quickQuotaGb > 0 ? String(Math.round(quickQuotaGb * 1024 * 1024 * 1024)) : '0'
      return api.createUser({
        display_name: quickName.trim(),
        note: quickNote.trim() || `从协议 ${item!.tag} 快捷创建`,
        group_ids: [],
        endpoints: [{ node_id: node.id, inbound_id: item!.inbound_id! }],
        quota_limit_bytes: quotaBytes,
      }, generateIdempotencyKey())
    },
    onSuccess: async res => {
      const name = quickName.trim()
      setCreatedBanner({ name, opId: res.operation_id })
      setQuickName('')
      setQuickQuotaGb(null)
      setQuickNote('')
      setQuickOpen(false)
      toast.success(`已新建用户「${name}」并直接授权至协议 ${item!.tag}`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['user'] }),
        client.invalidateQueries({ queryKey: ['node-config', node.id] }),
        client.invalidateQueries({ queryKey: ['node', node.id] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
    },
    onError: err => toast.error(err.message),
  })

  const usersQuery = useQuery({
    queryKey: ['users', 'all-for-inbound'],
    queryFn: ({ signal }) => fetchAllActiveUsers(signal),
    enabled: open && !!item,
    staleTime: 10_000,
  })

  const initialAuthorized = useMemo(() => {
    const set = new Set<string>()
    if (!item) return set
    for (const u of item.managed_users ?? []) set.add(u.id)
    if (item.inbound_id && usersQuery.data) {
      for (const u of usersQuery.data) {
        if (u.status !== 'disabled' && (u.active_endpoints ?? []).some(ep => ep.node_id === node.id && ep.inbound_id === item.inbound_id)) {
          set.add(u.id)
        }
      }
    }
    return set
  }, [item, node.id, usersQuery.data])

  // Track explicit user toggles relative to initialAuthorized so opening with fresh data is always exact.
  const [toggled, setToggled] = useState<Map<string, boolean>>(() => new Map())

  const effectiveSelected = useMemo(() => {
    const set = new Set<string>(initialAuthorized)
    for (const [uid, checked] of toggled.entries()) {
      if (checked) set.add(uid)
      else set.delete(uid)
    }
    return set
  }, [initialAuthorized, toggled])

  const allUsers = useMemo(() => usersQuery.data ?? [], [usersQuery.data])
  const enabledUsers = useMemo(() => allUsers.filter(u => u.status !== 'disabled'), [allUsers])
  const filteredUsers = useMemo(() => {
    const q = searchText.trim().toLowerCase()
    if (!q) return allUsers
    return allUsers.filter(u => `${u.display_name} ${u.note} ${u.id}`.toLowerCase().includes(q))
  }, [allUsers, searchText])

  const addUserIds = useMemo(
    () => [...effectiveSelected].filter(uid => !initialAuthorized.has(uid)).sort(),
    [effectiveSelected, initialAuthorized],
  )
  const removeUserIds = useMemo(
    () => [...initialAuthorized].filter(uid => !effectiveSelected.has(uid)).sort(),
    [effectiveSelected, initialAuthorized],
  )
  const hasChanges = addUserIds.length > 0 || removeUserIds.length > 0

  const mutation = useMutation({
    mutationFn: () => api.updateInboundUsers(
      node.id,
      item!.inbound_id!,
      {
        ...(addUserIds.length > 0 ? { add_user_ids: addUserIds } : {}),
        ...(removeUserIds.length > 0 ? { remove_user_ids: removeUserIds } : {}),
        reason: reason.trim() || `在协议 ${item!.tag} 调整授权用户`,
      },
      idemKey,
    ),
    onSuccess: async res => {
      const parts: string[] = []
      if (res.added_users > 0) parts.push(`新增 ${res.added_users} 位`)
      if (res.removed_users > 0) parts.push(`移除 ${res.removed_users} 位`)
      toast.success(parts.length ? `协议「${item?.tag}」用户变更已提交：${parts.join('、')}` : '协议授权用户已同步')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-config', node.id] }),
        client.invalidateQueries({ queryKey: ['node', node.id] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['user'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
      onClose()
    },
  })

  const setUserChecked = (uid: string, checked: boolean) => {
    setToggled(prev => {
      const next = new Map(prev)
      if (checked === initialAuthorized.has(uid)) next.delete(uid)
      else next.set(uid, checked)
      return next
    })
    setIdemKey(generateIdempotencyKey())
    mutation.reset()
  }

  const selectAllActive = () => {
    const next = new Map(toggled)
    for (const u of enabledUsers) {
      if (!initialAuthorized.has(u.id)) next.set(u.id, true)
      else next.delete(u.id)
    }
    setToggled(next)
    setIdemKey(generateIdempotencyKey())
    mutation.reset()
  }

  const clearAll = () => {
    const next = new Map<string, boolean>()
    for (const uid of initialAuthorized) {
      next.set(uid, false)
    }
    setToggled(next)
    setIdemKey(generateIdempotencyKey())
    mutation.reset()
  }

  if (!item) return null

  return (
    <Modal
      open={open}
      onCancel={() => { if (!mutation.isPending) onClose() }}
      destroyOnHidden
      width={620}
      title={
        <div className="flex flex-wrap items-center gap-2 pr-6">
          <UserPlus size={16} className="text-primary" />
          <span>管理协议授权用户</span>
          <Tag color="geekblue" className="m-0">{item.protocol.toUpperCase()}</Tag>
          <code className="text-xs font-normal text-muted-foreground">{item.tag}:{item.port}</code>
        </div>
      }
      footer={
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs text-muted-foreground">
            {hasChanges
              ? `将新增 ${addUserIds.length} 位、移除 ${removeUserIds.length} 位用户`
              : `当前已授权 ${effectiveSelected.size} 位用户`}
          </span>
          <Space>
            <AntButton disabled={mutation.isPending} onClick={onClose}>取消</AntButton>
            <AntButton
              type="primary"
              loading={mutation.isPending}
              disabled={!hasChanges || !item.inbound_id || node.enabled === false}
              onClick={() => mutation.mutate()}
            >
              保存并下发凭据
            </AntButton>
          </Space>
        </div>
      }
    >
      <div className="space-y-4 pt-1">
        <p className="text-xs leading-relaxed text-muted-foreground">
          直接勾选需要分配到 <strong>{node.name} / {item.tag}</strong> 的用户。新增用户会自动生成独立密码并更新其订阅；移除用户仅撤销此协议的密码，不影响该用户其他节点与协议。
        </p>

        {node.enabled === false && (
          <Alert type="warning" showIcon title="该节点已暂停，请先恢复启用节点再管理协议用户。" />
        )}

        {createdBanner && (
          <Alert
            type="success"
            showIcon
            closable={{ onClose: () => setCreatedBanner(null) }}
            title={`已直接新建用户「${createdBanner.name}」并绑定到当前协议，正在自动下发凭据与生成订阅`}
            description="可在「用户与授权」查看该用户的独立订阅链接与自助门户二维码。"
          />
        )}

        {item.inbound_id && node.enabled !== false && (
          <div className="rounded-lg border bg-muted/15 p-3 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-foreground">直接在当前协议下新建用户（免切页面）</span>
              <AntButton
                size="small"
                type={quickOpen ? 'default' : 'primary'}
                ghost={!quickOpen}
                icon={<Plus size={12} />}
                onClick={() => setQuickOpen(v => !v)}
              >
                {quickOpen ? '收起新建' : '现场新建用户'}
              </AntButton>
            </div>
            {quickOpen && (
              <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_110px_minmax(0,1fr)_auto] items-end pt-1">
                <div>
                  <div className="mb-1 text-xs text-muted-foreground">用户名</div>
                  <AntInput
                    size="small"
                    placeholder="例如：alice-hk"
                    value={quickName}
                    onChange={e => setQuickName(e.target.value)}
                    aria-label="快捷新建用户名"
                  />
                </div>
                <div>
                  <div className="mb-1 text-xs text-muted-foreground">流量配额 (GiB)</div>
                  <InputNumber
                    size="small"
                    min={0}
                    max={102400}
                    style={{ width: '100%' }}
                    placeholder="不限"
                    value={quickQuotaGb}
                    onChange={v => setQuickQuotaGb(v === null ? null : Number(v))}
                    aria-label="快捷新建月配额"
                  />
                </div>
                <div>
                  <div className="mb-1 text-xs text-muted-foreground">备注（可选）</div>
                  <AntInput
                    size="small"
                    placeholder="可选备注"
                    value={quickNote}
                    onChange={e => setQuickNote(e.target.value)}
                  />
                </div>
                <AntButton
                  size="small"
                  type="primary"
                  loading={quickCreateMutation.isPending}
                  disabled={!quickName.trim()}
                  onClick={() => quickCreateMutation.mutate()}
                >
                  创建并绑定
                </AntButton>
              </div>
            )}
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-2">
          <AntInput
            size="small"
            allowClear
            className="max-w-xs"
            prefix={<Search size={13} className="text-muted-foreground" />}
            placeholder="搜索用户名、备注或 ID…"
            value={searchText}
            onChange={e => setSearchText(e.target.value)}
          />
          <Space size={4}>
            <AntButton size="small" type="link" disabled={mutation.isPending || enabledUsers.length === 0} onClick={selectAllActive}>
              全选活跃用户 ({enabledUsers.length})
            </AntButton>
            <AntButton size="small" type="link" disabled={mutation.isPending || effectiveSelected.size === 0} onClick={clearAll}>
              清空
            </AntButton>
          </Space>
        </div>

        {usersQuery.isPending || usersQuery.error ? (
          <DataState loading={usersQuery.isPending} error={usersQuery.error} retry={() => usersQuery.refetch()} />
        ) : filteredUsers.length === 0 ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={allUsers.length === 0 ? '暂无用户，请先在「用户与授权」创建用户' : '没有匹配的用户'} />
        ) : (
          <div className="max-h-72 divide-y overflow-y-auto rounded-lg border">
            {filteredUsers.map(u => {
              const isDisabled = u.status === 'disabled'
              const wasAuthorized = initialAuthorized.has(u.id)
              const checked = effectiveSelected.has(u.id)
              const willAdd = !wasAuthorized && checked
              const willRemove = wasAuthorized && !checked
              return (
                <label
                  key={u.id}
                  className={`flex cursor-pointer items-center justify-between gap-3 px-3 py-2.5 text-sm transition-colors ${isDisabled ? 'cursor-not-allowed opacity-60' : 'hover:bg-muted/40'} ${willAdd ? 'bg-primary/[0.04]' : willRemove ? 'bg-destructive/[0.04]' : ''}`}
                >
                  <div className="flex min-w-0 items-center gap-2.5">
                    <AntCheckbox
                      checked={checked}
                      disabled={mutation.isPending || isDisabled}
                      onChange={e => setUserChecked(u.id, e.target.checked)}
                    />
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <strong className="truncate font-medium">{u.display_name}</strong>
                        <code className="text-xs text-muted-foreground">{u.id}</code>
                      </div>
                      {u.note && <div className="truncate text-xs text-muted-foreground">{u.note}</div>}
                    </div>
                  </div>
                  <Space size={4} className="shrink-0">
                    {isDisabled && <Tag className="m-0">已禁用</Tag>}
                    {!isDisabled && willAdd && <Tag color="blue" className="m-0">+ 新增</Tag>}
                    {!isDisabled && willRemove && <Tag color="error" className="m-0">- 移除</Tag>}
                    {!isDisabled && wasAuthorized && checked && <Tag color="success" className="m-0">已授权</Tag>}
                  </Space>
                </label>
              )
            })}
          </div>
        )}

        <div>
          <label htmlFor="inbound-users-reason" className="mb-1 block text-xs font-medium text-muted-foreground">
            操作备注（可选）
          </label>
          <AntInput
            id="inbound-users-reason"
            size="small"
            maxLength={160}
            placeholder={`默认：在协议 ${item.tag} 调整授权用户`}
            value={reason}
            disabled={mutation.isPending}
            onChange={e => { setReason(e.target.value); setIdemKey(generateIdempotencyKey()) }}
          />
        </div>

        {mutation.error && <Alert type="error" showIcon title={mutation.error.message} />}
      </div>
    </Modal>
  )
}
