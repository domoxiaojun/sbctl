import { useEffect, useState, type FormEvent } from 'react'
import { Alert, Button, Input as AntInput, Modal, Popconfirm, Select } from 'antd'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, KeyRound, LogOut, ShieldCheck, ShieldOff } from '@/shared/ui/icons'
import { QRCodeSVG } from 'qrcode.react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Label } from '@/shared/ui/label'
import { DataState, KeyValue, StaleErrorBanner } from '@/shared/ui/common'
import { AgentAccessCard } from './agent-access-card'
import { SettingsHeader } from './settings-header'
import { StatusBadge } from '@/shared/ui/status'
import { copyText, formatTime, generateIdempotencyKey } from '@/shared/lib/format'

const SESSION_TTL_PRESETS = [
  { value: 8 * 3600, label: '8 小时' },
  { value: 7 * 24 * 3600, label: '7 天' },
  { value: 30 * 24 * 3600, label: '30 天' },
  { value: 90 * 24 * 3600, label: '90 天（推荐）' },
  { value: 180 * 24 * 3600, label: '180 天' },
  { value: 365 * 24 * 3600, label: '365 天' },
] as const

function formatSessionTTL(seconds: number): string {
  if (seconds % 86400 === 0) return `${seconds / 86400} 天`
  if (seconds % 3600 === 0) return `${seconds / 3600} 小时`
  if (seconds % 60 === 0) return `${seconds / 60} 分钟`
  return `${seconds} 秒`
}

