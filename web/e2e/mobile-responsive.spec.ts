import { expect, test, type Page } from '@playwright/test'
import type { Schema } from '../src/api/types'

async function installMobileFixtures(page: Page) {
  const now = new Date().toISOString()
  const quality: Schema['Quality'] = {
    freshness: 'current',
    integrity_state: 'ok',
    has_historical_gap: false,
    gap_count: 0,
    started_at: now,
    sampled_at: now,
    synced_at: now,
  }
  const sampleNode: Schema['Node'] = {
    id: 'hk-edge-01',
    name: '香港 BGP 边缘节点',
    location: '香港',
    region: 'hk',
    enabled: true,
    protocols: ['anytls', 'vless'],
    status: 'online',
    agent_state: 'online',
    agent_version: '1.14.4-sbctl.13',
    agent_last_seen: now,
    management_address: '203.0.113.10',
    public_host: 'hk.example.test',
    version: '1.14.4',
    revision: 6,
    config_event_seq: 6,
    config_semantic_hash: 'hash-6',
    config_sync_state: 'synced',
    config_sync_at: now,
    config_sync_error: null,
    config_external_drift: false,
    users_count: 12,
    total_inbounds: 2,
    inbound_upload_bytes: '85899345920',
    inbound_download_bytes: '257698037760',
    outbound_upload_bytes: '85899345920',
    outbound_download_bytes: '257698037760',
    live_fresh: true,
    live_rate_valid: true,
    live_sampled_at: now,
    live_received_at: now,
    download_bps: 1_540_000,
    upload_bps: 420_000,
    active_connections: 38,
    quality,
    local_users: [],
    inbounds: [
      { tag: 'anytls-in', protocol: 'anytls', port: 443, active: true, upload_bytes: '100', download_bytes: '200', started_at: now },
      { tag: 'vless-in', protocol: 'vless', port: 8443, active: true, upload_bytes: '100', download_bytes: '200', started_at: now },
    ],
    outbounds: [{ tag: 'direct', active: true, upload_bytes: '100', download_bytes: '200', started_at: now }],
    billing: {
      state: 'normal',
      completeness: 'complete',
      accounting_mode: 'both',
      reset_day: 1,
      warn_percent: 80,
      source: 'inbounds',
      interface_used_bytes: '0',
      quota_bytes: String(1000 * 1024 * 1024 * 1024),
      used_bytes: String(320 * 1024 * 1024 * 1024),
      upload_bytes: String(80 * 1024 * 1024 * 1024),
      download_bytes: String(240 * 1024 * 1024 * 1024),
      used_percent: 32,
      cycle_from: '2027-01-01',
      cycle_to: '2027-01-31',
      cycle_timezone: 'Asia/Singapore',
      auto_drain_percent: 0,
      auto_drained: false,
    },
  }

  const sampleUser: Schema['User'] = {
    id: 'usr_mobile_01',
    display_name: '移动端测试用户',
    note: 'VIP 专线测试',
    status: 'active',
    archived: false,
    archived_at: null,
    created_at: now,
    revision: 2,
    metadata_version: 1,
    node_count: 2,
    subscription_state: 'published',
    subscription_generation: 1,
    quality,
    quota_state: 'normal',
    quota_limit_bytes: String(200 * 1024 * 1024 * 1024),
    quota_used_bytes: String(48 * 1024 * 1024 * 1024),
    quota_upload_bytes: String(12 * 1024 * 1024 * 1024),
    quota_download_bytes: String(36 * 1024 * 1024 * 1024),
    quota_used_percent: 24,
    expires_at: null,
    group_ids: ['grp_hk'],
  }

  const sampleConn: Schema['TrafficConnection'] = {
    connection_id: 'conn_m1',
    node_id: 'hk-edge-01',
    inbound_id: 'inb_1',
    inbound: 'anytls-in',
    inbound_type: 'anytls',
    network: 'tcp',
    domain: 'api.github.com',
    destination: '140.82.114.6:443',
    destination_ip: '140.82.114.6',
    destination_port: 443,
    source: '222.172.244.80:51234',
    source_ip: '222.172.244.80',
    source_geo: {
      source: 'geocn',
      country: '中国',
      country_code: 'CN',
      subdivision: '云南省',
      city: '昆明市',
      district: '盘龙区',
      isp: '电信',
    },
    destination_geo: {
      source: 'maxmind',
      country: '美国',
      country_code: 'US',
      city: '旧金山',
      accuracy_radius_km: 50,
    },
    outbound: 'direct',
    outbound_type: 'direct',
    chain: ['direct'],
    rule: 'final',
    upload_bytes: '409600',
    download_bytes: '2048000',
    upload_bps: 12000,
    download_bps: 88000,
    started_at: now,
    closed_at: now,
  }

  await page.route('**/api/v1/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/session')) {
      return route.fulfill({ json: { admin_id: 'admin', display_name: '管理员', csrf_token: 'csrf-mobile' } })
    }
    if (path.endsWith('/overview')) {
      return route.fulfill({
        json: {
          as_of: now,
          node_count: 1,
          online_count: 1,
          degraded_count: 0,
          offline_count: 0,
          fresh_node_count: 1,
          rate_node_count: 1,
          user_count: 1,
          active_connections: 38,
          download_bps: 1_540_000,
          upload_bps: 420_000,
          pending_count: 0,
          regions: [{ id: 'hk', name: '香港', node_count: 1, online_count: 1, fresh_node_count: 1, active_connections: 38, download_bps: 1_540_000, upload_bps: 420_000 }],
          alerts: [],
          operations: [{
            id: 'op_1',
            kind: 'grant_update',
            subject: '移动端测试用户',
            state: 'completed',
            created_at: now,
            updated_at: now,
            subscription_state: 'published',
            targets: [{ node_id: 'hk-edge-01', node_name: '香港 BGP 边缘节点', state: 'verified', updated_at: now }],
          }],
        },
      })
    }
    if (path.endsWith('/overview/costs')) {
      return route.fulfill({ json: { has_configured: false, totals_by_currency: [], upcoming_renewals: [], nodes: [] } })
    }
    if (path.endsWith('/overview/daily-traffic')) {
      const reqUrl = new URL(route.request().url())
      const days = Math.max(1, Math.min(90, Number(reqUrl.searchParams.get('days')) || 7))
      const baseMs = Date.parse('2027-01-02T00:00:00+08:00')
      const items = Array.from({ length: days }, (_, idx) => {
        const d = new Date(baseMs - (days - 1 - idx) * 86_400_000)
        const date = new Date(d.getTime() + 8 * 3600_000).toISOString().slice(0, 10)
        const up = BigInt(idx + 1) * 1_073_741_824n
        const down = BigInt(idx + 2) * 3_221_225_472n
        return {
          date,
          upload_bytes: up.toString(),
          download_bytes: down.toString(),
          total_bytes: (up + down).toString(),
          status: idx === 0 ? 'partial' : 'complete',
        }
      })
      const totalUp = items.reduce((acc, item) => acc + BigInt(item.upload_bytes), 0n)
      const totalDown = items.reduce((acc, item) => acc + BigInt(item.download_bytes), 0n)
      return route.fulfill({
        json: {
          timezone: 'Asia/Singapore',
          days,
          from: items[0].date,
          to: items[items.length - 1].date,
          node_count: 1,
          known_days: items.length,
          complete_days: Math.max(0, items.length - 1),
          total_upload_bytes: totalUp.toString(),
          total_download_bytes: totalDown.toString(),
          total_bytes: (totalUp + totalDown).toString(),
          as_of: now,
          today: items[items.length - 1],
          items,
        },
      })
    }
    if (path.endsWith('/nodes')) {
      return route.fulfill({ json: { items: [sampleNode], total: 1, page: 1, page_size: 20 } })
    }
    if (path.endsWith('/groups')) {
      return route.fulfill({ json: [{ id: 'grp_hk', name: '香港专线', node_ids: ['hk-edge-01'] }] })
    }
    if (path.endsWith('/users')) {
      return route.fulfill({
        json: {
          items: [sampleUser],
          total: 1,
          page: 1,
          page_size: 20,
          attention_counts: { expiring_7d: 0, expired: 0, quota_warning: 0, quota_exceeded: 0, ip_exceeded: 0 },
        },
      })
    }
    if (path.endsWith('/traffic/live')) {
      return route.fulfill({
        json: {
          as_of: now,
          sampled_at: now,
          fresh_node_count: 1,
          expected_node_count: 1,
          rate_node_count: 1,
          download_bps: 1_540_000,
          upload_bps: 420_000,
          active_connections: 1,
          history: [{ timestamp: now, download_bps: 1_540_000, upload_bps: 420_000, active_connections: 1, sampled_nodes: 1, rate_nodes: 1 }],
          nodes: [{ node_id: 'hk-edge-01', fresh: true, download_bps: 1_540_000, upload_bps: 420_000, active_connections: 1 }],
          rankings: {
            domains: [{ name: 'api.github.com', upload_bps: 12000, download_bps: 88000, active_connections: 1, upload_bytes: '409600', download_bytes: '2048000' }],
            destination_ips: [],
          },
          active_items: [sampleConn],
        },
      })
    }
    if (path.endsWith('/traffic/connections')) {
      return route.fulfill({
        json: {
          items: [sampleConn],
          total: 1,
          page: 1,
          page_size: 20,
          retention_days: 90,
          from: now.slice(0, 10),
          to: now.slice(0, 10),
          as_of: now,
          upload_bytes: '409600',
          download_bytes: '2048000',
          summary: {
            domains: [{ name: 'api.github.com', upload_bytes: '409600', download_bytes: '2048000', connections: 1 }],
            destinations: [],
            outbounds: [{ name: 'direct', upload_bytes: '409600', download_bytes: '2048000', connections: 1 }],
            rules: [{ name: 'final', upload_bytes: '409600', download_bytes: '2048000', connections: 1 }],
            source_ips: [{ name: '222.172.244.80', upload_bytes: '409600', download_bytes: '2048000', connections: 1, geo: sampleConn.source_geo }],
          },
          source_ip_regions: [{
            key: 'CN:云南省',
            label: '中国 · 云南省',
            country: '中国',
            country_code: 'CN',
            subdivision: '云南省',
            unique_ips: 1,
            ipv4_ips: 1,
            ipv6_ips: 0,
            connections: 1,
            upload_bytes: '409600',
            download_bytes: '2048000',
            cities: [{ label: '昆明市', unique_ips: 1, connections: 1, upload_bytes: '409600', download_bytes: '2048000', sample_ips: ['222.172.244.80'] }],
            top_ips: [{ ip: '222.172.244.80', family: 'ipv4', location: '云南省 · 昆明市 · 盘龙区', network: '电信', connections: 1, upload_bytes: '409600', download_bytes: '2048000' }],
          }],
          history_gap: false,
          ip_geolocation: { world: 'ready', china_ipv4: 'ready', china_ipv6: 'ready' },
        },
      })
    }
    if (path.endsWith('/audit/policy')) {
      return route.fulfill({ json: { managed_rules_count: 0, rules: [] } })
    }
    if (path.endsWith('/alerts')) {
      return route.fulfill({ json: { items: [], total: 0, page: 1, page_size: 20 } })
    }
    if (path.endsWith('/operations')) {
      return route.fulfill({ json: { items: [], total: 0, page: 1, page_size: 20 } })
    }
    if (path.endsWith('/system/health')) {
      return route.fulfill({
        json: {
          version: '0.32.2',
          sqlite: '3',
          journal: 'wal',
          uptime_seconds: 1200,
          worker_running: true,
          worker_alive: true,
          counts: { nodes: 1, users: 1, operations: 1 },
          storage: { control_db_bytes: 102400, traffic_db_bytes: 204800, connection_retention_days: 90 },
          agents: { total: 1, online: 1, offline: 0, unregistered: 0 },
          open_alerts: 0,
          alert_webhook: { configured: false, pending: 0, retrying: 0, oldest_event_unix: null },
          backup_dir: '/data/backups',
          backups: [],
        },
      })
    }
    if (path.endsWith('/settings/ip-geo')) {
      return route.fulfill({
        json: {
          enabled: true,
          reloaded_at: now,
          world: { status: 'ready', configured: true, managed: true, precision: 'city', database_type: 'GeoLite2-City', database_date: '2026-12-30', file_size_bytes: 48_000_000 },
          asn: { status: 'ready', configured: true, managed: true, precision: 'asn', database_type: 'GeoLite2-ASN', database_date: '2026-12-30', file_size_bytes: 9_000_000 },
          china_ipv4: { status: 'ready', configured: true, managed: true, precision: 'high', database_type: 'qqwry.ipdb', database_date: '2026-12-31', file_size_bytes: 42_000_000 },
          china_ipv6: { status: 'ready', configured: true, managed: true, precision: 'high', database_type: 'GeoCN', database_date: '2026-12-31', file_size_bytes: 9_000_000 },
          updater: {
            preset: 'high_precision_bundle',
            maxmind_edition: 'geolite2',
            maxmind_account_id: '',
            has_maxmind_license_key: false,
            world_url: '',
            asn_url: '',
            china_ipv4_url: '',
            china_ipv6_url: '',
            has_auth_header: false,
            auto_update: true,
            update_interval_days: 7,
            last_update_at: now,
            last_update_status: 'ok',
            last_update_error: '',
            updated_at: now,
          },
        },
      })
    }
    if (path.endsWith('/settings/node-failover') || path.endsWith('/settings/system-upgrade') || path.endsWith('/settings/agent-access')) {
      return route.fulfill({ json: {} })
    }
    return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: path } })
  })
}

