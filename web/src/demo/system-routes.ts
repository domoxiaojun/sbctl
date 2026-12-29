import type { Schema } from '../api/types'
import { type DemoNotificationState, type DemoRequest, demoVersion } from './state'

export function systemRoutes({ state, now, notificationView, save, json, fail, p, method, body, key, signature }: DemoRequest) {
  if (p === '/session/security' && method === 'GET') {
    const sec = state.security!
    return json({ admin_id: 'demo-admin', login_name: 'admin', display_name: '管理员', totp_enabled: sec.totpEnabled, recovery_remaining: sec.totpEnabled ? sec.recoveryCodes.length : 0, active_sessions: 1 + sec.otherSessions, other_sessions: sec.otherSessions, updated_at: sec.updatedAt } satisfies Schema['AdminSecurity'])
  }
  if (p === '/session/password' && method === 'POST') {
    const sec = state.security!
    const cur = String(body?.current_password ?? ''), next = String(body?.new_password ?? '')
    if ([...next].length < 12 || [...next].length > 1024) return fail('INVALID_REQUEST', '新密码长度须为 12 到 1024 个字符', 422)
    if (next === cur) return fail('INVALID_REQUEST', '新密码不能与当前密码相同', 422)
    if (cur !== sec.password && cur !== 'demo') return fail('INVALID_PASSWORD', '当前密码不正确', 401)
    sec.password = next
    const revoked = sec.otherSessions
    sec.otherSessions = 0
    const result: Schema['ChangePasswordResult'] = { saved: true, revoked_other_sessions: revoked }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (p === '/session/revoke-others' && method === 'POST') {
    const sec = state.security!
    const revoked = sec.otherSessions
    sec.otherSessions = 0
    const result: Schema['RevokeOtherSessionsResult'] = { revoked_sessions: revoked }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (p === '/session/totp/setup' && method === 'POST') {
    const sec = state.security!
    const cur = String(body?.current_password ?? '')
    if (cur !== sec.password && cur !== 'demo') return fail('INVALID_PASSWORD', '当前密码不正确', 401)
    if (sec.totpEnabled) return fail('TOTP_ALREADY_ENABLED', '已开启两步验证，如需重置请先关闭', 409)
    const secret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
    sec.totpPendingSecret = secret
    const otpauth_url = `otpauth://totp/sbctl:admin?secret=${secret}&issuer=sbctl&algorithm=SHA1&digits=6&period=30`
    const result: Schema['TOTPSetupResult'] = { secret, otpauth_url, issuer: 'sbctl', account: 'admin' }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (p === '/session/totp/enable' && method === 'POST') {
    const sec = state.security!
    if (!sec.totpPendingSecret) return fail('TOTP_NOT_INITIALIZED', '请先生成两步验证密钥', 409)
    if (sec.totpEnabled) return fail('TOTP_ALREADY_ENABLED', '两步验证已处于开启状态', 409)
    const code = String(body?.code ?? '').trim()
    if (!/^\d{6}$/.test(code)) return fail('TOTP_INVALID', '动态验证码无效，请核对设备时间后重试', 422)
    const recovery_codes = Array.from({ length: 8 }, (_, idx) => `DM${String(idx + 1).padStart(2, '0')}-9A${String(10 + idx)}F`)
    sec.totpEnabled = true
    sec.totpPendingSecret = undefined
    sec.recoveryCodes = recovery_codes
    sec.updatedAt = new Date(now()).toISOString()
    const result: Schema['TOTPEnableResult'] = { enabled: true, recovery_codes }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (p === '/session/totp/disable' && method === 'POST') {
    const sec = state.security!
    const cur = String(body?.current_password ?? ''), code = String(body?.code ?? '').trim()
    if (cur !== sec.password && cur !== 'demo') return fail('INVALID_PASSWORD', '当前密码不正确', 401)
    if (!sec.totpEnabled) return fail('TOTP_NOT_ENABLED', '当前账号未启用两步验证', 409)
    const normalized = code.toUpperCase().replaceAll('-', '').replaceAll(' ', '')
    if (!/^\d{6}$/.test(code) && !sec.recoveryCodes.some(rc => rc.replaceAll('-', '') === normalized)) return fail('TOTP_INVALID', '动态验证码或备用恢复码无效', 422)
    sec.totpEnabled = false
    sec.recoveryCodes = []
    sec.updatedAt = null
    const result: Schema['TOTPDisableResult'] = { enabled: false }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (p === '/system/health' && method === 'GET') {
    const online = state.nodes.filter(n => n.agent_state === 'online').length
    const offline = state.nodes.filter(n => n.agent_state === 'offline').length
    const unregistered = state.nodes.filter(n => n.agent_state === 'unregistered').length
    const result: Schema['SystemHealth'] = {
      access_policy: { separate_listener: false, secure_cookie: true, allowed_ranges: state.nodes.length, trusted_proxies: 2, address_mismatches: 0 },
      version: demoVersion,
      sqlite: '3.49.1',
      journal: 'wal',
      uptime_seconds: 86_420,
      worker_running: true,
      worker_alive: true,
      worker_last_beat: new Date(now() - 4_000).toISOString(),
      counts: { nodes: state.nodes.length, users: state.users.length, operations: state.operations.length },
      storage: { control_db_bytes: 1_572_864, traffic_db_bytes: 4_718_592 },
      agents: { total: state.nodes.length, online, offline, unregistered },
      open_alerts: state.alerts.filter(a => a.state === 'open').length,
      alert_webhook: { pending: 0, retrying: 0, oldest_event_unix: null, configured: Boolean(state.notifications?.enabled && state.notifications?.url) },
      backup_dir: '/data/backups',
      backups: state.backups ?? [],
    }
    return json(result)
  }
  if (p === '/settings/notifications' && method === 'GET') {
    return json(notificationView())
  }
  if (p === '/settings/notifications' && method === 'POST') {
    const cur = state.notifications!
    const next: DemoNotificationState = { ...cur }
    if (body?.format && ['json', 'telegram', 'slack', 'bark'].includes(body.format)) next.format = body.format
    if (body?.clear_url) next.url = ''
    else if (typeof body?.url === 'string' && body.url.trim()) {
      const trimmed = body.url.trim()
      try {
        const parsed = new URL(trimmed)
        if (parsed.protocol !== 'https:') return fail('INVALID_REQUEST', '告警通知 Webhook 必须使用有效的 HTTPS 地址', 400)
      } catch { return fail('INVALID_REQUEST', '告警通知 Webhook 必须使用有效的 HTTPS 地址', 400) }
      next.url = trimmed
    }
    if (typeof body?.chat_id === 'string') next.chat_id = body.chat_id.trim()
    if (body?.clear_secret) next.secret = ''
    else if (typeof body?.secret === 'string' && body.secret) next.secret = body.secret
    if (typeof body?.enabled === 'boolean') next.enabled = body.enabled
    else if (body?.clear_url) next.enabled = false
    else if (typeof body?.url === 'string' && body.url.trim()) next.enabled = true
    if (next.enabled && !next.url) return fail('INVALID_REQUEST', '请先填写有效的 HTTPS Webhook 地址再启用告警通知', 400)
    if (next.enabled && next.format === 'telegram' && !next.chat_id) return fail('INVALID_REQUEST', 'Telegram 通知必须填写 Chat ID', 400)
    if (body?.subscription_naming === 'node_id' || body?.subscription_naming === 'node_name') {
      next.subscription_naming = body.subscription_naming
    }
    if (body?.subscription_rule_preset === 'balanced' || body?.subscription_rule_preset === 'global' || body?.subscription_rule_preset === 'minimal') {
      next.subscription_rule_preset = body.subscription_rule_preset
    }
    next.source = 'panel'
    next.updated_at = new Date(now()).toISOString()
    state.notifications = next
    const result = notificationView()
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (p === '/settings/notifications/test' && method === 'POST') {
    const cur = state.notifications!
    if (!cur.enabled || !cur.url) return fail('WEBHOOK_NOT_CONFIGURED', '请先启用并保存有效的 HTTPS 告警通知地址，再发送测试消息', 400)
    const result: Schema['NotificationTestResult'] = {
      delivered: true,
      status_code: 200,
      message: '测试通知已成功送达（HTTP 200 · 演示模式）',
      tested_at: new Date(now()).toISOString(),
    }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if (p === '/system/backup' && method === 'POST') {
    const ts = new Date(now()).toISOString().replace(/[-:]/g, '').replace(/\.\d+Z$/, 'Z')
    const name = `sbctl-${ts}-${String(state.backups?.length ?? 1).padStart(4, '0')}`
    const dir = `/data/backups/${name}`
    const item: Schema['SystemBackupItem'] = { name, path: dir, created_at: new Date(now()).toISOString(), version: demoVersion, incomplete: false, audit_sequence: 42 + (state.backups?.length ?? 0), size_bytes: 2_621_440 }
    state.backups = [item, ...(state.backups ?? [])].slice(0, 14)
    const result: Schema['SystemBackupResult'] = { directory: dir, created_at: item.created_at, backups: state.backups }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result, status: 201 }; save(); return json(result, 201)
  }
}
