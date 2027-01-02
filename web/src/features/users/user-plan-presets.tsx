import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Input as AntInput, InputNumber, Modal, Popconfirm, Select, Space, Tag } from 'antd'
import { Plus, Sparkles, Trash2 } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { formatBytes, generateIdempotencyKey } from '@/shared/lib/format'
import { gibToQuotaBytes, quotaBytesToGib } from '@/shared/lib/quota'
import { formatDateTimeLocalInput } from '@/shared/lib/timezone'
import { toast } from '@/shared/lib/toast'

export type AppliedUserPlan = {
  group_ids: string[]
  expires_local: string
  quota_gib: string
  quota_reset_day: number
  note_template: string
  plan_name: string
}

function computePlanExpiryLocal(days: number): string {
  if (days <= 0) return ''
  return formatDateTimeLocalInput(new Date(Date.now() + days * 86_400_000).toISOString())
}

export function UserPlanPresetBar({
  groups,
  onApply,
}: {
  groups: Schema['Group'][]
  onApply: (plan: AppliedUserPlan) => void
}) {
  const client = useQueryClient()
  const plansQuery = useQuery({ queryKey: ['user-plans'], queryFn: ({ signal }) => api.userPlans(signal) })
  const [manageOpen, setManageOpen] = useState(false)
  const [editingId, setEditingId] = useState<string>('')
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [groupIds, setGroupIds] = useState<string[]>([])
  const [durationDays, setDurationDays] = useState<number>(30)
  const [quotaGib, setQuotaGib] = useState<string>('200')
  const [quotaResetDay, setQuotaResetDay] = useState<number>(1)
  const [noteTemplate, setNoteTemplate] = useState('')

  const resetEditor = () => {
    setEditingId('')
    setName('')
    setDescription('')
    setGroupIds(groups.length === 1 ? [groups[0].id] : [])
    setDurationDays(30)
    setQuotaGib('200')
    setQuotaResetDay(1)
    setNoteTemplate('')
  }

  const savePlan = useMutation({
    mutationFn: () => api.saveUserPlan({
      ...(editingId ? { id: editingId } : {}),
      name: name.trim(),
      description: description.trim(),
      group_ids: groupIds,
      duration_days: Math.max(0, Math.min(3650, Math.trunc(durationDays || 0))),
      quota_limit_bytes: gibToQuotaBytes(quotaGib),
      quota_reset_day: Math.max(0, Math.min(31, Math.trunc(quotaResetDay || 0))),
      note_template: noteTemplate.trim(),
    }, generateIdempotencyKey()),
    onSuccess: async saved => {
      toast.success(`已保存套餐模板「${saved.name}」`)
      resetEditor()
      await client.invalidateQueries({ queryKey: ['user-plans'] })
    },
    onError: err => toast.error(err.message),
  })

  const deletePlan = useMutation({
    mutationFn: (id: string) => api.deleteUserPlan(id),
    onSuccess: async () => {
      toast.success('已删除套餐模板')
      await client.invalidateQueries({ queryKey: ['user-plans'] })
    },
    onError: err => toast.error(err.message),
  })

  const plans = plansQuery.data ?? []

  const applyPlan = (plan: Schema['UserPlan']) => {
    const expires_local = computePlanExpiryLocal(plan.duration_days)
    onApply({
      group_ids: plan.group_ids,
      expires_local,
      quota_gib: quotaBytesToGib(plan.quota_limit_bytes),
      quota_reset_day: plan.quota_reset_day,
      note_template: plan.note_template,
      plan_name: plan.name,
    })
    toast.success(`已套用套餐「${plan.name}」`)
  }

  const startEdit = (plan: Schema['UserPlan']) => {
    setEditingId(plan.id)
    setName(plan.name)
    setDescription(plan.description)
    setGroupIds(plan.group_ids)
    setDurationDays(plan.duration_days)
    setQuotaGib(quotaBytesToGib(plan.quota_limit_bytes))
    setQuotaResetDay(plan.quota_reset_day)
    setNoteTemplate(plan.note_template)
  }

  return <>
    <div className="rounded-lg border bg-muted/20 px-3 py-2.5 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-xs font-medium text-foreground">
          <Sparkles size={13} className="text-primary" />
          快捷套餐模板
        </span>
        <AntButton size="small" type="link" className="!px-1 !h-6 text-xs" onClick={() => { resetEditor(); setManageOpen(true) }}>
          管理模板
        </AntButton>
      </div>
      {plans.length > 0 ? (
        <div className="flex flex-wrap gap-1.5">
          {plans.map(plan => (
            <AntButton
              key={plan.id}
              size="small"
              onClick={() => applyPlan(plan)}
            >
              {plan.name}
              {plan.quota_limit_bytes !== '0' ? ` · ${formatBytes(plan.quota_limit_bytes)}` : ''}
              {plan.duration_days > 0 ? ` · ${plan.duration_days}天` : ''}
            </AntButton>
          ))}
        </div>
      ) : (
        <p className="text-xs text-muted-foreground">尚未创建套餐模板；点击右侧「管理模板」可预设常用有效期、流量配额与节点组，开号时一键填充。</p>
      )}
    </div>

    <Modal
      open={manageOpen}
      onCancel={() => setManageOpen(false)}
      title="管理用户套餐模板"
      width={620}
      footer={<AntButton onClick={() => setManageOpen(false)}>完成</AntButton>}
    >
      <div className="space-y-4 pt-2">
        {plans.length > 0 && (
          <div className="space-y-2">
            <p className="text-xs font-medium text-muted-foreground">已有模板（{plans.length}）</p>
            <ul className="divide-y rounded-lg border">
              {plans.map(plan => (
                <li key={plan.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <strong className="text-sm text-foreground">{plan.name}</strong>
                      {plan.duration_days > 0 ? <Tag className="!m-0">{plan.duration_days} 天</Tag> : <Tag className="!m-0">长期</Tag>}
                      {plan.quota_limit_bytes !== '0' ? <Tag color="blue" className="!m-0">{formatBytes(plan.quota_limit_bytes)}</Tag> : <Tag className="!m-0">不限流量</Tag>}
                      {plan.quota_reset_day > 0 && <Tag color="geekblue" className="!m-0">每月 {plan.quota_reset_day} 日重置</Tag>}
                    </div>
                    {plan.description && <p className="mt-0.5 text-muted-foreground">{plan.description}</p>}
                  </div>
                  <Space size={4}>
                    <AntButton size="small" onClick={() => startEdit(plan)}>编辑</AntButton>
                    <Popconfirm title={`删除套餐「${plan.name}」？`} okText="删除" cancelText="取消" onConfirm={() => deletePlan.mutate(plan.id)}>
                      <AntButton size="small" danger icon={<Trash2 size={12} />} loading={deletePlan.isPending} />
                    </Popconfirm>
                  </Space>
                </li>
              ))}
            </ul>
          </div>
        )}

        <div className="rounded-lg border bg-muted/15 p-3.5 space-y-3">
          <div className="flex items-center justify-between">
            <span className="text-sm font-medium">{editingId ? '编辑套餐模板' : '新建套餐模板'}</span>
            {editingId && <AntButton size="small" type="link" onClick={resetEditor}>切换为新建</AntButton>}
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <label className="text-xs text-muted-foreground" htmlFor="plan-name">模板名称 *</label>
              <AntInput id="plan-name" placeholder="例如：月付 200GB 标准" maxLength={40} value={name} onChange={e => setName(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-muted-foreground" htmlFor="plan-note">默认用户备注</label>
              <AntInput id="plan-note" placeholder="可选，开号时自动填入备注" maxLength={120} value={noteTemplate} onChange={e => setNoteTemplate(e.target.value)} />
            </div>
          </div>
          <div className="grid gap-3 sm:grid-cols-3">
            <div className="space-y-1">
              <label className="text-xs text-muted-foreground" htmlFor="plan-days">有效天数（0=长期）</label>
              <InputNumber id="plan-days" className="!w-full" min={0} max={3650} value={durationDays} onChange={v => setDurationDays(Number(v ?? 0))} />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-muted-foreground" htmlFor="plan-quota">流量配额 GiB（0=不限）</label>
              <AntInput id="plan-quota" value={quotaGib} onChange={e => setQuotaGib(e.target.value)} placeholder="200" />
            </div>
            <div className="space-y-1">
              <label className="text-xs text-muted-foreground" htmlFor="plan-reset">每月重置日（0=关闭）</label>
              <InputNumber id="plan-reset" className="!w-full" min={0} max={31} value={quotaResetDay} onChange={v => setQuotaResetDay(Number(v ?? 0))} />
            </div>
          </div>
          <div className="space-y-1">
            <label className="text-xs text-muted-foreground">默认授权节点组</label>
            <Select
              mode="multiple"
              allowClear
              className="w-full"
              placeholder="可选：默认勾选的节点组"
              value={groupIds}
              onChange={setGroupIds}
              options={groups.map(g => ({ value: g.id, label: `${g.name} (${g.node_ids.length} 节点)` }))}
            />
          </div>
          <div className="space-y-1">
            <label className="text-xs text-muted-foreground" htmlFor="plan-desc">说明（可选）</label>
            <AntInput id="plan-desc" placeholder="简短描述适用场景" maxLength={120} value={description} onChange={e => setDescription(e.target.value)} />
          </div>
          {savePlan.error && <Alert type="error" showIcon title={savePlan.error.message} />}
          <div className="flex justify-end">
            <AntButton type="primary" icon={<Plus size={14} />} loading={savePlan.isPending} disabled={!name.trim()} onClick={() => savePlan.mutate()}>
              {editingId ? '保存修改' : '保存套餐模板'}
            </AntButton>
          </div>
        </div>
      </div>
    </Modal>
  </>
}
