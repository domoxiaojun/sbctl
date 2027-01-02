import { useState } from 'react'
import { Tag } from 'antd'
import { Globe } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { formatBytes, totalBytes } from '@/shared/lib/format'
import type { TrafficFilters } from '@/shared/lib/traffic'
import { sharePercent } from '@/shared/lib/connection-analysis'
import { portServiceInfo } from '@/shared/lib/ip-geo'

export function MultiDimAuditMatrix({
  report,
  onFilter,
}: {
  report: Schema['TrafficConnectionReport']
  onFilter: (patch: TrafficFilters) => void
}) {
  const [geoSide, setGeoSide] = useState<'source_countries' | 'destination_countries' | 'destination_asns'>('destination_countries')
  const insights = report.audit_insights
  const tcpBytes = BigInt(insights?.tcp_bytes ?? '0')
  const udpBytes = BigInt(insights?.udp_bytes ?? '0')
  const netTotal = tcpBytes + udpBytes
  const tcpPct = sharePercent(tcpBytes, netTotal)
  const udpPct = netTotal > 0n ? Math.max(0, Number((100 - tcpPct).toFixed(1))) : 0

  const v4Bytes = BigInt(insights?.ipv4_bytes ?? '0')
  const v6Bytes = BigInt(insights?.ipv6_bytes ?? '0')
  const ipTotal = v4Bytes + v6Bytes
  const v4Pct = sharePercent(v4Bytes, ipTotal)
  const v6Pct = ipTotal > 0n ? Math.max(0, Number((100 - v4Pct).toFixed(1))) : 0

  const outTypes = report.summary.outbound_types ?? []
  const outTypeTotal = outTypes.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)
  const ports = report.summary.destination_ports ?? []
  const portTotal = ports.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)
  const countries = report.summary[geoSide] ?? []
  const countryTotal = countries.reduce((acc, r) => acc + BigInt(totalBytes(r)), 0n)

  if (!insights && !outTypes.length && !ports.length && !countries.length) return null

  return (
    <section className="grid gap-3 md:grid-cols-2 xl:grid-cols-4" aria-label="多维结构透视">
      <div className="rounded-md border bg-muted/15 p-3 space-y-2.5 text-xs">
        <div className="font-medium text-foreground">传输层 &amp; 双栈占比</div>
        <div className="space-y-1">
          <div className="flex items-center justify-between text-[11px] tabular-nums">
            <button type="button" className="hover:text-primary hover:underline" onClick={() => onFilter({ conn_network: 'tcp' })}>
              TCP {tcpPct}% ({(insights?.tcp_connections ?? 0).toLocaleString()})
            </button>
            <button type="button" className="hover:text-primary hover:underline" onClick={() => onFilter({ conn_network: 'udp' })}>
              UDP {udpPct}% ({(insights?.udp_connections ?? 0).toLocaleString()})
            </button>
          </div>
          <div className="flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
            <span style={{ width: `${tcpPct}%`, background: 'var(--chart-1)' }} />
            <span style={{ width: `${udpPct}%`, background: 'var(--chart-2)' }} />
          </div>
        </div>
        <div className="space-y-1 pt-1 border-t">
          <div className="flex items-center justify-between text-[11px] tabular-nums">
            <button type="button" className="hover:text-primary hover:underline" onClick={() => onFilter({ conn_ip_version: 'ipv4' })}>
              IPv4 {v4Pct}% ({(insights?.ipv4_connections ?? 0).toLocaleString()})
            </button>
            <button type="button" className="hover:text-primary hover:underline" onClick={() => onFilter({ conn_ip_version: 'ipv6' })}>
              IPv6 {v6Pct}% ({(insights?.ipv6_connections ?? 0).toLocaleString()})
            </button>
          </div>
          <div className="flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
            <span style={{ width: `${v4Pct}%`, background: 'var(--primary)' }} />
            <span style={{ width: `${v6Pct}%`, background: 'var(--chart-3, var(--chart-2))' }} />
          </div>
        </div>
      </div>

      <div className="rounded-md border bg-muted/15 p-3 space-y-2 text-xs">
        <div className="font-medium text-foreground">出站类型分布</div>
        {outTypes.length ? (
          <ul className="space-y-1.5">
            {outTypes.slice(0, 4).map(row => {
              const tot = BigInt(totalBytes(row))
              const pct = sharePercent(tot, outTypeTotal)
              const isBlock = row.name === 'block' || row.name === 'reject'
              return (
                <li key={row.name}>
                  <button type="button" className="w-full text-left hover:text-primary" onClick={() => onFilter({ conn_outbound_type: row.name })}>
                    <div className="flex items-center justify-between gap-2 tabular-nums">
                      <span className={isBlock ? 'text-destructive font-medium' : 'font-medium'}>{row.name}</span>
                      <span className="text-muted-foreground">{formatBytes(tot.toString())} ({pct}%)</span>
                    </div>
                    <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full" style={{ width: `${pct}%`, background: isBlock ? 'var(--destructive)' : 'var(--primary)' }} />
                    </div>
                  </button>
                </li>
              )
            })}
          </ul>
        ) : <p className="text-muted-foreground">暂无出站类型记录。</p>}
      </div>

      <div className="rounded-md border bg-muted/15 p-3 space-y-2 text-xs">
        <div className="font-medium text-foreground">高发端口与服务</div>
        {ports.length ? (
          <ul className="space-y-1.5">
            {ports.slice(0, 4).map(row => {
              const tot = BigInt(totalBytes(row))
              const pct = sharePercent(tot, portTotal)
              const svc = portServiceInfo(row.name)
              return (
                <li key={row.name}>
                  <button type="button" className="w-full text-left hover:text-primary" onClick={() => onFilter({ conn_port: row.name })}>
                    <div className="flex items-center justify-between gap-2 tabular-nums">
                      <span className="inline-flex items-center gap-1.5 font-mono">
                        :{row.name}
                        {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4">{svc.name}</Tag>}
                      </span>
                      <span className="text-muted-foreground">{formatBytes(tot.toString())} ({pct}%)</span>
                    </div>
                    <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full" style={{ width: `${pct}%`, background: svc?.sensitive ? 'var(--destructive)' : 'var(--primary)' }} />
                    </div>
                  </button>
                </li>
              )
            })}
          </ul>
        ) : <p className="text-muted-foreground">暂无目标端口记录。</p>}
      </div>

      <div className="rounded-md border bg-muted/15 p-3 space-y-2 text-xs">
        <div className="flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1 font-medium text-foreground"><Globe size={13} className="text-primary" />地理分布 & ASN</span>
          <div className="inline-flex rounded border bg-background p-0.5 text-[11px]">
            <button
              type="button"
              onClick={() => setGeoSide('destination_countries')}
              className={`rounded px-1.5 py-0.5 ${geoSide === 'destination_countries' ? 'bg-primary/15 text-primary font-medium' : 'text-muted-foreground'}`}
            >
              目标国
            </button>
            <button
              type="button"
              onClick={() => setGeoSide('source_countries')}
              className={`rounded px-1.5 py-0.5 ${geoSide === 'source_countries' ? 'bg-primary/15 text-primary font-medium' : 'text-muted-foreground'}`}
            >
              来源国
            </button>
            <button
              type="button"
              onClick={() => setGeoSide('destination_asns')}
              className={`rounded px-1.5 py-0.5 ${geoSide === 'destination_asns' ? 'bg-primary/15 text-primary font-medium' : 'text-muted-foreground'}`}
            >
              目标 ASN
            </button>
          </div>
        </div>
        {countries.length ? (
          <ul className="space-y-1.5">
            {countries.slice(0, 4).map(row => {
              const tot = BigInt(totalBytes(row))
              const pct = sharePercent(tot, countryTotal)
              const filterKey = geoSide === 'source_countries'
                ? 'conn_source_country'
                : geoSide === 'destination_asns'
                  ? 'conn_destination_asn'
                  : 'conn_destination_country'
              return (
                <li key={row.name}>
                  <button type="button" className="w-full text-left hover:text-primary" onClick={() => onFilter({ [filterKey]: row.name })}>
                    <div className="flex items-center justify-between gap-2 tabular-nums">
                      <span className="truncate font-medium">{row.label || row.name} {geoSide !== 'destination_asns' && <code className="text-[10px] text-muted-foreground">{row.name}</code>}</span>
                      <span className="text-muted-foreground shrink-0">{formatBytes(tot.toString())} ({pct}%)</span>
                    </div>
                    <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full bg-primary/75" style={{ width: `${pct}%` }} />
                    </div>
                  </button>
                </li>
              )
            })}
          </ul>
        ) : <p className="text-muted-foreground">{geoSide === 'destination_asns' ? '未命中 ASN 分布（可在「系统与安全 → 运行状态」更新离线 ASN 库）。' : '未命中离线 IP 库地理分布（可在「系统与安全 → 运行状态」核对离线 IP 库）。'}</p>}
      </div>
    </section>
  )
}
