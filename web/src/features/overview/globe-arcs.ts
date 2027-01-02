import type { Schema } from '@/api/types'
import { regionView, type View } from '@/shared/lib/regions'

export type GlobeArc = {
  id: string
  fromLon: number
  fromLat: number
  toLon: number
  toLat: number
  /** Normalized intensity in [0.15, 1] */
  weight: number
  kind: 'inbound' | 'outbound'
  label?: string
}

// High-precision China provincial / major city reference coordinates for GeoCN-resolved source IPs.
const chinaCityCoords: Readonly<Record<string, View>> = {
  北京: { lon: 116.4, lat: 39.9 },
  上海: { lon: 121.47, lat: 31.23 },
  天津: { lon: 117.2, lat: 39.13 },
  重庆: { lon: 106.55, lat: 29.56 },
  广州: { lon: 113.26, lat: 23.13 },
  深圳: { lon: 114.05, lat: 22.54 },
  汕头: { lon: 116.68, lat: 23.35 },
  珠海: { lon: 113.57, lat: 22.27 },
  广东: { lon: 113.3, lat: 23.1 },
  杭州: { lon: 120.15, lat: 30.28 },
  宁波: { lon: 121.55, lat: 29.87 },
  浙江: { lon: 120.2, lat: 30.2 },
  南京: { lon: 118.79, lat: 32.06 },
  苏州: { lon: 120.58, lat: 31.3 },
  江苏: { lon: 118.8, lat: 32.1 },
  成都: { lon: 104.06, lat: 30.67 },
  四川: { lon: 104.1, lat: 30.6 },
  武汉: { lon: 114.3, lat: 30.59 },
  湖北: { lon: 114.3, lat: 30.6 },
  长沙: { lon: 112.93, lat: 28.23 },
  湖南: { lon: 112.9, lat: 28.2 },
  福州: { lon: 119.3, lat: 26.08 },
  厦门: { lon: 118.08, lat: 24.48 },
  福建: { lon: 119.3, lat: 26.1 },
  济南: { lon: 117.12, lat: 36.65 },
  青岛: { lon: 120.38, lat: 36.07 },
  山东: { lon: 117.1, lat: 36.6 },
  郑州: { lon: 113.62, lat: 34.75 },
  河南: { lon: 113.6, lat: 34.7 },
  西安: { lon: 108.94, lat: 34.34 },
  陕西: { lon: 108.9, lat: 34.3 },
  沈阳: { lon: 123.43, lat: 41.8 },
  大连: { lon: 121.61, lat: 38.91 },
  辽宁: { lon: 123.4, lat: 41.8 },
  哈尔滨: { lon: 126.53, lat: 45.8 },
  黑龙江: { lon: 126.5, lat: 45.8 },
  长春: { lon: 125.32, lat: 43.82 },
  吉林: { lon: 125.3, lat: 43.8 },
  石家庄: { lon: 114.51, lat: 38.04 },
  河北: { lon: 114.5, lat: 38.0 },
  太原: { lon: 112.55, lat: 37.87 },
  山西: { lon: 112.5, lat: 37.9 },
  合肥: { lon: 117.22, lat: 31.82 },
  安徽: { lon: 117.2, lat: 31.8 },
  南昌: { lon: 115.85, lat: 28.68 },
  江西: { lon: 115.9, lat: 28.7 },
  昆明: { lon: 102.83, lat: 24.88 },
  云南: { lon: 102.8, lat: 24.9 },
  贵阳: { lon: 106.63, lat: 26.65 },
  贵州: { lon: 106.6, lat: 26.6 },
  南宁: { lon: 108.36, lat: 22.82 },
  广西: { lon: 108.4, lat: 22.8 },
  海口: { lon: 110.33, lat: 20.03 },
  海南: { lon: 110.3, lat: 20.0 },
  兰州: { lon: 103.83, lat: 36.06 },
  甘肃: { lon: 103.8, lat: 36.1 },
  乌鲁木齐: { lon: 87.62, lat: 43.82 },
  新疆: { lon: 87.6, lat: 43.8 },
  呼和浩特: { lon: 111.75, lat: 40.84 },
  内蒙古: { lon: 111.7, lat: 40.8 },
  银川: { lon: 106.23, lat: 38.49 },
  宁夏: { lon: 106.2, lat: 38.5 },
  西宁: { lon: 101.78, lat: 36.62 },
  青海: { lon: 101.8, lat: 36.6 },
  拉萨: { lon: 91.11, lat: 29.65 },
  西藏: { lon: 91.1, lat: 29.6 },
  // Common English names for world MMDB fallback when GeoCN is absent or returning Latin labels
  beijing: { lon: 116.4, lat: 39.9 },
  shanghai: { lon: 121.47, lat: 31.23 },
  tianjin: { lon: 117.2, lat: 39.13 },
  chongqing: { lon: 106.55, lat: 29.56 },
  guangzhou: { lon: 113.26, lat: 23.13 },
  shenzhen: { lon: 114.05, lat: 22.54 },
  zhuhai: { lon: 113.57, lat: 22.27 },
  guangdong: { lon: 113.3, lat: 23.1 },
  hangzhou: { lon: 120.15, lat: 30.28 },
  ningbo: { lon: 121.55, lat: 29.87 },
  zhejiang: { lon: 120.2, lat: 30.2 },
  nanjing: { lon: 118.79, lat: 32.06 },
  suzhou: { lon: 120.58, lat: 31.3 },
  jiangsu: { lon: 118.8, lat: 32.1 },
  chengdu: { lon: 104.06, lat: 30.67 },
  sichuan: { lon: 104.1, lat: 30.6 },
  wuhan: { lon: 114.3, lat: 30.59 },
  hubei: { lon: 114.3, lat: 30.6 },
  changsha: { lon: 112.93, lat: 28.23 },
  hunan: { lon: 112.9, lat: 28.2 },
  fuzhou: { lon: 119.3, lat: 26.08 },
  xiamen: { lon: 118.08, lat: 24.48 },
  fujian: { lon: 119.3, lat: 26.1 },
  jinan: { lon: 117.12, lat: 36.65 },
  qingdao: { lon: 120.38, lat: 36.07 },
  shandong: { lon: 117.1, lat: 36.6 },
  zhengzhou: { lon: 113.62, lat: 34.75 },
  henan: { lon: 113.6, lat: 34.7 },
  "xi'an": { lon: 108.94, lat: 34.34 },
  xian: { lon: 108.94, lat: 34.34 },
  shaanxi: { lon: 108.9, lat: 34.3 },
  shenyang: { lon: 123.43, lat: 41.8 },
  dalian: { lon: 121.61, lat: 38.91 },
  liaoning: { lon: 123.4, lat: 41.8 },
  harbin: { lon: 126.53, lat: 45.8 },
  hefei: { lon: 117.22, lat: 31.82 },
  anhui: { lon: 117.2, lat: 31.8 },
  kunming: { lon: 102.83, lat: 24.88 },
  yunnan: { lon: 102.8, lat: 24.9 },
  nanning: { lon: 108.36, lat: 22.82 },
  guangxi: { lon: 108.4, lat: 22.8 },
}

