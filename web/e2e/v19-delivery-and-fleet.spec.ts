import { test, expect } from '@playwright/test'

test('用户订阅仅提供纯节点列表（Nodelist）、在线预览与子订阅筛选及访问归属审计', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/users/usr-1?user_view=access')

  // Reveal subscription links and verify pure nodelist cards appear without full rule-profile cards.
  const delivery = page.getByRole('region', { name: '订阅交付' })
  await delivery.getByRole('button', { name: '获取订阅链接' }).click()
  await expect(delivery).toContainText('自适应节点列表（自动识别客户端）')
  await expect(delivery).toContainText('Mihomo proxy-provider')
  await expect(delivery).toContainText('/mihomo.yaml')
  await expect(delivery).toContainText('sing-box Outbounds JSON')
  await expect(delivery).toContainText('/sing-box.json')
  await expect(delivery).not.toContainText('Clash / Mihomo 完整配置')
  await expect(delivery).not.toContainText('sing-box 完整配置')

  // Open online subscription preview & sub-subscription filter modal.
  await delivery.getByRole('button', { name: '在线预览与筛选子订阅' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('在线订阅预览与子订阅筛选')
  await expect(dialog).toContainText('语法校验通过')
  const preview = dialog.getByLabel('订阅预览内容')
  await expect(preview).toContainText('proxies:')
  await expect(preview).toContainText('••••••')

  // Switch format to sing-box.json and verify rendered Outbounds JSON.
  await dialog.getByRole('combobox', { name: '预览订阅格式' }).click()
  await page.locator('.ant-select-item-option', { hasText: 'sing-box Outbounds' }).click()
  await expect(preview).toContainText('"outbounds"')

  // Apply keyword filter and verify filtered sub-subscription query string.
  await dialog.getByLabel('关键词筛选').fill('anytls')
  await dialog.getByRole('button', { name: '生成预览与子订阅链接' }).click()
  await expect(dialog).toContainText('?q=anytls')

  await dialog.getByRole('button', { name: '关闭' }).click()
  await expect(dialog).toHaveCount(0)

  // Verify enhanced subscription access audit (client_name, ip_location, leak reasons, no literal ${}).
  await page.goto('/users/usr-1?user_view=audit')
  const audit = page.getByRole('region', { name: '订阅拉取与防泄露审计' })
  await expect(audit).toBeVisible()
  await expect(audit).toContainText('Clash Verge')
  await expect(audit).toContainText('香港 (HK)')
  await expect(audit).toContainText('24 小时内从 3 个不同地区拉取订阅')
  await expect(audit).not.toContainText('${')
})

test('通知与订阅设置仅提供纯节点列表命名与排序配置', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=notifications')

  const subSection = page.getByRole('region', { name: '订阅节点命名方式' })
  await expect(subSection).toBeVisible()
  await expect(subSection).toContainText('订阅节点列表设置（Nodelist）')
  await expect(subSection).not.toContainText('完整订阅分流策略')
  await subSection.getByText('按实时延迟优先', { exact: true }).click()
  await subSection.getByRole('button', { name: '应用订阅设置' }).click()
  await expect(page.getByText('通知与订阅设置已保存')).toBeVisible()
})

test('节点详情展示 24 小时延迟趋势图并支持配置 Diff 一键回滚', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/sg-01')

  // Verify 24h latency trend chart renders with summary tags.
  const trend = page.getByRole('region', { name: '24 小时延迟与可达趋势' })
  await expect(trend).toBeVisible()
  await expect(trend).toContainText(/均值 \d+ ms/)
  await expect(trend).toContainText(/可用率/)

  // Navigate to Config Diff and rollback route section to historical snapshot.
  await page.goto('/nodes/sg-01?node_view=config')
  const section = page.getByRole('region', { name: '配置片段' })
  await section.getByText('历史对比 (Diff)').click()
  await section.getByText('路由', { exact: true }).click()

  const rollbackBtn = section.getByRole('button', { name: /恢复旧版「路由」/ })
  await expect(rollbackBtn).toBeVisible()
  await rollbackBtn.click()
  await page.getByRole('button', { name: '确认恢复' }).click()
  await expect(section).toContainText('已成功将「路由」恢复为快照')
})

test('节点页支持切换至多节点舰队健康矩阵并按问题筛选', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes')

  // Default remains Node Directory.
  await expect(page.getByRole('region', { name: '节点目录' })).toBeVisible()

  // Switch to Fleet Health Matrix.
  await page.getByText('舰队健康矩阵', { exact: true }).click()
  const matrix = page.getByRole('region', { name: '多节点舰队健康矩阵' })
  await expect(matrix).toBeVisible()
  await expect(matrix).toContainText('在线健康率')
  await expect(matrix).toContainText('全网平均入口延迟')
  await expect(matrix).toContainText('版本一致性与灰度')

  // Switch grouping mode to Node Groups.
  await matrix.getByText('按节点组', { exact: true }).click()
  await expect(matrix).toContainText(/在线 \d+\/\d+/)
})
