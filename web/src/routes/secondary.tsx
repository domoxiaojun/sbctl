import { useState, type FormEvent } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Activity, ArrowUpRight, Bell, Check, Copy, HardDriveDownload, Info, KeyRound, LoaderCircle, LogOut, Monitor, Moon, ShieldCheck, ShieldOff, Sun } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { api, isDemo } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { DataState, FilterBar, FilterSelect, KeyValue, PageHeader, Pagination, StaleErrorBanner, useFilters } from '@/components/business/common'
import { StatusBadge } from '@/components/business/status'
import { copyText, formatBytes, formatTime } from '@/lib/format'
import { useTheme } from '@/lib/theme'
import { TIMEZONE_OPTIONS, useTimezone } from '@/lib/timezone'

function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '0 秒'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days} 天 ${hours} 小时`
  if (hours > 0) return `${hours} 小时 ${mins} 分钟`
  return `${Math.max(1, mins)} 分钟`
}

export function AlertsPage() {
  const { filters, update } = useFilters(), client = useQueryClient()
  const [selectedIds, setSelectedIds] = useState<string[]>([])
  const query = useQuery({ queryKey: ['alerts', filters], queryFn: ({ signal }) => api.alerts(filters, signal) })
  const items = query.data?.items ?? []
  const openItems = items.filter(a => a.state === 'open')
  const chosenOpenIds = openItems.filter(a => selectedIds.includes(a.id)).map(a => a.id)

  const invalidateAlerts = async () => {
    await client.invalidateQueries({ queryKey: ['alerts'] })
    await client.invalidateQueries({ queryKey: ['overview'] })
  }
  const ack = useMutation({ mutationFn: (id: string) => api.acknowledge(id, crypto.randomUUID()), onSuccess: invalidateAlerts })
  const ackBatch = useMutation({
    mutationFn: (vars: { alert_ids?: string[]; ack_all?: boolean }) => api.acknowledgeAlertsBatch({ ...vars, reason: vars.ack_all ? '一键批量确认全部未处理告警' : '批量确认所选告警' }, crypto.randomUUID()),
    onSuccess: async () => {
      setSelectedIds([])
      await invalidateAlerts()
    },
  })

  return (
    <>
      <PageHeader eyebrow="ATTENTION CENTER" title="告警中心" description="确认已看到的异常，继续追踪尚未恢复的问题。" />
      {query.data && query.error && <StaleErrorBanner error={query.error} onRetry={() => { void query.refetch() }} />}
      <section className="panel">
        <FilterBar placeholder="搜索告警…" filters={filters} onChange={update} sort={false} statuses={[['open', '待处理'], ['acknowledged', '已确认'], ['resolved', '已恢复']]} />
        <div className="border-t px-5 py-3 flex flex-wrap items-center gap-3">
          <Button
            type="button"
            variant="ghost"
            disabled={!openItems.length}
            onClick={() => setSelectedIds(chosenOpenIds.length === openItems.length ? [] : openItems.map(a => a.id))}
          >
            {chosenOpenIds.length === openItems.length && openItems.length ? '取消本页选择' : '全选本页待处理'}
          </Button>
          {chosenOpenIds.length > 0 && (
            <Button
              type="button"
              variant="outline"
              disabled={ackBatch.isPending}
              onClick={() => ackBatch.mutate({ alert_ids: chosenOpenIds })}
            >
              <Check size={14} />批量确认 ({chosenOpenIds.length})
            </Button>
          )}
          <Button
            type="button"
            variant="outline"
            disabled={ackBatch.isPending || !openItems.length}
            onClick={() => ackBatch.mutate({ ack_all: true })}
          >
            <Check size={14} />全部确认
          </Button>
        </div>
        {(ack.error || ackBatch.error) && <p className="field-error px-5" role="alert">{(ack.error ?? ackBatch.error)?.message}</p>}
        {query.isPending || (!query.data && query.error) ? (
          <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
        ) : (
          <>
            {items.map(alert => (
              <article key={alert.id} className="alert-item">
                {alert.state === 'open' && (
                  <Checkbox
                    aria-label={`选择告警 ${alert.title}`}
                    checked={selectedIds.includes(alert.id)}
                    onCheckedChange={v => setSelectedIds(prev => v === true ? [...prev, alert.id] : prev.filter(x => x !== alert.id))}
                  />
                )}
                <div className={`alert-icon ${alert.severity}`}><Bell size={18} /></div>
                <div className="flex-1 min-w-0">
                  <div className="flex items-center flex-wrap gap-2"><h2>{alert.title}</h2><StatusBadge status={alert.state} /></div>
                  <p>{alert.description}</p>
                  <time>{formatTime(alert.created_at)}</time>
                </div>
                {alert.state === 'open' && <Button variant="outline" disabled={ack.isPending || ackBatch.isPending} onClick={() => ack.mutate(alert.id)}><Check size={15} />确认已看到</Button>}
              </article>
            ))}
            {!items.length && <DataState title="没有匹配的告警" />}
            <Pagination data={query.data!} onChange={update} showPageSize />
          </>
        )}
      </section>
      <div className="notice mt-5"><Info size={16} /><p>确认告警不表示故障已恢复，也不会清除历史统计缺口。</p></div>
    </>
  )
}

export function SettingsPage() {
  const { theme, setTheme } = useTheme()
  const { preference: tzPref, label: tzLabel, setPreference: setTzPref } = useTimezone()
  const client = useQueryClient()
  const healthQuery = useQuery({ queryKey: ['system-health'], queryFn: ({ signal }) => api.systemHealth(signal), refetchInterval: 15_000 })
  const securityQuery = useQuery({ queryKey: ['session-security'], queryFn: ({ signal }) => api.sessionSecurity(signal) })

  const [backupNotice, setBackupNotice] = useState('')
  const backupMutation = useMutation({
    mutationFn: () => api.triggerBackup(crypto.randomUUID()),
    onSuccess: async res => {
      setBackupNotice(`已完成一致性备份：${res.directory}`)
      await client.invalidateQueries({ queryKey: ['system-health'] })
    },
  })

  const [curPwd, setCurPwd] = useState('')
  const [newPwd, setNewPwd] = useState('')
  const [confirmPwd, setConfirmPwd] = useState('')
  const [pwdError, setPwdError] = useState('')
  const [pwdNotice, setPwdNotice] = useState('')
  const changePwdMutation = useMutation({
    mutationFn: () => api.changePassword({ current_password: curPwd, new_password: newPwd }, crypto.randomUUID()),
    onSuccess: async res => {
      setCurPwd('')
      setNewPwd('')
      setConfirmPwd('')
      setPwdError('')
      setPwdNotice(`密码已更新，并注销 ${res.revoked_other_sessions} 个其他设备会话。`)
      await client.invalidateQueries({ queryKey: ['session-security'] })
    },
  })

  const [revokeNotice, setRevokeNotice] = useState('')
  const revokeOthersMutation = useMutation({
    mutationFn: () => api.revokeOtherSessions(crypto.randomUUID()),
    onSuccess: async res => {
      setRevokeNotice(`已注销 ${res.revoked_sessions} 个其他活动会话。`)
      await client.invalidateQueries({ queryKey: ['session-security'] })
    },
  })

  const [totpPassword, setTotpPassword] = useState('')
  const [totpSetup, setTotpSetup] = useState<Schema['TOTPSetupResult'] | null>(null)
  const [totpCode, setTotpCode] = useState('')
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null)
  const [copiedRecovery, setCopiedRecovery] = useState('')
  const [disablePwd, setDisablePwd] = useState('')
  const [disableCode, setDisableCode] = useState('')
  const [totpNotice, setTotpNotice] = useState('')

  const setupTotpMutation = useMutation({
    mutationFn: () => api.setupTotp({ current_password: totpPassword }, crypto.randomUUID()),
    onSuccess: res => {
      setTotpSetup(res)
      setTotpPassword('')
      setTotpNotice('')
    },
  })
  const enableTotpMutation = useMutation({
    mutationFn: () => api.enableTotp({ code: totpCode.trim() }, crypto.randomUUID()),
    onSuccess: async res => {
      setRecoveryCodes(res.recovery_codes)
      setTotpSetup(null)
      setTotpCode('')
      setTotpNotice('两步验证已开启，请立即妥善保存下方一次性恢复码。')
      await client.invalidateQueries({ queryKey: ['session-security'] })
    },
  })
  const disableTotpMutation = useMutation({
    mutationFn: () => api.disableTotp({ current_password: disablePwd, code: disableCode.trim() }, crypto.randomUUID()),
    onSuccess: async () => {
      setDisablePwd('')
      setDisableCode('')
      setRecoveryCodes(null)
      setTotpNotice('两步验证已关闭。')
      await client.invalidateQueries({ queryKey: ['session-security'] })
    },
  })

  const submitPassword = (e: FormEvent) => {
    e.preventDefault()
    setPwdNotice('')
    changePwdMutation.reset()
    if ([...newPwd].length < 12) {
      setPwdError('新密码长度至少 12 个字符。')
      return
    }
    if (newPwd !== confirmPwd) {
      setPwdError('两次输入的新密码不一致。')
      return
    }
    setPwdError('')
    changePwdMutation.mutate()
  }

  const sec = securityQuery.data
  const h = healthQuery.data

  return <>
    <PageHeader eyebrow="SYSTEM & SECURITY" title="系统与安全" description="监控主控运行健康、执行在线一致性备份、维护管理员凭据与界面偏好。" />
    {h && healthQuery.error && <StaleErrorBanner error={healthQuery.error} onRetry={() => { void healthQuery.refetch() }} />}

    <div className="detail-grid mb-5">
      <section className="panel p-6">
        <div className="flex items-center justify-between gap-2">
          <h2>系统健康</h2>
          <Activity size={18} className="text-muted-foreground" />
        </div>
        {healthQuery.isPending || (!h && healthQuery.error) ? (
          <div className="mt-4"><DataState loading={healthQuery.isPending} error={healthQuery.error} retry={() => healthQuery.refetch()} /></div>
        ) : (
          <dl className="mt-5">
            <KeyValue label="主控版本"><code>{h!.version}</code> · SQLite {h!.sqlite} ({h!.journal.toUpperCase()})</KeyValue>
            <KeyValue label="运行时长">{formatUptime(h!.uptime_seconds)}</KeyValue>
            <KeyValue label="后台 Worker">{h!.worker_running ? (h!.worker_alive ? '运行正常' : '心跳超期') : '未启动'}{h!.worker_last_beat ? ` · 最近心跳 ${formatTime(h!.worker_last_beat, true)}` : ''}</KeyValue>
            <KeyValue label="数据规模">{h!.counts.nodes} 节点 · {h!.counts.users} 用户 · {h!.counts.operations} 操作记录</KeyValue>
            <KeyValue label="数据库占用">control.db {formatBytes(String(h!.storage.control_db_bytes))} · traffic.db {formatBytes(String(h!.storage.traffic_db_bytes))}</KeyValue>
            <KeyValue label="Agent 通道">在线 {h!.agents.online} / 总 {h!.agents.total}（离线 {h!.agents.offline} · 待登记 {h!.agents.unregistered}）</KeyValue>
            <KeyValue label="待处理告警">{h!.open_alerts} 条</KeyValue>
            <KeyValue label="告警 Webhook">{h!.alert_webhook.configured ? `已配置 · 待发 ${h!.alert_webhook.pending} / 重试 ${h!.alert_webhook.retrying}` : '未配置（可在 server.toml 开启）'}</KeyValue>
          </dl>
        )}
      </section>

      <section className="panel p-6">
        <div className="flex items-center justify-between gap-2">
          <div>
            <h2>主控一致性备份</h2>
            <p className="text-xs text-muted-foreground mt-1">通过 SQLite 在线快照与密文清单生成一致备份，不含明文节点密码或会话密钥。</p>
          </div>
          <Button variant="outline" disabled={backupMutation.isPending} onClick={() => { setBackupNotice(''); backupMutation.mutate() }}>
            {backupMutation.isPending ? <LoaderCircle size={15} className="animate-spin" /> : <HardDriveDownload size={15} />}
            立即创建备份
          </Button>
        </div>
        {backupNotice && <p role="status" className="text-xs text-primary mt-3">{backupNotice}</p>}
        {backupMutation.error && <p role="alert" className="field-error mt-3">{backupMutation.error.message}</p>}
        {h && (
          <div className="mt-4 space-y-3">
            <div className="text-xs text-muted-foreground">备份目录：<code>{h.backup_dir}</code> · 列表仅初检文件，恢复时校验完整摘要。</div>
            {h.backups.length === 0 ? (
              <p className="text-sm text-muted-foreground">当前目录尚无历史备份记录，点击右上角即可生成第一份一致性备份。</p>
            ) : (
              <ul className="divide-y rounded-lg border">
                {h.backups.slice(0, 6).map(item => (
                  <li key={item.name} className="px-3.5 py-2.5 text-xs flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <strong className="font-mono text-foreground">{item.name}</strong>
                      <span className="text-muted-foreground ml-2">审计序 #{item.audit_sequence} · v{item.version}</span>
                      {item.incomplete && <span className="ml-2 font-medium text-destructive">文件不完整，无法恢复</span>}
                    </div>
                    <div className="text-muted-foreground tabular-nums">
                      {formatBytes(String(item.size_bytes))} · {formatTime(item.created_at, true)}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </section>
    </div>

    <div className="detail-grid mb-5">
      <section className="panel p-6 space-y-5">
        <div className="flex items-center justify-between gap-2">
          <div>
            <h2>管理员密码与会话</h2>
            <p className="text-xs text-muted-foreground mt-1">修改密码时将自动吊销其余浏览器与设备会话。</p>
          </div>
          <KeyRound size={18} className="text-muted-foreground" />
        </div>
        {securityQuery.isPending || (!sec && securityQuery.error) ? (
          <DataState loading={securityQuery.isPending} error={securityQuery.error} retry={() => securityQuery.refetch()} />
        ) : (
          <>
            <dl>
              <KeyValue label="当前管理员">{sec!.display_name} (<code>{sec!.login_name}</code>)</KeyValue>
              <KeyValue label="活动会话">{sec!.active_sessions} 个（其他设备 {sec!.other_sessions} 个）</KeyValue>
            </dl>
            <div className="flex flex-wrap items-center gap-3">
              <Button type="button" variant="outline" size="sm" disabled={revokeOthersMutation.isPending || sec!.other_sessions === 0} onClick={() => { setRevokeNotice(''); revokeOthersMutation.mutate() }}>
                <LogOut size={14} />注销其他会话
              </Button>
              {revokeNotice && <span role="status" className="text-xs text-primary">{revokeNotice}</span>}
              {revokeOthersMutation.error && <span role="alert" className="field-error">{revokeOthersMutation.error.message}</span>}
            </div>
            <form onSubmit={submitPassword} className="space-y-3 border-t pt-4">
              <div className="field"><Label htmlFor="sec-cur-pwd">当前密码</Label><Input id="sec-cur-pwd" type="password" autoComplete="current-password" required value={curPwd} onChange={e => setCurPwd(e.target.value)} /></div>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="field"><Label htmlFor="sec-new-pwd">新密码（至少 12 位）</Label><Input id="sec-new-pwd" type="password" autoComplete="new-password" required minLength={12} value={newPwd} onChange={e => setNewPwd(e.target.value)} /></div>
                <div className="field"><Label htmlFor="sec-confirm-pwd">确认新密码</Label><Input id="sec-confirm-pwd" type="password" autoComplete="new-password" required minLength={12} value={confirmPwd} onChange={e => setConfirmPwd(e.target.value)} /></div>
              </div>
              {(pwdError || changePwdMutation.error) && <p role="alert" className="field-error">{pwdError || changePwdMutation.error?.message}</p>}
              {pwdNotice && <p role="status" className="text-xs text-primary">{pwdNotice}</p>}
              <Button type="submit" disabled={changePwdMutation.isPending}>
                {changePwdMutation.isPending && <LoaderCircle size={14} className="animate-spin" />}
                更新管理员密码
              </Button>
            </form>
          </>
        )}
      </section>

      <section className="panel p-6 space-y-5">
        <div className="flex items-center justify-between gap-2">
          <div>
            <h2>两步验证 (TOTP)</h2>
            <p className="text-xs text-muted-foreground mt-1">支持 Google Authenticator / 1Password / Bitwarden 等标准 RFC 6238 验证器。</p>
          </div>
          {sec?.totp_enabled ? <StatusBadge status="active" /> : <StatusBadge status="disabled" />}
        </div>

        {totpNotice && <p role="status" className="text-xs text-primary">{totpNotice}</p>}

        {recoveryCodes && (
          <div className="rounded-xl border border-amber-500/40 bg-amber-500/5 p-4 space-y-3">
            <div className="flex items-center justify-between gap-2">
              <strong className="text-sm">请立即保存以下 8 个一次性备用恢复码</strong>
              <Button type="button" size="sm" variant="outline" onClick={() => { void copyText(recoveryCodes.join('\n')).then(ok => setCopiedRecovery(ok ? '已复制恢复码' : '请手动复制')) }}>
                <Copy size={13} />{copiedRecovery || '复制全部'}
              </Button>
            </div>
            <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 font-mono text-xs">
              {recoveryCodes.map(code => <code key={code} className="rounded bg-background border px-2 py-1 text-center">{code}</code>)}
            </div>
            <p className="text-xs text-muted-foreground">恢复码仅展示这一次。如全部遗失，可在宿主机执行 <code>sbctl reset-totp</code> 重置。</p>
          </div>
        )}

        {!sec ? null : !sec.totp_enabled ? (
          totpSetup ? (
            <div className="space-y-4">
              <div className="flex flex-col sm:flex-row gap-5 items-start sm:items-center rounded-xl border p-4 bg-muted/20">
                <div className="rounded-lg bg-white p-2.5 shrink-0">
                  <QRCodeSVG value={totpSetup.otpauth_url} size={132} />
                </div>
                <div className="space-y-2 text-xs min-w-0">
                  <p className="font-medium text-foreground text-sm">使用验证器扫描二维码或手动输入密钥</p>
                  <p className="text-muted-foreground">账户：{totpSetup.issuer}:{totpSetup.account}</p>
                  <div className="flex flex-wrap items-center gap-2">
                    <code className="font-mono break-all rounded bg-muted px-2 py-1">{totpSetup.secret}</code>
                    <Button type="button" size="sm" variant="outline" onClick={() => { void copyText(totpSetup.secret) }}><Copy size={13} />复制密钥</Button>
                  </div>
                </div>
              </div>
              <form onSubmit={e => { e.preventDefault(); enableTotpMutation.mutate() }} className="flex flex-wrap items-end gap-3">
                <div className="field flex-1 min-w-44">
                  <Label htmlFor="totp-verify-code">验证器 6 位动态码</Label>
                  <Input id="totp-verify-code" inputMode="numeric" autoComplete="one-time-code" required minLength={6} maxLength={16} placeholder="例如 123456" value={totpCode} onChange={e => setTotpCode(e.target.value)} />
                </div>
                <Button type="submit" disabled={enableTotpMutation.isPending}>
                  <ShieldCheck size={15} />验证并开启两步验证
                </Button>
                <Button type="button" variant="outline" onClick={() => { setTotpSetup(null); setTotpCode(''); enableTotpMutation.reset() }}>取消</Button>
              </form>
              {enableTotpMutation.error && <p role="alert" className="field-error">{enableTotpMutation.error.message}</p>}
            </div>
          ) : (
            <form onSubmit={e => { e.preventDefault(); setupTotpMutation.mutate() }} className="space-y-3">
              <div className="field">
                <Label htmlFor="totp-setup-pwd">确认当前密码以生成绑定密钥</Label>
                <Input id="totp-setup-pwd" type="password" autoComplete="current-password" required value={totpPassword} onChange={e => setTotpPassword(e.target.value)} />
              </div>
              {setupTotpMutation.error && <p role="alert" className="field-error">{setupTotpMutation.error.message}</p>}
              <Button type="submit" disabled={setupTotpMutation.isPending}>
                <ShieldCheck size={15} />生成 TOTP 绑定二维码
              </Button>
            </form>
          )
        ) : (
          <div className="space-y-4">
            <dl>
              <KeyValue label="两步验证状态">已开启</KeyValue>
              <KeyValue label="剩余恢复码">{sec.recovery_remaining} 个</KeyValue>
              {sec.updated_at && <KeyValue label="最近变更">{formatTime(sec.updated_at, true)}</KeyValue>}
            </dl>
            <form onSubmit={e => { e.preventDefault(); disableTotpMutation.mutate() }} className="space-y-3 border-t pt-4">
              <p className="text-xs text-muted-foreground">如需停用或换绑设备，请验证当前密码与动态验证码（或恢复码）：</p>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="field"><Label htmlFor="totp-disable-pwd">当前密码</Label><Input id="totp-disable-pwd" type="password" required value={disablePwd} onChange={e => setDisablePwd(e.target.value)} /></div>
                <div className="field"><Label htmlFor="totp-disable-code">动态码 / 恢复码</Label><Input id="totp-disable-code" required placeholder="6 位动态码或恢复码" value={disableCode} onChange={e => setDisableCode(e.target.value)} /></div>
              </div>
              {disableTotpMutation.error && <p role="alert" className="field-error">{disableTotpMutation.error.message}</p>}
              <Button type="submit" variant="destructive" disabled={disableTotpMutation.isPending}>
                <ShieldOff size={15} />停用两步验证
              </Button>
            </form>
          </div>
        )}
      </section>
    </div>

    <div className="detail-grid">
      <section className="panel p-6">
        <h2>界面外观与时区</h2>
        <p className="text-sm text-muted-foreground mt-2 mb-6">选择主题与界面显示时区，偏好只保存在当前浏览器。</p>
        <div className="theme-options" role="group" aria-label="主题偏好">{[{ id: 'light', name: '浅色', icon: Sun }, { id: 'dark', name: '深色', icon: Moon }, { id: 'system', name: '跟随系统', icon: Monitor }].map(option => <button key={option.id} type="button" aria-pressed={theme === option.id} onClick={() => setTheme(option.id as 'light' | 'dark' | 'system')}><option.icon size={23} /><span>{option.name}</span>{theme === option.id && <Check size={13} />}</button>)}</div>
        <dl className="mt-6">
          <KeyValue label="界面语言">简体中文</KeyValue>
          <KeyValue label="显示时区">
            <div className="max-w-xs">
              <FilterSelect
                label="界面显示时区"
                value={tzPref}
                onChange={setTzPref}
                options={TIMEZONE_OPTIONS.map(o => ({ value: o.value, label: o.label }))}
              />
            </div>
          </KeyValue>
        </dl>
      </section>
      <section className="panel p-6">
        <h2>当前环境</h2>
        <dl className="mt-5"><KeyValue label="数据来源">{isDemo ? '本地演示数据' : '管理 API'}</KeyValue><KeyValue label="统计更新">实时流 SSE 推送 · 健康状态每 15 秒刷新</KeyValue><KeyValue label="时间显示">{tzLabel}（节点月账期以各节点配置为准）</KeyValue></dl>
        <div className="mt-5 border-t pt-5 space-y-3">
          <p className="text-sm text-muted-foreground">运行配置与诊断在对应业务页面管理。</p>
          <div className="flex flex-wrap gap-2">
            <Link to="/nodes" search={{}} className="workspace-link">节点配置与检查<ArrowUpRight size={16} /></Link>
            <Link to="/usage" search={{}} className="workspace-link">流量与采样质量<ArrowUpRight size={16} /></Link>
            <Link to="/operations" search={{}} className="workspace-link">授权执行进度<ArrowUpRight size={16} /></Link>
          </div>
        </div>
      </section>
    </div>
  </>
}
