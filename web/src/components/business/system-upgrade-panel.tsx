import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Collapse, Popconfirm, Segmented, Space, Switch } from 'antd'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState } from '@/components/business/common'
import { SettingsHeader } from '@/components/business/settings-system'
import { IconCheck, IconCopy, IconExternal, IconRefresh, IconShield, IconUpgrade } from '@/components/ui/icons'
import { copyText, formatTime, generateIdempotencyKey } from '@/lib/format'
import { useI18n } from '@/lib/i18n'
import { toast } from '@/lib/toast'

const UPDATER_SETUP_SNIPPET = `# 1. 生成本地通信密钥并写入宿主机 /opt/sbctl/.env
echo "SBCTL_UPDATER_SECRET=$(openssl rand -hex 24)" >> /opt/sbctl/.env

# 2. 启用宿主机回环 systemd updater 服务（主控容器保持只读且不挂载 docker.sock）
sudo install -m 0644 /opt/sbctl/sbctl-updater.service /etc/systemd/system/sbctl-updater.service
sudo systemctl daemon-reload && sudo systemctl enable --now sbctl-updater.service

# 3. 为 api 容器注入回环 updater 地址并重建
docker compose -f /opt/sbctl/compose.yaml -f /opt/sbctl/compose.updater.yaml up -d api`

