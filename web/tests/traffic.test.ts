import { describe, expect, it } from 'vitest'
import { calendarDate, dateError, presetDates, resolveTrafficView, sortTraffic, trafficSearch, trafficTotals, updateTrafficSearch } from '../src/lib/traffic'

describe('流量工作区深链', () => {
 it('显式板块优先，兼容区间、分钟、目标、连接和节点书签', () => {
  expect(resolveTrafficView(trafficSearch({}))).toBe('live')
  expect(resolveTrafficView(trafficSearch({ traffic_view: 'fake', node: 'sg-01' }))).toBe('ledger')
  expect(resolveTrafficView(trafficSearch({ granularity: 'hour' }))).toBe('ledger')
  expect(resolveTrafficView(trafficSearch({ node: 'sg-01', minute_to: '2026-06-01T02:03:00Z' }))).toBe('minutes')
  expect(resolveTrafficView(trafficSearch({ node: 'sg-01', conn_port: 443 }))).toBe('connections')
  expect(resolveTrafficView(trafficSearch({ node: 'sg-01', minute_range: 60 }), '#connection-analysis')).toBe('connections')
  expect(resolveTrafficView(trafficSearch({ node: 'sg-01', live_dimension: 'destination_ips' }))).toBe('live')
  expect(resolveTrafficView(trafficSearch({ traffic_view: 'ledger', conn_domain: 'example.test', minute_range: 360 }), '#connection-analysis')).toBe('ledger')
 })

 it('切换板块保留日期、账本分类和各视图条件，只在新范围重置连接页码', () => {
  const current = trafficSearch({ node: 'sg-01', from: '2026-07-07', to: '2026-07-09', scope: 'outbounds', outbound: 'warp-out', traffic_view: 'connections', minute_range: 360, conn_page: 2, conn_domain: 'example.test' })
  const next = updateTrafficSearch(current, { traffic_view: 'ledger' }, 'connections')
  expect(next).toMatchObject({ ...current, traffic_view: 'ledger' })
  expect(updateTrafficSearch(next, { node: 'sg-01' }, 'ledger').conn_page).toBe(2)
  expect(updateTrafficSearch(next, { to: '2026-07-10' }, 'ledger')).toMatchObject({ node: 'sg-01', from: '2026-07-07', conn_domain: 'example.test', conn_page: undefined, traffic_view: 'ledger' })
 })
})

describe('流量查询', () => {
 it('按 UTC+8 提供包含结束日的快捷日期', () => {
  const now=Date.parse('2026-01-31T16:15:00Z')
  expect(calendarDate(now)).toBe('2026-02-01')
  expect(presetDates('yesterday',now)).toEqual({from:'2026-01-31',to:'2026-01-31'})
  expect(presetDates('week',now)).toEqual({from:'2026-01-26',to:'2026-02-01'})
  expect(presetDates('month',now)).toEqual({from:'2026-02-01',to:'2026-02-01'})
 })
 it('拒绝无效及颠倒日期',()=>{
  expect(dateError('2026-01-01','')).toBeTruthy()
  expect(dateError('2026-02-30','2026-03-01')).toBeTruthy()
  expect(dateError('2026-02-02','2026-02-01')).toBeTruthy()
  expect(dateError('2026-01-01','2026-01-01')).toBe('')
 })
 it('筛选结果汇总和排序保留大整数精度',()=>{
  const rows=[{name:'b',upload_bytes:'9007199254740993',download_bytes:'1'},{name:'a',upload_bytes:'9007199254740994',download_bytes:'1'}]
  expect(sortTraffic(rows,'bytes',r=>r.name)[0].name).toBe('a')
  expect(trafficTotals(rows).upload_bytes).toBe('18014398509481987')
 })
})

