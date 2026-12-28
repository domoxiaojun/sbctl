import { useState, type ReactNode } from 'react'
import { Alert, Button, Collapse, Popconfirm, Segmented, Space } from 'antd'
import { useIsMutating, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Clock, Database, Download, HardDriveDownload, Info, RefreshCw, ShieldCheck, Trash2 } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState, KeyValue, StaleErrorBanner } from '@/components/business/common'
import { IpGeoSettingsCard } from '@/components/business/ip-geo-settings-card'
import { NodeFailoverCard } from '@/components/business/node-failover-card'
import { RemoteBackupCard } from '@/components/business/remote-backup-card'
import { SystemUpgradePanel } from '@/components/business/system-upgrade-panel'
import { formatBytes, formatTime } from '@/lib/format'
import { canRetryBackup, clearPendingBackup, submitBackup, usePendingBackup } from '@/lib/backup-request'
import { knownCount, restorePoint, restorePointHours } from '@/lib/operations-attention'
import { toast } from '@/lib/toast'

export function SettingsHeader({ title, description, action }: { title: string; description: string; action?: ReactNode }) {
  return <header className="flex flex-wrap items-start justify-between gap-3 border-b px-5 py-4 sm:flex-nowrap sm:px-6">
    <div className="min-w-0 flex-1"><h2>{title}</h2><p className="mt-1 text-xs leading-5 text-muted-foreground">{description}</p></div>
    {action && <div className="shrink-0 pt-0.5">{action}</div>}
  </header>
}

