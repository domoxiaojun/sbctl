import { useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Alert, Button as AntButton, Collapse, Popover, Space, Tag } from 'antd'
import { ArrowRight, Check, Copy, ExternalLink, EyeOff, FileCode2, Globe, Link2, LoaderCircle, QrCode } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { api, ApiError } from '@/api/client'
import type { Filters, Schema, User } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DataState, StaleErrorBanner } from '@/components/business/common'
import { StatusBadge } from '@/components/business/status'
import { SubscriptionLinkCard } from '@/components/business/subscription-link-card'
import { SubscriptionPreviewModal } from '@/components/business/subscription-preview-modal'
import { SubscriptionPublications } from '@/components/business/subscription-publications'
import { ResetSubscriptionButton } from '@/components/business/user-management'
import { useCopyFeedback } from '@/hooks/use-copy-feedback'
import { generateIdempotencyKey } from '@/lib/format'

function encodeBase64UrlUtf8(value: string): string {
  const bytes = new TextEncoder().encode(value)
  let bin = ''
  bytes.forEach(b => { bin += String.fromCharCode(b) })
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '')
}

function SingleNodeRow({ node }: { node: Schema['SubscriptionNodeURI'] }) {
  const { copied, copy } = useCopyFeedback()
  return <li className="flex flex-wrap items-center justify-between gap-2 py-2 first:pt-0 last:pb-0">
    <div className="min-w-0 flex-1">
      <div className="flex flex-wrap items-center gap-1.5">
        <strong className="truncate text-sm font-medium">{node.name}</strong>
        <Tag className="!m-0">{node.protocol.toUpperCase()}</Tag>
      </div>
      <code className="mt-0.5 block truncate text-[11px] text-muted-foreground" title={node.uri}>{node.uri}</code>
    </div>
    <Space size={6} className="shrink-0">
      <AntButton size="small" icon={copied ? <Check size={13} /> : <Copy size={13} />} onClick={() => copy(node.uri, `已复制节点链接：${node.name}`)}>{copied ? '已复制' : '复制'}</AntButton>
      <Popover trigger="click" placement="left" title={node.name} content={
        <div className="flex flex-col items-center gap-2 p-1">
          <div className="rounded bg-white p-2"><QRCodeSVG value={node.uri} size={156} title={`${node.name} 节点二维码`} /></div>
          <span className="max-w-44 truncate text-[11px] text-muted-foreground">扫码导入单个节点</span>
        </div>
      }>
        <AntButton size="small" icon={<QrCode size={13} />} aria-label={`节点二维码：${node.name}`}>扫码</AntButton>
      </Popover>
    </Space>
  </li>
}

function UserPortalStrip({ portalUrl }: { portalUrl?: string | null }) {
  const { copied, copy } = useCopyFeedback()
  if (!portalUrl) return null
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/25 bg-primary/5 px-3.5 py-2.5">
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
          <Globe size={13} className="shrink-0 text-primary" />
          <span>用户自助状态与订阅门户（只读）</span>
        </div>
        <p className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground" title={portalUrl}>{portalUrl}</p>
      </div>
      <Space size={6} className="shrink-0">
        <AntButton size="small" type="primary" icon={copied ? <Check size={12} /> : <Copy size={12} />} onClick={() => copy(portalUrl, '已复制用户自助门户链接')}>
          {copied ? '已复制' : '复制门户链接'}
        </AntButton>
        <AntButton size="small" href={portalUrl} target="_blank" rel="noopener noreferrer" icon={<ExternalLink size={12} />}>
          打开
        </AntButton>
      </Space>
    </div>
  )
}

