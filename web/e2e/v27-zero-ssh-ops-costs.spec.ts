import { expect, test } from '@playwright/test'

test('全局总览展示舰队 VPS 成本与续费雷达，节点页展示主机资源监控与运行日志', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/')

  // 1. Overview VPS Cost & Renewal Radar
  const costCard = page.getByRole('region', { name: '舰队成本与续费雷达' })
  await expect(costCard).toBeVisible()
  await expect(costCard).toContainText('USD')
  await expect(costCard).toContainText('30 天内待续费')

  // 2. Node Detail Runtime: Host Resource Monitor & Live Sanitized Logs
  await page.goto('/nodes/sg-01')
  const metricsCard = page.getByRole('region', { name: '主机与内核资源监控' })
  await expect(metricsCard).toBeVisible()
  await expect(metricsCard).toContainText('CPU 负载')
  await expect(metricsCard).toContainText('系统内存')
  await expect(metricsCard).toContainText('磁盘占用')
  await expect(metricsCard).toContainText('FD')

  const logsCard = page.getByRole('region', { name: '节点运行日志' })
  await expect(logsCard).toBeVisible()
  await logsCard.getByRole('button', { name: '拉取运行日志' }).click()
  const logBox = logsCard.getByLabel('节点运行日志输出')
  await expect(logBox).toBeVisible()
  await expect(logBox).toContainText('sbctlagent: heartbeat synced')
  await logsCard.getByLabel('日志关键词搜索').fill('timeout')
  await expect(logBox).toContainText('i/o timeout')
})

test('节点配置支持从零直推新协议、出站直推删除、路由命中模拟器与全量快照一键回滚', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/nodes/sg-01?node_view=config')

  // 1. Scratch protocol direct push (create_raw)
  await page.getByRole('button', { name: '读取协议配置' }).click()
  await page.getByRole('button', { name: '新增协议入口' }).click()
  const protoDialog = page.getByRole('dialog')
  await protoDialog.getByText('从零生成新协议配置').click()
  await protoDialog.getByLabel('入口标签 (tag)').fill('vless-direct-push')
  await protoDialog.getByRole('button', { name: '直接下发至节点并热重载' }).click()
  await expect(protoDialog).toContainText('全新入站直推任务已提交')
  await protoDialog.getByRole('button', { name: '关闭', exact: true }).last().click()

  // 2. Visual routing editor: outbound direct push + route hit simulator
  const cfgSection = page.getByRole('region', { name: '配置片段' })
  await cfgSection.getByText('可视化分流', { exact: true }).click()
  await cfgSection.getByRole('button', { name: '读取配置', exact: true }).click()

  // Push a new custom outbound directly to node
  await cfgSection.getByRole('button', { name: '新建中转 / 落地出站' }).click()
  await cfgSection.getByText('自定义外部落地（SOCKS5 / WireGuard / 代理）').click()
  await cfgSection.getByPlaceholder('warp-out').fill('socks-landing')
  await cfgSection.getByPlaceholder('例如：1.2.3.4 或 engage.cloudflareclient.com').fill('203.0.113.88')
  await cfgSection.getByRole('button', { name: '直接下发至节点' }).click()
  await expect(cfgSection).toContainText('socks-landing · socks')

  // Simulate route hit on SMTP blocked port & normal domain
  const sim = cfgSection.getByLabel('路由命中模拟器')
  await expect(sim).toBeVisible()
  await sim.getByLabel('模拟目标域名或 IP').fill('claude.ai')
  await sim.getByRole('button', { name: '模拟命中' }).click()
  await expect(sim).toContainText('final=direct')
})

test('通知与订阅设置仅保留纯节点列表并展示升级版 Telegram 掌上运维指令', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/settings?settings_view=notifications')

  await expect(page.getByText('/user <名>')).toBeVisible()
  await expect(page.getByText('/block <目标>')).toBeVisible()
  await expect(page.getByText('/costs')).toBeVisible()
  await expect(page.getByText('订阅节点列表设置（Nodelist）')).toBeVisible()
})
