import type { Schema } from '@/api/types'
import { csvSafeCell } from '@/shared/lib/format'
import { classifyLocalIp, formatGeoLocation, formatGeoNetwork, normalizeIpLiteral } from '@/shared/lib/ip-geo'

export type SourceRegionStat = Schema['TrafficSourceRegionStat']
export type SourceRegionCity = Schema['TrafficSourceRegionCity']
export type SourceRegionIP = Schema['TrafficSourceRegionIP']

function safeBigInt(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

export function regionTotalBytes(r: { upload_bytes: string; download_bytes: string }): bigint {
  return safeBigInt(r.upload_bytes) + safeBigInt(r.download_bytes)
}

/**
 * Collapses China province-level rows (`CN:*`) into a single `CN` country entry whose
 * `cities` array lists each province's unique IP count and traffic, enabling a clean
 * instant toggle between "中国按省细分" and "按国家/地区汇总" without re-querying the backend.
 */
export function aggregateRegionsByCountry(regions: SourceRegionStat[]): SourceRegionStat[] {
  const byCountry = new Map<string, {
    key: string
    country_code: string
    country: string
    label: string
    unique_ips: number
    ipv4_ips: number
    ipv6_ips: number
    connections: number
    upload: bigint
    download: bigint
    cities: SourceRegionCity[]
    topIps: Map<string, SourceRegionIP>
  }>()

  for (const r of regions) {
    const code = r.country_code || r.key
    let cur = byCountry.get(code)
    if (!cur) {
      cur = {
        key: code,
        country_code: code,
        country: r.country || code,
        label: r.country || r.label || code,
        unique_ips: 0,
        ipv4_ips: 0,
        ipv6_ips: 0,
        connections: 0,
        upload: 0n,
        download: 0n,
        cities: [],
        topIps: new Map(),
      }
      byCountry.set(code, cur)
    }
    cur.unique_ips += r.unique_ips
    cur.ipv4_ips += r.ipv4_ips
    cur.ipv6_ips += r.ipv6_ips
    cur.connections += r.connections
    cur.upload += safeBigInt(r.upload_bytes)
    cur.download += safeBigInt(r.download_bytes)

    if (r.subdivision) {
      cur.cities.push({
        label: r.subdivision,
        city: r.subdivision,
        unique_ips: r.unique_ips,
        connections: r.connections,
        upload_bytes: r.upload_bytes,
        download_bytes: r.download_bytes,
        sample_ips: r.top_ips.slice(0, 5).map(it => it.ip),
      })
    } else if (r.cities.length > 0) {
      cur.cities.push(...r.cities)
    }

    for (const ip of r.top_ips) {
      const prev = cur.topIps.get(ip.ip)
      if (!prev || regionTotalBytes(ip) > regionTotalBytes(prev)) {
        cur.topIps.set(ip.ip, ip)
      }
    }
  }

  return [...byCountry.values()].map(c => {
    const cities = [...c.cities].sort((a, b) =>
      b.unique_ips - a.unique_ips ||
      (regionTotalBytes(b) > regionTotalBytes(a) ? 1 : regionTotalBytes(b) < regionTotalBytes(a) ? -1 : b.connections - a.connections),
    ).slice(0, 34)
    const top_ips = [...c.topIps.values()].sort((a, b) =>
      (regionTotalBytes(b) > regionTotalBytes(a) ? 1 : regionTotalBytes(b) < regionTotalBytes(a) ? -1 : b.connections - a.connections),
    ).slice(0, 12)
    return {
      key: c.key,
      country_code: c.country_code,
      country: c.country,
      label: c.label,
      unique_ips: c.unique_ips,
      ipv4_ips: c.ipv4_ips,
      ipv6_ips: c.ipv6_ips,
      connections: c.connections,
      upload_bytes: c.upload.toString(),
      download_bytes: c.download.toString(),
      cities,
      top_ips,
    }
  }).sort((a, b) =>
    b.unique_ips - a.unique_ips ||
    (regionTotalBytes(b) > regionTotalBytes(a) ? 1 : regionTotalBytes(b) < regionTotalBytes(a) ? -1 : b.connections - a.connections),
  )
}

export function sourceIpRegionsCsv(
  regions: SourceRegionStat[],
  options: { from?: string; to?: string; mode: 'province' | 'country' },
): string {
  const totalUnique = regions.reduce((sum, r) => sum + r.unique_ips, 0)
  const header = [
    '排名',
    options.mode === 'province' ? '地区（国内按省 / 海外按国家）' : '国家 / 地区',
    '国家代码',
    '独立发起 IP 数',
    'IP 占比 (%)',
    'IPv4 数量',
    'IPv6 数量',
    '连接总数',
    '上传字节',
    '下载字节',
    '合计字节',
    options.mode === 'province' ? '下级城市 / 区县分布' : '下级省 / 城市分布',
    '代表发起 IP',
    '开始时间',
    '结束时间',
  ]
  const rows = regions.map((r, idx) => {
    const share = totalUnique > 0 ? ((r.unique_ips / totalUnique) * 100).toFixed(1) : '0.0'
    const citySummary = r.cities.slice(0, 8).map(c => `${c.label}(${c.unique_ips})`).join(' / ')
    const ipSummary = r.top_ips.slice(0, 5).map(it => it.ip).join(' / ')
    return [
      idx + 1,
      r.label,
      r.country_code,
      r.unique_ips,
      share,
      r.ipv4_ips,
      r.ipv6_ips,
      r.connections,
      r.upload_bytes,
      r.download_bytes,
      regionTotalBytes(r).toString(),
      citySummary,
      ipSummary,
      options.from ?? '',
      options.to ?? '',
    ]
  })
  return '\uFEFF' + [header, ...rows].map(row => row.map(csvSafeCell).join(',')).join('\r\n') + '\r\n'
}

export type LiveSourceRegionIP = {
  ip: string
  family: 'ipv4' | 'ipv6'
  location: string
  network: string
  activeConnections: number
  uploadBps: number
  downloadBps: number
  bytes: bigint
}

export type LiveSourceRegionStat = {
  key: string
  countryCode: string
  label: string
  uniqueIps: number
  ipv4Ips: number
  ipv6Ips: number
  activeConnections: number
  uploadBps: number
  downloadBps: number
  bytes: bigint
  cities: Array<{ label: string; uniqueIps: number }>
  ips: LiveSourceRegionIP[]
}

const CN_PROVINCE_SHORT_TO_FULL: Record<string, string> = {
  北京: '北京市', 天津: '天津市', 上海: '上海市', 重庆: '重庆市',
  河北: '河北省', 山西: '山西省', 辽宁: '辽宁省', 吉林: '吉林省', 黑龙江: '黑龙江省',
  江苏: '江苏省', 浙江: '浙江省', 安徽: '安徽省', 福建: '福建省', 江西: '江西省',
  山东: '山东省', 河南: '河南省', 湖北: '湖北省', 湖南: '湖南省', 广东: '广东省',
  海南: '海南省', 四川: '四川省', 贵州: '贵州省', 云南: '云南省', 陕西: '陕西省',
  甘肃: '甘肃省', 青海: '青海省', 内蒙古: '内蒙古自治区', 广西: '广西壮族自治区',
  西藏: '西藏自治区', 宁夏: '宁夏回族自治区', 新疆: '新疆维吾尔自治区',
}

function canonicalLiveProvince(sub?: string): string {
  const s = (sub ?? '').trim()
  if (!s) return ''
  return CN_PROVINCE_SHORT_TO_FULL[s] ?? s
}

/**
 * Aggregates live active connections by unique source IP and region (China by province,
 * international by country/region) for instant real-time regional client counting.
 */
export function aggregateLiveSourceIpRegions(activeItems: Schema['TrafficConnection'][]): LiveSourceRegionStat[] {
  const byIp = new Map<string, {
    ip: string
    family: 'ipv4' | 'ipv6'
    geo?: Schema['IPGeolocation']
    conns: number
    upBps: number
    downBps: number
    bytes: bigint
  }>()

  for (const item of activeItems) {
    const ip = item.source_ip || normalizeIpLiteral(item.source)
    if (!ip) continue
    const up = Math.max(0, item.upload_bps ?? 0)
    const down = Math.max(0, item.download_bps ?? 0)
    const bytes = safeBigInt(item.upload_bytes) + safeBigInt(item.download_bytes)
    const prev = byIp.get(ip)
    if (prev) {
      prev.conns++
      prev.upBps += up
      prev.downBps += down
      prev.bytes += bytes
      if (!prev.geo && item.source_geo) prev.geo = item.source_geo
    } else {
      byIp.set(ip, {
        ip,
        family: ip.includes(':') ? 'ipv6' : 'ipv4',
        geo: item.source_geo,
        conns: 1,
        upBps: up,
        downBps: down,
        bytes,
      })
    }
  }

  const byRegion = new Map<string, {
    key: string
    countryCode: string
    label: string
    ipv4Ips: number
    ipv6Ips: number
    activeConnections: number
    uploadBps: number
    downloadBps: number
    bytes: bigint
    cities: Map<string, number>
    ips: LiveSourceRegionIP[]
  }>()

  for (const entry of byIp.values()) {
    const localCls = classifyLocalIp(entry.ip)
    let key = 'UNKNOWN'
    let countryCode = 'UNKNOWN'
    let label = '未识别地区'
    let cityLabel = ''

    if (localCls) {
      key = 'PRIVATE'
      countryCode = 'PRIVATE'
      label = '内网 / 保留地址'
    } else if (entry.geo?.country_code) {
      const code = entry.geo.country_code.toUpperCase()
      countryCode = code
      if (code === 'CN') {
        const prov = canonicalLiveProvince(entry.geo.subdivision)
        if (prov) {
          key = `CN:${prov}`
          label = `中国 · ${prov}`
        } else {
          key = 'CN:UNKNOWN'
          label = '中国 · 未知省份'
        }
        const isMuni = prov === '北京市' || prov === '上海市' || prov === '天津市' || prov === '重庆市'
        cityLabel = isMuni ? (entry.geo.district || '') : (entry.geo.city || entry.geo.district || '')
      } else {
        key = code
        label = entry.geo.country || code
        cityLabel = entry.geo.city || entry.geo.subdivision || ''
      }
    }

    let reg = byRegion.get(key)
    if (!reg) {
      reg = {
        key,
        countryCode,
        label,
        ipv4Ips: 0,
        ipv6Ips: 0,
        activeConnections: 0,
        uploadBps: 0,
        downloadBps: 0,
        bytes: 0n,
        cities: new Map(),
        ips: [],
      }
      byRegion.set(key, reg)
    }
    if (entry.family === 'ipv6') reg.ipv6Ips++
    else reg.ipv4Ips++
    reg.activeConnections += entry.conns
    reg.uploadBps += entry.upBps
    reg.downloadBps += entry.downBps
    reg.bytes += entry.bytes
    if (cityLabel) {
      reg.cities.set(cityLabel, (reg.cities.get(cityLabel) ?? 0) + 1)
    }
    reg.ips.push({
      ip: entry.ip,
      family: entry.family,
      location: entry.geo ? formatGeoLocation(entry.geo) : localCls ? '内网 / 保留地址' : '',
      network: entry.geo ? formatGeoNetwork(entry.geo, true) : '',
      activeConnections: entry.conns,
      uploadBps: entry.upBps,
      downloadBps: entry.downBps,
      bytes: entry.bytes,
    })
  }

  return [...byRegion.values()].map(r => ({
    key: r.key,
    countryCode: r.countryCode,
    label: r.label,
    uniqueIps: r.ips.length,
    ipv4Ips: r.ipv4Ips,
    ipv6Ips: r.ipv6Ips,
    activeConnections: r.activeConnections,
    uploadBps: r.uploadBps,
    downloadBps: r.downloadBps,
    bytes: r.bytes,
    cities: [...r.cities.entries()]
      .map(([cLabel, uniqueIps]) => ({ label: cLabel, uniqueIps }))
      .sort((a, b) => b.uniqueIps - a.uniqueIps || a.label.localeCompare(b.label)),
    ips: r.ips.sort((a, b) =>
      (b.uploadBps + b.downloadBps) - (a.uploadBps + a.downloadBps) ||
      (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : b.activeConnections - a.activeConnections),
    ),
  })).sort((a, b) =>
    b.uniqueIps - a.uniqueIps ||
    (b.uploadBps + b.downloadBps) - (a.uploadBps + a.downloadBps) ||
    b.activeConnections - a.activeConnections,
  )
}
