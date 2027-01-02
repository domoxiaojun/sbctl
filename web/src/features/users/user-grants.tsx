import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { Button as AntButton, Checkbox as AntCheckbox, Empty, Input as AntInput, Space, Tag } from 'antd'
import { ArrowLeft, ArrowUpRight, ListFilter, LoaderCircle, Search, Server, ShieldCheck } from '@/shared/ui/icons'
import { api, ApiError } from '@/api/client'
import type { Node, Schema, User } from '@/api/types'
import {
  grantableNodeEndpoints,
  normalizeEndpointGrants,
  useAllNodesForGrants,
  type EndpointGrant,
} from '@/shared/lib/grants'
import { submitUserRequest, usePendingRequest } from '@/shared/lib/pending-request'
import { Button } from '@/shared/ui/button'
import { Checkbox } from '@/shared/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/shared/ui/dialog'
import { Input } from '@/shared/ui/input'
import { Label } from '@/shared/ui/label'
import { DataState } from '@/shared/ui/common'

const NodeEndpointCard = memo(function NodeEndpointCard({
  node,
  coveredByGroup,
  hasWildcard,
  checkedIdsKey,
  disabled,
  disableGroupDetach,
  onToggleNode,
  onToggleInbound,
  onNavigateAway,
}: {
  node: Node
  coveredByGroup: boolean
  hasWildcard: boolean
  checkedIdsKey: string
  disabled?: boolean
  disableGroupDetach?: boolean
  onToggleNode: (node: Node, checked: boolean) => void
  onToggleInbound: (node: Node, inboundId: string, checked: boolean) => void
  onNavigateAway?: () => void
}) {
  const grantable = useMemo(() => grantableNodeEndpoints(node), [node])
  const checkedIds = useMemo(() => new Set(checkedIdsKey ? checkedIdsKey.split('\0') : []), [checkedIdsKey])
  const isPaused = node.enabled === false
  const allChecked = grantable.length > 0 && checkedIds.size === grantable.length
  const partialChecked = checkedIds.size > 0 && checkedIds.size < grantable.length
  const lockedByGroup = Boolean(disableGroupDetach && coveredByGroup)

  return (
    <div
      className={`rounded-lg border p-3 transition-colors ${checkedIds.size > 0 ? 'border-primary/50 bg-primary/[0.03]' : 'bg-background'} ${isPaused ? 'opacity-65' : ''}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <AntCheckbox
          checked={allChecked}
          indeterminate={partialChecked}
          disabled={disabled || isPaused || grantable.length === 0 || lockedByGroup}
          onChange={e => onToggleNode(node, e.target.checked)}
        >
          <span className="inline-flex flex-wrap items-center gap-1.5 text-sm font-medium">
            <Server size={13} className="text-muted-foreground" />
            <span>{node.name}</span>
            <code className="text-[11px] font-normal text-muted-foreground">{node.id}</code>
          </span>
        </AntCheckbox>
        <Space size={4} wrap>
          {isPaused && <Tag className="!m-0">已暂停</Tag>}
          {!isPaused && node.status === 'offline' && <Tag color="warning" className="!m-0">离线</Tag>}
          {coveredByGroup && grantable.length > 0 && (
            <Tag color="cyan" className="!m-0">{disableGroupDetach ? '已在待移除节点组中' : '随组授权'}</Tag>
          )}
          {!coveredByGroup && hasWildcard && grantable.length > 0 && <Tag color="blue" className="!m-0">整节点直选</Tag>}
          {!coveredByGroup && !hasWildcard && checkedIds.size > 0 && (
            <Tag color="geekblue" className="!m-0">已选 {checkedIds.size}/{grantable.length}</Tag>
          )}
        </Space>
      </div>

      {grantable.length > 0 ? (
        <div className="mt-2.5 flex flex-wrap gap-2 pl-6">
          {grantable.map(ep => {
            const isChecked = checkedIds.has(ep.inbound_id)
            return (
              <AntCheckbox
                key={ep.inbound_id}
                checked={isChecked}
                disabled={disabled || isPaused || lockedByGroup}
                onChange={e => onToggleInbound(node, ep.inbound_id, e.target.checked)}
              >
                <span className="inline-flex items-center gap-1 text-xs">
                  <Tag color={isChecked ? 'blue' : 'default'} className="!m-0 !px-1.5 !text-[11px]">{ep.protocol.toUpperCase()}</Tag>
                  <span className="font-mono">{ep.tag}</span>
                  {ep.port > 0 && <span className="text-muted-foreground tabular-nums">:{ep.port}</span>}
                </span>
              </AntCheckbox>
            )
          })}
        </div>
      ) : (
        <div className="mt-2 flex flex-wrap items-center justify-between gap-2 pl-6 text-xs text-muted-foreground">
          <span>
            {isPaused
              ? '节点已暂停，恢复启用后方可授权。'
              : '该节点暂无可用代理协议入口。'}
          </span>
          {!isPaused && (
            <Link
              to="/nodes/$nodeId"
              params={{ nodeId: node.id }}
              search={{ node_view: 'config' }}
              onClick={onNavigateAway}
              className="inline-flex items-center gap-0.5 font-medium text-primary hover:underline"
            >
              查看节点协议 <ArrowUpRight size={12} />
            </Link>
          )}
        </div>
      )}
    </div>
  )
})

export function NodeEndpointPicker({
  nodes,
  groups,
  selectedGroups,
  selectedEndpoints,
  disabled,
  disableGroupDetach = false,
  onChange,
  onNavigateAway,
}: {
  nodes: Node[]
  groups: Schema['Group'][]
  selectedGroups: string[]
  selectedEndpoints: EndpointGrant[]
  disabled?: boolean
  disableGroupDetach?: boolean
  onChange: (nextGroups: string[], nextEndpoints: EndpointGrant[]) => void
  onNavigateAway?: () => void
}) {
  const [searchText, setSearchText] = useState('')

  const nodeMap = useMemo(() => new Map(nodes.map(n => [n.id, n])), [nodes])

  const groupCoveredNodes = useMemo(() => {
    const map = new Map<string, string[]>()
    for (const g of groups) {
      if (!selectedGroups.includes(g.id)) continue
      for (const nid of g.node_ids) {
        const list = map.get(nid) ?? []
        list.push(g.id)
        map.set(nid, list)
      }
    }
    return map
  }, [groups, selectedGroups])

  const directByNode = useMemo(() => {
    const map = new Map<string, Set<string>>()
    for (const ep of selectedEndpoints) {
      const set = map.get(ep.node_id) ?? new Set<string>()
      set.add(ep.inbound_id || '*')
      map.set(ep.node_id, set)
    }
    return map
  }, [selectedEndpoints])

  const enabledNodes = useMemo(() => nodes.filter(n => n.enabled !== false), [nodes])
  const filteredNodes = useMemo(() => {
    const q = searchText.trim().toLowerCase()
    if (!q) return nodes
    return nodes.filter(n => {
      const eps = grantableNodeEndpoints(n).map(ep => `${ep.tag} ${ep.protocol} ${ep.port}`).join(' ')
      return `${n.name} ${n.id} ${n.location} ${n.region} ${eps}`.toLowerCase().includes(q)
    })
  }, [nodes, searchText])

  // Keep latest selection state in a ref so memoized NodeEndpointCard callbacks remain
  // referentially stable across sibling node toggles.
  const latestRef = useRef({
    groups,
    nodeMap,
    groupCoveredNodes,
    selectedGroups,
    selectedEndpoints,
    disableGroupDetach,
    onChange,
  })
  useEffect(() => {
    latestRef.current = {
      groups,
      nodeMap,
      groupCoveredNodes,
      selectedGroups,
      selectedEndpoints,
      disableGroupDetach,
      onChange,
    }
  })

  // Expand groups covering a node into explicit per-endpoint direct grants so
  // the administrator can uncheck a single node or a single protocol seamlessly.
  const detachCoveringGroups = useCallback((targetNodeId: string): { nextGroups: string[]; baseDirect: EndpointGrant[] } => {
    const cur = latestRef.current
    const covering = new Set(cur.groupCoveredNodes.get(targetNodeId) ?? [])
    if (covering.size === 0) {
      return { nextGroups: cur.selectedGroups, baseDirect: [...cur.selectedEndpoints] }
    }
    const nextGroups = cur.selectedGroups.filter(gid => !covering.has(gid))
    const stillGroupCovered = new Set(
      cur.groups.filter(g => nextGroups.includes(g.id)).flatMap(g => g.node_ids),
    )
    const expanded: EndpointGrant[] = [...cur.selectedEndpoints]
    for (const g of cur.groups) {
      if (!covering.has(g.id)) continue
      for (const nid of g.node_ids) {
        if (stillGroupCovered.has(nid)) continue
        const node = cur.nodeMap.get(nid)
        if (!node || node.enabled === false) continue
        for (const ep of grantableNodeEndpoints(node)) {
          expanded.push({ node_id: nid, inbound_id: ep.inbound_id })
        }
      }
    }
    return { nextGroups, baseDirect: normalizeEndpointGrants(expanded) }
  }, [])

  const toggleNode = useCallback((node: Node, check: boolean) => {
    const cur = latestRef.current
    const grantable = grantableNodeEndpoints(node)
    if (check) {
      if (grantable.length === 0) return
      const next = normalizeEndpointGrants([
        ...cur.selectedEndpoints.filter(ep => ep.node_id !== node.id),
        { node_id: node.id, inbound_id: '*' },
      ])
      cur.onChange(cur.selectedGroups, next)
      return
    }
    if (cur.disableGroupDetach) {
      const nextDirect = cur.selectedEndpoints.filter(ep => ep.node_id !== node.id)
      cur.onChange(cur.selectedGroups, normalizeEndpointGrants(nextDirect))
      return
    }
    const { nextGroups, baseDirect } = detachCoveringGroups(node.id)
    const nextDirect = baseDirect.filter(ep => ep.node_id !== node.id)
    cur.onChange(nextGroups, normalizeEndpointGrants(nextDirect))
  }, [detachCoveringGroups])

  const toggleInbound = useCallback((node: Node, inboundId: string, check: boolean) => {
    const cur = latestRef.current
    const grantable = grantableNodeEndpoints(node)
    if (check) {
      const next = normalizeEndpointGrants([...cur.selectedEndpoints, { node_id: node.id, inbound_id: inboundId }])
      cur.onChange(cur.selectedGroups, next)
      return
    }
    if (cur.disableGroupDetach) {
      const hadWildcard = cur.selectedEndpoints.some(ep => ep.node_id === node.id && ep.inbound_id === '*')
      const nextDirect = cur.selectedEndpoints.filter(ep => !(ep.node_id === node.id && (ep.inbound_id === inboundId || ep.inbound_id === '*')))
      if (hadWildcard) {
        for (const ep of grantable) {
          if (ep.inbound_id !== inboundId) {
            nextDirect.push({ node_id: node.id, inbound_id: ep.inbound_id })
          }
        }
      }
      cur.onChange(cur.selectedGroups, normalizeEndpointGrants(nextDirect))
      return
    }
    const { nextGroups, baseDirect } = detachCoveringGroups(node.id)
    const hadWildcard = baseDirect.some(ep => ep.node_id === node.id && ep.inbound_id === '*')
    let nextDirect = baseDirect.filter(ep => !(ep.node_id === node.id && (ep.inbound_id === inboundId || ep.inbound_id === '*')))
    if (hadWildcard) {
      for (const ep of grantable) {
        if (ep.inbound_id !== inboundId) {
          nextDirect.push({ node_id: node.id, inbound_id: ep.inbound_id })
        }
      }
    }
    nextDirect = normalizeEndpointGrants(nextDirect)
    cur.onChange(nextGroups, nextDirect)
  }, [detachCoveringGroups])

  const selectAllGrantable = () => {
    const additions: EndpointGrant[] = []
    for (const n of enabledNodes) {
      if (grantableNodeEndpoints(n).length > 0 && !groupCoveredNodes.has(n.id)) {
        additions.push({ node_id: n.id, inbound_id: '*' })
      }
    }
    onChange(selectedGroups, normalizeEndpointGrants([...selectedEndpoints, ...additions]))
  }

  const clearDirect = () => {
    onChange(selectedGroups, [])
  }

  const totalGrantableNodes = useMemo(
    () => enabledNodes.filter(n => grantableNodeEndpoints(n).length > 0).length,
    [enabledNodes],
  )

  return (
    <div className="space-y-3" aria-label="按节点与协议直选">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="text-sm font-medium">按节点与协议精细勾选</div>
        <Space size={4} wrap>
          <AntButton size="small" type="link" disabled={disabled || totalGrantableNodes === 0} onClick={selectAllGrantable}>
            全选可用节点
          </AntButton>
          {selectedEndpoints.length > 0 && (
            <AntButton size="small" type="link" disabled={disabled} onClick={clearDirect}>
              清空直选
            </AntButton>
          )}
        </Space>
      </div>
      <AntInput
        size="small"
        allowClear
        prefix={<Search size={13} className="text-muted-foreground" />}
        placeholder="搜索节点名称、地区或协议…"
        value={searchText}
        disabled={disabled}
        onChange={e => setSearchText(e.target.value)}
      />
      {filteredNodes.length === 0 ? (
        <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无匹配节点" className="!my-4" />
      ) : (
        <div className="max-h-72 space-y-2.5 overflow-y-auto pr-1">
          {filteredNodes.map(node => {
            const grantable = grantableNodeEndpoints(node)
            const isPaused = node.enabled === false
            const coveredByGroup = !isPaused && groupCoveredNodes.has(node.id)
            const directSet = directByNode.get(node.id)
            const hasWildcard = Boolean(directSet?.has('*'))
            const checkedList: string[] = []
            if (!isPaused) {
              for (const ep of grantable) {
                if (coveredByGroup || hasWildcard || directSet?.has(ep.inbound_id)) {
                  checkedList.push(ep.inbound_id)
                }
              }
            }
            return (
              <NodeEndpointCard
                key={node.id}
                node={node}
                coveredByGroup={coveredByGroup}
                hasWildcard={hasWildcard}
                checkedIdsKey={checkedList.join('\0')}
                disabled={disabled}
                disableGroupDetach={disableGroupDetach}
                onToggleNode={toggleNode}
                onToggleInbound={toggleInbound}
                onNavigateAway={onNavigateAway}
              />
            )
          })}
        </div>
      )}
    </div>
  )
}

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