async function assertNoHorizontalOverflow(page: Page, contextLabel: string) {
  const metrics = await page.evaluate(() => ({
    scrollWidth: document.documentElement.scrollWidth,
    innerWidth: window.innerWidth,
  }))
  expect(metrics.scrollWidth, `${contextLabel} should not horizontally overflow`).toBeLessThanOrEqual(metrics.innerWidth)
}

test('375px 移动端全核心页面零横向溢出、底栏导航顺畅且业务抽屉全宽可用', async ({ page }, info) => {
  await page.setViewportSize({ width: 375, height: 812 })
  await installMobileFixtures(page)

  // 1. 总览 + 底部主导航栏 + 更多抽屉
  await page.goto('http://127.0.0.1:14186/')
  const bottomNav = page.getByRole('navigation', { name: '移动端主导航' })
  await expect(bottomNav).toBeVisible()
  await expect(page.getByRole('heading', { name: '全局总览' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '每日总流量' })).toBeVisible()
  await assertNoHorizontalOverflow(page, '总览页')
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('mobile-01-overview.png'), animations: 'disabled' })
  }

  // 打开「更多」侧边抽屉进入系统设置
  await bottomNav.getByRole('button', { name: '打开导航' }).click()
  const navDrawer = page.getByRole('dialog')
  await expect(navDrawer).toBeVisible()
  await navDrawer.getByRole('link', { name: '系统' }).click()
  await expect(page.getByRole('heading', { name: '系统与安全' })).toBeVisible()
  await expect(page.getByRole('radiogroup', { name: '选择离线 IP 数据库方案' })).toBeVisible()
  await assertNoHorizontalOverflow(page, '系统设置页')

  // 2. 通过底栏切到节点列表 + 验证节点预览全宽抽屉
  await bottomNav.getByRole('link', { name: '节点' }).click()
  await expect(page.getByRole('heading', { name: '节点与协议' })).toBeVisible()
  await assertNoHorizontalOverflow(page, '节点列表页')
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('mobile-02-nodes.png'), animations: 'disabled' })
  }
  await page.getByRole('button', { name: '快速预览节点：香港 BGP 边缘节点' }).click()
  const nodeDrawer = page.getByRole('dialog')
  await expect(nodeDrawer).toBeVisible()
  const drawerBox = await nodeDrawer.boundingBox()
  expect(drawerBox?.width ?? 0).toBeLessThanOrEqual(375)
  await assertNoHorizontalOverflow(page, '节点预览抽屉')
  await page.keyboard.press('Escape')

  // 3. 通过底栏切到用户列表
  await bottomNav.getByRole('link', { name: '用户' }).click()
  await expect(page.getByRole('heading', { name: '用户与授权' })).toBeVisible()
  await assertNoHorizontalOverflow(page, '用户列表页')

  // 4. 历史连接 + 来源地区 + 全宽详情抽屉
  await page.goto('http://127.0.0.1:14186/usage?traffic_view=connections')
  await expect(page.getByText('来源地区')).toBeVisible()
  await assertNoHorizontalOverflow(page, '历史连接页')
  await page.getByText('来源地区').click()
  await expect(page.getByRole('button', { name: /中国 · 云南省/ })).toBeVisible()
  await assertNoHorizontalOverflow(page, '来源地区面板')
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('mobile-03-connections.png'), animations: 'disabled' })
  }

  // 5. 实时监控（验证移动端卡片视图无溢出）
  await page.goto('http://127.0.0.1:14186/usage?traffic_view=live')
  await expect(page.getByRole('heading', { name: '实时监控' })).toBeVisible()
  await assertNoHorizontalOverflow(page, '实时监控页')
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('mobile-04-live.png'), animations: 'disabled' })
  }

  // 6. 告警中心 & 操作记录
  await page.goto('http://127.0.0.1:14186/alerts')
  await expect(page.getByRole('heading', { name: '告警中心' })).toBeVisible()
  await assertNoHorizontalOverflow(page, '告警中心页')

  await page.goto('http://127.0.0.1:14186/operations')
  await expect(page.getByRole('heading', { name: '操作记录', exact: true })).toBeVisible()
  await assertNoHorizontalOverflow(page, '操作记录页')
})
