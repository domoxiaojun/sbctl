import palette from '@/styles/palette.json'
import { useState, type FormEvent, type ReactNode } from 'react'
import { Alert, Button, Checkbox, Collapse, Input as AntInput, Modal, Segmented, Space, Switch, Tag } from 'antd'
import { keepPreviousData, skipToken, useIsMutating, useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { Activity, ArrowUpRight, Bell, BellRing, Check, Copy, HardDriveDownload, Info, KeyRound, LogOut, Monitor, Moon, RefreshCw, Send, ShieldCheck, ShieldOff, Sun } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { api, isDemo } from '@/api/client'
import type { Schema } from '@/api/types'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { DataState, FilterBar, FilterSelect, KeyValue, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { StatusBadge } from '@/components/business/status'
import { copyText, formatBytes, formatTime } from '@/lib/format'
import { canRetryBackup, clearPendingBackup, submitBackup, usePendingBackup } from '@/lib/backup-request'
import { knownCount, restorePoint, restorePointHours } from '@/lib/operations-attention'
import { useTheme } from '@/lib/theme'
import { toast } from '@/lib/toast'
import { TIMEZONE_OPTIONS, useTimezone } from '@/lib/timezone'

function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '未知'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days} 天 ${hours} 小时`
  if (hours > 0) return `${hours} 小时 ${mins} 分钟`
  return mins > 0 ? `${mins} 分钟` : `${Math.floor(seconds)} 秒`
}

const severities = {
  high: { label: '高危', tone: 'text-destructive' },
  medium: { label: '关注', tone: 'text-warning' },
  info: { label: '提示', tone: 'text-muted-foreground' },
}
const alertStates: [string, string][] = [['open', '待处理'], ['acknowledged', '已确认'], ['resolved', '已恢复']]

export function AlertsPage() {
  const { filters, update } = useFilters(), client = useQueryClient()
  const selectionScope = JSON.stringify([filters.q, filters.status, filters.region, filters.page, filters.page_size])
  const [selection, setSelection] = useState({ scope: selectionScope, ids: [] as string[] })
  const [showAckAll, setShowAckAll] = useState(false)
  const [notice, setNotice] = useState('')
  if (selection.scope !== selectionScope) setSelection({ scope: selectionScope, ids: [] })
  const selectedIds = selection.scope === selectionScope ? selection.ids : []
  const setSelectedIds = (ids: string[]) => setSelection({ scope: selectionScope, ids })
  const query = useQuery({ queryKey: ['alerts', filters], queryFn: ({ signal }) => api.alerts(filters, signal), placeholderData: keepPreviousData })
  const items = query.data?.items ?? []
  const openItems = items.filter(alert => alert.state === 'open')
  const chosenOpenIds = openItems.filter(alert => selectedIds.includes(alert.id)).map(alert => alert.id)
  const wholePage = chosenOpenIds.length > 0 && chosenOpenIds.length === openItems.length
  const globalScope = !filters.q && !filters.region && (!filters.status || filters.status === 'open')

  const invalidateAlerts = async () => {
    await Promise.all(['alerts', 'overview', 'system-health'].map(key => client.invalidateQueries({ queryKey: [key] })))
  }
  const ack = useMutation({
    mutationFn: (id: string) => api.acknowledge(id, crypto.randomUUID()),
    onSuccess: async res => {
      const msg = res.state === 'acknowledged' ? '已确认这条告警。' : '这条告警状态已变化，请以最新状态为准。'
      setNotice(msg)
      toast.success(msg)
      await invalidateAlerts()
    },
  })
  const ackBatch = useMutation({
    mutationFn: (vars: { alert_ids?: string[]; ack_all?: boolean }) => api.acknowledgeAlertsBatch({ ...vars, reason: vars.ack_all ? '批量确认全部未处理告警' : '批量确认所选告警' }, crypto.randomUUID()),
    onSuccess: async res => {
      const msg = res.acknowledged > 0 ? `已确认 ${res.acknowledged} 条告警。` : '没有需要确认的告警。'
      setNotice(msg)
      toast.success(msg)
      setShowAckAll(false)
      setSelectedIds([])
      await invalidateAlerts()
    },
  })
  const locked = !!query.error || ack.isPending || ackBatch.isPending
  const batch = (scope: 'all' | 'selected') => {
    setNotice('')
    ack.reset()
    if (scope === 'all') ackBatch.mutate({ ack_all: true })
    else if (chosenOpenIds.length > 0) ackBatch.mutate({ alert_ids: chosenOpenIds })
  }

  return <>
    <PageHeader title="告警中心" description="查看运行异常并确认已读。确认不会将故障标记为恢复。"
      action={<Button aria-label="刷新告警" icon={<RefreshCw size={15} />} loading={query.isFetching} onClick={() => { void query.refetch() }}><span className="hide-small">刷新</span></Button>}
    />
    {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <section className="panel" aria-label="告警列表">
      <FilterBar placeholder="搜索告警…" filters={filters} onChange={next => {
        setSelectedIds([])
        setNotice('')
        return update(next)
      }} sort={false} statuses={alertStates} />
      {query.data && <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-y bg-muted/30 px-4 py-2.5 sm:px-5">
        <Checkbox checked={wholePage} indeterminate={chosenOpenIds.length > 0 && !wholePage} disabled={locked || !openItems.length}
          onChange={event => setSelectedIds(event.target.checked ? openItems.map(alert => alert.id) : [])}>
          {wholePage ? '取消本页选择' : '全选本页待处理'}
        </Checkbox>
        {chosenOpenIds.length > 0 && <Button disabled={locked} onClick={() => batch('selected')} icon={<Check size={14} />}>批量确认 ({chosenOpenIds.length})</Button>}
        {globalScope && <Button type="text" className="ml-auto" disabled={locked || (filters.status === 'open' ? !query.data.total : !openItems.length)} onClick={() => {
          setNotice('')
          ackBatch.reset()
          setShowAckAll(true)
        }}>全部确认</Button>}
      </div>}
      {(notice || ack.error || (!showAckAll && ackBatch.error)) && <div className="px-4 pt-3 sm:px-5">
        {notice && <Alert type="success" role="status" title={notice} showIcon />}
        {(ack.error || (!showAckAll && ackBatch.error)) && <Alert type="error" title={(ack.error ?? ackBatch.error)?.message} showIcon />}
      </div>}
      {!query.data ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <>
        {items.map(alert => {
          const severity = severities[alert.severity] ?? severities.info
          return <article key={alert.id} className="alert-item block px-4 py-3.5 sm:px-5">
            <div className="flex flex-wrap items-start gap-3 sm:flex-nowrap">
              <div className="flex min-w-0 flex-[1_1_100%] items-start gap-3 sm:flex-1">
                {alert.state === 'open' && <Checkbox aria-label={`选择告警 ${alert.title}`} checked={selectedIds.includes(alert.id)} disabled={locked} className="mt-1"
                  onChange={event => setSelectedIds(event.target.checked ? [...new Set([...selectedIds, alert.id])] : selectedIds.filter(id => id !== alert.id))} />}
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                    <span className={`inline-flex items-center gap-1 text-xs font-semibold ${severity.tone}`}><Bell size={13} aria-hidden />{severity.label}</span>
                    <h2 className="min-w-0 break-words">{alert.title}</h2>
                    <StatusBadge status={alert.state} />
                  </div>
                  <p className="mt-1 break-words text-sm leading-6 text-muted-foreground">{alert.description}</p>
                  <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
                    <time dateTime={alert.created_at} className="m-0 text-muted-foreground">{formatTime(alert.created_at)}</time>
                    {alert.node_id && <Link to="/nodes/$nodeId" params={{ nodeId: alert.node_id }} search={{}} className="inline-flex items-center gap-1 text-primary hover:underline">查看相关节点<ArrowUpRight size={12} /></Link>}
                  </div>
                </div>
              </div>
              {alert.state === 'open' && <Button disabled={locked} loading={ack.isPending && ack.variables === alert.id} onClick={() => {
                setNotice('')
                ackBatch.reset()
                ack.mutate(alert.id)
              }}>确认已看到</Button>}
            </div>
          </article>
        })}
        {!items.length && <DataState title={filters.status === 'open' && !filters.q ? '没有待处理告警' : '没有匹配的告警'} />}
        <Pagination data={query.data} onChange={next => { setSelectedIds([]); return update(next) }} showPageSize />
      </>}
    </section>
    <p className="mt-3 flex items-start gap-2 text-xs text-muted-foreground"><Info size={14} className="shrink-0" />确认告警不会清除历史统计缺口。</p>
    <Modal open={showAckAll} title="确认全部待处理告警？" width={430} okText="确认全部待处理" cancelText="取消"
      mask={{ closable: false }} keyboard={!ackBatch.isPending} closable={!ackBatch.isPending} confirmLoading={ackBatch.isPending}
      cancelButtonProps={{ disabled: ackBatch.isPending }} okButtonProps={{ disabled: locked || !globalScope }}
      onCancel={() => { if (!ackBatch.isPending) { setShowAckAll(false); ackBatch.reset() } }} onOk={() => batch('all')}>
      <p className="mb-3 text-sm text-muted-foreground">会确认系统内所有待处理告警，包括其它页面。它们仍可在「已确认」中查看，故障状态不会变化。</p>
      {ackBatch.error && <Alert type="error" title={ackBatch.error.message} showIcon />}
    </Modal>
  </>
}

const settingsViews = [
  { id: 'health', title: '运行状态', icon: Activity },
  { id: 'backup', title: '备份与恢复', icon: HardDriveDownload },
  { id: 'notifications', title: '通知与订阅', icon: BellRing },
  { id: 'security', title: '账号安全', icon: ShieldCheck },
  { id: 'preferences', title: '界面偏好', icon: Monitor },
] as const

function SettingsHeader({ title, description, action }: { title: string; description: string; action?: ReactNode }) {
  return <header className="flex flex-wrap items-start justify-between gap-3 border-b px-4 py-4 sm:px-5">
    <div className="min-w-0"><h2>{title}</h2><p className="mt-1 text-xs leading-5 text-muted-foreground">{description}</p></div>
    {action}
  </header>
}

function QueueMetric({ queue }: { queue: Schema['SystemQueueHealth'] | null }) {
  if (!queue || !knownCount(queue.pending)) return <>读取不可用</>
  if (queue.pending === 0) return <>无待处理</>
  return <><span className="tabular-nums">{queue.pending} 项</span>
    <span className="block text-xs text-muted-foreground">{knownCount(queue.oldest_seconds)
      ? `最久等待 ${formatUptime(queue.oldest_seconds)}` : '最久等待时间未知'}</span></>
}

const subscriptionStorageLabel = {
  readable: '抽样发布文件校验通过',
  empty: '暂无可抽样的已发布订阅',
  unavailable: '发布存储不可读或文件校验不一致',
  unknown: '读取不可用',
} satisfies Record<Schema['SystemOperationalHealth']['subscription_store']['state'], string>

function SystemMaintenance({ view, adminId }: { view: 'health' | 'backup'; adminId: string }) {
  const client = useQueryClient()
  const health = useQuery({ queryKey: ['system-health'], queryFn: ({ signal }) => api.systemHealth(signal), refetchInterval: 15_000 })
  const pending = usePendingBackup(adminId)
  const mutationKey = ['system-backup', adminId]
  const backup = useMutation({
    mutationKey, retry: false, networkMode: 'always',
    mutationFn: () => submitBackup(adminId, pending),
    onSettled: () => client.invalidateQueries({ queryKey: ['system-health'] }),
  })
  const busy = useIsMutating({ mutationKey }) > 0 || backup.isPending
  const h = health.data
  const operational = h?.operational
  const available = operational?.disk_available_bytes?.backup
  const expired = pending && !canRetryBackup(pending.startedAt, Math.max(health.dataUpdatedAt, health.errorUpdatedAt))
  const locked = !h || !!health.error || health.isPaused || !adminId || available === 0 || !!expired
  const receipt = backup.data
  const listed = receipt && h?.backups.find(item => item.path === receipt.directory)
  const checked = listed?.incomplete === false && !health.error && !health.isPaused
  const restore = restorePoint(operational, health.dataUpdatedAt)
  const restoreLabel = 'backupAt' in restore ? formatTime(restore.backupAt, true)
    : restore.state === 'unverified' ? '未记录隔离恢复验证' : '暂无可确认的隔离恢复回执'
  const refresh = () => { void health.refetch() }
  const refreshAction = <Button icon={<RefreshCw size={14} />} size="small" loading={health.isFetching} onClick={refresh}>刷新</Button>
  const startupError = !h && <DataState loading={health.isPending} error={health.error} retry={refresh} />
  return <>
    {h && health.error && <StaleErrorBanner error={health.error} onRetry={refresh} />}
    {view === 'health' ? <section className="panel" aria-label="系统健康">
      <SettingsHeader title="系统健康" description="检查数据库、后台任务和 Agent 通道。每 15 秒刷新。" action={refreshAction} />
      {startupError}
      {h && <div className="grid divide-y xl:grid-cols-2 xl:divide-x xl:divide-y-0">
        <dl className="min-w-0 px-4 py-3 sm:px-5">
          <KeyValue label="主控版本"><code>{h.version}</code> · SQLite {h.sqlite} ({h.journal.toUpperCase()})</KeyValue>
          <KeyValue label="运行时长">{formatUptime(h.uptime_seconds)}</KeyValue>
          <KeyValue label="后台 Worker"><span className={h.worker_running && h.worker_alive ? 'text-success' : 'text-warning'}>{h.worker_running ? (h.worker_alive ? '运行正常' : '心跳超期') : '未启动'}</span>{h.worker_last_beat && <span className="block text-xs text-muted-foreground">最近心跳 {formatTime(h.worker_last_beat, true)}</span>}</KeyValue>
          <KeyValue label="数据库占用"><span className="block">control.db {formatBytes(String(h.storage.control_db_bytes))}</span><span className="block">traffic.db {formatBytes(String(h.storage.traffic_db_bytes))}</span></KeyValue>
          {operational && <KeyValue label="数据盘剩余">
            <span className="block text-xs leading-5 text-muted-foreground">按各目录所在文件系统显示，不能相加。</span>
            {([['control', '主控库'], ['traffic', '流量库'], ['backup', '备份']] as const).map(([name, label]) => {
              const value = operational.disk_available_bytes?.[name]
              return <span key={name} className="block tabular-nums">{label} {knownCount(value) ? formatBytes(String(value)) : '未知'}</span>
            })}
          </KeyValue>}
          {operational && <KeyValue label="最近验证的恢复点">
            <Link to="/settings" search={{ settings_view: 'backup' }} className="text-primary hover:underline">{restoreLabel}</Link>
            {restore.state === 'old' && <span className="block text-xs text-warning">备份已超建议的 {restorePointHours} 小时恢复点窗口</span>}
          </KeyValue>}

        </dl>
        <dl className="min-w-0 px-4 py-3 sm:px-5">
          <KeyValue label="Agent 通道">
            在线 {h.agents.online} / 总 {h.agents.total}
            <span className="block text-xs text-muted-foreground">离线 {h.agents.offline} · 待登记 {h.agents.unregistered}</span>
            {h.agents.online < h.agents.total && <Link to="/nodes" search={{}} className="text-xs text-primary hover:underline">核对节点连接</Link>}
          </KeyValue>
          <KeyValue label="数据规模">{h.counts.nodes} 节点 · {h.counts.users} 用户 · {h.counts.operations} 操作</KeyValue>
          <KeyValue label="待处理告警"><Link to="/alerts" search={{ status: 'open' }} className="text-primary hover:underline">{h.open_alerts} 条 · 查看告警</Link></KeyValue>
          <KeyValue label="告警 Webhook">
            <Link to="/settings" search={{ settings_view: 'notifications' }} className="text-primary hover:underline">
              {h.alert_webhook.configured ? `已启用 · 待发 ${h.alert_webhook.pending} / 重试 ${h.alert_webhook.retrying}` : '未启用 · 前往通知设置'}
            </Link>
          </KeyValue>
          {operational && <>
            <KeyValue label="生命周期任务"><QueueMetric queue={operational.lifecycle} /></KeyValue>
            <KeyValue label="授权撤销任务"><QueueMetric queue={operational.revoke} /></KeyValue>
            <KeyValue label="订阅发布任务"><QueueMetric queue={operational.publication} /></KeyValue>
            {[operational.lifecycle, operational.revoke, operational.publication].some(q => q && q.pending > 0) &&
              <div className="px-1 py-2 text-xs leading-5 text-muted-foreground">
                <dt>队列按任务计数，同一操作可能包含多项。</dt>
                <dd><Link to="/operations" search={{}} className="text-primary hover:underline">核对操作回执</Link>
                  <span className="mx-1.5">·</span><Link to="/nodes" search={{}} className="text-primary hover:underline">前往节点列表</Link></dd>
              </div>}
            <KeyValue label="本地订阅存储">
              {operational.subscription_store.state === 'readable' && !operational.subscription_store.sampled
                ? '未完成文件抽样' : subscriptionStorageLabel[operational.subscription_store.state] ?? '读取不可用'}
              {operational.subscription_store.state === 'unavailable' &&
                <span className="block text-xs text-warning">请核对发布目录的挂载、读取权限及最近发布回执。</span>}
              <span className="block text-xs text-muted-foreground">不代表公网订阅地址可达。</span>
            </KeyValue>
          </>}

        </dl>
      </div>}
    </section> : <section className="panel" aria-label="主控一致性备份">
      <SettingsHeader title="主控一致性备份" description="只创建双库快照和加密清单，不执行恢复验证。"
        action={<Button type="primary" icon={<HardDriveDownload size={15} />} disabled={locked || busy} loading={busy}
          onClick={() => { if (!locked && !busy) backup.mutate() }}>
          {busy ? '正在核对备份…' : pending ? '重试原备份请求' : '立即创建备份'}
        </Button>} />
      {startupError}
      {h && <div className="space-y-3 p-4 sm:p-5">
        {pending && !busy ? <Alert type="warning" showIcon title="上次备份结果尚未确认" description={<div className="space-y-1.5 text-sm">
          {backup.error && <p>{backup.error.message}</p>}
          <p>请求时间：{formatTime(new Date(pending.startedAt).toISOString(), true)}。先刷新列表，核对目录和创建时间。</p>
          <p>{expired ? '已超过 24 小时重试窗口或设备时间异常，请人工核对。' : '24 小时内可用原请求标识重试。若主控未记录结果，仍可能创建快照。'}</p>
          <Button size="small" disabled={!!health.error || health.isPaused} onClick={() => { clearPendingBackup(pending); backup.reset() }}>已核对，结束追踪</Button>
        </div>} /> : backup.error && <Alert type="error" title={backup.error.message} showIcon />}
        {receipt && !busy && <Alert role="status" type={checked ? 'success' : 'warning'} showIcon
          title={checked ? '已完成一致性备份' : '已收到备份回执，文件状态待核对'}
          description={<div className="text-xs leading-5">
            <code className="break-all">{receipt.directory}</code> · {formatTime(receipt.created_at, true)}
            <p>{health.error ? '最新清单刷新失败，请重新读取。' : !listed ? '最近清单中未找到此目录，请核对挂载和保留策略。'
              : listed.incomplete ? '文件不完整，无法恢复。请检查备份盘和文件。'
                : checked ? '仅完成快照初检，隔离恢复须另行验证。' : '尚未确认初检结果，请刷新核对。'}</p>
          </div>} />}
        {available === 0 && <Alert type="warning" showIcon title="备份盘可用空间为 0 B" description="暂停提交备份。请检查挂载或释放空间后刷新，保留已验证的恢复点。" />}
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className="min-w-0">备份目录：<code className="break-all">{h.backup_dir}</code>
            {operational && <span className="ml-2">可用空间：{knownCount(available) ? formatBytes(String(available)) : '未知'}</span>}
          </span>
          {refreshAction}
        </div>
        <section aria-label="隔离恢复验证" className="rounded-lg border bg-muted/20 px-3 py-2.5">
          <h3 className="text-sm font-semibold">隔离恢复验证</h3>
          {restore.state === 'verified' || restore.state === 'old' ? <div className="mt-1 space-y-1 text-xs">
            <p>已验证备份的数据时间：<time dateTime={restore.backupAt}>{formatTime(restore.backupAt, true)}</time></p>
            <p>校验完成时间：<time dateTime={restore.verifiedAt}>{formatTime(restore.verifiedAt, true)}</time></p>
            {restore.state === 'old' && <p className="text-warning">已验证的备份超过建议的 {restorePointHours} 小时恢复点窗口。</p>}
          </div> : <p className="mt-1 text-xs text-warning">{operational ? restoreLabel : '当前主控未提供隔离恢复记录'}。</p>}
          <p className="mt-1 text-xs leading-5 text-muted-foreground">回执只对应当时验证的快照，不代表更新的备份、异地副本或线上接管已验证。</p>
          <Collapse
            size="small"
            ghost
            className="mt-1"
            items={[{
              key: 'verify-guide',
              label: <span className="text-xs font-medium text-primary">如何验证恢复点？</span>,
              children: <div className="space-y-1 text-xs leading-5">
                <p>默认 Compose 部署：确认脚本与主控镜像配套后，在主控宿主机执行：</p>
                <code className="my-1 block break-all rounded bg-muted px-2 py-1">sudo bash /opt/sbctl/backup-docker.sh --verify</code>
                <p>这会另建快照并在隔离目录还原、检查双库，通过后按保留策略轮转。完成后刷新此页，核对数据时间与校验时间。</p>
              </div>,
            }]}
          />
        </section>
        {h.backups.length === 0 ? <p className="py-2 text-sm text-muted-foreground">未读取到备份记录。若已有备份，请核对目录挂载、权限和主密钥。</p> : <>
          <p className="text-xs text-muted-foreground">最近 {Math.min(6, h.backups.length)} 份 · 可恢复性以完整校验和隔离演练为准。</p>
          <ul className="divide-y rounded-md border">
            {h.backups.slice(0, 6).map(item => <li key={item.name} className="flex flex-wrap items-start justify-between gap-2 px-3 py-2.5 text-xs">
              <div className="min-w-0">
                <strong className="break-all font-mono text-foreground">{item.name}</strong>
                <p className="mt-1 text-muted-foreground">审计序 #{item.audit_sequence} · v{item.version}</p>
                {item.incomplete && <p className="mt-1 font-medium text-destructive">文件不完整，无法恢复</p>}
              </div>
              <div className="text-muted-foreground tabular-nums">{formatBytes(String(item.size_bytes))} · {formatTime(item.created_at, true)}</div>
            </li>)}
          </ul>
        </>}
        <p className="flex items-start gap-2 text-xs text-muted-foreground"><Info size={14} className="shrink-0" />恢复时需要另行保管的主密钥。请在隔离环境验证，勿覆盖正在使用的数据目录。</p>
      </div>}
    </section>}
  </>
}

function SecuritySettings({ recoveryCodes, setRecoveryCodes }: { recoveryCodes: string[] | null; setRecoveryCodes: (codes: string[] | null) => void }) {
  const client = useQueryClient()
  const security = useQuery({ queryKey: ['session-security'], queryFn: ({ signal }) => api.sessionSecurity(signal) })
  const refresh = () => { void security.refetch() }
  const invalidateSecurity = () => client.invalidateQueries({ queryKey: ['session-security'] })
  const [curPwd, setCurPwd] = useState('')
  const [newPwd, setNewPwd] = useState('')
  const [confirmPwd, setConfirmPwd] = useState('')
  const [pwdError, setPwdError] = useState('')
  const [pwdNotice, setPwdNotice] = useState('')
  const [revokeNotice, setRevokeNotice] = useState('')
  const [confirmRevoke, setConfirmRevoke] = useState(false)
  const [totpPassword, setTotpPassword] = useState('')
  const [totpSetup, setTotpSetup] = useState<Schema['TOTPSetupResult'] | null>(null)
  const [totpCode, setTotpCode] = useState('')
  const [copiedRecovery, setCopiedRecovery] = useState('')
  const [copiedSecret, setCopiedSecret] = useState('')
  const [disablePwd, setDisablePwd] = useState('')
  const [disableCode, setDisableCode] = useState('')
  const [totpNotice, setTotpNotice] = useState('')

  const changePwd = useMutation({
    mutationFn: () => api.changePassword({ current_password: curPwd, new_password: newPwd }, crypto.randomUUID()),
    onSuccess: async res => {
      setCurPwd('')
      setNewPwd('')
      setConfirmPwd('')
      setPwdNotice(`密码已更新，并注销 ${res.revoked_other_sessions} 个其他设备会话。`)
      await invalidateSecurity()
    },
  })
  const revokeOthers = useMutation({
    mutationFn: () => api.revokeOtherSessions(crypto.randomUUID()),
    onSuccess: async res => {
      setRevokeNotice(`已注销 ${res.revoked_sessions} 个其他活动会话。`)
      setConfirmRevoke(false)
      await invalidateSecurity()
    },
  })
  const setupTotp = useMutation({
    gcTime: 0,
    mutationFn: () => api.setupTotp({ current_password: totpPassword }, crypto.randomUUID()),
    onSuccess: res => {
      setTotpSetup(res)
      setTotpPassword('')
      setTotpNotice('')
      setCopiedSecret('')
    },
  })
  const enableTotp = useMutation({
    gcTime: 0,
    mutationFn: () => api.enableTotp({ code: totpCode.trim() }, crypto.randomUUID()),
    onSuccess: async res => {
      setRecoveryCodes(res.recovery_codes)
      setTotpSetup(null)
      setTotpCode('')
      setCopiedRecovery('')
      setTotpNotice('两步验证已开启。')
      await invalidateSecurity()
    },
  })
  const disableTotp = useMutation({
    mutationFn: () => api.disableTotp({ current_password: disablePwd, code: disableCode.trim() }, crypto.randomUUID()),
    onSuccess: async () => {
      setDisablePwd('')
      setDisableCode('')
      setRecoveryCodes(null)
      setTotpNotice('两步验证已关闭。')
      await invalidateSecurity()
    },
  })

  const sec = security.data
  const locked = !sec || !!security.error || changePwd.isPending || revokeOthers.isPending || setupTotp.isPending || enableTotp.isPending || disableTotp.isPending

  const submitPassword = (event: FormEvent) => {
    event.preventDefault()
    if (locked) return
    setPwdNotice('')
    changePwd.reset()
    if ([...newPwd].length < 12) return setPwdError('新密码长度至少 12 个字符。')
    if (newPwd !== confirmPwd) return setPwdError('两次输入的新密码不一致。')
    setPwdError('')
    changePwd.mutate()
  }
  const cancelSetup = () => {
    setTotpSetup(null)
    setTotpCode('')
    enableTotp.reset()
    setupTotp.reset()
  }

  return <>
    {sec && security.error && <StaleErrorBanner error={security.error} onRetry={refresh} />}
    {!sec ? <section className="panel"><DataState loading={security.isPending} error={security.error} retry={refresh} /></section> : <div className="grid items-start gap-4 xl:grid-cols-2">
      <section className="panel" aria-label="管理员密码与会话">
        <SettingsHeader title="管理员密码与会话" description="修改密码将自动注销其余浏览器与设备。" action={<KeyRound size={17} className="text-muted-foreground" />} />
        <div className="space-y-4 p-4 sm:p-5">
          <dl>
            <KeyValue label="当前管理员">{sec.display_name} (<code className="break-all">{sec.login_name}</code>)</KeyValue>
            <KeyValue label="活动会话">{sec.active_sessions} 个（其他设备 {sec.other_sessions} 个）</KeyValue>
          </dl>
          <Button type="default" icon={<LogOut size={14} />} disabled={locked || sec.other_sessions === 0} loading={revokeOthers.isPending} onClick={() => {
            setRevokeNotice('')
            revokeOthers.reset()
            setConfirmRevoke(true)
          }}>注销其他会话</Button>
          {revokeNotice && <Alert type="success" role="status" title={revokeNotice} showIcon />}
          <form onSubmit={submitPassword} className="space-y-3 border-t pt-4">
            <div className="field"><Label htmlFor="sec-cur-pwd">当前密码</Label><Input id="sec-cur-pwd" type="password" autoComplete="current-password" required value={curPwd} onChange={event => setCurPwd(event.target.value)} /></div>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="field"><Label htmlFor="sec-new-pwd">新密码（至少 12 位）</Label><Input id="sec-new-pwd" type="password" autoComplete="new-password" required minLength={12} value={newPwd} onChange={event => setNewPwd(event.target.value)} /></div>
              <div className="field"><Label htmlFor="sec-confirm-pwd">确认新密码</Label><Input id="sec-confirm-pwd" type="password" autoComplete="new-password" required minLength={12} value={confirmPwd} onChange={event => setConfirmPwd(event.target.value)} /></div>
            </div>
            {(pwdError || changePwd.error) && <Alert type="error" title={pwdError || changePwd.error?.message} showIcon />}
            {pwdNotice && <Alert type="success" role="status" title={pwdNotice} showIcon />}
            <Button htmlType="submit" type="primary" loading={changePwd.isPending} disabled={locked}>更新管理员密码</Button>
          </form>
        </div>
      </section>

      <section className="panel" aria-label="两步验证">
        <SettingsHeader title="两步验证 (TOTP)" description="使用支持 RFC 6238 的验证器，例如 1Password 或 Google Authenticator。"
          action={<StatusBadge status={sec.totp_enabled ? 'active' : 'disabled'} />} />
        <div className="space-y-4 p-4 sm:p-5">
          {totpNotice && <Alert type="success" role="status" title={totpNotice} showIcon />}
          {recoveryCodes && <div className="space-y-2.5 rounded-md border border-warning/40 bg-warning/5 p-3.5">
            <strong className="text-sm">请立即保存以下一次性备用恢复码</strong>
            <div className="grid grid-cols-2 gap-2 font-mono text-xs">
              {recoveryCodes.map(code => <code key={code} className="break-all rounded border bg-card px-2 py-1 text-center">{code}</code>)}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button icon={<Copy size={13} />} size="small" onClick={() => { void copyText(recoveryCodes.join('\n')).then(ok => setCopiedRecovery(ok ? '已复制恢复码' : '请手动复制')) }}>{copiedRecovery || '复制全部'}</Button>
              <Button size="small" onClick={() => setRecoveryCodes(null)}>我已保存</Button>
            </div>
            <p className="text-xs text-muted-foreground">离开设置页面后不再显示。如全部遗失，可在主控宿主机执行 <code>sbctl reset-totp</code>。</p>
          </div>}

          {!sec.totp_enabled ? totpSetup ? <div className="space-y-4">
            <div className="flex flex-wrap items-start gap-3 rounded-md border bg-muted/35 p-3.5">
              <div className="shrink-0 rounded bg-white p-2"><QRCodeSVG value={totpSetup.otpauth_url} size={126} title="两步验证二维码" /></div>
              <div className="min-w-0 max-w-full space-y-2">
                <p className="text-sm font-medium">用验证器扫描二维码或输入密钥</p>
                <p className="break-all text-xs text-muted-foreground">账户：{totpSetup.issuer}:{totpSetup.account}</p>
                <code className="block break-all rounded bg-card p-2 text-xs">{totpSetup.secret}</code>
                <Button size="small" icon={<Copy size={13} />} onClick={() => { void copyText(totpSetup.secret).then(ok => setCopiedSecret(ok ? '已复制密钥' : '请手动复制')) }}>{copiedSecret || '复制密钥'}</Button>
              </div>
            </div>
            <form onSubmit={event => { event.preventDefault(); if (!locked) enableTotp.mutate() }} className="space-y-3">
              <div className="field"><Label htmlFor="totp-verify-code">验证器 6 位动态码</Label><Input id="totp-verify-code" className="max-w-56" inputMode="numeric" autoComplete="one-time-code" required pattern="[0-9]{6}" value={totpCode} onChange={event => setTotpCode(event.target.value)} /></div>
              {enableTotp.error && <Alert type="error" title={enableTotp.error.message} showIcon />}
              <div className="flex flex-wrap gap-2"><Button htmlType="submit" type="primary" loading={enableTotp.isPending} disabled={locked}>验证并开启两步验证</Button>
                <Button disabled={enableTotp.isPending} onClick={cancelSetup}>取消</Button></div>
            </form>
          </div> : <form onSubmit={event => { event.preventDefault(); if (!locked) setupTotp.mutate() }} className="space-y-3">
            <div className="field"><Label htmlFor="totp-setup-pwd">确认当前密码以生成绑定密钥</Label><Input id="totp-setup-pwd" type="password" autoComplete="current-password" required value={totpPassword} onChange={event => setTotpPassword(event.target.value)} /></div>
            {setupTotp.error && <Alert type="error" title={setupTotp.error.message} showIcon />}
            <Button htmlType="submit" type="primary" icon={<ShieldCheck size={15} />} loading={setupTotp.isPending} disabled={locked}>生成 TOTP 绑定二维码</Button>
          </form> : <>
            <dl>
              <KeyValue label="剩余恢复码">{sec.recovery_remaining} 个</KeyValue>
              {sec.updated_at && <KeyValue label="最近变更">{formatTime(sec.updated_at, true)}</KeyValue>}
            </dl>
            <form onSubmit={event => { event.preventDefault(); if (!locked) disableTotp.mutate() }} className="space-y-3 border-t pt-4">
              <p className="text-xs text-muted-foreground">停用或换绑设备时，请验证当前密码与动态码（或恢复码）。</p>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="field"><Label htmlFor="totp-disable-pwd">当前密码</Label><Input id="totp-disable-pwd" type="password" autoComplete="current-password" required value={disablePwd} onChange={event => setDisablePwd(event.target.value)} /></div>
                <div className="field"><Label htmlFor="totp-disable-code">动态码 / 恢复码</Label><Input id="totp-disable-code" required autoComplete="one-time-code" placeholder="6 位动态码或恢复码" value={disableCode} onChange={event => setDisableCode(event.target.value)} /></div>
              </div>
              {disableTotp.error && <Alert type="error" title={disableTotp.error.message} showIcon />}
              <Button htmlType="submit" danger icon={<ShieldOff size={15} />} loading={disableTotp.isPending} disabled={locked}>停用两步验证</Button>
            </form>
          </>}
        </div>
      </section>
    </div>}
    <Modal open={confirmRevoke} title="注销其他活动会话？" width={425} okText="注销其他会话" cancelText="取消"
      mask={{ closable: false }} keyboard={!revokeOthers.isPending} closable={!revokeOthers.isPending} confirmLoading={revokeOthers.isPending}
      okButtonProps={{ danger: true, disabled: locked || sec?.other_sessions === 0 }} cancelButtonProps={{ disabled: revokeOthers.isPending }}
      onCancel={() => { if (!revokeOthers.isPending) setConfirmRevoke(false) }} onOk={() => { if (!locked) revokeOthers.mutate() }}>
      <p className="mb-3 text-sm text-muted-foreground">当前浏览器仍保持登录。其他设备需要重新登录。</p>
      {revokeOthers.error && <Alert type="error" title={revokeOthers.error.message} showIcon />}
    </Modal>
  </>
}

function ThemeSample({ mode }: { mode: 'light' | 'dark' | 'system' }) {
  const variants = mode === 'system' ? ['light', 'dark'] as const : [mode]
  return <span className="theme-sample" aria-hidden="true">
    {variants.map(variant => {
      const p = palette[variant]
      return <span className="theme-sample-window" key={variant} style={{ background: p.background, borderColor: p.border }}>
        <i style={{ background: p.sidebar }} />
        <span><b style={{ background: p.primary }} /><em style={{ background: p.card, borderColor: p.border }} /></span>
      </span>
    })}
  </span>
}

function PreferencesSettings() {
  const { theme, setTheme } = useTheme()
  const { preference, label, setPreference } = useTimezone()
  return <div className="grid items-start gap-4 xl:grid-cols-2">
    <section className="panel" aria-label="界面外观与时区">
      <SettingsHeader title="界面外观与时区" description="偏好只存于当前浏览器，不影响节点月账期。" />
      <div className="p-4 sm:p-5">
        <div className="theme-options" role="group" aria-label="主题偏好">
          {([{ id: 'light', name: '浅色', icon: Sun }, { id: 'dark', name: '深色', icon: Moon }, { id: 'system', name: '跟随系统', icon: Monitor }] as const).map(({ id, name, icon: Icon }) =>
            <button key={id} type="button" aria-pressed={theme === id} onClick={() => setTheme(id)}>
              <ThemeSample mode={id} />
              <span className="theme-option-label"><Icon aria-hidden="true" size={14} />{name}</span>
            </button>)}
        </div>
        <dl className="mt-4">
          <KeyValue label="界面语言">简体中文</KeyValue>
          <KeyValue label="显示时区"><div className="min-w-0 max-w-xs"><FilterSelect label="界面显示时区" value={preference} onChange={setPreference} options={TIMEZONE_OPTIONS.map(option => ({ value: option.value, label: option.label }))} /></div></KeyValue>
        </dl>
      </div>
    </section>
    <section className="panel" aria-label="当前环境">
      <SettingsHeader title="当前环境" description="这里仅调整显示方式，运行配置在对应业务页面管理。" />
      <div className="p-4 sm:p-5">
        <dl>
          <KeyValue label="数据来源">{isDemo ? '本地演示数据' : '管理 API'}</KeyValue>
          <KeyValue label="统计更新">实时流 SSE 推送 · 健康状态每 15 秒刷新</KeyValue>
          <KeyValue label="时间显示">{label}</KeyValue>
        </dl>
        <div className="flex flex-wrap gap-x-4 gap-y-2 border-t pt-3 text-xs text-primary">
          <Link to="/nodes" search={{}} className="inline-flex items-center gap-1 hover:underline">节点配置与检查<ArrowUpRight size={13} /></Link>
          <Link to="/usage" search={{}} className="inline-flex items-center gap-1 hover:underline">流量与采样质量<ArrowUpRight size={13} /></Link>
          <Link to="/operations" search={{}} className="inline-flex items-center gap-1 hover:underline">授权执行进度<ArrowUpRight size={13} /></Link>
        </div>
      </div>
    </section>
  </div>
}

function NotificationSettingsEditor({ data }: { data: Schema['NotificationSettings'] }) {
  const client = useQueryClient()
  const [enabled, setEnabled] = useState(data.enabled)
  const [format, setFormat] = useState<Schema['NotificationSettings']['format']>(data.format)
  const [urlInput, setUrlInput] = useState('')
  const [clearUrl, setClearUrl] = useState(false)
  const [chatId, setChatId] = useState(data.chat_id)
  const [secretInput, setSecretInput] = useState('')
  const [clearSecret, setClearSecret] = useState(false)
  const [naming, setNaming] = useState<Schema['NotificationSettings']['subscription_naming']>(data.subscription_naming)
  const [saveNotice, setSaveNotice] = useState('')
  const [testResult, setTestResult] = useState<Schema['NotificationTestResult'] | null>(null)

  const saveMutation = useMutation({
    mutationFn: () => api.saveNotificationSettings({
      enabled,
      format,
      ...(clearUrl ? { clear_url: true } : urlInput.trim() ? { url: urlInput.trim() } : {}),
      chat_id: chatId.trim(),
      ...(clearSecret ? { clear_secret: true } : secretInput ? { secret: secretInput } : {}),
      subscription_naming: naming,
    }, crypto.randomUUID()),
    onSuccess: async saved => {
      setUrlInput('')
      setClearUrl(false)
      setSecretInput('')
      setClearSecret(false)
      setEnabled(saved.enabled)
      setFormat(saved.format)
      setChatId(saved.chat_id)
      setNaming(saved.subscription_naming)
      setSaveNotice('设置已保存；若更改了订阅节点命名方式，活跃用户订阅已在后台自动刷新。')
      toast.success('通知与订阅设置已保存')
      setTestResult(null)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['notification-settings'] }),
        client.invalidateQueries({ queryKey: ['system-health'] }),
      ])
    },
  })

  const testMutation = useMutation({
    mutationFn: () => api.testNotificationSettings(crypto.randomUUID()),
    onSuccess: res => {
      setTestResult(res)
      if (res.delivered) toast.success(res.message)
      else toast.warning(res.message)
    },
  })

  const urlPlaceholder = format === 'telegram'
    ? 'https://api.telegram.org/bot<TOKEN>/sendMessage'
    : format === 'bark'
      ? 'https://api.day.app/<YOUR_KEY>/'
      : format === 'slack'
        ? 'https://hooks.slack.com/services/...'
        : 'https://example.com/webhook/sbctl'

  const sourceLabel = data.source === 'panel' ? '控制台加密保存' : data.source === 'config' ? '来自配置文件' : '尚未配置'
  const busy = saveMutation.isPending || testMutation.isPending
  const canTest = data.enabled && data.has_url && !urlInput.trim() && !clearUrl

  return <div className="grid items-start gap-4 xl:grid-cols-2">
    <section className="panel" aria-label="告警推送通道">
      <SettingsHeader
        title="告警推送通道"
        description="节点离线、证书临期、用户配额耗尽等告警实时推送。地址与密钥均经主密钥加密存储。"
        action={<Tag color={data.enabled ? 'success' : 'default'} className="!m-0">{data.enabled ? '已开启' : '未开启'} · {sourceLabel}</Tag>}
      />
      <form className="space-y-4 p-4 sm:p-5" onSubmit={e => { e.preventDefault(); setSaveNotice(''); saveMutation.mutate() }}>
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-muted/20 px-3.5 py-2.5">
          <div>
            <div className="text-sm font-medium">启用告警推送</div>
            <p className="text-xs text-muted-foreground">关闭后暂停发送告警，但保留已填写的推送地址配置。</p>
          </div>
          <Switch aria-label="启用告警推送" checked={enabled} disabled={busy} onChange={checked => { setEnabled(checked); setSaveNotice('') }} />
        </div>

        <div className="field">
          <Label>通知格式</Label>
          <Segmented
            block
            disabled={busy}
            value={format}
            onChange={v => { setFormat(v as Schema['NotificationSettings']['format']); setSaveNotice('') }}
            options={[
              { label: 'Telegram', value: 'telegram' },
              { label: 'Bark', value: 'bark' },
              { label: 'Slack', value: 'slack' },
              { label: 'JSON Webhook', value: 'json' },
            ]}
          />
        </div>

        <div className="field">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor="notif-url">HTTPS 接收地址</Label>
            {data.has_url && !clearUrl && (
              <Space size={6}>
                <code className="text-xs text-muted-foreground">{data.url_masked}</code>
                <Button size="small" type="link" danger disabled={busy} onClick={() => { setClearUrl(true); setEnabled(false); setUrlInput('') }}>清空地址</Button>
              </Space>
            )}
            {clearUrl && <Button size="small" type="link" disabled={busy} onClick={() => setClearUrl(false)}>撤销清空</Button>}
          </div>
          <AntInput
            id="notif-url"
            type="url"
            autoComplete="off"
            disabled={busy || clearUrl}
            placeholder={data.has_url && !clearUrl ? '留空保持已保存地址；输入新 HTTPS 地址以替换' : urlPlaceholder}
            value={urlInput}
            onChange={e => { setUrlInput(e.target.value); setSaveNotice('') }}
          />
          {format === 'telegram' && <p className="text-xs text-muted-foreground">向 @BotFather 获取 Token 后填入 <code>https://api.telegram.org/bot&lt;TOKEN&gt;/sendMessage</code>。</p>}
        </div>

        {format === 'telegram' && (
          <div className="field">
            <Label htmlFor="notif-chat-id">Telegram Chat ID</Label>
            <AntInput
              id="notif-chat-id"
              autoComplete="off"
              disabled={busy}
              placeholder="例如：123456789 或群组 -1001234567890"
              value={chatId}
              onChange={e => { setChatId(e.target.value); setSaveNotice('') }}
            />
          </div>
        )}

        <div className="field">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor="notif-secret">HMAC-SHA256 签名密钥 <span className="font-normal text-muted-foreground">可选</span></Label>
            {data.has_secret && !clearSecret && (
              <Space size={6}>
                <Tag className="!m-0">已设置密钥</Tag>
                <Button size="small" type="link" danger disabled={busy} onClick={() => { setClearSecret(true); setSecretInput('') }}>清除</Button>
              </Space>
            )}
            {clearSecret && <Button size="small" type="link" disabled={busy} onClick={() => setClearSecret(false)}>撤销清除</Button>}
          </div>
          <AntInput.Password
            id="notif-secret"
            autoComplete="new-password"
            disabled={busy || clearSecret}
            placeholder={data.has_secret && !clearSecret ? '留空保持已保存密钥' : '可选，发送时附加 X-Sbctl-Signature 请求头'}
            value={secretInput}
            onChange={e => { setSecretInput(e.target.value); setSaveNotice('') }}
          />
        </div>

        {saveMutation.error && <Alert type="error" showIcon title={saveMutation.error.message} />}
        {saveNotice && <Alert type="success" role="status" showIcon title={saveNotice} />}
        {testMutation.error && <Alert type="error" showIcon title={testMutation.error.message} />}
        {testResult && <Alert type={testResult.delivered ? 'success' : 'warning'} role="status" showIcon title={testResult.message} />}

        <Space wrap>
          <Button htmlType="submit" type="primary" loading={saveMutation.isPending} disabled={busy}>保存配置</Button>
          <Button
            icon={<Send size={14} />}
            loading={testMutation.isPending}
            disabled={busy || !canTest}
            title={!canTest ? '请先启用并保存配置后再发送测试通知' : undefined}
            onClick={() => { setTestResult(null); testMutation.reset(); testMutation.mutate() }}
          >发送测试通知</Button>
        </Space>
      </form>
    </section>

    <section className="panel" aria-label="订阅节点命名方式">
      <SettingsHeader
        title="订阅节点命名方式"
        description="控制客户端订阅列表中节点的默认名称格式（单节点自定义路由名称优先级更高）。"
      />
      <div className="space-y-4 p-4 sm:p-5">
        <Segmented
          block
          disabled={busy}
          value={naming}
          onChange={v => { setNaming(v as Schema['NotificationSettings']['subscription_naming']); setSaveNotice('') }}
          options={[
            { label: '按节点 ID（兼容默认）', value: 'node_id' },
            { label: '按友好节点名称', value: 'node_name' },
          ]}
        />
        <div className="rounded-lg border bg-muted/20 p-3.5 space-y-2 text-xs">
          <div className="font-medium text-foreground">客户端显示效果预览</div>
          <Space wrap size={[8, 8]}>
            <Tag color="blue" className="!m-0">{naming === 'node_name' ? '香港 01 · AnyTLS' : 'node_hk-ANYTLS'}</Tag>
            <Tag color="cyan" className="!m-0">{naming === 'node_name' ? '东京 02 · VLESS-IPv4' : 'node_jp-VLESS-IPv4'}</Tag>
            <Tag color="geekblue" className="!m-0">{naming === 'node_name' ? '东京 02 · VLESS-IPv6' : 'node_jp-VLESS-IPv6'}</Tag>
          </Space>
          <p className="text-muted-foreground leading-5">
            切换并点击保存后，系统将自动重新生成所有活跃用户的 Surge / Mihomo / sing-box / V2Ray 订阅文件。
          </p>
        </div>
        <Button type="primary" loading={saveMutation.isPending} disabled={busy || naming === data.subscription_naming} onClick={() => { setSaveNotice(''); saveMutation.mutate() }}>
          应用订阅命名方式
        </Button>
        {data.updated_at && <p className="text-xs text-muted-foreground">最近保存：{formatTime(data.updated_at, true)}</p>}
      </div>
    </section>
  </div>
}

function NotificationSettingsPanel() {
  const query = useQuery({ queryKey: ['notification-settings'], queryFn: ({ signal }) => api.notificationSettings(signal) })
  if (!query.data) return <section className="panel"><DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /></section>
  return <>
    {query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
    <NotificationSettingsEditor data={query.data} />
  </>
}

export function SettingsPage() {
  const { settings_view: view = 'health' } = useSearch({ strict: false })
  const adminId = useQuery<Schema['Session']>({ queryKey: ['session'], queryFn: skipToken, enabled: false }).data?.admin_id ?? ''
  // Only keep one-time recovery codes in the current settings route. They are
  // never written to storage or rendered on other settings views.
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null)

  return <>
    <PageHeader title="系统与安全" description="查看主控状态、通知与订阅策略、备份和管理员账号。" />
    <nav aria-label="设置分类" className="mb-4 grid grid-cols-2 gap-1 rounded-lg border bg-card p-1 sm:inline-grid sm:grid-cols-5">
      {settingsViews.map(({ id, title, icon: Icon }) => <Link key={id} to="/settings" search={{ settings_view: id }} activeOptions={{ exact: true, includeSearch: true }} resetScroll={false}
        aria-current={view === id ? 'page' : false}
        className={`flex min-h-10 items-center justify-center gap-1.5 rounded-md px-3 py-1 text-sm font-medium ${view === id ? 'bg-accent text-primary' : 'text-muted-foreground hover:bg-muted hover:text-foreground'}`}>
        <Icon size={15} aria-hidden />{title}
      </Link>)}
    </nav>
    {view === 'notifications' ? <NotificationSettingsPanel />
      : view === 'security' ? <SecuritySettings recoveryCodes={recoveryCodes} setRecoveryCodes={setRecoveryCodes} />
      : view === 'preferences' ? <PreferencesSettings /> : <SystemMaintenance key={adminId} view={view} adminId={adminId} />}
  </>
}
