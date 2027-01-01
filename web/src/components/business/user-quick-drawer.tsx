import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Button as AntButton, Descriptions, Divider, Drawer, Progress, Space, Statistic, Tag } from 'antd'
import { ArrowRight, Copy, Eye, Globe, LoaderCircle } from 'lucide-react'
import { api } from '@/api/client'
import type { Filters, User } from '@/api/types'
import { Button } from '@/components/ui/button'
import { QuickSubscriptionButton } from '@/components/business/subscription-delivery'
import { StatusBadge } from '@/components/business/status'
import { DisableUserButton, EnableUserButton } from '@/components/business/user-actions'
import { UserGrantsButton } from '@/components/business/user-grants'
import { EditUserButton, ResetUserQuotaButton, UserGroupNames } from '@/components/business/user-management'
import { UserQuickExtendBar } from '@/components/business/user-quick-extend'
import { copyText, formatBytes, formatTime, generateIdempotencyKey } from '@/lib/format'
import { toast } from '@/lib/toast'
import { useIsMobile } from '@/hooks/use-mobile'

export function UserQuickDrawerButton({ user, search, stale }: { user: User; search: Filters; stale: boolean }) {
  const [open, setOpen] = useState(false)
  const isMobile = useIsMobile()
  const hasQuota = user.quota_limit_bytes !== '0'
  const usageKnown = user.quota_state !== 'unknown'
  const quotaPct = Math.max(0, Math.min(user.quota_used_percent, 100))
  const copyPortal = useMutation({
    mutationFn: () => api.subscriptionLink(user.id, generateIdempotencyKey()),
    onSuccess: async res => {
      const target = res.portal_url || res.adaptive_url || res.url
      const ok = await copyText(target)
      if (ok) toast.success(res.portal_url ? '已复制用户自助门户链接' : '已复制订阅链接')
      else toast.error('无法写入剪贴板，请点「订阅」手动复制')
    },
    onError: err => toast.error(err.message),
  })

  return <>
    <AntButton size="small" icon={<Eye size={13} />} aria-label={`快速预览用户：${user.display_name}`} onClick={() => setOpen(true)}>
      预览
    </AntButton>
    <Drawer
      open={open}
      onClose={() => setOpen(false)}
      size={isMobile ? '100%' : 540}
      destroyOnHidden
      title={<div className="flex flex-wrap items-center gap-2 pr-4">
        <span className="truncate font-semibold">{user.display_name}</span>
        <StatusBadge status={user.status} />
        {user.archived && <Tag className="!m-0">已归档</Tag>}
      </div>}
      extra={<Link to="/users/$userId" params={{ userId: user.id }} search={search} onClick={() => setOpen(false)} className="inline-flex items-center gap-1 text-sm font-medium text-primary hover:underline">
        完整详情 <ArrowRight size={13} />
      </Link>}
    >
      <div className="space-y-5">
        <div className="grid grid-cols-2 gap-3">
          <div className="rounded-lg border bg-muted/20 p-3.5">
            <Statistic
              title="已用流量"
              value={usageKnown ? formatBytes(user.quota_used_bytes) : '用量未知'}
              styles={{ content: { fontSize: 18, fontWeight: 650 } }}
            />
            <div className="mt-1 text-xs text-muted-foreground tabular-nums">
              {hasQuota ? `上限 ${formatBytes(user.quota_limit_bytes)}` : '不限流量'}
              {(user.quota_reset_day ?? 0) > 0 && ` · 每月 ${user.quota_reset_day} 日重置`}
            </div>
            {usageKnown && hasQuota && (
              <Progress
                className="mt-2"
                percent={quotaPct}
                size="small"
                status={user.quota_state === 'exceeded' ? 'exception' : 'normal'}
                showInfo={false}
              />
            )}
          </div>
          <div className="rounded-lg border bg-muted/20 p-3.5">
            <Statistic
              title="可用节点"
              value={user.node_count}
              suffix="个"
              styles={{ content: { fontSize: 18, fontWeight: 650 } }}
            />
            <div className="mt-1 truncate text-xs text-muted-foreground">
              {user.expires_at ? `到期 ${formatTime(user.expires_at)}` : '永久有效'}
            </div>
            <div className="mt-1.5">
              <StatusBadge status={user.subscription_state} />
            </div>
          </div>
        </div>

        {!stale && (
          <div className="rounded-lg border bg-muted/15 p-3">
            <div className="mb-2 text-xs font-medium text-muted-foreground">快捷操作</div>
            <div className="flex flex-wrap items-center gap-2">
              <QuickSubscriptionButton user={user} search={search} />
              {user.status === 'active' && user.subscription_state === 'published' && (
                <Button size="sm" variant="outline" disabled={copyPortal.isPending} onClick={() => copyPortal.mutate()}>
                  {copyPortal.isPending ? <LoaderCircle size={14} className="animate-spin" /> : <Globe size={14} />}
                  复制门户链接
                </Button>
              )}
              {!user.archived && user.status !== 'disabled' && <UserGrantsButton user={user} label="编辑节点与协议" size="sm" />}
              {!user.archived && <EditUserButton user={user} compact />}
              {usageKnown && !user.archived && <ResetUserQuotaButton user={user} />}
              {!user.archived && (user.status === 'disabled' ? <EnableUserButton user={user} size="sm" /> : <DisableUserButton user={user} size="sm" />)}
            </div>
            <UserQuickExtendBar user={user} />
          </div>
        )}

        <Divider className="!my-2" />

        <Descriptions column={1} size="small" bordered>
          <Descriptions.Item label="用户 ID">
            <Space size={6}>
              <code className="break-all text-xs">{user.id}</code>
              <AntButton size="small" type="text" icon={<Copy size={12} />} aria-label="复制用户 ID" onClick={() => {
                void copyText(user.id).then(ok => { if (ok) toast.success('已复制用户 ID') })
              }} />
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label="授权节点组"><UserGroupNames user={user} /></Descriptions.Item>
          <Descriptions.Item label="有效期至">{user.expires_at ? formatTime(user.expires_at, true) : '永久有效'}</Descriptions.Item>
          <Descriptions.Item label="自动重置">{(user.quota_reset_day ?? 0) > 0 ? <Tag color="blue" className="!m-0">每月 {user.quota_reset_day} 日（UTC+8）</Tag> : '未开启'}</Descriptions.Item>
          <Descriptions.Item label="上传 / 下载">
            {usageKnown ? <span className="tabular-nums">↑ {formatBytes(user.quota_upload_bytes)} · ↓ {formatBytes(user.quota_download_bytes)}</span> : '暂不可用'}
          </Descriptions.Item>
          <Descriptions.Item label="配置版本">v{user.revision}</Descriptions.Item>
          <Descriptions.Item label="创建时间">{formatTime(user.created_at, true)}</Descriptions.Item>
          <Descriptions.Item label="备注">{user.note || <span className="text-muted-foreground">无</span>}</Descriptions.Item>
        </Descriptions>

        {(user.active_endpoints?.length ?? 0) > 0 && (() => {
          const byNode = new Map<string, { node_id: string; node_name: string; items: NonNullable<User['active_endpoints']> }>()
          for (const ep of user.active_endpoints ?? []) {
            const entry = byNode.get(ep.node_id) ?? { node_id: ep.node_id, node_name: ep.node_name, items: [] }
            entry.items.push(ep)
            byNode.set(ep.node_id, entry)
          }
          return (
            <div>
              <div className="mb-2 text-xs font-medium text-muted-foreground">
                已授权节点与协议（{byNode.size} 台节点 · {user.active_endpoints!.length} 个入口）
              </div>
              <div className="space-y-2">
                {[...byNode.values()].map(group => (
                  <div key={group.node_id} className="rounded-lg border p-2.5">
                    <div className="flex items-center justify-between gap-2 text-xs font-medium">
                      <Link to="/nodes/$nodeId" params={{ nodeId: group.node_id }} search={{ node_view: 'config' }} onClick={() => setOpen(false)} className="text-primary hover:underline">
                        {group.node_name}
                      </Link>
                      <code className="text-[11px] font-normal text-muted-foreground">{group.node_id}</code>
                    </div>
                    <div className="mt-1.5 flex flex-wrap gap-1.5">
                      {group.items.map(ep => (
                        <Tag key={ep.inbound_id} color={ep.verified ? 'geekblue' : 'processing'} className="!m-0 !text-[11px]">
                          {ep.protocol.toUpperCase()} · {ep.tag}{ep.port > 0 ? `:${ep.port}` : ''}
                        </Tag>
                      ))}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )
        })()}
      </div>
    </Drawer>
  </>
}
