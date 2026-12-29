import { test, expect } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'
import { demoTraffic, demoTrafficConnections, demoTrafficLive, demoTrafficMinutes } from '../src/demo/traffic'

test('实时监控按有效节点计数，缺样与测得零流量分别显示', async ({ page }) => {
  const seed = fixtures(Date.now())
  let reporting = false
  let rateNodes = 0
  await page.route('**/api/v1/**', async route => {
    const url = new URL(route.request().url())
    if (url.pathname.endsWith('/session')) return route.fulfill({ json: { admin_id: 'test', display_name: '测试', csrf_token: 'test' } })
    if (url.pathname.endsWith('/nodes')) return route.fulfill({ json: { items: seed.nodes, page: 1, page_size: 50, total: seed.nodes.length } })
    if (url.pathname.endsWith('/traffic')) return route.fulfill({ json: demoTraffic(seed, url.searchParams, Date.now()) })
    if (url.pathname.endsWith('/live')) {
      const now = Date.now()
      const history = reporting ? [6_000, 4_000, 2_000, 0].map(offset => ({ timestamp: new Date(now - offset).toISOString(), upload_bps: 0, download_bps: 0, active_connections: 1, sampled_nodes: 1, rate_nodes: offset === 4_000 ? 0 : rateNodes })) : []
      return route.fulfill({ json: { as_of: new Date(now).toISOString(), sampled_at: history.at(-1)?.timestamp ?? null, fresh_node_count: reporting ? 1 : 0, rate_node_count: rateNodes, expected_node_count: 3, upload_bps: 0, download_bps: 0, active_connections: reporting ? 1 : 0, nodes: [], history, active_items: [] } })
    }
    return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: 'test' } })
  })
  await page.goto('http://127.0.0.1:14186/usage')
  const panel = page.getByRole('region', { name: '实时速率与活跃连接' })
  await expect(panel).toContainText('采样覆盖 0/3 台')
  await expect(panel).toContainText('暂无实时采样')
  await expect(panel).not.toContainText('0 B/s')
  reporting = true
  await expect(panel).toContainText('采样覆盖 1/3 台', { timeout: 10_000 })
  await expect(panel).toContainText('等待下一次速率采样')
  await expect(panel.getByRole('button', { name: '1 活跃连接' })).toBeVisible()
  await expect(panel).not.toContainText('0 B/s')
  await expect(panel.getByRole('img', { name: '实时上下行速率脉冲曲线' })).toHaveCount(0)
  rateNodes = 1
  await expect(panel).toContainText('0 B/s')
  await expect(panel.getByRole('img', { name: '实时上下行速率脉冲曲线' }).locator('g')).toHaveCount(2)
})

test('首次采样时总览、节点和分钟报表保留连接数，账期显示待归属上界', async ({ page }) => {
  const seed = fixtures(Date.now()), node = seed.nodes[0]
  seed.nodes = [node]
  Object.assign(node, { live_fresh: true, live_rate_valid: false, upload_bps: 0, download_bps: 0, active_connections: 2 })
  Object.assign(node.billing, { completeness: 'partial', state: 'unknown', quota_bytes: '83886080', used_bytes: '0', used_percent: 0, boundary_upload_bytes: '104857600', boundary_download_bytes: '0' })
  await page.addInitScript(data => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...data, requests: {}, signedIn: true })), seed)
  await page.goto('/')
  const card = page.locator('.metric-card').filter({ hasText: '实时总吞吐' })
  await expect(card).toContainText('等待下一次速率采样')
  await expect(card).toContainText('2 活跃连接')
  await expect(card).not.toContainText('0 B/s')
  await page.goto(`/nodes/${node.id}`)
  await expect(page.getByText('等待下一次速率采样', { exact: true })).toBeVisible()
  await expect(page.getByText(/跨账期归属待定/)).toContainText('100.00 MiB')
  await page.goto(`/usage?node=${node.id}&minute_range=60`)
  const minutes = page.getByRole('region', { name: '分钟回看' })
  await expect(minutes).toContainText('0/60 分钟有采样')
  await minutes.getByRole('combobox', { name: '分钟趋势指标' }).click()
  await page.getByRole('option', { name: '平均活跃连接数' }).click()
  await expect(minutes).toContainText('56/60 分钟有采样')
})