function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '未知'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days} 天 ${hours} 小时`
  if (hours > 0) return `${hours} 小时 ${mins} 分钟`
  return mins > 0 ? `${mins} 分钟` : `${Math.floor(seconds)} 秒`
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

export function SystemMaintenance({ view, adminId }: { view: 'health' | 'backup'; adminId: string }) {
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
  const currentRetention = h?.storage.connection_retention_days ?? 90
  const [selectedRetention, setSelectedRetention] = useState<number | null>(null)
  const effectiveRetention = selectedRetention ?? currentRetention
  const [storageNotice, setStorageNotice] = useState('')
  const retentionMutation = useMutation({
    mutationFn: (days: number) => api.updateStorageRetention({ connection_retention_days: days }, crypto.randomUUID()),
    onSuccess: async res => {
      setSelectedRetention(res.connection_retention_days)
      setStorageNotice(`已将连接明细留存期更新为 ${res.connection_retention_days} 天，清理 ${res.deleted_connections.toLocaleString()} 条过期记录（traffic.db：${formatBytes(String(res.traffic_db_bytes_before))} → ${formatBytes(String(res.traffic_db_bytes_after))}）。`)
      toast.success(`连接留存期已更新为 ${res.connection_retention_days} 天`)
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
    onError: err => toast.error(err.message),
  })
  const compactMutation = useMutation({
    mutationFn: () => api.compactStorage(crypto.randomUUID()),
    onSuccess: async res => {
      setStorageNotice(`空间压缩完成：清理 ${res.deleted_connections.toLocaleString()} 条过期连接（traffic.db：${formatBytes(String(res.traffic_db_bytes_before))} → ${formatBytes(String(res.traffic_db_bytes_after))}）。`)
      toast.success('已完成数据库空间清理与压缩')
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
    onError: err => toast.error(err.message),
  })
  const storageBusy = retentionMutation.isPending || compactMutation.isPending
  const currentPolicy = h?.backup_policy ?? { interval_hours: 0 as const, keep_count: 14 }
  const [policyInterval, setPolicyInterval] = useState<0 | 12 | 24 | 168 | null>(null)
  const [policyKeep, setPolicyKeep] = useState<number | null>(null)
  const effectiveInterval = policyInterval ?? currentPolicy.interval_hours
  const effectiveKeep = policyKeep ?? currentPolicy.keep_count
  const [policyNotice, setPolicyNotice] = useState('')
  const [verifyNotice, setVerifyNotice] = useState('')
  const policyMutation = useMutation({
    mutationFn: (vars: Schema['BackupPolicyInput']) => api.updateBackupPolicy(vars, crypto.randomUUID()),
    onSuccess: async res => {
      setPolicyInterval(res.interval_hours)
      setPolicyKeep(res.keep_count)
      const label = res.interval_hours === 0 ? '已关闭自动备份' : res.interval_hours === 12 ? '每 12 小时' : res.interval_hours === 24 ? '每天一次' : '每周一次'
      setPolicyNotice(`已保存备份策略：${label}，保留最近 ${res.keep_count} 份快照。`)
      toast.success('备份策略已保存')
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
    onError: err => toast.error(err.message),
  })
  const verifyMutation = useMutation({
    mutationFn: () => api.verifyBackup({}, crypto.randomUUID()),
    onSuccess: async res => {
      setVerifyNotice(`已完成隔离恢复验证：快照 ${res.snapshot}（耗时 ${res.duration_millis} ms${res.created_new ? '，已自动新建快照' : ''}），主控双库校验通过。`)
      toast.success('隔离恢复验证通过')
      await Promise.all([
        client.invalidateQueries({ queryKey: ['system-health'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
    },
    onError: err => toast.error(err.message),
  })
  const [downloadingName, setDownloadingName] = useState('')
  const deleteBackupMutation = useMutation({
    mutationFn: (name: string) => api.deleteBackup(name),
    onSuccess: async res => {
      toast.success(`已删除备份快照 ${res.name}`)
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
    onError: err => toast.error(err.message),
  })
  const handleDownloadBackup = async (name: string) => {
    setDownloadingName(name)
    try {
      await api.downloadBackup(name)
      toast.success(`已开始下载 ${name}.tar.gz`)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '下载备份失败')
    } finally {
      setDownloadingName('')
    }
  }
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
    {view === 'health' ? <><section className="panel" aria-label="系统健康">
      <SettingsHeader title="系统健康" description="检查数据库、后台任务和 Agent 通道。每 15 秒刷新。" action={refreshAction} />
      {startupError}
      {h && <div className="grid divide-y xl:grid-cols-2 xl:divide-x xl:divide-y-0">
        <dl className="min-w-0 px-4 py-3 sm:px-5">
          <KeyValue label="主控版本"><code>{h.version}</code> · SQLite {h.sqlite} ({h.journal.toUpperCase()})</KeyValue>
          <KeyValue label="运行时长">{formatUptime(h.uptime_seconds)}</KeyValue>
          <KeyValue label="后台 Worker"><span className={h.worker_running && h.worker_alive ? 'text-success' : 'text-warning'}>{h.worker_running ? (h.worker_alive ? '运行正常' : '心跳超期') : '未启动'}</span>{h.worker_last_beat && <span className="block text-xs text-muted-foreground">最近心跳 {formatTime(h.worker_last_beat, true)}</span>}</KeyValue>
          <KeyValue label="数据库占用">
            <span className="block tabular-nums">control.db {formatBytes(String(h.storage.control_db_bytes))}</span>
            <span className="block tabular-nums">
              traffic.db {formatBytes(String(h.storage.traffic_db_bytes))}
              {h.storage.traffic_connections_count !== undefined && ` · ${h.storage.traffic_connections_count.toLocaleString()} 条连接`}
            </span>
            {h.storage.backup_total_bytes !== undefined && h.storage.backup_total_bytes > 0 && (
              <span className="block text-xs text-muted-foreground tabular-nums">备份总占用 {formatBytes(String(h.storage.backup_total_bytes))}</span>
            )}
          </KeyValue>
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
      {h && (
        <div className="border-t px-4 py-4 sm:px-5 space-y-3" aria-label="存储留存与空间维护">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h3 className="flex items-center gap-1.5 text-sm font-semibold">
                <Database size={14} className="text-primary" />
                <span>流量库留存策略与空间压缩</span>
              </h3>
              <p className="mt-0.5 text-xs text-muted-foreground">
                当前连接明细保留 <strong className="text-foreground tabular-nums">{currentRetention}</strong> 天，调整后立即清理超期记录并回收 SQLite 空闲页。
              </p>
            </div>
            <Space wrap size={8}>
              <Segmented
                size="small"
                aria-label="连接明细留存天数"
                disabled={storageBusy}
                value={[7, 30, 60, 90, 180].includes(effectiveRetention) ? effectiveRetention : 90}
                onChange={v => { setSelectedRetention(Number(v)); setStorageNotice('') }}
                options={[
                  { label: '7 天', value: 7 },
                  { label: '30 天', value: 30 },
                  { label: '60 天', value: 60 },
                  { label: '90 天', value: 90 },
                  { label: '180 天', value: 180 },
                ]}
              />
              <Button
                size="small"
                type="primary"
                loading={retentionMutation.isPending}
                disabled={storageBusy || effectiveRetention === currentRetention}
                onClick={() => retentionMutation.mutate(effectiveRetention)}
              >
                应用留存期
              </Button>
              <Button
                size="small"
                loading={compactMutation.isPending}
                disabled={storageBusy}
                onClick={() => compactMutation.mutate()}
              >
                清理并压缩空间
              </Button>
            </Space>
          </div>
          {(retentionMutation.error || compactMutation.error) && (
            <Alert type="error" showIcon title={(retentionMutation.error ?? compactMutation.error)?.message} />
          )}
          {storageNotice && <Alert type="success" role="status" showIcon title={storageNotice} />}
        </div>
      )}
    </section>
    {view === 'health' && <>
      <SystemUpgradePanel />
      <NodeFailoverCard />
      <IpGeoSettingsCard />
    </>}
    </> : <><section className="panel" aria-label="主控一致性备份">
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
        <section aria-label="自动定时备份策略" className="rounded-lg border bg-muted/15 px-3.5 py-3 space-y-2.5">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div>
              <h3 className="flex items-center gap-1.5 text-sm font-semibold">
                <Clock size={14} className="text-primary" />
                <span>自动定时备份与轮转</span>
              </h3>
              <p className="mt-0.5 text-xs text-muted-foreground">
                由主控后台 Worker 自动执行双库快照并按份数轮转清理，免配置宿主机 cron。
              </p>
            </div>
            <Button
              size="small"
              type="primary"
              loading={policyMutation.isPending}
              disabled={locked || policyMutation.isPending || (effectiveInterval === currentPolicy.interval_hours && effectiveKeep === currentPolicy.keep_count)}
              onClick={() => { setPolicyNotice(''); policyMutation.mutate({ interval_hours: effectiveInterval, keep_count: effectiveKeep }) }}
            >
              保存策略
            </Button>
          </div>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-muted-foreground">执行周期</span>
              <Segmented
                size="small"
                aria-label="自动备份执行周期"
                disabled={locked || policyMutation.isPending}
                value={effectiveInterval}
                onChange={v => { setPolicyInterval(Number(v) as 0 | 12 | 24 | 168); setPolicyNotice('') }}
                options={[
                  { label: '关闭', value: 0 },
                  { label: '每 12 小时', value: 12 },
                  { label: '每天', value: 24 },
                  { label: '每周', value: 168 },
                ]}
              />
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-muted-foreground">保留份数</span>
              <Segmented
                size="small"
                aria-label="备份保留份数"
                disabled={locked || policyMutation.isPending}
                value={[3, 7, 14, 30].includes(effectiveKeep) ? effectiveKeep : 14}
                onChange={v => { setPolicyKeep(Number(v)); setPolicyNotice('') }}
                options={[
                  { label: '3 份', value: 3 },
                  { label: '7 份', value: 7 },
                  { label: '14 份', value: 14 },
                  { label: '30 份', value: 30 },
                ]}
              />
            </div>
          </div>
          {(currentPolicy.last_auto_backup_at || currentPolicy.next_auto_backup_at) && (
            <p className="text-xs text-muted-foreground tabular-nums">
              {currentPolicy.last_auto_backup_at && <>最近自动备份：{formatTime(currentPolicy.last_auto_backup_at, true)}</>}
              {currentPolicy.last_auto_backup_at && currentPolicy.next_auto_backup_at && ' · '}
              {currentPolicy.next_auto_backup_at && <>下次预计：{formatTime(currentPolicy.next_auto_backup_at, true)}</>}
            </p>
          )}
          {currentPolicy.last_auto_error && <Alert type="warning" showIcon title={`上次自动备份异常：${currentPolicy.last_auto_error}`} />}
          {policyMutation.error && <Alert type="error" showIcon title={policyMutation.error.message} />}
          {policyNotice && <Alert type="success" role="status" showIcon title={policyNotice} />}
        </section>
        <section aria-label="隔离恢复验证" className="rounded-lg border bg-muted/20 px-3.5 py-3 space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="flex items-center gap-1.5 text-sm font-semibold">
              <ShieldCheck size={14} className="text-primary" />
              <span>隔离恢复验证</span>
            </h3>
            <Button
              size="small"
              icon={<ShieldCheck size={13} />}
              loading={verifyMutation.isPending}
              disabled={locked || busy || verifyMutation.isPending}
              onClick={() => { setVerifyNotice(''); verifyMutation.mutate() }}
            >
              {verifyMutation.isPending ? '正在隔离验证…' : '一键验证恢复点'}
            </Button>
          </div>
          {restore.state === 'verified' || restore.state === 'old' ? <div className="space-y-1 text-xs">
            <p>已验证备份的数据时间：<time dateTime={restore.backupAt}>{formatTime(restore.backupAt, true)}</time></p>
            <p>校验完成时间：<time dateTime={restore.verifiedAt}>{formatTime(restore.verifiedAt, true)}</time></p>
            {restore.state === 'old' && <p className="text-warning">已验证的备份超过建议的 {restorePointHours} 小时恢复点窗口，可直接点击右上角「一键验证恢复点」。</p>}
          </div> : <p className="text-xs text-warning">{operational ? restoreLabel : '尚未执行隔离恢复验证，点击右上角「一键验证恢复点」即可通过主控 API 完成验证'}。</p>}
          {verifyMutation.error && <Alert type="error" showIcon title={verifyMutation.error.message} />}
          {verifyNotice && <Alert type="success" role="status" showIcon title={verifyNotice} />}
          <p className="text-xs leading-5 text-muted-foreground">主控会在隔离临时目录还原最新完整快照并校验双库就绪状态，完成后自动清理临时文件并写回签名回执，全程无需 SSH 登录宿主机。</p>
          <Collapse
            size="small"
            ghost
            className="mt-1"
            items={[{
              key: 'verify-guide',
              label: <span className="text-xs font-medium text-primary">如何验证恢复点？</span>,
              children: <div className="space-y-1 text-xs leading-5">
                <p>推荐直接点击上方「一键验证恢复点」通过主控 API 完成隔离校验。如需在宿主机命令行或异地演练环境手动验证，可执行：</p>
                <code className="my-1 block break-all rounded bg-muted px-2 py-1">sudo bash /opt/sbctl/backup-docker.sh --verify</code>
                <p>这会另建快照并在隔离目录还原、检查双库，通过后按保留策略轮转。完成后刷新此页，核对数据时间与校验时间。</p>
              </div>,
            }]}
          />
        </section>
        {h.backups.length === 0 ? <p className="py-2 text-sm text-muted-foreground">未读取到备份记录。若已有备份，请核对目录挂载、权限和主密钥。</p> : <>
          <p className="text-xs text-muted-foreground">最近 {Math.min(6, h.backups.length)} 份 · 可恢复性以完整校验和隔离演练为准。</p>
          <ul className="divide-y rounded-md border">
            {h.backups.slice(0, 10).map(item => <li key={item.name} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5 text-xs">
              <div className="min-w-0">
                <strong className="break-all font-mono text-foreground">{item.name}</strong>
                <p className="mt-1 text-muted-foreground">审计序 #{item.audit_sequence} · v{item.version} · {formatBytes(String(item.size_bytes))} · {formatTime(item.created_at, true)}</p>
                {item.incomplete && <p className="mt-1 font-medium text-destructive">文件不完整，无法恢复</p>}
              </div>
              <Space size={6} className="shrink-0">
                <Button
                  size="small"
                  icon={<Download size={12} />}
                  disabled={item.incomplete || !!downloadingName}
                  loading={downloadingName === item.name}
                  onClick={() => { void handleDownloadBackup(item.name) }}
                >
                  下载 .tar.gz
                </Button>
                <Popconfirm
                  title={`删除备份快照 ${item.name}？`}
                  description="删除后无法恢复；当前已验证的恢复点受主控保护，不可误删。"
                  okText="确认删除"
                  cancelText="取消"
                  onConfirm={() => deleteBackupMutation.mutate(item.name)}
                >
                  <Button
                    size="small"
                    danger
                    icon={<Trash2 size={12} />}
                    loading={deleteBackupMutation.isPending && deleteBackupMutation.variables === item.name}
                  >
                    删除
                  </Button>
                </Popconfirm>
              </Space>
            </li>)}
          </ul>
        </>}
        <p className="flex items-start gap-2 text-xs text-muted-foreground"><Info size={14} className="shrink-0" />恢复时需要另行保管的主密钥。请在隔离环境验证，勿覆盖正在使用的数据目录。</p>
      </div>}
    </section>
    <RemoteBackupCard />
    </>}
  </>
}
