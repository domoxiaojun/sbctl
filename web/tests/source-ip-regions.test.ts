import { describe, expect, it } from 'vitest'
import type { Schema } from '../src/api/types'
import {
  aggregateLiveSourceIpRegions,
  aggregateRegionsByCountry,
  sourceIpRegionsCsv,
} from '@/shared/lib/source-ip-regions'

describe('source-ip-regions helpers', () => {
  const sampleRegions: Schema['TrafficSourceRegionStat'][] = [
    {
      key: 'CN:广东省',
      country_code: 'CN',
      country: '中国',
      subdivision: '广东省',
      label: '中国 · 广东省',
      unique_ips: 5,
      ipv4_ips: 3,
      ipv6_ips: 2,
      connections: 120,
      upload_bytes: '1000',
      download_bytes: '4000',
      cities: [
        { label: '深圳市', city: '深圳市', unique_ips: 3, connections: 80, upload_bytes: '600', download_bytes: '2400', sample_ips: ['113.108.81.189'] },
        { label: '珠海市', city: '珠海市', unique_ips: 2, connections: 40, upload_bytes: '400', download_bytes: '1600', sample_ips: ['112.92.74.12'] },
      ],
      top_ips: [
        { ip: '113.108.81.189', family: 'ipv4', location: '中国 · 广东省 · 深圳市', network: '电信 · 腾讯云', connections: 80, upload_bytes: '600', download_bytes: '2400' },
      ],
    },
    {
      key: 'CN:上海市',
      country_code: 'CN',
      country: '中国',
      subdivision: '上海市',
      label: '中国 · 上海市',
      unique_ips: 2,
      ipv4_ips: 1,
      ipv6_ips: 1,
      connections: 30,
      upload_bytes: '200',
      download_bytes: '800',
      cities: [
        { label: '青浦区', district: '青浦区', unique_ips: 2, connections: 30, upload_bytes: '200', download_bytes: '800', sample_ips: ['183.195.95.245'] },
      ],
      top_ips: [
        { ip: '183.195.95.245', family: 'ipv4', location: '中国 · 上海市 · 青浦区', network: '移动', connections: 30, upload_bytes: '200', download_bytes: '800' },
      ],
    },
    {
      key: 'HK',
      country_code: 'HK',
      country: '香港',
      label: '香港',
      unique_ips: 1,
      ipv4_ips: 1,
      ipv6_ips: 0,
      connections: 10,
      upload_bytes: '100',
      download_bytes: '100',
      cities: [],
      top_ips: [
        { ip: '112.118.4.187', family: 'ipv4', location: '香港', network: 'AS4760 HKT', connections: 10, upload_bytes: '100', download_bytes: '100' },
      ],
    },
  ]

  it('collapses China provinces cleanly into a single CN country row with province breakdown', () => {
    const collapsed = aggregateRegionsByCountry(sampleRegions)
    expect(collapsed).toHaveLength(2)
    expect(collapsed[0].country_code).toBe('CN')
    expect(collapsed[0].unique_ips).toBe(7)
    expect(collapsed[0].ipv4_ips).toBe(4)
    expect(collapsed[0].ipv6_ips).toBe(3)
    expect(collapsed[0].connections).toBe(150)
    expect(collapsed[0].upload_bytes).toBe('1200')
    expect(collapsed[0].download_bytes).toBe('4800')
    expect(collapsed[0].cities.map(c => `${c.label}:${c.unique_ips}`)).toEqual(['广东省:5', '上海市:2'])
    expect(collapsed[1].country_code).toBe('HK')
    expect(collapsed[1].unique_ips).toBe(1)
  })

  it('exports UTF-8 BOM CSV with shares and formula protection', () => {
    const evil: Schema['TrafficSourceRegionStat'] = {
      ...sampleRegions[2],
      label: '=HYPERLINK("http://evil")',
    }
    const csv = sourceIpRegionsCsv([sampleRegions[0], evil], { mode: 'province', from: '2027-01-01', to: '2027-01-02' })
    expect(csv.startsWith('\uFEFF排名,')).toBe(true)
    expect(csv).toContain('中国 · 广东省')
    expect(csv).toContain('83.3')
    expect(csv).toContain('\'=HYPERLINK')
  })

  it('deduplicates live active connections by unique source IP and groups by province/country/private', () => {
    const makeConn = (id: string, sourceIp: string, geo?: Schema['IPGeolocation'], downBps = 100): Schema['TrafficConnection'] => ({
      node_id: 'node_hk',
      connection_id: id,
      inbound_id: 'inb_1',
      inbound: 'anytls-in',
      inbound_type: 'anytls',
      network: 'tcp',
      domain: 'example.com',
      destination: '1.1.1.1:443',
      source: `${sourceIp}:54321`,
      source_ip: sourceIp,
      source_geo: geo,
      outbound: 'direct',
      outbound_type: 'direct',
      rule: 'final',
      chain: ['anytls-in', 'direct'],
      upload_bytes: '100',
      download_bytes: '200',
      upload_bps: 50,
      download_bps: downBps,
      started_at: '2027-01-01T00:00:00Z',
      closed_at: '',
    })

    const active: Schema['TrafficConnection'][] = [
      // Same IPv4 in Shanghai Qingpu with 2 active connections -> must count as 1 unique IP!
      makeConn('c1', '183.195.95.245', { source: 'geocn', country_code: 'CN', country: '中国', subdivision: '上海', district: '青浦区', isp: '移动' }, 500),
      makeConn('c2', '183.195.95.245', { source: 'geocn', country_code: 'CN', country: '中国', subdivision: '上海市', district: '青浦区', isp: '移动' }, 300),
      // Second IP (IPv6) in Shanghai Yangpu -> total Shanghai = 2 unique IPs
      makeConn('c3', '2409:8a1e::1', { source: 'geocn', country_code: 'CN', country: '中国', subdivision: '上海市', district: '杨浦区', isp: '移动' }, 200),
      // Private CGNAT IP
      makeConn('c4', '100.64.1.8', undefined, 50),
    ]

    const liveRegions = aggregateLiveSourceIpRegions(active)
    expect(liveRegions).toHaveLength(2)
    expect(liveRegions[0].key).toBe('CN:上海市')
    expect(liveRegions[0].uniqueIps).toBe(2)
    expect(liveRegions[0].ipv4Ips).toBe(1)
    expect(liveRegions[0].ipv6Ips).toBe(1)
    expect(liveRegions[0].activeConnections).toBe(3)
    expect(liveRegions[0].cities.map(c => `${c.label}:${c.uniqueIps}`).sort()).toEqual(['杨浦区:1', '青浦区:1'])
    expect(liveRegions[1].key).toBe('PRIVATE')
    expect(liveRegions[1].uniqueIps).toBe(1)
  })
})