for (const width of [375, 1440]) test(`实时目标钻取、连接筛选和分钟回看 ${width}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 950 })
  await page.goto('/usage')
  const views = page.getByRole('navigation', { name: '流量视图' })
  const live = page.getByRole('region', { name: '实时活跃目标排行' })
  const history = page.getByRole('region', { name: '连接明细' })
  await expect(live.getByRole('button', { name: '查看 example-1.com 的历史连接' })).toBeVisible()
  await expect(history).toHaveCount(0)
  await views.getByRole('button', { name: '统计', exact: true }).click()
  await page.getByRole('navigation', { name: '统计维度' }).getByRole('button', { name: '历史连接', exact: true }).click()
  await expect(live).toHaveCount(0)
  await expect(page.getByRole('button', { name: '选择统计日期：最近 24 小时' })).toBeVisible()
  await history.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page).toHaveURL(/conn_page=2/)
  await views.getByRole('button', { name: '实时', exact: true }).click()
  await expect(page).toHaveURL(/conn_page=2/)
  await live.getByRole('button', { name: '查看 example-1.com 的历史连接' }).click()
  await expect(history.getByRole('button', { name: '移除域名条件' })).toBeVisible()
  await expect(views.getByRole('button', { name: '统计', exact: true })).toHaveAttribute('aria-current', 'page')
  await expect(page.getByRole('navigation', { name: '统计维度' }).getByRole('button', { name: '历史连接', exact: true })).toHaveAttribute('aria-current', 'page')
  await expect(page).not.toHaveURL(/conn_page=2/)
  await history.getByRole('combobox', { name: '连接筛选维度' }).click()
  await page.getByRole('option', { name: '目标端口', exact: true }).click()
  await history.getByRole('textbox', { name: '精确筛选值' }).fill('443')
  await history.getByRole('button', { name: '添加条件' }).click()
  await history.getByRole('combobox', { name: '历史排行维度' }).click()
  await page.getByRole('option', { name: '目标 IP', exact: true }).click()
  await history.getByRole('combobox', { name: '历史排行指标' }).click()
  await page.getByRole('option', { name: '下载', exact: true }).click()
  await expect(history.getByRole('button', { name: '筛选目标 IP 192.0.2.10' })).toBeVisible()
  const [rankFile] = await Promise.all([page.waitForEvent('download'), history.getByRole('button', { name: '导出排行前 1 项' }).click()])
  expect(rankFile.suggestedFilename()).toBe('sbctl-history-rank-destination_ips-download.csv')
  await page.reload()
  await expect(history.getByRole('button', { name: '移除目标端口条件' })).toBeVisible()
  await expect(history.getByRole('combobox', { name: '历史排行指标' })).toContainText('下载')
  await history.getByRole('button', { name: '清除连接条件' }).click()
  await expect(history.getByRole('button', { name: '移除域名条件' })).toHaveCount(0)
  await views.getByRole('button', { name: '实时', exact: true }).click()
  await page.getByRole('navigation', { name: '实时模式' }).getByRole('button', { name: '分钟回看', exact: true }).click()
  const minutes = page.getByRole('region', { name: '分钟回看' })
  await expect(minutes.getByRole('img', { name: '持久化分钟趋势' })).toBeVisible()
  await minutes.getByRole('button', { name: '6 小时', exact: true }).click()
  await minutes.getByRole('button', { name: '更早', exact: true }).click()
  await expect(page).toHaveURL(/minute_to=/)
  await minutes.getByRole('button', { name: '回到最近' }).click()
  await expect(page).not.toHaveURL(/minute_to=/)
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})

test('SSE 中断后恢复轮询，离开实时板块关闭连接且只请求所选报表', async ({ page }) => {
  const now = Date.now(), seed = fixtures(now), requested: string[] = []
  await page.clock.install()
  await page.addInitScript(() => {
    class StreamFixture {
      onmessage?: (frame: { data: string }) => void
      onerror?: () => void
      receive = (event: Event) => {
        const data = (event as CustomEvent<string>).detail
        if (data) this.onmessage?.({ data })
        else this.onerror?.()
      }
      constructor() {
        window.addEventListener('traffic-test-frame', this.receive)
        document.documentElement.dataset.streamOpen = 'yes'
      }
      close() {
        window.removeEventListener('traffic-test-frame', this.receive)
        document.documentElement.dataset.streamOpen = 'no'
      }
    }
    Object.defineProperty(window, 'EventSource', { value: StreamFixture })
  })
  await page.route('**/api/v1/**', route => {
    const url = new URL(route.request().url()), path = url.pathname
    requested.push(path)
    if (path.endsWith('/session')) return route.fulfill({ json: { admin_id: 'test', display_name: '测试', csrf_token: 'test' } })
    if (path.endsWith('/nodes')) return route.fulfill({ json: { items: seed.nodes, page: 1, page_size: 50, total: seed.nodes.length } })
    if (path.endsWith('/traffic/live')) return route.fulfill({ json: demoTrafficLive(seed, url.searchParams, Date.now()) })
    if (path.endsWith('/traffic/live/minutes')) return route.fulfill({ json: demoTrafficMinutes(seed, url.searchParams, Date.now()) })
    if (path.endsWith('/traffic/connections')) return route.fulfill({ json: demoTrafficConnections(seed, url.searchParams, Date.now()) })
    return route.fulfill({ json: demoTraffic(seed, url.searchParams, Date.now()) })
  })
  await page.goto('http://127.0.0.1:14186/usage')
  const live = page.getByRole('region', { name: '实时速率与活跃连接' })
  await expect(live).toContainText('轮询同步')
  expect(requested).not.toContain('/api/v1/traffic')
  expect(requested).not.toContain('/api/v1/traffic/live/minutes')
  expect(requested).not.toContain('/api/v1/traffic/connections')
  const packet = JSON.stringify(demoTrafficLive(seed, new URLSearchParams(), now))
  await page.evaluate(data => { window.dispatchEvent(new CustomEvent('traffic-test-frame', { detail: data })) }, packet)
  await expect(live).toContainText('实时流')
  const before = requested.filter(path => path.endsWith('/traffic/live')).length
  await page.evaluate(() => { window.dispatchEvent(new CustomEvent('traffic-test-frame')) })
  await expect.poll(() => requested.filter(path => path.endsWith('/traffic/live')).length).toBeGreaterThan(before)
  await expect(live).toContainText('轮询同步')
  await page.clock.fastForward(4_000)
  await expect(page.locator('html')).toHaveAttribute('data-stream-open', 'yes')
  await page.getByRole('navigation', { name: '实时模式' }).getByRole('button', { name: '分钟回看', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-stream-open', 'no')
  await expect(page.getByRole('region', { name: '分钟回看' })).toContainText('分钟有采样')
  expect(requested).not.toContain('/api/v1/traffic')
  expect(requested).not.toContain('/api/v1/traffic/connections')
})
