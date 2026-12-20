import { defaultParseSearch } from '@tanstack/react-router'
import { expect, test } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'
import { calendarDate } from '../src/lib/traffic'

for (const width of [375, 1440]) test(`入口直达来源 IP，授权账号按节点和日期统计 ${width}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 980 })
  const now = Date.parse('2026-12-20T06:00:00Z'), today = calendarDate(now), seed = fixtures(now), node = seed.nodes[0]
  await page.clock.setFixedTime(now)
  const tag = 'sbctl-in-vless-9443'
  node.inbounds[0] = { ...node.inbounds[0], tag, port: 9443, protocol: 'vless', upload_bytes: '102400', download_bytes: '409600' }
  await page.addInitScript(data => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...data, requests:{}, signedIn:true })), seed)
  await page.goto(`/usage?traffic_view=ledger&node=${node.id}&from=${today}&to=${today}&conn_domain=older.example`)
  await page.getByRole('link', { name:`查看 ${tag} 来源 IP 排行` }).click()
  await expect.poll(() => defaultParseSearch(new URL(page.url()).search)).toMatchObject({ traffic_view:'connections', node:node.id, from:today, to:today, conn_inbound:tag, conn_dimension:'source_ips', conn_sort:'bytes' })
  expect(defaultParseSearch(new URL(page.url()).search)).not.toHaveProperty('conn_domain')
  await expect(page.getByRole('heading', { name:'热门来源 IP' })).toBeVisible()
  const rank = page.getByRole('button', { name:'筛选来源 IP 198.51.100.10' })
  await expect(rank).toContainText('1 条连接')
  await rank.click()
  await expect.poll(() => defaultParseSearch(new URL(page.url()).search)).toMatchObject({ conn_source_ip:'198.51.100.10' })
  await expect(page.getByRole('button', { name:'移除来源 IP条件' })).toBeVisible()

  await page.getByRole('button', { name:'授权用户', exact:true }).click()
  await expect.poll(() => defaultParseSearch(new URL(page.url()).search)).toMatchObject({ traffic_view:'managed-users', node:node.id, from:today, to:today })
  const managed = page.getByRole('region', { name:'授权用户流量排行' })
  await expect(managed.getByRole('table')).toBeVisible()
  await expect(managed.getByText('Mia', { exact:true })).toBeVisible()
  await expect(managed).toContainText('用户记录不完整')
  await page.getByRole('button', { name:'选择统计日期：今天' }).click()
  await page.getByRole('button', { name:'全部累计', exact:true }).click()
  await expect(managed).toContainText('全部累计')
  await expect(managed.getByText('Mia', { exact:true })).toBeVisible()
  await expect(managed.getByText(/用户记录不完整/)).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})
