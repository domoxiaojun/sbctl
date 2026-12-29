import { expect, test } from '@playwright/test'

test('全局 Cmd/Ctrl+K 命令面板、通知与订阅命名配置、用户快捷编辑与单节点分享链接', async ({ page }) => {
  await page.goto('/')

  // 1. 打开全局快捷命令面板（顶部按钮 & 搜索跳转至「通知与订阅」）
  await page.getByRole('button', { name: '快捷搜索命令面板' }).click()
  const paletteInput = page.getByRole('combobox', { name: '全局快捷命令' })
  await expect(paletteInput).toBeVisible()
  await paletteInput.fill('通知与订阅')
  await page.getByRole('option', { name: /通知与订阅设置/ }).click()
  await expect(page).toHaveURL(/\/settings\?settings_view=notifications/)

  // 2. 配置 Telegram 告警通知并测试发送 + 切换订阅友好命名
  const notifRegion = page.getByRole('region', { name: '告警推送通道' })
  await notifRegion.getByRole('switch', { name: '启用告警推送' }).click()
  await notifRegion.getByLabel('HTTPS 接收地址').fill('https://api.telegram.org/bot123456:DEMO_TOKEN/sendMessage')
  await notifRegion.getByLabel('Telegram Chat ID').fill('-1001234567')
  await notifRegion.getByRole('button', { name: '保存配置' }).click()
  await expect(notifRegion.getByRole('status')).toContainText('设置已保存')
  await expect(notifRegion).toContainText('bot••••••/sendMessage')

  await notifRegion.getByRole('button', { name: '发送测试通知' }).click()
  await expect(notifRegion.getByRole('status').last()).toContainText('测试通知已成功送达')

  const namingRegion = page.getByRole('region', { name: '订阅节点命名方式' })
  await namingRegion.getByText('按友好节点名称').click()
  await namingRegion.getByRole('button', { name: '应用订阅命名方式' }).click()
  await expect(namingRegion).toContainText('香港 01 · AnyTLS')

  // 3. 使用键盘快捷键 Ctrl+K 跳转到用户管理并测试行内快捷编辑（快捷续期/配额/月度重置日）
  await page.keyboard.press('Control+k')
  const quickInput = page.getByRole('combobox', { name: '全局快捷命令' })
  await expect(quickInput).toBeVisible()
  await quickInput.fill('用户与授权')
  await page.getByRole('option', { name: /用户与授权/ }).click()
  await expect(page).toHaveURL(/\/users/)

  const firstEdit = page.getByRole('button', { name: /^编辑用户：/ }).first()
  await firstEdit.click()
  const editDialog = page.getByRole('dialog')
  await editDialog.getByRole('button', { name: '+30天' }).click()
  await editDialog.getByRole('button', { name: '100 GiB' }).click()
  await editDialog.getByRole('button', { name: '每月 15 日' }).click()
  await editDialog.getByRole('button', { name: '保存资料' }).click()
  await expect(editDialog).toBeHidden()
  await expect(page.getByText('每月 15 日重置').first()).toBeVisible()

  // 4. 用户列表侧滑快速预览抽屉（AntD Drawer）
  await page.getByRole('button', { name: /^快速预览用户：/ }).first().click()
  const userDrawer = page.getByRole('dialog').last()
  await expect(userDrawer).toBeVisible()
  await expect(userDrawer).toContainText('每月 15 日（UTC+8）')
  await userDrawer.getByRole('button', { name: '关闭' }).click()
  await expect(userDrawer).toBeHidden()

  // 5. 用户列表一键订阅弹窗：检查客户端一键导入与单节点分享链接（复制 + 扫码弹窗）
  await page.getByRole('button', { name: /^快速获取订阅：/ }).first().click()
  const subDialog = page.getByRole('dialog')
  await expect(subDialog.getByRole('link', { name: /一键导入 Mihomo/ })).toBeVisible()
  await expect(subDialog.getByRole('link', { name: /一键导入 Shadowrocket/ })).toBeVisible()
  await subDialog.getByText(/单节点分享链接/).click()
  await expect(page.getByRole('dialog')).toHaveCount(1)
  await expect(subDialog.getByRole('button', { name: /^节点二维码：/ }).first()).toBeVisible()
  await subDialog.getByRole('button', { name: /^节点二维码：/ }).first().click()
  await expect(page.getByText('扫码导入单个节点')).toBeVisible()
  await page.keyboard.press('Escape')

  // 6. 节点列表侧滑快速预览抽屉（AntD Drawer）
  await page.goto('/nodes')
  await page.getByRole('button', { name: /^快速预览节点：/ }).first().click()
  const nodeDrawer = page.getByRole('dialog').last()
  await expect(nodeDrawer).toBeVisible()
  await expect(nodeDrawer).toContainText('订阅地址模式')
  await expect(nodeDrawer).toContainText('活跃协议入口')
  await nodeDrawer.getByRole('button', { name: '关闭' }).click()
  await expect(nodeDrawer).toBeHidden()
})
