import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Segmented } from 'antd'
import { Network } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema, User } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { DataState } from '@/components/business/common'
import { NodeEndpointPicker } from '@/components/business/user-grants'
import { generateIdempotencyKey } from '@/lib/format'
import { useAllNodesForGrants } from '@/lib/grants'
import { toast } from '@/lib/toast'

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
}: {
  users: User[]
  onDone: () => void
  onClose: () => void
}) {
  const [mode, setMode] = useState<Mode>('add')
  const [groupIDs, setGroupIDs] = useState<string[]>([])
  const [endpoints, setEndpoints] = useState<EndpointGrant[]>([])
  const [reason, setReason] = useState('')
  const [formError, setFormError] = useState('')
  const [reqKey, setReqKey] = useState(() => generateIdempotencyKey())
  const client = useQueryClient()

  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal) })
  const nodesQuery = useAllNodesForGrants(true)

  const disabledCount = users.filter(u => u.status === 'disabled' || u.archived).length
  const activeCount = users.length - disabledCount

  const mutation = useMutation({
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
      onClose()
    },
    onError: err => {
      setReqKey(generateIdempotencyKey())
      setFormError(err.message)
    },
  })

  const toggleGroup = (id: string, checked: boolean) => {
    setFormError('')
    setGroupIDs(prev => checked ? (prev.includes(id) ? prev : [...prev, id]) : prev.filter(x => x !== id))
  }

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault()
    setFormError('')
    if (groupIDs.length === 0 && endpoints.length === 0) {
      setFormError('请至少选择一个节点组或具体节点/协议。')
      return
    }
    mutation.mutate()
  }

  return (
    <form className="space-y-4" onSubmit={handleSubmit}>
      <DialogHeader>
        <DialogTitle>批量调整授权（已选 {users.length} 位用户）</DialogTitle>
        <DialogDescription>
          {disabledCount > 0
            ? `其中 ${activeCount} 位活跃用户将生效，${disabledCount} 位已禁用或已归档用户会自动跳过。`
            : '对选中的多位用户一次性追加、移除或统一替换节点与协议权限。'}
        </DialogDescription>
      </DialogHeader>

      <div className="space-y-1.5">
        <Segmented
          block
          value={mode}
          disabled={mutation.isPending}
          onChange={v => {
            setMode(v as Mode)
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
          onChange={e => setReason(e.target.value)}
        />
      </div>

      {formError && <p role="alert" className="field-error">{formError}</p>}

      <DialogFooter className="gap-2">
        <Button type="button" variant="outline" disabled={mutation.isPending} onClick={onClose}>取消</Button>
        <Button type="submit" variant={mode === 'remove' ? 'destructive' : 'default'} disabled={mutation.isPending || activeCount === 0}>
          {mutation.isPending ? '正在下发…' : `确认${mode === 'add' ? '追加' : mode === 'remove' ? '移除' : '替换'} (${activeCount} 位)`}
        </Button>
      </DialogFooter>
    </form>
  )
}

export function BatchGrantsUsersButton({ users, onDone }: { users: User[]; onDone: () => void }) {
  const [open, setOpen] = useState(false)
  return <>
    <Button size="sm" variant="outline" onClick={() => setOpen(true)}>
      <Network size={14} />批量调整授权
    </Button>
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent className="sm:max-w-2xl max-h-[90vh] overflow-y-auto">
        {open && <BatchGrantsDialogBody users={users} onDone={onDone} onClose={() => setOpen(false)} />}
      </DialogContent>
    </Dialog>
  </>
}
