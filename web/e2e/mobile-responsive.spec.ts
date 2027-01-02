import { expect, test, type Page } from '@playwright/test'
import type { Schema } from '../src/api/types'

async function installMobileFixtures(page: Page, options: { longNodeName?: boolean } = {}) {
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
    name: options.longNodeName ? '香港-HK-BGP-IPLC-Enterprise-Primary-01 核心生产主力节点' : '香港 BGP 边缘节点',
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
    if (path.endsWith('/traffic/live/stream')) {
      return route.fulfill({ status: 200, contentType: 'text/event-stream', body: ': ok\n\n' })
    }
    if (path.endsWith('/traffic/live')) {
      const liveItems = [1, 2, 3, 4].map(i => ({
        ...sampleConn,
        connection_id: `conn_m${i}`,
        source_ip: `119.142.201.${180 + i}`,
        source: `119.142.201.${180 + i}:${51230 + i}`,
        download_bps: 3_500_000 - i * 450_000,
        upload_bps: 120_000 - i * 10_000,
      }))
      return route.fulfill({
        json: {
          as_of: now,
          sampled_at: now,
          fresh_node_count: 4,
          expected_node_count: 4,
          rate_node_count: 4,
          download_bps: 4_300_000,
          upload_bps: 190_000,
          active_connections: 566,
          history: [
            { timestamp: new Date(Date.now() - 120_000).toISOString(), download_bps: 1_200_000, upload_bps: 110_000, active_connections: 410, sampled_nodes: 4, rate_nodes: 4 },
            { timestamp: new Date(Date.now() - 60_000).toISOString(), download_bps: 6_800_000, upload_bps: 280_000, active_connections: 520, sampled_nodes: 4, rate_nodes: 4 },
            { timestamp: now, download_bps: 4_300_000, upload_bps: 190_000, active_connections: 566, sampled_nodes: 4, rate_nodes: 4 },
          ],
          nodes: [
            { node_id: 'hk-edge-01', fresh: true, download_bps: 2_400_000, upload_bps: 90_000, active_connections: 210 },
            { node_id: 'sg-edge-02', fresh: true, download_bps: 1_100_000, upload_bps: 50_000, active_connections: 156 },
            { node_id: 'jp-edge-03', fresh: true, download_bps: 520_000, upload_bps: 30_000, active_connections: 120 },
            { node_id: 'us-edge-04', fresh: true, download_bps: 280_000, upload_bps: 20_000, active_connections: 80 },
          ],
          rankings: {
            domains: [
              { name: 'rr3---sn-qja5m5-5h.googlevideo.com', upload_bps: 12_000, download_bps: 3_360_000, active_connections: 14, upload_bytes: '409600', download_bytes: '20480000' },
              { name: 'api.github.com', upload_bps: 18_000, download_bps: 420_000, active_connections: 9, upload_bytes: '204800', download_bytes: '4096000' },
              { name: 'cdn.cloudflare.net', upload_bps: 8_000, download_bps: 260_000, active_connections: 7, upload_bytes: '102400', download_bytes: '2048000' },
              { name: 'assets.openai.com', upload_bps: 6_000, download_bps: 140_000, active_connections: 5, upload_bytes: '51200', download_bytes: '1024000' },
            ],
            destination_ips: [],
          },
          active_items: liveItems,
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
    if (path.endsWith('/routing/templates')) {
      return route.fulfill({
        json: {
          rule_set_catalog: [],
          templates: [{
            id: 'tpl_long',
            name: '默认全局分流模板-Enterprise-Routing-Template-Long-Name-Test（含 OpenAI 与流媒体规则集）',
            description: '国内直连，流媒体与 AI 服务自动分流至指定落地出口',
            builtin: true,
            updated_at: now,
            final_outbound: 'direct',
            rule_sets: [],
            rules: [{ id: 'r1', name: 'OpenAI', enabled: true, match_type: 'domain_suffix', values: ['openai.com'], action: 'route', outbound: 'direct' }],
          }],
          node_bindings: [{
            node_id: 'hk-edge-01',
            node_name: '香港-HK-BGP-IPLC-Enterprise-Primary-01 核心生产主力节点',
            region: 'hk',
            location: '香港',
            status: 'online',
            sync_state: 'drifted',
            compiled_rule_count: 1,
            rule_set_count: 0,
            available_outbounds: ['direct', 'block'],
            binding: { template_ids: ['tpl_long'], outbound_vars: {}, disabled_rule_ids: [], custom_rules: [], final_outbound: 'direct' },
          }],
          drifted_count: 1,
        },
      })
    }
    if (path.endsWith('/audit')) {
      return route.fulfill({
        json: {
          items: [{ id: 1, actor: 'admin', action: 'update_node', target_id: 'hk-edge-01', created_at: now, summary: '更新节点设置' }],
          total: 1,
          page: 1,
          page_size: 20,
        },
      })
    }
    if (path.endsWith('/settings/failover')) {
      return route.fulfill({ json: { enabled: false, probe_fail_threshold: 3, agent_offline_minutes: 5, isolated_nodes: [] } })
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

  // 1. 总览 + 底部主导航栏 + 全屏监控大屏移动端防重叠校验 + 更多抽屉
  await page.goto('http://127.0.0.1:14186/')
  const bottomNav = page.getByRole('navigation', { name: '移动端主导航' })
  await expect(bottomNav).toBeVisible()
  await expect(page.getByRole('heading', { name: '全局总览' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '每日总流量' })).toBeVisible()
  await assertNoHorizontalOverflow(page, '总览页')
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('mobile-01-overview.png'), animations: 'disabled' })
  }

  // 打开移动端全屏监控大屏，验证折线图与右侧榜单严格垂直顺排、无重叠、无高度裁切
  await page.getByRole('button', { name: '监控大屏' }).click()
  const wallboard = page.getByRole('dialog', { name: '全屏监控大屏' })
  await expect(wallboard).toBeVisible()
  await assertNoHorizontalOverflow(page, '移动端监控大屏')
  const wbLayout = await wallboard.evaluate(root => {
    const names = ['globe', 'chart', 'sources', 'domains', 'nodes'] as const
    return Object.fromEntries(names.map(name => {
      const el = root.querySelector(`[data-wallboard-panel="${name}"]`) as HTMLElement | null
      if (!el) return [name, null]
      const r = el.getBoundingClientRect()
      return [name, {
        top: r.top,
        bottom: r.bottom,
        height: r.height,
        clientHeight: el.clientHeight,
        scrollHeight: el.scrollHeight,
      }]
    }))
  })
  expect(wbLayout.globe && wbLayout.chart && wbLayout.sources && wbLayout.domains && wbLayout.nodes).toBeTruthy()
  expect(wbLayout.globe!.bottom).toBeLessThanOrEqual(wbLayout.chart!.top + 1)
  expect(wbLayout.chart!.bottom).toBeLessThanOrEqual(wbLayout.sources!.top + 1)
  expect(wbLayout.sources!.bottom).toBeLessThanOrEqual(wbLayout.domains!.top + 1)
  expect(wbLayout.domains!.bottom).toBeLessThanOrEqual(wbLayout.nodes!.top + 1)
  expect(wbLayout.sources!.scrollHeight).toBeLessThanOrEqual(wbLayout.sources!.clientHeight + 1)
  expect(wbLayout.domains!.scrollHeight).toBeLessThanOrEqual(wbLayout.domains!.clientHeight + 1)
  expect(wbLayout.nodes!.scrollHeight).toBeLessThanOrEqual(wbLayout.nodes!.clientHeight + 1)
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('mobile-01b-wallboard.png'), animations: 'disabled' })
  }
  await wallboard.getByRole('button', { name: '退出' }).click()
  await expect(wallboard).toBeHidden()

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

