import { expect, test } from '@playwright/test'

test('Telegram 运维推送支持直填 Bot Token、事件订阅、每日运维简报与订阅延迟排序', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=notifications')

  const notifPanel = page.getByRole('region', { name: '告警推送通道' })
  await expect(notifPanel).toBeVisible()

  await notifPanel.getByRole('switch', { name: '启用告警推送' }).click()
  await notifPanel.getByLabel(/Telegram Bot Token/).fill('123456789:AAHdemoToken_abcdefghijklmnopqrstuvwxyz')
  await notifPanel.getByLabel('Telegram Chat ID').fill('-1001234567890')
  await notifPanel.getByLabel(/每日定时发送舰队运维简报/).check()

  const subPanel = page.getByRole('region', { name: '订阅节点命名方式' })
  await subPanel.getByText('按实时延迟优先').click()

  await notifPanel.getByRole('button', { name: '保存配置' }).click()
  await expect(notifPanel.getByText(/设置已保存/)).toBeVisible()
  await expect(notifPanel.getByText(/bot••••••\/sendMessage/)).toBeVisible()

  await notifPanel.getByRole('button', { name: '立即推送运维简报' }).click()
  await expect(notifPanel.getByText(/每日运维简报已成功送达/)).toBeVisible()

  await page.reload()
  await expect(page.getByRole('region', { name: '告警推送通道' }).getByText(/已开启/)).toBeVisible()
  await expect(page.getByRole('region', { name: '告警推送通道' }).getByText(/上次简报：/)).toBeVisible()
})

test('异地容灾备份支持复用 Telegram / WebDAV / S3-R2 保存并立即推送加密快照', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=backup')

  const remotePanel = page.getByRole('region', { name: '异地容灾自动备份' })
  await expect(remotePanel).toBeVisible()

  // Configure WebDAV and sync immediately
  await remotePanel.getByText('WebDAV', { exact: true }).click()
  await remotePanel.getByLabel('WebDAV 目录 HTTPS 地址').fill('https://dav.example.invalid/sbctl')
  await remotePanel.getByLabel('用户名').fill('ops')
  await remotePanel.getByLabel(/密码/).fill('demo-webdav-secret')
  await remotePanel.getByRole('button', { name: '保存异地配置' }).click()
  await expect(page.getByText('异地容灾备份配置已保存')).toBeVisible()

  await remotePanel.getByRole('button', { name: '立即推送最新快照' }).click()
  await expect(remotePanel.getByText(/已将加密备份快照.*WEBDAV/)).toBeVisible()
  await expect(remotePanel.getByText('同步成功')).toBeVisible()

  // Switch to S3 / Cloudflare R2 and sync
  await remotePanel.getByText('S3 / Cloudflare R2', { exact: true }).click()
  await remotePanel.getByLabel('Endpoint (HTTPS)').fill('https://r2.example.invalid')
  await remotePanel.getByLabel('Bucket 名称').fill('sbctl-dr')
  await remotePanel.getByLabel('Access Key ID').fill('AKIA_DEMO_KEY')
  await remotePanel.getByLabel('Secret Access Key').fill('SECRET_DEMO_KEY')
  await remotePanel.getByRole('button', { name: '保存异地配置' }).click()
  await expect(page.getByText('异地容灾备份配置已保存')).toBeVisible()

  await remotePanel.getByRole('button', { name: '立即推送最新快照' }).click()
  await expect(remotePanel.getByText(/已将加密备份快照.*S3/)).toBeVisible()
})

test('故障节点自动订阅隔离支持策略保存、节点详情提醒及一键放回订阅', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=health')

  const failoverPanel = page.getByRole('region', { name: '故障节点自动订阅隔离与自愈' })
  await expect(failoverPanel).toBeVisible()

  await failoverPanel.getByRole('switch', { name: '启用故障节点自动隔离' }).click()
  await failoverPanel.getByText('3 次', { exact: true }).click()
  await failoverPanel.getByRole('button', { name: '保存策略' }).click()
  await expect(page.getByText('故障节点自动订阅自愈策略已保存')).toBeVisible()

  // Demo offline node is auto-isolated once enabled
  await expect(failoverPanel.getByText(/当前处于订阅隔离中的节点/)).toBeVisible()
  await expect(failoverPanel.getByText('已暂摘订阅').first()).toBeVisible()

  // Jump into the isolated node detail and restore it from there
  const isolatedLink = failoverPanel.locator('ul a').first()
  await isolatedLink.click()
  await expect(page.getByText('该节点已被故障隔离，当前已从用户订阅暂摘（原凭据保留）')).toBeVisible()
  await page.getByRole('button', { name: '立即放回订阅' }).click()
  await expect(page.getByText(/已将节点放回订阅/)).toBeVisible()
  await expect(page.getByText('该节点已被故障隔离，当前已从用户订阅暂摘（原凭据保留）')).toHaveCount(0)
})

test('节点本地密码迁移展示近 24h / 7 天流量活跃观测徽标', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/hk-01?node_view=config')

  await page.getByRole('button', { name: /读取协议配置|刷新协议配置/ }).click()
  await expect(page.getByText(/包含节点本地密码，可一键升级为用户级托管/)).toBeVisible({ timeout: 10_000 })

  // Expand the protocol row to see local entry activity breakdown
  await page.getByText('anytls-in').first().click()
  const detail = page.getByLabel('选中协议入口详情')
  await expect(detail.getByText(/近 24h .*（活跃）/)).toBeVisible()
  await expect(detail.getByText('近 7 天无流量 · 可安全清理')).toBeVisible()

  // Open upgrade modal and verify activity badges appear inline as well
  await page.getByRole('button', { name: /^升级为用户级 \(2\)$/ }).first().click()
  const modal = page.getByRole('dialog')
  await expect(modal).toBeVisible()
  await expect(modal.getByText(/近 24h /)).toBeVisible()
  await expect(modal.getByText('近 7 天无流量')).toBeVisible()
  await modal.getByRole('button', { name: '取消' }).click()
})
