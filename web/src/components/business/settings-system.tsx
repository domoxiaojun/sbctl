import { useState, type ReactNode } from 'react'
import { Alert, Button, Collapse, Popconfirm, Segmented, Space } from 'antd'
import { useIsMutating, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { IconClock, IconDownload, IconInfo, IconRefresh, IconShield, IconStorage, IconTrash } from '@/components/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState, KeyValue, StaleErrorBanner } from '@/components/business/common'
import { IpGeoSettingsCard } from '@/components/business/ip-geo-settings-card'
import { NodeFailoverCard } from '@/components/business/node-failover-card'
import { RemoteBackupCard } from '@/components/business/remote-backup-card'
import { SystemUpgradePanel } from '@/components/business/system-upgrade-panel'
import { formatBytes, formatTime, formatUptime, generateIdempotencyKey } from '@/lib/format'
import { useI18n } from '@/lib/i18n'
import { canRetryBackup, clearPendingBackup, submitBackup, usePendingBackup } from '@/lib/backup-request'
import { knownCount, restorePoint, restorePointHours } from '@/lib/operations-attention'
import { toast } from '@/lib/toast'

export function SettingsHeader({ title, description, action }: { title: string; description: string; action?: ReactNode }) {
  return <header className="panel-header-band flex flex-wrap items-center justify-between gap-2.5 px-4 py-3.5 sm:flex-nowrap sm:gap-3 sm:px-6 sm:py-4">
    <div className="min-w-0 flex-1">
      <h2>{title}</h2>
      <p className="mt-0.5 text-xs leading-5 text-muted-foreground">{description}</p>
    </div>
    {action && <div className="shrink-0 flex flex-wrap items-center gap-2">{action}</div>}
  </header>
}

function QueueMetric({ queue }: { queue: Schema['SystemQueueHealth'] | null }) {
  if (!queue || !knownCount(queue.pending)) return <>读取不可用</>
  if (queue.pending === 0) return <>无待处理</>
  return <><span className="tabular-nums">{queue.pending} 项</span>
    <span className="block text-xs text-muted-foreground">{knownCount(queue.oldest_seconds)
      ? `最久等待 ${formatUptime(queue.oldest_seconds, '未知')}` : '最久等待时间未知'}</span></>
}

const subscriptionStorageLabel = {
  readable: '订阅文件校验正常',
  empty: '暂无已发布订阅文件',
  unavailable: '订阅存储不可读或文件校验失败',
  unknown: '读取不可用',
} satisfies Record<Schema['SystemOperationalHealth']['subscription_store']['state'], string>

export function SystemMaintenance({ view, adminId }: { view: 'health' | 'backup'; adminId: string }) {
  const { m } = useI18n()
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
    mutationFn: (days: number) => api.updateStorageRetention({ connection_retention_days: days }, generateIdempotencyKey()),
    onSuccess: async res => {
      setSelectedRetention(null)
      setStorageNotice(`已将连接明细留存期更新为 ${res.connection_retention_days} 天，清理 ${res.deleted_connections.toLocaleString()} 条过期记录（traffic.db：${formatBytes(String(res.traffic_db_bytes_before))} → ${formatBytes(String(res.traffic_db_bytes_after))}）。`)
      toast.success(`连接留存期已更新为 ${res.connection_retention_days} 天`)
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
    onError: err => toast.error(err.message),
  })
  const compactMutation = useMutation({
    mutationFn: () => api.compactStorage(generateIdempotencyKey()),
    onSuccess: async res => {
      setStorageNotice(`空间压缩完成：清理 ${res.deleted_connections.toLocaleString()} 条过期连接（traffic.db：${formatBytes(String(res.traffic_db_bytes_before))} → ${formatBytes(String(res.traffic_db_bytes_after))}）。`)
      toast.success('已完成数据库空间清理与压缩')
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
    onError: err => toast.error(err.message),
  })
  const storageBusy = retentionMutation.isPending || compactMutation.isPending
  const currentPolicy = h?.backup_policy ?? { interval_hours: 0 as const, keep_count: 14 }
  const normalizedInterval: 0 | 12 | 24 | 168 = [0, 12, 24, 168].includes(Number(currentPolicy.interval_hours))
    ? (Number(currentPolicy.interval_hours) as 0 | 12 | 24 | 168)
    : 0
  const normalizedKeep = typeof currentPolicy.keep_count === 'number' && Number.isFinite(currentPolicy.keep_count) && currentPolicy.keep_count > 0
    ? currentPolicy.keep_count
    : 14
  const [policyInterval, setPolicyInterval] = useState<0 | 12 | 24 | 168 | null>(null)
  const [policyKeep, setPolicyKeep] = useState<number | null>(null)
  const effectiveInterval = policyInterval ?? normalizedInterval
  const effectiveKeep = policyKeep ?? normalizedKeep
  const [policyNotice, setPolicyNotice] = useState('')
  const [verifyNotice, setVerifyNotice] = useState('')
  const [showAllBackups, setShowAllBackups] = useState(false)
  const policyMutation = useMutation({
    mutationFn: (vars: Schema['BackupPolicyInput']) => api.updateBackupPolicy(vars, generateIdempotencyKey()),
    onSuccess: async res => {
      setPolicyInterval(null)
      setPolicyKeep(null)
      const label = res.interval_hours === 0 ? '已关闭自动备份' : res.interval_hours === 12 ? '每 12 小时' : res.interval_hours === 24 ? '每天一次' : '每周一次'
      setPolicyNotice(`已保存备份策略：${label}，保留最近 ${res.keep_count} 份快照。`)
      toast.success('备份策略已保存')
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
    onError: err => toast.error(err.message),
  })
  const verifyMutation = useMutation({
    mutationFn: (snapshot?: string) => api.verifyBackup(snapshot ? { snapshot } : {}, generateIdempotencyKey()),
    onSuccess: async res => {
      setVerifyNotice(`已完成恢复测试：备份 ${res.snapshot}（耗时 ${res.duration_millis} ms${res.created_new ? '，已自动新建备份' : ''}），配置库与流量库校验通过。`)
      toast.success(`恢复测试通过（${res.snapshot}）`)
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
  // Split lock so a full backup disk only blocks creating new backups and never blocks adjusting retention/deleting old snapshots.
  const baseLocked = !h || !!health.error || health.isPaused || !adminId
  const backupCreateLocked = baseLocked || available === 0 || !!expired
  const retentionPresetValues = [7, 30, 60, 90, 180]
  const retentionOptions = (retentionPresetValues.includes(effectiveRetention)
    ? retentionPresetValues
    : [...retentionPresetValues, effectiveRetention].sort((a, b) => a - b)
  ).map(d => ({ label: `${d} 天`, value: d }))
  const keepPresetValues = [3, 7, 14, 30]
  const keepOptions = (keepPresetValues.includes(effectiveKeep)
    ? keepPresetValues
    : [...keepPresetValues, effectiveKeep].sort((a, b) => a - b)
  ).map(n => ({ label: `${n} 份`, value: n }))
  const receipt = backup.data
  const listed = receipt && h?.backups.find(item => item.path === receipt.directory)
  const checked = listed?.incomplete === false && !health.error && !health.isPaused
  const restore = restorePoint(operational, health.dataUpdatedAt)
  const restoreLabel = 'backupAt' in restore ? formatTime(restore.backupAt, true)
    : restore.state === 'unverified' ? '尚未执行恢复测试' : '暂无已验证的恢复记录'
  const refresh = () => { void health.refetch() }
  const refreshAction = <Button icon={<IconRefresh size={14} />} size="small" loading={health.isFetching} onClick={refresh}>{m.common.refresh}</Button>
  const startupError = !h && <DataState loading={health.isPending} error={health.error} retry={refresh} />
  return <>
    {h && health.error && <StaleErrorBanner error={health.error} onRetry={refresh} />}
    {view === 'health' ? <><section className="panel" aria-label={m.settings.healthTitle}>
      <SettingsHeader title={m.settings.healthTitle} description={m.settings.healthDesc} action={refreshAction} />
      {startupError}
      {h && <>
        <div className="grid grid-cols-2 gap-2.5 bg-[var(--surface-well)] p-3 sm:gap-3 sm:p-5 xl:grid-cols-4 border-b border-[var(--soft-border)] text-xs">
          <div className="kpi-tile px-3.5 py-3 sm:px-4 sm:py-3.5 space-y-1.5 min-w-0" data-accent="primary">
            <div className="text-[11px] font-medium text-muted-foreground">主控版本与运行时长</div>
            <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 tabular-nums">
              <strong className="text-base font-bold text-foreground">v{h.version}</strong>
              <span className="text-muted-foreground">{formatUptime(h.uptime_seconds, '未知')}</span>
            </div>
            <div className="text-[11px] text-muted-foreground tabular-nums">SQLite {h.sqlite} ({h.journal.toUpperCase()}) · {h.counts.nodes} 节点 / {h.counts.users} 用户</div>
          </div>
          <div className="kpi-tile px-3.5 py-3 sm:px-4 sm:py-3.5 space-y-1.5 min-w-0" data-accent={h.worker_running && h.worker_alive ? 'emerald' : 'amber'}>
            <div className="text-[11px] font-medium text-muted-foreground">后台任务进程</div>
            <div className="flex items-center gap-2">
              <span className="status-dot" data-tone={h.worker_running && h.worker_alive ? 'ok' : 'warn'} />
              <strong className={`text-sm font-bold ${h.worker_running && h.worker_alive ? 'text-success' : 'text-warning'}`}>
                {h.worker_running ? (h.worker_alive ? '运行正常' : '心跳超期') : '未启动'}
              </strong>
            </div>
            <div className="text-[11px] text-muted-foreground tabular-nums">
              {h.worker_last_beat ? `最近心跳 ${formatTime(h.worker_last_beat, true)}` : '暂无心跳记录'}
            </div>
          </div>
          <div className="kpi-tile px-3.5 py-3 sm:px-4 sm:py-3.5 space-y-1.5 min-w-0" data-accent="cyan">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[11px] font-medium text-muted-foreground">Agent 通道</span>
              {h.agents.online < h.agents.total && <Link to="/nodes" search={{}} className="text-[11px] text-primary hover:underline">核对</Link>}
            </div>
            <div className="flex items-baseline gap-1.5 tabular-nums">
              <strong className="text-base font-bold text-foreground">{h.agents.online}</strong>
              <span className="text-muted-foreground">/ {h.agents.total} 在线</span>
            </div>
            <div className="text-[11px] text-muted-foreground tabular-nums">离线 {h.agents.offline} · 待登记 {h.agents.unregistered}</div>
          </div>
          <div className="kpi-tile px-3.5 py-3 sm:px-4 sm:py-3.5 space-y-1.5 min-w-0" data-accent={h.open_alerts > 0 ? 'amber' : 'slate'}>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[11px] font-medium text-muted-foreground">存储与告警</span>
              <Link to="/alerts" search={{ status: 'open' }} className="text-[11px] text-primary hover:underline">{h.open_alerts} 条告警</Link>
            </div>
            <div className="text-base font-bold text-foreground tabular-nums">
              {formatBytes(String(h.storage.control_db_bytes + h.storage.traffic_db_bytes))}
            </div>
            <div className="text-[11px] text-muted-foreground tabular-nums truncate" title={`control.db ${formatBytes(String(h.storage.control_db_bytes))} · traffic.db ${formatBytes(String(h.storage.traffic_db_bytes))}`}>
              control {formatBytes(String(h.storage.control_db_bytes))} · traffic {formatBytes(String(h.storage.traffic_db_bytes))}
            </div>
          </div>
        </div>
        {operational && <div className="grid divide-y xl:grid-cols-2 xl:divide-x xl:divide-y-0 border-b border-[var(--soft-border)]">
          <dl className="min-w-0 px-4 py-3 sm:px-6">
            <KeyValue label="数据盘剩余">
              <span className="block text-xs leading-5 text-muted-foreground">按各目录所在文件系统显示。</span>
              {([['control', '主控库'], ['traffic', '流量库'], ['backup', '备份']] as const).map(([name, label]) => {
                const value = operational.disk_available_bytes?.[name]
                return <span key={name} className="block tabular-nums">{label} {knownCount(value) ? formatBytes(String(value)) : '未知'}</span>
              })}
            </KeyValue>
            <KeyValue label="最近验证的恢复点">
              <Link to="/settings" search={{ settings_view: 'backup' }} className="text-primary hover:underline">{restoreLabel}</Link>
              {restore.state === 'old' && <span className="block text-xs text-warning">备份已超建议的 {restorePointHours} 小时窗口</span>}
            </KeyValue>
            <KeyValue label="告警推送">
              <Link to="/settings" search={{ settings_view: 'notifications' }} className="text-primary hover:underline">
                {h.alert_webhook.configured ? `已启用 · 待发 ${h.alert_webhook.pending} / 重试 ${h.alert_webhook.retrying}` : '未启用 · 前往配置'}
              </Link>
            </KeyValue>
          </dl>
          <dl className="min-w-0 px-4 py-3 sm:px-6">
            <KeyValue label="变更下发队列"><QueueMetric queue={operational.lifecycle} /></KeyValue>
            <KeyValue label="授权撤销队列"><QueueMetric queue={operational.revoke} /></KeyValue>
            <KeyValue label="订阅发布队列"><QueueMetric queue={operational.publication} /></KeyValue>
            <KeyValue label="本地订阅存储">
              {operational.subscription_store.state === 'readable' && !operational.subscription_store.sampled
                ? '尚未抽检订阅文件' : subscriptionStorageLabel[operational.subscription_store.state] ?? '读取不可用'}
              {operational.subscription_store.state === 'unavailable' &&
                <span className="block text-xs text-warning">请检查发布目录的挂载、读写权限及最近发布记录。</span>}
            </KeyValue>
          </dl>
        </div>}
      </>}
      {h && (
        <div className="px-6 py-4 space-y-3" aria-label="存储留存与空间维护">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0">
              <h3 className="flex items-center gap-2 text-sm font-semibold">
                <IconStorage size={15} className="text-primary shrink-0" />
                <span>流量库留存与空间清理</span>
              </h3>
              <p className="mt-0.5 text-xs text-muted-foreground">
                连接明细保留 <strong className="text-foreground tabular-nums">{currentRetention}</strong> 天，调整后立即清理过期记录并回收空闲页。
              </p>
            </div>
            <Space wrap size={8} align="center">
              <Segmented
                size="small"
                aria-label="连接明细留存天数"
                disabled={storageBusy}
                value={effectiveRetention}
                onChange={v => { setSelectedRetention(Number(v)); setStorageNotice('') }}
                options={retentionOptions}
              />
              {effectiveRetention < currentRetention ? (
                <Popconfirm
                  title={`确认将留存期缩短为 ${effectiveRetention} 天？`}
                  description={`将立即永久删除 ${effectiveRetention} 天以前的历史连接明细（当前保留 ${currentRetention} 天），不可恢复。`}
                  okText="确认缩短并清理"
                  cancelText="取消"
                  onConfirm={() => retentionMutation.mutate(effectiveRetention)}
                >
                  <Button
                    size="small"
                    type="primary"
                    loading={retentionMutation.isPending}
                    disabled={storageBusy}
                  >
                    应用
                  </Button>
                </Popconfirm>
              ) : (
                <Button
                  size="small"
                  type="primary"
                  loading={retentionMutation.isPending}
                  disabled={storageBusy || effectiveRetention === currentRetention}
                  onClick={() => retentionMutation.mutate(effectiveRetention)}
                >
                  应用
                </Button>
              )}
              <Button
                size="small"
                loading={compactMutation.isPending}
                disabled={storageBusy}
                onClick={() => compactMutation.mutate()}
              >
                清理压缩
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
    </> : <><section className="panel" aria-label="系统备份">
      <SettingsHeader title="系统备份" description="打包当前系统配置与流量数据，支持定时备份与恢复测试。"
        action={<Button type="primary" size="small" icon={<IconDownload size={14} />} disabled={backupCreateLocked || busy} loading={busy}
          onClick={() => { if (!backupCreateLocked && !busy) backup.mutate() }}>
          {busy ? '正在创建备份…' : pending ? '重试上次备份' : '立即创建备份'}
        </Button>} />
      {startupError}
      {h && <div className="divide-y divide-[var(--soft-border)]">
        {(pending && !busy || backup.error || (receipt && !busy) || available === 0) && (
          <div className="space-y-3 px-4 py-3.5 sm:px-6">
            {pending && !busy ? <Alert type="warning" showIcon title="上次备份结果尚未确认" description={<div className="space-y-1.5 text-sm">
              {backup.error && <p>{backup.error.message}</p>}
              <p>请求时间：{formatTime(new Date(pending.startedAt).toISOString(), true)}。请先刷新列表，核对目录和创建时间。</p>
              <p>{expired ? '已超过 24 小时重试窗口或设备时间异常，请人工核对。' : '24 小时内可用原请求标识重试。'}</p>
              <Button size="small" disabled={!!health.error || health.isPaused} onClick={() => { clearPendingBackup(pending); backup.reset() }}>已确认，清除提示</Button>
            </div>} /> : backup.error && <Alert type="error" title={backup.error.message} showIcon />}
            {receipt && !busy && <Alert role="status" type={checked ? 'success' : 'warning'} showIcon
              title={checked ? '已创建系统备份' : '已提交备份，文件状态待核对'}
              description={<div className="text-xs leading-5">
                <code className="break-all">{receipt.directory}</code> · {formatTime(receipt.created_at, true)}
                <p>{health.error ? '最新清单刷新失败，请重新读取。' : !listed ? '最近清单中未找到此目录，请检查挂载和保留策略。'
                  : listed.incomplete ? '文件不完整，无法恢复，请检查备份盘空间。'
                    : checked ? '文件完整性初检通过，建议执行恢复测试确认可用性。' : '尚未确认校验结果，请刷新核对。'}</p>
              </div>} />}
            {available === 0 && <Alert type="warning" showIcon title="备份盘可用空间为 0 B" description="已暂停创建新备份。请释放磁盘空间后刷新。" />}
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-2 bg-[var(--surface-well)] px-4 py-2.5 text-xs text-muted-foreground sm:px-6">
          <span className="min-w-0">备份目录：<code className="break-all text-foreground/85">{h.backup_dir}</code>
            {operational && <span className="ml-3">可用空间：{knownCount(available) ? formatBytes(String(available)) : '未知'}</span>}
          </span>
          {refreshAction}
        </div>

        <section aria-label="自动定时备份策略" className="space-y-3 px-4 py-4 sm:px-6">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div>
              <h3 className="flex items-center gap-2 text-sm font-semibold">
                <IconClock size={14} className="text-primary" />
                <span>定时备份与轮转</span>
              </h3>
              <p className="mt-0.5 text-xs text-muted-foreground">
                按周期自动备份并清理旧文件，无需在服务器额外配置定时任务。
              </p>
            </div>
            <Button
              size="small"
              type="primary"
              loading={policyMutation.isPending}
              disabled={baseLocked || policyMutation.isPending || (effectiveInterval === normalizedInterval && effectiveKeep === normalizedKeep)}
              onClick={() => { setPolicyNotice(''); policyMutation.mutate({ interval_hours: effectiveInterval, keep_count: effectiveKeep }) }}
            >
              保存策略
            </Button>
          </div>
          <div className="flex flex-wrap items-center gap-x-5 gap-y-2.5 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-muted-foreground">执行周期</span>
              <Segmented
                size="small"
                aria-label="自动备份执行周期"
                disabled={baseLocked || policyMutation.isPending}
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
                disabled={baseLocked || policyMutation.isPending}
                value={effectiveKeep}
                onChange={v => { setPolicyKeep(Number(v)); setPolicyNotice('') }}
                options={keepOptions}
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

        <section aria-label="备份恢复测试" className="space-y-2.5 px-4 py-4 sm:px-6">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="flex items-center gap-2 text-sm font-semibold">
              <IconShield size={14} className="text-primary" />
              <span>恢复测试</span>
            </h3>
            <Button
              size="small"
              icon={<IconShield size={13} />}
              loading={verifyMutation.isPending && !verifyMutation.variables}
              disabled={baseLocked || busy || verifyMutation.isPending}
              onClick={() => { setVerifyNotice(''); verifyMutation.mutate(undefined) }}
            >
              {verifyMutation.isPending && !verifyMutation.variables ? '正在测试…' : '执行恢复测试'}
            </Button>
          </div>
          {restore.state === 'verified' || restore.state === 'old' ? <div className="space-y-1 text-xs">
            <p>已验证备份的数据时间：<time dateTime={restore.backupAt}>{formatTime(restore.backupAt, true)}</time></p>
            <p>测试完成时间：<time dateTime={restore.verifiedAt}>{formatTime(restore.verifiedAt, true)}</time></p>
            {restore.state === 'old' && <p className="text-warning">已验证的备份超过建议的 {restorePointHours} 小时窗口，可点击右上角「执行恢复测试」。</p>}
          </div> : <p className="text-xs text-warning">{operational ? restoreLabel : '尚未执行过恢复测试，可点击右上角「执行恢复测试」发起检验'}。</p>}
          {verifyMutation.error && <Alert type="error" showIcon title={verifyMutation.error.message} />}
          {verifyNotice && <Alert type="success" role="status" showIcon title={verifyNotice} />}
          <p className="text-xs leading-5 text-muted-foreground">在临时目录模拟还原最新备份并校验数据完整性，不影响线上运行，完成后自动清理。</p>
          <Collapse
            size="small"
            ghost
            className="mt-1"
            items={[
              {
                key: 'verify-guide',
                label: <span className="text-xs font-medium text-primary">手动命令行验证方式</span>,
                children: <div className="space-y-1 text-xs leading-5">
                  <p>如需在宿主机命令行或异地环境手动验证，可执行：</p>
                  <code className="my-1 block break-all rounded bg-muted px-2 py-1">sudo bash /opt/sbctl/backup-docker.sh --verify</code>
                  <p>该脚本会新建备份并在临时目录还原检查配置库与流量库，完成后刷新本页即可看到校验时间。</p>
                </div>,
              },
              {
                key: 'restore-guide',
                label: <span className="text-xs font-medium text-primary">灾备恢复指引（sbctl restore）</span>,
                children: <div className="space-y-1.5 text-xs leading-5 text-muted-foreground">
                  <p>1. 停止当前主控服务（例如 <code>docker compose stop api worker</code>），确保已另行备好 <code>master.key</code>。</p>
                  <p>2. 解压目标 <code>.tar.gz</code> 备份包并校验后，在宿主机或临时容器内执行还原：</p>
                  <code className="my-1 block break-all rounded bg-muted px-2 py-1 text-foreground">sbctl restore --from /path/to/snapshot_dir --to /var/lib/sbctl --master-key-file /path/to/master.key</code>
                  <p>3. 重新启动主控并检查健康状态、节点列表与用户订阅状态。</p>
                </div>,
              },
            ]}
          />
        </section>

        <div className="space-y-3 px-4 py-4 sm:px-6">
          {h.backups.length === 0 ? <p className="py-1 text-sm text-muted-foreground">未读取到备份记录。若已有备份，请核对目录挂载、权限和主密钥。</p> : <>
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
              <span>
                {showAllBackups || h.backups.length <= 10
                  ? `共 ${h.backups.length} 份本地备份`
                  : `显示最近 10 份（共 ${h.backups.length} 份）`}
              </span>
              {h.backups.length > 10 && (
                <Button size="small" type="link" className="!px-0 !h-auto text-xs" onClick={() => setShowAllBackups(v => !v)}>
                  {showAllBackups ? '仅看最近 10 份' : `展开全部 (${h.backups.length} 份)`}
                </Button>
              )}
            </div>
            <ul className="divide-y divide-[var(--soft-border)] rounded-lg border border-[var(--soft-border)]">
              {(showAllBackups ? h.backups : h.backups.slice(0, 10)).map(item => <li key={item.name} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-xs">
                <div className="min-w-0">
                  <strong className="break-all font-mono text-foreground">{item.name}</strong>
                  <p className="mt-0.5 text-muted-foreground tabular-nums">
                    {item.audit_sequence != null ? `审计序号 #${item.audit_sequence} · ` : ''}
                    {item.version ? `v${item.version} · ` : ''}
                    {formatBytes(String(item.size_bytes))} · {formatTime(item.created_at, true)}
                  </p>
                  {item.incomplete && <p className="mt-1 font-medium text-destructive">文件不完整，无法恢复</p>}
                </div>
                <Space size={6} wrap className="shrink-0">
                  <Button
                    size="small"
                    icon={<IconShield size={12} />}
                    disabled={item.incomplete || baseLocked || busy || verifyMutation.isPending}
                    loading={verifyMutation.isPending && verifyMutation.variables === item.name}
                    onClick={() => { setVerifyNotice(''); verifyMutation.mutate(item.name) }}
                  >
                    恢复测试
                  </Button>
                  <Button
                    size="small"
                    icon={<IconDownload size={12} />}
                    disabled={item.incomplete || !!downloadingName}
                    loading={downloadingName === item.name}
                    onClick={() => { void handleDownloadBackup(item.name) }}
                  >
                    下载
                  </Button>
                  <Popconfirm
                    title={`删除备份 ${item.name}？`}
                    description="删除后无法恢复；当前已验证的恢复点受保护，不可删除。"
                    okText="确认删除"
                    cancelText="取消"
                    onConfirm={() => deleteBackupMutation.mutate(item.name)}
                  >
                    <Button
                      size="small"
                      danger
                      icon={<IconTrash size={12} />}
                      disabled={baseLocked || busy}
                      loading={deleteBackupMutation.isPending && deleteBackupMutation.variables === item.name}
                    >
                      删除
                    </Button>
                  </Popconfirm>
                </Space>
              </li>)}
            </ul>
          </>}
          <p className="flex items-start gap-2 text-xs text-muted-foreground"><IconInfo size={14} className="shrink-0 mt-0.5" />恢复时需要另行保管的主密钥（master.key）。请先在隔离环境验证，切勿直接覆盖线上数据目录。</p>
        </div>
      </div>}
    </section>
    <RemoteBackupCard />
    </>}
  </>
}
