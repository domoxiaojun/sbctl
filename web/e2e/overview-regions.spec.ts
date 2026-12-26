import { expect, test } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

for (const width of [375, 1440]) test(`下方并列显示所有已部署地区实时总况，不过滤全局 ${width}px`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 950 })
  await page.emulateMedia({ colorScheme: width === 375 ? 'dark' : 'light' })
  const data = fixtures(Date.now())
  data.nodes = data.nodes.slice(0, 15).map((node, i) => ({
    ...node,
    region: i < 11 ? 'us' : i < 13 ? 'sg' : 'hk',
    location: i < 11 ? (i === 0 ? 'Virginia' : 'Oregon') : i < 13 ? '新加坡' : '中国香港',
    status: i === 1 ? 'degraded' : i === 2 ? 'offline' : 'online',
    live_fresh: i === 0 || i === 1 || i === 11,
    live_rate_valid: i === 0 || i === 11,
    upload_bps: i === 0 ? 20 : 0,
    download_bps: i === 0 ? 80 : 0,
    active_connections: i === 0 ? 3 : i === 1 ? 2 : i === 11 ? 9 : 0,
  }))
  await page.addInitScript(value => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({
    ...value, signedIn: true, requests: {},
  })), data)
  await page.goto('/')
  const digest = page.getByRole('region', { name: '地区实时总况', exact: true })
  await expect(digest.getByRole('heading', { level: 3 })).toHaveText(['美国', '新加坡', '中国香港'])
  await expect(digest.getByRole('heading', { name: '日本' })).toHaveCount(0)

  const us = digest.getByRole('region', { name: '美国', exact: true })
  await expect(us).toContainText('11 台节点')
  await expect(us).toContainText('9/11 台正常')
  await expect(us).toContainText('80 B/s')
  await expect(us).toContainText('20 B/s')
  await expect(us).toContainText('5 活跃连接')
  await expect(us).toContainText('采样覆盖 2/11 台')
  await expect(us).toContainText('速率覆盖 1/11 台')
  const sg = digest.getByRole('region', { name: '新加坡', exact: true })
  await expect(sg.getByText('0 B/s', { exact: true })).toHaveCount(2)
  await expect(sg).toContainText('9 活跃连接')
  const hk = digest.getByRole('region', { name: '中国香港', exact: true })
  await expect(hk).toContainText('暂无实时采样')
  await expect(hk.getByText('0 B/s', { exact: true })).toHaveCount(0)

  const health = page.getByRole('region', { name: '网络状态', exact: true })
  await expect(health.locator('.atlas-health-figure')).toHaveText('13/15')
  const telemetry = page.getByRole('region', { name: '板块入口' })
  await expect(telemetry).toContainText('14 活跃连接')
  await expect(telemetry.locator('.atlas-rate-total')).toHaveText('100 B/s')
  await expect(telemetry).toContainText('速率覆盖 2/15 台')
  await page.evaluate(() => document.fonts.ready)
  const hero = await telemetry.boundingBox()
  const map = await page.locator('.atlas-view').boundingBox()
  if (width === 375) expect(map!.y).toBeGreaterThan(hero!.y + hero!.height)
  else expect(map!.x).toBeGreaterThanOrEqual(hero!.x + hero!.width - 1)
  const positions = await page.evaluate(() => ({
    global: document.querySelector('.atlas-surface')!.getBoundingClientRect().bottom,
    local: document.querySelector('.atlas-region-digest')!.getBoundingClientRect().top,
    fits: document.documentElement.scrollWidth <= innerWidth,
  }))
  expect(positions.local).toBeGreaterThan(positions.global)
  expect(positions.fits).toBe(true)
  await expect(page).toHaveURL(/\/$/)
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('overview-live.png'), animations: 'disabled', fullPage: true })
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await digest.screenshot({ path: info.outputPath('regional-live.png'), animations: 'disabled' })
})

test('没有登记节点时，不展示空地区统计', async ({ page }) => {
  const data = fixtures(Date.now())
  data.nodes = []
  await page.addInitScript(value => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({
    ...value, signedIn: true, requests: {},
  })), data)
  await page.goto('/')
  await expect(page.getByText('尚未登记节点', { exact: true })).toBeVisible()
  await expect(page.locator('.atlas-rate-total')).toHaveCount(0)
  await expect(page.getByRole('region', { name: '地区实时总况', exact: true })).toHaveCount(0)
})

test('十台节点示例：香港六台、美国两台、新加坡两台', async ({ page }, info) => {
  const data = fixtures(Date.now())
  data.nodes = data.nodes.slice(0, 10).map((node, i) => ({
    ...node, region: i < 6 ? 'hk' : i < 8 ? 'us' : 'sg', location: i < 6 ? '中国香港' : i < 8 ? '美国' : '新加坡',
    status: i === 0 ? 'offline' : 'online', live_fresh: i !== 0, live_rate_valid: i !== 0,
    upload_bps: i === 0 ? 0 : 150_000 * (i + 1), download_bps: i === 0 ? 0 : 1_000_000 * (i + 1),
    active_connections: i === 0 ? 0 : i + 1,
  }))
  await page.addInitScript(value => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({
    ...value, signedIn: true, requests: {},
  })), data)
  await page.goto('/')
  const digest = page.getByRole('region', { name: '地区实时总况', exact: true })
  await expect(digest.getByRole('region', { name: '中国香港' })).toContainText('6 台节点')
  await expect(digest.getByRole('region', { name: '美国' })).toContainText('2 台节点')
  await expect(digest.getByRole('region', { name: '新加坡' })).toContainText('2 台节点')
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await digest.screenshot({ path: info.outputPath('regional-6-2-2.png'), animations: 'disabled' })
  await page.evaluate(() => scrollTo(0, 0))
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('overview-6-2-2.png'), fullPage: true, animations: 'disabled' })
})
