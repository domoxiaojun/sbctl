import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Button as AntButton, Descriptions, Divider, Drawer, Progress, Space, Statistic, Tag } from 'antd'
import { ArrowRight, Copy, Eye } from 'lucide-react'
import type { Filters, User } from '@/api/types'
import { QuickSubscriptionButton } from '@/components/business/subscription-delivery'
import { StatusBadge } from '@/components/business/status'
import { EditUserButton, ResetUserQuotaButton, UserGroupNames } from '@/components/business/user-management'
import { copyText, formatBytes, formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

export function UserQuickDrawerButton({ user, search, stale }: { user: User; search: Filters; stale: boolean }) {
  const [open, setOpen] = useState(false)
  const hasQuota = user.quota_limit_bytes !== '0'
  const usageKnown = user.quota_state !== 'unknown'
  const quotaPct = Math.max(0, Math.min(user.quota_used_percent, 100))

  return <>
    <AntButton size="small" icon={<Eye size={13} />} aria-label={`快速预览用户：${user.display_name}`} onClick={() => setOpen(true)}>
      预览
    </AntButton>
    <Drawer
      open={open}
      onClose={() => setOpen(false)}
      width={540}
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
            <Space wrap size={[8, 8]}>
              <QuickSubscriptionButton user={user} search={search} />
              {!user.archived && <EditUserButton user={user} compact />}
              {usageKnown && !user.archived && <ResetUserQuotaButton user={user} />}
            </Space>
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
      </div>
    </Drawer>
  </>
}