export function SubscriptionExtras({ links, userName, compact = false }: {
  links: Schema['SubscriptionLink']
  userName: string
  compact?: boolean
}) {
  const clashTarget = links.clash_url || links.adaptive_url || links.mihomo_url || links.url
  const singboxTarget = links.singbox_profile_url || links.adaptive_url || links.singbox_url || links.url
  const surgeTarget = links.surge_profile_url || links.url
  const shadowrocketTarget = links.v2ray_url || links.adaptive_url || links.url
  const importItems = [
    { label: '一键导入 Mihomo / Clash', href: `clash://install-config?url=${encodeURIComponent(clashTarget)}&name=${encodeURIComponent(userName)}` },
    { label: '一键导入 Shadowrocket', href: `shadowrocket://add/sub://${encodeBase64UrlUtf8(shadowrocketTarget)}?remark=${encodeURIComponent(userName)}` },
    { label: '一键导入 sing-box', href: `sing-box://import-remote-profile?url=${encodeURIComponent(singboxTarget)}#${encodeURIComponent(userName)}` },
    { label: '一键导入 Surge', href: `surge:///install-config?url=${encodeURIComponent(surgeTarget)}` },
  ]
  const nodes = links.nodes ?? []
  const collapseItems = [
    ...(nodes.length > 0 ? [{
      key: 'single-nodes',
      label: `单节点分享链接（${nodes.length} 条 · 可单条复制或扫码）`,
      children: <ul className="divide-y">{nodes.map((node, idx) => <SingleNodeRow key={`${node.name}-${idx}`} node={node} />)}</ul>,
    }] : []),
    ...((links.mihomo_url || links.proxies_url || links.singbox_url || links.v2ray_url || links.url) ? [{
      key: 'more-formats',
      label: '纯节点列表与更多格式（Proxy-Provider / Sub-Store / Surge Policy-Path / V2Ray）',
      children: <div className={`grid items-stretch gap-3 ${compact ? 'sm:grid-cols-2' : 'xl:grid-cols-2'}`}>
        {links.mihomo_url && <SubscriptionLinkCard format="Mihomo / Clash 纯节点列表 (mihomo.yaml)" url={links.mihomo_url} />}
        {links.proxies_url && <SubscriptionLinkCard format="Sub-Store Proxies (proxies.yaml)" url={links.proxies_url} />}
        <SubscriptionLinkCard format="Surge Proxy List (surge.conf)" url={links.url} />
        {links.singbox_url && <SubscriptionLinkCard format="sing-box 纯出站片段 (sing-box.json)" url={links.singbox_url} />}
        {links.v2ray_url && <SubscriptionLinkCard format="V2Ray / Shadowrocket URI (Base64)" url={links.v2ray_url} />}
      </div>,
    }] : []),
  ]
  return <div className="space-y-3">
    <div className="rounded-lg border bg-muted/20 px-3.5 py-3">
      <p className="mb-2.5 text-xs font-medium text-muted-foreground">客户端一键导入（本机已安装对应客户端时直接拉起）</p>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
        {importItems.map(item => (
          <AntButton key={item.label} size="small" className="!w-full" href={item.href} icon={<ExternalLink size={12} />}>{item.label}</AntButton>
        ))}
      </div>
    </div>
    {collapseItems.length > 0 && <Collapse size="small" items={collapseItems} />}
  </div>
}

export function QuickSubscriptionButton({ user, search }: { user: User; search: Filters }) {
  const [open, setOpen] = useState(false)
  const [links, setLinks] = useState<Schema['SubscriptionLink'] | null>(null)
  const reveal = useMutation({
    gcTime: 0,
    mutationFn: () => api.subscriptionLink(user.id, generateIdempotencyKey()),
    onSuccess: result => setLinks(result),
  })
  const canReveal = !user.archived && user.status === 'active' && user.subscription_state === 'published'
  if (!canReveal) return null
  const close = () => { setOpen(false); setLinks(null); reveal.reset() }
  return <>
    <Button variant="outline" size="sm" aria-label={'快速获取订阅：' + user.display_name} onClick={() => {
      setLinks(null)
      reveal.reset()
      setOpen(true)
      reveal.mutate()
    }}><Link2 size={14} />订阅</Button>
    <Dialog open={open} onOpenChange={v => { if (!v) close() }}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>「{user.display_name}」的节点列表订阅</DialogTitle>
          <DialogDescription>提供自适应订阅、Clash & Mihomo、Surge、sing-box 与 V2Ray 格式的纯净节点列表，支持复制、一键导入或扫码。</DialogDescription>
        </DialogHeader>
        {reveal.isPending && <p role="status" className="flex items-center gap-2 py-4 text-sm text-muted-foreground"><LoaderCircle size={15} className="animate-spin" />正在获取订阅链接…</p>}
        {reveal.error && <p role="alert" className="field-error">{reveal.error.message}</p>}
        {links && <div className="space-y-3">
          <UserPortalStrip portalUrl={links.portal_url} />
          <div className="grid items-stretch gap-3 sm:grid-cols-2">
            {links.adaptive_url && <SubscriptionLinkCard format="自适应订阅（自动识别客户端）" url={links.adaptive_url} />}
            {(links.clash_url || links.mihomo_url) && <SubscriptionLinkCard format="Clash & Mihomo 完整配置" url={links.clash_url || links.mihomo_url!} />}
            {(links.singbox_profile_url || links.singbox_url) && <SubscriptionLinkCard format="sing-box 完整配置" url={links.singbox_profile_url || links.singbox_url!} />}
            <SubscriptionLinkCard format="Surge 完整配置" url={links.surge_profile_url || links.url} />
          </div>
          <SubscriptionExtras links={links} userName={user.display_name} compact />
        </div>}
        <DialogFooter className="gap-2 sm:justify-between">
          <Link to="/users/$userId" params={{ userId: user.id }} search={{ ...search, user_view: 'access' }} onClick={close} className="inline-flex items-center gap-1 text-sm text-primary hover:underline">前往完整交付页<ArrowRight size={13} /></Link>
          <Button type="button" variant="outline" onClick={close}>关闭</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </>
}

