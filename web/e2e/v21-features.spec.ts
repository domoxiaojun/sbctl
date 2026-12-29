import { expect, test } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

test('备份与恢复支持面板托管自动备份策略与一键隔离恢复验证（免 SSH）', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=backup')

  const policySection = page.getByRole('region', { name: '自动定时备份策略' })
  await expect(policySection).toBeVisible()
  await policySection.getByText('每天').click()
  await policySection.getByText('7 份').click()
  await policySection.getByRole('button', { name: '保存策略' }).click()
  await expect(policySection).toContainText('已保存备份策略：每天一次，保留最近 7 份快照')

  const verifySection = page.getByRole('region', { name: '隔离恢复验证' })
  await expect(verifySection).toBeVisible()
  await verifySection.getByRole('button', { name: '一键验证恢复点' }).click()
  await expect(verifySection).toContainText('已完成隔离恢复验证')
  await expect(verifySection).toContainText('已验证备份的数据时间')
})

test('用户快捷抽屉支持门户复制与启停，编辑/重置流量支持一步自动恢复启用', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/users')

  // Active user quick drawer exposes 复制门户链接 and 禁用用户
  const firstPreview = page.getByRole('button', { name: /^快速预览用户：/ }).first()
  await firstPreview.click()
  const drawer = page.getByRole('dialog')
  await expect(drawer.getByRole('button', { name: '复制门户链接' })).toBeVisible()
  await expect(drawer.getByRole('button', { name: '禁用用户' })).toBeVisible()
  await page.keyboard.press('Escape')

  // Bulk select an active user and disable via bulk bar
  const firstCheck = page.getByRole('checkbox', { name: /^选择 / }).first()
  await firstCheck.click()
  await page.getByRole('button', { name: /^批量禁用 \(1\)$/ }).click()
  const disableDialog = page.getByRole('dialog', { name: '批量禁用 1 位用户？' })
  await disableDialog.getByRole('button', { name: '确认批量禁用' }).click()
  await expect(page.getByText('已提交停用 1 位用户')).toBeVisible()

  // Filter disabled users, open edit modal, verify auto-reenable checkbox and submit
  await page.goto('/users?status=disabled')
  const editBtn = page.getByRole('button', { name: /^编辑用户：/ }).first()
  await expect(editBtn).toBeVisible()
  await editBtn.click()
  const editDialog = page.getByRole('dialog', { name: '编辑用户资料' })
  const reenableCheck = editDialog.getByRole('checkbox', { name: /自动重新启用此用户/ })
  await expect(reenableCheck).toBeChecked()
  await editDialog.getByRole('button', { name: '保存资料' }).click()
  await expect(page.getByText(/已自动提交重新启用/)).toBeVisible()
})

test('批量创建用户在弹窗内完成交付汇总并支持一键复制与导出 CSV', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/users')

  await page.getByRole('button', { name: '批量添加' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel(/用户列表/).fill('批量用户甲 | 手机\n批量用户乙 | 电脑')
  await dialog.locator('fieldset label').first().click()
  await dialog.getByRole('button', { name: '批量创建并下发' }).click()

  await expect(dialog.getByText('已就绪 2/2 位用户的订阅链接')).toBeVisible({ timeout: 15_000 })
  await expect(dialog.getByRole('button', { name: '一键复制全部' })).toBeEnabled()
  await expect(dialog.getByRole('button', { name: '导出 CSV' })).toBeEnabled()
  await expect(dialog.getByText('批量用户甲')).toBeVisible()
  await expect(dialog.getByText('批量用户乙')).toBeVisible()
  await dialog.getByRole('button', { name: '完成' }).click()
})

test('告警精准直达、节点矩阵视图 URL 持久化与 Cmd+K 高频动作', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  const data = fixtures(Date.now())
  data.alerts = [
    {
      id: 'al-expiry-demo',
      title: '用户账号即将到期',
      description: '用户将在约 1 天 12 小时后到期',
      severity: 'medium',
      state: 'open',
      node_id: null,
      user_id: data.users[0].id,
      category: 'user_expiry',
      created_at: new Date().toISOString(),
    },
    {
      id: 'al-cert-demo',
      title: 'TLS 证书即将到期',
      description: '剩余 7 天',
      severity: 'high',
      state: 'open',
      node_id: data.nodes[0].id,
      category: 'certificate',
      created_at: new Date().toISOString(),
    },
  ]
  await page.addInitScript(value => {
    sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...value, requests: {}, signedIn: true }))
  }, data)

  await page.goto('/alerts?status=open')
  await expect(page.getByRole('link', { name: '前往续期' })).toHaveAttribute('href', `/users/${data.users[0].id}`)
  await expect(page.getByRole('link', { name: '检查节点证书' })).toHaveAttribute('href', `/nodes/${data.nodes[0].id}#node-certificates`)

  // Matrix view persists in URL across reload
  await page.goto('/nodes')
  await page.getByText('矩阵', { exact: true }).click()
  await expect(page).toHaveURL(/nodes_view=matrix/)
  await page.reload()
  await expect(page).toHaveURL(/nodes_view=matrix/)

  // Command palette includes v0.21.0 quick actions
  await page.getByRole('button', { name: '快捷搜索命令面板' }).click()
  const palette = page.getByRole('dialog')
  await expect(palette.getByText('添加新用户')).toBeVisible()
  await expect(palette.getByText('一键全节点延迟巡检')).toBeVisible()
  await expect(palette.getByText('立即创建主控备份')).toBeVisible()
  await expect(palette.getByText('一键验证主控恢复点')).toBeVisible()
})
