import { Tag, Tooltip } from 'antd'
import { MapPin } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { classifyLocalIp, formatGeoLocation, formatGeoNetwork, formatGeoSource } from '@/shared/lib/ip-geo'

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
    const networkFull = formatGeoNetwork(geo, false)
    const networkCompact = formatGeoNetwork(geo, true)
    const source = formatGeoSource(geo)
    if (!compact) {
      return (
        <span className="inline-flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
          {label && <span className="text-foreground">{label}归属</span>}
          <span className="text-foreground font-medium">{location}</span>
          {networkFull && <Tag color="purple" className="!m-0 text-[11px] leading-4">{networkFull}</Tag>}
          {geo.is_anycast && <Tag color="gold" className="!m-0 text-[11px] leading-4">Anycast</Tag>}
          {source && <span className="inline-block text-[11px]">（{source}）</span>}
        </span>
      )
    }
    const tooltipLines = [
      `${label ? `${label}归属：` : ''}${location}`,
      networkFull ? `运营商 / ASN：${networkFull}` : '',
      source ? `数据来源：${source}` : '',
    ].filter(Boolean).join('\n')
    return (
      <Tooltip title={<span className="whitespace-pre-line text-xs">{tooltipLines}</span>}>
        <span className="inline-flex max-w-full flex-wrap items-center gap-1">
          <Tag color="geekblue" className="!m-0 inline-flex max-w-full items-center gap-1 text-[11px] leading-4">
            <MapPin size={10} className="shrink-0" aria-hidden />
            <span className="truncate">{location}</span>
          </Tag>
          {networkCompact && (
            <Tag className="!m-0 max-w-[160px] truncate text-[10px] leading-4 text-muted-foreground">
              {networkCompact}
            </Tag>
          )}
        </span>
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