import { knownTrafficNodes, minuteNavigation, trafficRankings } from '../src/lib/traffic'
import { demoTraffic } from '../src/demo/traffic'
import { fixtures } from '../src/demo/fixtures'
it('本地用户排行保持节点身份分离和大整数精度', () => {
 const seed = fixtures(Date.now())
 for (const node of seed.nodes) node.local_users = []
 for (const node of seed.nodes.slice(0, 2)) node.local_users = [{ name: '同名', upload_bytes: '9007199254740993', download_bytes: '1', started_at: new Date().toISOString(), active: true }]
 const report = demoTraffic(seed, new URLSearchParams('scope=local'), Date.now())
 const ranking = trafficRankings(report, 'local')
 expect(ranking.identities).toHaveLength(2)
 const first = ranking.identities.find(u => u.filter.node === seed.nodes[0].id)!
 expect(first.upload_bytes).toBe('9007199254740993')
 expect(first.filter.local_user).toBe('同名')
 expect(trafficTotals(ranking.nodes)).toEqual(trafficTotals(ranking.identities))
 const filtered = demoTraffic(seed, new URLSearchParams({scope: 'local', node: first.filter.node!, local_user: '同名'}), Date.now())
 expect(filtered.nodes).toHaveLength(1)
 expect(filtered.nodes[0].local_users[0].name).toBe('同名')
})
it('日趋势与所选时段汇总保持同一统计范围', () => {
 const seed = fixtures(Date.now()), from=calendarDate(Date.now()-6*86400000), to=calendarDate()
 seed.nodes[0].local_users=[{name:'local-history',active:true,started_at:new Date().toISOString(),upload_bytes:'102400',download_bytes:'51200'}]
 const report = demoTraffic(seed, new URLSearchParams({scope:'local',from,to}), Date.now())
 expect(report.trend).toHaveLength(7)
 expect(trafficTotals(report.trend.map(p => ({upload_bytes:p.upload_bytes!,download_bytes:p.download_bytes!})))).toEqual(trafficTotals(report.nodes.flatMap(n => n.local_users)))
})

import { hourlyAllowed, trafficCsv } from '../src/lib/traffic'
it('按小时趋势限制在 7 天内并与按日合计一致', () => {
 expect(hourlyAllowed('', '')).toBe(true)
 expect(hourlyAllowed('2026-01-01', '2026-01-07')).toBe(true)
 expect(hourlyAllowed('2026-01-01', '2026-01-08')).toBe(false)
 expect(trafficSearch({ granularity: 'hour' }).granularity).toBe('hour')
 expect(trafficSearch({ granularity: 'week' }).granularity).toBeUndefined()
 const now = Date.parse('2026-03-10T05:30:00Z'), seed = fixtures(now), day = calendarDate(now)
 const params = { scope: 'inbounds', from: calendarDate(now - 86400000), to: day }
 const daily = demoTraffic(seed, new URLSearchParams(params), now), hourly = demoTraffic(seed, new URLSearchParams({ ...params, granularity: 'hour' }), now)
 expect(daily.granularity).toBe('day')
 expect(hourly.granularity).toBe('hour')
 // 昨天 24 小时，加上今天 00 时至当前 13 时（UTC+8）。
 expect(hourly.trend).toHaveLength(24 + 14)
 expect(hourly.trend.at(-1)!.date).toBe(`${day}T13:00`)
 const sum = (points: typeof daily.trend) => trafficTotals(points.map(p => ({ upload_bytes: p.upload_bytes ?? '0', download_bytes: p.download_bytes ?? '0' })))
 expect(sum(hourly.trend)).toEqual(sum(daily.trend))
 expect(() => demoTraffic(seed, new URLSearchParams({ from: '2026-03-01', to: '2026-03-10', granularity: 'hour' }), now)).toThrow()
})
it('导出 CSV 保留精确字节并防止公式注入', () => {
 const now = Date.now(), seed = fixtures(now), node = seed.nodes[0]
 for (const other of seed.nodes.slice(1)) { other.inbounds = []; other.local_users = [] }
 node.inbounds = [{ tag: '=cmd|"x",1', protocol: 'vmess', port: 443, active: false, started_at: '2026-01-01T00:00:00Z', upload_bytes: '9007199254740993', download_bytes: '7' }]
 node.local_users = [{ name: '张三', active: true, started_at: '2026-01-02T00:00:00Z', upload_bytes: '1', download_bytes: '2' }]
 const inbounds = trafficCsv(demoTraffic(seed, new URLSearchParams(), now), 'inbounds')
 expect(inbounds.startsWith('﻿节点,节点 ID,入口,协议,端口,记录状态,上传字节,下载字节,合计字节,首次纳入采集,统计范围\r\n')).toBe(true)
 const row = inbounds.split('\r\n')[1]
 expect(row).toContain(`"'=cmd|""x"",1",vmess,443,已移除,9007199254740993,7,9007199254741000,2026-01-01T00:00:00Z,全部累计`)
 const local = trafficCsv(demoTraffic(seed, new URLSearchParams({ scope: 'local' }), now), 'local')
 expect(local.split('\r\n')[1]).toBe(`${node.name},${node.id},张三,当前,1,2,3,2026-01-02T00:00:00Z,全部累计`)
 expect(local.endsWith('\r\n')).toBe(true)
})

