import { useMemo, useState, type FormEvent } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { LoaderCircle, SlidersHorizontal, Users as UsersIcon } from 'lucide-react'
import { api, isDemo } from '@/api/client'
import type { User } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { useAllNodesForGrants, type EndpointGrant } from '@/lib/grants'
import { NodeEndpointPicker } from './node-endpoint-picker'
import { DataState } from '@/components/business/common'
import { DateTimeField, ExpiryQuickChips, QuotaQuickChips, QuotaResetDayField } from '@/components/business/user-quota-controls'
import { submitUserRequest, usePendingRequest } from '@/lib/pending-request'
import { parseDateTimeLocalInput } from '@/lib/timezone'
import { gibToQuotaBytes } from '@/lib/quota'
import { toast } from '@/lib/toast'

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
export function BatchCreateUsersButton() {
  const [open, setOpen] = useState(false)
  const [lines, setLines] = useState('')
  const nodes = useAllNodesForGrants(open)
  const [endpoints, setEndpoints] = useState<EndpointGrant[]>([])
  const [groupIDs, setGroupIDs] = useState<string[]>([])
  const [expiresLocal, setExpiresLocal] = useState('')
  const [quotaGib, setQuotaGib] = useState('0')
  const [quotaResetDay, setQuotaResetDay] = useState(0)
  const [formError, setFormError] = useState('')
  const client = useQueryClient(), navigate = useNavigate()
  const pending = usePendingRequest()
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open })
  const parsed = useMemo(() => parseBatchUserLines(lines), [lines])
  const mutation = useMutation({
    mutationFn: () => {
      const expires_at = parseDateTimeLocalInput(expiresLocal) ?? undefined
      const quota_limit_bytes = gibToQuotaBytes(quotaGib)
      return submitUserRequest('batch_create_users', key => api.batchCreateUsers({
        users: parsed,
        group_ids: groupIDs,
        ...(endpoints.length ? { endpoints } : {}),
        ...(expires_at ? { expires_at } : {}),
        ...(quota_limit_bytes !== '0' ? { quota_limit_bytes } : {}),
        ...(quotaResetDay > 0 ? { quota_reset_day: quotaResetDay } : {}),
      }, key))
    },
    onSuccess: async result => {
      setOpen(false)
      setLines('')
      setGroupIDs([])
      setEndpoints([])
      setExpiresLocal('')
      setQuotaGib('0')
      setQuotaResetDay(0)
      setFormError('')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['node-config'] }),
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
    if (!groupIDs.length && !endpoints.length) { setFormError('请至少选择一个节点组、节点或协议入口。'); return }
    mutation.mutate()
  }
  return <>
    <Button variant="outline" onClick={() => { mutation.reset(); setFormError(''); setOpen(true) }}><UsersIcon size={16} />批量添加</Button>
    <Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}>
      <DialogContent className="sm:max-w-2xl max-h-[90vh] overflow-y-auto" showCloseButton={!mutation.isPending}>
        <DialogHeader>
          <DialogTitle>批量添加用户（单次最多 50 位）</DialogTitle>
          <DialogDescription>同一节点合并下发，多节点分别执行。请在操作记录确认结果。{isDemo ? '当前操作仅作用于演示数据。' : ''}</DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="field">
            <Label htmlFor="batch-users-lines">用户列表（每行一位，可用 <code>名称 | 备注</code>）</Label>
            <Textarea id="batch-users-lines" rows={6} placeholder={'陈同学 | 手机+电脑\n小林 | 测试设备\nAlex'} value={lines} onChange={e => setLines(e.target.value)} />
            <p className="text-xs text-muted-foreground">已解析 {parsed.length} 位用户（1 ~ 50）</p>
          </div>
          <fieldset>
            <legend className="mb-2 text-sm font-medium">授权节点组（可选，与下方直选取并集）</legend>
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
          {nodes.isPending || nodes.error ? <DataState loading={nodes.isPending} error={nodes.error} retry={() => nodes.refetch()} /> : (
            <NodeEndpointPicker nodes={nodes.data} groups={groups.data ?? []} selectedGroups={groupIDs} selectedEndpoints={endpoints}
              disabled={mutation.isPending} onChange={(nextGroups, nextEndpoints) => {
                setGroupIDs(nextGroups)
                setEndpoints(nextEndpoints)
                setFormError('')
              }} onNavigateAway={() => setOpen(false)} />
          )}
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="field">
              <Label htmlFor="batch-expires">统一到期时间 <span className="text-muted-foreground font-normal">可选</span></Label>
              <DateTimeField id="batch-expires" value={expiresLocal} onChange={setExpiresLocal} />
              <ExpiryQuickChips value={expiresLocal} onChange={setExpiresLocal} />
            </div>
            <div className="field">
              <Label htmlFor="batch-quota-gib">统一流量配额 (GiB) <span className="text-muted-foreground font-normal">0 不限</span></Label>
              <Input id="batch-quota-gib" type="number" min="0" step="any" value={quotaGib} onChange={e => setQuotaGib(e.target.value)} />
              <QuotaQuickChips value={quotaGib} onChange={setQuotaGib} />
            </div>
          </div>
          <QuotaResetDayField id="batch-quota-reset-day" value={quotaResetDay} onChange={setQuotaResetDay} />
          {(formError || mutation.error) && <p role="alert" className="field-error">{formError || mutation.error?.message}</p>}
          {pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后使用页面上的“找回操作”。</p>}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button>
            <Button type="submit" disabled={mutation.isPending || !!pending || (!groups.data?.length && !nodes.data?.length)}>{mutation.isPending ? <LoaderCircle size={15} className="animate-spin" /> : <UsersIcon size={15} />}批量创建并下发</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  </>
}
export function BatchEditUsersButton({ users, onDone }: { users: User[]; onDone?: () => void }) {
  const [open, setOpen] = useState(false)
  const [setExpires, setSetExpires] = useState(false)
  const [permanent, setPermanent] = useState(false)
  const [expiresLocal, setExpiresLocal] = useState('')
  const [setQuota, setSetQuota] = useState(false)
  const [quotaGib, setQuotaGib] = useState('0')
  const [setResetDay, setSetResetDay] = useState(false)
  const [quotaResetDay, setQuotaResetDay] = useState(0)
  const [reason, setReason] = useState('管理员批量调整有效期与流量配额')
  const [key, setKey] = useState(() => crypto.randomUUID())
  const client = useQueryClient()
  const mutation = useMutation({
    mutationFn: () => api.batchEditUsers({
      user_ids: users.map(u => u.id),
      set_expires_at: setExpires,
      ...(setExpires ? { expires_at: permanent ? null : parseDateTimeLocalInput(expiresLocal) } : {}),
      set_quota_limit: setQuota,
      ...(setQuota ? { quota_limit_bytes: gibToQuotaBytes(quotaGib) } : {}),
      set_quota_reset_day: setResetDay,
      ...(setResetDay ? { quota_reset_day: quotaResetDay } : {}),
      reason: reason.trim(),
    }, key),
    onSuccess: async () => {
      setOpen(false)
      toast.success(`已批量更新 ${users.length} 位用户配置`)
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
      setSetResetDay(false)
      setQuotaResetDay(0)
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
                <DateTimeField id="batch-edit-exp" disabled={permanent} value={expiresLocal} onChange={next => { setExpiresLocal(next); setKey(crypto.randomUUID()) }} />
                {!permanent && <ExpiryQuickChips value={expiresLocal} onChange={next => { if (!next) { setPermanent(true); setExpiresLocal('') } else { setExpiresLocal(next) } setKey(crypto.randomUUID()) }} />}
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
                <Input id="batch-edit-quota" required type="number" min="0" step="any" value={quotaGib} onChange={e => { setQuotaGib(e.target.value); setKey(crypto.randomUUID()) }} />
                <QuotaQuickChips value={quotaGib} onChange={next => { setQuotaGib(next); setKey(crypto.randomUUID()) }} />
              </div>
            )}
          </div>
          <div className="rounded-lg border p-3.5 space-y-2">
            <label className="flex items-center gap-2 text-sm font-medium cursor-pointer">
              <Checkbox checked={setResetDay} onCheckedChange={v => { setSetResetDay(v === true); setKey(crypto.randomUUID()) }} />
              <span>统一调整每月流量自动重置日</span>
            </label>
            {setResetDay && (
              <div className="pt-1">
                <QuotaResetDayField id="batch-edit-reset-day" value={quotaResetDay} onChange={next => { setQuotaResetDay(next); setKey(crypto.randomUUID()) }} />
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
            <Button type="submit" disabled={mutation.isPending || (!setExpires && !setQuota && !setResetDay) || (setExpires && !permanent && !expiresLocal)}>
              {mutation.isPending && <LoaderCircle size={14} className="animate-spin" />}确认批量更新
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  </>
}
