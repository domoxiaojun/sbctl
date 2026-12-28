import { Tag, Tooltip } from 'antd'
import { MapPin } from 'lucide-react'
import type { Schema } from '@/api/types'
import { classifyLocalIp, formatGeoLocation, formatGeoSource } from '@/lib/ip-geo'

const localClassLabel: Record<'loopback' | 'cgnat' | 'private', string> = {
  loopback: '本机回环',
  cgnat: 'CGNAT 内网',
  private: '私有内网',
}

export function IPGeoBadge({
  ip,
  geo,
  compact = true,
  label,
}: {
  ip?: string | null
  geo?: Schema['IPGeolocation'] | null
  compact?: boolean
  label?: string
}) {
  if (geo) {
    const location = formatGeoLocation(geo)
    const source = formatGeoSource(geo)
    if (!compact) {
      return (
        <span className="text-xs text-muted-foreground">
          {label && <span className="text-foreground">{label}归属 </span>}
          {location}
          {source && <span className="ml-1 inline-block text-[11px]">（{source}）</span>}
        </span>
      )
    }
    return (
      <Tooltip title={source ? `${label ? `${label}归属：` : ''}${location}（${source}）` : location}>
        <Tag color="geekblue" className="!m-0 inline-flex max-w-full items-center gap-1 text-[11px] leading-4">
          <MapPin size={10} className="shrink-0" aria-hidden />
          <span className="truncate">{location}</span>
        </Tag>
      </Tooltip>
    )
  }
  const local = classifyLocalIp(ip)
  if (!local) return null
  return (
    <Tag className="!m-0 text-[11px] leading-4 text-muted-foreground">
      {localClassLabel[local]}
    </Tag>
  )
}
