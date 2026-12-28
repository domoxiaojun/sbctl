import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Collapse, Popconfirm, Segmented, Space, Switch, Tag } from 'antd'
import { ArrowUpCircle, CheckCircle2, Copy, ExternalLink, RefreshCw, ShieldCheck } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { SettingsHeader } from '@/components/business/settings-system'
import { copyText, formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

const UPDATER_SETUP_SNIPPET = `# 1. 生成至少 24 位的本地通信密钥并写入主控 .env
echo "SBCTL_UPDATER_SECRET=$(openssl rand -hex 24)" >> /opt/sbctl/ops/controller/.env

# 2. 启用隔离更新 Sidecar（主控 api 容器继续保持只读无 docker.sock，仅回环 updater 可拉取官方固定摘要镜像）
docker compose -f /opt/sbctl/ops/controller/compose.yaml \\
  -f /opt/sbctl/ops/controller/compose.updater.yaml up -d`

export function SystemUpgradePanel() {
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
      toast.success(fresh.update_available ? `发现新版本 v${fresh.latest_version}` : '已完成版本检查')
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
    }, crypto.randomUUID()),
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
    }, crypto.randomUUID()),
    onSuccess: async res => {
      setUpgradeResult(res)
      toast.success(`已创建升级前备份 ${res.backup_snapshot} 并触发安全升级`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['system-releases'] }),
        client.invalidateQueries({ queryKey: ['system-health'] }),
      ])
    },
    onError: err => toast.error(err.message),
  })

  return (
    <section className="panel mt-4" aria-label="版本雷达与自动升级">
      <SettingsHeader
        title="版本雷达与全自动升级"
        description="实时检测官方 GitHub 固定摘要镜像，支持升级前自动双库备份校验、一键零 SSH 升级及健康检查失败自动回滚。"
        action={
          <Space size={8}>
            <Button size="small" icon={<RefreshCw size={13} />} loading={refreshing || releases.isFetching} onClick={() => { void handleRefresh() }}>
              检查新版本
            </Button>
            {data?.updater_configured && data.controller_image && (
              <Popconfirm
                title={data.update_available ? `确认升级主控至 v${data.latest_version}？` : `确认重新部署当前版本 v${data.latest_version ?? data.current_version}？`}
                description="升级前会自动创建双库一致性备份并完成隔离验证；若新版 /readyz 45 秒内未就绪，将自动回滚至原版本。"
                okText="开始安全升级"
                cancelText="取消"
                onConfirm={() => triggerUpgrade.mutate()}
              >
                <Button size="small" type="primary" icon={<ArrowUpCircle size={13} />} loading={triggerUpgrade.isPending}>
                  {data.update_available ? `一键升级至 v${data.latest_version}` : '重新部署固定镜像'}
                </Button>
              </Popconfirm>
            )}
          </Space>
        }
      />
      <div className="space-y-4 p-4 sm:p-5">
        {data && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-muted/15 px-3.5 py-3 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-muted-foreground">当前主控</span>
              <Tag className="!m-0 font-mono">v{data.current_version}</Tag>
              <span className="text-muted-foreground">官方最新</span>
              {data.latest_version ? (
                <Tag color={data.update_available ? 'warning' : 'success'} className="!m-0 font-mono">
                  v{data.latest_version} {data.update_available ? '· 有可用更新' : '· 已是最新'}
                </Tag>
              ) : (
                <Tag className="!m-0">暂不可达</Tag>
              )}
              <Tag color={data.updater_configured ? 'success' : 'default'} className="!m-0">
                {data.updater_configured ? '自动更新守护已接入' : '未接入自动更新守护'}
              </Tag>
            </div>
            <div className="flex flex-wrap items-center gap-3 text-muted-foreground">
              <span>检查于 {formatTime(data.checked_at, true)}</span>
              {data.release_url && (
                <a href={data.release_url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-primary hover:underline">
                  查看 Release 说明 <ExternalLink size={12} />
                </a>
              )}
            </div>
          </div>
        )}

        {data?.error && (
          <Alert type="warning" showIcon title="版本雷达暂无法访问 GitHub Releases" description={data.error} />
        )}

        {upgradeResult && (
          <Alert
            type="success"
            role="status"
            showIcon
            icon={<CheckCircle2 size={16} />}
            title={upgradeResult.message}
            description={`目标镜像：${upgradeResult.target_image} · 升级前备份：${upgradeResult.backup_snapshot}${upgradeResult.verified ? '（已隔离验证）' : ''}`}
          />
        )}

        {data?.controller_image && (
          <div className="grid gap-2.5 sm:grid-cols-2 text-xs">
            <div className="rounded-lg border bg-background px-3 py-2.5 space-y-1">
              <div className="flex items-center justify-between">
                <span className="font-medium text-foreground">官方固定摘要主控镜像</span>
                <Button size="small" type="link" className="!px-1 !h-5 text-xs" icon={<Copy size={12} />} onClick={() => { void copyText(data.controller_image!).then(ok => ok && toast.success('已复制主控镜像摘要')) }}>复制</Button>
              </div>
              <code className="block break-all text-[11px] text-muted-foreground">{data.controller_image}</code>
            </div>
            {data.agent_image && (
              <div className="rounded-lg border bg-background px-3 py-2.5 space-y-1">
                <div className="flex items-center justify-between">
                  <span className="font-medium text-foreground">配套节点 Agent (sing-box) 镜像</span>
                  <Button size="small" type="link" className="!px-1 !h-5 text-xs" icon={<Copy size={12} />} onClick={() => { void copyText(data.agent_image!).then(ok => ok && toast.success('已复制节点镜像摘要')) }}>复制</Button>
                </div>
                <code className="block break-all text-[11px] text-muted-foreground">{data.agent_image}</code>
              </div>
            )}
          </div>
        )}

        <div className="rounded-lg border bg-muted/15 px-3.5 py-3 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="flex items-center gap-1.5 text-sm font-semibold">
                <ShieldCheck size={14} className="text-primary" />
                <span>无人值守自动升级策略</span>
              </h3>
              <p className="mt-0.5 text-xs text-muted-foreground">
                开启后后台 Worker 将按周期巡检官方稳定版；发现更新时自动先备份、再通过回环签名通道热升级并在异常时回滚。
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
          <div className="flex flex-wrap items-center gap-x-5 gap-y-2.5 text-xs">
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <Switch size="small" checked={effectiveEnabled} onChange={setEnabledDraft} />
              <span>启用自动升级</span>
            </label>
            <div className="inline-flex items-center gap-2">
              <span className="text-muted-foreground">检查间隔</span>
              <Segmented
                size="small"
                value={effectiveInterval}
                onChange={v => setIntervalDraft(Number(v) as 6 | 12 | 24 | 168)}
                options={[
                  { label: '每 6 小时', value: 6 },
                  { label: '每 12 小时', value: 12 },
                  { label: '每天', value: 24 },
                  { label: '每周', value: 168 },
                ]}
              />
            </div>
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <Switch size="small" checked={effectiveVerify} onChange={setVerifyDraft} />
              <span>升级前强制隔离恢复验证</span>
            </label>
          </div>
          {curPolicy.last_upgrade_at && (
            <p className="text-xs text-muted-foreground">
              最近一次升级记录：{formatTime(curPolicy.last_upgrade_at, true)} · 目标 <code>{curPolicy.last_upgrade_target || '—'}</code> · 状态 <code>{curPolicy.last_upgrade_status || '—'}</code>
              {curPolicy.last_upgrade_error ? ` · ${curPolicy.last_upgrade_error}` : ''}
            </p>
          )}
        </div>

        {data && !data.updater_configured && (
          <Collapse
            size="small"
            ghost
            items={[{
              key: 'updater-setup',
              label: <span className="text-xs font-medium text-primary">如何开启一键全自动升级（零 Docker 权限暴露）？</span>,
              children: (
                <div className="space-y-2 text-xs leading-5">
                  <p className="text-muted-foreground">
                    主控容器保持只读且不挂载 Docker Socket；如需在面板内一键升级或开启无人值守自动升级，仅需一次性启用随仓库提供的本机回环 <code>updater</code> Sidecar（通过 HMAC-SHA256 双向签名通信）：
                  </p>
                  <pre className="rounded-lg border bg-muted/35 p-3 font-mono text-[11px] overflow-x-auto">{UPDATER_SETUP_SNIPPET}</pre>
                  <Button size="small" icon={<Copy size={12} />} onClick={() => { void copyText(UPDATER_SETUP_SNIPPET).then(ok => ok && toast.success('已复制配置命令')) }}>复制部署命令</Button>
                </div>
              ),
            }]}
          />
        )}
      </div>
    </section>
  )
}
