import { describe, expect, it } from 'vitest'
import { createDemoService } from '../src/demo/transport'

const request = (path: string, method = 'GET', body?: unknown, key?: string) => new Request(`http://localhost/api/v1${path}`, { method, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': 'synthetic-csrf', ...(key ? { 'Idempotency-Key': key } : {}) }, ...(body ? { body: JSON.stringify(body) } : {}) })
describe('F0 演示交互契约（不代表后端验收）', () => {
  it('生产能力契约：系统健康、备份、密码与 TOTP、批量建用户、账本换代、TLS 检测与多协议预设', async () => {
    let now = Date.now()
    const service = createDemoService(undefined, () => now)

    const health = await (await service(request('/system/health'))).json()
    expect(health.version).toBe('0.19.2')
    expect(health.journal).toBe('wal')
    expect(health.agents.total).toBeGreaterThan(0)

    const backupResp = await service(request('/system/backup', 'POST', undefined, 'demo-backup-key-0001'))
    expect(backupResp.status).toBe(201)
    const backup = await backupResp.json()
    expect(backup.directory).toContain('/data/backups/sbctl-')
    expect(backup.backups.length).toBeGreaterThan(1)

    const sec0 = await (await service(request('/session/security'))).json()
    expect(sec0.totp_enabled).toBe(false)
    expect(sec0.other_sessions).toBeGreaterThanOrEqual(1)

    const revokeRes = await (await service(request('/session/revoke-others', 'POST', undefined, 'demo-revoke-key-0001'))).json()
    expect(revokeRes.revoked_sessions).toBeGreaterThanOrEqual(1)

    const badPwd = await service(request('/session/password', 'POST', { current_password: 'wrong', new_password: 'new-demo-password-2026' }, 'demo-bad-pwd-00001'))
    expect(badPwd.status).toBe(401)
    const chgPwd = await (await service(request('/session/password', 'POST', { current_password: 'demo-password-1234', new_password: 'new-demo-password-2026' }, 'demo-chg-pwd-00001'))).json()
    expect(chgPwd.saved).toBe(true)

    const setup = await (await service(request('/session/totp/setup', 'POST', { current_password: 'new-demo-password-2026' }, 'demo-totp-setup-0001'))).json()
    expect(setup.otpauth_url).toContain('otpauth://totp/')
    const enable = await (await service(request('/session/totp/enable', 'POST', { code: '123456' }, 'demo-totp-ena-000001'))).json()
    expect(enable.enabled).toBe(true)
    expect(enable.recovery_codes).toHaveLength(8)

    await service(request('/session', 'DELETE'))
    const blockedLogin = await service(request('/session', 'POST', { login_name: 'admin', password: 'new-demo-password-2026' }))
    expect(blockedLogin.status).toBe(401)
    expect((await blockedLogin.json()).code).toBe('TOTP_REQUIRED')

    const recoveryLogin = await service(request('/session', 'POST', { login_name: 'admin', password: 'new-demo-password-2026', totp_code: enable.recovery_codes[0] }))
    expect(recoveryLogin.status).toBe(200)
    const sec1 = await (await service(request('/session/security'))).json()
    expect(sec1.totp_enabled).toBe(true)
    expect(sec1.recovery_remaining).toBe(7)

    const disTotp = await (await service(request('/session/totp/disable', 'POST', { current_password: 'new-demo-password-2026', code: '654321' }, 'demo-totp-dis-000001'))).json()
    expect(disTotp.enabled).toBe(false)

    const batchResp = await service(request('/users/batch', 'POST', {
      users: [{ display_name: '批一', note: '手机' }, { display_name: '批二', note: '' }],
      group_ids: ['sg'],
      quota_limit_bytes: '1073741824',
    }, 'demo-batch-users-001'))
    expect(batchResp.status).toBe(202)
    const batch = await batchResp.json()
    expect(batch.count).toBe(2)
    expect(batch.user_ids).toHaveLength(2)
    now += 5000
    const batchOp = await (await service(request(`/operations/${batch.operation_id}`))).json()
    expect(batchOp.kind).toBe('batch_create_users')
    expect(batchOp.state).toBe('completed')

    const ledger0 = await (await service(request('/nodes/jp-05/ledger'))).json()
    expect(ledger0.pending_replacement.new_ledger_id).toBe('ledger_jp05_v2')
    const replaced = await (await service(request('/nodes/jp-05/ledger/replace', 'POST', {
      previous_ledger_id: ledger0.pending_replacement.previous_ledger_id,
      ledger_id: ledger0.pending_replacement.new_ledger_id,
    }, 'demo-ledger-rep-0001'))).json()
    expect(replaced.replaced).toBe(true)
    const ledger1 = await (await service(request('/nodes/jp-05/ledger'))).json()
    expect(ledger1.pending_replacement).toBeNull()

    const tlsRes = await (await service(request('/nodes/sg-01/tls-check', 'POST', undefined, 'demo-tls-chk-0000001'))).json()
    expect(tlsRes.status).toBe('ok')
    expect(tlsRes.entries.some((e: { status: string }) => e.status === 'udp_skipped')).toBe(true)

    const enrollResp = await service(request('/nodes/enroll', 'POST', {
      draft: {
        id: 'node_multi_demo',
        name: '多协议演示节点',
        region: 'hk',
        location: '中国香港',
        public_host: 'hk-multi.example.invalid',
        config_dir: '/etc/sing-box',
        container: 'sing-box',
        group_id: 'grp_hk',
        group_name: '香港',
        connection: { address: '100.70.0.210', version: '1.14.4-sbctl.3' },
      },
      anytls: {
        port: 0,
        certificate_path: '/etc/letsencrypt/live/hk-multi.example.invalid/fullchain.pem',
        key_path: '/etc/letsencrypt/live/hk-multi.example.invalid/privkey.pem',
        mount_dir: true,
      },
      presets: [
        { protocol: 'vless_reality', port: 443, handshake_server: 'www.microsoft.com' },
        { protocol: 'shadowsocks_2022', port: 8388 },
        { protocol: 'tuic', port: 8443 },
      ],
    }, 'demo-multi-enroll-01'))
    expect(enrollResp.status).toBe(201)
    const enrolled = await enrollResp.json()
    expect(enrolled.compose_yaml).toContain('/etc/letsencrypt:/etc/letsencrypt:ro')
    const createdNode = await (await service(request('/nodes/node_multi_demo'))).json()
    expect(createdNode.total_inbounds).toBe(0)
    const createdConfig = await (await service(request('/nodes/node_multi_demo/config'))).json()
    expect(createdConfig.binding.bootstrap_presets).toHaveLength(3)

    // 节点主域名 + IPv4/IPv6 地址与订阅双栈/拆条/单栈模式校验
    const badMode = await service(request('/nodes/node_multi_demo/metadata', 'POST', {
      draft: { ...createdConfig.draft, subscription_address_mode: 'ipv6_only', public_ipv6: '' },
      version: createdConfig.version,
    }, 'demo-addr-mode-bad-01'))
    expect(badMode.status).toBe(422)

    const savedSplit = await service(request('/nodes/node_multi_demo/metadata', 'POST', {
      draft: {
        ...createdConfig.draft,
        public_host: 'hk-multi.example.invalid',
        public_ipv4: '203.0.113.20',
        public_ipv6: '2001:db8::20',
        subscription_address_mode: 'split_v4_v6',
      },
      version: createdConfig.version,
    }, 'demo-addr-mode-ok-001'))
    expect(savedSplit.status).toBe(200)
    const updatedNode = await (await service(request('/nodes/node_multi_demo'))).json()
    expect(updatedNode.public_ipv4).toBe('203.0.113.20')
    expect(updatedNode.public_ipv6).toBe('2001:db8::20')
    expect(updatedNode.subscription_address_mode).toBe('split_v4_v6')
  })

  it('通知配置、测试发送、订阅友好命名、单节点 URI 与月度配额自动重置契约', async () => {
    const now = Date.now()
    const service = createDemoService(undefined, () => now)

    const initial = await (await service(request('/settings/notifications'))).json()
    expect(initial).toMatchObject({ enabled: false, source: 'none', subscription_naming: 'node_id' })

    // 未启用时拒绝测试发送
    expect((await service(request('/settings/notifications/test', 'POST', undefined, 'notif-test-unconfigured'))).status).toBe(400)

    // Telegram 缺少 Chat ID 拒绝
    const badTg = await service(request('/settings/notifications', 'POST', {
      enabled: true,
      format: 'telegram',
      url: 'https://api.telegram.org/bot123456:DEMO_TOKEN/sendMessage',
      chat_id: '',
    }, 'notif-bad-tg-0001'))
    expect(badTg.status).toBe(400)

    // 保存 Telegram 通知 + 切换友好命名
    const saved = await (await service(request('/settings/notifications', 'POST', {
      enabled: true,
      format: 'telegram',
      url: 'https://api.telegram.org/bot123456:DEMO_TOKEN/sendMessage',
      chat_id: '-1001234567',
      secret: 'demo-hmac-secret',
      subscription_naming: 'node_name',
    }, 'notif-save-ok-0001'))).json()
    expect(saved).toMatchObject({
      enabled: true,
      source: 'panel',
      format: 'telegram',
      has_url: true,
      chat_id: '-1001234567',
      has_secret: true,
      subscription_naming: 'node_name',
    })
    expect(saved.url_masked).toContain('bot••••••/sendMessage')
    expect(saved.url_masked).not.toContain('DEMO_TOKEN')

    // 测试通知发送成功
    const testRes = await (await service(request('/settings/notifications/test', 'POST', undefined, 'notif-test-ok-0001'))).json()
    expect(testRes.delivered).toBe(true)
    expect(testRes.status_code).toBe(200)

    // 订阅链接包含单节点 URI 且应用友好节点名
    const subLink = await (await service(request('/users/usr-1/subscription-link', 'POST', undefined, 'notif-sub-nodes-01'))).json()
    expect(Array.isArray(subLink.nodes)).toBe(true)
    expect(subLink.nodes.length).toBeGreaterThan(0)
    expect(subLink.nodes[0].name).toContain(' · ')
    expect(subLink.nodes[0].uri).toContain('://')

    // 用户编辑与批量编辑支持 quota_reset_day
    const u1 = await (await service(request('/users/usr-1'))).json()
    const editRes = await service(request('/users/usr-1/metadata', 'POST', {
      version: u1.metadata_version,
      display_name: u1.display_name,
      note: u1.note,
      expires_at: u1.expires_at,
      quota_limit_bytes: '107374182400',
      quota_reset_day: 15,
    }, 'edit-reset-day-001'))
    expect(editRes.status).toBe(200)
    const u1After = await (await service(request('/users/usr-1'))).json()
    expect(u1After.quota_reset_day).toBe(15)

    const batchRes = await service(request('/users/batch-metadata', 'POST', {
      user_ids: ['usr-1', 'usr-2'],
      set_quota_reset_day: true,
      quota_reset_day: 1,
      reason: '统一每月 1 日重置',
    }, 'batch-reset-day-01'))
    expect(batchRes.status).toBe(200)
    expect((await (await service(request('/users/usr-1'))).json()).quota_reset_day).toBe(1)
    expect((await (await service(request('/users/usr-2'))).json()).quota_reset_day).toBe(1)
  })
})
