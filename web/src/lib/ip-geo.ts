import type { Schema } from '@/api/types'

const geoSourceLabel: Record<Schema['IPGeolocation']['source'], string> = {
  geocn: 'GeoCN',
  ip2region: 'ip2region',
  ipip: 'IPIP',
  maxmind: 'MaxMind',
  dbip: 'DB-IP',
  ipinfo: 'IPinfo',
}

export const geoLoadLabel: Record<Schema['IPGeolocationStatus']['world'], string> = {
  ready: '正常',
  not_configured: '未配置',
  unavailable: '无法读取',
  unsupported: '版本或地址族不符',
}

export const geoPrecisionLabel: Record<Schema['IPGeoDatabaseInfo']['precision'], { text: string; color: string }> = {
  high: { text: '城市级', color: 'cyan' },
  asn: { text: 'ASN / 运营商', color: 'blue' },
  country_only: { text: '仅国家', color: 'warning' },
  none: { text: '未就绪', color: 'default' },
}

export function normalizeIpLiteral(raw?: string | null): string {
  if (!raw) return ''
  let s = raw.trim()
  if (!s) return ''
  if (s.startsWith('[')) {
    const close = s.indexOf(']')
    if (close > 1) s = s.slice(1, close)
  } else if ((s.match(/:/g)?.length ?? 0) === 1) {
    s = s.slice(0, s.indexOf(':'))
  }
  const zone = s.indexOf('%')
  if (zone > 0) s = s.slice(0, zone)
  if (s.toLowerCase().startsWith('::ffff:')) {
    s = s.slice(7)
  }
  return s.trim()
}

export function classifyLocalIp(raw?: string | null): 'loopback' | 'cgnat' | 'private' | null {
  const ip = normalizeIpLiteral(raw)
  if (!ip) return null
  if (ip === '::1') return 'loopback'
  const lower = ip.toLowerCase()
  if (lower.startsWith('fc') || lower.startsWith('fd') || lower.startsWith('fe80:')) return 'private'
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(ip)
  if (!m) return null
  const [a, b] = [Number(m[1]), Number(m[2])]
  if (a > 255 || b > 255 || Number(m[3]) > 255 || Number(m[4]) > 255) return null
  if (a === 127) return 'loopback'
  if (a === 100 && b >= 64 && b <= 127) return 'cgnat'
  if (a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 169 && b === 254)) return 'private'
  return null
}

export function formatGeoLocation(geo?: Schema['IPGeolocation'] | null): string {
  if (!geo) return ''
  return [...new Set([geo.country, geo.subdivision, geo.city, geo.district].filter(Boolean))].join(' · ')
}

export function formatGeoNetwork(geo?: Schema['IPGeolocation'] | null, compact = false): string {
  if (!geo) return ''
  const parts: string[] = []
  if (geo.isp) parts.push(geo.isp)
  if (geo.asn) {
    const asnTag = `AS${geo.asn}`
    if (geo.as_org && geo.as_org.toLowerCase() !== geo.isp?.toLowerCase()) {
      parts.push(compact ? (geo.isp ? asnTag : `${asnTag} ${geo.as_org}`) : `${asnTag} ${geo.as_org}`)
    } else {
      parts.push(asnTag)
    }
  } else if (geo.as_org && geo.as_org.toLowerCase() !== geo.isp?.toLowerCase()) {
    parts.push(geo.as_org)
  }
  return parts.join(' · ')
}

export function formatGeoSource(geo?: Schema['IPGeolocation'] | null): string {
  if (!geo) return ''
  return [
    geoSourceLabel[geo.source] ?? geo.source,
    geo.is_anycast ? 'Anycast' : '',
    geo.database_date,
    geo.accuracy_radius_km ? `参考半径 ${geo.accuracy_radius_km} km` : '',
  ].filter(Boolean).join(' · ')
}

const PORT_SERVICES: Record<number, { name: string; sensitive?: boolean }> = {
  22: { name: 'SSH', sensitive: true },
  23: { name: 'Telnet', sensitive: true },
  25: { name: 'SMTP', sensitive: true },
  53: { name: 'DNS' },
  80: { name: 'HTTP' },
  110: { name: 'POP3' },
  123: { name: 'NTP' },
  135: { name: 'RPC', sensitive: true },
  139: { name: 'NetBIOS', sensitive: true },
  143: { name: 'IMAP' },
  443: { name: 'HTTPS' },
  445: { name: 'SMB', sensitive: true },
  465: { name: 'SMTPS' },
  587: { name: 'SMTPS' },
  853: { name: 'DoT' },
  993: { name: 'IMAPS' },
  995: { name: 'POP3S' },
  1433: { name: 'MSSQL', sensitive: true },
  3306: { name: 'MySQL', sensitive: true },
  3389: { name: 'RDP', sensitive: true },
  5228: { name: 'FCM' },
  5353: { name: 'mDNS' },
  5432: { name: 'PostgreSQL', sensitive: true },
  5900: { name: 'VNC', sensitive: true },
  6379: { name: 'Redis', sensitive: true },
  8080: { name: 'HTTP-Alt' },
  8443: { name: 'HTTPS-Alt' },
}

export function portServiceInfo(port?: number | string | null): { name: string; sensitive: boolean } | null {
  const num = typeof port === 'number' ? port : Number(port)
  if (!Number.isInteger(num) || num <= 0) return null
  const hit = PORT_SERVICES[num]
  if (!hit) return null
  return { name: hit.name, sensitive: Boolean(hit.sensitive) }
}
