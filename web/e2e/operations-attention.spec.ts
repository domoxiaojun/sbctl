import { expect, test, type Page } from '@playwright/test'
import type { Schema } from '../src/api/types'
import { fixtures } from '../src/demo/fixtures'

async function simulateHealth(page: Page) {
  const stamp = Date.now()
  const ago = (hours: number) => new Date(stamp - hours * 3600_000).toISOString()
  const data = fixtures(stamp)
  const a = { ...data.nodes[0], config_sync_state: 'pending_sync' as const, config_sync_error: null, config_sync_at: ago(0.1), status: 'degraded' as const }
  const b = data.nodes[1]
  const open: Schema['Alert'][] = [
    { ...data.alerts[0], id: 'tls-fixture', category: 'certificate', title: 'Certificate attention fixture', description: '报告握手未完成', state: 'open', node_id: b.id },
    { ...data.alerts[0], id: 'unclassified-fixture', title: 'TLS 证书需要关注', description: '没有分类的样例', state: 'open', node_id: a.id },
  ]
  const revoke = { ...data.operations[0], kind: 'disable_user' as const, state: 'partial' as const }
  const grant = { ...revoke, id: 'new-grant', kind: 'update_grants' as const, subject: '暂未验证的新授权' }
  const health: Schema['SystemHealth'] = {
    version: '1.0-fixture', sqlite: '3', journal: 'wal', uptime_seconds: 100, worker_running: true, worker_alive: true,
    counts: { nodes: 2, users: 1, operations: 2 }, storage: { control_db_bytes: 400, traffic_db_bytes: 500 },
    agents: { total: 2, online: 2, offline: 0, unregistered: 0 },
    open_alerts: 1, alert_webhook: { configured: false, pending: 0, retrying: 0, oldest_event_unix: null },
    backup_dir: '/data/fixture-backups', backups: [],
    operational: {
      lifecycle: null, revoke: { pending: 3, oldest_seconds: 130 }, publication: { pending: 1, oldest_seconds: null },
      disk_available_bytes: { control: null, traffic: 2147483648, backup: 0 },
      subscription_store: { state: 'readable', sampled: true },
      restore_state: 'verified', last_restore_verified_at: ago(1), last_restore_backup_at: ago(28),
    },
  }
  const overview: Schema['Overview'] = {
    node_count: 2, online_count: 1, degraded_count: 1, offline_count: 0, user_count: 1, pending_count: 2,
    upload_bps: 0, download_bps: 0, active_connections: 0, fresh_node_count: 0,
    regions: [], operations: [revoke, grant], alerts: open, as_of: ago(0),
  }
  const errors: string[] = []
  const writes: string[] = []
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/api/v1/**', route => {
    const req = route.request(), endpoint = new URL(req.url()).pathname.slice('/api/v1'.length)
    if (req.method() !== 'GET') { writes.push(endpoint); return route.fulfill({ status: 409, json: {} }) }
    if (endpoint === '/session') return route.fulfill({ json: { admin_id: 'fixture', display_name: '测试', csrf_token: 'test-csrf' } })
    if (endpoint === '/overview') return route.fulfill({ json: overview })
    if (endpoint === '/system/health') return route.fulfill({ json: health })
    if (endpoint === '/nodes') return route.fulfill({ json: { items: [a], total: 1, page: 1, page_size: 10 } })
    if (endpoint === '/nodes/' + a.id) return route.fulfill({ json: a })
    if (endpoint === '/nodes/' + b.id) return route.fulfill({ json: b })
    if (endpoint === '/operations') return route.fulfill({ json: { items: [revoke, grant], total: 2, page: 1, page_size: 8 } })
    if (endpoint === '/operations/' + revoke.id) return route.fulfill({ json: revoke })
    return route.fulfill({ status: 404, json: {} })
  })
  return { a, b, revoke, health, writes, errors }
}

const production = 'http://127.0.0.1:14186'

for (const width of [375, 1440]) test(`只聚合可信线索，运维待办两步直达原回执 ${width}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 })
  await page.emulateMedia({ colorScheme: width === 375 ? 'dark' : 'light' })
  const { a, b, revoke, errors, writes } = await simulateHealth(page)
  await page.goto(production)
  const tasks = page.getByRole('region', { name: '先处理什么' })
  const headings = tasks.locator('summary strong')
  await expect(headings).toHaveText(['权限撤销待核对', '配置同步需核对', '证书需要核对', '恢复点需核对'])
  await expect(tasks.getByText('暂未验证的新授权', { exact: true })).toHaveCount(0)
  await tasks.getByText('证书需要核对', { exact: true }).click()
  await expect(tasks.getByRole('link', { name: new RegExp(b.id) })).toHaveAttribute('href', `/nodes/${b.id}#node-certificates`)
  await expect(tasks.getByText('没有分类的样例')).toHaveCount(0)
  await tasks.getByText('配置同步需核对', { exact: true }).click()
  await expect(tasks.getByRole('link', { name: /配置同步已等待至少 5 分钟/ })).toHaveAttribute('href', `/nodes/${a.id}#node-sync`)
  await tasks.getByText('恢复点需核对', { exact: true }).click()
  await expect(tasks.getByRole('link', { name: /查看备份与恢复/ })).toHaveAttribute('href', '/settings?settings_view=backup')
  await tasks.getByText('权限撤销待核对', { exact: true }).click()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await tasks.getByRole('link', { name: /禁用用户/ }).click()
  await expect(page).toHaveURL(`${production}/operations/${revoke.id}?status=partial`)
  await expect(page.getByRole('region', { name: '执行详情' })).toContainText('节点回执')
  expect(writes).toEqual([])
  expect(errors).toEqual([])
})

test('系统诊断保留未知与零的区别，区分数据时间和恢复校验时间', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 900 })
  const { health, writes } = await simulateHealth(page)
  await page.goto(production + '/settings')
  const section = page.getByRole('region', { name: '系统健康' })
  await expect(section.getByRole('definition').filter({ hasText: '读取不可用' })).toHaveCount(1)
  await expect(section).toContainText('最久等待 2 分钟')
  await expect(section).toContainText('最久等待时间未知')
  await expect(section).toContainText('主控库 未知')
  await expect(section).toContainText('流量库 2.00 GiB')
  await expect(section).toContainText('备份 0 B')
  await expect(section).toContainText('不代表公网订阅地址可达')
  await page.getByRole('link', { name: '备份与恢复', exact: true }).click()
  const restore = page.getByRole('region', { name: '隔离恢复验证' })
  await expect(restore.locator('time').nth(0)).toHaveAttribute('datetime', health.operational!.last_restore_backup_at!)
  await expect(restore.locator('time').nth(1)).toHaveAttribute('datetime', health.operational!.last_restore_verified_at!)
  await expect(restore).toContainText('超过建议的 24 小时')
  health.operational!.restore_state = 'unknown'
  health.operational!.last_restore_backup_at = null
  health.operational!.last_restore_verified_at = null
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(restore).toContainText('暂无可确认的隔离恢复回执')
  await expect(restore.locator('time')).toHaveCount(0)
  expect(writes).toEqual([])
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})
