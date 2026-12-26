import { test, expect, type Page } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

async function seed(page: Page, data: ReturnType<typeof fixtures>) {
  await page.addInitScript(value => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...value, requests: {}, signedIn: true })), data)
}

for (const width of [375, 1440]) test(`总览区分实际待处理告警和不同执行状态 ${width}px`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 950 })
  await page.emulateMedia({ colorScheme: width === 375 ? 'dark' : 'light' })
  const data = fixtures(Date.now())
  const [partial, completed, completed2] = data.operations
  data.operations = [completed, completed2, {
    ...completed, id: 'op-demo-new-running', state: 'running', subject: '未完成的新任务',
    created_at: new Date(Date.now() + 60_000).toISOString(),
  }, partial]
  data.alerts = [data.alerts[0], { ...data.alerts[1], state: 'acknowledged' }, { ...data.alerts[2], state: 'resolved' }]
  await seed(page, data)
  await page.goto('/')
  const attention = page.getByRole('region', { name: '待办与告警' })
  await expect(attention).toContainText('2 项操作尚未结束')
  await expect(attention).toContainText('部分完成 1 项')
  await expect(attention).toContainText(data.alerts[0].title)
  await expect(attention).not.toContainText(data.alerts[1].title)
  await expect(attention).not.toContainText(data.alerts[2].title)
  await expect(attention).not.toContainText('未完成的新任务')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath(`attention-${width}.png`), fullPage: true })

  await attention.getByRole('link', { name: /禁用用户 · 远山/ }).click()
  await expect(page).toHaveURL(/\/operations\/op-demo-001\?status=partial$/)
  await expect(page.getByRole('alert')).toContainText('仍有节点等待恢复')
  const detail = page.getByRole('region', { name: '执行详情' })
  await expect(detail.getByRole('region', { name: '节点验证' })).toContainText('4/5 个节点已验证')
  await expect(detail.getByRole('region', { name: '订阅状态' })).toContainText('已失效')
  await expect(page.getByRole('link', { name: '查看用户详情 →' })).toHaveAttribute('href', '/users/usr-12?user_view=access')
  await page.getByRole('link', { name: '返回操作记录' }).click()
  await expect(page).toHaveURL(/\/operations\?status=partial$/)
  await expect(page.getByRole('region', { name: '操作记录列表' })).toContainText('共 1 条记录')
  await expect(page.getByRole('region', { name: '操作记录列表' })).not.toContainText('未完成的新任务')
})

test('全部确认告警前明确跨页范围，取消不执行', async ({ page }) => {
  const data = fixtures(Date.now())
  data.alerts = Array.from({ length: 9 }, (_, i) => ({
    ...data.alerts[0],
    id: `alert-${i}`,
    title: `测试告警 ${i}`,
  }))
  await seed(page, data)
  await page.goto('/alerts?status=open')
  await expect(page.getByText('共 9 条记录')).toBeVisible()
  await page.getByRole('button', { name: '全部确认', exact: true }).click()
  const modal = page.getByRole('dialog', { name: '确认全部待处理告警？' })
  await expect(modal).toContainText('包括其它页面')
  await modal.getByRole('button', { name: '取消' }).click()
  await expect(page.getByText('共 9 条记录')).toBeVisible()
  await page.getByRole('checkbox', { name: '全选本页待处理' }).check()
  await page.getByRole('button', { name: '批量确认 (8)', exact: true }).click()
  await expect(page.getByText('共 1 条记录')).toBeVisible()
  await page.getByRole('button', { name: '全部确认', exact: true }).click()
  await modal.getByRole('button', { name: '确认全部待处理', exact: true }).click()
  await expect(page.getByText('没有待处理告警')).toBeVisible()
})

test('设置链接可刷新直达，安全流程仍校验密码与动态码', async ({ page }, info) => {
  test.setTimeout(45_000)
  await page.setViewportSize({ width: 375, height: 920 })
  await page.goto('/settings?settings_view=backup')
  const nav = page.getByRole('navigation', { name: '设置分类' })
  await expect(nav.getByRole('link', { name: '备份与恢复' })).toHaveAttribute('aria-current', 'page')
  await expect(page.getByRole('heading', { name: '系统健康', exact: true })).toHaveCount(0)
  await page.reload()
  await page.getByRole('button', { name: '立即创建备份' }).click()
  await expect(page.getByRole('region', { name: '主控一致性备份' })).toContainText('已完成一致性备份')

  await nav.getByRole('link', { name: '账号安全' }).click()
  await expect(page).toHaveURL(/settings_view=security/)
  const password = page.getByRole('region', { name: '管理员密码与会话' })
  await password.getByLabel('当前密码', { exact: true }).fill('demo')
  await password.getByLabel('新密码（至少 12 位）', { exact: true }).fill('fixture-pass-123456')
  await password.getByLabel('确认新密码', { exact: true }).fill('mismatched-pass-1234')
  await password.getByRole('button', { name: '更新管理员密码' }).click()
  await expect(password.getByRole('alert')).toContainText('两次输入的新密码不一致')

  const totp = page.getByRole('region', { name: '两步验证', exact: true })
  await totp.getByLabel('确认当前密码以生成绑定密钥').fill('wrong-demo')
  await totp.getByRole('button', { name: '生成 TOTP 绑定二维码' }).click()
  await expect(totp.getByRole('alert')).toContainText('当前密码不正确')
  await totp.getByLabel('确认当前密码以生成绑定密钥').fill('demo')
  await totp.getByRole('button', { name: '生成 TOTP 绑定二维码' }).click()
  await expect(totp.getByLabel('验证器 6 位动态码')).toBeVisible()
  await totp.getByLabel('验证器 6 位动态码').fill('123456')
  await totp.getByRole('button', { name: '验证并开启两步验证' }).click()
  await expect(totp.getByText('请立即保存以下一次性备用恢复码')).toBeVisible()
  await totp.getByRole('button', { name: '我已保存' }).click()
  await expect(totp.getByText('请立即保存以下一次性备用恢复码')).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'instant' }))
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('settings-security-375.png'), fullPage: true })

  await nav.getByRole('link', { name: '界面偏好' }).click()
  await expect(page).toHaveURL(/settings_view=preferences/)
  await page.getByRole('button', { name: '深色', exact: true }).click()
  await expect(page.locator('html')).toHaveClass(/dark/)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.goBack()
  await expect(nav.getByRole('link', { name: '账号安全' })).toHaveAttribute('aria-current', 'page')
  await expect(totp).toContainText('剩余恢复码')
})