function matchChinaCoord(geo: Schema['IPGeolocation']): View | undefined {
  for (const field of [geo.city, geo.subdivision]) {
    if (!field) continue
    const lower = field.toLowerCase()
    for (const [key, coord] of Object.entries(chinaCityCoords)) {
      if (lower.includes(key)) return coord
    }
  }
  return undefined
}

export function resolveGeoCoord(geo?: Schema['IPGeolocation']): { coord: View; key: string; label: string } | null {
  if (!geo?.country_code) return null
  const cc = geo.country_code.trim().toLowerCase()
  if (cc === 'cn') {
    const cityCoord = matchChinaCoord(geo)
    if (cityCoord) {
      const label = geo.city || geo.subdivision || '中国'
      return { coord: cityCoord, key: `cn:${label}`, label }
    }
  }
  const fallback = regionView(cc)
  if (!fallback) return null
  return { coord: fallback, key: cc, label: geo.country || cc.toUpperCase() }
}

function sameSpot(a: View, b: View): boolean {
  return Math.hypot(a.lon - b.lon, a.lat - b.lat) < 1.2
}

/**
 * Derive top live animated 3D traffic arcs (source -> proxy node -> target) from live active connections.
 */
export function buildLiveGlobeArcs(
  live: Schema['LiveTraffic'] | undefined,
  nodeRegions: Map<string, string>,
  maxArcs = 16,
): GlobeArc[] {
  if (!live?.active_items?.length) return []
  type ArcAgg = {
    id: string
    from: View
    to: View
    kind: 'inbound' | 'outbound'
    score: number
    label: string
  }
  const agg = new Map<string, ArcAgg>()
  const push = (id: string, from: View, to: View, kind: 'inbound' | 'outbound', score: number, label: string) => {
    if (sameSpot(from, to)) return
    const cur = agg.get(id)
    if (cur) cur.score += score
    else agg.set(id, { id, from, to, kind, score, label })
  }

  const safeBytes = (raw?: string) => {
    try {
      return BigInt(raw || '0')
    } catch {
      return 0n
    }
  }

  for (const item of live.active_items) {
    const rawCode = nodeRegions.get(item.node_id)
    const regionCode = rawCode?.trim().toLowerCase()
    const nodeCoord = regionCode ? regionView(regionCode) : undefined
    if (!nodeCoord || !regionCode) continue

    const rate = Math.max(0, item.upload_bps ?? 0) + Math.max(0, item.download_bps ?? 0)
    const bytes = Number(safeBytes(item.upload_bytes) + safeBytes(item.download_bytes))
    const score = rate > 0 ? rate : Math.max(1, bytes * 0.001)

    const src = resolveGeoCoord(item.source_geo)
    if (src) {
      push(`in:${src.key}->${regionCode}`, src.coord, nodeCoord, 'inbound', score, `${src.label} → ${regionCode.toUpperCase()}`)
    }
    const dst = resolveGeoCoord(item.destination_geo)
    if (dst) {
      push(`out:${regionCode}->${dst.key}`, nodeCoord, dst.coord, 'outbound', score, `${regionCode.toUpperCase()} → ${dst.label}`)
    }
  }

  const list = [...agg.values()].sort((a, b) => b.score - a.score).slice(0, maxArcs)
  if (!list.length) return []
  const maxScore = Math.max(list[0].score, 1)
  return list.map(a => ({
    id: a.id,
    fromLon: a.from.lon,
    fromLat: a.from.lat,
    toLon: a.to.lon,
    toLat: a.to.lat,
    weight: Math.max(0.18, Math.min(1, Math.pow(a.score / maxScore, 0.45))),
    kind: a.kind,
    label: a.label,
  }))
}