test('360px 窄屏与 768px 平板端长名称卡片、分流模板、IP 归属地库、实时连接与下拉面板零横向裁剪', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 800 })
  await installMobileFixtures(page, { longNodeName: true })

  const assertPanelsNoHorizontalClip = async (label: string) => {
    const clipped = await page.evaluate(() => {
      return [...document.querySelectorAll('section.panel, [data-wallboard-panel="nodes"]')]
        .map(el => ({
          aria: el.getAttribute('aria-label') || el.getAttribute('data-wallboard-panel') || 'panel',
          scrollWidth: el.scrollWidth,
          clientWidth: el.clientWidth,
        }))
        .filter(item => item.clientWidth > 0 && item.scrollWidth > item.clientWidth + 2)
    })
    expect(clipped, `${label} should have zero horizontally clipped panels`).toEqual([])
  }

  // 1. 监控大屏 360px 窄屏节点速率行不贴边/不裁切
  await page.goto('http://127.0.0.1:14186/')
  await page.getByRole('button', { name: '监控大屏' }).click()
  const wallboard = page.getByRole('dialog', { name: '全屏监控大屏' })
  await expect(wallboard).toBeVisible()
  const wbRowRightGap = await wallboard.evaluate(root => {
    const sec = root.querySelector('[data-wallboard-panel="nodes"]')
    const lastCol = sec?.querySelector('li > span:last-child')
    if (!sec || !lastCol) return -1
    return sec.getBoundingClientRect().right - lastCol.getBoundingClientRect().right
  })
  expect(wbRowRightGap).toBeGreaterThanOrEqual(8)
  await assertPanelsNoHorizontalClip('360px 监控大屏')
  await wallboard.getByRole('button', { name: '退出' }).click()

  // 2. 节点舰队矩阵 (/nodes?nodes_view=matrix) 无横向裁切
  await page.goto('http://127.0.0.1:14186/nodes?nodes_view=matrix')
  await expect(page.getByText('分组维度：')).toBeVisible()
  await assertNoHorizontalOverflow(page, '360px 节点矩阵')
  await assertPanelsNoHorizontalClip('360px 节点矩阵')

  // 3. 分流模板与节点绑定 (/nodes?nodes_view=routing) 在 360px 与 768px 均无横向裁切
  await page.goto('http://127.0.0.1:14186/nodes?nodes_view=routing')
  await expect(page.getByRole('heading', { name: '通用分流规则模板' })).toBeVisible()
  await assertNoHorizontalOverflow(page, '360px 分流模板')
  await assertPanelsNoHorizontalClip('360px 分流模板')

  // 4. 实时连接卡片 (/usage?traffic_view=live) 无横向裁切
  await page.goto('http://127.0.0.1:14186/usage?traffic_view=live')
  await expect(page.locator('#traffic-live-connections')).toBeVisible()
  await assertNoHorizontalOverflow(page, '360px 实时监控')
  await assertPanelsNoHorizontalClip('360px 实时监控')

  // 5. 连接筛选来源 IP 下拉面板在 360px 视口内完整展示（不超出左/右视口）
  await page.goto('http://127.0.0.1:14186/usage?traffic_view=connections')
  await page.locator('[aria-label="按来源 IP 筛选"]').click()
  const dropdown = page.locator('.ant-select-dropdown:visible').first()
  await expect(dropdown).toBeVisible()
  const ddBox = await dropdown.boundingBox()
  expect(ddBox).not.toBeNull()
  expect(ddBox!.x).toBeGreaterThanOrEqual(0)
  expect(ddBox!.x + ddBox!.width).toBeLessThanOrEqual(360.5)
  await page.keyboard.press('Escape')

  // 6. 审计日志筛选栏在 360px 下下拉框不越界重叠
  await page.goto('http://127.0.0.1:14186/operations?ops_view=audit')
  await expect(page.getByRole('region', { name: '全局审计日志' })).toBeVisible()
  const auditFilterEscapes = await page.evaluate(() => {
    const sec = document.querySelector('section[aria-label="全局审计日志"]')
    if (!sec) return ['missing']
    const selects = [...sec.querySelectorAll('.ant-select')]
    return selects
      .map(s => {
        const sr = s.getBoundingClientRect()
        const pr = s.parentElement!.getBoundingClientRect()
        return sr.right > pr.right + 2 ? `${Math.round(sr.right)}>${Math.round(pr.right)}` : null
      })
      .filter(Boolean)
  })
  expect(auditFilterEscapes).toEqual([])

  // 7. 离线 IP 归属地库在 360px（卡片不裁切）与 768px（查询按钮不越界）均正常
  await page.goto('http://127.0.0.1:14186/settings?settings_view=health')
  await expect(page.getByRole('radiogroup', { name: '选择离线 IP 数据库方案' })).toBeVisible()
  await assertPanelsNoHorizontalClip('360px 离线 IP 归属地库')

  await page.setViewportSize({ width: 768, height: 1024 })
  await page.goto('http://127.0.0.1:14186/nodes?nodes_view=routing')
  await expect(page.getByRole('heading', { name: '节点分流绑定' })).toBeVisible()
  await assertPanelsNoHorizontalClip('768px 分流模板')

  await page.goto('http://127.0.0.1:14186/settings?settings_view=health')
  await expect(page.getByRole('button', { name: '查询' })).toBeVisible()
  const lookupOverflow = await page.evaluate(() => {
    const btn = [...document.querySelectorAll('button')].find(b => b.textContent?.trim() === '查询')
    if (!btn || !btn.parentElement) return 'missing'
    const br = btn.getBoundingClientRect()
    const pr = btn.parentElement.getBoundingClientRect()
    return br.right > pr.right + 2 ? `${Math.round(br.right)}>${Math.round(pr.right)}` : null
  })
  expect(lookupOverflow).toBeNull()
})
