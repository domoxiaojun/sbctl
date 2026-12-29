import { expect, test } from '@playwright/test'

test('历史连接支持多维结构透视、审查快捷场景、关键词模糊搜索与明细 CSV 导出', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/usage?traffic_view=connections')

  const region = page.getByRole('region', { name: '连接明细', exact: true })
  await expect(region).toBeVisible()

  // Multi-dim audit breakdown cards are visible
  const matrix = region.getByRole('region', { name: '多维结构透视' })
  await expect(matrix).toBeVisible()
  await expect(matrix.getByText('传输层 & 双栈占比')).toBeVisible()
  await expect(matrix.getByText('出站类型分布')).toBeVisible()
  await expect(matrix.getByText('高发端口与服务')).toBeVisible()
  await expect(matrix.getByText('地理分布')).toBeVisible()

  // Audit presets bar with counts
  const presets = region.getByRole('group', { name: '流量审查快捷场景' })
  await presets.getByRole('button', { name: /敏感\/高危端口/ }).click()
  await expect(region.getByRole('button', { name: '移除端口分组条件' })).toBeVisible()
  await expect(region.locator('tbody').getByText('SSH').first()).toBeVisible()

  // Clear and test fuzzy search
  await region.getByRole('button', { name: '清除连接条件' }).click()
  await region.getByRole('textbox', { name: '连接关键词模糊搜索' }).fill('example-2')
  await region.getByRole('button', { name: '搜索', exact: true }).click()
  await expect(region.getByRole('button', { name: '移除关键词条件' })).toBeVisible()
  await expect(region.locator('tbody').getByText('example-2.com').first()).toBeVisible()

  // Export detail CSV
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    region.getByRole('button', { name: '导出明细 CSV' }).click(),
  ])
  expect(download.suggestedFilename()).toMatch(/^sbctl-connections-\d{4}-\d{2}-\d{2}\.csv$/)
})

test('实时活跃连接与目标排行、节点资料与快捷抽屉均紧邻展示 IP 归属地', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/usage')

  // Live target ranking destination_ips shows geo
  const liveRank = page.getByRole('region', { name: '实时活跃目标排行' })
  await liveRank.getByRole('combobox', { name: '实时排行维度' }).click()
  await page.getByRole('option', { name: '目标 IP', exact: true }).click()
  await expect(liveRank.getByText(/美国 · 加利福尼亚州/)).toBeVisible()

  // Live active connections shows source IP + geo and destination IP + geo + live search
  const livePanel = page.getByRole('region', { name: '实时速率与活跃连接' })
  await livePanel.getByRole('button', { name: /\d+ 活跃连接/ }).click()
  const activeTable = livePanel.locator('#traffic-live-connections')
  await expect(activeTable.getByText('来源 IP / 归属地')).toBeVisible()
  await expect(activeTable.getByText(/中国 · 广东省 · 深圳市/).first()).toBeVisible()
  await expect(activeTable.getByText(/美国 · 加利福尼亚州 · 旧金山/).first()).toBeVisible()

  // Node detail displays IP geolocation / CGNAT tag next to management IP & public IPs
  await page.goto('/nodes/hk-01')
  const nodeInfo = page.getByRole('region', { name: '节点资料' })
  await expect(nodeInfo.getByText('CGNAT 内网')).toBeVisible()
})

test('授权用户流量排行支持搜索、配额展示、展开各节点流量拆解与导出 CSV', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/usage?traffic_view=managed-users')

  const panel = page.getByRole('region', { name: '授权用户流量排行' })
  await expect(panel).toBeVisible()
  await expect(panel.getByRole('button', { name: '导出用户 CSV' })).toBeVisible()

  const expandBtn = panel.getByRole('button', { name: /各节点流量拆解/ }).first()
  await expandBtn.click()
  await expect(panel.getByText(/各节点流量拆解（\d+ 台节点）/)).toBeVisible()

  await panel.getByRole('textbox', { name: '搜索授权用户流量' }).fill('不存在的用户xyz')
  await expect(panel.getByText('当前范围暂无可归属的授权用户流量记录。')).toBeVisible()
})

test('系统运行状态页支持离线 IP 归属地与 ASN 库状态查看、更新、热重载与测试查询', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=health')

  const geoCard = page.getByRole('region', { name: '离线 IP 归属地库' })
  await expect(geoCard).toBeVisible()
  await expect(geoCard.getByText('全球城市库')).toBeVisible()
  await expect(geoCard.getByText('全球 ASN 库')).toBeVisible()
  await expect(geoCard.getByText(/GeoLite2-City/).first()).toBeVisible()
  await expect(geoCard.getByText(/GeoLite2-ASN/).first()).toBeVisible()

  await geoCard.getByRole('button', { name: '热重载' }).click()
  await expect(page.getByText(/离线 IP 库已热重载/)).toBeVisible()

  await geoCard.getByRole('button', { name: '保存配置' }).click()
  await expect(page.getByText(/离线 IP 库配置已保存/)).toBeVisible()

  await geoCard.getByRole('button', { name: '更新离线库' }).click()
  await expect(page.getByText(/离线 IP 库已更新并热重载/)).toBeVisible()

  await geoCard.getByLabel('验证 IP 归属地输入框').fill('198.51.100.10')
  await geoCard.getByRole('button', { name: '查询' }).click()
  await expect(geoCard.getByText(/中国 · 广东省 · 深圳市 · 南山区/)).toBeVisible()
  await expect(geoCard.getByText(/AS4134/)).toBeVisible()

  await geoCard.getByLabel('验证 IP 归属地输入框').fill('100.64.1.9')
  await geoCard.getByRole('button', { name: '查询' }).click()
  await expect(geoCard.getByText('CGNAT 内网')).toBeVisible()
})