import { monthRange } from '../src/lib/traffic'
it('按月趋势由每日数据折叠，点击月份定位到整月且不超过今天', () => {
 const now = Date.parse('2026-03-10T05:30:00Z'), seed = fixtures(now)
 expect(monthRange('2026-02', now)).toEqual({ from: '2026-02-01', to: '2026-02-28' })
 expect(monthRange('2024-02', now)).toEqual({ from: '2024-02-01', to: '2024-02-29' })
 expect(monthRange('2026-03', now)).toEqual({ from: '2026-03-01', to: '2026-03-10' })
 expect(trafficSearch({ granularity: 'month' }).granularity).toBe('month')
 const params = { scope: 'inbounds', from: '2026-02-20', to: '2026-03-10' }
 const daily = demoTraffic(seed, new URLSearchParams(params), now), monthly = demoTraffic(seed, new URLSearchParams({ ...params, granularity: 'month' }), now)
 expect(monthly.granularity).toBe('month')
 expect(monthly.trend.map(p => p.date)).toEqual(['2026-02', '2026-03'])
 const sum = (points: typeof daily.trend) => trafficTotals(points.map(p => ({ upload_bytes: p.upload_bytes ?? '0', download_bytes: p.download_bytes ?? '0' })))
 expect(sum(monthly.trend)).toEqual(sum(daily.trend))
 // 演示数据只有最近 14 天明细：二月混有缺失日期，记为不完整。
 expect(monthly.trend[0].status).toBe('partial')
 const recent = demoTraffic(seed, new URLSearchParams({ granularity: 'month' }), now)
 expect(recent.trend).toHaveLength(12)
 expect(recent.trend.at(-1)!.date).toBe('2026-03')
 expect(recent.trend[0]).toMatchObject({ date: '2025-04', status: 'unavailable', upload_bytes: null })
})

import { formatRate } from '../src/lib/format'
import { demoTrafficConnections } from '../src/demo/traffic'
it('支持出站分流排行、CSV 导出与按字节排序的热门连接摘要', () => {
 expect(formatRate(0)).toBe('0 B/s')
 expect(formatRate(1536)).toBe('1.50 KiB/s')
 const now = Date.now(), seed = fixtures(now), node = seed.nodes[0]
 for (const other of seed.nodes.slice(1)) other.outbounds = []
 node.outbounds = [
  { tag: 'direct', active: true, started_at: '2026-01-01T00:00:00Z', upload_bytes: '100', download_bytes: '200' },
  { tag: 'warp-out', active: true, started_at: '2026-01-01T00:00:00Z', upload_bytes: '1000', download_bytes: '9000' },
 ]
 expect(trafficSearch({ scope: 'outbounds', outbound: 'warp-out' })).toMatchObject({ scope: 'outbounds', outbound: 'warp-out' })
 const report = demoTraffic(seed, new URLSearchParams({ scope: 'outbounds' }), now)
 const ranking = trafficRankings(report, 'outbounds')
 expect(ranking.identities[0]).toMatchObject({ id: 'warp-out', upload_bytes: '1000', download_bytes: '9000', filter: { outbound: 'warp-out' } })
 const csv = trafficCsv(report, 'outbounds')
 expect(csv.startsWith('\uFEFF节点,节点 ID,出站标签,记录状态,上传字节,下载字节,合计字节,首次纳入采集,统计范围\r\n')).toBe(true)
 expect(csv).toContain('warp-out,当前,1000,9000,10000')

 const connReport = demoTrafficConnections(seed, new URLSearchParams({ node: node.id }), now)
 expect(connReport.summary.domains[0].name).toBe('example-1.com')
})

