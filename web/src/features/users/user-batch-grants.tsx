import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Modal, Segmented } from 'antd'
import { Network } from '@/shared/ui/icons'
import { ApiError, api } from '@/api/client'
import type { Schema, User } from '@/api/types'
import { Checkbox } from '@/shared/ui/checkbox'
import { Input } from '@/shared/ui/input'
import { Label } from '@/shared/ui/label'
import { DataState } from '@/shared/ui/common'
import { NodeEndpointPicker } from './user-grants'
import { generateIdempotencyKey } from '@/shared/lib/format'
import { useAllNodesForGrants } from '@/shared/lib/grants'
import { toast } from '@/shared/lib/toast'

type Mode = Schema['BatchUserGrantsInput']['mode']
type EndpointGrant = Schema['EndpointGrant']

const MODE_DESC: Record<Mode, string> = {
  add: '在每位所选用户现有权限基础上追加下方节点组与协议入口，保留其原有权限。',
  remove: '从每位所选用户现有权限中移除下方节点组或具体节点/协议（含随组展开拆解）；移除后将无任何权限的用户会自动跳过。',
  replace: '将每位所选用户的授权统一替换为下方节点组与协议入口（谨慎使用）。',
}

function BatchGrantsDialogBody({
  users,
  onDone,
  onClose,
  onPendingChange,
}: {
  users: User[]
  onDone: () => void
  onClose: () => void
  onPendingChange: (pending: boolean) => void
}) {
  const [mode, setMode] = useState<Mode>('add')
  const [groupIDs, setGroupIDs] = useState<string[]>([])
  const [endpoints, setEndpoints] = useState<EndpointGrant[]>([])
  const [reason, setReason] = useState('')
  const [formError, setFormError] = useState('')
  const [reqKey, setReqKey] = useState(() => generateIdempotencyKey())
  const [doneResult, setDoneResult] = useState<Schema['BatchUserGrantsResult'] | null>(null)
  const client = useQueryClient()

  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal) })
  const nodesQuery = useAllNodesForGrants(true)

  const disabledCount = users.filter(u => u.status === 'disabled' || u.archived).length
  const activeCount = users.length - disabledCount

  const mutation = useMutation({
    onMutate: () => onPendingChange(true),
    mutationFn: () => api.batchUpdateGrants({
      user_ids: users.map(u => u.id),
      mode,
      ...(groupIDs.length > 0 ? { group_ids: groupIDs } : {}),
      ...(endpoints.length > 0 ? { endpoints } : {}),
      ...(reason.trim() ? { reason: reason.trim() } : {}),
    }, reqKey),
    onSuccess: async res => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
      const parts: string[] = []
      if (res.updated > 0) parts.push(`已下发 ${res.updated} 位用户授权变更`)
      if (res.unchanged > 0) parts.push(`${res.unchanged} 位无变化`)
      if (res.skipped.length > 0) parts.push(`${res.skipped.length} 位已跳过`)
      toast.success(parts.join('，') || '批量授权已处理')
      onDone()
      if (res.skipped.length > 0) {
        setDoneResult(res)
      } else {
        onClose()
      }
    },
    onError: err => {
      // Keep the same Idempotency-Key across network/5xx retries; only rotate on 4xx rejection.
      if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
        setReqKey(generateIdempotencyKey())
      }
      setFormError(err.message)
    },
    onSettled: () => onPendingChange(false),
  })

  const toggleGroup = (id: string, checked: boolean) => {
    setFormError('')
    setReqKey(generateIdempotencyKey())
    setGroupIDs(prev => checked ? (prev.includes(id) ? prev : [...prev, id]) : prev.filter(x => x !== id))
  }

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault()
    setFormError('')
    if (users.length === 0 || users.length > 100) {
      setFormError('单次批量授权支持 1 至 100 位用户。')
      return
    }
    if (groupIDs.length === 0 && endpoints.length === 0) {
      setFormError('请至少选择一个节点组或具体节点/协议。')
      return
    }
    mutation.mutate()
  }

  if (doneResult) {
    return (
      <div className="space-y-4">
        <div className="console-modal-header">
          <h2 className="console-modal-title">批量授权已完成（部分跳过）</h2>
          <p className="console-modal-desc">
            已更新 {doneResult.updated} 位，无变化 {doneResult.unchanged} 位，跳过 {doneResult.skipped.length} 位。
          </p>
        </div>
        <Alert
          type="warning"
          showIcon
          title={`以下 ${doneResult.skipped.length} 位用户未变更，请核对原因`}
          description={
            <ul className="mt-1.5 max-h-56 space-y-1 overflow-auto text-xs">
              {doneResult.skipped.map(item => (
                <li key={item.user_id}>
                  <strong>{item.display_name || item.user_id}</strong>：{item.reason}
                </li>
              ))}
            </ul>
          }
        />
        <div className="console-modal-footer">
          <Button type="primary" onClick={onClose}>知道了</Button>
        </div>
      </div>
    )
  }

  return (
    <form className="space-y-4" onSubmit={handleSubmit}>
      <div className="console-modal-header">
        <h2 className="console-modal-title">批量调整授权（已选 {users.length} 位用户）</h2>
        <p className="console-modal-desc">
          {disabledCount > 0
            ? `其中 ${activeCount} 位活跃用户将生效，${disabledCount} 位已禁用或已归档用户会自动跳过。`
            : '对选中的多位用户一次性追加、移除或统一替换节点与协议权限。'}
        </p>
      </div>

      <div className="space-y-1.5">
        <Segmented
          block
          value={mode}
          disabled={mutation.isPending}
          onChange={v => {
            setMode(v as Mode)
            setReqKey(generateIdempotencyKey())
            setFormError('')
          }}
          options={[
            { label: '追加授权', value: 'add' },
            { label: '移除授权', value: 'remove' },
            { label: '统一替换', value: 'replace' },
          ]}
        />
        <p className="text-xs text-muted-foreground">{MODE_DESC[mode]}</p>
      </div>

      <div className="space-y-2">
        <Label>节点组（勾选即包含组内全部启用节点与协议）</Label>
        {!groupsQuery.data ? (
          <DataState loading={groupsQuery.isPending} error={groupsQuery.error} retry={() => { void groupsQuery.refetch() }} />
        ) : groupsQuery.data.length === 0 ? (
          <p className="text-xs text-muted-foreground">暂无节点组，可直接选择下方具体节点或协议。</p>
        ) : (
          <div className="grid gap-2 sm:grid-cols-2">
            {groupsQuery.data.map(group => {
              const checked = groupIDs.includes(group.id)
              return (
                <label
                  key={group.id}
                  className={`flex cursor-pointer items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs transition-colors ${checked ? 'border-primary bg-primary/5' : 'hover:bg-muted/40'}`}
                >
                  <span className="flex items-center gap-2 min-w-0">
                    <Checkbox
                      checked={checked}
                      disabled={mutation.isPending}
                      onCheckedChange={v => toggleGroup(group.id, !!v)}
                    />
                    <span className="truncate font-medium text-foreground">{group.name}</span>
                  </span>
                  <span className="shrink-0 text-muted-foreground tabular-nums">{group.node_ids.length} 台</span>
                </label>
              )
            })}
          </div>
        )}
      </div>

      <div className="space-y-2">
        <Label>指定节点 / 单个协议入口</Label>
        {!nodesQuery.data ? (
          <DataState loading={nodesQuery.isPending} error={nodesQuery.error} retry={() => { void nodesQuery.refetch() }} />
        ) : (
          <NodeEndpointPicker
            nodes={nodesQuery.data}
            groups={groupsQuery.data ?? []}
            selectedGroups={groupIDs}
            selectedEndpoints={endpoints}
            disableGroupDetach={mode === 'remove'}
            onChange={(nextGroups, nextEndpoints) => {
              setFormError('')
              setReqKey(generateIdempotencyKey())
              setGroupIDs(nextGroups)
              setEndpoints(nextEndpoints)
            }}
            disabled={mutation.isPending}
          />
        )}
      </div>

      <div className="field">
        <Label htmlFor="batch-grants-reason">变更原因（可选）</Label>
        <Input
          id="batch-grants-reason"
          maxLength={200}
          placeholder={mode === 'add' ? '例如：新增新加坡节点组授权' : mode === 'remove' ? '例如：下线测试节点权限' : '例如：统一迁移至标准套餐节点'}
          value={reason}
          disabled={mutation.isPending}
          onChange={e => {
            setReason(e.target.value)
            setReqKey(generateIdempotencyKey())
          }}
        />
      </div>

      {formError && <p role="alert" className="field-error">{formError}</p>}

      <div className={`console-modal-footer ${"gap-2"}`}>
        <Button htmlType="button" disabled={mutation.isPending} onClick={onClose}>取消</Button>
        <Button htmlType="submit" type="primary" danger={mode === 'remove'} disabled={mutation.isPending || activeCount === 0}>
          {mutation.isPending ? '正在下发…' : `确认${mode === 'add' ? '追加' : mode === 'remove' ? '移除' : '替换'} (${activeCount} 位)`}
        </Button>
      </div>
    </form>
  )
}

export function BatchGrantsUsersButton({ users, onDone }: { users: User[]; onDone: () => void }) {
  const [open, setOpen] = useState(false)
  const [pending, setPending] = useState(false)
  const overLimit = users.length > 100
  return <>
    <Button size="small" disabled={users.length === 0 || overLimit} title={overLimit ? '单次最多批量调整 100 位用户' : undefined} onClick={() => setOpen(true)}>
      <Network size={14} />批量调整授权
    </Button>
    <Modal open={open} onCancel={() => { if (!pending) setOpen(false) }} footer={null} centered destroyOnHidden width={672} mask={{ closable: false }} keyboard={!pending} closable={!pending ? { 'aria-label': '关闭' } : false}><div className="console-modal-body">
        {open && <BatchGrantsDialogBody users={users} onDone={onDone} onClose={() => setOpen(false)} onPendingChange={setPending} />}
      </div></Modal>
  </>
}
