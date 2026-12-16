import { expect, test } from '@playwright/test'

test('会话过期后退出仍清除工作区，重新登录保留设置深链', async ({ page }) => {
  const key = 'sbctl-node-management:test'
  let logoutCount = 0
  await page.route('**/api/v1/session', route => {
    const method = route.request().method()
    if (method === 'DELETE') {
      logoutCount++
      return route.fulfill({ status: 401, json: { code: 'UNAUTHENTICATED', message: '请重新登录' } })
    }
    return route.fulfill({ json: { admin_id: 'test', display_name: '测试', csrf_token: method === 'POST' ? 'second' : 'first' } })
  })
  await page.goto('http://127.0.0.1:14186/settings?settings_view=preferences')
  const preferences = page.getByRole('region', { name: '界面外观与时区' })
  await expect(preferences).toBeVisible()
  await page.evaluate(key => sessionStorage.setItem(key, 'test-draft'), key)
  await page.getByRole('button', { name: '退出登录', exact: true }).click()
  await expect(page.getByRole('heading', { name: '登录控制台' })).toBeVisible()
  expect(logoutCount).toBe(1)
  expect(await page.evaluate(key => sessionStorage.getItem(key), key)).toBeNull()
  await page.getByLabel('管理员账号').fill('admin')
  await page.getByLabel('密码', { exact: true }).fill('test-only-password')
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(preferences).toBeVisible()
  await expect(page).toHaveURL(/\/settings\?settings_view=preferences$/)
  await expect(page.getByText('请重新登录')).toHaveCount(0)
})
