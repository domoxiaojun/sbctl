import { NodeEndpointPicker } from './node-endpoint-picker'
import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Tag } from 'antd'
import { ArrowLeft, ListFilter, LoaderCircle, ShieldCheck } from 'lucide-react'
import { api, ApiError, isDemo } from '@/api/client'
import type { Schema, User } from '@/api/types'
import {
  normalizeEndpointGrants,
  useAllNodesForGrants,
  type EndpointGrant,
} from '@/lib/grants'
import { submitUserRequest, usePendingRequest } from '@/lib/pending-request'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { DataState } from './common'

export function UserGrantsButton({
  user,
  label = '调整授权',
  variant = 'outline',
  size = 'default',
}: {
  user: User
  label?: string
  variant?: 'default' | 'outline'
  size?: 'default' | 'sm'
}) {
  const [open, setOpen] = useState(false)
  const [selectedGroups, setSelectedGroups] = useState<string[]>([])
  const [selectedEndpoints, setSelectedEndpoints] = useState<EndpointGrant[]>([])
  const [reason, setReason] = useState('')
  const client = useQueryClient(), navigate = useNavigate(), pending = usePendingRequest()
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open })
  const nodesQuery = useAllNodesForGrants(open)

  const preview = useMutation({
    mutationFn: () => api.previewGrants(user.id, {
      revision: user.revision,
      group_ids: selectedGroups,
      ...(selectedEndpoints.length > 0 ? { endpoints: selectedEndpoints } : {}),
    }),
    onError: error => {
      if (error instanceof ApiError && error.code === 'STALE_REVISION') void client.invalidateQueries({ queryKey: ['user', user.id] })
    },
  })

  const save = useMutation({
    mutationFn: () => {
      const impact = preview.data!
      return submitUserRequest(
        'update_grants',
        key => api.updateGrants(user.id, {
          revision: impact.revision,
          group_ids: impact.group_ids,
          ...(impact.endpoints && impact.endpoints.length > 0 ? { endpoints: impact.endpoints } : {}),
          preview_hash: impact.preview_hash,
          reason: reason.trim() || '调整可用节点与协议',
        }, key),
        user.id,
      )
    },
    onSuccess: async result => {
      setOpen(false)
      await Promise.all(['users', 'user', 'subscription', 'overview', 'operations', 'nodes', 'node', 'node-config'].map(key => client.invalidateQueries({ queryKey: [key] })))
      await navigate({ to: '/operations/$operationId', params: { operationId: result.operation_id } })
    },
    onError: error => {
      if (error instanceof ApiError && ['STALE_REVISION', 'GRANT_PREVIEW_CHANGED', 'NODE_BUSY', 'USER_DISABLED'].includes(error.code)) {
        preview.reset()
        void client.invalidateQueries({ queryKey: ['user', user.id] })
        void client.invalidateQueries({ queryKey: ['groups'] })
        void client.invalidateQueries({ queryKey: ['nodes'] })
      }
    },
  })

  const busy = preview.isPending || save.isPending
  const hasSelection = selectedGroups.length > 0 || selectedEndpoints.length > 0

  const renderEndpointTags = (items?: Schema['GrantEndpointSummary'][], color?: string) => {
    if (!items?.length) return null
    return (
      <div className="mt-2 flex flex-wrap gap-1.5">
        {items.map(ep => (
          <Tag key={`${ep.node_id}/${ep.inbound_id}`} color={color} className="!m-0 !text-[11px]">
            {ep.node_name} · {ep.protocol.toUpperCase()} ({ep.tag})
          </Tag>
        ))}
      </div>
    )
  }

  return <>
    <Button
      variant={variant}
      size={size}
      disabled={user.status === 'disabled'}
      onClick={() => {
        setSelectedGroups(user.group_ids)
        setSelectedEndpoints(normalizeEndpointGrants(user.direct_grants ?? []))
        setReason('')
        preview.reset()
        save.reset()
        setOpen(true)
      }}
    >
      <ListFilter size={15} />{label}
    </Button>
    <Dialog open={open} onOpenChange={value => { if (!busy) setOpen(value) }}>
      <DialogContent className="sm:max-w-2xl max-h-[90vh] overflow-y-auto" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>调整「{user.display_name}」的节点与协议授权</DialogTitle>
          <DialogDescription>
            {preview.data
              ? '第 2 步 · 确认节点与协议变更'
              : '第 1 步 · 可直接勾选单个节点/协议，也可按节点组快捷授权（两者取并集，账号与历史流量保留）。'}
            {isDemo && '（演示数据）'}
          </DialogDescription>
        </DialogHeader>
        {!preview.data ? (
          <div className="space-y-5">
            <fieldset disabled={busy}>
              <legend className="mb-2.5 text-sm font-medium">按节点组快捷授权</legend>
              {groups.isPending || groups.error ? (
                <DataState loading={groups.isPending} error={groups.error} retry={() => groups.refetch()} />
              ) : groups.data.length > 0 ? (
                <div className="group-options">
                  {groups.data.map(group => (
                    <label key={group.id} htmlFor={`edit-grant-${group.id}`}>
                      <Checkbox
                        id={`edit-grant-${group.id}`}
                        checked={selectedGroups.includes(group.id)}
                        onCheckedChange={checked => {
                          setSelectedGroups(previous => checked ? [...previous, group.id] : previous.filter(id => id !== group.id))
                          save.reset()
                        }}
                      />
                      <span>{group.name}<small>{group.node_ids.length} 个节点</small></span>
                    </label>
                  ))}
                </div>
              ) : (
                <p className="text-xs text-muted-foreground">暂无节点组，可直接在下方勾选节点与协议。</p>
              )}
            </fieldset>

            {nodesQuery.data && nodesQuery.data.length > 0 && (
              <div className="border-t pt-4">
                <NodeEndpointPicker
                  nodes={nodesQuery.data}
                  groups={groups.data ?? []}
                  selectedGroups={selectedGroups}
                  selectedEndpoints={selectedEndpoints}
                  disabled={busy}
                  onChange={(nextGroups, nextEndpoints) => {
                    setSelectedGroups(nextGroups)
                    setSelectedEndpoints(nextEndpoints)
                    save.reset()
                  }}
                  onNavigateAway={() => setOpen(false)}
                />
              </div>
            )}
            {nodesQuery.isPending && (
              <p className="text-xs text-muted-foreground">正在加载节点与协议清单…</p>
            )}
            {nodesQuery.error && !nodesQuery.data && (
              <p role="status" className="text-xs text-muted-foreground">
                节点明细暂未加载，仍可按上方节点组调整授权。
              </p>
            )}

            <p className="text-xs text-muted-foreground">至少保留一个含可用协议的节点或分组；如需停止全部访问，请使用“禁用用户”。</p>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="space-y-3" aria-label="授权影响预览">
              {([
                ['added', '新增授权', 'added_endpoints', 'blue'],
                ['retained', '保留授权', 'retained_endpoints', 'default'],
                ['removed', '撤销授权', 'removed_endpoints', 'red'],
              ] as const).map(([key, heading, epKey, color]) => (
                <section key={key} className="rounded-lg border p-4">
                  <h3 className="flex justify-between gap-3 font-medium">
                    <span>{heading}</span>
                    <span className="numeric">{preview.data[key].length} 个节点</span>
                  </h3>
                  <p className="mt-1.5 break-words text-sm text-muted-foreground">
                    {preview.data[key].map(node => node.name).join('、') || '无'}
                  </p>
                  {renderEndpointTags(preview.data[epKey], color)}
                </section>
              ))}
            </div>
            <p className="text-sm text-muted-foreground leading-relaxed">保留入口沿用原密码，订阅链接保持不变（失联节点恢复后继续撤销）。</p>
            {!preview.data.changed && <p role="status" className="notice">授权范围没有变化，可以返回重新选择。</p>}
            <div className="field">
              <Label htmlFor="grant-reason">调整原因 <span className="text-muted-foreground font-normal">可选</span></Label>
              <Input
                id="grant-reason"
                placeholder="默认：调整可用节点与协议"
                value={reason}
                onChange={e => setReason(e.target.value)}
                maxLength={160}
                disabled={save.isPending}
              />
            </div>
          </div>
        )}
        {(preview.error || save.error) && <p role="alert" className="field-error">{(save.error || preview.error)?.message}</p>}
        {pending && !save.isPending && <p role="status" className="text-sm text-muted-foreground">上次提交的结果尚未确认，请关闭弹窗后点击页面上的“找回操作”。</p>}
        <DialogFooter>
          <Button
            variant="outline"
            disabled={busy}
            onClick={() => {
              if (preview.data) { preview.reset(); save.reset() } else setOpen(false)
            }}
          >
            {preview.data && <ArrowLeft size={15} />}
            {preview.data ? '返回选择' : '取消'}
          </Button>
          {preview.data ? (
            <Button disabled={save.isPending || !!pending || !preview.data.changed} onClick={() => save.mutate()}>
              {save.isPending ? <LoaderCircle className="animate-spin" /> : <ShieldCheck />}
              确认调整授权
            </Button>
          ) : (
            <Button
              disabled={busy || !!pending || !hasSelection || (groups.isPending && !nodesQuery.data) || (!!groups.error && !nodesQuery.data)}
              onClick={() => { save.reset(); preview.mutate() }}
            >
              {preview.isPending && <LoaderCircle className="animate-spin" />}
              预览授权影响
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </>
}
