import { describe, expect, it } from 'vitest'
import type { Schema } from '../src/api/types'
import { formatRate } from '@/shared/lib/format'
import { averageBytes, dimensions, formatDuration, formatGapReason, formatUserRefsCompact, formatUserRefsFull, gapReasonLabels, resolveUserDisplay, sharePercent } from '@/shared/lib/connection-analysis'
import { CONN_COLUMNS, DEFAULT_CONN_COLUMN_PREFS, loadConnColumnPrefs } from '@/shared/lib/connection-columns'
import {
  calendarDate,
  connectionRankingCsv,
  dateError,
  hourlyAllowed,
  knownTrafficNodes,
  minuteNavigation,
  monthRange,
  presetDates,
  resolveTrafficView,
  sortTraffic,
  sourceIpDrill,
  trafficCsv,
  trafficRankings,
  trafficSearch,
  trafficTotals,
  trafficViewDateError,
  updateTrafficSearch,
} from '@/shared/lib/traffic'

function makeNode(id: string, name: string, overrides: Partial<Schema['Node']> = {}): Schema['Node'] {
  return {
    id,
    name,
    region: 'sg',
    location: '新加坡',
    status: 'online',
    quality: {
      status: 'complete',
      started_at: '2026-01-01T00:00:00Z',
      sampled_at: '2026-11-29T06:44:00Z',
      has_historical_gap: false,
      gap_count: 0,
      has_collector_restart: false,
      restart_count: 0,
    },
    inbounds: [],
    outbounds: [],
    local_users: [],
    ...overrides,
  } as unknown as Schema['Node']
}

function makeReport(nodes: Schema['Node'][], overrides: Partial<Schema['TrafficReport']> = {}): Schema['TrafficReport'] {
  return {
    scope: 'inbounds',
    from: '',
    to: '',
    granularity: 'day',
    trend: [],
    trend_from: '',
    trend_to: '',
    nodes,
    periods: [],
    timezone: 'Asia/Singapore',
    as_of: '2026-11-29T06:44:12Z',
    ...overrides,
  }
}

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

describe('流量查询与粒度边界', () => {
  it('按 UTC+8 提供包含结束日的快捷日期', () => {
    const now = Date.parse('2026-01-31T16:15:00Z')
    expect(calendarDate(now)).toBe('2026-02-01')
    expect(presetDates('yesterday', now)).toEqual({ from: '2026-01-31', to: '2026-01-31' })
    expect(presetDates('week', now)).toEqual({ from: '2026-01-26', to: '2026-02-01' })
    expect(presetDates('month', now)).toEqual({ from: '2026-02-01', to: '2026-02-01' })
  })

  it('拒绝无效及颠倒日期并限制授权用户与按小时粒度区间', () => {
    expect(dateError('2026-01-01', '')).toBeTruthy()
    expect(dateError('2026-02-30', '2026-03-01')).toBeTruthy()
    expect(dateError('2026-02-02', '2026-02-01')).toBeTruthy()
    expect(dateError('2026-01-01', '2026-01-01')).toBe('')

    expect(hourlyAllowed('', '')).toBe(true)
    expect(hourlyAllowed('2026-01-01', '2026-01-07')).toBe(true)
    expect(hourlyAllowed('2026-01-01', '2026-01-08')).toBe(false)
    expect(trafficSearch({ granularity: 'hour' }).granularity).toBe('hour')
    expect(trafficSearch({ granularity: 'month' }).granularity).toBe('month')
    expect(trafficSearch({ granularity: 'week' }).granularity).toBeUndefined()

    expect(trafficViewDateError('2026-01-01', '2026-04-01', 'managed-users')).toContain('最多查询 90 天')
    expect(trafficViewDateError('2026-01-01', '2026-03-31', 'managed-users')).toBe('')
  })

  it('月份点击定位整月且不超过今天，含闰年二月', () => {
    const now = Date.parse('2026-03-10T05:30:00Z')
    expect(monthRange('2026-02', now)).toEqual({ from: '2026-02-01', to: '2026-02-28' })
    expect(monthRange('2024-02', now)).toEqual({ from: '2024-02-01', to: '2024-02-29' })
    expect(monthRange('2026-03', now)).toEqual({ from: '2026-03-01', to: '2026-03-10' })
  })

  it('筛选结果汇总和排序保留大整数精度', () => {
    const rows = [
      { name: 'b', upload_bytes: '9007199254740993', download_bytes: '1' },
      { name: 'a', upload_bytes: '9007199254740994', download_bytes: '1' },
    ]
    expect(sortTraffic(rows, 'bytes', r => r.name)[0].name).toBe('a')
    expect(trafficTotals(rows).upload_bytes).toBe('18014398509481987')
    expect(formatRate(0)).toBe('0 B/s')
    expect(formatRate(1536)).toBe('1.50 KiB/s')
  })
})

