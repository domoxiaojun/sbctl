import { expect, test, type Page } from '@playwright/test'

async function installOverviewDailyFixtures(page: Page) {
  const now = '2027-01-02T03:13:07.000Z'
  await page.route('**/api/v1/**', route => {
    const reqUrl = new URL(route.request().url())
    const path = reqUrl.pathname
    if (path.endsWith('/session')) {
      return route.fulfill({ json: { admin_id: 'admin', display_name: '管理员', csrf_token: 'csrf-overview-daily' } })
    }
    if (path.endsWith('/overview')) {
      return route.fulfill({
        json: {
          as_of: now,
          node_count: 17,
          online_count: 17,
          degraded_count: 0,
          offline_count: 0,
          fresh_node_count: 17,
          rate_node_count: 17,
          user_count: 1,
          active_connections: 425,
          download_bps: 25_000,
          upload_bps: 372_600,
          pending_count: 0,
          regions: [
            { id: 'us', name: '美国', node_count: 6, online_count: 6, snapshot: { degraded_count: 0, offline_count: 0, fresh_node_count: 6, rate_node_count: 6, active_connections: 190, download_bps: 12_000, upload_bps: 180_000 } },
            { id: 'hk', name: '香港', node_count: 6, online_count: 6, snapshot: { degraded_count: 0, offline_count: 0, fresh_node_count: 6, rate_node_count: 6, active_connections: 135, download_bps: 8_000, upload_bps: 112_600 } },
            { id: 'jp', name: '日本', node_count: 5, online_count: 5, snapshot: { degraded_count: 0, offline_count: 0, fresh_node_count: 5, rate_node_count: 5, active_connections: 100, download_bps: 5_000, upload_bps: 80_000 } },
          ],
          alerts: [],
          operations: [],
        },
      })
    }
    if (path.endsWith('/overview/costs')) {
      return route.fulfill({ json: { has_configured: false, totals_by_currency: [], upcoming_renewals: [], nodes: [] } })
    }
    if (path.endsWith('/overview/daily-traffic')) {
      const days = Math.max(1, Math.min(90, Number(reqUrl.searchParams.get('days')) || 7))
      const baseMs = Date.parse('2027-01-02T00:00:00+08:00')
      const items = Array.from({ length: days }, (_, idx) => {
        const d = new Date(baseMs - (days - 1 - idx) * 86_400_000)
        const date = new Date(d.getTime() + 8 * 3600_000).toISOString().slice(0, 10)
        if (idx === 0 && days >= 7) {
          return { date, upload_bytes: null, download_bytes: null, total_bytes: null, status: 'unavailable' }
        }
        const upGiB = BigInt(((idx * 3) % 7) + 2)
        const downGiB = BigInt(((idx * 5) % 13) + 6)
        const up = upGiB * 1_073_741_824n
        const down = downGiB * 1_073_741_824n
        return {
          date,
          upload_bytes: up.toString(),
          download_bytes: down.toString(),
          total_bytes: (up + down).toString(),
          status: idx === 1 ? 'partial' : 'complete',
        }
      })
      const known = items.filter(item => item.status !== 'unavailable')
      const totalUp = known.reduce((acc, item) => acc + BigInt(item.upload_bytes!), 0n)
      const totalDown = known.reduce((acc, item) => acc + BigInt(item.download_bytes!), 0n)
      return route.fulfill({
        json: {
          timezone: 'Asia/Singapore',
          days,
          from: items[0].date,
          to: items[items.length - 1].date,
          node_count: 17,
          known_days: known.length,
          complete_days: known.filter(item => item.status === 'complete').length,
          total_upload_bytes: totalUp.toString(),
          total_download_bytes: totalDown.toString(),
          total_bytes: (totalUp + totalDown).toString(),
          as_of: now,
          today: items[items.length - 1],
          items,
        },
      })
    }
    if (path.endsWith('/traffic/live')) {
      return route.fulfill({
        json: {
          as_of: now,
          sampled_at: now,
          fresh_node_count: 17,
          expected_node_count: 17,
          rate_node_count: 17,
          download_bps: 25_000,
          upload_bps: 372_600,
          active_connections: 425,
          history: [],
          nodes: [],
          rankings: { domains: [], destination_ips: [] },
          active_items: [],
        },
      })
    }
    if (path.endsWith('/nodes')) {
      return route.fulfill({ json: { items: [], total: 0, page: 1, page_size: 20 } })
    }
    if (path.endsWith('/system/health')) {
      return route.fulfill({
        json: {
          version: '0.34.0',
          sqlite: '3',
          journal: 'wal',
          uptime_seconds: 1200,
          worker_running: true,
          worker_alive: true,
          counts: { nodes: 17, users: 1, operations: 0 },
          storage: { control_db_bytes: 102400, traffic_db_bytes: 204800, connection_retention_days: 90 },
          agents: { total: 17, online: 17, offline: 0, unregistered: 0 },
          open_alerts: 0,
          alert_webhook: { configured: false, pending: 0, retrying: 0, oldest_event_unix: null },
          backup_dir: '/data/backups',
          backups: [],
        },
      })
    }
    return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: path } })
  })
}

