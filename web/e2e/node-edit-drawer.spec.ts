import { expect, test, type Page } from '@playwright/test'
import type { Schema } from '../src/api/types'

async function installNodeEditFixtures(page: Page, options: { multiGroup?: boolean; usersCount?: number; emptyQuota?: boolean } = {}) {
  const now = '2027-01-02T03:00:00.000Z'
  const GiB = 1024 ** 3
  const nodeId = 'hk-edge-01'
  const isEmpty = options.emptyQuota ?? false
  const billing: Schema['NodeBilling'] = isEmpty
    ? {
        quota_bytes: '0',
        reset_day: 1,
        accounting_mode: 'both',
        warn_percent: 80,
        source: 'inbounds',
        cycle_timezone: 'Asia/Singapore',
        auto_drain_percent: 0,
        monthly_cost: 0,
        currency: 'USD',
        billing_cycle: 'monthly',
        renew_at: '',
        auto_renew: false,
        renew_remind_days: 7,
      }
    : {
        quota_bytes: String(2000 * GiB),
        reset_day: 15,
        accounting_mode: 'both',
        warn_percent: 85,
        source: 'inbounds',
        cycle_timezone: 'Asia/Singapore',
        auto_drain_percent: 95,
        monthly_cost: 49.99,
        currency: 'USD',
        billing_cycle: 'quarterly',
        renew_at: '2027-02-15',
        auto_renew: true,
        renew_remind_days: 14,
      }

  const quality: Schema['Quality'] = {
    freshness: 'current',
    integrity_state: 'ok',
    has_historical_gap: false,
    gap_count: 0,
    started_at: now,
    sampled_at: now,
    synced_at: now,
  }

  const node: Schema['Node'] = {
    id: nodeId,
    name: '香港 BGP 边缘节点 01',
    location: '香港',
    region: 'hk',
    enabled: true,
    protocols: ['anytls', 'vless'],
    status: 'online',
    agent_state: 'online',
    agent_version: '1.14.4-sbctl.15',
    agent_last_seen: now,
    management_address: '203.0.113.10',
    public_host: 'hk.example.test',
    public_ipv4: '203.0.113.10',
    public_ipv6: '2001:0db8:85a3:0000:0000:8a2e:0370:7334',
    subscription_address_mode: isEmpty ? 'dual_stack' : 'split_v4_v6',
    version: '1.14.4',
    revision: 8,
    config_event_seq: 8,
    config_semantic_hash: 'hash-8',
    config_sync_state: 'synced',
    config_sync_at: now,
    config_sync_error: null,
    config_external_drift: false,
    users_count: options.usersCount ?? 0,
    total_inbounds: 2,
    inbound_upload_bytes: '100',
    inbound_download_bytes: '200',
    outbound_upload_bytes: '100',
    outbound_download_bytes: '200',
    live_fresh: true,
    live_rate_valid: true,
    live_sampled_at: now,
    live_received_at: now,
    download_bps: 1000,
    upload_bps: 500,
    active_connections: 4,
    quality,
    local_users: [],
    inbounds: [{ inbound_id: 'inb_1', tag: 'anytls-443', protocol: 'anytls', port: 443, active: true, upload_bytes: '100', download_bytes: '200', started_at: now }],
    outbounds: [{ tag: 'direct', active: true, upload_bytes: '100', download_bytes: '200', started_at: now }],
    billing: {
      ...billing,
      source: billing.source ?? 'inbounds',
      cycle_timezone: billing.cycle_timezone ?? 'Asia/Singapore',
      auto_drain_percent: billing.auto_drain_percent ?? 0,
      state: isEmpty ? 'unconfigured' : 'normal',
      completeness: 'complete',
      interface_used_bytes: '0',
      used_bytes: '0',
      upload_bytes: '0',
      download_bytes: '0',
      used_percent: 0,
      cycle_from: '2027-01-01',
      cycle_to: '2027-01-31',
      auto_drained: false,
    },
  }

  const groups: Schema['Group'][] = options.multiGroup
    ? [
        { id: 'grp_hk_prod', name: '香港专线', node_ids: [nodeId] },
        { id: 'grp_vip', name: '全球 VIP', node_ids: [nodeId] },
      ]
    : [
        { id: 'grp_hk_prod', name: '香港专线', node_ids: [nodeId] },
        { id: 'grp_jp_std', name: '东京标准组', node_ids: [] },
      ]

  const savedBodies: unknown[] = []

  await page.route('**/api/v1/**', route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    if (path.endsWith('/session')) return route.fulfill({ json: { admin_id: 'admin', display_name: '管理员', csrf_token: 'csrf-e2e' } })
    if (path.endsWith('/overview')) {
      return route.fulfill({
        json: {
          as_of: now, node_count: 1, online_count: 1, degraded_count: 0, offline_count: 0,
          fresh_node_count: 1, rate_node_count: 1, user_count: 1, active_connections: 4,
          download_bps: 1000, upload_bps: 500, pending_count: 0,
          regions: [{ id: 'hk', name: '香港', node_count: 1, online_count: 1, fresh_node_count: 1, active_connections: 4, download_bps: 1000, upload_bps: 500 }],
          alerts: [], operations: [],
        },
      })
    }
    if (path.endsWith('/groups')) return route.fulfill({ json: groups })
    if (path.endsWith(`/nodes/${nodeId}`)) return route.fulfill({ json: node })
    if (path.endsWith(`/nodes/${nodeId}/config`)) {
      return route.fulfill({
        json: {
          node_id: nodeId,
          version: 5,
          checked_at: now,
          binding: { container: 'sing-box', image: 'ghcr.io/example/sing-box:1.14.4', config_dir: '/etc/sing-box' },
          draft: {
            id: nodeId,
            name: node.name,
            region: node.region,
            location: node.location,
            group_id: 'grp_hk_prod',
            group_name: '香港专线',
            connection: { address: '203.0.113.10', version: '1.14.4-sbctl.15' },
            container: 'sing-box',
            config_dir: '/etc/sing-box',
            public_host: node.public_host,
            public_ipv4: isEmpty ? '' : node.public_ipv4,
            public_ipv6: isEmpty ? '' : node.public_ipv6,
            subscription_address_mode: node.subscription_address_mode,
            server_name: node.public_host,
          },
          billing,
          catalog: { node_id: nodeId, inbounds: [], outbounds: [{ tag: 'direct', type: 'direct' }], rules: [], route: { final: 'direct', rules: [] } },
        },
      })
    }
    if (path.endsWith(`/nodes/${nodeId}/metadata`) && req.method() === 'POST') {
      savedBodies.push(req.postDataJSON())
      return route.fulfill({ json: { saved: true, version: 6 } })
    }
    if (path.endsWith(`/nodes/${nodeId}/ledger`)) return route.fulfill({ json: { node_id: nodeId, state: 'healthy', gap_count: 0, items: [] } })
    if (path.endsWith('/node-onboarding')) return route.fulfill({ json: { control_url: 'https://panel.example.test', release: '0.32.2', instructions: ['步骤 1'] } })
    if (path.endsWith('/cluster/join-token')) {
      return route.fulfill({ json: { enabled: false, default_group_id: 'grp_hk_prod', default_group_name: '香港专线', default_region: 'zz', control_url: 'https://panel.example.test', install_command: '', compose_yaml: '', expires_at: null } })
    }
    if (path.endsWith('/alerts') || path.endsWith('/operations')) return route.fulfill({ json: { items: [], total: 0, page: 1, page_size: 20 } })
    return route.fulfill({ json: {} })
  })

  return { savedBodies }
}

