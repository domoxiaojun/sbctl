import { test, expect } from '@playwright/test'

test('批量创建只授予勾选的单个入口，无需节点组', async ({ page }) => {
  await page.goto('/users')
  await page.getByRole('button', { name: '批量添加', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await dialog.locator('#batch-users-lines').fill('批量直选甲\n批量直选乙')
  await dialog.getByPlaceholder('搜索节点名称、地区或协议…').fill('美国 01')
  await dialog.getByRole('checkbox', { name: /ANYTLS/i }).check()
  await expect(dialog.getByRole('status').filter({ hasText: '1 个可用入口' })).toBeVisible()
  await dialog.getByRole('button', { name: '批量创建并下发' }).click()
  await expect(page).toHaveURL(/\/operations\/op-/)
  await page.goto('/users?q=' + encodeURIComponent('批量直选'))
  await page.getByText('批量直选甲', { exact: true }).first().click()
  await expect(page.getByText(/当前生效 1 台节点 · 1 个协议入口/).first()).toBeVisible()
})

test('用户详情首屏可直接编辑单个节点与协议', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/users/usr-1')

  // Default overview tab immediately shows active nodes & protocols and the edit button.
  await expect(page.getByRole('heading', { name: '已授权节点与协议' })).toBeVisible()
  await page.getByRole('button', { name: '编辑节点与协议', exact: true }).click()

  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('按节点与协议精细勾选')).toBeVisible()

  // Search for a specific node and uncheck a single protocol (auto-detaching covering group).
  await dialog.getByPlaceholder('搜索节点名称、地区或协议…').fill('新加坡 01')
  const sgCard = dialog.locator('div.rounded-lg.border', { hasText: 'sg-01' }).first()
  await expect(sgCard).toBeVisible()
  await sgCard.getByRole('checkbox', { name: /TUIC/i }).uncheck()

  await dialog.getByRole('button', { name: '预览授权影响' }).click()
  await expect(dialog.getByRole('heading', { name: /撤销授权/ })).toBeVisible()
  await expect(dialog).toContainText('tuic-in')
  await dialog.getByRole('button', { name: '确认调整授权' }).click()

  await expect(page.getByRole('heading', { name: '调整授权 · 阿川' })).toBeVisible()
})

test('节点协议入口可直接管理、添加与移除授权用户', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/us-01?node_view=config')

  await page.getByRole('button', { name: '读取协议配置' }).click()
  const anytlsRow = page.locator('tbody tr', { hasText: 'anytls-in' }).first()
  await expect(anytlsRow).toBeVisible()

  // Open inbound user manager directly from protocol row.
  await anytlsRow.getByRole('button', { name: /管理用户/ }).click()
  const modal = page.getByRole('dialog')
  await expect(modal).toContainText('管理协议授权用户')

  // Add 阿川 (usr-1, originally only in APAC group, NOT on us-01).
  await modal.getByPlaceholder('搜索用户名、备注或 ID…').fill('阿川')
  const achuanRow = modal.locator('label', { hasText: '阿川' }).first()
  await expect(achuanRow).toBeVisible()
  await achuanRow.locator('input[type="checkbox"]').check()
  await expect(achuanRow).toContainText('+ 新增')

  await modal.getByRole('button', { name: '保存并下发凭据' }).click()
  await expect(modal).toBeHidden()

  // Expand protocol details and verify 阿川 now appears under 订阅授权用户, then remove via Popconfirm.
  await anytlsRow.getByRole('button', { name: '详情', exact: true }).click()
  const detail = page.getByLabel('选中协议入口详情')
  await expect(detail).toContainText('阿川')
  await detail.getByRole('button', { name: '移除用户 阿川' }).click()
  await page.getByRole('button', { name: '确认移除' }).click()
  await expect(detail).not.toContainText('阿川')
})

test('新增用户支持不选节点组、直接勾选具体协议创建', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/users')

  await page.getByRole('button', { name: '添加用户', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('显示名称').fill('直选测试员')
  await dialog.getByPlaceholder('搜索节点名称、地区或协议…').fill('美国 01')
  const usCard = dialog.locator('div.rounded-lg.border', { hasText: 'us-01' }).first()
  await expect(usCard).toBeVisible()
  await usCard.getByRole('checkbox', { name: /ANYTLS/i }).check()

  await dialog.getByRole('button', { name: '提交配置' }).click()
  await expect(dialog).toContainText('直选测试员', { timeout: 10_000 })
})