it('历史连接按完整结果计算排序与精确钻取，分钟空档保留未知', async () => {
 const { demoTrafficLive, demoTrafficMinutes } = await import('../src/demo/traffic')
 const now = Date.parse('2026-11-29T06:44:12Z'), seed = fixtures(now)
 const params = new URLSearchParams({ summary_by: 'destination_ips', rank_by: 'download', trend_by: 'hour', page_size: '1', page: '2', match: 'exact' })
 const report = demoTrafficConnections(seed, params, now)
 expect(report.items).toHaveLength(1)
 expect(report.total).toBeGreaterThan(1)
 expect(report.summary.destination_ips?.[0].name).toBe('192.0.2.10')
 expect(report.trend?.reduce((n, p) => n + p.connections, 0)).toBe(report.total)
 params.set('domain', 'example-1'); expect(demoTrafficConnections(seed, params, now).total).toBe(0)
 params.set('domain', 'example-1.com'); params.set('destination_port', '443')
 const selected = demoTrafficConnections(seed, params, now)
 expect(selected.items[0]).toMatchObject({ domain: 'example-1.com', network: 'tcp', destination_ip: '192.0.2.10', destination_port: 443 })
 expect(selected.summary.destination_ips).toHaveLength(1)
 const live = demoTrafficLive(seed, new URLSearchParams(), now)
 expect(live.rankings?.domains.some(row => !live.active_items.some(item => item.domain === row.name))).toBe(true)
 const minutes = demoTrafficMinutes(seed, new URLSearchParams({ minutes: '360' }), now)
 expect(minutes.points).toHaveLength(360)
 expect(minutes.points[0]).toMatchObject({ sample_count: 0, avg_upload_bps: null, avg_active_connections: null })
 expect(minutes.points.some(p => p.sample_count > 0 && p.avg_download_bps !== null)).toBe(true)
})

it('连接排行 CSV 只导出当前维度，保留超大精确字节并中和公式', async () => {
 const { connectionRankingCsv } = await import('../src/lib/traffic')
 const report = demoTrafficConnections(fixtures(Date.now()), new URLSearchParams(), Date.now())
 report.summary.domains = [{ name: ' =HYPERLINK("x,y")\n', connections: 17, upload_bytes: '9007199254740993', download_bytes: '420' }]
 const csv = connectionRankingCsv(report, 'domains', 'upload')
 expect(csv).toContain('"\' =HYPERLINK(""x,y"")\n"')
 expect(csv).toContain('17,9007199254740993,420,9007199254741413,')
 expect(csv).toMatch(/,1,未标记\r\n$/)
})


it('累计账本排除无快照节点，但保留实测零与历史账本', () => {
 const now = Date.parse('2026-11-29T06:44:12Z'), seed = fixtures(now)
 const report = demoTraffic(seed, new URLSearchParams(), now)
 const [waiting, zero] = report.nodes
 waiting.quality = { ...waiting.quality, sampled_at: null }
 zero.quality = { ...zero.quality, sampled_at: report.as_of }
 zero.inbounds = []
 expect(knownTrafficNodes(report)).not.toContain(waiting)
 expect(trafficRankings(report).nodes.find(n => n.id === zero.id)?.upload_bytes).toBe('0')
 const history = demoTraffic(seed, new URLSearchParams({ from: '2026-11-29', to: '2026-11-29' }), now)
 history.nodes[0].quality = waiting.quality
 expect(knownTrafficNodes(history)).toContain(history.nodes[0])
})

it('分钟翻页使用服务端排他边界，跨 UTC+8 午夜不丢样、保留期末不再向前查询', async () => {
 const { demoTrafficMinutes } = await import('../src/demo/traffic')
 const now = Date.parse('2026-11-29T16:05:12Z'), seed = fixtures(now)
 const recent = demoTrafficMinutes(seed, new URLSearchParams(), now)
 const { earlier, oldest } = minuteNavigation(recent, 60)
 expect(earlier).toBe('2026-11-29T15:06:00.000Z')
 const prev = demoTrafficMinutes(seed, new URLSearchParams({ to: earlier! }), now)
 expect(prev.to).toBe(recent.from)
 expect(Date.parse(prev.points.at(-1)!.timestamp) + 60_000).toBe(Date.parse(recent.points[0].timestamp))
 expect(minuteNavigation(prev, 60).later).toBeUndefined()
 const first = demoTrafficMinutes(seed, new URLSearchParams({ to: new Date(oldest + 120_000).toISOString() }), now)
 expect(first.points).toHaveLength(2)
 expect(minuteNavigation(first, 60).earlier).toBeUndefined()
})

