import { test, expect } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

for (const width of [375, 1440]) test(`板块职责、协议清单和双向跳转 ${width}px`, async ({ page }, testInfo) => {
  await page.setViewportSize({ width, height: 1000 })
  await page.emulateMedia({ colorScheme: width === 375 ? 'dark' : 'light', reducedMotion: 'reduce' })
  const errors: string[] = []
  page.on('pageerror', error => errors.push(error.message))
  const data = fixtures(Date.now()), n = data.nodes[0], user = data.users[0]
  n.inbounds = Array.from({ length: 19 }, (_, i) => ({ tag: `vmess-${i}`, protocol: 'vmess', port: 23000 + i, active: true, started_at: n.quality.started_at!, upload_bytes: '1024', download_bytes: '4096' }))
  n.inbounds.push({ ...n.inbounds[0], tag: 'retired-inbound', active: false })
  n.total_inbounds = 19
  await page.addInitScript(data => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...data, requests: {}, signedIn: true })), data)
  await page.goto('/')
  await expect(page.getByRole('region', { name: '板块入口' })).toBeVisible()
  await expect(page.getByRole('button', { name: /选择统计日期/ })).toHaveCount(0)
  if (width === 375) {
    await page.getByRole('button', { name: '打开导航', exact: true }).click()
    const nav = page.getByRole('navigation', { name: '移动导航' })
    for (const label of ['工作台', '运维', '系统']) {
      const group = nav.getByRole('group', { name: label, exact: true })
      await expect(group).toBeVisible()
      expect(await group.getByRole('link').count()).toBeGreaterThan(0)
    }
    await nav.getByRole('link', { name: '节点', exact: true }).click()
  } else {
    const nav = page.getByRole('navigation', { name: '主导航' })
    await nav.getByRole('link', { name: '节点', exact: true }).click()
  }
  await expect(page.getByRole('heading', { name: '节点与协议' })).toBeVisible()
  await page.getByRole('textbox', { name: '搜索节点名称或编号…' }).fill(n.name)
  await expect(page.locator('#main-content')).toContainText('19 个入口')
  await expect(page.locator('#main-content')).not.toContainText('受管用户累计')
  await page.getByRole('link', { name: new RegExp(n.name) }).filter({ visible: true }).first().click()
  await page.getByRole('navigation', { name: '节点工作区' }).getByRole('button', { name: '配置与协议' }).click()
  await expect(page.getByRole('heading', { name: 'sing-box 管理' })).toBeVisible()
  const inventory = page.getByRole('region', { name: '协议入口', exact: true })
  await expect(inventory).toContainText('当前启用 19 个入口（1 种协议）')
  await expect(inventory).not.toContainText('retired-inbound')
  await expect(page.getByLabel('流量筛选')).toHaveCount(0)
  await inventory.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(inventory).toContainText('2 / 2 页')
  await inventory.getByRole('textbox', { name: '搜索协议入口' }).fill('23018')
  await expect(inventory).toContainText('vmess-18')
  await expect(inventory).toContainText('共 1 条记录')
  await inventory.getByRole('textbox', { name: '搜索协议入口' }).fill('not-found')
  await expect(inventory.getByRole('status')).toContainText('没有匹配的协议入口')
  await inventory.getByRole('button', { name: '清除筛选' }).click()
  await page.evaluate(() => window.scrollTo(0, 0))
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: testInfo.outputPath(`node-workspace-${width}.png`), fullPage: true })
  await page.getByRole('button', { name: '更新绑定', exact: true }).click()
  await page.getByRole('link', { name: '返回节点管理', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/nodes/${n.id}(?:\\?|$)`))
  await page.getByRole('link', { name: '查看节点流量', exact: true }).click()
  await expect(page.getByRole('combobox', { name: '筛选流量节点' })).toContainText(n.name)
  await expect(page.getByLabel('流量筛选')).toBeVisible()
  await page.getByRole('textbox', { name: '搜索流量记录' }).fill('vmess')
  await page.getByRole('link', { name: `管理节点：${n.name}` }).click()
  await expect(page).toHaveURL(new RegExp(`/nodes/${n.id}(?:\\?|$)`))
  await page.getByRole('navigation', { name: '节点工作区' }).getByRole('button', { name: '配置与协议' }).click()
  await expect(page.getByRole('textbox', { name: '搜索协议入口' })).toHaveValue('')
  await page.goto(`/users/${user.id}`)
  await page.getByRole('navigation', { name: '用户详情导航' }).getByRole('button', { name: '访问与交付' }).click()
  await expect(page.getByRole('heading', { name: '订阅交付' })).toBeVisible()
  await expect(page.locator('#main-content')).not.toContainText('已记录累计')
  await expect(page.getByRole('link', { name: '查看用户流量' })).toHaveCount(0)
  await page.goto('/settings')
  await expect(page.getByRole('heading', { name: '系统与安全' })).toBeVisible()
  await expect(page.getByText('0.2.0', { exact: true })).toHaveCount(0)
  expect(errors).toEqual([])
})

test('尚未同步的节点不会显示零入口为实际配置', async ({ page }) => {
  const data = fixtures(Date.now()), n = data.nodes[0], pending = data.nodes[1]
  n.status = 'degraded'; n.live_fresh = false
  n.inbounds = []; n.quality.freshness = 'unknown'; n.quality.sampled_at = null; n.quality.synced_at = null
  pending.status = 'offline'; pending.agent_state = 'unregistered'; pending.agent_last_seen = null; pending.live_fresh = false
  await page.addInitScript(data => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...data, requests: {}, signedIn: true })), data)
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes')
  const search = page.getByRole('textbox', { name: '搜索节点名称或编号…' })
  await search.fill(n.name)
  const row = page.getByRole('row').filter({ hasText: n.name })
  await expect(row).toContainText('需关注')
  await expect(row).toContainText('无采样')
  await search.fill(pending.name)
  const pendingRow = page.getByRole('row').filter({ hasText: pending.name })
  await expect(pendingRow.getByText('待登记', { exact: true })).toBeVisible()
  await page.goto(`/nodes/${n.id}?node_view=config`)
  const inventory = page.getByRole('region', { name: '协议入口', exact: true })
  await expect(inventory).toContainText('尚未收到节点协议列表')
  await expect(inventory).not.toContainText('当前启用 0 个入口')
})

test('已有节点绑定更新后保留结果并返回当前节点', async ({ page }) => {
  await page.goto('/nodes/sg-01/setup')
  await page.getByRole('button', { name: '检查连接与容器', exact: true }).click()
  await expect(page.getByText('实际运行信息', { exact: true })).toBeVisible()
  await expect(page.getByText('内核构建标识', { exact: true })).toBeVisible()
  await expect(page.getByText(/镜像和容器名称由 VPS 上的 Compose 管理/)).toBeVisible()
  await page.getByRole('checkbox', { name: '我确认接管此节点，并接受必要时的短暂重连。' }).check()
  await page.getByRole('button', { name: '确认更新绑定', exact: true }).click()
  await expect(page.getByRole('heading', { name: '节点已接入' })).toBeVisible()
  await page.getByRole('link', { name: '查看节点详情' }).click()
  await expect(page).toHaveURL(/\/nodes\/sg-01(?:\?|$)/)
  await page.getByRole('navigation', { name: '节点工作区' }).getByRole('button', { name: '配置与协议' }).click()
  await expect(page.getByRole('region', { name: 'sing-box 管理' })).toContainText('sing-box')
})

test('VPS 网卡面板区分已测零、历史接口、基线和未启用', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 900 })
  await page.goto('/nodes/sg-01')
  const panel = page.getByRole('region', { name: 'VPS 网卡计量' })
  await expect(panel).toContainText('ens3采样新鲜')
  await expect(panel.getByText('0 B/s', { exact: true })).toBeVisible()
  await expect(panel).toContainText('本期接收 RX至少 8.00 MiB')
  await expect(panel).toContainText('历史缺口 1 次')
  await panel.getByRole('combobox', { name: '查看 VPS 网卡' }).click()
  await page.getByRole('option', { name: 'eth1', exact: true }).click()
  await expect(panel).toContainText('历史接口，已停止上报')
  await expect(panel.getByText('0 B/s', { exact: true })).toHaveCount(0)
  await page.goto('/nodes/sg-02')
  await expect(panel).toContainText('已建立基线，等待下一次采样')
  await expect(panel).toContainText('接收速率 RX未知')
  await page.goto('/nodes/jp-01')
  await expect(panel).toContainText('尚未收到网卡采样')
  await expect(panel.getByText('0 B/s', { exact: true })).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})

test('VPS 网卡登记仅在指定真实接口时生成对应 Compose 配置', async ({ page }) => {
  await page.goto('/nodes/new')
  await page.getByRole('textbox', { name: '锁定来源 IP（可选）' }).fill('100.70.0.99')
  await page.getByText('网络与标识（高级，默认自动填充）').click()
  const iface = page.getByRole('textbox', { name: '公网网卡（可选）' })
  await expect(iface).toHaveValue('')
  await iface.fill('wan.10')
  await page.getByRole('button', { name: '生成部署命令' }).click()
  const region = page.getByRole('region', { name: '单容器部署进度' })
  await region.getByText('查看 compose.yaml').click()
  await expect(region.getByRole('textbox', { name: 'compose.yaml' })).toHaveValue(/SBCTL_TRAFFIC_INTERFACE: "wan\.10"/)
})

test('备份列表只对不完整的恢复点显示警告', async ({ page }) => {
  const backups = [true, false].map((incomplete, i) => ({
    name: `snapshot-${i}`, path: `/data/backups/snapshot-${i}`, incomplete,
    created_at: new Date().toISOString(), version: '0.13.5', audit_sequence: 42, size_bytes: 8192,
  }))
  await page.addInitScript(data => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify(data)), {
    ...fixtures(Date.now()), requests: {}, signedIn: true, backups,
  })
  await page.goto('/settings?settings_view=backup')
  const warning = '文件不完整，无法恢复'
  await expect(page.locator('li').filter({ hasText: 'snapshot-0' })).toContainText(warning)
  await expect(page.locator('li').filter({ hasText: 'snapshot-1' })).not.toContainText(warning)
})
