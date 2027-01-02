import { expect, test } from '@playwright/test'
import type { Schema } from '../src/api/types'

for (const width of [375, 1440]) test(`连接明细显示离线双栈 IP 归属，保留缺库和未知状态 ${width}px`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 1000 })
  const started = new Date().toISOString()
  const base = {
    node_id: 'node_test', inbound_id: 'inb_test', inbound: 'anytls', inbound_type: 'anytls',
    network: 'tcp', outbound: 'direct', outbound_type: 'direct', chain: ['direct'], rule: 'final',
    upload_bytes: '100', download_bytes: '200', started_at: started, closed_at: started,
  }
  const rows: Schema['TrafficConnection'][] = [{
    ...base, connection_id: 'geo4', user_id: 'usr_alice', user_name: '爱丽丝旗舰', domain: 'ipv4.example.test', destination: '81.2.69.142:443', destination_ip: '81.2.69.142',
    source: '[2600:1234::3]:53000', destination_geo: { source: 'maxmind', country: '英国', country_code: 'GB', city: '伦敦', accuracy_radius_km: 20 },
    source_geo: { source: 'ipip', country: '中国', country_code: 'CN', subdivision: '广东省', city: '深圳市', database_date: '2026-12-01' },
  }, {
    ...base, connection_id: 'geo6', domain: 'ipv6.example.test', destination: '[2001:218::1]:443', destination_ip: '2001:218::1', source: '100.64.1.2:55000',
    destination_geo: { source: 'maxmind', country: '日本', country_code: 'JP', accuracy_radius_km: 1000 },
  }]
  await page.route('**/api/v1/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/session')) return route.fulfill({ json: { admin_id: 'test', display_name: '测试', csrf_token: 'test' } })
    if (path.endsWith('/nodes')) return route.fulfill({ json: { items: [], total: 0, page: 1, page_size: 50 } })
    if (path.endsWith('/traffic/connections')) return route.fulfill({ json: {
      items: rows, total: 2, page: 1, page_size: 20, retention_days: 90, from: started, to: started, as_of: started,
      summary: { domains: [], destinations: [], outbounds: [], rules: [] }, history_gap: false,
      ip_geolocation: { world: 'ready', china_ipv4: 'not_configured', china_ipv6: 'ready' },
    } satisfies Schema['TrafficConnectionReport'] })
    return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: 'test' } })
  })
  await page.goto('http://127.0.0.1:14186/usage?traffic_view=connections')
  const report = page.getByRole('region', { name: '连接明细', exact: true })
  const v4 = report.getByRole('row').filter({ hasText: 'ipv4.example.test' })
  await expect(v4).toContainText('爱丽丝旗舰')
  await expect(v4).toContainText('英国 · 伦敦')
  await v4.getByRole('button', { name: '连接详情' }).click()
  const drawer = page.getByRole('dialog')
  await expect(drawer).toContainText('爱丽丝旗舰')
  await expect(drawer).toContainText('usr_alice')
  await expect(drawer).toContainText('参考半径 20 km')
  await expect(drawer).toContainText('中国 · 广东省 · 深圳市')
  await page.keyboard.press('Escape')
  const v6 = report.getByRole('row').filter({ hasText: 'ipv6.example.test' })
  await expect(v6).toContainText('2001:218::1')
  await expect(v6).toContainText('日本')
  await expect(report).toContainText('国内 IPv4 未配置 · 国内 IPv6 正常')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await report.screenshot({ path: info.outputPath('ip-geolocation.png'), animations: 'disabled' })
})
