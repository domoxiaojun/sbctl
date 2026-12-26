import { describe, expect, it } from 'vitest'
import { byteParts, totalBytes, usageChartScale } from '../src/lib/format'
import { createDemoService, paginate } from '../src/demo/transport'
const request = (path: string, method = 'GET', body?: unknown, key?: string) => new Request(`http://localhost/api/v1${path}`, { method, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': 'synthetic-csrf', ...(key ? { 'Idempotency-Key': key } : {}) }, ...(body ? { body: JSON.stringify(body) } : {}) })
describe('整数累计与分页', () => {
  it('小于 1 MiB 的真实流量在图表中不能被截断成零', () => { const scale = usageChartScale([{ upload_bytes: '854', download_bytes: '3713' }]); expect(scale.unit).toBe('KiB'); expect(scale.value('854')).toBeCloseTo(0.833984375); expect(scale.value('3713')).toBeGreaterThan(3) })
  it('超过 JS 安全整数时仍精确保留字节', () => { expect(totalBytes({ upload_bytes: '9007199254740993', download_bytes: '7' })).toBe('9007199254741000'); expect(byteParts('1025')).toEqual({ value: '1.00', unit: 'KiB' }); expect(() => byteParts('-1')).toThrow() })
  it('按完整结果的 BigInt 排序后分页，不按字符串排序', () => { const rows = ['9', '100', '20', '9007199254740993'].map((upload_bytes, i) => ({ id: String(i), upload_bytes, download_bytes: '0' })); const page = paginate(rows, { sort: 'bytes', page: 2, page_size: 2 }); expect(page.items.map(r => r.upload_bytes)).toEqual(['20', '9']); expect(page.total).toBe(4) })
  it('按用户配额累计与节点入口流量累计进行 BigInt 降序排序', () => {
    const users = [
      { id: 'u-low', quota_used_bytes: '200' },
      { id: 'u-high', quota_used_bytes: '9007199254740995' },
    ]
    expect(paginate(users, { sort: 'bytes', page: 1, page_size: 10 }).items.map(u => u.id)).toEqual(['u-high', 'u-low'])
    const nodes = [
      { id: 'n-low', inbound_upload_bytes: '100', inbound_download_bytes: '400' },
      { id: 'n-high', inbound_upload_bytes: '900', inbound_download_bytes: '200' },
    ]
    expect(paginate(nodes, { sort: 'bytes', page: 1, page_size: 10 }).items.map(n => n.id)).toEqual(['n-high', 'n-low'])
  })
})
describe('F0 演示交互契约（不代表后端验收）', () => {
  it('授权调整先预览，保留历史和链接，重复提交找回原操作', async () => {
    let now = Date.now()
    const service = createDemoService(undefined, () => now)
    const old = await (await service(request('/users/usr-1'))).json()
    const link = await (await service(request('/users/usr-1/subscription-link', 'POST', undefined, 'before-link'))).json()
    const selection = { revision: old.revision, group_ids: ['sg'] }
    const preview = await (await service(request('/users/usr-1/grants/preview', 'POST', selection))).json()
    expect(preview.added).toHaveLength(0)
    expect(preview.retained).toHaveLength(6)
    expect(preview.removed).toHaveLength(9)
    expect(preview.preview_hash).toMatch(/^[a-f0-9]{64}$/)
    expect(await (await service(request('/users/usr-1'))).json()).toEqual(old)
    const body = { ...selection, preview_hash: preview.preview_hash, reason: '缩减授权' }
    expect((await service(request('/users/usr-1/grants', 'POST', { ...body, preview_hash: '0'.repeat(64) }, 'conflict-key'))).status).toBe(409)
    const accepted = await (await service(request('/users/usr-1/grants', 'POST', body, 'grants-key'))).json()
    expect(await (await service(request('/users/usr-1/grants', 'POST', body, 'grants-key'))).json()).toEqual(accepted)
    expect(await (await service(request('/requests/grants-key'))).json()).toEqual(accepted)
    now += 5000
    const user = await (await service(request('/users/usr-1'))).json()
    expect(user).toMatchObject({ id: old.id, group_ids: ['sg'], node_count: 6, created_at: old.created_at })
    const afterLink = await (await service(request('/users/usr-1/subscription-link', 'POST', undefined, 'after-link'))).json()
    expect(afterLink).toMatchObject({
      url: link.url,
      adaptive_url: link.adaptive_url,
      mihomo_url: link.mihomo_url,
      proxies_url: link.proxies_url,
      singbox_url: link.singbox_url,
      v2ray_url: link.v2ray_url,
    })
    expect(afterLink.nodes).toHaveLength(12)
    const operation = await (await service(request(`/operations/${accepted.operation_id}`))).json()
    expect(operation.kind).toBe('update_grants')
    expect(operation.state).toBe('partial')
    expect(operation.targets).toHaveLength(15)
  })
  it('重新启用沿用身份与历史，恢复请求并替代未完成的旧禁用', async () => {
    const map = new Map<string, string>()
    const storage = { getItem: (key: string) => map.get(key) ?? null, setItem: (key: string, value: string) => { map.set(key, value) } }
    let now = Date.now()
    let service = createDemoService(storage, () => now)
    const old = await (await service(request('/users/usr-3'))).json()
    const oldLink = await (await service(request('/users/usr-3/subscription-link', 'POST', undefined, 'old-link'))).json()
    const disabled = await (await service(request('/users/usr-3/disable', 'POST', { revision: old.revision, reason: '停用' }, 'disable-key'))).json()
    const body = { revision: old.revision + 1, reason: '恢复' }
    const enabled = await (await service(request('/users/usr-3/enable', 'POST', body, 'enable-key'))).json()
    expect(await (await service(request('/users/usr-3/enable', 'POST', body, 'enable-key'))).json()).toEqual(enabled)
    expect((await service(request('/users/usr-3/enable', 'POST', body, 'stale-key'))).status).toBe(409)
    const pending = await (await service(request('/users/usr-3'))).json()
    expect(pending.status).toBe('provisioning')
    expect(pending.subscription_state).toBe('pending')
    expect((await service(request('/users/usr-3/subscription-link', 'POST', undefined, 'early-link'))).status).toBe(409)
    now += 5000
    service = createDemoService(storage, () => now)
    expect(await (await service(request('/requests/enable-key'))).json()).toEqual(enabled)
    const user = await (await service(request('/users/usr-3'))).json()
    expect(user).toMatchObject({ id: old.id, status: 'active', created_at: old.created_at, group_ids: old.group_ids })
    expect((await (await service(request(`/operations/${disabled.operation_id}`))).json()).state).toBe('superseded')
    const newLink = await (await service(request('/users/usr-3/subscription-link', 'POST', undefined, 'new-link'))).json()
    expect(newLink.url).not.toBe(oldLink.url)
    expect((await (await service(request(`/operations/${enabled.operation_id}`))).json()).kind).toBe('enable_user')
  })
  it('新增返回 202，重复请求复用同一操作，改内容拒绝', async () => { const service = createDemoService(); const body = { display_name: '测试用户', note: '', group_ids: ['sg'] }; const first = await service(request('/users', 'POST', body, 'same-key')); expect(first.status).toBe(202); const result = await first.json(); expect(await (await service(request('/users', 'POST', body, 'same-key'))).json()).toEqual(result); expect((await service(request('/users', 'POST', { ...body, display_name: '不同用户' }, 'same-key'))).status).toBe(409); const op = await (await service(request(`/operations/${result.operation_id}`))).json(); expect(op.state).toBe('queued'); expect(op.targets.every((t: { state: string }) => t.state === 'queued')).toBe(true) })
  it('刷新后找回原任务，验证完成后状态前进', async () => { const map = new Map<string, string>(); const storage = { getItem: (key: string) => map.get(key) ?? null, setItem: (key: string, value: string) => { map.set(key, value) } }; let now = Date.now(); const first = createDemoService(storage, () => now); const body = { display_name: '恢复测试', note: '', group_ids: ['sg'] }; const accepted = await (await first(request('/users', 'POST', body, 'recover-key'))).json(); now += 5000; const reloaded = createDemoService(storage, () => now); expect(await (await reloaded(request('/requests/recover-key'))).json()).toEqual(accepted); const op = await (await reloaded(request(`/operations/${accepted.operation_id}`))).json(); expect(op.state).toBe('completed'); expect(op.targets).toHaveLength(6) })
  it('禁用保留身份，旧 revision 不能覆盖新状态，失联不能标全部完成', async () => { let now = Date.now(); const service = createDemoService(undefined, () => now); const old = await (await service(request('/users/usr-1'))).json(); const accepted = await (await service(request('/users/usr-1/disable', 'POST', { revision: old.revision, reason: '测试' }, 'disable-key'))).json(); const user = await (await service(request('/users/usr-1'))).json(); expect(user.status).toBe('disabled'); expect(user.id).toBe(old.id); expect((await service(request('/users/usr-1/disable', 'POST', { revision: old.revision, reason: '旧表单' }, 'stale-key'))).status).toBe(409); now += 5000; const op = await (await service(request(`/operations/${accepted.operation_id}`))).json(); expect(op.state).toBe('partial'); expect(op.targets.some((t: { state: string }) => t.state === 'unreachable')).toBe(true) })
  it('用户一键轮换凭证重置链接并在执行后收敛', async () => {
    let now = Date.now()
    const service = createDemoService(undefined, () => now)
    const old = await (await service(request('/users/usr-3'))).json()
    const oldLink = await (await service(request('/users/usr-3/subscription-link', 'POST', undefined, 'rot-old-link-00001'))).json()
    const accepted = await (await service(request('/users/usr-3/rotate-credentials', 'POST', { revision: old.revision, reason: '轮换密钥', reset_subscription: true }, 'rot-key-000000001'))).json()
    expect(await (await service(request('/users/usr-3/rotate-credentials', 'POST', { revision: old.revision, reason: '轮换密钥', reset_subscription: true }, 'rot-key-000000001'))).json()).toEqual(accepted)
    now += 5000
    const user = await (await service(request('/users/usr-3'))).json()
    expect(user.status).toBe('active')
    expect(user.subscription_generation).toBe(old.subscription_generation + 1)
    const newLink = await (await service(request('/users/usr-3/subscription-link', 'POST', undefined, 'rot-new-link-00001'))).json()
    expect(newLink.url).not.toBe(oldLink.url)
    const op = await (await service(request(`/operations/${accepted.operation_id}`))).json()
    expect(op.kind).toBe('rotate_credentials')
    expect(op.state).toBe('completed')
  })
  it('节点支持暂停排空、恢复同步与下线移除', async () => {
    const now = Date.now()
    const service = createDemoService(undefined, () => now)
    const node = await (await service(request('/nodes/sg-01'))).json()
    const cfg = await (await service(request('/nodes/sg-01/config'))).json()
    expect(node.enabled).toBe(true)
    expect((await service(request('/nodes/sg-01/delete', 'POST', { version: cfg.version, reason: '未暂停' }, 'node-del-early-001'))).status).toBe(409)
    const dis = await (await service(request('/nodes/sg-01/disable', 'POST', { version: cfg.version, reason: '暂停维护' }, 'node-dis-00000001'))).json()
    expect((await (await service(request('/nodes/sg-01'))).json()).enabled).toBe(false)
    const ena = await (await service(request('/nodes/sg-01/enable', 'POST', { version: dis.version, reason: '恢复上线', reconcile_grants: true }, 'node-ena-00000001'))).json()
    expect(ena.reconciled_users).toBeGreaterThan(0)
    expect((await (await service(request('/nodes/sg-01'))).json()).enabled).toBe(true)
    const dis2 = await (await service(request('/nodes/sg-01/disable', 'POST', { version: ena.version, reason: '下线' }, 'node-dis-00000002'))).json()
    const del = await (await service(request('/nodes/sg-01/delete', 'POST', { version: dis2.version, reason: '销毁清理', force_offline: true }, 'node-del-00000001'))).json()
    expect(del.deleted).toBe(true)
    expect((await service(request('/nodes/sg-01'))).status).toBe(404)
  })
  it('Phase 3 与 4：节点计费历史、中转路由、多分组编排、用户有效期配额与五合一订阅链接', async () => {
    const now = Date.now()
    const service = createDemoService(undefined, () => now)
    const history = await (await service(request('/nodes/sg-01/billing/history?cycles=6'))).json()
    expect(history.node_id).toBe('sg-01')
    expect(history.cycles).toHaveLength(6)
    expect(history.cycles[0].source).toBeTruthy()

    const routesRes = await (await service(request('/nodes/sg-01/routes', 'POST', {
      routes: [{ inbound_id: '*', route_label: '狮城专线', server_override: 'sg.transit.invalid', port_override: 8443 }],
    }, 'node-routes-00001'))).json()
    expect(routesRes.routes).toHaveLength(1)
    const routesGot = await (await service(request('/nodes/sg-01/routes'))).json()
    expect(routesGot.routes[0].server_override).toBe('sg.transit.invalid')

    const savedGroup = await (await service(request('/groups', 'POST', {
      id: 'grp_custom',
      name: '自建专线组',
      node_ids: ['sg-01', 'jp-01'],
    }, 'save-group-00001'))).json()
    expect(savedGroup.node_ids).toEqual(['jp-01', 'sg-01'])
    expect((await service(request('/groups/sg', 'DELETE'))).status).toBe(409)
    const deletedCustom = await (await service(request('/groups/grp_custom', 'DELETE'))).json()
    expect(deletedCustom.deleted).toBe(true)

    const link = await (await service(request('/users/usr-1/subscription-link', 'POST', undefined, 'five-in-one-00001'))).json()
    expect(link.adaptive_url).toBeTruthy()
    expect(link.proxies_url).toContain('/proxies.yaml')
    expect(link.singbox_url).toContain('/sing-box.json')
    expect(link.v2ray_url).toContain('/v2ray.txt')

    const access = await (await service(request('/users/usr-1/subscription-access'))).json()
    expect(access.user_id).toBe('usr-1')
    expect(Array.isArray(access.items)).toBe(true)

    const pastISO = new Date(now - 60_000).toISOString()
    const u = await (await service(request('/users/usr-12'))).json()
    await service(request('/users/usr-12/metadata', 'POST', {
      version: u.metadata_version,
      display_name: u.display_name,
      note: u.note,
      expires_at: pastISO,
      quota_limit_bytes: '1073741824',
    }, 'meta-exp-00000001'))
    const blockedEnable = await service(request('/users/usr-12/enable', 'POST', { revision: u.revision, reason: '尝试启用过期账号' }, 'ena-exp-00000001'))
    expect(blockedEnable.status).toBe(409)

    const quotaLimit = (10n * 1073741824n).toString()
    const u4 = await (await service(request('/users/usr-5'))).json()
    expect(u4.quota_state).toBe('warning')
    expect(u4.quota_used_percent).toBe(82)
    await service(request('/users/usr-5/metadata', 'POST', {
      version: u4.metadata_version,
      display_name: u4.display_name,
      note: u4.note,
      expires_at: u4.expires_at,
      quota_limit_bytes: quotaLimit,
    }, 'meta-quota-exceed-01'))
    const u4Dis = await (await service(request('/users/usr-5'))).json()
    expect(u4Dis.quota_state).toBe('exceeded')
    await service(request('/users/usr-5/disable', 'POST', { revision: u4Dis.revision, reason: '模拟超额停用' }, 'dis-quota-000001'))
    const blockedQuota = await service(request('/users/usr-5/enable', 'POST', { revision: u4Dis.revision + 1, reason: '超额时尝试恢复' }, 'ena-quota-blk-01'))
    expect(blockedQuota.status).toBe(409)
    expect((await blockedQuota.json()).code).toBe('USER_QUOTA_EXCEEDED')
    const resetRes = await (await service(request('/users/usr-5/quota-reset', 'POST', { version: u4Dis.metadata_version, reason: '重置配额测试' }, 'quota-reset-0001'))).json()
    expect(resetRes).toMatchObject({ saved: true, quota_used_bytes: '0' })
    const u4Reset = await (await service(request('/users/usr-5'))).json()
    expect(u4Reset.quota_state).toBe('normal')
    expect(u4Reset.quota_used_bytes).toBe('0')
    const enabledAfterReset = await service(request('/users/usr-5/enable', 'POST', { revision: u4Reset.revision, reason: '重置后启用' }, 'ena-quota-ok-001'))
    expect(enabledAfterReset.status).toBe(202)
  })
  it('节点路由禁止等号且节点任务重试要求幂等键与失败状态', async () => {
    const service = createDemoService()
    const nodesPage = await (await service(request('/nodes'))).json()
    const nodeId = nodesPage.items[0].id as string

    const badRoute = await service(request(`/nodes/${nodeId}/routes`, 'POST', {
      routes: [{ inbound_id: '*', route_label: 'HK=01', server_override: '', port_override: 0 }],
    }, 'route-bad-key-0001'))
    expect(badRoute.status).toBe(422)
    expect((await badRoute.json()).code).toBe('INVALID_REQUEST')

    const cfg = await (await service(request(`/nodes/${nodeId}/config`))).json()
    const submitted = await (await service(request('/node-jobs', 'POST', {
      kind: 'check',
      expected_version: cfg.version,
      inspection_id: '',
      draft: cfg.draft,
    }, 'submit-job-key-0001'))).json()

    const missingKeyRetry = await service(request(`/node-jobs/${submitted.job_id}/retry`, 'POST'))
    expect(missingKeyRetry.status).toBe(400)
    expect((await missingKeyRetry.json()).code).toBe('KEY_REQUIRED')

    const notFailedRetry = await service(request(`/node-jobs/${submitted.job_id}/retry`, 'POST', undefined, 'retry-demo-key-0001'))
    expect(notFailedRetry.status).toBe(409)
    expect((await notFailedRetry.json()).code).toBe('JOB_NOT_FAILED')
  })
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
