import { expect, test, type Page } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

// Exercise the production forms, recording the exact bytes/version sent to a
// disposable controller. The real controller distinguishes zero (unlimited)
// from any positive byte count, not just half-GiB multiples.
async function userPage(page: Page, mode: 'create' | 'edit' | 'concurrent') {
  const data = fixtures(Date.now()), user = data.users[0]
  user.quota_limit_bytes = '1048576'
  user.subscription_state = mode === 'concurrent' ? 'pending' : 'published'
  const writes: Record<string, unknown>[] = []
  await page.route('**/api/v1/**', route => {
    const req = route.request(), path = new URL(req.url()).pathname.slice('/api/v1'.length)
    if (path === '/session') return route.fulfill({ json: { admin_id: 'test', display_name: '测试', csrf_token: 'csrf-test' } })
    if (path === '/groups') return route.fulfill({ json: data.groups })
    if (path === '/users' && req.method() === 'GET') return route.fulfill({ json: { items: [user], page: 1, page_size: 20, total: 1 } })
    if (path === `/users/${user.id}`) return route.fulfill({ json: user })
    if (req.method() === 'POST') {
      writes.push(req.postDataJSON())
      return route.fulfill({ status: 422, json: { code: 'TEST', message: '已记录提交内容' } })
    }
    return route.fulfill({ status: 404, json: {} })
  })
  await page.goto('http://127.0.0.1:14186/users' + (mode === 'create' ? '' : '/' + user.id))
  await page.getByRole('button', { name: mode === 'create' ? '添加用户' : '编辑', exact: true }).click()
  return { dialog: page.getByRole('dialog'), writes, user }
}

test('创建用户不能把负数或小额配额变成不限', async ({ page }) => {
  const { dialog, writes } = await userPage(page, 'create')
  await dialog.getByLabel('显示名称', { exact: true }).fill('配额测试')
  await dialog.getByRole('checkbox').first().check()
  const quota = dialog.getByLabel(/流量配额/), submit = dialog.getByRole('button', { name: '提交配置' })
  await quota.fill('-1')
  await submit.click()
  await quota.fill('0.001')
  await submit.click()
  await expect(dialog).toContainText('已记录提交内容')
  expect(writes.map(req => req.quota_limit_bytes)).toEqual(['1073741'])
})

test('单改备注不改变小于 0.01 GiB 的原始字节配额', async ({ page }) => {
  const { dialog, writes } = await userPage(page, 'edit')
  await dialog.getByLabel('备注', { exact: true }).fill('不改配额')
  await dialog.getByRole('button', { name: '保存资料' }).click()
  await expect(dialog).toContainText('已记录提交内容')
  expect(writes.map(req => req.quota_limit_bytes)).toEqual(['1048576'])
})

test('用户资料刷新后不允许用新版本覆盖其他管理员刚保存的信息', async ({ page }) => {
  await page.clock.install()
  const { dialog, writes, user } = await userPage(page, 'concurrent')
  await dialog.getByLabel('备注', { exact: true }).fill('我的旧草稿')
  user.metadata_version++
  user.display_name = '另一个管理员的新资料'
  await page.clock.fastForward(2500)
  await expect(page.getByRole('heading', { name: user.display_name, includeHidden: true })).toHaveCount(1)
  await dialog.getByLabel('用户名称', { exact: true }).press('Enter')
  await expect(dialog.getByRole('button', { name: '保存资料' })).toBeDisabled()
  await expect(dialog.getByRole('alert')).toContainText('资料已变化')
  expect(writes).toEqual([])
})
