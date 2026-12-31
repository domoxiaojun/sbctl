import { expect, test } from '@playwright/test'

test('订阅设置仅保留纯节点列表命名与排序，并在预览中输出纯净 Nodelist', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=notifications')

  const subCard = page.getByRole('region', { name: '订阅节点命名方式' })
  await expect(subCard).toBeVisible()
  await expect(subCard).toContainText('订阅节点列表设置（Nodelist）')
  await expect(subCard.getByLabel('自定义分流规则模板')).toHaveCount(0)

  await subCard.getByText('按地区分组', { exact: true }).click()
  await subCard.getByRole('button', { name: '应用订阅设置' }).click()
  await expect(page.getByText('订阅节点列表设置已保存')).toBeVisible()

  await page.goto('/users/usr-1?user_view=access')
  await page.getByRole('button', { name: '在线预览与筛选子订阅' }).click()
  const modal = page.getByRole('dialog')
  await expect(modal.getByLabel('订阅预览内容')).toContainText('proxies:')
  await expect(modal.getByLabel('订阅预览内容')).not.toContainText('proxy-groups:')
})

test('用户访问与交付展示只读自助门户链接', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/users/usr-1?user_view=access')

  await page.getByRole('button', { name: '获取订阅链接' }).click()
  await expect(page.getByText('用户自助状态与订阅门户（只读）')).toBeVisible()
  await expect(page.getByRole('button', { name: '复制门户链接' })).toBeVisible()
  await expect(page.getByRole('link', { name: '打开' })).toHaveAttribute('href', /\/portal$/)
})

test('节点详情支持可视化分流编排、ACME 续签助手与安全升级命令', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })

  // 1. Expiring TLS node shows ACME renewal assistant
  await page.goto('/nodes/jp-05')
  const tlsSection = page.getByRole('region', { name: 'TLS 证书到期检测' })
  await expect(tlsSection).toBeVisible()
  await tlsSection.getByRole('button', { name: '续签指南' }).click()
  await expect(tlsSection).toContainText('acme.sh')
  await expect(tlsSection).toContainText('"acme"')

  // 2. Visual routing editor + Node upgrade assistant + native ACME in scratch generator
  await page.goto('/nodes/sg-01?node_view=config')
  await page.getByRole('button', { name: '升级节点镜像' }).click()
  const upgradeModal = page.getByRole('dialog')
  await expect(upgradeModal).toContainText('保留配置升级步骤')
  await expect(upgradeModal).toContainText('docker compose pull')
  await upgradeModal.getByRole('button', { name: '关闭', exact: true }).last().click()

  const cfgSection = page.getByRole('region', { name: '配置片段' })
  await cfgSection.getByText('可视化分流').click()
  await cfgSection.getByRole('button', { name: '读取配置' }).click()
  await expect(cfgSection.getByLabel('可视化出站与分流管理')).toBeVisible()
  await cfgSection.getByRole('button', { name: '+ AI 流量分流' }).click()
  await expect(cfgSection.getByLabel('分流规则列表')).toContainText('.openai.com')
  await expect(cfgSection.getByRole('button', { name: '保存分流并预检生效' })).toBeEnabled()
})

test('运行状态页支持流量库连接留存期配置与一键空间压缩', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=health')

  const healthPanel = page.getByRole('region', { name: '系统健康' })
  await expect(healthPanel).toContainText('traffic')
  await expect(healthPanel.getByText('流量库留存与空间清理')).toBeVisible()

  await healthPanel.getByText('30 天').click()
  await healthPanel.getByRole('button', { name: /应\s*用/ }).click()
  await page.getByRole('button', { name: '确认缩短并清理' }).click()
  await expect(healthPanel).toContainText('已将连接明细留存期更新为 30 天')

  await healthPanel.getByRole('button', { name: '清理压缩' }).click()
  await expect(healthPanel).toContainText('空间压缩完成')
})
