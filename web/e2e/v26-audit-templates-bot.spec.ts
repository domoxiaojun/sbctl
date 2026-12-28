import { expect, test } from '@playwright/test'

test('流量审查支持目标 ASN 透视、全局审查封禁策略弹窗与行内一键屏蔽', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/usage?traffic_view=connections')

  const region = page.getByRole('region', { name: '连接明细', exact: true })
  await expect(region).toBeVisible()

  // Switch Geographic & ASN card to destination ASN
  const matrix = region.getByRole('region', { name: '多维结构透视' })
  await matrix.getByRole('button', { name: '目标 ASN' }).click()
  await expect(matrix.getByText(/AS15169|AS2516/).first()).toBeVisible()

  // Open Global Audit Policy modal & save
  await region.getByRole('button', { name: /审查封禁规则/ }).click()
  const modal = page.getByRole('dialog')
  await expect(modal.getByText('全局流量审计与一键封禁策略')).toBeVisible()
  await modal.getByRole('button', { name: /保存并热同步全部节点/ }).click()
  await expect(page.getByText(/全局审计策略已保存/)).toBeVisible()
  await modal.getByRole('button', { name: '关 闭' }).or(modal.getByRole('button', { name: '关闭' })).first().click()

  // One-click block from connection row
  await region.locator('tbody').getByRole('button', { name: /一键屏蔽/ }).first().click()
  await page.getByRole('menuitem', { name: /全网屏蔽域名/ }).click()
  await expect(page.getByText(/已将 .* 加入审计封禁并热同步/)).toBeVisible()
})

test('通知与订阅支持开启 Telegram 双向运维机器人并展示交互指令集', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=notifications')

  await expect(page.getByText('Telegram 双向运维机器人（长轮询）')).toBeVisible()
  await expect(page.getByText('/status')).toBeVisible()
  await expect(page.getByText('/ip <地址>')).toBeVisible()
})

test('节点协议支持现场新建用户与中转落地出站生成器', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/us-01?node_view=config')

  await page.getByRole('button', { name: '读取协议配置' }).click()
  const anytlsRow = page.locator('tbody tr', { hasText: 'anytls-in' }).first()
  await expect(anytlsRow).toBeVisible()

  // Open protocol user manager modal and test s-ui style inline user creation
  await anytlsRow.getByRole('button', { name: /管理用户/ }).click()
  const userModal = page.getByRole('dialog')
  await expect(userModal.getByText('直接在当前协议下新建用户（免切页面）')).toBeVisible()
  await userModal.getByRole('button', { name: '现场新建用户' }).click()
  await userModal.getByLabel('快捷新建用户名').fill('s-ui-quick-user')
  await userModal.getByRole('button', { name: '创建并绑定' }).click()
  await expect(page.getByText(/已新建用户「s-ui-quick-user」/)).toBeVisible()
  await userModal.getByRole('button', { name: '取 消' }).or(userModal.getByRole('button', { name: '取消' })).first().click()

  // Test Scratch Protocol Generator with real keygen & template library
  await page.getByRole('button', { name: '新增协议入口' }).click()
  const protoDialog = page.getByRole('dialog')
  await protoDialog.getByText('从零生成新协议配置').click()
  await protoDialog.getByRole('button', { name: '重新生成密钥' }).click()
  await expect(protoDialog.getByText(/Reality 客户端公钥/)).toBeVisible()
  await protoDialog.getByRole('button', { name: '关闭' }).last().click()

  // Test Outbound / Relay Chain Builder in visual routing editor
  await page.getByText('可视化分流', { exact: true }).click()
  await page.getByRole('button', { name: '读取配置', exact: true }).click()
  await page.getByRole('button', { name: '新建中转 / 落地出站' }).click()
  await expect(page.getByText('选择面板节点中转落地')).toBeVisible()
  await expect(page.getByText(/生成的 sing-box outbound JSON/)).toBeVisible()
})