describe('排行、CSV 导出与账本质量', () => {
  it('本地用户排行保持节点身份分离和大整数精度', () => {
    const report = makeReport([
      makeNode('sg-01', '新加坡 01', {
        local_users: [{ name: '同名', upload_bytes: '9007199254740993', download_bytes: '1', started_at: '2026-01-01T00:00:00Z', active: true }],
      }),
      makeNode('jp-01', '东京 01', {
        local_users: [{ name: '同名', upload_bytes: '9007199254740993', download_bytes: '1', started_at: '2026-01-01T00:00:00Z', active: true }],
      }),
    ])
    const ranking = trafficRankings(report, 'local')
    expect(ranking.identities).toHaveLength(2)
    const first = ranking.identities.find(u => u.filter.node === 'sg-01')!
    expect(first.upload_bytes).toBe('9007199254740993')
    expect(first.filter.local_user).toBe('同名')
    expect(trafficTotals(ranking.nodes)).toEqual(trafficTotals(ranking.identities))
  })

  it('导出 CSV 保留精确字节并防止公式注入（入站 / 本地 / 出站）', () => {
    const node = makeNode('sg-01', '新加坡 01', {
      inbounds: [{ tag: '=cmd|"x",1', protocol: 'vmess', port: 443, active: false, started_at: '2026-01-01T00:00:00Z', upload_bytes: '9007199254740993', download_bytes: '7' }],
      local_users: [{ name: '张三', active: true, started_at: '2026-01-02T00:00:00Z', upload_bytes: '1', download_bytes: '2' }],
      outbounds: [
        { tag: 'direct', active: true, started_at: '2026-01-01T00:00:00Z', upload_bytes: '100', download_bytes: '200' },
        { tag: 'warp-out', active: true, started_at: '2026-01-01T00:00:00Z', upload_bytes: '1000', download_bytes: '9000' },
      ],
    })
    const report = makeReport([node])

    const inbounds = trafficCsv(report, 'inbounds')
    expect(inbounds.startsWith('\uFEFF节点,节点 ID,入口,协议,端口,记录状态,上传字节,下载字节,合计字节,首次纳入采集,统计范围\r\n')).toBe(true)
    expect(inbounds.split('\r\n')[1]).toContain(`"'=cmd|""x"",1",vmess,443,已移除,9007199254740993,7,9007199254741000,2026-01-01T00:00:00Z,全部累计`)

    const local = trafficCsv(report, 'local')
    expect(local.split('\r\n')[1]).toBe('新加坡 01,sg-01,张三,当前,1,2,3,2026-01-02T00:00:00Z,全部累计')
    expect(local.endsWith('\r\n')).toBe(true)

    expect(trafficSearch({ scope: 'outbounds', outbound: 'warp-out' })).toMatchObject({ scope: 'outbounds', outbound: 'warp-out' })
    const outRanking = trafficRankings(report, 'outbounds')
    expect(outRanking.identities[0]).toMatchObject({ id: 'warp-out', upload_bytes: '1000', download_bytes: '9000', filter: { outbound: 'warp-out' } })
    const outCsv = trafficCsv(report, 'outbounds')
    expect(outCsv.startsWith('\uFEFF节点,节点 ID,出站标签,记录状态,上传字节,下载字节,合计字节,首次纳入采集,统计范围\r\n')).toBe(true)
    expect(outCsv).toContain('warp-out,当前,1000,9000,10000')
  })

  it('连接排行 CSV 只导出当前维度，保留超大精确字节并中和公式', () => {
    const report: Schema['TrafficConnectionReport'] = {
      items: [],
      total: 17,
      page: 1,
      page_size: 20,
      retention_days: 90,
      from: '2026-11-29T00:00:00Z',
      to: '2026-11-29T06:44:00Z',
      as_of: '2026-11-29T06:44:12Z',
      history_gap: false,
      summary: {
        domains: [{ name: ' =HYPERLINK("x,y")\n', connections: 17, upload_bytes: '9007199254740993', download_bytes: '420' }],
        destinations: [],
        outbounds: [],
        rules: [],
      },
    }
    const csv = connectionRankingCsv(report, 'domains', 'upload')
    expect(csv).toContain('"\' =HYPERLINK(""x,y"")\n"')
    expect(csv).toContain('17,9007199254740993,420,9007199254741413,')
    expect(csv).toMatch(/,1,未标记\r\n$/)
  })

  it('累计账本排除无快照节点，但保留实测零与历史账本', () => {
    const waiting = makeNode('sg-01', '新加坡 01')
    waiting.quality = { ...waiting.quality, sampled_at: null }
    const zero = makeNode('sg-02', '新加坡 02', { inbounds: [] })
    const cumulative = makeReport([waiting, zero])
    expect(knownTrafficNodes(cumulative)).not.toContain(waiting)
    expect(trafficRankings(cumulative).nodes.find(n => n.id === zero.id)?.upload_bytes).toBe('0')

    const history = makeReport([waiting], { from: '2026-11-29', to: '2026-11-29' })
    expect(knownTrafficNodes(history)).toContain(waiting)
  })
})

