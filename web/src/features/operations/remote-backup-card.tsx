import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Input, InputNumber, Segmented, Space, Switch, Tag } from 'antd'
import { CloudDownload, CloudUpload, RefreshCw, Save, ShieldCheck } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState } from '@/shared/ui/common'
import { SettingsHeader } from './settings-header'
import { formatBytes, formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

type Provider = Schema['RemoteBackupSettings']['provider']

function RemoteBackupEditor({ data }: { data: Schema['RemoteBackupSettings'] }) {
  const client = useQueryClient()
  const [provider, setProvider] = useState<Provider>(data.provider)
  const [autoPush, setAutoPush] = useState(data.auto_push)
  const [useNotifTg, setUseNotifTg] = useState(data.use_notification_telegram)
  const [tgChatId, setTgChatId] = useState(data.telegram_chat_id)
  const [tgToken, setTgToken] = useState('')
  const [clearTgToken, setClearTgToken] = useState(false)
  const [webdavUrl, setWebdavUrl] = useState(data.webdav_url)
  const [webdavUser, setWebdavUser] = useState(data.webdav_username)
  const [webdavPass, setWebdavPass] = useState('')
  const [clearWebdavPass, setClearWebdavPass] = useState(false)
  const [s3Endpoint, setS3Endpoint] = useState(data.s3_endpoint)
  const [s3Region, setS3Region] = useState(data.s3_region || 'auto')
  const [s3Bucket, setS3Bucket] = useState(data.s3_bucket)
  const [s3Prefix, setS3Prefix] = useState(data.s3_prefix || 'sbctl-backups/')
  const [s3AccessKey, setS3AccessKey] = useState(data.s3_access_key)
  const [s3SecretKey, setS3SecretKey] = useState('')
  const [clearS3Secret, setClearS3Secret] = useState(false)
  const [keepRemote, setKeepRemote] = useState(data.keep_remote)
  const [syncResult, setSyncResult] = useState<Schema['RemoteBackupSyncResult'] | null>(null)
  const [pullResult, setPullResult] = useState<Schema['RemoteBackupPullResult'] | null>(null)

  const canBrowseRemote = data.enabled && (data.provider === 's3' || data.provider === 'webdav')
  const remoteListQuery = useQuery({
    queryKey: ['remote-backup-snapshots', data.provider],
    queryFn: ({ signal }) => api.remoteBackupSnapshots(signal),
    enabled: canBrowseRemote,
    retry: false,
  })

  const pullMutation = useMutation({
    mutationFn: ({ fileName, verify }: { fileName: string; verify: boolean }) =>
      api.pullRemoteBackupSnapshot({ file_name: fileName, verify }, generateIdempotencyKey()),
    onSuccess: async res => {
      setPullResult(res)
      toast.success(res.verified ? `已拉回并校验快照 ${res.snapshot}` : `已拉回快照 ${res.snapshot} 至本地目录`)
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
    onError: err => toast.error(err.message),
  })

  const saveMutation = useMutation({
    mutationFn: () => api.saveRemoteBackupSettings({
      enabled: provider !== 'none',
      provider,
      auto_push: autoPush,
      ...(provider === 'telegram' ? {
        use_notification_telegram: useNotifTg,
        telegram_chat_id: tgChatId.trim(),
        ...(clearTgToken ? { clear_telegram_token: true } : tgToken.trim() ? { telegram_token: tgToken.trim() } : {}),
      } : {}),
      ...(provider === 'webdav' ? {
        webdav_url: webdavUrl.trim(),
        webdav_username: webdavUser.trim(),
        ...(clearWebdavPass ? { clear_webdav_password: true } : webdavPass ? { webdav_password: webdavPass } : {}),
      } : {}),
      ...(provider === 's3' ? {
        s3_endpoint: s3Endpoint.trim(),
        s3_region: s3Region.trim() || 'auto',
        s3_bucket: s3Bucket.trim(),
        s3_prefix: s3Prefix.trim(),
        s3_access_key: s3AccessKey.trim(),
        ...(clearS3Secret ? { clear_s3_secret_key: true } : s3SecretKey ? { s3_secret_key: s3SecretKey } : {}),
      } : {}),
      keep_remote: keepRemote,
    }, generateIdempotencyKey()),
    onSuccess: async saved => {
      setProvider(saved.provider)
      setAutoPush(saved.auto_push)
      setUseNotifTg(saved.use_notification_telegram)
      setTgChatId(saved.telegram_chat_id)
      setWebdavUrl(saved.webdav_url)
      setWebdavUser(saved.webdav_username)
      setS3Endpoint(saved.s3_endpoint)
      setS3Region(saved.s3_region || 'auto')
      setS3Bucket(saved.s3_bucket)
      setS3Prefix(saved.s3_prefix || 'sbctl-backups/')
      setS3AccessKey(saved.s3_access_key)
      setKeepRemote(saved.keep_remote)
      setTgToken('')
      setClearTgToken(false)
      setWebdavPass('')
      setClearWebdavPass(false)
      setS3SecretKey('')
      setClearS3Secret(false)
      setSyncResult(null)
      toast.success('异地容灾备份配置已保存')
      client.setQueryData(['remote-backup-settings'], saved)
    },
    onError: err => toast.error(err.message),
  })

  const syncMutation = useMutation({
    mutationFn: () => api.syncRemoteBackup({}, generateIdempotencyKey()),
    onSuccess: async res => {
      setSyncResult(res)
      toast.success(res.message)
      await client.invalidateQueries({ queryKey: ['remote-backup-settings'] })
    },
    onError: err => toast.error(err.message),
  })

  const busy = saveMutation.isPending || syncMutation.isPending || pullMutation.isPending
  const isDirty =
    provider !== data.provider ||
    autoPush !== data.auto_push ||
    useNotifTg !== data.use_notification_telegram ||
    tgChatId.trim() !== (data.telegram_chat_id ?? '').trim() ||
    Boolean(tgToken.trim()) ||
    clearTgToken ||
    webdavUrl.trim() !== (data.webdav_url ?? '').trim() ||
    webdavUser.trim() !== (data.webdav_username ?? '').trim() ||
    Boolean(webdavPass) ||
    clearWebdavPass ||
    s3Endpoint.trim() !== (data.s3_endpoint ?? '').trim() ||
    (s3Region.trim() || 'auto') !== (data.s3_region || 'auto') ||
    s3Bucket.trim() !== (data.s3_bucket ?? '').trim() ||
    s3Prefix.trim() !== (data.s3_prefix || 'sbctl-backups/').trim() ||
    s3AccessKey.trim() !== (data.s3_access_key ?? '').trim() ||
    Boolean(s3SecretKey) ||
    clearS3Secret ||
    keepRemote !== data.keep_remote

  return (
    <section className="panel mt-4" aria-label="异地自动备份">
      <SettingsHeader
        title="异地自动备份"
        description="将加密备份包（.tar.gz）自动推送到 Telegram、WebDAV 或 S3 / Cloudflare R2，防止单机故障导致数据丢失。"
        action={
          <Space size={8}>
            <Button
              size="small"
              icon={<CloudUpload size={13} />}
              loading={syncMutation.isPending}
              disabled={busy || !data.enabled || isDirty}
              title={isDirty ? '存在未保存修改，请先保存异地配置后再推送' : undefined}
              onClick={() => { setSyncResult(null); syncMutation.mutate() }}
            >
              立即推送最新快照
            </Button>
            <Button
              size="small"
              type="primary"
              icon={<Save size={13} />}
              loading={saveMutation.isPending}
              disabled={busy}
              onClick={() => saveMutation.mutate()}
            >
              {isDirty ? '保存异地变更' : '保存异地配置'}
            </Button>
          </Space>
        }
      />
      <div className="space-y-4 p-4 sm:p-5 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <Segmented
            size="small"
            disabled={busy}
            value={provider}
            onChange={v => {
              setProvider(v as Provider)
              setTgToken('')
              setWebdavPass('')
              setS3SecretKey('')
              setClearTgToken(false)
              setClearWebdavPass(false)
              setClearS3Secret(false)
            }}
            options={[
              { label: '关闭', value: 'none' },
              { label: 'Telegram 文件推送', value: 'telegram' },
              { label: 'WebDAV', value: 'webdav' },
              { label: 'S3 / Cloudflare R2', value: 's3' },
            ]}
          />
          {provider !== 'none' && (
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <Switch size="small" checked={autoPush} disabled={busy} onChange={setAutoPush} />
              <span>每次创建/定时备份后自动推送</span>
            </label>
          )}
        </div>

        {provider === 'telegram' && (
          <div className="space-y-3 rounded-lg border bg-muted/15 p-3.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <div className="text-sm font-medium text-foreground">直接复用「通知与订阅」已配置的 Telegram Bot</div>
                <p className="text-xs text-muted-foreground">复用已保存的 Telegram 通知凭据，将加密 .tar.gz 备份发送至同一 Chat ID（单文件上限 49 MiB，恢复仍需另行保管 master.key）。</p>
              </div>
              <Switch size="small" checked={useNotifTg} disabled={busy} onChange={setUseNotifTg} />
            </div>
            {!useNotifTg && (
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <div className="flex items-center justify-between gap-2">
                    <label className="text-muted-foreground block" htmlFor="rem-tg-token">独立 Telegram Bot Token</label>
                    {data.has_telegram_token && !clearTgToken && (
                      <Button size="small" type="link" danger disabled={busy} className="h-auto p-0 text-xs" onClick={() => { setClearTgToken(true); setTgToken('') }}>清除已存</Button>
                    )}
                    {clearTgToken && (
                      <Button size="small" type="link" disabled={busy} className="h-auto p-0 text-xs" onClick={() => setClearTgToken(false)}>撤销清除</Button>
                    )}
                  </div>
                  <Input.Password id="rem-tg-token" size="small" disabled={busy || clearTgToken} placeholder={data.has_telegram_token && !clearTgToken ? '已保存（留空保持不变）' : '123456789:AAH...'} value={tgToken} onChange={e => setTgToken(e.target.value)} />
                </div>
                <div className="space-y-1">
                  <label className="text-muted-foreground block" htmlFor="rem-tg-chat">目标 Chat ID</label>
                  <Input id="rem-tg-chat" size="small" placeholder="例如：123456789 或群组 -100..." value={tgChatId} onChange={e => setTgChatId(e.target.value)} />
                </div>
              </div>
            )}
          </div>
        )}

        {provider === 'webdav' && (
          <div className="grid gap-3 sm:grid-cols-2 rounded-lg border bg-muted/15 p-3.5">
            <div className="space-y-1 sm:col-span-2">
              <label className="text-muted-foreground block" htmlFor="rem-dav-url">WebDAV 目录 HTTPS 地址</label>
              <Input id="rem-dav-url" size="small" placeholder="https://dav.example.com/remote.php/dav/files/user/sbctl" value={webdavUrl} onChange={e => setWebdavUrl(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-muted-foreground block" htmlFor="rem-dav-user">用户名</label>
              <Input id="rem-dav-user" size="small" value={webdavUser} onChange={e => setWebdavUser(e.target.value)} />
            </div>
            <div className="space-y-1">
              <div className="flex items-center justify-between gap-2">
                <label className="text-muted-foreground block" htmlFor="rem-dav-pass">密码 / 应用专用密码</label>
                {data.has_webdav_password && !clearWebdavPass && (
                  <Button size="small" type="link" danger disabled={busy} className="h-auto p-0 text-xs" onClick={() => { setClearWebdavPass(true); setWebdavPass('') }}>清除已存</Button>
                )}
                {clearWebdavPass && (
                  <Button size="small" type="link" disabled={busy} className="h-auto p-0 text-xs" onClick={() => setClearWebdavPass(false)}>撤销清除</Button>
                )}
              </div>
              <Input.Password id="rem-dav-pass" size="small" disabled={busy || clearWebdavPass} placeholder={data.has_webdav_password && !clearWebdavPass ? '已加密保存（留空保持不变）' : '输入密码'} value={webdavPass} onChange={e => setWebdavPass(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-muted-foreground block" htmlFor="rem-dav-keep">远端保留份数（0 = 不自动清理）</label>
              <InputNumber id="rem-dav-keep" size="small" min={0} max={60} value={keepRemote} onChange={v => setKeepRemote(Number(v ?? 0))} />
            </div>
          </div>
        )}

        {provider === 's3' && (
          <div className="grid gap-3 sm:grid-cols-2 rounded-lg border bg-muted/15 p-3.5">
            <div className="space-y-1">
              <label className="text-muted-foreground block" htmlFor="rem-s3-ep">Endpoint (HTTPS)</label>
              <Input id="rem-s3-ep" size="small" placeholder="https://<account>.r2.cloudflarestorage.com" value={s3Endpoint} onChange={e => setS3Endpoint(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-muted-foreground block" htmlFor="rem-s3-bucket">Bucket 名称</label>
              <Input id="rem-s3-bucket" size="small" placeholder="sbctl-backups" value={s3Bucket} onChange={e => setS3Bucket(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-muted-foreground block" htmlFor="rem-s3-region">Region（R2 填 auto）</label>
              <Input id="rem-s3-region" size="small" placeholder="auto" value={s3Region} onChange={e => setS3Region(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-muted-foreground block" htmlFor="rem-s3-prefix">对象前缀目录</label>
              <Input id="rem-s3-prefix" size="small" placeholder="sbctl-backups/" value={s3Prefix} onChange={e => setS3Prefix(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-muted-foreground block" htmlFor="rem-s3-ak">Access Key ID</label>
              <Input id="rem-s3-ak" size="small" value={s3AccessKey} onChange={e => setS3AccessKey(e.target.value)} />
            </div>
            <div className="space-y-1">
              <div className="flex items-center justify-between gap-2">
                <label className="text-muted-foreground block" htmlFor="rem-s3-sk">Secret Access Key</label>
                {data.has_s3_secret_key && !clearS3Secret && (
                  <Button size="small" type="link" danger disabled={busy} className="h-auto p-0 text-xs" onClick={() => { setClearS3Secret(true); setS3SecretKey('') }}>清除已存</Button>
                )}
                {clearS3Secret && (
                  <Button size="small" type="link" disabled={busy} className="h-auto p-0 text-xs" onClick={() => setClearS3Secret(false)}>撤销清除</Button>
                )}
              </div>
              <Input.Password id="rem-s3-sk" size="small" disabled={busy || clearS3Secret} placeholder={data.has_s3_secret_key && !clearS3Secret ? '已加密保存（留空保持不变）' : '输入 Secret Key'} value={s3SecretKey} onChange={e => setS3SecretKey(e.target.value)} />
            </div>
            <div className="space-y-1">
              <label className="text-muted-foreground block" htmlFor="rem-s3-keep">远端保留份数（0 = 不自动清理）</label>
              <InputNumber id="rem-s3-keep" size="small" min={0} max={60} value={keepRemote} onChange={v => setKeepRemote(Number(v ?? 0))} />
            </div>
          </div>
        )}

        {isDirty && (
          <p role="status" className="text-xs text-warning">异地备份配置有未保存修改，保存后生效。</p>
        )}

        {data.last_sync_at && (
          <div className="flex flex-wrap items-center gap-2 text-muted-foreground">
            <span>最近推送：</span>
            <Tag color={data.last_sync_status === 'ok' ? 'success' : 'error'} className="m-0">
              {data.last_sync_status === 'ok' ? '同步成功' : '同步失败'}
            </Tag>
            <code className="text-foreground">{data.last_sync_snapshot}</code>
            <span>· {formatTime(data.last_sync_at, true)}</span>
            {data.last_sync_error && <span className="text-destructive">· {data.last_sync_error}</span>}
          </div>
        )}

        {saveMutation.error && <Alert type="error" showIcon title={saveMutation.error.message} />}
        {syncMutation.error && <Alert type="error" showIcon title={syncMutation.error.message} />}
        {syncResult && (
          <Alert
            type="success"
            role="status"
            showIcon
            title={syncResult.message}
            description={`大小 ${formatBytes(String(syncResult.size_bytes))} · 目标 ${syncResult.remote_target}`}
          />
        )}

        {canBrowseRemote && (
          <div className="space-y-2.5 rounded-lg border bg-muted/15 p-3.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <div className="text-sm font-medium text-foreground">远端快照清单与拉回</div>
                <p className="text-xs text-muted-foreground">列出 {data.provider.toUpperCase()} 存储中的历史备份压缩包，可直接拉回本地备份目录并执行完整性校验。</p>
              </div>
              <Button
                size="small"
                icon={<RefreshCw size={12} />}
                loading={remoteListQuery.isFetching}
                onClick={() => { void remoteListQuery.refetch() }}
              >
                刷新远端列表
              </Button>
            </div>
            {remoteListQuery.error && <Alert type="warning" showIcon title={remoteListQuery.error.message} />}
            {pullResult && (
              <Alert
                type="success"
                showIcon
                title={`已拉回快照 ${pullResult.snapshot}${pullResult.verified ? '（已完成校验）' : ''}`}
                description={`本地目录：${pullResult.directory} · 大小 ${formatBytes(String(pullResult.size_bytes))}`}
              />
            )}
            {remoteListQuery.data && remoteListQuery.data.items.length === 0 && (
              <p className="text-xs text-muted-foreground">{remoteListQuery.data.message || '远端目录暂无 .tar.gz 备份快照。'}</p>
            )}
            {remoteListQuery.data && remoteListQuery.data.items.length > 0 && (
              <div className="divide-y divide-[var(--soft-border)] rounded-md border bg-card">
                {remoteListQuery.data.items.map(item => (
                  <div key={item.file_name} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
                    <div className="min-w-0">
                      <code className="text-xs font-medium text-foreground">{item.name}</code>
                      <div className="text-xs text-muted-foreground tabular-nums">
                        {formatBytes(String(item.size_bytes))}
                        {item.modified_at ? ` · ${Number.isFinite(Date.parse(item.modified_at)) ? formatTime(item.modified_at, true) : item.modified_at}` : ''}
                      </div>
                    </div>
                    <Space size={6}>
                      <Button
                        size="small"
                        icon={<CloudDownload size={12} />}
                        disabled={busy}
                        loading={pullMutation.isPending && pullMutation.variables?.fileName === item.file_name && !pullMutation.variables?.verify}
                        onClick={() => { setPullResult(null); pullMutation.mutate({ fileName: item.file_name, verify: false }) }}
                      >
                        拉回本地
                      </Button>
                      <Button
                        size="small"
                        type="primary"
                        ghost
                        icon={<ShieldCheck size={12} />}
                        disabled={busy}
                        loading={pullMutation.isPending && pullMutation.variables?.fileName === item.file_name && !!pullMutation.variables?.verify}
                        onClick={() => { setPullResult(null); pullMutation.mutate({ fileName: item.file_name, verify: true }) }}
                      >
                        拉回并校验
                      </Button>
                    </Space>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
    </section>
  )
}

export function RemoteBackupCard() {
  const query = useQuery({
    queryKey: ['remote-backup-settings'],
    queryFn: ({ signal }) => api.remoteBackupSettings(signal),
  })
  if (!query.data) {
    return (
      <section className="panel mt-4" aria-label="异地容灾自动备份">
        <SettingsHeader
          title="异地容灾自动备份"
          description="将加密快照 (.tar.gz) 自动推送到 Telegram 私人对话、WebDAV 或 S3 / Cloudflare R2，主控整机故障亦零丢数据。"
        />
        <div className="p-5">
          <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />
        </div>
      </section>
    )
  }
  return <RemoteBackupEditor data={query.data} />
}
