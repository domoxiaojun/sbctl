import { useEffect, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { Button, Modal, Progress } from 'antd'
import { ArrowRight, CheckCircle2, LoaderCircle, Plus, ShieldCheck, ShieldOff } from '@/shared/ui/icons'
import { ApiError, api } from '@/api/client'
import type { Schema, User } from '@/api/types'
type EndpointGrant = Schema['EndpointGrant']
import { Input } from '@/shared/ui/input'
import { Label } from '@/shared/ui/label'
import { Textarea } from '@/shared/ui/textarea'
import { Checkbox } from '@/shared/ui/checkbox'
import { DataState } from '@/shared/ui/common'
import { NodeEndpointPicker } from './user-grants'
import { useAllNodesForGrants } from '@/shared/lib/grants'
import { StatusBadge } from '@/shared/ui/status'
import { SubscriptionExtras } from '@/features/subscriptions'
import { SubscriptionLinkCard } from '@/features/subscriptions'
import { ExpiryQuickChips, DateTimeField, QuotaQuickChips, QuotaResetDayField } from './user-quota-controls'
import { UserPlanPresetBar } from './user-plan-presets'
import { generateIdempotencyKey } from '@/shared/lib/format'
import { submitUserRequest, usePendingRequest } from '@/shared/lib/pending-request'
import { parseDateTimeLocalInput } from '@/shared/lib/timezone'
import { gibToQuotaBytes } from '@/shared/lib/quota'

type CreateFormErrors = { display_name?: string; note?: string; group_ids?: string }

function validateCreateForm(data: { display_name: string; note: string; group_ids: string[]; endpoints: EndpointGrant[] }): CreateFormErrors {
  const errors: CreateFormErrors = {}
  const trimmedName = data.display_name.trim()
  if (!trimmedName) errors.display_name = '请输入显示名称'
  else if (trimmedName.length > 40) errors.display_name = '名称最多 40 个字符'
  else if ([...trimmedName].some(char => char.charCodeAt(0) < 32)) errors.display_name = '名称不能包含控制字符'
  if (data.note.length > 160) errors.note = '备注最多 160 个字符'
  if (data.group_ids.length === 0 && data.endpoints.length === 0) errors.group_ids = '至少选择一个节点组或具体节点/协议'
  return errors
}

export function CreateUserButton() {
  const [open, setOpen] = useState(false)
  const [createdOpId, setCreatedOpId] = useState('')
  const [links, setLinks] = useState<Schema['SubscriptionLink'] | null>(null)
  const [displayName, setDisplayName] = useState('')
  const [note, setNote] = useState('')
  const [groupIds, setGroupIds] = useState<string[] | null>(null)
  const [endpoints, setEndpoints] = useState<EndpointGrant[]>([])
  const [expiresLocal, setExpiresLocal] = useState('')
  const [quotaGib, setQuotaGib] = useState('0')
  const [quotaResetDay, setQuotaResetDay] = useState(0)
  const [maxOnlineIps, setMaxOnlineIps] = useState('0')
  const [ipLimitAction, setIpLimitAction] = useState<'alert' | 'disable'>('alert')
  const [errors, setErrors] = useState<CreateFormErrors>({})
  const fetchedForRef = useRef('')
  const client = useQueryClient()
  const pending = usePendingRequest()
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open && !createdOpId })
  const nodesQuery = useAllNodesForGrants(open && !createdOpId)
  const selectedGroupIds = groupIds ?? (groups.data?.length === 1 && endpoints.length === 0 ? [groups.data[0].id] : [])
  useEffect(() => {
    const onOpenCreate = () => {
      setCreatedOpId('')
      setLinks(null)
      fetchedForRef.current = ''
      setDisplayName('')
      setNote('')
      setGroupIds(null)
      setEndpoints([])
      setExpiresLocal('')
      setQuotaGib('0')
      setQuotaResetDay(0)
      setMaxOnlineIps('0')
      setIpLimitAction('alert')
      setErrors({})
      setOpen(true)
    }
    window.addEventListener('sbctl:open-create-user', onOpenCreate)
    return () => window.removeEventListener('sbctl:open-create-user', onOpenCreate)
  }, [])
  const opQuery = useQuery({
    queryKey: ['operation', createdOpId],
    queryFn: ({ signal }) => api.operation(createdOpId, signal),
    enabled: open && !!createdOpId,
    refetchInterval: q => ['queued', 'running'].includes(q.state.data?.state ?? '') ? 600 : false,
  })
  const fetchLinks = useMutation({
    gcTime: 0,
    mutationFn: (userId: string) => api.subscriptionLink(userId, generateIdempotencyKey()),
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
  const resetForm = () => {
    setDisplayName('')
    setNote('')
    setGroupIds(null)
    setEndpoints([])
    setExpiresLocal('')
    setQuotaGib('0')
    setQuotaResetDay(0)
    setMaxOnlineIps('0')
    setIpLimitAction('alert')
    setErrors({})
  }
  const closeDialog = () => {
    setOpen(false)
    setCreatedOpId('')
    setLinks(null)
    fetchedForRef.current = ''
    resetForm()
    mutation.reset()
    fetchLinks.reset()
  }
  const mutation = useMutation({ mutationFn: async (data: { display_name: string; note: string; group_ids: string[]; endpoints: EndpointGrant[]; expires_local: string; quota_gib: string; quota_reset_day: number; max_online_ips: number; ip_limit_action: 'alert' | 'disable' }) => {
    const expires_at = parseDateTimeLocalInput(data.expires_local)
    const quota_limit_bytes = gibToQuotaBytes(data.quota_gib)
    const quota_reset_day = Math.max(0, Math.min(31, Math.trunc(data.quota_reset_day || 0)))
    const max_online_ips = Math.max(0, Math.min(1000, Math.trunc(data.max_online_ips || 0)))
    return submitUserRequest('create_user', key => api.createUser({
      display_name: data.display_name.trim(),
      note: data.note,
      group_ids: data.group_ids,
      ...(data.endpoints.length > 0 ? { endpoints: data.endpoints } : {}),
      ...(expires_at ? { expires_at } : {}),
      ...(quota_limit_bytes !== '0' ? { quota_limit_bytes } : {}),
      ...(quota_reset_day > 0 ? { quota_reset_day } : {}),
      ...(max_online_ips > 0 ? { max_online_ips, ip_limit_action: data.ip_limit_action } : {}),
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
  const handleSubmit = (event: React.FormEvent) => {
    event.preventDefault()
    const nextErrors = validateCreateForm({ display_name: displayName, note, group_ids: selectedGroupIds, endpoints })
    setErrors(nextErrors)
    if (Object.keys(nextErrors).length > 0) return
    mutation.mutate({
      display_name: displayName,
      note,
      group_ids: selectedGroupIds,
      endpoints,
      expires_local: expiresLocal,
      quota_gib: quotaGib,
      quota_reset_day: quotaResetDay,
      max_online_ips: Math.max(0, Math.min(1000, Number.parseInt(maxOnlineIps || '0', 10) || 0)),
      ip_limit_action: ipLimitAction,
    })
  }
  const totalTargets = op?.targets.length ?? 0
  const verifiedTargets = op?.targets.filter(t => t.state === 'verified').length ?? 0
  const problemTargets = op?.targets.filter(t => t.state === 'failed' || t.state === 'unreachable' || t.state === 'revoke_blocked') ?? []
  return <><Button type="primary" onClick={() => { setCreatedOpId(''); setLinks(null); fetchedForRef.current = ''; resetForm(); mutation.reset(); fetchLinks.reset(); setOpen(true) }}><Plus size={16} />添加用户</Button><Modal open={open} onCancel={() => (value => { if (!value && !mutation.isPending) closeDialog() })(false)} footer={null} centered destroyOnHidden width={672} closable={!mutation.isPending ? { 'aria-label': '关闭' } : false}><div className="console-modal-body">
    {createdOpId ? <>
      <div className="console-modal-header">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="console-modal-title">{op?.state === 'completed' ? `已添加「${op.subject}」` : op?.state === 'failed' ? `添加「${op.subject}」失败` : op?.state === 'partial' ? `「${op.subject}」部分节点待同步` : '正在下发节点配置与订阅…'}</h2>
          {op && <StatusBadge status={op.state} />}
        </div>
        <p className="console-modal-desc">{op?.state === 'completed' ? '节点配置已生效，可直接复制下方订阅链接发给用户。' : op?.state === 'partial' ? '在线节点已生效，离线节点恢复后会自动补发。' : op?.state === 'failed' ? '下发过程中出现异常，请查看操作详情排查。' : '通常只需 1~2 秒，请稍候；关闭弹窗不会中断后台下发。'}</p>
      </div>
      <div className="space-y-4">
        {!op ? <div className="flex items-center gap-2 py-4 text-sm text-muted-foreground"><LoaderCircle size={16} className="animate-spin" />正在查询下发进度…</div> : <>
          {totalTargets > 0 && <div className="space-y-1.5">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>节点下发进度</span>
              <span className="tabular-nums">{verifiedTargets}/{totalTargets} 个节点已生效</span>
            </div>
            <Progress percent={Math.round(100 * verifiedTargets / totalTargets)} showInfo={false} size={['100%', 6]} strokeColor={op.state === 'failed' ? 'var(--destructive)' : verifiedTargets === totalTargets ? 'var(--success)' : 'var(--primary)'} />
          </div>}
          {problemTargets.length > 0 && (
            <div className="rounded-lg border border-warning/35 bg-warning/10 p-3 text-xs space-y-1.5">
              <div className="font-medium text-warning">有 {problemTargets.length} 个节点尚未生效</div>
              <ul className="space-y-1 text-muted-foreground">
                {problemTargets.slice(0, 6).map(t => (
                  <li key={t.node_id} className="flex flex-wrap items-center justify-between gap-2">
                    <span className="font-medium text-foreground">{t.name || t.node_id}</span>
                    <span className="truncate">{t.message || (t.state === 'unreachable' ? '节点暂不可达，上线后自动补发' : t.state)}</span>
                  </li>
                ))}
                {problemTargets.length > 6 && <li>等共 {problemTargets.length} 台节点，请查看操作详情</li>}
              </ul>
            </div>
          )}
          {!opDone && <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground"><LoaderCircle size={15} className="animate-spin" />正在同步节点凭证并生成订阅链接…</p>}
          {fetchLinks.isPending && <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground"><LoaderCircle size={15} className="animate-spin" />正在获取订阅链接…</p>}
          {fetchLinks.error && <p role="alert" className="field-error">{fetchLinks.error.message}</p>}
          {links && <div className="space-y-3">
            <p className="flex items-center gap-1.5 text-sm font-medium text-success"><CheckCircle2 size={16} />订阅链接已就绪（直接复制或扫码即可使用）</p>
            <div className="grid gap-3 sm:grid-cols-2">
              {links.portal_url && <SubscriptionLinkCard format="用户自助门户（用量查询 / 客户端导入）" url={links.portal_url} />}
              {links.adaptive_url && <SubscriptionLinkCard format="自适应节点列表（自动识别客户端）" url={links.adaptive_url} />}
              <SubscriptionLinkCard format="Surge Proxy List" url={links.url} />
              {links.mihomo_url && <SubscriptionLinkCard format="Clash & Mihomo" url={links.mihomo_url} />}
              {(links.singbox_profile_url || links.singbox_url) && (
                <SubscriptionLinkCard
                  format="sing-box 订阅"
                  url={links.singbox_profile_url || links.singbox_url!}
                />
              )}
            </div>
            <SubscriptionExtras links={links} userName={op?.subject ?? '订阅'} compact />
          </div>}
        </>}
      </div>
      <div className={`console-modal-footer ${"gap-2 sm:justify-between"}`}>
        <div className="flex flex-wrap items-center gap-3">
          <Link to="/operations/$operationId" params={{ operationId: createdOpId }} search={{}} onClick={closeDialog} className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-primary hover:underline">查看操作详情<ArrowRight size={13} /></Link>
          {op?.user_id && <Link to="/users/$userId" params={{ userId: op.user_id }} search={{ user_view: 'access' }} onClick={closeDialog} className="inline-flex items-center gap-1 text-sm text-primary font-medium hover:underline">查看用户详情 →</Link>}
        </div>
        <Button type="primary" htmlType="button" onClick={closeDialog}>完成</Button>
      </div>
    </> : <>
      <div className="console-modal-header"><h2 className="console-modal-title">添加用户</h2><p className="console-modal-desc">创建新用户并分配可用节点，完成后直接生成订阅链接。</p></div>
      <form onSubmit={handleSubmit} className="space-y-5">
        <UserPlanPresetBar
          groups={groups.data ?? []}
          onApply={plan => {
            if (plan.group_ids.length > 0) setGroupIds(plan.group_ids)
            setExpiresLocal(plan.expires_local)
            setQuotaGib(plan.quota_gib)
            setQuotaResetDay(plan.quota_reset_day)
            if (plan.note_template) setNote(plan.note_template)
            setErrors(prev => ({ ...prev, group_ids: undefined }))
          }}
        />
        <div className="field"><Label htmlFor="display-name">显示名称</Label><Input id="display-name" autoComplete="off" placeholder="例如：陈同学" aria-invalid={!!errors.display_name} aria-describedby="name-error" value={displayName} onChange={e => { setDisplayName(e.target.value); if (errors.display_name) setErrors(prev => ({ ...prev, display_name: undefined })) }} /><p id="name-error" className="field-error" role="alert">{errors.display_name}</p></div>
        <fieldset><legend className="mb-2 text-sm font-medium">授权节点组（可选，与下方直选取并集）</legend>{groups.isPending || groups.error ? <DataState loading={groups.isPending} error={groups.error} retry={() => groups.refetch()} /> : <div className="group-options">{groups.data?.map(group => <label key={group.id} htmlFor={`grant-${group.id}`}><Checkbox id={`grant-${group.id}`} checked={selectedGroupIds.includes(group.id)} onCheckedChange={checked => { const next = checked ? [...selectedGroupIds, group.id] : selectedGroupIds.filter(id => id !== group.id); setGroupIds(next); if (errors.group_ids && (next.length > 0 || endpoints.length > 0)) setErrors(prev => ({ ...prev, group_ids: undefined })) }} /><span>{group.name}<small>{group.node_ids.length} 个节点</small></span></label>)}</div>}<p className="field-error" role="alert">{errors.group_ids}</p></fieldset>
        {nodesQuery.data && nodesQuery.data.length > 0 && (
          <div className="rounded-lg border p-3.5">
            <NodeEndpointPicker
              nodes={nodesQuery.data}
              groups={groups.data ?? []}
              selectedGroups={selectedGroupIds}
              selectedEndpoints={endpoints}
              disabled={mutation.isPending}
              onChange={(nextGroups, nextEndpoints) => {
                setGroupIds(nextGroups)
                setEndpoints(nextEndpoints)
                if (errors.group_ids && (nextGroups.length > 0 || nextEndpoints.length > 0)) {
                  setErrors(prev => ({ ...prev, group_ids: undefined }))
                }
              }}
              onNavigateAway={closeDialog}
            />
          </div>
        )}
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="field">
            <Label htmlFor="user-expires">到期时间 <span className="text-muted-foreground font-normal">留空永不过期</span></Label>
            <DateTimeField id="user-expires" value={expiresLocal} onChange={setExpiresLocal} />
            <ExpiryQuickChips value={expiresLocal} onChange={setExpiresLocal} />
          </div>
          <div className="field">
            <Label htmlFor="user-quota-gib">流量配额 (GiB) <span className="text-muted-foreground font-normal">0 不限</span></Label>
            <Input id="user-quota-gib" type="number" min="0" step="any" placeholder="0" value={quotaGib} onChange={e => setQuotaGib(e.target.value)} />
            <QuotaQuickChips value={quotaGib} onChange={setQuotaGib} />
          </div>
        </div>
        <QuotaResetDayField id="user-quota-reset-day" value={quotaResetDay} onChange={setQuotaResetDay} />
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="field">
            <Label htmlFor="user-max-ips">并发在线 IP 上限 <span className="text-muted-foreground font-normal">0 不限</span></Label>
            <Input
              id="user-max-ips"
              type="number"
              min="0"
              max="1000"
              step="1"
              value={maxOnlineIps}
              onChange={e => setMaxOnlineIps(e.target.value)}
            />
          </div>
          <div className="field">
            <Label htmlFor="user-ip-action">IP 超限处置策略</Label>
            <select
              id="user-ip-action"
              className="flex h-9 w-full rounded-md border border-input bg-background px-3 py-1 text-sm shadow-xs"
              value={ipLimitAction}
              onChange={e => setIpLimitAction(e.target.value === 'disable' ? 'disable' : 'alert')}
            >
              <option value="alert">仅触发告警（保留访问）</option>
              <option value="disable">自动停用并吊销订阅</option>
            </select>
          </div>
        </div>
        <div className="field"><Label htmlFor="user-note">备注 <span className="text-muted-foreground font-normal">可选</span></Label><Textarea id="user-note" placeholder="记录用途，便于日后管理" value={note} onChange={e => { setNote(e.target.value); if (errors.note) setErrors(prev => ({ ...prev, note: undefined })) }} /><p className="field-error" role="alert">{errors.note}</p></div>
        {mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}
        {pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后点击页面上的“找回操作”。</p>}
        <div className="console-modal-footer"><Button htmlType="button" disabled={mutation.isPending} onClick={closeDialog}>取消</Button><Button type="primary" htmlType="submit" disabled={mutation.isPending || !!pending || (!groups.data?.length && !nodesQuery.data?.length)}>{mutation.isPending ? <LoaderCircle className="animate-spin" /> : <Plus />}创建用户</Button></div>
      </form>
    </>}
  </div></Modal></>
}
export function DisableUserButton({ user, size }: { user: User; size?: 'sm' | 'default' }) {
  const [open, setOpen] = useState(false), [reason, setReason] = useState('')
  const client = useQueryClient(), navigate = useNavigate()
  const pending = usePendingRequest()
  const mutation = useMutation({
    mutationFn: () => submitUserRequest('disable_user', key => api.disableUser(user.id, { revision: user.revision, reason: reason.trim() || '管理员停用' }, key), user.id),
    onSuccess: async result => { setOpen(false); await client.invalidateQueries({ queryKey: ['users'] }); await client.invalidateQueries({ queryKey: ['user', user.id] }); await client.invalidateQueries({ queryKey: ['overview'] }); await navigate({ to: '/operations/$operationId', params: { operationId: result.operation_id } }) },
    onError: err => {
      if (err instanceof ApiError && (err.status === 409 || err.code === 'STALE_REVISION')) {
        void Promise.all([client.invalidateQueries({ queryKey: ['users'] }), client.invalidateQueries({ queryKey: ['user', user.id] })])
      }
    },
  })
  return <><Button color="danger" variant="filled" size={size === 'sm' ? 'small' : undefined} disabled={user.status === 'disabled'} onClick={() => { setReason(''); mutation.reset(); setOpen(true) }}><ShieldOff size={size === 'sm' ? 14 : 15} />禁用用户</Button><Modal open={open} onCancel={() => (value => { if (!mutation.isPending) setOpen(value) })(false)} footer={null} centered destroyOnHidden width={440} closable={!mutation.isPending ? { 'aria-label': '关闭' } : false}><div className="console-modal-body"><div className="console-modal-header"><h2 className="console-modal-title">禁用「{user.display_name}」？</h2><p className="console-modal-desc">将撤销其在 {user.node_count} 个节点的访问权限并立即失效订阅。节点重载时现有连接可能短暂中断，离线节点恢复后自动清理。</p></div><div className="field"><Label htmlFor="disable-reason">停用备注 <span className="text-muted-foreground font-normal">可选</span></Label><Input id="disable-reason" placeholder="默认：管理员停用" value={reason} onChange={e => setReason(e.target.value)} maxLength={160} /></div>{mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}{pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后点击页面上的“找回操作”。</p>}<div className="console-modal-footer"><Button disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button color="danger" variant="filled" disabled={mutation.isPending || !!pending} onClick={() => mutation.mutate()}>{mutation.isPending && <LoaderCircle className="animate-spin" />}确认禁用</Button></div></div></Modal></>
}
export function EnableUserButton({ user, size }: { user: User; size?: 'sm' | 'default' }) {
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
    onError: err => {
      if (err instanceof ApiError && (err.status === 409 || err.code === 'STALE_REVISION')) {
        void Promise.all([client.invalidateQueries({ queryKey: ['users'] }), client.invalidateQueries({ queryKey: ['user', user.id] })])
      }
    },
  })
  return <><Button type="primary" size={size === 'sm' ? 'small' : undefined} disabled={user.status !== 'disabled'} onClick={() => { setReason(''); mutation.reset(); setOpen(true) }}><ShieldCheck size={size === 'sm' ? 14 : 16} />重新启用</Button><Modal open={open} onCancel={() => (value => { if (!mutation.isPending) setOpen(value) })(false)} footer={null} centered destroyOnHidden width={440} closable={!mutation.isPending ? { 'aria-label': '关闭' } : false}><div className="console-modal-body"><div className="console-modal-header"><h2 className="console-modal-title">重新启用「{user.display_name}」？</h2><p className="console-modal-desc">保留账号和历史流量，自动生成全新节点密码与订阅链接（旧链接不会恢复，启用后请将新链接发给用户）。失联节点上的旧凭据仍需等待撤销。</p></div>
    {groups.isPending || groups.error ? <DataState loading={groups.isPending} error={groups.error} retry={() => groups.refetch()} /> : <div className="notice"><p>按当前授权范围恢复：{selectedGroups.length > 0 ? `分组「${selectedGroups.map(group => group.name).join('、')}」` : ''}{selectedGroups.length > 0 && directGrants.length > 0 ? ' + ' : ''}{directGrants.length > 0 ? `直选 ${directGrants.length} 项` : ''}{selectedGroups.length === 0 && directGrants.length === 0 ? '无可用授权' : ''}，共 {nodeCount} 个节点。{nodeCount === 0 && '请先检查授权组的节点配置。'}</p></div>}
    <div className="field"><Label htmlFor="enable-reason">启用原因 <span className="text-muted-foreground font-normal">可选</span></Label><Input id="enable-reason" placeholder="默认：管理员重新启用" value={reason} onChange={e => setReason(e.target.value)} maxLength={160} /></div>
    {mutation.error && <p role="alert" className="field-error">{mutation.error.message}</p>}
    {pending && !mutation.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后点击页面上的“找回操作”。</p>}
    <div className="console-modal-footer"><Button disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button><Button type="primary" disabled={mutation.isPending || !!pending || !nodeCount || !!groups.error} onClick={() => mutation.mutate()}>{mutation.isPending ? <LoaderCircle className="animate-spin" /> : <ShieldCheck />}确认重新启用</Button></div>
  </div></Modal></>
}