describe('分钟翻页、来源 IP 深链与连接分析计算', () => {
  it('分钟翻页使用服务端排他边界，保留期末不再向前查询', () => {
    const retentionDays = 7
    const asOf = '2026-11-29T16:05:12Z'
    const limitTs = Date.parse('2026-11-29T16:06:00.000Z')
    const makeSeries = (fromMs: number, toMs: number): Pick<Schema['LiveMinuteReport'], 'from' | 'to' | 'as_of' | 'retention_days'> => ({
      from: new Date(fromMs).toISOString(),
      to: new Date(toMs).toISOString(),
      retention_days: retentionDays,
      as_of: asOf,
    })

    const recent = makeSeries(limitTs - 60 * 60_000, limitTs)
    const nav1 = minuteNavigation(recent, 60)
    expect(nav1.earlier).toBe('2026-11-29T15:06:00.000Z')
    expect(nav1.later).toBeUndefined()

    const prev = makeSeries(limitTs - 120 * 60_000, limitTs - 60 * 60_000)
    expect(minuteNavigation(prev, 60).later).toBeUndefined()

    const nearFloor = makeSeries(nav1.oldest, nav1.oldest + 120_000)
    expect(minuteNavigation(nearFloor, 60).earlier).toBeUndefined()
    expect(minuteNavigation(nearFloor, 60).later).toBeTruthy()
  })

  it('来源 IP 深链仅承接入口、节点和日期，来源与目标不会混淆', () => {
    const route = sourceIpDrill('sg-01', 'sbctl-in-vless-9443', { from: '2026-11-29', to: '2026-11-29' })
    expect(route).toMatchObject({ traffic_view: 'connections', node: 'sg-01', conn_inbound: 'sbctl-in-vless-9443', from: '2026-11-29', to: '2026-11-29', conn_dimension: 'source_ips', conn_sort: 'bytes' })
    expect(route).not.toHaveProperty('conn_ip')
    expect(trafficSearch({ ...route, conn_source_ip: '2001:db8::a' })).toMatchObject({ ...route, conn_source_ip: '2001:db8::a' })
    expect(dimensions.source_ips.field).toBe('source_ip')
    expect(dimensions.destination_ips.field).toBe('destination_ip')
  })

  it('连接分析辅助计算安全处理 BigInt、零分母和持续时长', () => {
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
    expect(formatGapReason('sequence_skip')).toBe(gapReasonLabels.sequence_skip)
    expect(formatGapReason('cursor_jump')).toBe('游标断层')
    expect(formatGapReason('agent_reported')).toBe('节点缓冲溢出')
    expect(formatGapReason('initial_offset')).toBe('首次接入偏移')
    expect(formatGapReason('legacy_unknown')).toBe('历史遗留标记')
    expect(formatGapReason(undefined)).toBe('采集缺口')
  })

  it('用户维度、列配置迁移与来源 IP 用户归属格式化保持一致', () => {
    expect(dimensions.users).toEqual({ label: '用户', field: 'user_id', key: 'user_id' })
    expect(CONN_COLUMNS.some(c => c.id === 'user' && c.defaultVisible)).toBe(true)
    expect(DEFAULT_CONN_COLUMN_PREFS.visible).toContain('user')

    const map = new Map([['usr_alice', '爱丽丝']])
    expect(resolveUserDisplay('usr_alice', undefined, map)).toBe('爱丽丝')
    expect(resolveUserDisplay('usr_alice', '后端别名', map)).toBe('后端别名')
    expect(resolveUserDisplay('LocalUser', undefined, map)).toBe('LocalUser')
    expect(formatUserRefsCompact([{ id: 'usr_alice', name: '爱丽丝' }], 1, map)).toBe('爱丽丝')
    expect(formatUserRefsCompact([{ id: 'usr_alice', name: '爱丽丝' }, { id: 'usr_bob', name: '鲍勃' }], 3, map)).toBe('爱丽丝 等 3 人')
    expect(formatUserRefsFull([{ id: 'usr_alice', name: '爱丽丝' }, { id: 'usr_bob', name: '鲍勃' }], 3, map)).toBe('爱丽丝、鲍勃 等共 3 人')

    // Verify legacy v2 localStorage prefs automatically surface the new user column after source_ip.
    const store = new Map<string, string>([
      ['sbctl-conn-table-columns-v2', JSON.stringify({ order: ['started_at', 'source_ip', 'target'], visible: ['started_at', 'source_ip', 'target'] })],
    ])
    const prevStorage = globalThis.localStorage
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      value: {
        getItem: (k: string) => store.get(k) ?? null,
        setItem: (k: string, v: string) => { store.set(k, v) },
      },
    })
    try {
      const migrated = loadConnColumnPrefs()
      expect(migrated.visible).toContain('user')
      expect(migrated.order.indexOf('user')).toBe(migrated.order.indexOf('source_ip') + 1)
    } finally {
      Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: prevStorage })
    }

    const report: Schema['TrafficConnectionReport'] = {
      items: [],
      total: 2,
      page: 1,
      page_size: 20,
      retention_days: 14,
      from: '2026-11-29T00:00:00Z',
      to: '2026-11-29T06:44:00Z',
      as_of: '2026-11-29T06:44:12Z',
      history_gap: false,
      summary: {
        domains: [],
        destinations: [],
        outbounds: [],
        rules: [],
        source_ips: [{ name: '223.74.217.174', connections: 2, upload_bytes: '10', download_bytes: '90', users: [{ id: 'usr_alice', name: '爱丽丝' }], user_count: 1 }],
        users: [{ name: 'usr_alice', label: '爱丽丝', connections: 2, upload_bytes: '10', download_bytes: '90' }],
      },
    }
    const srcCsv = connectionRankingCsv(report, 'source_ips', 'bytes')
    expect(srcCsv).toContain('排名,维度,值,对应用户,归属地,')
    expect(srcCsv).toContain('223.74.217.174,爱丽丝,')
    const userCsv = connectionRankingCsv(report, 'users', 'bytes')
    expect(userCsv).toContain('排名,维度,用户名称,用户 ID,')
    expect(userCsv).toContain('爱丽丝,usr_alice,')
  })
})
