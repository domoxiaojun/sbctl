import { useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Empty } from 'antd'
import { Archive, LoaderCircle, Pencil, RefreshCw, RotateCcw, KeyRound, Trash2 } from 'lucide-react'
import type { User } from '@/api/types'
import { ApiError, api } from '@/api/client'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DataState } from './common'
import { DateTimeField, ExpiryQuickChips, QuotaQuickChips, QuotaResetDayField } from './user-quota-controls'
import { formatBytes, formatTime, generateIdempotencyKey } from '@/lib/format'
import { formatDateTimeLocalInput, parseDateTimeLocalInput } from '@/lib/timezone'
import { submitUserRequest, usePendingRequest } from '@/lib/pending-request'
import { gibToQuotaBytes, quotaBytesToGib } from '@/lib/quota'
import { toast } from '@/lib/toast'

function toLocalInput(iso?: string | null): string {
  return formatDateTimeLocalInput(iso)
}
function isRevisionConflict(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 409 || err.code === 'STALE_REVISION' || err.code === 'CONFLICT')
}
function isLikelyAutoDisabled(user: User): boolean {
  if (user.status !== 'disabled' || user.archived) return false
  if (user.quota_state === 'exceeded') return true
  if (user.expires_at) {
    const ms = Date.parse(user.expires_at)
    if (Number.isFinite(ms) && ms <= Date.now()) return true
  }
  return false
}
function useUserRefresh() {
  const client = useQueryClient()
  return async () => { await Promise.all(['users', 'user', 'user-audit', 'subscription', 'alerts', 'overview'].map(key => client.invalidateQueries({ queryKey: [key] }))) }
}
export function EditUserButton({ user, compact = false, size }: { user: User; compact?: boolean; size?: 'sm' | 'default' }) {
  const [open, setOpen] = useState(false)
  const [name, setName] = useState(user.display_name)
  const [note, setNote] = useState(user.note)
  const [expiresLocal, setExpiresLocal] = useState(() => toLocalInput(user.expires_at))
  const [quotaGib, setQuotaGib] = useState(() => quotaBytesToGib(user.quota_limit_bytes))
  const [quotaResetDay, setQuotaResetDay] = useState(() => user.quota_reset_day ?? 0)
  const [maxOnlineIps, setMaxOnlineIps] = useState(() => String(user.max_online_ips ?? 0))
  const [ipLimitAction, setIpLimitAction] = useState<'alert' | 'disable'>(() => (user.ip_limit_action === 'disable' ? 'disable' : 'alert'))
  const [autoReenable, setAutoReenable] = useState(false)
  const [key, setKey] = useState('')
  const refresh = useUserRefresh(), id = useId()
  const [original, setOriginal] = useState(user)
  const stale = user.id !== original.id || user.metadata_version !== original.metadata_version
  const canAutoReenable = original.status === 'disabled' && !original.archived
  const edit = useMutation({
    mutationFn: () => api.editUser(original.id, {
      version: original.metadata_version,
      display_name: name.trim(),
      note,
      expires_at: parseDateTimeLocalInput(expiresLocal, undefined, original.expires_at),
      quota_limit_bytes: gibToQuotaBytes(quotaGib),
      quota_reset_day: quotaResetDay,
      max_online_ips: Math.max(0, Math.min(1000, Number.parseInt(maxOnlineIps || '0', 10) || 0)),
      ip_limit_action: ipLimitAction,
      ...(canAutoReenable && autoReenable ? { auto_reenable: true } : {}),
    }, key),
    onSuccess: async res => {
      setOpen(false)
      if (res.reenabled) toast.success('用户资料已保存，并已自动提交重新启用与订阅更新')
      else toast.success('用户资料已保存')
      await refresh()
    },
    onError: err => {
      if (isRevisionConflict(err)) void refresh()
    },
  })
  const openEditor = () => {
    setOriginal(user)
    setName(user.display_name)
    setNote(user.note)
    setExpiresLocal(toLocalInput(user.expires_at))
    setQuotaGib(quotaBytesToGib(user.quota_limit_bytes))
    setQuotaResetDay(user.quota_reset_day ?? 0)
    setMaxOnlineIps(String(user.max_online_ips ?? 0))
    setIpLimitAction(user.ip_limit_action === 'disable' ? 'disable' : 'alert')
    setAutoReenable(isLikelyAutoDisabled(user))
    setKey(generateIdempotencyKey())
    edit.reset()
    setOpen(true)
  }
  return <>
    <Button
      variant="outline"
      size={size ?? (compact ? 'sm' : 'default')}
      aria-label={compact ? `编辑用户：${user.display_name}` : undefined}
      onClick={openEditor}
    ><Pencil size={14} />编辑</Button>
    <Dialog open={open} onOpenChange={v => { if (!edit.isPending) setOpen(v) }}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>编辑用户资料</DialogTitle>
          <DialogDescription>修改「{user.display_name}」的资料、有效期与订阅配额信息；身份和已有授权不变。</DialogDescription>
        </DialogHeader>
        <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (!stale && !edit.isPending && name.trim()) edit.mutate() }}>
          <div className="field">
            <Label htmlFor={`${id}-name`}>用户名称</Label>
            <Input id={`${id}-name`} value={name} required maxLength={40} onChange={e => { setName(e.target.value); setKey(generateIdempotencyKey()) }} />
          </div>
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="field">
              <div className="flex items-center justify-between">
                <Label htmlFor={`${id}-exp`}>到期时间</Label>
                {expiresLocal && <button type="button" className="text-xs text-primary underline" onClick={() => { setExpiresLocal(''); setKey(generateIdempotencyKey()) }}>清空（永久）</button>}
              </div>
              <DateTimeField id={`${id}-exp`} value={expiresLocal} onChange={next => { setExpiresLocal(next); setKey(generateIdempotencyKey()) }} />
              <ExpiryQuickChips value={expiresLocal} onChange={next => { setExpiresLocal(next); setKey(generateIdempotencyKey()) }} />
            </div>
            <div className="field">
              <Label htmlFor={`${id}-quota`}>订阅配额 (GiB)</Label>
              <Input id={`${id}-quota`} required type="number" min="0" step="any" value={quotaGib} onChange={e => { setQuotaGib(e.target.value); setKey(generateIdempotencyKey()) }} />
              <QuotaQuickChips value={quotaGib} onChange={next => { setQuotaGib(next); setKey(generateIdempotencyKey()) }} />
            </div>
          </div>
          <QuotaResetDayField id={`${id}-reset-day`} value={quotaResetDay} onChange={next => { setQuotaResetDay(next); setKey(generateIdempotencyKey()) }} />
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="field">
              <Label htmlFor={`${id}-max-ips`}>并发在线 IP 上限</Label>
              <Input
                id={`${id}-max-ips`}
                type="number"
                min="0"
                max="1000"
                step="1"
                value={maxOnlineIps}
                onChange={e => { setMaxOnlineIps(e.target.value); setKey(generateIdempotencyKey()) }}
              />
              <p className="text-xs text-muted-foreground">0 表示不限制；跨全节点统计去重来源 IP。</p>
            </div>
            <div className="field">
              <Label htmlFor={`${id}-ip-action`}>超限处置策略</Label>
              <select
                id={`${id}-ip-action`}
                className="flex h-9 w-full rounded-md border border-input bg-background px-3 py-1 text-sm shadow-xs"
                value={ipLimitAction}
                onChange={e => { setIpLimitAction(e.target.value === 'disable' ? 'disable' : 'alert'); setKey(generateIdempotencyKey()) }}
              >
                <option value="alert">仅触发告警（保留访问）</option>
                <option value="disable">自动停用并吊销订阅</option>
              </select>
            </div>
          </div>
          <div className="field">
            <Label htmlFor={`${id}-note`}>备注</Label>
            <Textarea id={`${id}-note`} value={note} maxLength={160} onChange={e => { setNote(e.target.value); setKey(generateIdempotencyKey()) }} />
          </div>
          {canAutoReenable && (
            <label htmlFor={`${id}-reenable`} className="flex items-start gap-2.5 rounded-lg border bg-muted/20 px-3 py-2.5 text-sm leading-6 cursor-pointer">
              <Checkbox id={`${id}-reenable`} checked={autoReenable} onCheckedChange={v => { setAutoReenable(v === true); setKey(generateIdempotencyKey()) }} className="mt-1" />
              <span>保存后若已满足有效期与配额条件，自动重新启用此用户（签发新密码与订阅链接）</span>
            </label>
          )}
          {stale ? <p role="alert" className="field-error">用户资料已变化，请关闭后重新打开编辑。</p> : edit.error && <p role="alert" className="field-error">{edit.error.message}</p>}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={edit.isPending} onClick={() => setOpen(false)}>取消</Button>
            <Button disabled={stale || edit.isPending || !name.trim()} type="submit">{edit.isPending ? '正在保存…' : '保存资料'}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  </>
}
export function ArchiveUsersButton({ users, restore = false, onDone }: { users: User[]; restore?: boolean; onDone?: () => void }) {
  const [open, setOpen] = useState(false), [key, setKey] = useState(''), refresh = useUserRefresh()
  const mutation = useMutation({ mutationFn: () => api.archiveUsers({ users: users.map(u => ({ id: u.id, version: u.metadata_version, revision: u.revision })), archived: !restore }, key), onSuccess: async () => { setOpen(false); toast.success(restore ? '已恢复归档用户' : '已归档用户'); onDone?.(); await refresh() }, onError: err => { if (isRevisionConflict(err)) void refresh() } })
  const label = restore ? '恢复归档' : users.length > 1 ? `归档所选 ${users.length} 位` : '归档'
  return <><Button variant="outline" disabled={!users.length} onClick={() => { setKey(generateIdempotencyKey()); mutation.reset(); setOpen(true) }}>{restore ? <RotateCcw size={14} /> : <Archive size={14} />}{label}</Button><Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}><DialogContent><DialogHeader><DialogTitle>{restore ? '恢复归档用户' : '归档用户'}</DialogTitle><DialogDescription>{restore ? '恢复到用户列表，仍保持禁用状态。需要访问时再单独重新启用。' : '从默认列表收起已禁用且撤销完成的用户，保留身份和操作记录。可在“已归档”中恢复。'}</DialogDescription></DialogHeader><ul className="max-h-60 overflow-auto text-sm space-y-2">{users.map(u => <li key={u.id}>{u.display_name}<code className="block text-xs text-muted-foreground break-all">{u.id}</code></li>)}</ul>{mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}<DialogFooter><Button variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button disabled={mutation.isPending} onClick={() => mutation.mutate()}>{mutation.isPending ? '正在保存…' : restore ? '确认恢复' : '确认归档'}</Button></DialogFooter></DialogContent></Dialog></>
}
export function DeleteUsersButton({ users, onDone }: { users: User[]; onDone?: () => void | Promise<unknown> }) {
  const [open, setOpen] = useState(false), [confirmation, setConfirmation] = useState(''), [key, setKey] = useState(''), [archiveKey, setArchiveKey] = useState('')
  const refresh = useUserRefresh(), id = useId(), client = useQueryClient()
  const ready = users.length > 0 && users.every(u => u.status === 'disabled' && u.subscription_state === 'revoked')
  const mutation = useMutation({
    mutationFn: async () => {
      const unarchived = users.filter(u => !u.archived)
      let archivedStepDone = false
      if (unarchived.length > 0) {
        await api.archiveUsers({ users: unarchived.map(u => ({ id: u.id, version: u.metadata_version, revision: u.revision })), archived: true }, archiveKey)
        archivedStepDone = true
      }
      try {
        return await api.deleteUsers({ users: users.map(u => ({ id: u.id, version: u.archived ? u.metadata_version : u.metadata_version + 1, revision: u.revision })) }, key)
      } catch (err) {
        if (archivedStepDone) {
          void refresh()
          const detail = err instanceof Error ? err.message : '未知错误'
          throw new Error(`用户已完成归档但尚未彻底删除（${detail}）。请前往“已归档”视图重试永久删除。`, { cause: err })
        }
        throw err
      }
    },
    onSuccess: async () => {
      setOpen(false)
      toast.success('用户已永久删除')
      await onDone?.()
      users.forEach(u => client.removeQueries({ queryKey: ['user', u.id], exact: true }))
      await Promise.all([refresh(), ...['operations', 'operation', 'traffic'].map(k => client.invalidateQueries({ queryKey: [k] }))])
    },
    onError: err => {
      if (isRevisionConflict(err)) void refresh()
    },
  })
  return <><Button variant="outline" className="text-destructive" disabled={!ready} onClick={() => { setConfirmation(''); setArchiveKey(generateIdempotencyKey()); setKey(generateIdempotencyKey()); mutation.reset(); setOpen(true) }}><Trash2 size={14} />{users.length > 1 ? `删除所选 ${users.length} 位` : '删除用户'}</Button><Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}><DialogContent><DialogHeader><DialogTitle>永久删除用户？</DialogTitle><DialogDescription>删除后不能恢复，用户资料、节点密码与订阅记录将永久移除（历史操作记录保留，不会重启节点）。</DialogDescription></DialogHeader><ul className="max-h-48 overflow-auto text-sm space-y-2">{users.map(u => <li key={u.id}>{u.display_name}<code className="block text-xs text-muted-foreground break-all">{u.id}</code></li>)}</ul><div className="field"><Label htmlFor={id}>输入“删除”确认</Label><Input id={id} value={confirmation} onChange={e => setConfirmation(e.target.value)} autoComplete="off" disabled={mutation.isPending} /></div>{mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}<DialogFooter><Button variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button variant="destructive" disabled={mutation.isPending || confirmation !== '删除'} onClick={() => mutation.mutate()}>{mutation.isPending ? '正在删除…' : '确认删除'}</Button></DialogFooter></DialogContent></Dialog></>
}
export function ResetUserQuotaButton({ user }: { user: User }) {
  const [open, setOpen] = useState(false), [key, setKey] = useState(''), [reason, setReason] = useState(''), [autoReenable, setAutoReenable] = useState(false), refresh = useUserRefresh(), id = useId()
  const hasLimit = user.quota_limit_bytes && user.quota_limit_bytes !== '0'
  const canAutoReenable = user.status === 'disabled' && !user.archived
  const mutation = useMutation({
    mutationFn: () => api.resetUserQuota(user.id, {
      version: user.metadata_version,
      reason: reason.trim() || '管理员重置已用流量',
      ...(canAutoReenable && autoReenable ? { auto_reenable: true } : {}),
    }, key),
    onSuccess: async res => {
      setOpen(false)
      if (res.reenabled) toast.success('已重置已用流量，并已自动重新启用用户')
      else toast.success('已重置用户已用流量')
      await refresh()
    },
    onError: err => {
      if (isRevisionConflict(err)) void refresh()
    },
  })
  return <><Button variant="outline" size="sm" disabled={user.archived} onClick={() => { setReason(''); setAutoReenable(canAutoReenable && user.quota_state === 'exceeded'); setKey(generateIdempotencyKey()); mutation.reset(); setOpen(true) }}><RotateCcw size={14} />重置已用流量</Button><Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}><DialogContent><DialogHeader><DialogTitle>重置「{user.display_name}」的已用流量？</DialogTitle><DialogDescription>当前已用 {formatBytes(user.quota_used_bytes)}{hasLimit ? `（上限 ${formatBytes(user.quota_limit_bytes)}）` : ''}。重置后已用流量将从 0 重新计算，不影响历史统计。</DialogDescription></DialogHeader><div className="field"><Label htmlFor={id}>备注 <span className="text-muted-foreground font-normal">可选</span></Label><Input id={id} placeholder="默认：管理员重置已用流量" value={reason} maxLength={160} onChange={e => { setReason(e.target.value); setKey(generateIdempotencyKey()) }} /></div>{canAutoReenable && <label htmlFor={`${id}-reenable`} className="flex items-start gap-2.5 rounded-lg border bg-muted/20 px-3 py-2.5 text-sm leading-6 cursor-pointer"><Checkbox id={`${id}-reenable`} checked={autoReenable} onCheckedChange={v => { setAutoReenable(v === true); setKey(generateIdempotencyKey()) }} className="mt-1" /><span>重置后自动重新启用此用户（签发新密码与订阅链接）</span></label>}{mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}<DialogFooter><Button type="button" variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button disabled={mutation.isPending} onClick={() => mutation.mutate()}>{mutation.isPending ? '正在重置…' : '确认重置'}</Button></DialogFooter></DialogContent></Dialog></>
}
export function ResetSubscriptionButton({ user, onResetStart }: { user: User; onResetStart?: () => void }) {
  const [open, setOpen] = useState(false), [key, setKey] = useState(''), [reason, setReason] = useState(''), refresh = useUserRefresh(), id = useId()
  const mutation = useMutation({ mutationFn: () => api.resetSubscription(user.id, { revision: user.revision, generation: user.subscription_generation, reason: reason.trim() || '管理员重置订阅链接' }, key), onMutate: onResetStart, onSuccess: async () => { toast.success('已重置订阅链接，旧链接已失效'); await refresh(); setOpen(false) }, onError: err => { if (isRevisionConflict(err)) void refresh() } })
  return <><Button variant="outline" disabled={user.status !== 'active' || user.subscription_state !== 'published'} onClick={() => { setReason(''); setKey(generateIdempotencyKey()); mutation.reset(); setOpen(true) }}><KeyRound size={14} />重置订阅链接</Button><Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}><DialogContent><DialogHeader><DialogTitle>重置订阅链接？</DialogTitle><DialogDescription>旧链接立即失效，生成新链接后需重新发给用户。代理凭据和已有连接不变，不会重启节点。</DialogDescription></DialogHeader><div className="field"><Label htmlFor={id}>备注 <span className="text-muted-foreground font-normal">可选</span></Label><Input id={id} placeholder="默认：管理员重置订阅链接" value={reason} maxLength={160} onChange={e => { setReason(e.target.value); setKey(generateIdempotencyKey()) }} /></div>{mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}<DialogFooter><Button variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button disabled={mutation.isPending} onClick={() => mutation.mutate()}>确认重置</Button></DialogFooter></DialogContent></Dialog></>
}
export function RotateCredentialsButton({ user }: { user: User }) {
  const [open, setOpen] = useState(false), [reason, setReason] = useState(''), [resetSub, setResetSub] = useState(true)
  const client = useQueryClient(), navigate = useNavigate(), pending = usePendingRequest(), id = useId()
  const mutation = useMutation({
    mutationFn: () => submitUserRequest('rotate_credentials', key => api.rotateCredentials(user.id, { revision: user.revision, reason: reason.trim() || '管理员轮换节点密码', reset_subscription: resetSub }, key), user.id),
    onSuccess: async result => {
      setOpen(false)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['user', user.id] }),
        client.invalidateQueries({ queryKey: ['subscription', user.id] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
      await navigate({ to: '/operations/$operationId', params: { operationId: result.operation_id } })
    },
  })
  return <><Button variant="outline" disabled={user.status === 'disabled' || user.archived} onClick={() => { setReason(''); setResetSub(true); mutation.reset(); setOpen(true) }}><RefreshCw size={14} />轮换密码</Button><Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}><DialogContent showCloseButton={!mutation.isPending}><DialogHeader><DialogTitle>轮换「{user.display_name}」的节点密码？</DialogTitle><DialogDescription>向节点下发新密码/UUID 并撤销旧密码，建议同时作废旧订阅链接。节点重载时连接可能短暂中断。</DialogDescription></DialogHeader><div className="field"><Label htmlFor={`${id}-reason`}>备注 <span className="text-muted-foreground font-normal">可选</span></Label><Input id={`${id}-reason`} placeholder="默认：管理员轮换节点密码" value={reason} maxLength={160} onChange={e => setReason(e.target.value)} /></div><label htmlFor={`${id}-reset`} className="flex items-start gap-3 text-sm leading-6 cursor-pointer"><Checkbox id={`${id}-reset`} checked={resetSub} onCheckedChange={v => setResetSub(v === true)} className="mt-1" /><span>同时重置订阅链接并立即作废旧订阅地址</span></label>{mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}{pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后点击页面上的“找回操作”。</p>}<DialogFooter><Button type="button" variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button disabled={mutation.isPending || !!pending} onClick={() => mutation.mutate()}>{mutation.isPending && <LoaderCircle className="animate-spin" />}确认轮换密码</Button></DialogFooter></DialogContent></Dialog></>
}
export function UserGroupNames({ user, groupMap }: { user: User; groupMap?: Map<string, string> }) {
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), staleTime: 60_000, enabled: !groupMap })
  const groupNames = user.group_ids.map(id => groupMap ? (groupMap.get(id) ?? id) : (groups.data?.find(g => g.id === id)?.name ?? id))
  const directCount = user.direct_grants?.length ?? 0
  if (groupNames.length > 0 && directCount > 0) {
    return <span>{groupNames.join('、')} + 直选 {directCount} 项</span>
  }
  if (groupNames.length > 0) {
    return <span>{groupNames.join('、')}</span>
  }
  if (directCount > 0) {
    return <span>自定义直选（{directCount} 项）</span>
  }
  return <span>无授权组</span>
}
export function UserAudit({ user }: { user: User }) {
  const query = useQuery({ queryKey: ['user-audit', user.id], queryFn: ({ signal }) => api.userAudit(user.id, signal) })
  const labels: Record<string, string> = { create_user: '创建用户', edit_user: '编辑资料', archive_user: '归档用户', restore_user: '恢复归档', reset_subscription: '重置订阅链接', reset_user_quota: '重置已用流量', auto_reset_user_quota: '月度自动重置流量', auto_enable_quota_user: '配额重置自动恢复', quota_exceeded_user: '配额耗尽自动禁用', subscription_link: '获取订阅链接', disable_user: '禁用用户', enable_user: '重新启用', expire_user: '到期自动禁用', update_grants: '调整授权', rotate_credentials: '轮换凭证', reconcile_grants: '同步节点授权' }
  return <section className="panel flex flex-col p-4 sm:p-5" aria-label="用户管理记录"><h2>管理记录</h2>{query.isPending || query.error ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : query.data.length ? <ul className="divide-y mt-3">{query.data.map((row, i) => <li className="py-3 text-sm" key={i}><div className="flex flex-wrap justify-between gap-2"><strong>{labels[row.action] ?? '管理操作'}</strong><time className="text-xs text-muted-foreground">{formatTime(row.created_at)}</time></div><p className="text-muted-foreground mt-1">{row.summary}</p></li>)}</ul> : <div className="flex flex-1 items-center justify-center py-8"><Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无管理记录" /></div>}</section>
}
