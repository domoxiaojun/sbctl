import { useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Button as AntButton, Empty, Popconfirm, Popover, Space, Tag } from 'antd'
import { ArrowUpRight, Check, Copy, QrCode, Server, X } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { api } from '@/api/client'
import type { Schema, User } from '@/api/types'
import { EnableUserButton } from '@/components/business/user-actions'
import { UserGrantsButton } from '@/components/business/user-grants'
import { useCopyFeedback } from '@/hooks/use-copy-feedback'
import { grantableNodeEndpoints, unmanagedProxyInboundsCount, useAllNodesForGrants } from '@/lib/grants'
import { toast } from '@/lib/toast'

function NodeSharePopover({ user, nodeId, nodeName, protocols }: {
  user: User
  nodeId: string
  nodeName: string
  protocols: string[]
}) {
  const [open, setOpen] = useState(false)
  const { copiedKey: copiedUri, copy } = useCopyFeedback()
  const [activeUri, setActiveUri] = useState<string | null>(null)
  const fetchLinks = useMutation({
    gcTime: 0,
    mutationFn: () => api.subscriptionLink(user.id, crypto.randomUUID()),
  })

  if (user.archived || user.status !== 'active' || user.subscription_state !== 'published') return null

  const allNodes: Schema['SubscriptionNodeURI'][] = fetchLinks.data?.nodes ?? []
  const matched = allNodes.filter(item => {
    const lower = item.name.toLowerCase()
    const protoMatch = protocols.length === 0 || protocols.includes(item.protocol.toLowerCase())
    return (lower.includes(nodeId.toLowerCase()) || item.name.includes(nodeName)) && protoMatch
  })
  const visibleNodes = matched.length > 0 ? matched : allNodes.filter(item =>
    item.name.toLowerCase().includes(nodeId.toLowerCase()) || item.name.includes(nodeName),
  )

  const handleOpenChange = (next: boolean) => {
    setOpen(next)
    if (next && !fetchLinks.data && !fetchLinks.isPending) {
      fetchLinks.mutate()
    }
    if (!next) {
      setActiveUri(null)
    }
  }

  const content = (
    <div className="w-72 space-y-2.5">
      {fetchLinks.isPending && <p className="py-2 text-xs text-muted-foreground">正在获取单节点分享链接…</p>}
      {fetchLinks.error && <p className="text-xs text-destructive">{fetchLinks.error.message}</p>}
      {fetchLinks.data && visibleNodes.length === 0 && (
        <p className="text-xs text-muted-foreground">当前发布的订阅中暂未匹配到该节点的单条 URI，请等待授权同步完成后重试。</p>
      )}
      {visibleNodes.length > 0 && (
        <ul className="divide-y">
          {visibleNodes.map((item, idx) => {
            const selected = activeUri === item.uri || (activeUri === null && idx === 0)
            return (
              <li key={`${item.name}-${idx}`} className="py-2 first:pt-0 last:pb-0 space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate text-xs font-medium">{item.name}</span>
                      <Tag className="!m-0 text-[10px]">{item.protocol.toUpperCase()}</Tag>
                    </div>
                  </div>
                  <Space size={4}>
                    <AntButton
                      size="small"
                      type={selected ? 'primary' : 'default'}
                      ghost={selected}
                      onClick={() => setActiveUri(item.uri)}
                    >
                      码
                    </AntButton>
                    <AntButton
                      size="small"
                      icon={copiedUri === item.uri ? <Check size={12} /> : <Copy size={12} />}
                      onClick={() => copy(item.uri, `已复制节点分享链接：${item.name}`, item.uri)}
                    >
                      {copiedUri === item.uri ? '已复制' : '复制'}
                    </AntButton>
                  </Space>
                </div>
                {selected && (
                  <div className="flex flex-col items-center gap-1.5 rounded-md border bg-muted/20 p-2">
                    <div className="rounded bg-white p-1.5">
                      <QRCodeSVG value={item.uri} size={136} title={`${item.name} 二维码`} />
                    </div>
                    <code className="w-full truncate text-[10px] text-muted-foreground" title={item.uri}>{item.uri}</code>
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )

  return (
    <Popover
      open={open}
      onOpenChange={handleOpenChange}
      trigger="click"
      placement="bottomRight"
      title={`单节点分享：${nodeName}`}
      content={content}
    >
      <AntButton size="small" icon={<QrCode size={12} />} aria-label={`分享节点 ${nodeName}`}>
        分享 / 扫码
      </AntButton>
    </Popover>
  )
}

export function UserEndpointsPanel({ user, stale }: { user: User; stale: boolean }) {
  const titleId = useId()
  const client = useQueryClient()
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), staleTime: 60_000 })
  const nodesQuery = useAllNodesForGrants(!user.archived)
  const activeEndpoints = user.active_endpoints ?? []

  const quickRemoveEndpoint = useMutation({
    mutationFn: ({ nodeId, inboundId, tag }: { nodeId: string; inboundId: string; tag: string }) =>
      api.updateInboundUsers(nodeId, inboundId, { remove_user_ids: [user.id], reason: `从用户详情移除协议 ${tag}` }, crypto.randomUUID()),
    onSuccess: async (_, vars) => {
      toast.success(`已撤销此用户对协议「${vars.tag}」的访问权限`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['user', user.id] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['node', vars.nodeId] }),
        client.invalidateQueries({ queryKey: ['node-config', vars.nodeId] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
    },
    onError: error => {
      toast.error(error.message)
    },
  })

  const groupedActive = new Map<string, { node_id: string; node_name: string; items: typeof activeEndpoints }>()
  for (const ep of activeEndpoints) {
    const bucket = groupedActive.get(ep.node_id) ?? { node_id: ep.node_id, node_name: ep.node_name, items: [] }
    bucket.items.push(ep)
    groupedActive.set(ep.node_id, bucket)
  }

  const groupNodeIds = new Set(
    (groupsQuery.data ?? [])
      .filter(g => user.group_ids.includes(g.id))
      .flatMap(g => g.node_ids),
  )
  const emptyGroupNodes = (nodesQuery.data ?? []).filter(n =>
    groupNodeIds.has(n.id) &&
    n.enabled !== false &&
    !groupedActive.has(n.id) &&
    grantableNodeEndpoints(n).length === 0,
  )

  const canQuickEdit = !stale && !user.archived && user.status !== 'disabled'

  return (
    <section className="panel p-5 sm:p-6 space-y-5" aria-labelledby={titleId}>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 id={titleId}>已授权节点与协议</h2>
          <p className="mt-1 text-xs text-muted-foreground">
            当前生效 {groupedActive.size} 台节点 · {activeEndpoints.length} 个协议入口（支持单节点分享扫码、一键移除单个协议，或右上角精细勾选增删）。
          </p>
        </div>
        {!stale && !user.archived && (
          user.status === 'disabled'
            ? <EnableUserButton user={user} />
            : <UserGrantsButton user={user} label="编辑节点与协议" variant="default" size="sm" />
        )}
      </div>

      {groupedActive.size > 0 || emptyGroupNodes.length > 0 ? (
        <div className="grid gap-4 md:grid-cols-2">
          {[...groupedActive.values()].map(group => {
            const nodeObj = nodesQuery.data?.find(n => n.id === group.node_id)
            const unmanaged = nodeObj ? unmanagedProxyInboundsCount(nodeObj) : 0
            return (
              <div key={group.node_id} className="rounded-xl border bg-muted/15 p-4 space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Link
                    to="/nodes/$nodeId"
                    params={{ nodeId: group.node_id }}
                    search={{ node_view: 'config' }}
                    className="inline-flex items-center gap-1.5 text-sm font-semibold text-foreground hover:text-primary hover:underline"
                  >
                    <Server size={14} className="text-primary" />
                    <span>{group.node_name}</span>
                    <code className="text-xs font-normal text-muted-foreground">{group.node_id}</code>
                  </Link>
                  <div className="flex items-center gap-1.5">
                    <NodeSharePopover
                      user={user}
                      nodeId={group.node_id}
                      nodeName={group.node_name}
                      protocols={group.items.map(ep => ep.protocol.toLowerCase())}
                    />
                    <Tag className="!m-0">{group.items.length} 个入口</Tag>
                  </div>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {group.items.map(ep => (
                    <span
                      key={ep.inbound_id}
                      className="inline-flex items-center gap-1 rounded-md border bg-background px-2 py-1 text-xs"
                    >
                      <Tag color={ep.verified ? 'blue' : 'processing'} className="!m-0 !border-0 !bg-transparent !px-0">
                        {ep.protocol.toUpperCase()} · {ep.tag}{ep.port > 0 ? `:${ep.port}` : ''}
                        {!ep.verified && ' (同步中)'}
                      </Tag>
                      {canQuickEdit && (
                        <Popconfirm
                          title={`移除「${ep.tag}」访问权限？`}
                          description={`仅撤销「${user.display_name}」在此协议入口的凭据，不影响其他协议。`}
                          okText="确认移除"
                          cancelText="取消"
                          onConfirm={() => quickRemoveEndpoint.mutate({ nodeId: ep.node_id, inboundId: ep.inbound_id, tag: ep.tag })}
                        >
                          <button
                            type="button"
                            disabled={quickRemoveEndpoint.isPending}
                            aria-label={`移除协议 ${ep.tag}`}
                            title={`移除协议 ${ep.tag}`}
                            className="ml-0.5 inline-flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:bg-destructive/15 hover:text-destructive disabled:opacity-40"
                          >
                            <X size={11} />
                          </button>
                        </Popconfirm>
                      )}
                    </span>
                  ))}
                </div>
                {unmanaged > 0 && (
                  <div className="text-[11px] text-muted-foreground">
                    该节点另有 {unmanaged} 个本地协议未加入订阅 ·{' '}
                    <Link to="/nodes/$nodeId" params={{ nodeId: group.node_id }} search={{ node_view: 'config' }} className="text-primary hover:underline">
                      去节点开启 <ArrowUpRight size={11} className="inline" />
                    </Link>
                  </div>
                )}
              </div>
            )
          })}
          {emptyGroupNodes.map(node => {
            const unmanaged = unmanagedProxyInboundsCount(node)
            return (
              <div key={node.id} className="rounded-lg border border-dashed border-warning/60 bg-warning/5 p-3.5 space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-sm font-medium">
                    <Server size={14} className="text-warning" />
                    <span>{node.name}</span>
                    <code className="text-xs text-muted-foreground">{node.id}</code>
                  </span>
                  <Tag color="warning" className="!m-0">暂无已托管协议</Tag>
                </div>
                <p className="text-xs text-muted-foreground">
                  该节点已在授权组内，但当前没有已加入订阅的协议{unmanaged > 0 ? `（检测到 ${unmanaged} 个本地协议尚未开启托管）` : ''}。
                </p>
                <Link
                  to="/nodes/$nodeId"
                  params={{ nodeId: node.id }}
                  search={{ node_view: 'config' }}
                  className="inline-flex items-center gap-1 text-xs font-medium text-primary hover:underline"
                >
                  前往节点开启协议托管 <ArrowUpRight size={12} />
                </Link>
              </div>
            )
          })}
        </div>
      ) : (
        <Empty
          image={Empty.PRESENTED_IMAGE_SIMPLE}
          description={user.status === 'disabled' ? '用户当前已禁用，重新启用后将恢复授权节点与协议。' : '暂未分配可用协议入口，请点击右上角「编辑节点与协议」进行分配。'}
          className="!my-4"
        />
      )}
    </section>
  )
}
