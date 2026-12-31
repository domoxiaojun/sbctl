import { defaultParseSearch } from '@tanstack/react-router'
import { expect, test } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'
import { calendarDate } from '../src/lib/traffic'

for (const width of [375, 1440]) test(`入口直达来源 IP，授权账号按节点和日期统计 ${width}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 980 })
  const now = Date.parse('2026-12-20T06:00:00Z'), today = calendarDate(now), seed = fixtures(now), node = seed.nodes[0]
  await page.clock.setFixedTime(now)
  const tag = 'sbctl-in-vless-9443'
  node.inbounds[0] = { ...node.inbounds[0], tag, port: 9443, protocol: 'vless', upload_bytes: '102400', download_bytes: '409600' }
  await page.addInitScript(data => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({ ...data, requests:{}, signedIn:true })), seed)
  await page.goto(`/usage?traffic_view=ledger&node=${node.id}&from=${today}&to=${today}&conn_domain=older.example`)
  await page.getByRole('link', { name:`查看 ${tag} 来源 IP 排行` }).click()
  await expect.poll(() => defaultParseSearch(new URL(page.url()).search)).toMatchObject({ traffic_view:'connections', node:node.id, from:today, to:today, conn_inbound:tag, conn_dimension:'source_ips', conn_sort:'bytes' })
  expect(defaultParseSearch(new URL(page.url()).search)).not.toHaveProperty('conn_domain')
  await expect(page.getByRole('heading', { name:'热门来源 IP' })).toBeVisible()
  const rank = page.getByRole('button', { name:'筛选来源 IP 198.51.100.10' })
  await expect(rank).toContainText('1 条连接')
  await rank.click()
  await expect.poll(() => defaultParseSearch(new URL(page.url()).search)).toMatchObject({ conn_source_ip:'198.51.100.10' })
  await expect(page.getByRole('button', { name:'移除来源 IP条件' })).toBeVisible()

  await page.getByRole('navigation', { name: '流量视图' }).getByRole('button', { name: '总览', exact: true }).click()
  await page.getByRole('button', { name: /全部用户/ }).click()
  await expect.poll(() => defaultParseSearch(new URL(page.url()).search)).toMatchObject({ traffic_view:'managed-users', node:node.id, from:today, to:today })
  const managed = page.getByRole('region', { name:'授权用户流量排行' })
  await expect(managed.getByRole('table')).toBeVisible()
  await expect(managed.getByText('Mia', { exact:true })).toBeVisible()
  await expect(managed).toContainText('用户记录不完整')
  await page.getByRole('group', { name: '日期快捷选择' }).getByRole('button', { name:'全部累计', exact:true }).click()
  await expect(managed).toContainText('全部累计')
  await expect(managed.getByText('Mia', { exact:true })).toBeVisible()
  await expect(managed.getByText(/用户记录不完整/)).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})

for (const width of [375, 1440]) test(`单域名集中提示、精确缺口节点与多维下钻联动 ${width}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 980 })
  const started = '2026-12-23T02:47:31Z', closed = '2026-12-23T02:48:59Z'
  await page.route('**/api/v1/**', route => {
    const url = new URL(route.request().url())
    if (url.pathname.endsWith('/session')) return route.fulfill({ json: { admin_id: 'test', display_name: '测试', csrf_token: 'test' } })
    if (url.pathname.endsWith('/nodes')) return route.fulfill({ json: { items: [{ id: 'node-hk-01', name: '香港中转' }], total: 1, page: 1, page_size: 50 } })
    if (url.pathname.endsWith('/traffic/connections')) {
      const dim = url.searchParams.get('summary_by') || 'source_ips'
      return route.fulfill({ json: {
        items: [{
          node_id: 'node-hk-01', connection_id: 'c1', inbound_id: 'inb_1', inbound: 'anytls-sg', inbound_type: 'direct',
          network: 'tcp', domain: 'edge.example.invalid', domain_source: 'requested', destination: 'edge.example.invalid:5443',
          destination_port: 5443, source: '198.51.100.10:51234', source_ip: '198.51.100.10',
          outbound: 'hkt', outbound_type: 'shadowsocks', chain: ['hkt'], rule: '',
          upload_bytes: '1048576', download_bytes: '9437184', started_at: started, closed_at: closed,
        }],
        total: 2, page: 1, page_size: 20, retention_days: 90,
        from: '2026-12-22T03:00:00Z', to: '2026-12-23T03:00:00Z', as_of: '2026-12-23T03:00:00Z',
        upload_bytes: '1048576', download_bytes: '9437184',
        history_gap: true, history_gap_nodes: ['node-hk-01'],
        trend: [{ timestamp: '2026-12-23T10:00:00+08:00', connections: 2, upload_bytes: '1048576', download_bytes: '9437184' }],
        summary: {
          domains: [{ name: 'edge.example.invalid', connections: 2, upload_bytes: '1048576', download_bytes: '9437184' }],
          destinations: [], outbounds: [], rules: [],
          ...(dim === 'source_ips' ? { source_ips: [{ name: '198.51.100.10', connections: 2, upload_bytes: '1048576', download_bytes: '9437184', geo: { source: 'ipip', country: '中国', country_code: 'CN', subdivision: '广东省', city: '深圳市' } }] } : {}),
        },
      } })
    }
    return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: 'test' } })
  })
  await page.goto('http://127.0.0.1:14186/usage?traffic_view=connections&conn_dimension=domains')
  const details = page.getByRole('region', { name: '连接明细', exact: true })
  await expect(details).toContainText('节点 香港中转 曾出现连接采集缺口')
  await expect(details).toContainText('当前仅归属到 1 个域名')
  await expect(details).toContainText('100%')
  await expect(details).not.toContainText('目标 IP 未知')
  await expect(details).not.toContainText('规则未知')
  await details.getByRole('button', { name: '按来源 IP', exact: true }).click()
  await expect(details.getByRole('heading', { name: '热门来源 IP' })).toBeVisible()
  await expect(details.getByRole('button', { name: '筛选来源 IP 198.51.100.10' })).toContainText('中国 · 广东省 · 深圳市')
  await details.getByRole('button', { name: '筛选来源 IP 198.51.100.10' }).click()
  await expect(details.getByRole('button', { name: '移除来源 IP条件' })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})
