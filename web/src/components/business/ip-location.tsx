import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'

type LocationResult = Schema['IPLocationResult']
const pending = new Map<string, (value: LocationResult) => void>()

// React Query owns per-address deduplication and expiry. Batch a render's
// lookups so streaming rows never issue one HTTP request per address.
function enqueue(address: string) {
  return new Promise<LocationResult>(resolve => {
    if (!pending.size) queueMicrotask(() => {
      const entries = [...pending]
      pending.clear()
      for (let i = 0; i < entries.length; i += 100) {
        const batch = entries.slice(i, i + 100)
        void api.ipLocations(batch.map(([ip]) => ip)).then(({ items }) => {
          batch.forEach(([, done], index) => done(items[index] ?? { state: 'unknown' }))
        }).catch(() => batch.forEach(([, done]) => done({ state: 'unknown' })))
      }
    })
    const previous = pending.get(address)
    pending.set(address, previous ? value => { previous(value); resolve(value) } : resolve)
  })
}

const source = { ipip: 'IPIP', ip2region: 'ip2region', maxmind: 'MaxMind' }
const states = { unknown: '归属未知', non_public: '非公网地址', not_configured: '未配置定位库', invalid: '地址无效', found: '归属未知' }

export function GeoHint({ label, geo, compact = false }: { label: string; geo: Schema['IPGeolocation']; compact?: boolean }) {
  const place = [...new Set([geo.country, geo.subdivision, geo.city].filter(Boolean))].join(' · ')
  const detail = [source[geo.source], geo.database_date, geo.accuracy_radius_km && `参考半径 ${geo.accuracy_radius_km} km`, !geo.city && '未定位到城市'].filter(Boolean).join(' · ')
  return <span className="text-xs text-muted-foreground break-words" title={`${place}（估计） · ${detail}`}>
    {!compact && <span className="text-foreground">{label}归属 </span>}{place}{!compact && <span>（{detail}）</span>}
  </span>
}

function Lookup({ address }: { address: string }) {
  const { data } = useQuery({ queryKey: ['ip-location', address], queryFn: () => enqueue(address), staleTime: 10 * 60_000, gcTime: 2 * 60_000, retry: false })
  return <span className="block text-xs text-muted-foreground">{data?.geo ? <GeoHint label="IP" geo={data.geo} compact /> : data ? states[data.state] : '查询归属…'}</span>
}

export function IPHint({ value }: { value?: string | null }) {
  const raw = value?.trim() ?? ''
  const ip = raw.match(/^\[([\da-f.:]+)\](?::\d+)?$/i)?.[1] ?? raw.replace(/^(\d+\.\d+\.\d+\.\d+):\d+$/, '$1')
  if (!/^(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?$/.test(ip) && !/^\[?[\da-f.]*:[\da-f.:]*:[\da-f.:]*\]?(?::\d+)?$/i.test(ip) && ip !== '::') return null
  if (ip === '::' || ip === '0.0.0.0') return <span className="block text-xs text-muted-foreground">所有本地接口</span>
  return <Lookup address={ip} />
}