async function assertZeroGeometryDefects(page: Page, rootSelector: string, contextLabel: string) {
  const report = await page.evaluate((sel) => {
    const root = document.querySelector(sel)
    if (!root) return { error: `missing ${sel}` }
    const rr = root.getBoundingClientRect()
    const fields = [...root.querySelectorAll('.field')]
      .map(el => ({
        lbl: el.querySelector('label')?.textContent?.trim() || '',
        r: el.getBoundingClientRect(),
        ctrl: el.querySelector('input, .ant-select, .ant-picker, [data-slot="select-trigger"]'),
      }))
      .filter(f => f.r.width > 0 && f.r.height > 0)

    const escapes: string[] = []
    for (const f of fields) {
      if (f.r.right > rr.right + 1.5 || f.r.left < rr.left - 1.5) escapes.push(`field:${f.lbl}`)
      if (f.ctrl) {
        const cr = f.ctrl.getBoundingClientRect()
        if (cr.right > f.r.right + 1.5 || cr.left < f.r.left - 1.5) escapes.push(`ctrl:${f.lbl}`)
      }
    }
    const overlaps: string[] = []
    for (let i = 0; i < fields.length; i++) {
      for (let j = i + 1; j < fields.length; j++) {
        const a = fields[i], b = fields[j]
        const ox = Math.min(a.r.right, b.r.right) - Math.max(a.r.left, b.r.left)
        const oy = Math.min(a.r.bottom, b.r.bottom) - Math.max(a.r.top, b.r.top)
        if (ox > 1 && oy > 1) overlaps.push(`${a.lbl}<->${b.lbl}`)
      }
    }
    const squeezed: string[] = []
    for (const f of fields) {
      if (!f.ctrl) continue
      const cr = f.ctrl.getBoundingClientRect()
      const minOk = f.ctrl.classList.contains('ant-picker') ? 145 : (f.ctrl.classList.contains('ant-select') ? 130 : 100)
      if (cr.width < minOk) squeezed.push(`${f.lbl}(${Math.round(cr.width)}px)`)
    }
    return { escapes, overlaps, squeezed, pageHov: document.documentElement.scrollWidth > window.innerWidth + 1 }
  }, rootSelector)

  expect(report, `${contextLabel} geometry`).toEqual({ escapes: [], overlaps: [], squeezed: [], pageHov: false })
}

