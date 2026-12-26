import { useEffect, useRef, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { z } from 'zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { Progress } from 'antd'
import { ArrowRight, CheckCircle2, LoaderCircle, Plus, ShieldCheck, ShieldOff } from 'lucide-react'
import { api, isDemo } from '@/api/client'
import type { Schema, User } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { Checkbox } from '@/components/ui/checkbox'
import { DataState } from './common'
import { NodeEndpointPicker } from './user-grants'
import { useAllNodesForGrants } from '@/lib/grants'
import { StatusBadge } from './status'
import { SubscriptionExtras } from './subscription-delivery'
import { SubscriptionLinkCard } from './subscription-link-card'
import { ExpiryQuickChips, DateTimeField, QuotaQuickChips, QuotaResetDayField } from './user-quota-controls'
import { submitUserRequest, usePendingRequest } from '@/lib/pending-request'
import { parseDateTimeLocalInput } from '@/lib/timezone'
import { gibToQuotaBytes } from '@/lib/quota'

function localInputToRFC3339(raw: string): string | null {
  return parseDateTimeLocalInput(raw)
}
const createSchema = z.object({
  display_name: z.string().trim().min(1, '请输入显示名称').max(40, '名称最多 40 个字符').refine(value => [...value].every(char => char.charCodeAt(0) >= 32), '名称不能包含控制字符'),
  note: z.string().max(160, '备注最多 160 个字符'),
  group_ids: z.array(z.string()),
  endpoints: z.array(z.object({ node_id: z.string(), inbound_id: z.string() })),
  expires_local: z.string().optional(),
  quota_gib: z.string().optional(),
  quota_reset_day: z.number().int().min(0).max(31).optional(),
}).refine(data => data.group_ids.length > 0 || data.endpoints.length > 0, {
  message: '至少选择一个节点组或具体节点/协议',
  path: ['group_ids'],
})
export function CreateUserButton() {
  const [open, setOpen] = useState(false)
  const [createdOpId, setCreatedOpId] = useState('')
  const [links, setLinks] = useState<Schema['SubscriptionLink'] | null>(null)
  const fetchedForRef = useRef('')
  const client = useQueryClient()
  const pending = usePendingRequest()
  const form = useForm<z.infer<typeof createSchema>>({ resolver: zodResolver(createSchema), defaultValues: { display_name: '', note: '', group_ids: [], endpoints: [], expires_local: '', quota_gib: '0', quota_reset_day: 0 } })
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open && !createdOpId })
  const nodesQuery = useAllNodesForGrants(open && !createdOpId)
  const opQuery = useQuery({
    queryKey: ['operation', createdOpId],
    queryFn: ({ signal }) => api.operation(createdOpId, signal),
    enabled: open && !!createdOpId,
    refetchInterval: q => ['queued', 'running'].includes(q.state.data?.state ?? '') ? 600 : false,
  })
  const fetchLinks = useMutation({
    gcTime: 0,
    mutationFn: (userId: string) => api.subscriptionLink(userId, crypto.randomUUID()),
    onSuccess: result => setLinks(result),
  })
  const op = opQuery.data
  const opDone = !!op && !['queued', 'running'].includes(op.state)
  useEffect(() => {
    if (!open || !op?.user_id || op.subscription_state !== 'published') return
    if (fetchedForRef.current === op.user_id) return
    fetchedForRef.current = op.user_id
    void client.invalidateQueries({ queryKey: ['users'] })
    void client.invalidateQueries({ queryKey: ['overview'] })
    fetchLinks.mutate(op.user_id)
  }, [open, op?.user_id, op?.subscription_state, client, fetchLinks])
  const closeDialog = () => {
    setOpen(false)
    setCreatedOpId('')
    setLinks(null)
    fetchedForRef.current = ''
    form.reset()
    mutation.reset()
    fetchLinks.reset()
  }
  const mutation = useMutation({ mutationFn: async (data: z.infer<typeof createSchema>) => {
    const expires_at = localInputToRFC3339(data.expires_local ?? '')
    const quota_limit_bytes = gibToQuotaBytes(data.quota_gib ?? '0')
    const quota_reset_day = data.quota_reset_day ?? 0
    return submitUserRequest('create_user', key => api.createUser({
      display_name: data.display_name,
      note: data.note,
      group_ids: data.group_ids,
      ...(data.endpoints.length > 0 ? { endpoints: data.endpoints } : {}),
      ...(expires_at ? { expires_at } : {}),
      ...(quota_limit_bytes !== '0' ? { quota_limit_bytes } : {}),
      ...(quota_reset_day > 0 ? { quota_reset_day } : {}),
    }, key))
  }, onSuccess: async result => {
    setCreatedOpId(result.operation_id)
    setLinks(null)
    fetchedForRef.current = ''
    await Promise.all([
      client.invalidateQueries({ queryKey: ['users'] }),
      client.invalidateQueries({ queryKey: ['overview'] }),
      client.invalidateQueries({ queryKey: ['operations'] }),
      client.invalidateQueries({ queryKey: ['nodes'] }),
    ])
  } })
  const totalTargets = op?.targets.length ?? 0
  const verifiedTargets = op?.targets.filter(t => t.state === 'verified').length ?? 0
  return <><Button onClick={() => { setCreatedOpId(''); setLinks(null); fetchedForRef.current = ''; mutation.reset(); fetchLinks.reset(); setOpen(true) }}><Plus size={16} />添加用户</Button><Dialog open={open} onOpenChange={value => { if (!value && !mutation.isPending) closeDialog() }}><DialogContent className={createdOpId ? 'sm:max-w-2xl' : 'sm:max-w-2xl max-h-[90vh] overflow-y-auto'} showCloseButton={!mutation.isPending}>
    {createdOpId ? <>
      <DialogHeader>
        <div className="flex flex-wrap items-center gap-2">
          <DialogTitle>{op?.state === 'completed' ? `已添加「${op.subject}」` : op?.state === 'failed' ? `添加「${op.subject}」失败` : op?.state === 'partial' ? `「${op.subject}」部分节点待同步` : '正在下发节点配置与订阅…'}</DialogTitle>
          {op && <StatusBadge status={op.state} />}
        </div>
        <DialogDescription>{op?.state === 'completed' ? '节点配置已生效，可直接复制下方订阅链接发给用户。' : op?.state === 'partial' ? '在线节点已生效，离线节点恢复后会自动补发。' : op?.state === 'failed' ? '下发过程中出现异常，请点击下方查看操作详情排查。' : '通常只需 1~2 秒，请稍候；关闭弹窗不会中断后台下发。'}</DialogDescription>
      </DialogHeader>
      <div className="space-y-4">
        {!op ? <div className="flex items-center gap-2 py-4 text-sm text-muted-foreground"><LoaderCircle size={16} className="animate-spin" />正在查询下发进度…</div> : <>
          {totalTargets > 0 && <div className="space-y-1.5">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>节点下发进度</span>
              <span className="tabular-nums">{verifiedTargets}/{totalTargets} 个节点已生效</span>
            </div>
            <Progress percent={Math.round(100 * verifiedTargets / totalTargets)} showInfo={false} size={['100%', 6]} strokeColor={op.state === 'failed' ? 'var(--destructive)' : verifiedTargets === totalTargets ? 'var(--success)' : 'var(--primary)'} />
          </div>}
          {!opDone && <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground"><LoaderCircle size={15} className="animate-spin" />正在同步节点凭证并生成订阅链接…</p>}
          {fetchLinks.isPending && <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground"><LoaderCircle size={15} className="animate-spin" />正在获取订阅链接…</p>}
          {fetchLinks.error && <p role="alert" className="field-error">{fetchLinks.error.message}</p>}
          {links && <div className="space-y-3">
            <p className="flex items-center gap-1.5 text-sm font-medium text-success"><CheckCircle2 size={16} />订阅链接已就绪（直接复制或扫码即可使用）</p>
            <div className="grid gap-3 sm:grid-cols-2">
              {links.adaptive_url && <SubscriptionLinkCard format="自适应节点列表（自动识别客户端）" url={links.adaptive_url} />}
              <SubscriptionLinkCard format="Surge Proxy List" url={links.url} />
              {links.mihomo_url && <SubscriptionLinkCard format="Mihomo proxy-provider" url={links.mihomo_url} />}
            </div>
            <SubscriptionExtras links={links} userName={op?.subject ?? '订阅'} compact />
          </div>}
        </>}
      </div>
      <DialogFooter className="gap-2 sm:justify-between">
        <div className="flex flex-wrap items-center gap-3">
          <Link to="/operations/$operationId" params={{ operationId: createdOpId }} search={{}} onClick={closeDialog} className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-primary hover:underline">查看操作详情<ArrowRight size={13} /></Link>
          {op?.user_id && <Link to="/users/$userId" params={{ userId: op.user_id }} search={{ user_view: 'access' }} onClick={closeDialog} className="inline-flex items-center gap-1 text-sm text-primary font-medium hover:underline">查看用户详情 →</Link>}
        </div>
        <Button type="button" onClick={closeDialog}>完成</Button>
      </DialogFooter>
    </> : <>
      <DialogHeader><DialogTitle>添加用户</DialogTitle><DialogDescription>创建新用户并分配可用节点，完成后直接生成订阅链接。{isDemo ? '（演示数据）' : ''}</DialogDescription></DialogHeader>
      <form onSubmit={form.handleSubmit(data => mutation.mutate(data))} className="space-y-5">
        <div className="field"><Label htmlFor="display-name">显示名称</Label><Input id="display-name" autoComplete="off" placeholder="例如：陈同学" aria-invalid={!!form.formState.errors.display_name} aria-describedby="name-error" {...form.register('display_name')} /><p id="name-error" className="field-error" role="alert">{form.formState.errors.display_name?.message}</p></div>
        <fieldset><legend className="mb-2 text-sm font-medium">授权节点组（可选，与下方直选取并集）</legend>{groups.isPending || groups.error ? <DataState loading={groups.isPending} error={groups.error} retry={() => groups.refetch()} /> : <Controller name="group_ids" control={form.control} render={({ field }) => <div className="group-options">{groups.data?.map(group => <label key={group.id} htmlFor={`grant-${group.id}`}><Checkbox id={`grant-${group.id}`} checked={field.value.includes(group.id)} onCheckedChange={checked => field.onChange(checked ? [...field.value, group.id] : field.value.filter(id => id !== group.id))} /><span>{group.name}<small>{group.node_ids.length} 个节点</small></span></label>)}</div>} />}<p className="field-error" role="alert">{form.formState.errors.group_ids?.message}</p></fieldset>
        {nodesQuery.data && nodesQuery.data.length > 0 && (
          <Controller
            name="endpoints"
            control={form.control}
            render={({ field: epField }) => (
              <Controller
                name="group_ids"
                control={form.control}
                render={({ field: grpField }) => (
                  <div className="rounded-lg border p-3.5">
                    <NodeEndpointPicker
                      nodes={nodesQuery.data}
                      groups={groups.data ?? []}
                      selectedGroups={grpField.value}
                      selectedEndpoints={epField.value}
                      disabled={mutation.isPending}
                      onChange={(nextGroups, nextEndpoints) => {
                        grpField.onChange(nextGroups)
                        epField.onChange(nextEndpoints)
                      }}
                      onNavigateAway={closeDialog}
                    />
                  </div>
                )}
              />
            )}
          />
        )}
        <div className="grid gap-4 sm:grid-cols-2">
          <Controller name="expires_local" control={form.control} render={({ field }) => (
            <div className="field">
              <Label htmlFor="user-expires">到期时间 <span className="text-muted-foreground font-normal">留空永不过期</span></Label>
              <DateTimeField id="user-expires" value={field.value ?? ''} onChange={field.onChange} />
              <ExpiryQuickChips value={field.value ?? ''} onChange={field.onChange} />
            </div>
          )} />
          <Controller name="quota_gib" control={form.control} render={({ field }) => (
            <div className="field">
              <Label htmlFor="user-quota-gib">流量配额 (GiB) <span className="text-muted-foreground font-normal">0 不限</span></Label>
              <Input id="user-quota-gib" type="number" min="0" step="any" placeholder="0" value={field.value ?? '0'} onChange={e => field.onChange(e.target.value)} onBlur={field.onBlur} />
              <QuotaQuickChips value={field.value ?? '0'} onChange={field.onChange} />
            </div>
          )} />
        </div>
        <Controller name="quota_reset_day" control={form.control} render={({ field }) => (
          <QuotaResetDayField id="user-quota-reset-day" value={field.value ?? 0} onChange={field.onChange} />
        )} />
        <div className="field"><Label htmlFor="user-note">备注 <span className="text-muted-foreground font-normal">可选</span></Label><Textarea id="user-note" placeholder="记录用途，便于日后管理" {...form.register('note')} /><p className="field-error" role="alert">{form.formState.errors.note?.message}</p></div>
        {mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}
        {pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后点击页面上的“找回操作”。</p>}
        <DialogFooter><Button variant="outline" type="button" disabled={mutation.isPending} onClick={closeDialog}>取消</Button><Button type="submit" disabled={mutation.isPending || !!pending || (!groups.data?.length && !nodesQuery.data?.length)}>{mutation.isPending ? <LoaderCircle className="animate-spin" /> : <Plus />}提交配置</Button></DialogFooter>
      </form>
    </>}
  </DialogContent></Dialog></>
}
export function DisableUserButton({ user }: { user: User }) {
  const [open, setOpen] = useState(false), [reason, setReason] = useState('')
  const client = useQueryClient(), navigate = useNavigate()
  const pending = usePendingRequest()
  const mutation = useMutation({ mutationFn: () => submitUserRequest('disable_user', key => api.disableUser(user.id, { revision: user.revision, reason: reason.trim() || '管理员停用' }, key), user.id), onSuccess: async result => { setOpen(false); await client.invalidateQueries({ queryKey: ['users'] }); await client.invalidateQueries({ queryKey: ['user', user.id] }); await client.invalidateQueries({ queryKey: ['overview'] }); await navigate({ to: '/operations/$operationId', params: { operationId: result.operation_id } }) } })
  return <><Button variant="destructive" disabled={user.status === 'disabled'} onClick={() => { setReason(''); mutation.reset(); setOpen(true) }}><ShieldOff size={15} />禁用用户</Button><Dialog open={open} onOpenChange={value => { if (!mutation.isPending) setOpen(value) }}><DialogContent showCloseButton={!mutation.isPending}><DialogHeader><DialogTitle>禁用「{user.display_name}」？</DialogTitle><DialogDescription>将撤销其在 {user.node_count} 个节点的访问权限并立即失效订阅。节点重载时现有连接可能短暂中断，离线节点恢复后自动清理。{isDemo && '（演示环境）'}</DialogDescription></DialogHeader><div className="field"><Label htmlFor="disable-reason">停用备注 <span className="text-muted-foreground font-normal">可选</span></Label><Input id="disable-reason" placeholder="默认：管理员停用" value={reason} onChange={e => setReason(e.target.value)} maxLength={160} /></div>{mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}{pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后点击页面上的“找回操作”。</p>}<DialogFooter><Button variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button variant="destructive" disabled={mutation.isPending || !!pending} onClick={() => mutation.mutate()}>{mutation.isPending && <LoaderCircle className="animate-spin" />}确认禁用</Button></DialogFooter></DialogContent></Dialog></>
}
export function EnableUserButton({ user }: { user: User }) {
  const [open, setOpen] = useState(false), [reason, setReason] = useState('')
  const client = useQueryClient(), navigate = useNavigate()
  const pending = usePendingRequest()
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open })
  const selectedGroups = groups.data?.filter(group => user.group_ids.includes(group.id)) ?? []
  const directGrants = user.direct_grants ?? []
  const directNodeIds = directGrants.map(d => d.node_id)
  const nodeCount = new Set([...selectedGroups.flatMap(group => group.node_ids), ...directNodeIds]).size
  const mutation = useMutation({
    mutationFn: () => submitUserRequest('enable_user', key => api.enableUser(user.id, { revision: user.revision, reason: reason.trim() || '管理员重新启用' }, key), user.id),
    onSuccess: async result => {
      setOpen(false)
      await client.invalidateQueries({ queryKey: ['users'] })
      await client.invalidateQueries({ queryKey: ['user', user.id] })
      await client.invalidateQueries({ queryKey: ['subscription', user.id] })
      await client.invalidateQueries({ queryKey: ['overview'] })
      await navigate({ to: '/operations/$operationId', params: { operationId: result.operation_id } })
    },
  })
  return <><Button disabled={user.status !== 'disabled'} onClick={() => { setReason(''); mutation.reset(); setOpen(true) }}><ShieldCheck size={16} />重新启用</Button><Dialog open={open} onOpenChange={value => { if (!mutation.isPending) setOpen(value) }}><DialogContent showCloseButton={!mutation.isPending}><DialogHeader><DialogTitle>重新启用「{user.display_name}」？</DialogTitle><DialogDescription>保留账号和历史流量，自动生成全新节点密码与订阅链接（旧链接不会恢复，启用后请将新链接发给用户）。失联节点上的旧凭据仍需等待撤销。{isDemo && '（演示环境）'}</DialogDescription></DialogHeader>
    {groups.isPending || groups.error ? <DataState loading={groups.isPending} error={groups.error} retry={() => groups.refetch()} /> : <div className="notice"><p>按当前授权范围恢复：{selectedGroups.length > 0 ? `分组「${selectedGroups.map(group => group.name).join('、')}」` : ''}{selectedGroups.length > 0 && directGrants.length > 0 ? ' + ' : ''}{directGrants.length > 0 ? `直选 ${directGrants.length} 项` : ''}{selectedGroups.length === 0 && directGrants.length === 0 ? '无可用授权' : ''}，共 {nodeCount} 个节点。{nodeCount === 0 && '请先检查授权组的节点配置。'}</p></div>}
    <div className="field"><Label htmlFor="enable-reason">启用原因 <span className="text-muted-foreground font-normal">可选</span></Label><Input id="enable-reason" placeholder="默认：管理员重新启用" value={reason} onChange={e => setReason(e.target.value)} maxLength={160} /></div>
    {mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}
    {pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后点击页面上的“找回操作”。</p>}
    <DialogFooter><Button variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button disabled={mutation.isPending || !!pending || !nodeCount || !!groups.error} onClick={() => mutation.mutate()}>{mutation.isPending ? <LoaderCircle className="animate-spin" /> : <ShieldCheck />}确认重新启用</Button></DialogFooter>
  </DialogContent></Dialog></>
}