export function SystemUpgradePanel() {
  const { m } = useI18n()
  const client = useQueryClient()
  const releases = useQuery({
    queryKey: ['system-releases'],
    queryFn: ({ signal }) => api.systemReleases(false, signal),
    staleTime: 60_000,
  })
  const [refreshing, setRefreshing] = useState(false)
  const [enabledDraft, setEnabledDraft] = useState<boolean | null>(null)
  const [intervalDraft, setIntervalDraft] = useState<6 | 12 | 24 | 168 | null>(null)
  const [verifyDraft, setVerifyDraft] = useState<boolean | null>(null)
  const [upgradeResult, setUpgradeResult] = useState<Schema['TriggerUpgradeResult'] | null>(null)

  const data = releases.data
  const curPolicy = data?.policy ?? { enabled: false, check_interval_hours: 24 as const, auto_verify_backup: true }
  const effectiveEnabled = enabledDraft ?? curPolicy.enabled
  const effectiveInterval = intervalDraft ?? curPolicy.check_interval_hours
  const effectiveVerify = verifyDraft ?? curPolicy.auto_verify_backup
  const policyDirty = effectiveEnabled !== curPolicy.enabled || effectiveInterval !== curPolicy.check_interval_hours || effectiveVerify !== curPolicy.auto_verify_backup

  const handleRefresh = async () => {
    setRefreshing(true)
    try {
      const fresh = await api.systemReleases(true)
      client.setQueryData(['system-releases'], fresh)
      toast.success(fresh.update_available ? `发现新版本 v${fresh.latest_version}` : '当前已是最新版本')
    } catch (e) {
      toast.error(e instanceof Error ? e.message : '检查更新失败')
    } finally {
      setRefreshing(false)
    }
  }

  const savePolicy = useMutation({
    mutationFn: () => api.updateUpgradePolicy({
      enabled: effectiveEnabled,
      check_interval_hours: effectiveInterval,
      auto_verify_backup: effectiveVerify,
    }, generateIdempotencyKey()),
    onSuccess: async () => {
      toast.success('自动升级策略已保存')
      setEnabledDraft(null)
      setIntervalDraft(null)
      setVerifyDraft(null)
      await client.invalidateQueries({ queryKey: ['system-releases'] })
    },
    onError: err => toast.error(err.message),
  })

  const triggerUpgrade = useMutation({
    mutationFn: () => api.triggerUpgrade({
      ...(data?.controller_image ? { target_image: data.controller_image } : {}),
      ...(data?.latest_version ? { target_version: data.latest_version } : {}),
      verify_backup: effectiveVerify,
    }, generateIdempotencyKey()),
    onSuccess: async res => {
      setUpgradeResult(res)
      toast.success(`已创建备份 ${res.backup_snapshot} 并开始升级`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['system-releases'] }),
        client.invalidateQueries({ queryKey: ['system-health'] }),
      ])
    },
    onError: err => toast.error(err.message),
  })

  return (
    <section className="panel mt-6" aria-label={m.settings.upgradeTitle}>
      <SettingsHeader
        title={m.settings.upgradeTitle}
        description={m.settings.upgradeDesc}
        action={
          <Space size={8} align="center">
            <Button size="small" icon={<IconRefresh size={13} />} loading={refreshing || releases.isFetching} onClick={() => { void handleRefresh() }}>
              检查更新
            </Button>
            {data?.updater_configured && data.controller_image && (
              <Popconfirm
                title={data.update_available ? `升级主控至 v${data.latest_version}？` : `重新部署 v${data.latest_version ?? data.current_version}？`}
                description="升级前会自动创建并验证备份；若新版本在 45 秒内未就绪，将自动回滚。"
                okText="确认升级"
                cancelText="取消"
                onConfirm={() => triggerUpgrade.mutate()}
              >
                <Button size="small" type="primary" icon={<IconUpgrade size={13} />} loading={triggerUpgrade.isPending}>
                  {data.update_available ? `升级至 v${data.latest_version}` : '重新部署'}
                </Button>
              </Popconfirm>
            )}
          </Space>
        }
      />

      {!data && (releases.isPending || releases.error) && (
        <div className="px-6 py-5">
          <DataState loading={releases.isPending} error={releases.error} retry={() => { void releases.refetch() }} />
        </div>
      )}

      {data && (
        <div className="panel-section-bar text-xs">
          <div className="flex flex-wrap items-center gap-x-5 gap-y-1.5">
            <span className="inline-flex items-center gap-2">
              <span className="text-muted-foreground">当前版本</span>
              <code className="font-medium text-foreground">{data.current_version ? `v${data.current_version}` : '未知'}</code>
            </span>
            <span className="inline-flex items-center gap-2">
              <span className="text-muted-foreground">官方最新</span>
              {data.latest_version ? (
                <span className="inline-flex items-center gap-1.5">
                  <span className="status-dot" data-tone={data.update_available ? 'warn' : 'ok'} />
                  <code className="font-medium text-foreground">v{data.latest_version}</code>
                  <span className={data.update_available ? 'text-warning' : 'text-success'}>
                    {data.update_available ? '可更新' : '最新'}
                  </span>
                </span>
              ) : (
                <span className="text-muted-foreground">不可达</span>
              )}
            </span>
            <span className="inline-flex items-center gap-1.5 text-muted-foreground">
              <span className="status-dot" data-tone={data.updater_configured ? 'ok' : 'idle'} />
              <span>{data.updater_configured ? '本机升级服务已接入' : '本机升级服务未启用'}</span>
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-3 text-muted-foreground tabular-nums">
            <span>检查于 {formatTime(data.checked_at, true)}</span>
            {data.release_url && (
              <a href={data.release_url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-primary hover:underline">
                <span>Release 说明</span>
                <IconExternal size={12} />
              </a>
            )}
          </div>
        </div>
      )}

      <div className="divide-y">
        {(data?.error || upgradeResult) && (
          <div className="space-y-3 px-6 py-4">
            {data?.error && (
              <Alert type="warning" showIcon title="无法访问 GitHub Releases" description={data.error} />
            )}
            {upgradeResult && (
              <Alert
                type="success"
                role="status"
                showIcon
                icon={<IconCheck size={15} />}
                title={upgradeResult.message}
                description={`目标镜像：${upgradeResult.target_image} · 备份快照：${upgradeResult.backup_snapshot}${upgradeResult.verified ? '（已验证）' : ''}`}
              />
            )}
          </div>
        )}

        {data?.controller_image && (
          <div className="grid divide-y sm:grid-cols-2 sm:divide-x sm:divide-y-0 border-b border-[var(--soft-border)] text-xs">
            <div className="px-6 py-4 space-y-1.5 min-w-0">
              <div className="flex items-center justify-between gap-2">
                <span className="font-medium text-foreground">主控镜像摘要</span>
                <Button size="small" type="text" className="!px-1.5 !h-6 text-xs text-muted-foreground hover:text-foreground" icon={<IconCopy size={12} />} onClick={() => { void copyText(data.controller_image!).then(ok => ok && toast.success('已复制主控镜像摘要')) }}>复制</Button>
              </div>
              <code title={data.controller_image} className="block truncate rounded-md bg-muted/40 px-2.5 py-1.5 text-[11px] leading-5 text-muted-foreground">{data.controller_image}</code>
            </div>
            {data.agent_image && (
              <div className="px-6 py-4 space-y-1.5 min-w-0">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-medium text-foreground">节点 Agent 镜像摘要</span>
                  <Button size="small" type="text" className="!px-1.5 !h-6 text-xs text-muted-foreground hover:text-foreground" icon={<IconCopy size={12} />} onClick={() => { void copyText(data.agent_image!).then(ok => ok && toast.success('已复制节点镜像摘要')) }}>复制</Button>
                </div>
                <code title={data.agent_image} className="block truncate rounded-md bg-muted/40 px-2.5 py-1.5 text-[11px] leading-5 text-muted-foreground">{data.agent_image}</code>
              </div>
            )}
          </div>
        )}

        <div className="px-6 py-5 space-y-3.5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0">
              <h3 className="flex items-center gap-2 text-sm font-semibold">
                <IconShield size={14} className="text-primary shrink-0" />
                <span>自动升级策略</span>
              </h3>
              <p className="mt-0.5 text-xs text-muted-foreground">
                按周期检查稳定版，发现更新时自动备份并通过本机 Updater 切换镜像。
              </p>
            </div>
            <Button
              size="small"
              type="primary"
              loading={savePolicy.isPending}
              disabled={!policyDirty || !data}
              onClick={() => savePolicy.mutate()}
            >
              保存策略
            </Button>
          </div>
          <div className="flex flex-wrap items-center gap-x-6 gap-y-2.5">
            <label className={`inline-flex items-center gap-2 ${data?.updater_configured ? 'cursor-pointer' : 'cursor-not-allowed opacity-65'}`}>
              <Switch
                size="small"
                checked={effectiveEnabled}
                disabled={!data?.updater_configured}
                onChange={setEnabledDraft}
              />
              <span className="text-foreground">启用自动升级</span>
              {data && !data.updater_configured && (
                <span className="text-[11px] text-muted-foreground">（需先配置下方本机升级服务）</span>
              )}
            </label>
            <div className={`inline-flex items-center gap-2 ${!effectiveEnabled ? 'opacity-60' : ''}`}>
              <span className="text-muted-foreground">检查间隔</span>
              <Segmented
                size="small"
                disabled={!effectiveEnabled}
                value={effectiveInterval}
                onChange={v => setIntervalDraft(Number(v) as 6 | 12 | 24 | 168)}
                options={[
                  { label: '6 小时', value: 6 },
                  { label: '12 小时', value: 12 },
                  { label: '每天', value: 24 },
                  { label: '每周', value: 168 },
                ]}
              />
            </div>
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <Switch size="small" checked={effectiveVerify} onChange={setVerifyDraft} />
              <span className="text-foreground">升级前强制验证备份</span>
            </label>
          </div>
          {curPolicy.last_upgrade_at && (
            <p className="text-xs text-muted-foreground tabular-nums">
              最近记录：{formatTime(curPolicy.last_upgrade_at, true)} · 目标 <code>{curPolicy.last_upgrade_target || '—'}</code> · 状态 <code>{curPolicy.last_upgrade_status || '—'}</code>
              {curPolicy.last_upgrade_error ? ` · ${curPolicy.last_upgrade_error}` : ''}
            </p>
          )}
        </div>

        {data && !data.updater_configured && (
          <div className="px-6 py-3">
            <Collapse
              size="small"
              ghost
              items={[{
                key: 'updater-setup',
                label: <span className="text-xs font-medium text-primary">启用面板自动升级（配置本机升级服务）</span>,
                children: (
                  <div className="space-y-2.5 pb-2 text-xs leading-5">
                    <p className="text-muted-foreground">
                      主控容器保持只读且不挂载 Docker Socket。如需在控制台直接触发升级，按以下步骤在宿主机启用本机 <code>systemd</code> 升级服务（Updater）：
                    </p>
                    <pre className="rounded-lg border bg-muted/40 p-3 font-mono text-[11px] overflow-x-auto">{UPDATER_SETUP_SNIPPET}</pre>
                    <Button size="small" icon={<IconCopy size={12} />} onClick={() => { void copyText(UPDATER_SETUP_SNIPPET).then(ok => ok && toast.success('已复制部署命令')) }}>复制命令</Button>
                  </div>
                ),
              }]}
            />
          </div>
        )}
      </div>
    </section>
  )
}