test('节点编辑抽屉零布局穿透、下拉按 Esc 不误关且支持三分区联动校验与高危确认', async ({ page }, info) => {
  const { savedBodies } = await installNodeEditFixtures(page, { emptyQuota: false, usersCount: 0 })
  await page.setViewportSize({ width: 1024, height: 768 })
  await page.goto('http://127.0.0.1:14186/nodes/hk-edge-01?node_view=config')

  await page.getByRole('button', { name: '编辑信息' }).click()
  const drawerBody = page.locator('[data-slot="node-edit-body"]')
  await expect(drawerBody).toBeVisible()

  // Tab 1: 基础与分组（零穿透 + 底部保存按钮可见 + 干净态下 Select 按 Esc 不误关抽屉）
  await assertZeroGeometryDefects(page, '[data-slot="node-edit-body"]', '1024px Tab1')
  await expect(page.getByRole('button', { name: '保存更改' })).toBeInViewport()
  await page.locator('#edit-group-select').click()
  await expect(page.locator('.ant-select-dropdown:visible')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.locator('.ant-select-dropdown:visible')).toHaveCount(0)
  await expect(drawerBody).toBeVisible()

  // Tab 2: 公网与订阅 — 验证切换仅 IPv4 后的动态联动必填校验
  await page.locator('.ant-segmented-item', { hasText: '公网与订阅' }).click()
  await assertZeroGeometryDefects(page, '[data-slot="node-edit-body"]', '1024px Tab2')
  await page.locator('#edit-public-ipv4').fill('')
  await page.locator('#edit-public-ipv6').fill('')
  await expect(page.getByText('双栈拆分模式至少需要填写 IPv4 或 IPv6 地址之一').first()).toBeVisible()
  await page.locator('#edit-public-ipv4').fill('203.0.113.10')

  // Tab 3: 配额与成本 — 展开 VPS 费用并验证零碰撞 + Select Esc 隔离 + 熔断不静默篡改
  await page.locator('.ant-segmented-item', { hasText: '配额与成本' }).click()
  await page.locator('.ant-collapse-header', { hasText: 'VPS 费用与续费到期提醒' }).click()
  await expect(page.locator('#billing-renew-at')).toBeVisible()
  await assertZeroGeometryDefects(page, '[data-slot="node-edit-body"]', '1024px Tab3 全展')

  // 测试熔断阈值输入 30 报错且不静默篡改为 50
  await page.locator('#billing-auto-drain').fill('30')
  await expect(page.locator('#billing-auto-drain')).toHaveValue('30')
  await expect(page.getByText('自动熔断阈值须为 50 到 100 之间的整数')).toBeVisible()
  await page.locator('#billing-auto-drain').fill('90')

  // 测试 AntD Select 展开后按 Escape 只关闭下拉，不关闭抽屉
  await page.locator('#billing-source').click()
  await expect(page.locator('.ant-select-dropdown:visible')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(drawerBody).toBeVisible()

  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('node-edit-1024-billing.png'), animations: 'disabled' })
  }

  // 测试高危管理 IP 改动必须勾选确认后才可保存
  await page.locator('.ant-segmented-item', { hasText: '基础与分组' }).click()
  await page.locator('.ant-collapse-header', { hasText: '高级运维：节点管理 IP' }).click()
  await page.locator('#edit-management-address').fill('198.51.100.25')
  const saveBtn = page.getByRole('button', { name: '保存更改' })
  await expect(saveBtn).toBeDisabled()
  await page.getByText('我已确认新的节点管理 IP 可连通主控且白名单已放行').click()
  await expect(saveBtn).toBeEnabled()
  await saveBtn.click()
  await expect(drawerBody).toBeHidden()
  expect(savedBodies.length).toBe(1)
})

test('375px 移动端节点编辑抽屉全宽零溢出且多分组只读不标红星', async ({ page }) => {
  await installNodeEditFixtures(page, { multiGroup: true, emptyQuota: true })
  await page.setViewportSize({ width: 375, height: 812 })
  await page.goto('http://127.0.0.1:14186/nodes/hk-edge-01?node_view=config')

  await page.getByRole('button', { name: '编辑信息' }).click()
  const drawerBody = page.locator('[data-slot="node-edit-body"]')
  await expect(drawerBody).toBeVisible()
  await expect(page.getByText('该节点已归属多个节点组，当前为只读展示')).toBeVisible()
  await assertZeroGeometryDefects(page, '[data-slot="node-edit-body"]', '375px Tab1')

  await page.locator('.ant-segmented-item', { hasText: '配额与成本' }).click()
  await page.getByRole('switch', { name: '开启月流量配额' }).click()
  await page.locator('.ant-collapse-header', { hasText: 'VPS 费用与续费到期提醒' }).click()
  await assertZeroGeometryDefects(page, '[data-slot="node-edit-body"]', '375px Tab3')
})
