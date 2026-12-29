import { test, expect } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

for (const kind of ['create_user', 'disable_user', 'enable_user', 'update_grants'] as const) {
  test(`响应丢失后恢复原操作：${kind}`, async ({ page }) => {
    const data = fixtures(Date.now()), user = data.users[0]
    if (kind === 'enable_user') { user.status = 'disabled'; user.subscription_state = 'revoked' }
    let requestKey = '', writes = 0
    await page.route('**/api/v1/**', async route => {
      const request = route.request(), path = new URL(request.url()).pathname.replace('/api/v1', '')
      const reply = (body: unknown) => route.fulfill({ json: body })
      if (path === '/session') return reply({ admin_id: 'test-admin', display_name: '测试管理员', csrf_token: 'test-csrf' })
      if (path.endsWith('/grants/preview')) return reply({ revision: user.revision, group_ids: ['sg'], added: [], retained: [{ id: 'sg-01', name: '新加坡 01' }], removed: [{ id: 'hk-01', name: '中国香港 01' }], changed: true, preview_hash: 'a'.repeat(64) })
      if (request.method() === 'POST') {
        writes++
        requestKey = request.headers()['idempotency-key']
        expect(requestKey).toBeTruthy()
        expect(request.headers()['x-csrf-token']).toBe('test-csrf')
        // The server accepted the write, but its response never reached the browser.
        return route.abort('connectionfailed')
      }
      if (path === '/groups') return reply(data.groups)
      if (path === '/users') return reply({ items: [user], total: 1, page: 1, page_size: 8 })
      if (path === `/users/${user.id}`) return reply(user)
      if (path.endsWith('/subscription')) return reply({ state: 'published', published_nodes: 6, total_nodes: 6 })
      if (path.startsWith('/requests/')) {
        expect(path).toBe(`/requests/${requestKey}`)
        return reply({ operation_id: 'recovered-operation' })
      }
      if (path === '/operations/recovered-operation') return reply({ ...data.operations[0], id: 'recovered-operation', kind, user_id: user.id, subject: '响应恢复测试', state: 'completed' })
      return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: '测试接口不存在' } })
    })
    await page.goto(`http://127.0.0.1:14186${kind === 'create_user' ? '/users' : `/users/${user.id}?user_view=access`}`)
    if (kind === 'create_user') {
      await page.getByRole('button', { name: '添加用户', exact: true }).click()
      await page.getByLabel('显示名称', { exact: true }).fill('响应恢复测试')
      await page.getByRole('checkbox', { name: '新加坡 6 个节点', exact: true }).check()
      await page.getByRole('button', { name: '提交配置', exact: true }).click()
    } else if (kind === 'update_grants') {
      await page.getByRole('button', { name: '调整授权', exact: true }).click()
      await page.getByRole('button', { name: '预览授权影响', exact: true }).click()
      await page.getByRole('button', { name: '确认调整授权', exact: true }).click()
    } else if (kind === 'enable_user') {
      await page.getByRole('button', { name: '重新启用', exact: true }).click()
      await page.getByRole('button', { name: '确认重新启用', exact: true }).click()
    } else {
      await page.getByRole('button', { name: '禁用用户', exact: true }).click()
      await page.getByRole('button', { name: '确认禁用', exact: true }).click()
    }
    await expect(page.getByRole('dialog').getByRole('alert')).toContainText('无法连接管理服务')
    const pending = await page.evaluate(() => JSON.parse(sessionStorage.getItem('sbctl-pending-create')!))
    expect(pending.key).toBe(requestKey)
    expect(pending.kind).toBe(kind)
    expect(Object.keys(pending).sort()).toEqual(kind === 'create_user' ? ['key', 'kind'] : ['key', 'kind', 'target_id'])
    if (kind === 'create_user') await expect(page.getByRole('button', { name: '提交配置', exact: true })).toBeDisabled()
    await page.reload()
    await expect(page.getByText('上次提交的结果尚未确认', { exact: true })).toBeVisible()
    await page.getByRole('button', { name: '找回操作', exact: true }).click()
    await expect(page).toHaveURL(/operations\/recovered-operation/)
    await expect(page.getByRole('heading', { name: /响应恢复测试/ })).toBeVisible()
    expect(writes).toBe(1)
    expect(await page.evaluate(() => sessionStorage.getItem('sbctl-pending-create'))).toBeNull()
  })
}