it('来源 IP 深链仅承接入口、节点和日期，来源与目标不会混淆', async () => {
 const { sourceIpDrill } = await import('../src/lib/traffic')
 const { dimensions } = await import('../src/lib/connection-analysis')
 const route = sourceIpDrill('sg-01', 'sbctl-in-vless-9443', { from:'2026-11-29', to:'2026-11-29' })
 expect(route).toMatchObject({ traffic_view:'connections', node:'sg-01', conn_inbound:'sbctl-in-vless-9443', from:'2026-11-29', to:'2026-11-29', conn_dimension:'source_ips', conn_sort:'bytes' })
 expect(route).not.toHaveProperty('conn_ip')
 expect(trafficSearch({ ...route, conn_source_ip:'2001:db8::a' })).toMatchObject({ ...route, conn_source_ip:'2001:db8::a' })
 expect(dimensions.source_ips.field).toBe('source_ip')
 expect(dimensions.destination_ips.field).toBe('destination_ip')
 const now = Date.parse('2026-11-29T06:44:12Z'), seed = fixtures(now)
 const report = demoTrafficConnections(seed, new URLSearchParams({ node:'sg-01', source_ip:'2001:db8:1::2', summary_by:'source_ips', match:'exact' }), now)
 expect(report.items[0]).toMatchObject({ source_ip:'2001:db8:1::2', destination_ip:'2001:db8::2' })
 expect(report.summary.source_ips).toHaveLength(1)
})

it('授权用户演示的节点、截止日期和空档独立，历史空档不套用累计', async () => {
 const { demoManagedUserTraffic } = await import('../src/demo/traffic')
 const { trafficViewDateError } = await import('../src/lib/traffic')
 expect(trafficViewDateError('2026-01-01','2026-04-01','managed-users')).toContain('最多查询 90 天')
 expect(trafficViewDateError('2026-01-01','2026-03-31','managed-users')).toBe('')
 const now = Date.parse('2026-11-29T06:44:12Z'), seed = fixtures(now)
 const all = demoManagedUserTraffic(seed, new URLSearchParams({ node:'sg-01' }), now)
 expect(all).toMatchObject({ scope:'cumulative', selected_nodes:1, sampled_nodes:1, attribution_incomplete:false })
 expect(all.rows.length).toBeGreaterThan(0)
 const recent = demoManagedUserTraffic(seed, new URLSearchParams({ node:'sg-01', from:'2026-11-29', to:'2026-11-29' }), now)
 expect(recent).toMatchObject({ scope:'period', from:'2026-11-29', to:'2026-11-29', selected_nodes:1, attribution_incomplete:true })
 expect(recent.rows[0].upload_bytes).not.toBe(all.rows[0].upload_bytes)
 const old = demoManagedUserTraffic(seed, new URLSearchParams({ node:'sg-01', from:'2026-11-01', to:'2026-11-05' }), now)
 expect(old).toMatchObject({ scope:'period', selected_nodes:1, sampled_nodes:0, attribution_incomplete:true, rows:[] })
})

it('连接分析辅助计算安全处理 BigInt、零分母和持续时长', async () => {
 const { averageBytes, formatDuration, sharePercent } = await import('../src/lib/connection-analysis')
 expect(sharePercent(0n, 0n)).toBe(0)
 expect(sharePercent(100n, 400n)).toBe(25)
 expect(sharePercent(9007199254740993n, 9007199254740993n)).toBe(100)
 expect(averageBytes(0n, 0)).toBe('0')
 expect(averageBytes(10240n, 4)).toBe('2560')
 expect(formatDuration('2026-12-23T10:00:00Z', '2026-12-23T10:00:00Z')).toBe('<1s')
 expect(formatDuration('2026-12-23T10:00:00Z', '2026-12-23T10:00:20Z')).toBe('20s')
 expect(formatDuration('2026-12-23T10:00:00Z', '2026-12-23T10:01:28Z')).toBe('1m 28s')
 expect(formatDuration('2026-12-23T10:00:00Z', '2026-12-23T12:15:00Z')).toBe('2h 15m')
 expect(formatDuration('2026-12-23T10:00:00Z', '')).toBe('')
})
