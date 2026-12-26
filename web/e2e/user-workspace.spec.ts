import { expect, test } from '@playwright/test'
import { defaultParseSearch } from '@tanstack/react-router'
import { fixtures } from '../src/demo/fixtures'

for (const width of [375, 1440]) test('用户工作台保留列表范围并清除交付链接 ' + width + 'px', async ({ page }, testInfo) => {
  test.slow()
  await page.setViewportSize({ width, height: 1000 })
  await page.emulateMedia({ colorScheme: width === 375 ? 'dark' : 'light' })
  const data = fixtures(Date.now())
  const sample = data.users[0]
  data.users = Array.from({ length: 23 }, (_, i) => ({
    ...sample, id: 'usr-fixture-' + (i + 101), display_name: '验收成员 ' + (i + 101),
    status: 'active', subscription_state: 'published', archived: false,
  }))
  data.operations = []
  await page.addInitScript(input => {
    if (!sessionStorage.getItem('sbctl-f0-synthetic-state-v1')) {
      sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...input, requests: {}, signedIn: true }))
    }
  }, data)

  const params = new URLSearchParams({ q: '验收', status: 'active', archived: 'false', page: '2', page_size: '20', sort: 'name' })
  await page.goto('/users?' + params)
  const names = page.getByRole('link', { name: /^管理详情：验收成员 / })
  await expect(names).toHaveCount(3)
  await page.getByRole('button', { name: '全选本页用户' }).click()
  await expect(page.getByRole('group', { name: '批量选择' })).toContainText('已选 3 位')
  await page.getByRole('button', { name: '上一页', exact: true }).click()
  await expect(names).toHaveCount(20)
  await expect(page.getByRole('group', { name: '批量选择' })).not.toContainText('已选')
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(names).toHaveCount(3)
  await page.evaluate(() => window.scrollTo(0, 0))
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: testInfo.outputPath('users-list-' + width + '.png'), fullPage: true })

  await names.first().click()
  await expect(page.getByRole('heading', { name: '用户信息', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '订阅交付', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '禁用用户', exact: true })).toHaveCount(0)
  const nav = page.getByRole('navigation', { name: '用户详情导航' })
  const access = nav.getByRole('button', { name: '访问与交付', exact: true })
  await access.click()
  await expect(page).toHaveURL(/user_view=access/)
  await page.reload()
  await expect(access).toHaveAttribute('aria-current', 'page')
  await expect(page.getByRole('heading', { name: '订阅交付', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '管理记录', exact: true })).toHaveCount(0)
  await expect(page.locator('.subscription-box')).toHaveCount(0)
  await page.evaluate(() => window.scrollTo(0, 0))
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: testInfo.outputPath('user-access-' + width + '.png'), fullPage: true })
  await page.getByRole('button', { name: '获取订阅链接' }).click()
  await expect(page.getByRole('article', { name: 'Surge Proxy List 订阅' })).toBeVisible()
  const savedInBrowser = await page.evaluate(() => JSON.stringify({ ...sessionStorage, ...localStorage }))
  expect(savedInBrowser).not.toContain('DEMO-NOT-A-SECRET')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)

  await nav.getByRole('button', { name: '审计记录', exact: true }).click()
  await expect(page.getByRole('heading', { name: '管理记录', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '订阅拉取与防泄露审计', exact: true })).toBeVisible()
  await expect(page.locator('.subscription-box')).toHaveCount(0)
  await page.goBack()
  await expect(access).toHaveAttribute('aria-current', 'page')
  await expect(page.locator('.subscription-box')).toHaveCount(0)
  await page.getByRole('link', { name: '返回用户列表' }).click()
  await expect(names).toHaveCount(3)
  const returned = defaultParseSearch(new URL(page.url()).search) as Record<string, unknown>
  for (const [key, value] of params) expect(String(returned[key])).toBe(value)
  expect(returned.user_view).toBeUndefined()
  expect(returned.node_view).toBeUndefined()
})

test('已启用用户仍需等订阅确认发布后才能获取链接', async ({ page }) => {
  const data = fixtures(Date.now()), user = data.users[0]
  let published = false, requests = 0
  await page.route('**/api/v1/**', async route => {
    const url = new URL(route.request().url())
    const path = url.pathname.replace('/api/v1', '')
    const reply = (json: unknown) => route.fulfill({ json })
    const state = published ? 'published' : 'pending'
    if (path === '/session') return reply({ admin_id: 'test', display_name: '交付验收', csrf_token: 'fixture-csrf' })
    if (path === '/groups') return reply(data.groups)
    if (path === '/users/' + user.id) return reply({ ...user, status: 'active', subscription_state: state })
    if (path.endsWith('/subscription')) {
      return reply({ state, published_nodes: published ? 6 : 0, published_nodes_known: true, total_nodes: 6 })
    }
    if (path.endsWith('/subscription-link')) {
      expect(route.request().method()).toBe('POST')
      expect(route.request().headers()['x-csrf-token']).toBe('fixture-csrf')
      expect(route.request().headers()['idempotency-key']).toBeTruthy()
      expect(published).toBe(true)
      requests++
      return reply({ url: 'https://subscription.example.invalid/s/synthetic-first/surge.conf' })
    }
    return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: '无测试记录' } })
  })

  await page.goto('http://127.0.0.1:14186/users/' + user.id + '?user_view=access')
  const delivery = page.getByRole('region', { name: '订阅交付' })
  const reveal = delivery.getByRole('button', { name: '获取订阅链接', exact: true })
  await expect(page.getByText('已启用', { exact: true })).toBeVisible()
  await expect(delivery).toContainText('待发布')
  await expect(reveal).toBeDisabled()
  expect(requests).toBe(0)

  published = true
  await expect(delivery).toContainText('已发布')
  await expect(reveal).toBeEnabled()
  await reveal.click()
  await expect(delivery.getByRole('article')).toContainText('/synthetic-first/surge.conf')
  expect(requests).toBe(1)
})
