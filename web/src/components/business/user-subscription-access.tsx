import { useId } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Alert } from 'antd'
import { api } from '@/api/client'
import { DataState } from '@/components/business/common'
import { formatTime } from '@/lib/format'

export function UserSubscriptionAccess({ userId }: { userId: string }) {
  const title = useId()
  const access = useQuery({ queryKey: ['user-sub-access', userId], queryFn: ({ signal }) => api.userSubscriptionAccess(userId, signal) })
  return <section className="panel p-4 sm:p-5" aria-labelledby={title}>
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2 id={title}>订阅拉取与防泄露审计</h2>
      {access.data && <div className="flex flex-wrap gap-2 text-xs">
        <span className="protocol-tag">24 小时独立 IP：{access.data.unique_ips_24h}</span>
        {access.data.blocked_count > 0 && <span className="protocol-tag">已拦截爬虫 {access.data.blocked_count} 次</span>}
      </div>}
    </div>
    {access.data?.leak_warning && <Alert className="mt-3" type="warning" showIcon
      title="需核对订阅是否被分享"
      description={`过去 24 小时记录到 \${access.data.unique_ips_24h} 个不同 IP。若不是本人在不同网络使用，可在“访问与交付”重置链接。`} />}
    {access.isPending || access.error ? (
      <div className="mt-3"><DataState loading={access.isPending} error={access.error} retry={() => access.refetch()} /></div>
    ) : access.data.items.length ? (
      <ul className="divide-y mt-3">{access.data.items.slice(0, 10).map((item, i) => <li className="py-2.5 text-sm" key={i}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <code className="text-xs break-all">{item.ip || '未知 IP'}</code>
            <span className="protocol-tag">{item.format}</span>
            {item.status === 'blocked_bot' && <span className="protocol-tag text-destructive">爬虫拦截</span>}
          </div>
          <time dateTime={item.at} className="text-xs text-muted-foreground">{formatTime(item.at, true)}</time>
        </div>
        <p className="text-xs text-muted-foreground mt-1 break-all">{item.user_agent || '无 User-Agent'}</p>
      </li>)}</ul>
    ) : <p className="text-sm text-muted-foreground mt-3">暂无公开订阅拉取记录。</p>}
  </section>
}
