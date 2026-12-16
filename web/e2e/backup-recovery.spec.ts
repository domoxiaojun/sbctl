import { expect, test, type Page } from '@playwright/test'
import type { Schema } from '../src/api/types'

const url = 'http://127.0.0.1:14186/settings?settings_view=backup'

async function fixture(page: Page) {
  const health: Schema['SystemHealth'] = {
    version: '1.0-fixture', sqlite: '3', journal: 'wal', uptime_seconds: 80, worker_running: true, worker_alive: true,
    counts: { nodes: 1, users: 1, operations: 1 }, storage: { control_db_bytes: 40, traffic_db_bytes: 50 },
    agents: { total: 1, online: 0, offline: 1, unregistered: 0 }, open_alerts: 1,
    alert_webhook: { configured: false, pending: 0, retrying: 0, oldest_event_unix: null },
    backup_dir: '/data/fixture-backups', backups: [],
    operational: {
      lifecycle: null, revoke: { pending: 1, oldest_seconds: 15 }, publication: null,
      disk_available_bytes: { control: null, traffic: null, backup: 1_048_576 },
      subscription_store: { state: 'unavailable', sampled: false },
      restore_state: 'unverified', last_restore_verified_at: null, last_restore_backup_at: null,
    },
  }
  const item = { name: 'snapshot-1', path: '/data/fixture-backups/snapshot-1', created_at: new Date().toISOString(),
    version: '1.0-fixture', audit_sequence: 42, incomplete: false, size_bytes: 12345 }
  const keys: string[] = []
  const state = { failedRead: false, status: 503 }
  await page.route('**/api/v1/**', route => {
    const req = route.request(), path = new URL(req.url()).pathname
    if (path === '/api/v1/session') return route.fulfill({ json: { admin_id: 'test-a', display_name: '测试', csrf_token: 'mock-csrf' } })
    if (path === '/api/v1/system/health') return state.failedRead
      ? route.fulfill({ status: 500, json: { code: 'FAILED', message: '暂时读不到备份目录' } })
      : route.fulfill({ json: health })
    if (path === '/api/v1/system/backup' && req.method() === 'POST') {
      expect(req.headers()['x-csrf-token']).toBe('mock-csrf')
      keys.push(req.headers()['idempotency-key'])
      if (state.status === 503) {
        health.backups = [item] // The backup landed, but a proxy lost the response.
        return route.fulfill({ status: 503, contentType: 'text/plain', body: 'temporary failure' })
      }
      if (state.status === 400) return route.fulfill({ status: 400, json: { code: 'REJECTED', message: '未受理该请求' } })
      return route.fulfill({ status: 201, json: { directory: item.path, created_at: item.created_at, backups: [item] } })
    }
    return route.fulfill({ status: 404, json: {} })
  })
  const panel = page.getByRole('region', { name: '主控一致性备份' })
  const button = (name: string) => panel.getByRole('button', { name, exact: true })
  return { panel, button, state, item, health, keys }
}

test('备份回执丢失后刷新不重发，明确重试沿用原标识，成功才开始下一份', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 900 })
  const { panel, button, state, item, keys } = await fixture(page)
  await page.goto(url)
  await button('立即创建备份').click()
  await expect(panel).toContainText('上次备份结果尚未确认')
  await expect(panel).toContainText(item.name)
  await page.reload()
  await expect(button('重试原备份请求')).toBeEnabled()
  await expect(button('立即创建备份')).toHaveCount(0)
  expect(keys).toHaveLength(1)
  expect(keys[0]).toBeTruthy()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  state.status = 201
  await button('重试原备份请求').click()
  await expect(panel).toContainText('已完成一致性备份')
  await expect(panel).toContainText('隔离恢复须另行验证')
  expect(keys).toEqual([keys[0], keys[0]])
  await button('立即创建备份').click()
  await expect.poll(() => keys.length).toBe(3)
  expect(keys[2]).not.toBe(keys[0])
})

test('备份盘空间为零或刷新失败时停止提交，未知空间不报零，明确拒绝可重新提交', async ({ page }) => {
  const { panel, button, state, health, keys } = await fixture(page)
  const disk = health.operational!.disk_available_bytes
  disk.backup = 0
  await page.goto(url)
  await expect(panel).toContainText('备份盘可用空间为 0 B')
  await expect(button('立即创建备份')).toBeDisabled()
  await panel.getByText('如何验证恢复点？').click()
  await expect(panel.getByText(/这会另建快照/)).toBeVisible()
  disk.backup = null
  await button('刷新').click()
  await expect(panel).toContainText('可用空间：未知')
  await expect(button('立即创建备份')).toBeEnabled()
  state.failedRead = true
  await button('刷新').click()
  await expect(page.getByText(/后台刷新失败/)).toBeVisible()
  await expect(button('立即创建备份')).toBeDisabled()
  expect(keys).toEqual([])
  state.failedRead = false
  state.status = 400
  await button('刷新').click()
  await button('立即创建备份').click()
  await expect(panel).toContainText('未受理该请求')
  await expect(button('立即创建备份')).toBeEnabled()
  await expect(button('重试原备份请求')).toHaveCount(0)
  await page.getByRole('link', { name: '运行状态', exact: true }).click()
  const healthPanel = page.getByRole('region', { name: '系统健康' })
  await expect(healthPanel.getByRole('link', { name: '核对操作回执' })).toHaveAttribute('href', '/operations')
  await expect(healthPanel).toContainText('请核对发布目录')
})

test('历史备份回执与当前清单不一致时不显示成功', async ({ page }) => {
  const { panel, button, state, health, item } = await fixture(page)
  state.status = 201
  await page.goto(url)
  await button('立即创建备份').click()
  await expect(panel).toContainText('最近清单中未找到此目录')
  health.backups = [{ ...item, incomplete: true }]
  await button('刷新').click()
  await expect(panel).toContainText('请检查备份盘和文件')
  await expect(panel).not.toContainText('已完成一致性备份')
})
