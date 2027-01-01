import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Progress } from 'antd'
import { ArrowRight, CheckCircle2, Copy, Download, Globe, LoaderCircle, SlidersHorizontal, Users as UsersIcon } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema, User } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { DataState } from '@/components/business/common'
import { StatusBadge } from '@/components/business/status'
import { NodeEndpointPicker } from '@/components/business/user-grants'
import { DateTimeField, ExpiryQuickChips, QuotaQuickChips, QuotaResetDayField } from '@/components/business/user-quota-controls'
import { UserPlanPresetBar } from '@/components/business/user-plan-presets'
import { copyText, csvSafeCell, generateIdempotencyKey } from '@/lib/format'
import { useAllNodesForGrants } from '@/lib/grants'
import { submitUserRequest, usePendingRequest } from '@/lib/pending-request'
import { parseDateTimeLocalInput } from '@/lib/timezone'
import { gibToQuotaBytes } from '@/lib/quota'
import { toast } from '@/lib/toast'

type EndpointGrant = Schema['EndpointGrant']

type BatchCreatedDelivery = {
  id: string
  display_name: string
  note: string
  portal_url: string
  adaptive_url: string
  mihomo_url: string
  error?: string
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

export function BatchCreateUsersButton() {
  const [open, setOpen] = useState(false)
  const [lines, setLines] = useState('')
  const [groupIDs, setGroupIDs] = useState<string[] | null>(null)
  const [endpoints, setEndpoints] = useState<EndpointGrant[]>([])
  const [expiresLocal, setExpiresLocal] = useState('')
  const [quotaGib, setQuotaGib] = useState('0')
  const [quotaResetDay, setQuotaResetDay] = useState(0)
  const [formError, setFormError] = useState('')
  const [createdBatch, setCreatedBatch] = useState<{ opId: string; users: Array<{ id: string; display_name: string; note: string }> } | null>(null)
  const [deliveries, setDeliveries] = useState<BatchCreatedDelivery[]>([])
  const [loadingLinks, setLoadingLinks] = useState(false)
  const fetchedBatchOpRef = useRef('')
  const client = useQueryClient()
  const pending = usePendingRequest()
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open && !createdBatch })
  const nodesQuery = useAllNodesForGrants(open && !createdBatch)
  const selectedGroupIDs = groupIDs ?? (groups.data?.length === 1 && endpoints.length === 0 ? [groups.data[0].id] : [])
  const opQuery = useQuery({
    queryKey: ['operation', createdBatch?.opId ?? ''],
    queryFn: ({ signal }) => api.operation(createdBatch!.opId, signal),
    enabled: open && !!createdBatch?.opId,
    refetchInterval: q => ['queued', 'running'].includes(q.state.data?.state ?? '') ? 700 : false,
  })
  const parsed = useMemo(() => parseBatchUserLines(lines), [lines])

  const op = opQuery.data
  const opDone = !!op && !['queued', 'running'].includes(op.state)

  useEffect(() => {
    if (!open || !createdBatch || !opDone || op?.state === 'failed') return
    if (fetchedBatchOpRef.current === createdBatch.opId) return
    fetchedBatchOpRef.current = createdBatch.opId
    let cancelled = false
    const fetchAll = async () => {
      setLoadingLinks(true)
      const results: BatchCreatedDelivery[] = new Array(createdBatch.users.length)
      let cursor = 0
      const worker = async () => {
        while (cursor < createdBatch.users.length && !cancelled) {
          const idx = cursor++
          const u = createdBatch.users[idx]
          try {
            const link = await api.subscriptionLink(u.id, generateIdempotencyKey())
            results[idx] = {
              id: u.id,
              display_name: u.display_name,
              note: u.note,
              portal_url: link.portal_url ?? '',
              adaptive_url: link.adaptive_url ?? link.url,
              mihomo_url: link.mihomo_url ?? '',
            }
          } catch (err) {
            results[idx] = {
              id: u.id,
              display_name: u.display_name,
              note: u.note,
              portal_url: '',
              adaptive_url: '',
              mihomo_url: '',
              error: err instanceof Error ? err.message : '尚未就绪',
            }
          }
        }
      }
      await Promise.all(Array.from({ length: Math.min(4, createdBatch.users.length) }, () => worker()))
      if (!cancelled) {
        setDeliveries(results)
        setLoadingLinks(false)
        await Promise.all([
          client.invalidateQueries({ queryKey: ['users'] }),
          client.invalidateQueries({ queryKey: ['overview'] }),
        ])
      }
    }
    void fetchAll()
    return () => { cancelled = true }
  }, [open, createdBatch, opDone, op?.state, client])

  const resetAll = () => {
    fetchedBatchOpRef.current = ''
    setLines('')
    setGroupIDs(null)
    setEndpoints([])
    setExpiresLocal('')
    setQuotaGib('0')
    setQuotaResetDay(0)
    setFormError('')
    setCreatedBatch(null)
    setDeliveries([])
    setLoadingLinks(false)
  }

  const closeDialog = () => {
    setOpen(false)
    resetAll()
    mutation.reset()
  }

  const mutation = useMutation({
    mutationFn: (usersSnapshot: { display_name: string; note: string }[]) => {
      const expires_at = parseDateTimeLocalInput(expiresLocal) ?? undefined
      const quota_limit_bytes = gibToQuotaBytes(quotaGib)
      return submitUserRequest('batch_create_users', key => api.batchCreateUsers({
        users: usersSnapshot,
        ...(selectedGroupIDs.length > 0 ? { group_ids: selectedGroupIDs } : {}),
        ...(endpoints.length > 0 ? { endpoints } : {}),
        ...(expires_at ? { expires_at } : {}),
        ...(quota_limit_bytes !== '0' ? { quota_limit_bytes } : {}),
        ...(quotaResetDay > 0 ? { quota_reset_day: quotaResetDay } : {}),
      }, key))
    },
    onSuccess: async (result, usersSnapshot) => {
      const mapped = result.user_ids.map((id, i) => ({
        id,
        display_name: usersSnapshot[i]?.display_name ?? id,
        note: usersSnapshot[i]?.note ?? '',
      }))
      setCreatedBatch({ opId: result.operation_id, users: mapped })
      setDeliveries([])
      fetchedBatchOpRef.current = ''
      await Promise.all([
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
      ])
    },
  })

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault()
    setFormError('')
    const snapshot = [...parsed]
    if (snapshot.length < 1 || snapshot.length > 50) { setFormError('请输入 1 至 50 位有效用户（每行一位）。'); return }
    if (snapshot.some(u => !u.display_name || [...u.display_name].length > 40)) { setFormError('每位用户名称须为 1 至 40 个字符。'); return }
    if (selectedGroupIDs.length === 0 && endpoints.length === 0) { setFormError('请至少选择一个授权节点组或具体节点/协议。'); return }
    mutation.mutate(snapshot)
  }

  const copyAllDeliveries = () => {
    const ready = deliveries.filter(d => d.adaptive_url || d.portal_url)
    if (!ready.length) return
    const text = ready.map(d => {
      const parts = [`${d.display_name}${d.note ? ` (${d.note})` : ''}`]
      if (d.portal_url) parts.push(`自助门户: ${d.portal_url}`)
      if (d.adaptive_url) parts.push(`自适应订阅: ${d.adaptive_url}`)
      return parts.join('\n')
    }).join('\n\n')
    void copyText(text).then(ok => {
      if (ok) toast.success(`已复制 ${ready.length} 位用户的门户与订阅链接`)
      else toast.error('写入剪贴板失败')
    })
  }

  const exportCsv = () => {
    const ready = deliveries.filter(d => d.adaptive_url || d.portal_url)
    if (!ready.length) return
    const header = ['用户名称', '备注', '用户ID', '自助门户链接', '自适应节点列表', 'Mihomo Nodelist']
    const rows = [header, ...ready.map(d => [d.display_name, d.note, d.id, d.portal_url, d.adaptive_url, d.mihomo_url])]
    const csv = '\uFEFF' + rows.map(r => r.map(csvSafeCell).join(',')).join('\n')
    const blob = new Blob([csv], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `sbctl-users-${new Date().toISOString().slice(0, 10)}.csv`
    a.click()
    URL.revokeObjectURL(url)
    toast.success(`已导出 ${ready.length} 条订阅交付 CSV`)
  }

  const totalTargets = op?.targets.length ?? 0
  const verifiedTargets = op?.targets.filter(t => t.state === 'verified').length ?? 0
  const readyCount = deliveries.filter(d => d.adaptive_url || d.portal_url).length

  return <>
    <Button variant="outline" onClick={() => { resetAll(); mutation.reset(); setOpen(true) }}><UsersIcon size={16} />批量添加</Button>
    <Dialog open={open} onOpenChange={v => { if (!v && !mutation.isPending) closeDialog() }}>
      <DialogContent className="sm:max-w-2xl max-h-[90vh] overflow-y-auto" showCloseButton={!mutation.isPending}>
        {createdBatch ? <>
          <DialogHeader>
            <div className="flex flex-wrap items-center gap-2">
              <DialogTitle>
                {op?.state === 'completed'
                  ? `已批量创建 ${createdBatch.users.length} 位用户`
                  : op?.state === 'failed'
                    ? '批量创建下发异常'
                    : op?.state === 'partial'
                      ? `已创建 ${createdBatch.users.length} 位用户（部分节点待同步）`
                      : `正在批量下发 ${createdBatch.users.length} 位用户…`}
              </DialogTitle>
              {op && <StatusBadge status={op.state} />}
            </div>
            <DialogDescription>
              {op?.state === 'completed'
                ? '节点凭据与公开订阅已生成，可直接一键复制全部门户/订阅链接或导出 CSV 分发。'
                : '同一节点已合并下发，通常 1~3 秒完成；关闭弹窗不会中断后台任务。'}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4">
            {totalTargets > 0 && (
              <div className="space-y-1.5">
                <div className="flex items-center justify-between text-xs text-muted-foreground">
                  <span>节点下发进度</span>
                  <span className="tabular-nums">{verifiedTargets}/{totalTargets} 个节点已生效</span>
                </div>
                <Progress
                  percent={Math.round(100 * verifiedTargets / totalTargets)}
                  showInfo={false}
                  size={['100%', 6]}
                  strokeColor={op?.state === 'failed' ? 'var(--destructive)' : verifiedTargets === totalTargets ? 'var(--success)' : 'var(--primary)'}
                />
              </div>
            )}
            {(!opDone || loadingLinks) && (
              <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
                <LoaderCircle size={15} className="animate-spin" />
                {opDone ? '正在批量提取订阅与自助门户链接…' : '正在同步节点凭证并发布订阅…'}
              </p>
            )}
            {deliveries.length > 0 && (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <p className="flex items-center gap-1.5 text-sm font-medium text-success">
                    <CheckCircle2 size={15} />已就绪 {readyCount}/{deliveries.length} 位用户的订阅链接
                  </p>
                  <div className="flex flex-wrap gap-2">
                    <Button type="button" size="sm" variant="outline" disabled={readyCount === 0} onClick={copyAllDeliveries}>
                      <Copy size={13} />一键复制全部
                    </Button>
                    <Button type="button" size="sm" variant="outline" disabled={readyCount === 0} onClick={exportCsv}>
                      <Download size={13} />导出 CSV
                    </Button>
                  </div>
                </div>
                <ul className="max-h-72 overflow-y-auto divide-y rounded-lg border">
                  {deliveries.map(d => (
                    <li key={d.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5 text-xs">
                      <div className="min-w-0">
                        <strong className="text-sm text-foreground">{d.display_name}</strong>
                        {d.note && <span className="ml-1.5 text-muted-foreground">({d.note})</span>}
                        {d.error && <p className="text-warning mt-0.5">{d.error}</p>}
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                        {d.portal_url && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => {
                              void copyText(d.portal_url).then(ok => {
                                if (ok) toast.success(`已复制「${d.display_name}」的自助门户链接`)
                              })
                            }}
                          >
                            <Globe size={12} />门户
                          </Button>
                        )}
                        {d.adaptive_url && (
                          <Button
                            type="button"
                            size="sm"
                            variant="secondary"
                            onClick={() => {
                              void copyText(d.adaptive_url).then(ok => {
                                if (ok) toast.success(`已复制「${d.display_name}」的订阅链接`)
                              })
                            }}
                          >
                            <Copy size={12} />订阅
                          </Button>
                        )}
                      </div>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
          <DialogFooter className="gap-2 sm:justify-between">
            <Link to="/operations/$operationId" params={{ operationId: createdBatch.opId }} search={{}} onClick={closeDialog} className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-primary hover:underline">
              查看操作详情<ArrowRight size={13} />
            </Link>
            <Button type="button" onClick={closeDialog}>完成</Button>
          </DialogFooter>
        </> : <>
          <DialogHeader>
            <DialogTitle>批量添加用户（单次最多 50 位）</DialogTitle>
            <DialogDescription>同一节点合并下发，完成后直接在弹窗内汇总所有订阅与自助门户链接。</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSubmit} className="space-y-4">
            <UserPlanPresetBar
              groups={groups.data ?? []}
              onApply={plan => {
                if (plan.group_ids.length > 0) setGroupIDs(plan.group_ids)
                setExpiresLocal(plan.expires_local)
                setQuotaGib(plan.quota_gib)
                setQuotaResetDay(plan.quota_reset_day)
              }}
            />
            <div className="field">
              <Label htmlFor="batch-users-lines">用户列表（每行一位，可用 <code>名称 | 备注</code>）</Label>
              <Textarea id="batch-users-lines" rows={5} disabled={mutation.isPending} placeholder={'陈同学 | 手机+电脑\n小林 | 测试设备\nAlex'} value={lines} onChange={e => setLines(e.target.value)} />
              <p className="text-xs text-muted-foreground">已解析 {parsed.length} 位用户（1 ~ 50）</p>
            </div>
            <fieldset>
              <legend className="mb-2 text-sm font-medium">统一授权节点组（可选，与下方直选取并集）</legend>
              {groups.isPending || groups.error ? <DataState loading={groups.isPending} error={groups.error} retry={() => groups.refetch()} /> : (
                <div className="group-options">
                  {groups.data?.map(group => (
                    <label key={group.id} htmlFor={`batch-grant-${group.id}`}>
                      <Checkbox id={`batch-grant-${group.id}`} checked={selectedGroupIDs.includes(group.id)} onCheckedChange={checked => setGroupIDs(checked === true ? [...selectedGroupIDs, group.id] : selectedGroupIDs.filter(x => x !== group.id))} />
                      <span>{group.name}<small>{group.node_ids.length} 个节点</small></span>
                    </label>
                  ))}
                </div>
              )}
            </fieldset>
            {nodesQuery.data && nodesQuery.data.length > 0 && (
              <div className="rounded-lg border p-3.5">
                <NodeEndpointPicker
                  nodes={nodesQuery.data}
                  groups={groups.data ?? []}
                  selectedGroups={selectedGroupIDs}
                  selectedEndpoints={endpoints}
                  disabled={mutation.isPending}
                  onChange={(nextGroups, nextEndpoints) => {
                    setGroupIDs(nextGroups)
                    setEndpoints(nextEndpoints)
                  }}
                  onNavigateAway={closeDialog}
                />
              </div>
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
              <Button type="button" variant="outline" disabled={mutation.isPending} onClick={closeDialog}>取消</Button>
              <Button type="submit" disabled={mutation.isPending || !!pending || (!groups.data?.length && !nodesQuery.data?.length)}>{mutation.isPending ? <LoaderCircle size={15} className="animate-spin" /> : <UsersIcon size={15} />}批量创建并下发</Button>
            </DialogFooter>
          </form>
        </>}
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
  const [autoReenable, setAutoReenable] = useState(false)
  const [reason, setReason] = useState('管理员批量调整有效期与流量配额')
  const [key, setKey] = useState(() => generateIdempotencyKey())
  const client = useQueryClient()
  const disabledUsers = users.filter(u => u.status === 'disabled' && !u.archived)
  const hasDisabled = disabledUsers.length > 0
  const mutation = useMutation({
    mutationFn: () => api.batchEditUsers({
      user_ids: users.map(u => u.id),
      set_expires_at: setExpires,
      ...(setExpires ? { expires_at: permanent ? null : parseDateTimeLocalInput(expiresLocal) } : {}),
      set_quota_limit: setQuota,
      ...(setQuota ? { quota_limit_bytes: gibToQuotaBytes(quotaGib) } : {}),
      set_quota_reset_day: setResetDay,
      ...(setResetDay ? { quota_reset_day: quotaResetDay } : {}),
      ...(hasDisabled && autoReenable ? { auto_reenable: true } : {}),
      reason: reason.trim(),
    }, key),
    onSuccess: async res => {
      setOpen(false)
      const reenabledCount = res.reenabled_count ?? 0
      toast.success(`已批量更新 ${users.length} 位用户配置${reenabledCount > 0 ? `，并自动恢复启用 ${reenabledCount} 位` : ''}`)
      onDone?.()
      await Promise.all(['users', 'user', 'user-audit', 'subscription', 'alerts', 'overview', 'operations'].map(k => client.invalidateQueries({ queryKey: [k] })))
    },
  })
  return <>
    <Button size="sm" variant="outline" disabled={!users.length || users.length > 100} onClick={() => {
      setSetExpires(false)
      setPermanent(false)
      setExpiresLocal('')
      setSetQuota(false)
      setQuotaGib('0')
      setSetResetDay(false)
      setQuotaResetDay(0)
      const nowMs = Date.now()
      const allAuto = hasDisabled && disabledUsers.every(u => u.quota_state === 'exceeded' || (u.expires_at ? Date.parse(u.expires_at) <= nowMs : false))
      setAutoReenable(allAuto)
      setReason('管理员批量调整有效期与流量配额')
      setKey(generateIdempotencyKey())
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
              <Checkbox checked={setExpires} onCheckedChange={v => { setSetExpires(v === true); setPermanent(false); setKey(generateIdempotencyKey()) }} />
              <span>统一调整到期时间</span>
            </label>
            {setExpires && (
              <div className="field pt-1">
                <Label htmlFor="batch-edit-exp">到期时间</Label>
                <DateTimeField id="batch-edit-exp" disabled={permanent} value={expiresLocal} onChange={next => { setExpiresLocal(next); setKey(generateIdempotencyKey()) }} />
                {!permanent && <ExpiryQuickChips value={expiresLocal} onChange={next => { if (!next) { setPermanent(true); setExpiresLocal('') } else { setExpiresLocal(next) } setKey(generateIdempotencyKey()) }} />}
                <label className="flex items-center gap-2 text-sm cursor-pointer">
                  <Checkbox checked={permanent} onCheckedChange={v => { setPermanent(v === true); setKey(generateIdempotencyKey()) }} />
                  清除所选用户的到期时间，设为永久有效
                </label>
              </div>
            )}
          </div>
          <div className="rounded-lg border p-3.5 space-y-2">
            <label className="flex items-center gap-2 text-sm font-medium cursor-pointer">
              <Checkbox checked={setQuota} onCheckedChange={v => { setSetQuota(v === true); setKey(generateIdempotencyKey()) }} />
              <span>统一调整流量配额 (GiB)</span>
            </label>
            {setQuota && (
              <div className="field pt-1">
                <Label htmlFor="batch-edit-quota">配额上限（0 表示不限流量）</Label>
                <Input id="batch-edit-quota" required type="number" min="0" step="any" value={quotaGib} onChange={e => { setQuotaGib(e.target.value); setKey(generateIdempotencyKey()) }} />
                <QuotaQuickChips value={quotaGib} onChange={next => { setQuotaGib(next); setKey(generateIdempotencyKey()) }} />
              </div>
            )}
          </div>
          <div className="rounded-lg border p-3.5 space-y-2">
            <label className="flex items-center gap-2 text-sm font-medium cursor-pointer">
              <Checkbox checked={setResetDay} onCheckedChange={v => { setSetResetDay(v === true); setKey(generateIdempotencyKey()) }} />
              <span>统一调整每月流量自动重置日</span>
            </label>
            {setResetDay && (
              <div className="pt-1">
                <QuotaResetDayField id="batch-edit-reset-day" value={quotaResetDay} onChange={next => { setQuotaResetDay(next); setKey(generateIdempotencyKey()) }} />
              </div>
            )}
          </div>
          {hasDisabled && (
            <label className="flex items-start gap-2.5 rounded-lg border bg-muted/20 px-3 py-2.5 text-sm leading-6 cursor-pointer">
              <Checkbox checked={autoReenable} onCheckedChange={v => { setAutoReenable(v === true); setKey(generateIdempotencyKey()) }} className="mt-1" />
              <span>保存后自动重新启用所选已禁用且满足有效期/配额条件的用户</span>
            </label>
          )}
          <div className="field">
            <Label htmlFor="batch-edit-reason">调整原因</Label>
            <Input id="batch-edit-reason" maxLength={256} value={reason} onChange={e => { setReason(e.target.value); setKey(generateIdempotencyKey()) }} />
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