function RevealLinks({ user }: { user: User }) {
  const [links, setLinks] = useState<Schema['SubscriptionLink'] | null>(null)
  const [previewOpen, setPreviewOpen] = useState(false)
  const client = useQueryClient()
  const reveal = useMutation({
    gcTime: 0,
    mutationFn: () => api.subscriptionLink(user.id, generateIdempotencyKey()),
    onSuccess: result => {
      setLinks(result)
      reveal.reset()
    },
    onError: error => {
      if (error instanceof ApiError && ['NOT_READY', 'LINK_EXPIRED'].includes(error.code)) {
        void client.invalidateQueries({ queryKey: ['user', user.id] })
        void client.invalidateQueries({ queryKey: ['subscription', user.id] })
      }
    },
  })
  return <div className="space-y-3">
    <div className="flex flex-wrap items-center gap-2">
      {links ? (
        <Button variant="outline" onClick={() => setLinks(null)}><EyeOff size={15} />隐藏订阅链接</Button>
      ) : (
        <Button disabled={reveal.isPending} onClick={() => reveal.mutate()}><Link2 size={15} />{reveal.isPending ? '正在获取…' : '获取订阅链接'}</Button>
      )}
      <Button variant="outline" onClick={() => setPreviewOpen(true)}><FileCode2 size={15} />在线预览与筛选子订阅</Button>
      <ResetSubscriptionButton user={user} onResetStart={() => { setLinks(null); reveal.reset() }} />
    </div>
    {reveal.error && <p className="field-error" role="alert">{reveal.error.message}</p>}
    {links && <>
      <UserPortalStrip portalUrl={links.portal_url} />
      <div className="grid items-stretch gap-3 xl:grid-cols-2">
        {links.adaptive_url && <SubscriptionLinkCard format="自适应订阅（自动识别客户端）" url={links.adaptive_url} />}
        {(links.clash_url || links.mihomo_url) && <SubscriptionLinkCard format="Clash & Mihomo 完整配置" url={links.clash_url || links.mihomo_url!} />}
        {(links.singbox_profile_url || links.singbox_url) && <SubscriptionLinkCard format="sing-box 完整配置" url={links.singbox_profile_url || links.singbox_url!} />}
        <SubscriptionLinkCard format="Surge 完整配置" url={links.surge_profile_url || links.url} />
      </div>
      <SubscriptionExtras links={links} userName={user.display_name} />
    </>}
    <SubscriptionPreviewModal open={previewOpen} onClose={() => setPreviewOpen(false)} user={user} links={links} />
  </div>
}

function deliveryGuidance(state: Schema['Subscription']['state'], user: User): string {
  if (state === 'revoke_pending') return '正在作废旧订阅，请稍候。'
  if (state === 'revoked' || user.status === 'disabled') return '账号已禁用，订阅已失效。重新启用后会生成新链接。'
  if (state === 'pending' || user.status === 'provisioning') return '正在向节点下发配置并生成订阅，完成后即可复制链接。'
  return '提供自适应订阅、Clash & Mihomo、Surge、sing-box 与 V2Ray 格式的纯净节点列表，支持在线预览与按地区 / 协议筛选。如链接疑似泄露，可随时重置。'
}

export function SubscriptionDelivery({ user, userStale = false }: { user: User; userStale?: boolean }) {
  const title = useId()
  const subscription = useQuery({
    queryKey: ['subscription', user.id, user.revision, user.subscription_generation],
    queryFn: ({ signal }) => api.subscription(user.id, signal),
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === user.id ? prev : undefined),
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
        <span className="text-muted-foreground">共授权 {overview.total_nodes} 个节点</span>
      </div>
      <p className="text-sm leading-relaxed text-muted-foreground">{deliveryGuidance(overview.state, user)}</p>
      {overview.state === 'published' && overview.published_nodes_known !== undefined &&
        (overview.published_nodes_known === false || overview.published_nodes === 0) &&
        <Alert type="warning" role="status" showIcon title="订阅状态为已发布，但暂无可用节点，请查看下方发布明细。" />}
      {canReveal ? (
        <RevealLinks user={user} />
      ) : (
        <div><Button disabled><Link2 size={15} />获取订阅链接</Button></div>
      )}
      <SubscriptionPublications userId={user.id} />
    </div>}
  </section>
}
