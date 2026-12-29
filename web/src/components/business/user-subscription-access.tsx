import { IPHint } from '@/components/business/ip-location'
import { useId } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Alert, Tag } from 'antd'
import { api } from '@/api/client'
import { DataState } from '@/components/business/common'
import { formatTime } from '@/lib/format'

export function UserSubscriptionAccess({ userId }: { userId: string }) {
  const title = useId()
  const access = useQuery({ queryKey: ['user-sub-access', userId], queryFn: ({ signal }) => api.userSubscriptionAccess(userId, signal) })
  const data = access.data
  const reasons = data?.anomaly_reasons ?? []
  return <section className="panel p-4 sm:p-5" aria-labelledby={title}>
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2 id={title}>订阅拉取与防泄露审计</h2>
      {data && <div className="flex flex-wrap gap-1.5 text-xs">
        <Tag className="!m-0 tabular-nums">24h 独立 IP：{data.unique_ips_24h}</Tag>
        {(data.unique_locations_24h ?? 0) > 0 && (
          <Tag color={(data.unique_locations_24h ?? 0) >= 3 ? 'warning' : 'blue'} className="!m-0 tabular-nums">
            24h 归属地：{data.unique_locations_24h} 处
          </Tag>
        )}
        {data.blocked_count > 0 && <Tag color="error" className="!m-0 tabular-nums">已拦截爬虫 {data.blocked_count} 次</Tag>}
      </div>}
    </div>
    {data?.leak_warning && <Alert className="mt-3" type="warning" showIcon
      title="需核对订阅是否被分享或泄露"
      description={<div className="space-y-1 text-xs">
        <p>过去 24 小时记录到 {data.unique_ips_24h} 个不同 IP{(data.unique_locations_24h ?? 0) > 1 ? `（涉及 ${data.unique_locations_24h} 个不同地区）` : ''}。请先核实是否为本人切换网络。若配置已经外泄，请轮换节点凭据并同时更换链接。</p>
        {reasons.length > 0 && (
          <ul className="list-disc pl-4 text-muted-foreground">
            {reasons.map(reason => <li key={reason}>{reason}</li>)}
          </ul>
        )}
      </div>} />}
    {access.isPending || access.error || !data ? (
      <div className="mt-3"><DataState loading={access.isPending} error={access.error} retry={() => access.refetch()} /></div>
    ) : data.items.length ? (
      <ul className="divide-y mt-3">{data.items.slice(0, 10).map((item, i) => <li className="py-2.5 text-sm" key={i}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5">
            <code className="text-xs break-all">{item.ip || '未知 IP'}</code>
            {!item.ip_location && <IPHint value={item.ip} />}
            {item.ip_location && <Tag color="geekblue" className="!m-0 text-[11px]">{item.ip_location}</Tag>}
            {item.client_name && <Tag color="cyan" className="!m-0 text-[11px]">{item.client_name}</Tag>}
            <Tag className="!m-0 text-[11px]">{item.format}</Tag>
            {item.status === 'blocked_bot' && <Tag color="error" className="!m-0 text-[11px]">爬虫拦截</Tag>}
          </div>
          <time dateTime={item.at} className="text-xs text-muted-foreground">{formatTime(item.at, true)}</time>
        </div>
        <p className="text-xs text-muted-foreground mt-1 break-all">{item.user_agent || '无 User-Agent'}</p>
      </li>)}</ul>
    ) : <p className="text-sm text-muted-foreground mt-3">暂无公开订阅拉取记录。</p>}
  </section>
}