export function SecuritySettings({ recoveryCodes, setRecoveryCodes }: { recoveryCodes: string[] | null; setRecoveryCodes: (codes: string[] | null) => void }) {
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
  const [sessionDraft, setSessionDraft] = useState<number | null>(null)
  const [sessionNotice, setSessionNotice] = useState('')
  const [totpPassword, setTotpPassword] = useState('')
  const [totpSetup, setTotpSetup] = useState<Schema['TOTPSetupResult'] | null>(null)
  const [totpCode, setTotpCode] = useState('')
  const [copiedRecovery, setCopiedRecovery] = useState('')
  const [copiedSecret, setCopiedSecret] = useState('')
  const [disablePwd, setDisablePwd] = useState('')
  const [disableCode, setDisableCode] = useState('')
  const [totpNotice, setTotpNotice] = useState('')

  useEffect(() => {
    if (!recoveryCodes || recoveryCodes.length === 0) return
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [recoveryCodes])

  const changePwd = useMutation({
    mutationFn: () => api.changePassword({ current_password: curPwd, new_password: newPwd }, generateIdempotencyKey()),
    onSuccess: async res => {
      setCurPwd('')
      setNewPwd('')
      setConfirmPwd('')
      setPwdNotice(`密码已更新，并注销 ${res.revoked_other_sessions} 个其他设备会话。`)
      await invalidateSecurity()
    },
  })
  const revokeOthers = useMutation({
    mutationFn: () => api.revokeOtherSessions(generateIdempotencyKey()),
    onSuccess: async res => {
      setRevokeNotice(`已注销 ${res.revoked_sessions} 个其他活动会话。`)
      setConfirmRevoke(false)
      await invalidateSecurity()
    },
  })
  const updateSessionPolicy = useMutation({
    mutationFn: (session_seconds: number) => api.updateSessionPolicy({ session_seconds }, generateIdempotencyKey()),
    onSuccess: async res => {
      setSessionDraft(null)
      setSessionNotice(`登录保持时长已更新为 ${formatSessionTTL(res.session_seconds)}，活跃访问将自动续期。`)
      await invalidateSecurity()
    },
  })
  const setupTotp = useMutation({
    gcTime: 0,
    mutationFn: () => api.setupTotp({ current_password: totpPassword }, generateIdempotencyKey()),
    onSuccess: res => {
      setTotpSetup(res)
      setTotpPassword('')
      setTotpNotice('')
      setCopiedSecret('')
    },
  })
  const enableTotp = useMutation({
    gcTime: 0,
    mutationFn: () => api.enableTotp({ code: totpCode.replace(/\s+/g, '') }, generateIdempotencyKey()),
    onSuccess: async res => {
      setupTotp.reset()
      setRecoveryCodes(res.recovery_codes)
      setTotpSetup(null)
      setTotpCode('')
      setCopiedRecovery('')
      setTotpNotice('两步验证已开启。')
      await invalidateSecurity()
    },
  })
  const disableTotp = useMutation({
    mutationFn: () => api.disableTotp({ current_password: disablePwd, code: disableCode.replace(/\s+/g, '') }, generateIdempotencyKey()),
    onSuccess: async () => {
      setDisablePwd('')
      setDisableCode('')
      setRecoveryCodes(null)
      setTotpNotice('两步验证已关闭。')
      await invalidateSecurity()
    },
  })

  const sec = security.data
  const locked = !sec || !!security.error || changePwd.isPending || revokeOthers.isPending || updateSessionPolicy.isPending || setupTotp.isPending || enableTotp.isPending || disableTotp.isPending
  const currentSessionSec = sec?.session_seconds ?? 90 * 24 * 3600
  const selectedSessionSec = sessionDraft ?? currentSessionSec
  const sessionOptions = SESSION_TTL_PRESETS.some(opt => opt.value === currentSessionSec)
    ? [...SESSION_TTL_PRESETS]
    : [{ value: currentSessionSec, label: `当前（${formatSessionTTL(currentSessionSec)}）` }, ...SESSION_TTL_PRESETS]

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
      <section className="panel flex flex-col" aria-label="管理员密码与会话">
        <SettingsHeader title="管理员密码与会话" description="修改密码将自动注销其余浏览器与设备。" action={<KeyRound size={17} className="text-muted-foreground" />} />
        <div className="space-y-4 p-4 sm:p-5">
          <dl>
            <KeyValue label="当前管理员">{sec.display_name} (<code className="break-all">{sec.login_name}</code>)</KeyValue>
            <KeyValue label="活动会话">{sec.active_sessions} 个（其他设备 {sec.other_sessions} 个）</KeyValue>
            {sec.session_expires_at && (
              <KeyValue label="当前会话有效期">
                至 {formatTime(sec.session_expires_at, true)}（活跃访问自动续期）
              </KeyValue>
            )}
          </dl>
          <div className="space-y-2 border-t pt-3.5">
            <Label htmlFor="sec-session-ttl">登录保持时长</Label>
            <div className="flex flex-wrap items-center gap-2">
              <Select
                id="sec-session-ttl"
                aria-label="登录保持时长"
                className="min-w-44"
                value={selectedSessionSec}
                disabled={locked}
                options={sessionOptions}
                onChange={value => {
                  setSessionNotice('')
                  updateSessionPolicy.reset()
                  setSessionDraft(value)
                }}
              />
              <Button
                type="default"
                loading={updateSessionPolicy.isPending}
                disabled={locked || selectedSessionSec === currentSessionSec}
                onClick={() => {
                  setSessionNotice('')
                  updateSessionPolicy.mutate(selectedSessionSec)
                }}
              >
                保存保持时长
              </Button>
            </div>
            <p className="text-xs text-muted-foreground">默认 90 天；期间只要访问控制台就会自动顺延有效期，无需重复登录。</p>
            {updateSessionPolicy.error && <Alert type="error" title={updateSessionPolicy.error.message} showIcon />}
            {sessionNotice && <Alert type="success" role="status" title={sessionNotice} showIcon />}
          </div>
          <Button type="default" icon={<LogOut size={14} />} disabled={locked || sec.other_sessions === 0} loading={revokeOthers.isPending} onClick={() => {
            setRevokeNotice('')
            revokeOthers.reset()
            setConfirmRevoke(true)
          }}>注销其他会话</Button>
          {revokeNotice && <Alert type="success" role="status" title={revokeNotice} showIcon />}
          <form data-allow-password-manager="true" onSubmit={submitPassword} className="space-y-3 border-t pt-4">
            <div className="field"><Label htmlFor="sec-cur-pwd">当前密码</Label><AntInput.Password id="sec-cur-pwd" autoComplete="current-password" required value={curPwd} onChange={event => setCurPwd(event.target.value)} /></div>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="field"><Label htmlFor="sec-new-pwd">新密码（至少 12 位）</Label><AntInput.Password id="sec-new-pwd" autoComplete="new-password" required minLength={12} value={newPwd} onChange={event => setNewPwd(event.target.value)} /></div>
              <div className="field"><Label htmlFor="sec-confirm-pwd">确认新密码</Label><AntInput.Password id="sec-confirm-pwd" autoComplete="new-password" required minLength={12} value={confirmPwd} onChange={event => setConfirmPwd(event.target.value)} /></div>
            </div>
            {(pwdError || changePwd.error) && <Alert type="error" title={pwdError || changePwd.error?.message} showIcon />}
            {pwdNotice && <Alert type="success" role="status" title={pwdNotice} showIcon />}
            <Button htmlType="submit" type="primary" loading={changePwd.isPending} disabled={locked}>更新管理员密码</Button>
          </form>
        </div>
      </section>

      <section className="panel flex flex-col" aria-label="两步验证">
        <SettingsHeader title="两步验证 (TOTP)" description="支持 1Password、Google Authenticator 等常用验证器应用。"
          action={<StatusBadge status={sec.totp_enabled ? 'on' : 'off'} />} />
        <div className="space-y-4 p-4 sm:p-5">
          {totpNotice && <Alert type="success" role="status" title={totpNotice} showIcon />}
          {recoveryCodes && <div className="space-y-2.5 rounded-md border border-warning/40 bg-warning/5 p-3.5">
            <strong className="text-sm">请立即保存以下一次性备用恢复码</strong>
            <div className="grid grid-cols-2 gap-2 font-mono text-xs">
              {recoveryCodes.map(code => <code key={code} className="break-all rounded border bg-card px-2 py-1 text-center">{code}</code>)}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button icon={<Copy size={13} />} size="small" onClick={() => { void copyText(recoveryCodes.join('\n')).then(ok => setCopiedRecovery(ok ? '已复制恢复码' : '请手动复制')) }}>{copiedRecovery || '复制全部'}</Button>
              <Button size="small" onClick={() => { enableTotp.reset(); setRecoveryCodes(null) }}>我已保存</Button>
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
            <form data-allow-password-manager="true" onSubmit={event => { event.preventDefault(); if (!locked) enableTotp.mutate() }} className="space-y-3">
              <div className="field"><Label htmlFor="totp-verify-code">验证器 6 位动态码</Label><AntInput id="totp-verify-code" className="max-w-56" inputMode="numeric" autoComplete="one-time-code" required pattern="[0-9]{6}" value={totpCode} onChange={event => setTotpCode(event.target.value.replace(/\s+/g, ''))} /></div>
              {enableTotp.error && <Alert type="error" title={enableTotp.error.message} showIcon />}
              <div className="flex flex-wrap gap-2"><Button htmlType="submit" type="primary" loading={enableTotp.isPending} disabled={locked}>验证并开启两步验证</Button>
                <Button disabled={enableTotp.isPending} onClick={cancelSetup}>取消</Button></div>
            </form>
          </div> : <form data-allow-password-manager="true" onSubmit={event => { event.preventDefault(); if (!locked) setupTotp.mutate() }} className="space-y-3">
            <div className="field"><Label htmlFor="totp-setup-pwd">确认当前密码以生成绑定密钥</Label><AntInput.Password id="totp-setup-pwd" autoComplete="current-password" required value={totpPassword} onChange={event => setTotpPassword(event.target.value)} /></div>
            {setupTotp.error && <Alert type="error" title={setupTotp.error.message} showIcon />}
            <Button htmlType="submit" type="primary" icon={<ShieldCheck size={15} />} loading={setupTotp.isPending} disabled={locked}>生成 TOTP 绑定二维码</Button>
          </form> : <>
            <dl>
              <KeyValue label="剩余恢复码">{sec.recovery_remaining} 个</KeyValue>
              {sec.updated_at && <KeyValue label="最近变更">{formatTime(sec.updated_at, true)}</KeyValue>}
            </dl>
            <form data-allow-password-manager="true" onSubmit={event => event.preventDefault()} className="space-y-3 border-t pt-4">
              <p className="text-xs text-muted-foreground">关闭或换绑设备时，请验证当前密码与动态码（或恢复码）。</p>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="field"><Label htmlFor="totp-disable-pwd">当前密码</Label><AntInput.Password id="totp-disable-pwd" autoComplete="current-password" required value={disablePwd} onChange={event => setDisablePwd(event.target.value)} /></div>
                <div className="field"><Label htmlFor="totp-disable-code">动态码 / 恢复码</Label><AntInput id="totp-disable-code" required autoComplete="one-time-code" placeholder="6 位动态码或恢复码" value={disableCode} onChange={event => setDisableCode(event.target.value.replace(/\s+/g, ''))} /></div>
              </div>
              {disableTotp.error && <Alert type="error" title={disableTotp.error.message} showIcon />}
              <Popconfirm
                title="确认关闭两步验证 (TOTP)？"
                description="关闭后管理员登录将不再要求动态验证码，并清除现有一次性恢复码。"
                okText="确认关闭"
                okButtonProps={{ danger: true }}
                cancelText="取消"
                disabled={locked || !disablePwd || !disableCode.trim()}
                onConfirm={() => { if (!locked) disableTotp.mutate() }}
              >
                <Button danger icon={<ShieldOff size={15} />} loading={disableTotp.isPending} disabled={locked || !disablePwd || !disableCode.trim()}>关闭两步验证</Button>
              </Popconfirm>
            </form>
          </>}
        </div>
      </section>
    </div>}
    <AgentAccessCard />
    <Modal open={confirmRevoke} title="注销其他活动会话？" width={425} okText="注销其他会话" cancelText="取消"
      mask={{ closable: false }} keyboard={!revokeOthers.isPending} closable={!revokeOthers.isPending} confirmLoading={revokeOthers.isPending}
      okButtonProps={{ danger: true, disabled: locked || sec?.other_sessions === 0 }} cancelButtonProps={{ disabled: revokeOthers.isPending }}
      onCancel={() => { if (!revokeOthers.isPending) setConfirmRevoke(false) }} onOk={() => { if (!locked) revokeOthers.mutate() }}>
      <p className="mb-3 text-sm text-muted-foreground">当前浏览器仍保持登录。其他设备需要重新登录。</p>
      {revokeOthers.error && <Alert type="error" title={revokeOthers.error.message} showIcon />}
    </Modal>
  </>
}