test('总览页每日总流量支持今日展示、日期切换、7/14/30天窗口与列表视图', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.addInitScript(() => {
    window.localStorage.setItem('sbctl-theme', 'dark')
  })
  await installOverviewDailyFixtures(page)

  await page.goto('http://127.0.0.1:14186/')
  const dailySection = page.locator('section.atlas-daily')
  await expect(dailySection).toBeVisible()
  await expect(dailySection.getByRole('heading', { name: '每日总流量' })).toBeVisible()
  await expect(dailySection.locator('.atlas-daily-date-chip')).toContainText('今日 · 01/02')

  // 默认展示今日总计、下载、上传（idx=6: up=6 GiB, down=10 GiB, total=16 GiB）
  await expect(dailySection.locator('.atlas-daily-total-value')).toContainText('16.00')
  await expect(dailySection.locator('.atlas-daily-split')).toContainText('10.00 GiB')
  await expect(dailySection.locator('.atlas-daily-split')).toContainText('6.00 GiB')

  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('desktop-dark-bars.png'), animations: 'disabled' })
  }

  // 点击前一天 2027-01-01，数值更新并出现「回今日」
  await dailySection.getByRole('button', { name: /2027-01-01/ }).click()
  await expect(dailySection.locator('.atlas-daily-date-chip')).toHaveText('01/01')
  await expect(dailySection.getByRole('button', { name: '回今日' })).toBeVisible()
  await dailySection.getByRole('button', { name: '回今日' }).click()
  await expect(dailySection.locator('.atlas-daily-date-chip')).toContainText('今日 · 01/02')

  // 切换 14 天和 30 天窗口
  await dailySection.getByRole('button', { name: '14天' }).click()
  await expect(dailySection.locator('.atlas-daily-bar-btn')).toHaveCount(14)
  await dailySection.getByRole('button', { name: '30天' }).click()
  await expect(dailySection.locator('.atlas-daily-bar-btn')).toHaveCount(30)
  await dailySection.getByRole('button', { name: '7天' }).click()
  await expect(dailySection.locator('.atlas-daily-bar-btn')).toHaveCount(7)

  // 切换至每日列表视图并核验无明细行不伪造成 0 B
  await dailySection.getByRole('button', { name: '每日列表' }).click()
  const table = dailySection.locator('table.atlas-daily-table')
  await expect(table).toBeVisible()
  await expect(table.locator('tbody tr')).toHaveCount(7)
  await expect(table.getByText('无明细')).toBeVisible()

  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('desktop-dark-table.png'), animations: 'disabled' })
  }

  // 切回柱状图并验证浅色主题无异常
  await dailySection.getByRole('button', { name: '柱状图' }).click()
  await page.evaluate(() => {
    document.documentElement.classList.remove('dark')
    document.documentElement.classList.add('light')
  })
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
    await page.screenshot({ path: info.outputPath('desktop-light-bars.png'), animations: 'disabled' })
  }
})
