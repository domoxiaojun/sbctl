import { test, expect } from '@playwright/test'

test('新增协议支持从零生成 VLESS Reality 与 SS2022 入站 JSON 片段', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/sg-01?node_view=config')

  await page.getByRole('button', { name: '读取协议配置' }).click()
  await page.getByRole('button', { name: '新增协议入口' }).click()

  const dialog = page.getByRole('dialog')
  await dialog.getByText('从零生成新协议配置').click()

  const preview = dialog.getByLabel('生成的协议 JSON 片段')
  await expect(preview).toContainText('"type": "vless"')
  await expect(preview).toContainText('"reality"')
  await expect(preview).toContainText('"private_key"')

  const firstJson = await preview.textContent()
  await dialog.getByRole('button', { name: '重新生成密钥' }).click()
  await expect(preview).not.toHaveText(firstJson ?? '')

  // Switch to Shadowsocks 2022 and verify generated method & key.
  await dialog.getByRole('combobox', { name: '目标协议类型' }).click()
  await page.getByRole('option', { name: /Shadowsocks 2022/ }).click()
  await expect(preview).toContainText('"type": "shadowsocks"')
  await expect(preview).toContainText('2022-blake3-aes-128-gcm')

  await dialog.getByRole('button', { name: '关闭', exact: true }).last().click()
  await expect(dialog).toHaveCount(0)
})

test('新建入口直接管理用户并沿用整节点授权', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/sg-01?node_view=config')

  await page.getByRole('button', { name: '读取协议配置' }).click()
  await page.getByRole('button', { name: '新增协议入口' }).click()
  const editor = page.getByRole('dialog')
  await editor.getByLabel('入口标签').fill('local-anytls-2')
  await editor.getByLabel('监听端口').fill('15443')
  await editor.getByRole('button', { name: '生成随机密码' }).click()
  await editor.getByRole('button', { name: '确认新增' }).click()
  await expect(editor).toContainText('协议新增任务已提交')
  await editor.getByRole('button', { name: '关闭', exact: true }).last().click()

  const row = page.locator('tbody tr', { hasText: 'local-anytls-2' })
  await expect(page.getByText(/加入订阅|订阅托管/)).toHaveCount(0)
  await row.getByRole('button', { name: /管理用户/ }).click()
  const modal = page.getByRole('dialog')
  await expect(modal).toContainText('管理协议授权用户')
  await expect(modal.locator('label', { hasText: '阿川' }).getByRole('checkbox')).toBeChecked()
  await modal.getByRole('button', { name: '取消' }).click()
  await row.getByRole('button', { name: '详情' }).click()
  await expect(page.getByLabel('选中协议入口详情')).toContainText('local_user')
})

test('用户详情支持单节点分享扫码与单协议快捷移除', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/users/usr-1')

  const panel = page.getByRole('region', { name: '已授权节点与协议' })
  await expect(panel).toBeVisible()

  // Open single-node share / QR popover.
  await panel.getByRole('button', { name: /分享节点 新加坡 01/ }).click()
  await expect(page.getByText('单节点分享：新加坡 01')).toBeVisible()
  await expect(page.getByRole('img', { name: /二维码/ }).first()).toBeVisible()

  // Remove a single protocol directly via inline Popconfirm.
  const removeBtn = panel.getByRole('button', { name: /移除协议 tuic-in/ }).first()
  await expect(removeBtn).toBeVisible()
  await removeBtn.click()
  await page.getByRole('button', { name: '确认移除' }).click()

  // Confirm toast reflects the removal.
  await expect(page.getByText(/已撤销此用户对协议/)).toBeVisible()
})

test('节点配置支持历史版本可视化 Diff 对比与脱敏校验', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/sg-01?node_view=config')

  const section = page.getByRole('region', { name: '配置片段' })
  await section.getByText('历史对比 (Diff)').click()

  const diffView = section.getByLabel('配置版本差异视图')
  await expect(diffView).toBeVisible()
  await expect(section).toContainText('已归档最近 2 个配置快照')
  await expect(diffView).toContainText(/••••••|\*\*\*REDACTED\*\*\*/)

  // Filter to route section and verify diff lines show added/removed changes.
  await section.getByText('路由', { exact: true }).click()
  await expect(section.locator('.ant-tag', { hasText: /^\+\d+ 行$/ })).toBeVisible()
})

test('节点页支持多节点批量配置下发与延迟巡检', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes')

  // Verify demo online nodes already display endpoint latency summary badges.
  await expect(page.locator('tbody tr').filter({ hasText: '在线' }).first()).toContainText(/\d+ ms/)

  // Open multi-node batch config push modal directly from NodesPage header.
  await page.getByRole('button', { name: '批量配置下发' }).click()
  const modal = page.getByRole('dialog')
  await expect(modal).toContainText('多节点批量配置下发')

  await modal.getByRole('button', { name: '从节点导入模板' }).click()
  await expect(modal.getByLabel('批量配置 JSON')).not.toHaveValue('')

  // Select 2 nodes from the current page and push.
  await modal.getByRole('button', { name: '清空', exact: true }).click()
  const nodeCheckboxes = modal.locator('label input[type="checkbox"]')
  await nodeCheckboxes.nth(0).check()
  await nodeCheckboxes.nth(1).check()
  await modal.getByRole('button', { name: '下发到 2 台节点并验证' }).click()

  await expect(modal.getByText('已生效并通过健康检查')).toHaveCount(2, { timeout: 15_000 })
  await modal.getByRole('button', { name: '完成并关闭' }).click()

  // Probe endpoint latency on Node detail (Status & Config tabs).
  await page.goto('/nodes/sg-01')
  await page.getByRole('button', { name: '测延迟' }).click()
  await expect(page.getByText(/入口延迟巡检完成/)).toBeVisible()

  await page.goto('/nodes/sg-01?node_view=config')
  await page.getByRole('button', { name: '延迟巡检' }).click()
  await expect(page.locator('tbody tr', { hasText: 'anytls-in' }).first()).toContainText(/\d+ ms/)
  await expect(page.locator('tbody tr', { hasText: 'tuic-in' }).first()).toContainText('UDP')
})
