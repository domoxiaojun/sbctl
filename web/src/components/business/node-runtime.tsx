import { reportProbe } from '@/lib/probe'
import { IPHint } from '@/components/business/ip-location'
import { lazy, useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Collapse } from 'antd'
import { Activity, AlertTriangle, Radio, RefreshCw, ShieldAlert, Users, type LucideIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { NodeLatencySummaryBadge } from '@/components/business/latency-badge'
import { api } from '@/api/client'
import { DataState, KeyValue, StaleErrorBanner } from '@/components/business/common'
import { DataTable, type DisplayColumn } from '@/components/business/data-table'
import { DataFreshness, StatusBadge } from '@/components/business/status'
import { formatBytes, formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'
import type { Node, Schema } from '@/api/types'
import { controlState } from '@/lib/node-view'
import { ProtocolSummary, LiveRateSummary, BillingBar } from '@/components/business/node-summary'

const NodeInterfaceTraffic = lazy(() => import('@/components/business/node-interface').then(m => ({ default: m.NodeInterfaceTraffic })))
const NodeProbeChart = lazy(() => import('@/components/business/node-probe-chart').then(m => ({ default: m.NodeProbeChart })))

type LedgerStatus = Schema['NodeLedgerStatus']
type PendingLedger = Schema['PendingLedgerReplacement']

export function LedgerRecovery({ node, ledger, readError, showDetails, onViewStatus }: {
  node: Node; ledger?: LedgerStatus; readError: Error | null; showDetails: boolean; onViewStatus: () => void
}) {
  const client = useQueryClient(), pending = ledger?.pending_replacement
  const [intent, setIntent] = useState<{ snapshot: PendingLedger; key: string } | null>(null)
  const replace = useMutation({
    mutationFn: ({ snapshot, key }: NonNullable<typeof intent>) => api.replaceNodeLedger(node.id, {
      previous_ledger_id: snapshot.previous_ledger_id, ledger_id: snapshot.new_ledger_id,
    }, key),
    onSuccess: async () => {
      setIntent(null)
      await Promise.all([['node', node.id], ['node-ledger', node.id], ['alerts'], ['overview']].map(
        queryKey => client.invalidateQueries({ queryKey }),
      ))
    },
  })
  const stale = !!intent && (!!readError || pending?.new_ledger_id !== intent.snapshot.new_ledger_id || pending?.previous_ledger_id !== intent.snapshot.previous_ledger_id)
  if (!intent && !replace.data && !pending && ledger?.observation_error !== 'LEDGER_CHANGED') return null
  return <div className="mb-4 space-y-3">
    {(pending || ledger?.observation_error === 'LEDGER_CHANGED') && <section aria-label="节点流量记录重置待确认">
      <Alert type="warning" showIcon icon={<AlertTriangle size={18} />} title="节点流量记录已重置，需要确认" description={<div className="min-w-0 space-y-3">
        <p>检测到节点统计从零重新开始（例如重装容器或清理了节点数据）。确认后会继续累计新流量，同时保留此前历史统计。</p>
        {showDetails && pending && <>
          <dl className="grid gap-2 text-xs sm:grid-cols-3">
            <div><dt className="text-muted-foreground">原记录 ID</dt><dd><code className="wrap-anywhere">{pending.previous_ledger_id}</code></dd></div>
            <div><dt className="text-muted-foreground">新记录 ID</dt><dd><code className="wrap-anywhere">{pending.new_ledger_id}</code></dd></div>
            <div><dt className="text-muted-foreground">发现时间</dt><dd>{formatTime(pending.detected_at, true)}</dd></div>
          </dl>
          <AntButton disabled={!!readError || replace.isPending} onClick={() => {
            replace.reset()
            setIntent({ snapshot: pending, key: crypto.randomUUID() })
          }}>核对并确认续记</AntButton>
        </>}
        {!showDetails && <AntButton onClick={onViewStatus}>前往运行状态确认</AntButton>}
      </div>} />
    </section>}
    {replace.data && <Alert type="success" role="status" showIcon title="已确认新流量记录" description="原有历史流量已保留，后续将继续累加新统计数据。" />}
    <Dialog open={!!intent} onOpenChange={open => { if (!open && !replace.isPending) setIntent(null) }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>确认续记「{node.name}」的流量统计？</DialogTitle>
          <DialogDescription>原有历史流量会完整保留，确认后主控将采纳新的节点计数继续累加。</DialogDescription>
        </DialogHeader>
        {intent && <dl className="text-xs">
          <KeyValue label="原记录 ID"><code className="wrap-anywhere">{intent.snapshot.previous_ledger_id}</code></KeyValue>
          <KeyValue label="新记录 ID"><code className="wrap-anywhere">{intent.snapshot.new_ledger_id}</code></KeyValue>
        </dl>}
        {stale && <p role="alert" className="field-error">统计记录状态已变化，请关闭后重新核对。</p>}
        {replace.error && <p role="alert" className="field-error">{replace.error.message}</p>}
        <DialogFooter>
          <Button variant="outline" disabled={replace.isPending} onClick={() => setIntent(null)}>取消</Button>
          <Button disabled={!intent || stale || replace.isPending} onClick={() => { if (intent && !stale && !replace.isPending) replace.mutate(intent) }}>
            {replace.isPending ? '正在确认…' : '确认续记历史流量'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </div>
}

function HealthCard({ title, icon: Icon, children }: { title: string; icon: LucideIcon; children: ReactNode }) {
  return <section className="panel min-w-0 p-5 flex flex-col justify-between gap-2.5">
    <h2 className="flex items-center gap-2 text-sm font-medium text-muted-foreground"><Icon size={16} className="shrink-0 text-primary" aria-hidden />{title}</h2>
    <div className="space-y-2">{children}</div>
  </section>
}

const syncStates: Record<Node['config_sync_state'], string> = {
  synced: '已同步', pending_restart: '有外部修改，待生效', pending_sync: '正在同步外部修改', unknown: '等待首次同步', conflict: '同步冲突',
}
const subAddressModes: Record<NonNullable<Node['subscription_address_mode']>, string> = {
  dual_stack: '双栈主域名', split_v4_v6: 'IPv4 / IPv6 拆条', ipv4_only: '仅 IPv4', ipv6_only: '仅 IPv6',
}

export function NodeRuntime({ node: n, ledger, ledgerError, retryLedger, active, onConfigure }: {
  node: Node; ledger?: LedgerStatus; ledgerError: Error | null; retryLedger: () => void; active: boolean; onConfigure: () => void
}) {
  const client = useQueryClient()
  const probe = useMutation({
    mutationFn: () => api.probeNodeEndpoints(n.id, crypto.randomUUID()),
    onSuccess: async res => {
      reportProbe(res)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node', n.id] }),
        client.invalidateQueries({ queryKey: ['node-probe-history', n.id] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
      ])
    },
    onError: error => {
      toast.error(error.message)
    },
  })
  const b = n.billing
  return <div className="grid min-w-0 gap-5">
    <div className="grid items-stretch gap-4 sm:grid-cols-3">
      <HealthCard title="节点连接" icon={Radio}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5">
            <strong className="text-sm">{controlState(n)}</strong>
            <NodeLatencySummaryBadge probe={n.endpoint_probe} />
          </div>
          <AntButton size="small" loading={probe.isPending} onClick={() => probe.mutate()}>
            测延迟
          </AntButton>
        </div>
        <p className="mt-1 text-xs text-muted-foreground">最近心跳：{n.agent_last_seen ? formatTime(n.agent_last_seen, true) : '尚无回执'}</p>
      </HealthCard>
      <HealthCard title="实时吞吐" icon={Activity}>
        <LiveRateSummary node={n} />
        <div className="mt-1"><DataFreshness quality={n.quality} compact /></div>
      </HealthCard>
      <HealthCard title="入口与授权" icon={Users}>
        <p className="mb-1 text-sm tabular-nums"><strong>{n.users_count}</strong> 位授权用户</p>
        <ProtocolSummary node={n} />
      </HealthCard>
    </div>
    <NodeProbeChart nodeId={n.id} active={active} />
    <div className="grid min-w-0 items-stretch gap-5 min-[1180px]:grid-cols-2">
      <section id="node-sync" className="panel min-w-0 p-5 sm:p-6 space-y-3 scroll-mt-20" aria-label="节点资料">
        <h2>节点资料</h2>
        <dl>
          <KeyValue label="节点 ID"><code className="wrap-anywhere">{n.id}</code></KeyValue>
          <KeyValue label="管理 IP"><code className="wrap-anywhere">{n.management_address}</code><IPHint value={n.management_address} /></KeyValue>
          <KeyValue label="公网主域名"><code className="wrap-anywhere">{n.public_host || '—'}</code><IPHint value={n.public_host} /></KeyValue>
          {n.public_ipv4 && <KeyValue label="IPv4 接入地址"><code className="wrap-anywhere">{n.public_ipv4}</code><IPHint value={n.public_ipv4} /></KeyValue>}
          {n.public_ipv6 && <KeyValue label="IPv6 接入地址"><code className="wrap-anywhere">{n.public_ipv6}</code><IPHint value={n.public_ipv6} /></KeyValue>}
          <KeyValue label="订阅地址模式">{subAddressModes[n.subscription_address_mode ?? 'dual_stack']}</KeyValue>
          <KeyValue label="内核版本">sing-box {n.version}</KeyValue>
          {n.agent_version && <KeyValue label="Agent 版本">{n.agent_version}</KeyValue>}
          <KeyValue label="目标版本">v{n.revision}</KeyValue>
          <KeyValue label="配置同步">{syncStates[n.config_sync_state] ?? '等待首次同步'}</KeyValue>
          {n.config_sync_error && <KeyValue label="同步错误"><code className="wrap-anywhere">{n.config_sync_error}</code></KeyValue>}
          <KeyValue label="最近统计采样">{formatTime(n.quality.sampled_at, true) || '—'}</KeyValue>
          {n.live_sampled_at && <KeyValue label="实时采样时间">{formatTime(n.live_sampled_at, true)}</KeyValue>}
          {n.live_received_at && <KeyValue label="主控接收时间">{formatTime(n.live_received_at, true)}</KeyValue>}
        </dl>
      </section>
      <NodeBilling node={n} active={active} onConfigure={onConfigure} />
    </div>
    <NodeInterfaceTraffic nodeId={n.id} cycleTimezone={b.cycle_timezone} active={active} />
    <NodeCertificates nodeId={n.id} ledger={ledger} ledgerError={ledgerError} retryLedger={retryLedger} />
  </div>
}

function NodeBilling({ node, active, onConfigure }: { node: Node; active: boolean; onConfigure: () => void }) {
  const b = node.billing
  const [historyOpen, setHistoryOpen] = useState(false)
  const history = useQuery({
    queryKey: ['node-billing-history', node.id], queryFn: ({ signal }) => api.nodeBillingHistory(node.id, 6, signal), enabled: active && historyOpen,
  })
  return <section className="panel min-w-0 p-5 sm:p-6 space-y-3" aria-label="节点流量账单">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2>{b.source === 'host_interface' ? '宿主机网卡月用量' : '代理入口月用量'}</h2>
      <AntButton type="link" className="!px-0" onClick={onConfigure}>调整配额</AntButton>
    </div>
    {b.state === 'unconfigured' || b.quota_bytes === '0' ? (
      <p className="text-sm text-muted-foreground">尚未设置月流量配额。可在配置页的「编辑信息」设置上限、数据源与自动熔断策略。</p>
    ) : (
      <div className="space-y-2">
        <BillingBar node={node} />
        <p className="text-xs text-muted-foreground tabular-nums">本周期：{b.cycle_from} 至 {b.cycle_to}（{b.cycle_timezone}）</p>
        {b.completeness !== 'unavailable' && <p className="text-xs text-muted-foreground tabular-nums">
          {b.completeness === 'partial' && '已观测 · '}{b.source === 'host_interface' ? '接收 RX' : '上传'} {formatBytes(b.upload_bytes)} / {b.source === 'host_interface' ? '发送 TX' : '下载'} {formatBytes(b.download_bytes)}
        </p>}
        {b.auto_drain_percent >= 50 && <p className="text-xs text-muted-foreground">自动熔断阈值 {b.auto_drain_percent}%</p>}
      </div>
    )}
    <Collapse
      size="small"
      activeKey={historyOpen ? ['history'] : []}
      onChange={keys => setHistoryOpen(Array.isArray(keys) ? keys.includes('history') : keys === 'history')}
      items={[{
        key: 'history',
        label: '查看近 6 周期历史账单',
        children: <div className="space-y-1.5">
          {history.isPending || history.error ? <DataState loading={history.isPending} error={history.error} retry={() => history.refetch()} /> : history.data.cycles.map((c, i) => (
            <div key={c.cycle_from} className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted/50 px-2.5 py-1.5 text-xs tabular-nums">
              <span>{c.cycle_from} 至 {c.cycle_to}{i === 0 && '（当期）'}</span>
              <span>{c.completeness === 'unavailable' ? '用量未知' : <>{c.completeness === 'partial' && '至少 '}{formatBytes(c.used_bytes)} {c.quota_bytes !== '0' ? `/ ${formatBytes(c.quota_bytes)} (${c.used_percent.toFixed(1)}%)` : ''}</>}</span>
            </div>
          ))}
        </div>,
      }]}
    />
  </section>
}

type CertificateEntry = Schema['NodeTLSCheckEntry']
const certColumns: DisplayColumn<CertificateEntry>[] = [
  { id: 'tag', label: '入口', render: e => <code>{e.tag}</code> },
  { id: 'protocol', label: '协议', render: e => <span className="uppercase">{e.protocol}</span> },
  { id: 'address', label: 'SNI / 地址', render: e => <code>{e.sni || e.server}:{e.port}<IPHint value={e.sni || e.server} /></code> },
  { id: 'status', label: '状态', render: e => <StatusBadge status={e.status} /> },
  { id: 'days', label: '剩余天数', render: e => e.days_remaining !== undefined ? `${e.days_remaining} 天` : '—' },
  { id: 'issuer', label: '签发者 / 说明', render: e => e.error ? <span className="inline-flex items-center gap-1 text-destructive"><ShieldAlert size={13} />{e.error}</span> : <span>{e.issuer || '—'}{e.not_after && ` · 到期 ${formatTime(e.not_after, true)}`}</span> },
]

function NodeCertificates({ nodeId, ledger, ledgerError, retryLedger }: { nodeId: string; ledger?: LedgerStatus; ledgerError: Error | null; retryLedger: () => void }) {
  const client = useQueryClient()
  const check = useMutation({
    mutationFn: () => api.checkNodeTls(nodeId, crypto.randomUUID()),
    onSuccess: async () => {
      await Promise.all([['node-ledger', nodeId], ['alerts'], ['overview']].map(queryKey => client.invalidateQueries({ queryKey })))
    },
  })
  const latest = ledger?.tls_check
  const result = check.data && (!latest || Date.parse(check.data.checked_at) > Date.parse(latest.checked_at)) ? check.data : latest
  return <section id="node-certificates" className="panel min-w-0 overflow-hidden scroll-mt-20" aria-label="TLS 证书到期检测">
    <div className="p-4 sm:p-5 space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <div className="flex flex-wrap items-center gap-2"><h2>TLS 证书到期检测</h2>{result && <StatusBadge status={result.status} />}</div>
          <p className="text-sm text-muted-foreground mt-1">检查启用了 TLS 的 TCP 入口。QUIC/UDP 不参与；距到期不足 14 天会触发告警。</p>
        </div>
        <AntButton loading={check.isPending} icon={<RefreshCw size={15} />} onClick={() => check.mutate()}>立即检测证书</AntButton>
      </div>
      {ledgerError && (result ? <StaleErrorBanner error={ledgerError} onRetry={retryLedger} /> : <Alert type="warning" showIcon title="暂时无法读取检测记录"
        description={ledgerError.message} action={<AntButton onClick={retryLedger}>重试</AntButton>} />)}
      {check.error && <p role="alert" className="field-error">{check.error.message}</p>}
      {result
        ? <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
          <span>最近检测：{formatTime(result.checked_at, true)}</span>
          {ledger?.current_ledger_id && <span>当前账本：<code className="wrap-anywhere">{ledger.current_ledger_id}</code></span>}
          {!result.entries.length && <p className="basis-full">暂无需要单独检测证书的入口，例如仅启用了 Reality 的配置。</p>}
        </div>
        : !ledgerError && <p className="text-sm text-muted-foreground">{ledger ? '尚未执行 TLS 证书检测。' : '正在读取证书检测记录…'}</p>}
    </div>
    {!!result?.entries.length && <>
      <div className="desktop-table"><DataTable data={result.entries} columns={certColumns} rowId={e => e.inbound_id || `${e.tag}:${e.port}`} /></div>
      <div className="mobile-cards">
        {result.entries.map(e => <article key={e.inbound_id || `${e.tag}:${e.port}`} className="mobile-record space-y-1 border-t">
          <div className="flex items-center justify-between gap-2"><strong className="wrap-anywhere">{e.tag}</strong><StatusBadge status={e.status} /></div>
          <p className="text-xs text-muted-foreground wrap-anywhere">{e.protocol.toUpperCase()} · {e.sni || e.server}:{e.port}<IPHint value={e.sni || e.server} /></p>
          {e.error ? <p className="text-xs text-destructive">{e.error}</p> : <p className="text-xs text-muted-foreground">{e.days_remaining !== undefined && `剩余 ${e.days_remaining} 天`}{e.not_after && ` · ${formatTime(e.not_after, true)} 到期`}{e.issuer && ` · ${e.issuer}`}</p>}
        </article>)}
      </div>
    </>}
  </section>
}
