import { expect, test } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'
import type { Schema } from '../src/api/types'

for (const width of [375, 1440]) test(`订阅发布明细与相邻版本 ${width}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 })
  const data = fixtures(Date.now()), user = data.users[0], node = data.nodes[0]
  const [anytls, tuic] = node.inbounds
  const entry = (inbound: typeof anytls): Schema['PublicationEntry'] => ({
    node_id: node.id, node_name: node.name, inbound_id: inbound.tag, tag: inbound.tag, protocol: inbound.protocol,
    client_name: `${node.id}-${inbound.protocol.toUpperCase()}`, server: node.public_host, port: inbound.port,
    sni: node.public_host, alpn: inbound.protocol === 'tuic' ? 'h3' : '', credential_generation: 1,
  })
  const first = { revision: 1, generation: 1, kind: 'published' as const, published_at: user.created_at, entries: [entry(anytls), entry(tuic)] }
  const second = { ...first, revision: 2, entries: [{ ...entry(anytls), port: 8443 }] }
  const state = { ...data, users: [user], authorizedNodes: { [user.id]: [node.id] }, publications: { [user.id]: [first, second] }, requests: {}, signedIn: true }
  await page.addInitScript(s => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify(s)), state)
  if (width === 375) {
    await page.goto(`/users/${user.id}?user_view=access`)
  } else {
    await page.goto('/users')
    await page.getByRole('link', { name: '管理详情：' + user.display_name, exact: true }).click()
    await page.getByRole('navigation', { name: '用户详情导航' }).getByRole('button', { name: '访问与交付', exact: true }).click()
  }
  await page.getByRole('button', { name: '发布明细与版本差异' }).click()
  const list = page.getByRole('region', { name: '版本入口清单' }), diff = page.getByRole('region', { name: '版本差异' })
  await expect(page.getByText('当前订阅 v2')).toBeVisible()
  await expect(list).toContainText('v2 · 已发布 1 个入口')
  await expect(list).not.toContainText('TUIC')
  await expect(page.getByRole('region', { name: '当前待处理入口' })).toContainText('等待节点验证')
  await expect(diff).toContainText('新增 0 · 移除 1 · 修改 1')
  await expect(diff).toContainText(`端口 ${anytls.port} → 8443`)
  await expect(diff).toContainText('TUIC')
  await page.getByRole('button', { name: '上一版' }).click()
  await expect(list).toContainText('v1 · 已发布 2 个入口')
  await expect(list).toContainText('TUIC')
  await expect(page.getByText('当前订阅 v2')).toBeVisible()
  await page.getByRole('button', { name: '下一版' }).click()
  await expect(diff).toContainText('与 v1 相比')
  await expect(page.getByText(/DEMO-NOT-A-SECRET/)).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})
