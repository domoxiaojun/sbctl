import { IPHint } from '@/components/business/ip-location'
import { useId, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ChevronDown, ChevronLeft, ChevronRight, RefreshCw } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { DataState } from '@/components/business/common'
import { formatTime } from '@/lib/format'

type Entry = Schema['PublicationEntry']
type Binding = Pick<Entry, 'node_id' | 'node_name' | 'inbound_id' | 'tag' | 'protocol'> & { address_family?: Entry['address_family'] }
const entryKey = (entry: Binding) => `${entry.node_id}/${entry.inbound_id || entry.protocol}${entry.address_family ? `/${entry.address_family}` : ''}`
const entryLabel = (entry: Binding) => `${entry.node_name} · ${entry.protocol.toUpperCase()} · ${entry.tag || entry.inbound_id || '旧版入口'}${entry.address_family ? ` · ${entry.address_family.toUpperCase()}` : ''}`
const fields = {
  node_name: '节点名称', tag: '入口标签', protocol: '协议', client_name: '客户端名称', server: '地址', port: '端口',
  sni: 'TLS 域名', alpn: 'ALPN', credential_generation: '密码版本',
} as const
const reasons = { awaiting_removal: '已撤销授权，等待从订阅移除', missing_binding: '找不到对应的节点入口', awaiting_verification: '等待节点验证', awaiting_publication: '已验证，等待发布' }

function VersionDiff({ diff, previous }: { diff: Schema['PublicationDiff']; previous: number }) {
  return <section aria-label="版本差异" className="space-y-2">
    <h4 className="font-medium">与 v{previous} 相比</h4>
    <p>新增 {diff.added.length} · 移除 {diff.removed.length} · 修改 {diff.changed.length}</p>
    {diff.link_reset && <p>订阅链接已更换。</p>}
    <ul className="space-y-2 break-words">
      {diff.added.map(e => <li key={`add-${entryKey(e)}`}>新增 · {entryLabel(e)}</li>)}
      {diff.removed.map(e => <li key={`remove-${entryKey(e)}`}>移除 · {entryLabel(e)}</li>)}
      {diff.changed.map(({ before, after }) => <li key={entryKey(after)}>修改 · {entryLabel(after)}
        <ul className="pl-3 text-muted-foreground">{(Object.keys(fields) as (keyof typeof fields)[]).filter(k => before[k] !== after[k]).map(k =>
          <li key={k}>{fields[k]} {before[k] || '无'} → {after[k] || '无'}</li>)}</ul>
      </li>)}
    </ul>
  </section>
}

export function SubscriptionPublications({ userId }: { userId: string }) {
  const [open, setOpen] = useState(false)
  const [revision, setRevision] = useState<number>()
  const id = useId()
  const result = useQuery({ queryKey: ['subscription', userId, 'publications', revision ?? 'latest'], enabled: open,
    queryFn: ({ signal }) => api.subscriptionPublications(userId, revision, signal),
    refetchInterval: q => open && !revision && q.state.data?.pending.length ? 5000 : false })
  const data = result.data, version = data?.version
  return <div className="mt-5 border-t pt-3">
    <Button variant="ghost" aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}>
      <ChevronDown className={open ? 'rotate-180' : ''} />发布明细与版本差异
    </Button>
    <div id={id}>{open && (!data || result.error ? <DataState loading={result.isPending} error={result.error} retry={() => result.refetch()} /> :
      <div className="mt-3 space-y-4 text-sm">
        <div className="flex flex-wrap items-center justify-between gap-2"><strong>{!data.index_known ? '当前订阅状态待核对' : data.live_revision ? `当前订阅 v${data.live_revision}` : '当前没有可下载的订阅'}</strong>
          <Button size="sm" variant="ghost" onClick={() => result.refetch()} disabled={result.isFetching}><RefreshCw />刷新明细</Button></div>
        {data.pending.length > 0 && <section aria-label="当前待处理入口" className="rounded-lg border p-3"><h4 className="mb-2 font-medium">当前待处理入口 · {data.pending.length}</h4>
          <ul className="space-y-2 break-all">{data.pending.map(e => <li key={entryKey(e)}>{entryLabel(e)}<span className="block text-xs text-muted-foreground">{reasons[e.reason]}</span></li>)}</ul>
        </section>}
        {version ? <>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="outline" disabled={!data.previous_revision} onClick={() => setRevision(data.previous_revision ?? undefined)}><ChevronLeft />上一版</Button>
            <Button size="sm" variant="outline" disabled={!data.next_revision} onClick={() => setRevision(data.next_revision === data.latest_revision ? undefined : data.next_revision ?? undefined)}>下一版<ChevronRight /></Button>
            {revision !== undefined && <Button size="sm" variant="ghost" onClick={() => setRevision(undefined)}>回到最新</Button>}
          </div>
          <section aria-label="版本入口清单" className="space-y-2">
            <h4 className="font-medium">v{version.revision} · {version.kind === 'withdrawn' ? '订阅已撤下' : `已发布 ${version.entries.length} 个入口`}</h4>
            <p className="text-xs text-muted-foreground">{version.published_at ? formatTime(version.published_at, true) : '升级时核对的基线，原发布时间未知'}</p>
            <ul className="divide-y">{version.entries.map(e => <li key={entryKey(e)} className="break-all py-2">
              <strong>{entryLabel(e)}</strong><p className="text-xs text-muted-foreground">{e.client_name} · {e.server}:{e.port}<IPHint value={e.server} /></p><code className="text-xs text-muted-foreground">{e.inbound_id}</code>
            </li>)}</ul>
          </section>
          {data.diff && data.previous_revision ? <VersionDiff diff={data.diff} previous={data.previous_revision} /> : <p className="text-xs text-muted-foreground">{version.revision === 1 ? '这是首次发布。' : '上一版缺少发布明细，无法比较。'}</p>}
        </> : <p className="text-muted-foreground">{data.latest_revision || data.live_revision ? '此版本尚无可核对的入口明细。' : '尚无发布记录。'}</p>}
      </div>)}
    </div>
  </div>
}
