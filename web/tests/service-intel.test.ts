import { describe, expect, it } from 'vitest'
import { identifyService, serviceToneClass } from '../src/lib/service-intel'
import { analysisSearch } from '../src/lib/connection-analysis'
import { buildLiveGlobeArcs, resolveGeoCoord } from '../src/components/atlas/globe-arcs'
import { formatAxisTime, formatSliceRange, parseTimeInTimeZone } from '../src/lib/format'
import { buildLiveChartSeries } from '../src/lib/live-chart'
import type { Schema } from '../src/api/types'

describe('应用/服务智能识别引擎 (service-intel)', () => {
  it('能从常见 CDN 与主域名准确识别应用服务', () => {
    expect(identifyService({ domain: 'v45.tiktokcdn.com' })?.name).toBe('TikTok')
    expect(identifyService({ domain: 'ios.chat.openai.com' })?.name).toBe('OpenAI')
    expect(identifyService({ domain: 'chatgpt.com' })?.name).toBe('OpenAI')
    expect(identifyService({ domain: 'api.anthropic.com' })?.name).toBe('Claude')
    expect(identifyService({ domain: 'rr3---sn-ogueln7z.googlevideo.com' })?.name).toBe('YouTube')
    expect(identifyService({ domain: 'raw.githubusercontent.com' })?.name).toBe('GitHub')
  })

  it('能从完整 Telegram CIDR 或 GeoIP AS 组织兜底识别服务', () => {
    expect(identifyService({ ip: '91.108.56.143' })?.name).toBe('Telegram')
    expect(identifyService({ ip: '91.108.13.5' })?.name).toBe('Telegram')
    expect(identifyService({ ip: '149.154.165.10' })?.name).toBe('Telegram')
    expect(identifyService({ ip: '1.1.1.1' })?.name).toBe('Cloudflare DNS')
    expect(identifyService({
      ip: '198.51.100.1',
      geo: { source: 'maxmind', country_code: 'SG', country: '新加坡', as_org: 'Telegram Messenger Inc' },
    })?.name).toBe('Telegram')
    expect(serviceToneClass('cyan', true)).toContain('text-cyan-200')
  })

  it('未知域名返回 null 避免误标', () => {
    expect(identifyService({ domain: 'sjc.domob.org', ip: '203.0.113.10' })).toBeNull()
  })
})

describe('连接分析 URL 状态解析扩展', () => {
  it('支持精确时间切片参数与 4 维实时排行参数', () => {
    const parsed = analysisSearch({
      conn_from_ts: '2027-01-01T01:00:00.000Z',
      conn_to_ts: '2027-01-01T02:00:00.000Z',
      live_dimension: 'nodes',
    })
    expect(parsed.conn_from_ts).toBe('2027-01-01T01:00:00.000Z')
    expect(parsed.conn_to_ts).toBe('2027-01-01T02:00:00.000Z')
    expect(parsed.live_dimension).toBe('nodes')

    expect(analysisSearch({ live_dimension: 'source_ips' }).live_dimension).toBe('source_ips')
    expect(analysisSearch({ conn_from_ts: 'not-a-date' }).conn_from_ts).toBeUndefined()
  })
})

describe('结构化时区格式化与实时波形排序', () => {
  it('同日与跨日切片格式在任意时区下保持准确无截断', () => {
    expect(formatAxisTime('2027-01-01T01:30:00Z', 'Asia/Shanghai')).toBe('01/01 09:30')
    expect(formatSliceRange('2027-01-01T01:00:00Z', '2027-01-01T02:00:00Z', 'Asia/Shanghai')).toBe('01/01 09:00 ~ 10:00')
    expect(formatSliceRange('2026-12-31T15:00:00Z', '2026-12-31T17:00:00Z', 'Asia/Shanghai')).toBe('12/31 23:00 ~ 01/01 01:00')
    const parsedMs = parseTimeInTimeZone('2027-01-01 09:30', 'Asia/Shanghai')
    expect(parsedMs).toBe(Date.parse('2027-01-01T01:30:00.000Z'))
  })

  it('乱序 live history 先排序再合并 liveAnchor', () => {
    const series = buildLiveChartSeries(
      [
        { timestamp: '2027-01-01T01:00:20Z', download_bps: 200, upload_bps: 20, active_connections: 2, sampled_nodes: 1, rate_nodes: 1 },
        { timestamp: '2027-01-01T01:00:10Z', download_bps: 100, upload_bps: 10, active_connections: 1, sampled_nodes: 1, rate_nodes: 1 },
      ],
      '2027-01-01T01:00:22Z',
      60,
      { timestamp: '2027-01-01T01:00:21Z', downloadBps: 260, uploadBps: 30, activeConnections: 3, sampledNodes: 1, rateNodes: 1 },
      'UTC',
    )
    expect(series.points.length).toBe(2)
    expect(series.points[0].downloadBps).toBe(100)
    expect(series.points[1].downloadBps).toBe(260)
    expect(series.points[0].timeLabel).toBe('01:00:10')
  })
})

describe('3D 地球实时飞线解析 (globe-arcs)', () => {
  it('能将 GeoCN 中文与英文省市解析到真实经纬度并归一化大写地区码', () => {
    const sh = resolveGeoCoord({ source: 'geocn', country_code: 'CN', country: '中国', subdivision: '上海市', city: '上海市' })
    expect(sh?.coord.lon).toBeCloseTo(121.47, 1)
    expect(sh?.coord.lat).toBeCloseTo(31.23, 1)
    const szEn = resolveGeoCoord({ source: 'maxmind', country_code: 'CN', country: 'China', city: 'Shenzhen' })
    expect(szEn?.coord.lon).toBeCloseTo(114.05, 1)

    const live: Schema['LiveTraffic'] = {
      as_of: '2027-01-01T01:00:00Z',
      sampled_at: '2027-01-01T01:00:00Z',
      fresh_node_count: 1,
      expected_node_count: 1,
      upload_bps: 1000,
      download_bps: 5000,
      active_connections: 1,
      nodes: [],
      history: [],
      active_items: [{
        node_id: 'node_hk',
        connection_id: 'c1',
        inbound_id: 'in1',
        inbound: 'anytls',
        inbound_type: 'anytls',
        network: 'tcp',
        domain: 'chatgpt.com',
        destination: '104.18.0.1:443',
        source: '2409:8a1e::1',
        outbound: 'direct',
        outbound_type: 'direct',
        chain: ['direct'],
        rule: 'final',
        upload_bytes: '1024',
        download_bytes: '8192',
        upload_bps: 1000,
        download_bps: 5000,
        started_at: '2027-01-01T01:00:00Z',
        closed_at: '',
        source_geo: { source: 'geocn', country_code: 'CN', country: '中国', subdivision: '上海市', city: '上海市' },
        destination_geo: { source: 'maxmind', country_code: 'US', country: '美国' },
      }],
    }
    const arcs = buildLiveGlobeArcs(live, new Map([['node_hk', 'HK']]))
    expect(arcs.length).toBe(2)
    expect(arcs.some(a => a.kind === 'inbound' && a.label?.includes('上海'))).toBe(true)
    expect(arcs.some(a => a.kind === 'outbound' && a.label?.includes('HK'))).toBe(true)
  })
})
