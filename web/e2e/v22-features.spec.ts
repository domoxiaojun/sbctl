import { expect, test } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

test('已有协议入口本地密码可一键升级为面板用户级托管并输出订阅链接', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/hk-01?node_view=config')

  const loadBtn = page.getByRole('button', { name: /读取协议配置|刷新协议配置/ })
  await expect(loadBtn).toBeVisible()
  await loadBtn.click()

  await expect(page.getByText(/包含节点本地密码，可一键升级为用户级托管/)).toBeVisible({ timeout: 10_000 })
  await page.getByRole('button', { name: /^升级为用户级 \(2\)$/ }).first().click()

  const modal = page.getByRole('dialog')
  await expect(modal).toBeVisible()
  await expect(modal.getByText('legacy_alice')).toBeVisible()
  await expect(modal.getByText('未命名 #1')).toBeVisible()

  await modal.getByRole('button', { name: /确认升级 2 项为用户级/ }).click()
  await expect(modal.getByText(/升级已提交：新建 2 位用户/)).toBeVisible({ timeout: 10_000 })
  await expect(modal.getByRole('button', { name: '复制全部链接' })).toBeVisible({ timeout: 10_000 })
  await expect(modal.getByRole('button', { name: '导出 CSV' })).toBeVisible()
  await modal.getByRole('button', { name: '完成' }).click()
})

test('系统运行状态支持版本雷达检查、自动升级策略与安全一键升级', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=health')

  const panel = page.getByRole('region', { name: '版本雷达与自动升级' })
  await expect(panel).toBeVisible()
  await expect(panel.getByText('官方固定摘要主控镜像')).toBeVisible()

  await panel.getByRole('button', { name: '检查新版本' }).click()
  await panel.getByText('启用自动升级').click()
  await panel.getByText('每 12 小时').click()
  await panel.getByRole('button', { name: '保存策略' }).click()
  await expect(page.getByText('自动升级策略已保存')).toBeVisible()

  await panel.getByRole('button', { name: /重新部署固定镜像|一键升级至/ }).click()
  await page.getByRole('button', { name: '开始安全升级' }).click()
  await expect(panel.getByText(/已创建升级前备份/)).toBeVisible({ timeout: 10_000 })
})

test('备份列表支持在线下载与删除，并保护当前已验证恢复点', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=backup')

  // Verify newest backup first so it becomes the protected recovery point
  const verifySection = page.getByRole('region', { name: '隔离恢复验证' })
  await verifySection.getByRole('button', { name: '一键验证恢复点' }).click()
  await expect(verifySection).toContainText('已完成隔离恢复验证')

  const backupPanel = page.getByRole('region', { name: '主控一致性备份' })
  await expect(backupPanel.getByRole('button', { name: '下载 .tar.gz' }).first()).toBeVisible()

  // Attempting to delete the newest (verified) backup should be blocked
  await backupPanel.getByRole('button', { name: '删除' }).first().click()
  await page.getByRole('button', { name: '确认删除' }).click()
  await expect(page.getByText(/当前已验证的恢复点受保护/)).toBeVisible()

  // Deleting the second (older, unverified) backup should succeed
  await backupPanel.getByRole('button', { name: '删除' }).nth(1).click()
  await page.getByRole('button', { name: '确认删除' }).click()
  await expect(page.getByText(/已删除备份快照/)).toBeVisible()
})

test('账号安全页支持免 SSH 动态维护 Agent 来源白名单', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=security')

  const card = page.getByRole('region', { name: 'Agent 来源白名单' })
  await expect(card).toBeVisible()
  const textarea = card.getByLabel(/动态附加白名单/)
  await textarea.fill('100.64.0.0/10\n198.51.100.0/24')
  await card.getByRole('button', { name: '保存并生效' }).click()
  await expect(page.getByText(/Agent 来源白名单已热更新生效/)).toBeVisible()

  await page.reload()
  await expect(page.getByRole('region', { name: 'Agent 来源白名单' }).getByLabel(/动态附加白名单/)).toHaveValue(/198\.51\.100\.0\/24/)
})

test('操作记录支持全局审计日志检索与失败任务一键重推', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  const data = fixtures(Date.now())
  data.operations.unshift({
    id: 'op-v22-stuck-demo',
    kind: 'update_grants',
    subject: '测试重推用户',
    user_id: data.users[0].id,
    state: 'failed',
    created_at: new Date().toISOString(),
    targets: [{ node_id: data.nodes[0].id, name: data.nodes[0].name, state: 'failed', message: '模拟超时' }],
    subscription_state: 'pending',
  })
  await page.addInitScript(value => {
    sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...value, requests: {}, signedIn: true }))
  }, data)

  await page.goto('/operations')
  await page.getByRole('link', { name: '全局审计日志' }).click()
  await expect(page).toHaveURL(/ops_view=audit/)
  const auditSection = page.getByRole('region', { name: '全局审计日志' })
  await expect(auditSection).toBeVisible()
  await expect(auditSection.getByText('upgrade_inbound_users')).toBeVisible()
  await expect(auditSection.getByRole('button', { name: '导出 CSV' })).toBeEnabled()

  // Navigate to failed operation detail and click retry
  await page.goto('/operations/op-v22-stuck-demo')
  const retryBtn = page.getByRole('button', { name: '立即重推未完成节点' })
  await expect(retryBtn).toBeVisible()
  await retryBtn.click()
  await expect(page.getByText(/已立即重新下发 1 台未完成节点/)).toBeVisible()
})

test('新建用户支持快捷套餐模板一键填充与新建模板', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/users')

  await page.getByRole('button', { name: '添加用户' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('快捷套餐模板')).toBeVisible()

  await dialog.getByRole('button', { name: /月付 200GB 标准/ }).click()
  await expect(dialog.getByLabel(/流量配额/)).toHaveValue('200')

  await dialog.getByRole('button', { name: '管理模板' }).click()
  const planModal = page.getByRole('dialog', { name: '管理用户套餐模板' })
  await expect(planModal).toBeVisible()
  await planModal.getByLabel('模板名称 *').fill('季度 500GB 体验')
  await planModal.getByLabel(/流量配额 GiB/).fill('500')
  await planModal.getByRole('button', { name: '保存套餐模板' }).click()
  await expect(planModal.getByText('季度 500GB 体验')).toBeVisible()
  await planModal.getByRole('button', { name: '完成' }).click()
  await expect(dialog.getByRole('button', { name: /季度 500GB 体验/ })).toBeVisible()
})
