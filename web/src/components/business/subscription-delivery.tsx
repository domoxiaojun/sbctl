import { useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert } from 'antd'
import { EyeOff, Link2 } from 'lucide-react'
import { api, ApiError, isDemo } from '@/api/client'
import type { Schema, User } from '@/api/types'
import { Button } from '@/components/ui/button'
import { DataState, StaleErrorBanner } from '@/components/business/common'
import { StatusBadge } from '@/components/business/status'
import { SubscriptionLinkCard } from '@/components/business/subscription-link-card'
import { SubscriptionPublications } from '@/components/business/subscription-publications'
import { ResetSubscriptionButton } from '@/components/business/user-management'

function RevealLinks({ userId }: { userId: string }) {
  const [links, setLinks] = useState<Schema['SubscriptionLink'] | null>(null)
  const client = useQueryClient()
  const reveal = useMutation({
    gcTime: 0,
    mutationFn: () => api.subscriptionLink(userId, crypto.randomUUID()),
    onSuccess: result => {
      setLinks(result)
      reveal.reset()
    },
    onError: error => {
      if (error instanceof ApiError && ['NOT_READY', 'LINK_EXPIRED'].includes(error.code)) {
        void client.invalidateQueries({ queryKey: ['user', userId] })
        void client.invalidateQueries({ queryKey: ['subscription', userId] })
      }
    },
  })
  return <div className="space-y-3">
    <div>
      {links ? (
        <Button variant="outline" onClick={() => setLinks(null)}><EyeOff size={15} />隐藏订阅链接</Button>
      ) : (
        <Button disabled={reveal.isPending} onClick={() => reveal.mutate()}><Link2 size={15} />{reveal.isPending ? '正在获取…' : '获取订阅链接'}</Button>
      )}
    </div>
    {reveal.error && <p className="field-error" role="alert">{reveal.error.message}</p>}
    {links && <>
      <div className="grid gap-3 xl:grid-cols-2">
        {links.adaptive_url && <SubscriptionLinkCard format="自适应节点列表（自动识别客户端）" url={links.adaptive_url} />}
        <SubscriptionLinkCard format="Surge Proxy List" url={links.url} />
        {links.mihomo_url && <SubscriptionLinkCard format="Mihomo proxy-provider" url={links.mihomo_url} />}
      </div>
      {(links.proxies_url || links.singbox_url || links.v2ray_url) && <details className="rounded-md border px-3">
        <summary className="cursor-pointer py-2.5 text-sm">更多客户端格式</summary>
        <div className="grid gap-3 pb-3 xl:grid-cols-2">
          {links.proxies_url && <SubscriptionLinkCard format="Sub-Store Proxies" url={links.proxies_url} />}
          {links.singbox_url && <SubscriptionLinkCard format="sing-box Outbounds JSON" url={links.singbox_url} />}
          {links.v2ray_url && <SubscriptionLinkCard format="V2Ray URI List (Base64)" url={links.v2ray_url} />}
        </div>
      </details>}
    </>}
  </div>
}

function deliveryGuidance(state: Schema['Subscription']['state'], user: User): string {
  if (state === 'revoke_pending') return '正在吊销旧订阅，暂不交付。'
  if (state === 'revoked' || user.status === 'disabled') return '该用户的访问已禁用或订阅已吊销。重新启用后需交付新链接。'
  if (state === 'pending' || user.status === 'provisioning') return '节点验证和订阅发布分开完成。请等待发布后交付，节点执行进度请查看操作记录。'
  return '只向此用户交付链接或二维码。内容是纯节点列表，不含分流规则或策略组。'
}

export function SubscriptionDelivery({ user, userStale = false }: { user: User; userStale?: boolean }) {
  const title = useId()
  const [revealSession, setRevealSession] = useState(0)
  const subscription = useQuery({
    queryKey: ['subscription', user.id, user.revision, user.subscription_generation],
    queryFn: ({ signal }) => api.subscription(user.id, signal),
    refetchInterval: q => q.state.data && ['pending', 'revoke_pending'].includes(q.state.data.state) ? 2000 : false,
  })
  const overview = subscription.data
  const canReveal = !userStale && !subscription.error && !user.archived && user.status === 'active' &&
    user.subscription_state === 'published' && overview?.state === 'published'
  return <section className="panel p-4 sm:p-5" aria-labelledby={title}>
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2 id={title}>订阅交付</h2>
      {overview && <StatusBadge status={overview.state} />}
    </div>
    {!overview ? (
      <DataState loading={subscription.isPending} error={subscription.error} retry={() => subscription.refetch()} />
    ) : <div className="mt-4 space-y-3">
      <StaleErrorBanner error={subscription.error} onRetry={() => { void subscription.refetch() }} />
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
        {overview.published_nodes_known === false
          ? <span>已发布节点数待核对</span>
          : <span>已发布 <strong className="tabular-nums">{overview.published_nodes}</strong> 个节点</span>}
        <span className="text-muted-foreground">授权涉及 {overview.total_nodes} 个节点</span>
      </div>
      <p className="text-sm leading-relaxed text-muted-foreground">{deliveryGuidance(overview.state, user)}</p>
      {overview.state === 'published' && overview.published_nodes_known !== undefined &&
        (overview.published_nodes_known === false || overview.published_nodes === 0) &&
        <Alert type="warning" role="status" showIcon title="控制器记录已发布，但公开内容待核对。交付前请查看发布明细。" />}
      {isDemo && <p className="text-xs text-muted-foreground">演示链接不能用于连接代理。</p>}
      {canReveal ? (
        <RevealLinks key={revealSession} userId={user.id} />
      ) : (
        <div><Button disabled><Link2 size={15} />获取订阅链接</Button></div>
      )}
      <SubscriptionPublications userId={user.id} />
      {canReveal && <details className="rounded-md border px-3">
        <summary className="cursor-pointer py-2.5 text-sm">链接维护</summary>
        <div className="space-y-3 pb-3">
          <p className="text-sm text-muted-foreground">链接疑似外泄时可换新链接，旧链接随后不可用。</p>
          <ResetSubscriptionButton user={user} onResetStart={() => setRevealSession(session => session + 1)} />
        </div>
      </details>}
    </div>}
  </section>
}
